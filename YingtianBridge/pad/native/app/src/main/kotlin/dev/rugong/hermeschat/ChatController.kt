package dev.rugong.hermeschat

import android.graphics.BitmapFactory
import java.net.URLEncoder
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

import android.content.Context
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.*
import org.json.JSONArray
import org.json.JSONObject
import java.util.UUID

/**
 * 聊天控制器：把 app.js（WebView 版）的逻辑搬过来，并补上第二阶段要的斜杠命令 / @ 提及 / 定时任务 / 技能 / 模型切换。
 * 所有会话操作都走 hermes-gateway-v1（见 README「协议要点」）。
 */
class ChatController(private val ctx: Context, private val scope: CoroutineScope) {
    val bridgeSelection = MutableStateFlow<BridgeSelection?>(null)
    val gateway = Gateway(scope)
    val conn = gateway.conn

    val items = MutableStateFlow<List<Item>>(emptyList())          // 已完成的消息/工具行/卡片
    val stream = MutableStateFlow<Item.Assistant?>(null)           // 进行中的回复气泡
    val sessions = MutableStateFlow<List<SessionRow>>(emptyList())
    val sessionId = MutableStateFlow<String?>(null)
    val title = MutableStateFlow("新对话")
    val running = MutableStateFlow(false)
    val usage = MutableStateFlow("")
    // ---- 用量 / 上下文 / 速度（Codex、Antigravity 那套底部状态 + 用量面板的数据）
    val liveUsage = MutableStateFlow<LiveUsage?>(null)          // 当前会话累计（message.complete.usage / session.usage 事件）
    val turns = MutableStateFlow<List<TurnUsage>>(emptyList())  // 逐轮增量（App 在线时自己算）
    val streamTps = MutableStateFlow<Double?>(null)             // 流式输出时的实时 t/s（按字符数折算）
    val ctxBreakdown = MutableStateFlow<List<Pair<String, Int>>?>(null)   // session.context_breakdown 分类
    val ctxMeta = MutableStateFlow<JSONObject?>(null)
    val usageHistory = MutableStateFlow<UsageHistory?>(null)    // 侧车 /usage → state.db 历史
    val usageError = MutableStateFlow<String?>(null)
    private var turnStartMs = 0L; private var turnChars = 0; private var charsPerTok = 3.0; private var lastTurnTps: Double? = null
    private val marks = ArrayList<Pair<Long, Int>>()
    val notice = MutableStateFlow<String?>(null)                    // 顶部一条灰色提示（错误/状态）
    val pendingModelConfirm = MutableStateFlow<JSONObject?>(null)   // /model 需要确认时的 {model, provider, confirm, confirm_message}
    val sheet = MutableStateFlow<String?>(null)                     // "cron" | "model" | "skills" | "help"
    val draft = MutableStateFlow("")                           // 输入框草稿（技能/定时任务面板往里填 /skill 等）
    /** View 层 dispatchKeyEventPreIme 调用：返回 true = 已处理，中文输入法不能再碰这个键（用于 /命令、@引用 的字母） */
    var preImeKey: ((android.view.KeyEvent) -> Boolean)? = null
    // ------------------------------------------------------------ 产出物 / 预览（右栏）
    val artifacts = MutableStateFlow<List<Artifact>>(emptyList())
    val selectedArtifact = MutableStateFlow<Artifact?>(null)
    val preview = MutableStateFlow<PreviewState>(PreviewState.None)
    private val toolArtifact = HashMap<String, String>()          // tool_id / tool_call_id → 产出文件路径
    private val previewCache = LinkedHashMap<String, String>()    // path → 文本（最近 8 个）
    @Volatile private var config: Config? = null
    val cronJobs = MutableStateFlow<List<CronJob>>(emptyList())
    val modelProviders = MutableStateFlow<JSONArray?>(null)
    val skillList = MutableStateFlow<List<Completion>>(emptyList())
    val helpPairs = MutableStateFlow<List<Pair<String, String>>>(emptyList())

    private var execGen = 0
    private var revision = 0
    private var replayEpoch: String? = null
    private var cwd: String? = null
    private val prefs = ctx.getSharedPreferences("hermes", Context.MODE_PRIVATE)
    private val tools = HashMap<String, Int>()   // tool_id → index in items
    private var backoff = 1000L

    private var subscribed=false
    fun start() {
        val active = try { BridgeSecrets.gateway(ctx) }
        catch (_: Exception) {
            config = null
            gateway.disconnect()
            notice.value="请在 Mac 工作台的配对页导入 ytb-lab 独立侧车的 hermes_config.json。"
            return
        }
        config = active
        notice.value=null
        gateway.onReady = ::onReady
        loadUsageHistory()
        if (!subscribed) {
            subscribed=true
            scope.launch { gateway.events.collect { p -> try { handleEvent(p) } catch (_: Exception) { notice.value="无法解析侧车事件" } } }
        }
        gateway.connect(active)
    }

    private suspend fun onReady() {
        backoff = 1000
        try { gateway.call("client.capabilities", JSONObject().put("server_requests", true), 10000) } catch (e: Exception) { }
        // 必须等列表真回来再找上次会话：refreshSessions() 是异步起的，之前这里先查空列表再 newChat()，重启后总落到“新对话”
        scope.launch { try { gateway.call("complete.slash", JSONObject().put("text", "/"), 15000) } catch (e: Exception) { } }   // 预热：第一次按 / 立刻有菜单
        val list = loadSessions()
        val last = prefs.getString("labLastSession", null)
        val row = list.firstOrNull { it.id == last }
        if (row != null) resume(row.id) else newChat()
    }

