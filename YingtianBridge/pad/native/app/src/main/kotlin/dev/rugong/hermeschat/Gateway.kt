package dev.rugong.hermeschat

import kotlinx.coroutines.*
import kotlinx.coroutines.flow.*
import okhttp3.*
import org.json.JSONArray
import org.json.JSONObject
import java.util.UUID
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.TimeUnit

/** optString 的安全版：Android 的 org.json 对 JSON null 会返回字符串 "null"（流式 delta 的 text:null 就把 "null" 拼进回复） */
internal fun JSONObject.os(k: String, def: String = ""): String = if (!has(k) || isNull(k)) def else optString(k, def)

class RpcException(val code: Int, message: String, val data: JSONObject? = null) : Exception(message) {
    val reason: String get() = data?.optString("reason") ?: (message ?: "")
}

sealed class Conn {
    data object Connecting : Conn()
    data object Connected : Conn()
    data class Disconnected(val reason: String) : Conn()
}

/**
 * hermes-gateway-v1 客户端：换行分隔 JSON-RPC 2.0 over WebSocket（经侧车代理，侧车替我们连 owner 的 /api/ws）。
 * 事件统一以 params 的 JSONObject 发到 [events]（type/session_id/payload/execution_generation/seq…）；
 * 规范路径上 clarify/approval 也是事件（clarify.request / approval.request），答案走 clarify.respond / approval.respond。
 */
class Gateway(private val scope: CoroutineScope) {
    val conn = MutableStateFlow<Conn>(Conn.Disconnected("未连接"))
    val events = MutableSharedFlow<JSONObject>(extraBufferCapacity = 1024)

    val http = OkHttpClient.Builder().proxy(java.net.Proxy.NO_PROXY).followRedirects(false).followSslRedirects(false).pingInterval(25, TimeUnit.SECONDS).readTimeout(0, TimeUnit.MILLISECONDS).build()   // 预览也用它拉侧车的 /preview
    @Volatile private var ws: WebSocket? = null
    private val pending = ConcurrentHashMap<Int, CompletableDeferred<JSONObject>>()
    private var nextId = 0
    private var url: String = ""
    var onReady: (suspend () -> Unit)? = null
    fun connect(config: Config) = connect(config.wsUrl)

    private fun connect(url: String) {
        disconnect()
        this.url = url
        conn.value = Conn.Connecting
        ws = http.newWebSocket(Request.Builder().url(url).build(), listener)
    }

    fun disconnect() {
        ws?.close(1000, "bye"); ws = null
        url = ""
        conn.value = Conn.Disconnected("已断开")
    }

    fun reconnectLater(ms: Long) {
        val original=ws
        scope.launch { delay(ms); if (ws===original && original!=null && url.isNotEmpty()) connect(url) }
    }

    suspend fun call(method: String, params: JSONObject = JSONObject(), timeoutMs: Long = 30000): JSONObject {
        val sock = ws ?: throw RpcException(-1, "未连接")
        if (conn.value !is Conn.Connected && method != "runtime.describe" && method != "client.capabilities") {
            // ready 之前只允许握手类调用
        }
        val id = synchronized(this) { ++nextId }
        val frame = JSONObject().put("jsonrpc", "2.0").put("id", id).put("method", method).put("params", params)
        val def = CompletableDeferred<JSONObject>()
        pending[id] = def
        withContext(Dispatchers.IO) { sock.send(frame.toString() + "\n") }
        val r = try { withTimeout(timeoutMs) { def.await() } } catch (e: TimeoutCancellationException) {
            pending.remove(id); throw RpcException(-2, "$method 超时")
        }
        val err = r.optJSONObject("error")
        if (err != null) throw RpcException(err.optInt("code", -3), err.optString("message", "error"), err.optJSONObject("data"))
        return r.optJSONObject("result") ?: JSONObject().also { it.put("_value", r.opt("result")) }
    }