    // ------------------------------------------------------------ 会话
    fun refreshSessions() = scope.launch { loadSessions() }

    /** 拉全部会话列表并写入 [sessions]；返回列表供调用方接着用 */
    private suspend fun loadSessions(): List<SessionRow> {
        val all = LinkedHashMap<String, SessionRow>()
        for (sc in listOf("live", "stored")) {
            try {
                val r = gateway.call("session.list", JSONObject().put("scope", sc).put("limit", 60).put("picker", true), 15000)
                val arr = r.optJSONArray("sessions") ?: continue
                for (i in 0 until arr.length()) {
                    val o = arr.getJSONObject(i)
                    val id = o.os("session_id").ifEmpty { o.os("id") }
                    // 0 条消息、没标题没预览的已结束会话 = Dashboard 内嵌 TUI 重连留下的空壳，不进列表（自己的当前会话除外）
                    if (id.isEmpty() || all.containsKey(id)) continue
                    if (o.optInt("message_count") == 0 && o.os("title").isBlank() && o.os("preview").isBlank() && id != sessionId.value && sc == "stored") continue
                    all[id] = SessionRow(id, o.os("title"), o.os("preview"), o.optDouble("last_active_at", o.optDouble("started_at")),
                        o.optDouble("started_at"), o.optInt("message_count"), o.optBoolean("running"), o.os("cwd").ifEmpty { null })
                }
            } catch (e: Exception) { }
        }
        val out = all.values.sortedByDescending { it.lastActive }
        sessions.value = out
        return out
    }

    fun resume(sid: String) = scope.launch {
        bridgeSelection.value = null
        try {
            val snap = gateway.call("session.resume", JSONObject().put("session_id", sid), 30000)
            sessionId.value = sid; prefs.edit().putString("labLastSession", sid).apply()
            execGen = snap.optInt("execution_generation"); revision = snap.optInt("revision"); replayEpoch = snap.os("replay_epoch")
            val info = snap.optJSONObject("info")
            title.value = info?.os("title")?.takeIf { it.isNotBlank() } ?: sessions.value.firstOrNull { it.id == sid }?.title ?: "会话"
            cwd = info?.os("cwd")?.takeIf { it.isNotBlank() } ?: sessions.value.firstOrNull { it.id == sid }?.cwd
            renderSnapshot(snap)
            running.value = snap.optBoolean("running")
            snap.optJSONArray("prompts")?.let { arr -> for (i in 0 until arr.length()) renderPrompt(arr.getJSONObject(i)) }
            refreshSessions()
        } catch (e: Exception) { notice.value = "恢复会话失败：${e.message}" }
    }

    fun newChat() {
        bridgeSelection.value = null
        sessionId.value = null; prefs.edit().remove("labLastSession").apply()
        title.value = "新对话"; items.value = emptyList(); stream.value = null; running.value = false; execGen = 0; revision = 0
        tools.clear(); usage.value = ""; liveUsage.value = null; turns.value = emptyList(); streamTps.value = null
        artifacts.value = emptyList(); selectedArtifact.value = null; preview.value = PreviewState.None; toolArtifact.clear()
    }

    private fun renderSnapshot(snap: JSONObject) {
        val out = ArrayList<Item>(); tools.clear(); stream.value = null
        artifacts.value = emptyList(); toolArtifact.clear(); selectedArtifact.value = null; preview.value = PreviewState.None
        val msgs = snap.optJSONArray("messages") ?: JSONArray()
        val calls = HashMap<String, Pair<String, String>>()   // call_id → (工具名, 参数原文)
        for (i in 0 until msgs.length()) {
            val m = msgs.getJSONObject(i)
            when (m.os("role")) {
                "user" -> out += Item.User(bridgeDisplayText(m.os("display").ifEmpty {
                    m.os("text").ifEmpty { str(m.opt("content")) }
                }))
                "assistant" -> {
                    // 快照里工具调用挂在 assistant 行的 tool_calls 上（不是带 name 的 assistant 行）：参数里有文件路径的进产出物列表
                    val tcs = m.optJSONArray("tool_calls")
                    if (tcs != null) for (j in 0 until tcs.length()) {
                        val tc = tcs.optJSONObject(j)
                        if (tc != null) {
                            val id = tc.os("call_id").ifEmpty { tc.os("id") }
                            val name = tc.os("name"); val args = tc.os("arguments").ifEmpty { tc.os("args") }
                            calls[id] = name to args
                            addArtifact(name, args)?.let { toolArtifact[id] = it }
                        }
                    }
                    out += Item.Assistant(m.os("text").ifEmpty { str(m.opt("content")) }, m.os("reasoning"), false)
                }
                "tool" -> {
                    val id = m.os("tool_call_id").ifEmpty { "t$i" }
                    val name = m.os("tool_name").ifEmpty { m.os("name") }.ifEmpty { "tool" }
                    val content = str(m.opt("content"))
                    artifactFromResult(id, name, content)      // write_file 结果带 resolved_path，patch 结果带 diff
                    out += Item.Tool(id, name, calls[id]?.second ?: "", content.take(4000), null, true)
                }
            }
        }
        items.value = out
    }

    private fun renderPrompt(pr: JSONObject) {
        val pid = pr.os("prompt_id"); val gen = pr.optInt("execution_generation", execGen)
        if (items.value.any { it is Item.Clarify && it.promptId == pid || it is Item.Approval && it.promptId == pid }) return
        if (pr.os("kind") == "approval") {
            val card = Item.Approval(pid, gen, "需要你批准一个操作", pr.os("description"), pr.os("command"), null, strings(pr.optJSONArray("choices")).ifEmpty { listOf("once", "deny") })
            items.value = items.value + card
        } else {
            items.value = items.value + Item.Clarify(pid, gen, pr.os("question"), strings(pr.optJSONArray("choices")), pr.optBoolean("multi_select"))
        }
    }

    // ------------------------------------------------------------ 事件
    private suspend fun handleEvent(p: JSONObject) {
        val sid = p.os("session_id"); val type = p.os("type"); val pl = p.optJSONObject("payload") ?: JSONObject()
        val mine = sid == sessionId.value
        if (mine && p.has("execution_generation")) execGen = p.optInt("execution_generation")
        when (type) {
            "gateway.ready" -> {}
            "sessions.changed" -> { refreshSessions() }
            "session.info" -> if (mine) {
                val r = pl.optBoolean("running"); val pending = pl.optJSONArray("pending")?.length() ?: 0
                running.value = r
                if (!r && pending == 0) stream.value = null
            }
            "message.start" -> if (mine) { stream.value = Item.Assistant(streaming = true); running.value = true; turnStart() }
            "thinking.delta", "reasoning.delta" -> if (mine) {
                val s = stream.value ?: Item.Assistant(streaming = true).also { stream.value = it }
                val t = pl.os("text"); if (t.isNotEmpty()) { s.reasoning += t; stream.value = s.copy() }
            }
            "message.delta" -> if (mine) {
                val s = stream.value ?: Item.Assistant(streaming = true).also { stream.value = it }
                val t = pl.os("text"); val off = pl.optInt("offset", -1)
                val cur = s.text
                s.text = if (off in 0..cur.length) cur.substring(0, off) + t + cur.substring((off + t.length).coerceAtMost(cur.length)) else cur + t
                stream.value = s.copy(); streamTick(t.length)
            }
            "message.complete" -> if (mine) {
                pl.optJSONObject("usage")?.let { applyUsage(it, finalTurn = true) }
                val text = str(pl.opt("text")).ifEmpty { stream.value?.text ?: "" }
                val s = stream.value ?: Item.Assistant(streaming = true)
                s.text = text; s.streaming = false
                items.value = items.value + s; stream.value = null; running.value = false
                refreshSessions()
            }
            "tool.start" -> if (mine) {
                val args = pl.os("args_text").ifEmpty { str(pl.opt("args")).ifEmpty { pl.os("preview").ifEmpty { pl.os("context") } } }
                val row = Item.Tool(pl.os("tool_id"), pl.os("name").ifEmpty { "tool" }, args)
                addArtifact(pl.os("name"), args)?.let { toolArtifact[row.toolId] = it }
                tools[row.toolId] = items.value.size; items.value = items.value + row
            }
            "tool.complete" -> if (mine) {
                val idx = tools[pl.os("tool_id")] ?: return
                val list = items.value.toMutableList(); val old = list[idx] as? Item.Tool ?: return
                val res = pl.os("result_text").ifEmpty { pl.os("summary") }.ifEmpty { str(pl.opt("result")) }
                list[idx] = old.copy(result = res.take(4000), duration = if (pl.has("duration_s")) pl.optDouble("duration_s") else null, done = true)
                artifactFromResult(pl.os("tool_id"), old.name, res)
                items.value = list
            }
            "session.usage" -> if (mine) (pl.optJSONObject("usage") ?: pl).let { applyUsage(it, finalTurn = false) }
            "clarify.request" -> if (mine) items.value = items.value + Item.Clarify(pl.os("prompt_id"), pl.optInt("execution_generation", execGen), pl.os("question"), strings(pl.optJSONArray("choices")), pl.optBoolean("multi_select"))
            "approval.request" -> if (mine) {
                val kind = pl.os("kind").ifEmpty { "command" }
                val t = if (kind == "access") "请求访问文件夹" else if (kind == "network") "请求访问网络" else "需要你批准一个操作"
                val body = when (kind) { "access" -> pl.os("path") + (if (pl.has("access")) "（${if (pl.os("access") == "read") "只读" else "读写"}）" else ""); "network" -> pl.os("host") + " " + pl.os("label"); else -> pl.os("description") }
                items.value = items.value + Item.Approval(pl.os("prompt_id"), pl.optInt("execution_generation", execGen), t, body.trim(), pl.os("command"), pl.os("risk"), strings(pl.optJSONArray("choices")).ifEmpty { listOf("once", "deny") })
            }
            "clarify.settled", "approval.settled" -> {
                val pid = pl.os("prompt_id")
                items.value = items.value.map { it -> when (it) { is Item.Clarify -> if (it.promptId == pid) it.copy(answered = true) else it; is Item.Approval -> if (it.promptId == pid) it.copy(answered = true) else it; else -> it } }
            }
            "request.cancel" -> items.value = items.value.filterNot { it is Item.Clarify && it.promptId == pl.os("prompt_id") || it is Item.Approval && it.promptId == pl.os("prompt_id") }
        }
    }