    private val listener = object : WebSocketListener() {
        override fun onOpen(webSocket: WebSocket, response: Response) { if(webSocket===ws)conn.value = Conn.Connected }
        override fun onMessage(webSocket: WebSocket, text: String) {
            if(webSocket!==ws)return
            for (line in text.split("\n")) if (line.isNotBlank()) handle(line)
        }
        override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {
            if(webSocket!==ws)return
            pending.values.forEach { it.cancel() }; pending.clear()
            conn.value = Conn.Disconnected("无法连接本机侧车")
            reconnectLater(3000)
        }
        override fun onClosed(webSocket: WebSocket, code: Int, reason: String) {
            if(webSocket!==ws)return
            pending.values.forEach { it.cancel() }; pending.clear()
            conn.value = Conn.Disconnected("已断开")
            reconnectLater(2000)
        }
    }

    private fun handle(line: String) {
        val fr = try { JSONObject(line) } catch (e: Exception) { return }
        if (fr.has("id") && (fr.has("result") || fr.has("error"))) {
            val id = fr.optInt("id", -1)
            pending.remove(id)?.complete(fr)
            return
        }
        val method = fr.optString("method", "")
        if (method == "event") {
            val p = fr.optJSONObject("params") ?: return
            events.tryEmit(p)
            if (p.optString("type") == "gateway.ready") scope.launch { onReady?.invoke() }
            return
        }
        if (method.isNotEmpty() && fr.has("id")) {
            // 旧路径的服务端→客户端请求帧：本 App 不承载，回错误别让 agent 卡住
            val resp = JSONObject().put("jsonrpc", "2.0").put("id", fr.get("id"))
                .put("error", JSONObject().put("code", -32601).put("message", "unsupported by hermes-pad-chat"))
            ws?.send(resp.toString() + "\n")
        }
    }
}

// ------------------------------------------------------------------ 会话与消息模型

data class SessionRow(val id: String, val title: String, val preview: String, val lastActive: Double, val startedAt: Double,
                      val count: Int, val running: Boolean, val cwd: String?)

sealed class Item {
    val id: String = UUID.randomUUID().toString()
    data class User(val text: String, val display: String? = null) : Item()
    class Assistant(var text: String = "", var reasoning: String = "", var streaming: Boolean = false) : Item()
    data class Tool(val toolId: String, val name: String, val args: String, var result: String = "", var duration: Double? = null, var done: Boolean = false) : Item()
    data class Info(val text: String, val mono: Boolean = true, val error: Boolean = false) : Item()
    data class Clarify(val promptId: String, val gen: Int, val question: String, val choices: List<String>, val multi: Boolean,
                       var answered: Boolean = false, var answer: String? = null) : Item()
    data class Approval(val promptId: String, val gen: Int, val title: String, val body: String, val command: String,
                        val risk: String?, val choices: List<String>, var answered: Boolean = false, var choice: String? = null) : Item()
}

data class Completion(val text: String, val display: String, val meta: String, val kind: String, val replaceFrom: Int)

/** 每个定时任务一行（cron.manage 的 job 字段按实际返回渲染，缺字段就空） */
data class CronJob(val raw: JSONObject) {
    val id: String get() = raw.optString("id").ifEmpty { raw.optString("name") }
    val name: String get() = raw.optString("name").ifEmpty { raw.optString("id") }
    val schedule: String get() = raw.optString("schedule").ifEmpty { raw.optString("cron") }
    val prompt: String get() = raw.optString("prompt").ifEmpty { raw.optString("prompt_preview") }
    val paused: Boolean get() = raw.optBoolean("paused") || raw.optBoolean("disabled") || !raw.optBoolean("enabled", true)
    val state: String get() = if (paused) "已暂停" else raw.optString("status").ifEmpty { "启用" }
    val next: String get() = raw.optString("next_run").ifEmpty { raw.optString("next_run_at") }
}