    // ------------------------------------------------------------ 发送 / 斜杠路由
    /** write_file / patch / 图片生成这类工具碰过的文件进产出物列表（同一路径只留最新一条，新建→修改会升级成“修改”） */
    fun addArtifact(tool: String, argsJson: String): String? {
        val t = tool.lowercase()
        if (!(t.contains("write") || t.contains("patch") || t.contains("image") || t.contains("create_file") || t.contains("edit_file") || t.contains("save_file"))) return null
        val o = try { JSONObject(argsJson.trim()) } catch (e: Exception) { return null }
        val raw = listOf("path", "file_path", "output_path", "filename", "save_path").firstOrNull { o.has(it) && !o.isNull(it) }?.let { o.os(it) }?.trim()
        if (raw.isNullOrEmpty() || raw.contains("\n")) return null
        val path = if (raw.startsWith("/")) raw else (cwd ?: HOME).trimEnd('/') + "/" + raw
        val edit = t.contains("patch") || t.contains("edit")
        val prev = artifacts.value.firstOrNull { it.path == path }
        val op = when { edit -> "修改"; prev != null -> prev.op; else -> "新建" }
        artifacts.value = artifacts.value.filterNot { it.path == path } + Artifact(path, op, tool, diff = prev?.diff ?: "")
        return path
    }

    /** 工具结果里找产出物：write_file 回 {resolved_path}，patch 回 {diff}；结果不是 JSON 就当 diff 文本试 */
    fun artifactFromResult(id: String, tool: String, content: String) {
        val o = try { JSONObject(content.trim()) } catch (e: Exception) { null }
        if (o == null) { setArtifactDiff(id, tool, content); return }
        val p = o.os("resolved_path").ifEmpty { o.os("path") }.trim()
        if (p.startsWith("/")) {
            if (artifacts.value.none { it.path == p }) artifacts.value = artifacts.value + Artifact(p, if (tool.lowercase().contains("patch")) "修改" else "新建", tool)
            toolArtifact[id] = p
        }
        val d = o.os("diff")
        if (d.isNotBlank()) {
            val target = toolArtifact[id] ?: return
            artifacts.value = artifacts.value.map { if (it.path == target) it.copy(diff = d.take(30000)) else it }
        }
    }

    /** patch 类工具的结果是一段 unified diff，挂到对应产出物上，右栏的「变更」页签用 */
    fun setArtifactDiff(toolId: String, tool: String, content: String) {
        if (content.length < 12 || !(content.contains("@@") || content.contains("\n+") || content.contains("\n-") || content.startsWith("***"))) return
        val path = toolArtifact[toolId] ?: toolArtifact.values.lastOrNull { tool.lowercase().contains("patch") } ?: return
        artifacts.value = artifacts.value.map { if (it.path == path) it.copy(diff = content.take(30000)) else it }
    }

    fun selectArtifact(a: Artifact) { selectedArtifact.value = a }

    /** App 没权限直接读 Termux 的文件：走侧车 GET /preview?path=&token=（侧车限制在 Termux home 内、不碰 secrets） */
    fun loadPreview(a: Artifact, wantDiff: Boolean) = scope.launch {
        val config = config ?: return@launch
        if (wantDiff) { preview.value = PreviewState.Text(a.diff, false); return@launch }
        val url = config.httpBase + "/preview?path=" + URLEncoder.encode(a.path, "UTF-8") + "&token=" + URLEncoder.encode(config.token, "UTF-8")
        if (!a.isImage && !a.isHtml) previewCache[a.path]?.let { preview.value = PreviewState.Text(it, false); return@launch }
        preview.value = PreviewState.Loading
        try {
            val resp = withContext(Dispatchers.IO) { gateway.http.newCall(okhttp3.Request.Builder().url(url).build()).execute() }
            val bytes = withContext(Dispatchers.IO) { resp.body?.bytes() ?: ByteArray(0) }
            val trunc = resp.header("X-Truncated") == "1"
            resp.close()
            if (!resp.isSuccessful) { preview.value = PreviewState.Error("读取失败：HTTP ${resp.code}"); return@launch }
            if (a.isHtml) {
                // Never hand a token-bearing sidecar URL to the document.
                preview.value = PreviewState.Html(String(bytes, Charsets.UTF_8))
            } else if (a.isImage) {
                val bmp = BitmapFactory.decodeByteArray(bytes, 0, bytes.size)
                preview.value = if (bmp != null) PreviewState.Image(bmp) else PreviewState.Error("图片解码失败")
            } else {
                val text = String(bytes, Charsets.UTF_8)
                previewCache[a.path] = text; if (previewCache.size > 8) previewCache.remove(previewCache.keys.first())
                preview.value = PreviewState.Text(text, trunc)
            }
        } catch (_: Exception) { preview.value = PreviewState.Error("读取侧车预览失败") }
    }

    /** 产出物路径复制到剪贴板（App 没权限把 Termux 的文件交给别的应用打开） */
    fun openExternal(a: Artifact?) {
        a ?: return
        try {
            ctx.getSystemService(android.content.ClipboardManager::class.java).setPrimaryClip(android.content.ClipData.newPlainText("path", a.path))
            notice.value = "路径已复制：${a.path}"
        } catch (e: Exception) { notice.value = "复制失败：${e.message}" }
    }

    private suspend fun ensureSession(firstText: String): String {
        sessionId.value?.let { return it }
        val t = firstText.replace(Regex("\\s+"), " ").trim().take(24).ifEmpty { "新对话" }
        val snap = gateway.call("session.create", JSONObject().put("source", "tui").put("client", JSONObject().put("name", "hermes-pad-chat").put("version", "0.4.2-bridge")).put("title", t), 30000)
        val id = snap.os("session_id"); sessionId.value = id; prefs.edit().putString("labLastSession", id).apply()
        execGen = snap.optInt("execution_generation"); revision = snap.optInt("revision"); replayEpoch = snap.os("replay_epoch")
        snap.optJSONObject("info")?.os("cwd")?.let { cwd = it }
        title.value = t; refreshSessions(); return id
    }

    fun send(raw: String) = scope.launch {
        val text = raw.trim(); if (text.isEmpty() || running.value) return@launch
        notice.value = null
        if (text.startsWith("/")) runSlash(text) else {
            submit(bridgeSelection.routeMessage(text), text)
        }
    }

    private suspend fun submit(text: String, display: String?) {
        items.value = items.value + Item.User(display ?: text, display?.let { text })
        try {
            val sid = ensureSession(display ?: text)
            val p = JSONObject().put("session_id", sid).put("text", text).put("submission_id", "pad-" + UUID.randomUUID())
            val rec = gateway.call("prompt.submit", p, 30000)
            if (rec.has("voice_stopped")) { notice.value = "语音会话已结束"; return }
            running.value = true; refreshSessions()
        } catch (e: Exception) { running.value = false; notice.value = "发送失败：${e.message}" }
    }

    fun interrupt() = scope.launch {
        val sid = sessionId.value ?: return@launch
        try { gateway.call("session.interrupt", JSONObject().put("session_id", sid).put("execution_generation", execGen), 15000) } catch (e: Exception) { notice.value = "停止失败：${e.message}" }
    }

    /** 斜杠路由，照桌面端 use-prompt-actions/slash.ts 的骨架：本地命令 → slash.exec → 4018 回落 command.dispatch → skill 结果作为一轮提交 */
    private suspend fun runSlash(command: String) {
        val noSlash = command.trimStart('/')
        val parts = noSlash.split(" ", limit = 2)
        val name = parts[0].lowercase(); val arg = parts.getOrNull(1)?.trim() ?: ""
        when (name) {
            "new", "reset", "clear" -> { newChat(); return }
            "stop" -> { interrupt(); return }
            "model" -> { if (arg.isBlank()) { sheet.value = "model"; loadModelOptions() } else switchModelByName(arg); return }   // 共享网关的 slash.exec 不认 /model（4001 unsupported_command），走 session.mutate
            "cron" -> if (arg.isBlank()) { sheet.value = "cron"; refreshCron(); return }
            "skills", "skill" -> if (arg.isBlank()) { sheet.value = "skills"; loadSkills(); return }
            "rename" -> { if (arg.isBlank()) { notice.value = "用法：/rename 新标题" } else rename(arg); return }
        }
        try {
            val sid = ensureSession(command)
            val r = try {
                gateway.call("slash.exec", JSONObject().put("session_id", sid).put("command", noSlash), 120000)
            } catch (e: RpcException) {
                // 不支持的命令再试 command.dispatch（bundle/插件命令）；它也不认就保留 slash.exec 的真实错误
                if (e.code != 4001 && e.code != 4018) { items.value = items.value + Item.User(command) + Item.Info("/${name}: ${e.message}", error = true); return }
                try { gateway.call("command.dispatch", JSONObject().put("session_id", sid).put("name", name).put("arg", arg), 120000) }
                catch (e2: Exception) { items.value = items.value + Item.User(command) + Item.Info("/${name}: ${e.message}", error = true); return }
            }
            if (name == "model" && r.optBoolean("confirm_required")) { pendingModelConfirm.value = r.put("_cmd", noSlash); return }
            handleDispatch(name, r, command)
        } catch (e: Exception) { items.value = items.value + Item.User(command) + Item.Info("/${name}: ${e.message}", error = true) }
    }

    /** /model <名称> 或 /model <provider>/<名称>：按 model.options 找到所属 provider，再 session.mutate（受保护模型会弹确认） */
    fun switchModelByName(specIn: String) = scope.launch {
        val sid = sessionId.value ?: run { notice.value = "先发一条消息建立会话，再切模型"; return@launch }
        val spec = specIn.trim()
        items.value = items.value + Item.User("/model $spec")
        try {
            if (modelProviders.value == null) modelProviders.value = gateway.call("model.options", JSONObject(), 30000).optJSONArray("providers")
            val arr = modelProviders.value ?: JSONArray()
            var provider = ""; var model = spec
            if ("/" in spec) { provider = spec.substringBefore("/"); model = spec.substringAfter("/") }
            else outer@ for (i in 0 until arr.length()) {
                val p = arr.getJSONObject(i); val ms = p.optJSONArray("models") ?: JSONArray()
                for (j in 0 until ms.length()) if (ms.optString(j) == model) { provider = p.os("slug").ifEmpty { p.os("name") }; break@outer }
            }
            val pl = JSONObject().put("model", model); if (provider.isNotBlank()) pl.put("provider", provider)
            val p = JSONObject().put("session_id", sid).put("request_id", UUID.randomUUID().toString()).put("expected_revision", revision)
                .put("expected_generation", execGen).put("operation", "model").put("payload", pl)
            val r = gateway.call("session.mutate", p, 60000)
            if (r.has("confirmation_required")) pendingModelConfirm.value = r
            else { applyMutate(r); items.value = items.value + Item.Info("模型已切换：$model" + if (provider.isNotBlank()) "（$provider）" else "") }
            loadModelOptions()
        } catch (e: Exception) { items.value = items.value + Item.Info("/model: ${e.message}", error = true) }
    }

    private suspend fun handleDispatch(name: String, r: JSONObject, command: String) {
        val type = r.os("type")
        // 用户气泡在这里统一加（skill/send 走 submit() 时会自己加，避免出现两个一样的气泡）
        if (type != "skill" && type != "send") items.value = items.value + Item.User(command)
        when (type) {
            "exec", "plugin" -> items.value = items.value + Item.Info(r.os("output").ifEmpty { "(no output)" })
            "alias" -> runSlash("/${r.os("target")}")
            "prefill" -> notice.value = "已填入输入框：${r.os("notice")}"
            "skill", "send" -> {
                val message = r.os("message").trim()
                if (message.isEmpty()) { items.value = items.value + Item.Info("/${name}: skill payload missing message", error = true); return }
                r.os("notice").takeIf { it.isNotBlank() }?.let { items.value = items.value + Item.Info(it) }
                // 技能消息里 [IMPORTANT…] 的脚手架不展示，用户气泡只显示用户敲的 /skill args
                submit(message, command)
            }
            else -> if (r.has("confirmation_required")) {
                pendingModelConfirm.value = r
            } else items.value = items.value + Item.Info(r.os("output").ifEmpty { r.toString(2) })
        }
    }

    /** /model 的受保护目标确认：slash.exec 路径带 confirm_expensive_model 重跑；session.mutate 路径带 confirm 令牌 */
    fun confirmModel(confirm: Boolean) = scope.launch {
        val r = pendingModelConfirm.value ?: return@launch; pendingModelConfirm.value = null
        if (!confirm) { items.value = items.value + Item.Info("已取消切换模型", mono = false); return@launch }
        try {
            if (r.has("_cmd")) {
                val out = gateway.call("slash.exec", JSONObject().put("session_id", sessionId.value).put("command", r.os("_cmd")).put("confirm_expensive_model", true), 60000)
                items.value = items.value + Item.Info(out.os("output").ifEmpty { "/model: 已切换" })
            } else {
                val p = JSONObject().put("session_id", sessionId.value).put("request_id", UUID.randomUUID().toString()).put("expected_revision", revision)
                    .put("expected_generation", execGen).put("operation", "model")
                    .put("payload", JSONObject().put("model", r.os("model")).put("confirm", r.os("confirm")))
                val out = gateway.call("session.mutate", p, 60000)
                applyMutate(out)
                items.value = items.value + Item.Info("模型已切换：${r.os("model")}", mono = false)
            }
            loadModelOptions()
        } catch (e: Exception) { items.value = items.value + Item.Info("切换失败：${e.message}", error = true) }
    }

    // ------------------------------------------------------------ 追问 / 审批
    fun respondClarify(c: Item.Clarify, answer: String) = scope.launch {
        try {
            gateway.call("clarify.respond", JSONObject().put("session_id", sessionId.value).put("execution_generation", c.gen).put("prompt_id", c.promptId).put("answer", answer), 20000)
            items.value = items.value.map { if (it is Item.Clarify && it.promptId == c.promptId) it.copy(answered = true, answer = answer.ifEmpty { "跳过" }) else it }
        } catch (e: Exception) { notice.value = "回答失败：${e.message}" }
    }

    fun respondApproval(a: Item.Approval, choice: String) = scope.launch {
        try {
            gateway.call("approval.respond", JSONObject().put("session_id", sessionId.value).put("execution_generation", a.gen).put("prompt_id", a.promptId).put("choice", choice), 20000)
            items.value = items.value.map { if (it is Item.Approval && it.promptId == a.promptId) it.copy(answered = true, choice = choice) else it }
        } catch (e: Exception) { notice.value = "提交失败：${e.message}" }
    }

    // ------------------------------------------------------------ 补全：/ 命令与技能、@ 提及
    suspend fun completeSlash(text: String): List<Completion> = try {
        // 不带 cwd：恢复出来的会话一带 cwd 服务端就 invalid_params（实测打开旧对话后 / 菜单就空了），session_id 足够定作用域
        val p = JSONObject().put("text", text)
        sessionId.value?.let { p.put("session_id", it) }
        val arr = gateway.call("complete.slash", p, 8000).optJSONArray("items") ?: JSONArray()
        val all = (0 until arr.length()).map { val o = arr.getJSONObject(it); Completion(o.os("text"), o.os("display"), o.os("meta"), o.os("kind"), if (o.has("replace_from")) o.optInt("replace_from") else 1) }
        all.filter { it.kind == "skill" } + all.filter { it.kind != "skill" }     // 技能排前面：按 / 先看到能用上的技能
    } catch (e: Exception) { android.util.Log.w("HermesChat", "complete.slash failed: ${e::class.java.simpleName}: ${e.message}"); emptyList() }

    /** @ 引用：complete.path 以会话的 cwd 为根（没有会话时服务端直接回空），所以新对话里先 ensureSession 再问。 */
    suspend fun completePath(word: String): List<Completion> = try {
        if (sessionId.value == null) ensureSession("新对话")
        val p = JSONObject().put("word", word).put("session_id", sessionId.value ?: "").put("cwd", cwd ?: HOME)
        val arr = gateway.call("complete.path", p, 8000).optJSONArray("items") ?: JSONArray()
        (0 until arr.length()).map { val o = arr.getJSONObject(it); Completion(o.os("text"), o.os("display").ifEmpty { o.os("text") }, o.os("meta"), "path", 0) }
    } catch (e: Exception) { emptyList() }

    fun loadSkills() = scope.launch {
        val all = completeSlash("/")
        skillList.value = all.filter { it.kind == "skill" }
        if (skillList.value.isEmpty()) skillList.value = completeSlash("/").filter { it.kind == "skill" || it.display.startsWith("/") }
    }

    fun loadHelp() = scope.launch {
        try {
            val r = gateway.call("commands.catalog", JSONObject(), 15000)
            val pairs = r.optJSONArray("pairs") ?: JSONArray()
            helpPairs.value = (0 until pairs.length()).map { pairs.getJSONArray(it).let { it.optString(0) to it.optString(1) } }
        } catch (e: Exception) { }
    }

    // ------------------------------------------------------------ 用量 / 速度
    fun openUsage() { sheet.value = "usage"; loadUsageHistory(); loadContextBreakdown() }

    private fun turnStart() { turnStartMs = System.currentTimeMillis(); turnChars = 0; marks.clear(); streamTps.value = null }

    /** 流式输出时按字符数折算实时 t/s：比例用上一轮「字符数 / 输出 tokens」校准（默认 3 字符/token） */
    private fun streamTick(n: Int) {
        if (turnStartMs == 0L) turnStart()
        turnChars += n
        val now = System.currentTimeMillis(); marks += now to turnChars
        while (marks.size > 2 && now - marks.first().first > 4000) marks.removeAt(0)
        val first = marks.first(); val dt = (now - first.first) / 1000.0
        if (dt >= 0.8 && marks.size >= 3) streamTps.value = Math.round((turnChars - first.second) / charsPerTok / dt * 10.0) / 10.0
    }

    private fun turnDone(outDelta: Int) {
        val dur = System.currentTimeMillis() - turnStartMs
        if (outDelta > 0 && dur > 600) { lastTurnTps = outDelta * 1000.0 / dur; if (turnChars > 200) charsPerTok = (turnChars.toDouble() / outDelta).coerceIn(1.0, 6.0) }
        streamTps.value = null; turnStartMs = 0
    }

    /** 累计计数器 → 当前会话用量；一轮结束时用差值记一条逐轮用量 */
    private fun applyUsage(o: JSONObject, finalTurn: Boolean) {
        val nu = LiveUsage.from(o); val prev = liveUsage.value
        if (finalTurn && prev != null) {
            val dIn = nu.input - prev.input; val dOut = nu.output - prev.output; val dRe = nu.reasoning - prev.reasoning
            if (dOut > 0 || dIn > 0) {
                turnDone(dOut.coerceAtLeast(0))
                turns.value = (turns.value + TurnUsage(System.currentTimeMillis(), dIn.coerceAtLeast(0), dOut.coerceAtLeast(0), dRe.coerceAtLeast(0), nu.contextUsed, nu.contextMax, lastTurnTps, nu.calls)).takeLast(60)
                scope.launch { loadUsageHistory() }
            }
        }
        liveUsage.value = nu
        usage.value = buildString { append(nu.model); if (nu.input > 0) append("  in ").append(Fmt.tok(nu.input)); if (nu.output > 0) append("  out ").append(Fmt.tok(nu.output)); if (nu.contextMax > 0) append("  ctx ").append(nu.contextPercent).append('%') }
    }

    fun loadUsageHistory(days: Int = 30) = scope.launch(kotlinx.coroutines.Dispatchers.IO) {
        val config = config ?: return@launch
        try {
            val url = config.httpBase + "/usage?days=" + days + "&token=" + URLEncoder.encode(config.token, "UTF-8")
            val txt = gateway.http.newCall(okhttp3.Request.Builder().url(url).build()).execute().use { check(it.isSuccessful); checkNotNull(it.body).string() }
            val arr = JSONObject(txt).optJSONArray("sessions") ?: JSONArray()
            usageHistory.value = UsageHistory(days, (0 until arr.length()).map { UsageRow.from(arr.getJSONObject(it)) }); usageError.value = null
        } catch (_: Exception) { usageError.value = "读取侧车用量历史失败" }
    }

    /** 上下文分类（系统提示 / 工具定义 / 技能 / 对话…）：只有网关里活着的会话才有 */
    fun loadContextBreakdown() = scope.launch {
        val sid = sessionId.value ?: return@launch
        try {
            val r = gateway.call("session.context_breakdown", JSONObject().put("session_id", sid), 20000)
            val cats = r.optJSONArray("categories") ?: JSONArray()
            ctxBreakdown.value = (0 until cats.length()).map { cats.getJSONObject(it).let { c -> c.os("label").ifEmpty { c.os("id") } to c.optInt("tokens") } }.filter { it.second > 0 }
            ctxMeta.value = r
        } catch (e: Exception) { ctxBreakdown.value = null; ctxMeta.value = null }
    }

    // ------------------------------------------------------------ 模型
    fun loadModelOptions() = scope.launch {
        try { modelProviders.value = gateway.call("model.options", JSONObject(), 30000).optJSONArray("providers") } catch (e: Exception) { notice.value = "读取模型列表失败：${e.message}" }
    }

    fun pickModel(model: String, provider: String) = scope.launch {
        val sid = sessionId.value
        try {
            if (sid == null) { notice.value = "先发一条消息建立会话，再切模型"; return@launch }
            val p = JSONObject().put("session_id", sid).put("request_id", UUID.randomUUID().toString()).put("expected_revision", revision)
                .put("expected_generation", execGen).put("operation", "model").put("payload", JSONObject().put("model", model).put("provider", provider))
            val r = gateway.call("session.mutate", p, 60000)
            if (r.has("confirmation_required")) pendingModelConfirm.value = r
            else { applyMutate(r); items.value = items.value + Item.Info("模型已切换：$model", mono = false) }
            sheet.value = null; loadModelOptions()
        } catch (e: Exception) { notice.value = "切换失败：${e.message}" }
    }

    // ------------------------------------------------------------ 定时任务（cron.manage）
    fun refreshCron() = scope.launch {
        try {
            val r = gateway.call("cron.manage", JSONObject().put("action", "list").put("include_disabled", true), 30000)
            val arr = r.optJSONArray("jobs") ?: JSONArray()
            cronJobs.value = (0 until arr.length()).map { CronJob(arr.getJSONObject(it)) }
        } catch (e: Exception) { notice.value = "读取定时任务失败：${e.message}" }
    }

    fun cronAdd(name: String, schedule: String, prompt: String) = scope.launch {
        try {
            val r = gateway.call("cron.manage", JSONObject().put("action", "add").put("name", name).put("schedule", schedule).put("prompt", prompt), 60000)
            if (!r.optBoolean("success", true)) notice.value = "创建失败：${r.os("error")}" else notice.value = "已创建定时任务「$name」"
            refreshCron()
        } catch (e: Exception) { notice.value = "创建失败：${e.message}" }
    }

    fun cronAction(action: String, id: String) = scope.launch {
        try { val r = gateway.call("cron.manage", JSONObject().put("action", action).put("name", id), 30000); r.optString("error")?.takeIf { it.isNotBlank() && it != "null" }?.let { notice.value = "定时任务：$it" }; refreshCron() } catch (e: Exception) { notice.value = "操作失败：${e.message}" }
    }

    // ------------------------------------------------------------ 会话管理（session.mutate）
    /** mutate 成功后 revision 和 execution_generation 都会变，两个都要跟上（只更新 revision 的话下次 mutate 报 stale_generation） */
    private fun applyMutate(out: JSONObject) { revision = out.optInt("revision", revision); execGen = out.optInt("execution_generation", execGen) }

    fun rename(t: String) = scope.launch {
        val sid = sessionId.value ?: return@launch
        try {
            val r = gateway.call("session.mutate", JSONObject().put("session_id", sid).put("request_id", UUID.randomUUID().toString()).put("expected_revision", revision).put("expected_generation", execGen)
                .put("operation", "rename").put("payload", JSONObject().put("title", t)), 30000)
            applyMutate(r); title.value = t; items.value = items.value + Item.Info("已重命名：$t", mono = false); refreshSessions()
        } catch (e: Exception) { notice.value = "重命名失败：${e.message}" }
    }

    fun deleteSession(sid: String) = scope.launch {
        // delete 也要带当前的 revision/generation：服务端冲突时会在 error.data 里告诉正确值，拿它重试一次
        var rev = 0; var gen = 0
        try {
            for (attempt in 0 until 2) {
                try {
                    gateway.call("session.mutate", JSONObject().put("session_id", sid).put("request_id", UUID.randomUUID().toString()).put("expected_revision", rev).put("expected_generation", gen)
                        .put("operation", "delete").put("payload", JSONObject()), 30000)
                    break
                } catch (e: RpcException) {
                    val d = e.data
                    if (attempt == 0 && d != null && d.has("revision")) { rev = d.optInt("revision"); gen = d.optInt("execution_generation") } else throw e
                }
            }
        } catch (e: Exception) { notice.value = "删除失败：${e.message}" }
        if (sid == sessionId.value) newChat()
        refreshSessions()
    }

    companion object {
        const val HOME = "/data/data/com.termux/files/home"
        fun str(v: Any?): String = when (v) { null -> ""; is String -> v; else -> v.toString() }
        fun strings(a: JSONArray?): List<String> = if (a == null) emptyList() else (0 until a.length()).map { a.optString(it) }
        private fun Item.Assistant.copy() = Item.Assistant(text, reasoning, streaming)
    }
}
