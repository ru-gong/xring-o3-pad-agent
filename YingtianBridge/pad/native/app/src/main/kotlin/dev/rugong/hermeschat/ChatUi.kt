@file:OptIn(androidx.compose.material3.ExperimentalMaterial3Api::class, androidx.compose.foundation.layout.ExperimentalLayoutApi::class)

package dev.rugong.hermeschat

import android.content.Context
import androidx.compose.foundation.background
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.foundation.gestures.detectVerticalDragGestures
import androidx.compose.foundation.gestures.scrollBy
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.Send
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.luminance
import androidx.compose.ui.input.key.*
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.TextFieldValue
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlin.math.roundToInt

val Dark = darkColorScheme(
    primary = Color(0xFF8AB4F8), onPrimary = Color(0xFF002B54), secondary = Color(0xFFB8C4DC),
    background = Color(0xFF111318), onBackground = Color(0xFFE6E8EE), surface = Color(0xFF111318), onSurface = Color(0xFFE6E8EE),
    surfaceVariant = Color(0xFF1F232C), onSurfaceVariant = Color(0xFFAAB0BD), surfaceContainer = Color(0xFF171A21),
    surfaceContainerHigh = Color(0xFF1F232C), error = Color(0xFFEF5350), outlineVariant = Color(0xFF2A2F3A)
)

/** 浅色方案：顶栏 ◐ 在深浅色之间切，记在 SharedPreferences */
val Light = lightColorScheme(
    primary = Color(0xFF1F6FD0), onPrimary = Color.White, secondary = Color(0xFF4B5563),
    background = Color(0xFFF6F7F9), onBackground = Color(0xFF16181D), surface = Color(0xFFFFFFFF), onSurface = Color(0xFF16181D),
    surfaceVariant = Color(0xFFE4E7EC), onSurfaceVariant = Color(0xFF59606E), surfaceContainer = Color(0xFFEEF0F3),
    surfaceContainerHigh = Color(0xFFE6E9EE), error = Color(0xFFB3261E), outlineVariant = Color(0xFFCBD0D8)
)

/**
 * 三栏工作区（参考 Codex 桌面版）：左 = 侧栏（对话 / 定时任务 / 技能 / 命令），中 = 对话，右 = 产出物预览。
 * 横屏三栏并排，分隔条可拖、两栏可收起，宽度记在 SharedPreferences；竖屏时侧栏 / 预览以浮层打开。
 */
@Composable
fun ChatApp(vm: ChatController) {
    run {
        val ctx = LocalContext.current
        val prefs = remember { ctx.getSharedPreferences("hermes", Context.MODE_PRIVATE) }
        val density = LocalDensity.current
        var dark by remember { mutableStateOf(prefs.getBoolean("dark", true)) }
        MaterialTheme(colorScheme = if (dark) Dark else Light) {
        var sidebarW by remember { mutableFloatStateOf(prefs.getFloat("sidebarW", 280f)) }
        var rightW by remember { mutableFloatStateOf(prefs.getFloat("rightW", 380f)) }
        var sidebarOn by remember { mutableStateOf(prefs.getBoolean("sidebarOn", true)) }
        var rightOn by remember { mutableStateOf(prefs.getBoolean("rightOn", true)) }
        var overlaySide by remember { mutableStateOf(false) }
        var overlayRight by remember { mutableStateOf(false) }
        fun save() { prefs.edit().putFloat("sidebarW", sidebarW).putFloat("rightW", rightW).putBoolean("sidebarOn", sidebarOn).putBoolean("rightOn", rightOn).apply() }
        val sheet by vm.sheet.collectAsState()
        val artifacts by vm.artifacts.collectAsState()
        // 根必须是 Surface（或提供 LocalContentColor）：Compose 的 Text 默认色是黑，不在 Surface 里就是暗底黑字
        Surface(modifier = Modifier.fillMaxSize(), color = MaterialTheme.colorScheme.background, contentColor = MaterialTheme.colorScheme.onBackground) {
        BoxWithConstraints(Modifier.fillMaxSize().statusBarsPadding().navigationBarsPadding()) {
            val wide = maxWidth >= 1100.dp                 // 横屏：三栏并排
            val sidePersistent = maxWidth >= 840.dp      // 竖屏（909dp）：侧栏也常驻，右栏改成浮层
            Row(Modifier.fillMaxSize()) {
                if (sidePersistent && sidebarOn) {
                    Sidebar(vm, Modifier.width(sidebarW.dp), onNewChat = { vm.newChat() })
                    DragHandle { dx -> sidebarW = (sidebarW + dx / density.density).coerceIn(200f, 460f); save() }
                }
                ChatColumn(vm, Modifier.weight(1f).fillMaxHeight(),
                    onToggleSidebar = { if (sidePersistent) { sidebarOn = !sidebarOn; save() } else overlaySide = true },
                    sidebarHidden = !(sidePersistent && sidebarOn),
                    onToggleRight = { if (wide) { rightOn = !rightOn; save() } else overlayRight = true },
                    rightOn = if (wide) rightOn else overlayRight,
                    artifacts = artifacts.size,
                    onToggleTheme = { dark = !dark; prefs.edit().putBoolean("dark", dark).apply() }, dark = dark)
                if (wide && rightOn) {
                    DragHandle { dx -> rightW = (rightW - dx / density.density).coerceIn(260f, 720f); save() }
                    PreviewPanel(vm, Modifier.width(rightW.dp), onClose = { rightOn = false; save() })
                }
            }
            if (!wide) {
                if (overlayRight) Box(Modifier.fillMaxSize().background(Color(0x99000000)).clickable { overlayRight = false }) {
                    Box(Modifier.align(Alignment.CenterEnd).fillMaxHeight().fillMaxWidth(0.86f)) { PreviewPanel(vm, Modifier.fillMaxSize(), onClose = { overlayRight = false }) }
                }
            }
            if (!sidePersistent) {
                if (overlaySide) Box(Modifier.fillMaxSize().background(Color(0x99000000)).clickable { overlaySide = false }) {
                    Box(Modifier.align(Alignment.CenterStart).fillMaxHeight()) { Sidebar(vm, Modifier.width(320.dp), onNewChat = { vm.newChat(); overlaySide = false }) }
                }
            }
        }
        }
        when (sheet) {
            "cron" -> CronSheet(vm)
            "model" -> ModelSheet(vm)
            "skills" -> SkillsSheet(vm)
            "help" -> HelpSheet(vm)
            "usage" -> UsageSheet(vm)
        }
        val confirm by vm.pendingModelConfirm.collectAsState()
        confirm?.let { r ->
            AlertDialog(onDismissRequest = { vm.confirmModel(false) },
                title = { Text("切换模型需要确认") },
                text = { Text(r.os("confirm_message").ifEmpty { "切换到 ${r.os("target_model").ifEmpty { r.os("model") }}？这个模型可能更贵或走不同的数据策略。" }) },
                confirmButton = { TextButton(onClick = { vm.confirmModel(true) }) { Text("确认切换") } },
                dismissButton = { TextButton(onClick = { vm.confirmModel(false) }) { Text("取消") } })
        }
        }
    }
}

/** 栏间分隔条：14dp 宽的拖动区，中间一条细线 */
@Composable
private fun DragHandle(onDx: (Float) -> Unit) {
    Box(Modifier.width(14.dp).fillMaxHeight().pointerInput(Unit) { detectHorizontalDragGestures { ch, dx -> ch.consume(); onDx(dx) } }, contentAlignment = Alignment.Center) {
        Box(Modifier.width(3.dp).fillMaxHeight(0.12f).background(MaterialTheme.colorScheme.outlineVariant, RoundedCornerShape(2.dp)))
    }
}

/** 中栏：顶栏 + 提示条 + 对话 + 输入框 */
@Composable
private fun ChatColumn(vm: ChatController, modifier: Modifier, onToggleSidebar: () -> Unit, sidebarHidden: Boolean, onToggleRight: () -> Unit, rightOn: Boolean, artifacts: Int, onToggleTheme: () -> Unit, dark: Boolean) {
    val title by vm.title.collectAsState()
    val conn by vm.conn.collectAsState()
    val running by vm.running.collectAsState()
    val notice by vm.notice.collectAsState()
    var macOpen by remember { mutableStateOf(false) }
    val route by vm.bridgeSelection.collectAsState()
    if (macOpen) BridgeSheet(vm) { macOpen = false }
    Column(modifier) {
        TopAppBar(
            title = { Column { Text(title, maxLines = 1, overflow = TextOverflow.Ellipsis, fontSize = 16.sp, fontWeight = FontWeight.SemiBold)
                Text(when (val c = conn) { is Conn.Connected -> "已连接"; is Conn.Connecting -> "连接中…"; is Conn.Disconnected -> c.reason } + (if (running) " · 运行中" else ""), fontSize = 11.sp, color = MaterialTheme.colorScheme.onSurfaceVariant) } },
            navigationIcon = { IconButton(onClick = onToggleSidebar) { Text(if (sidebarHidden) "»" else "«", fontSize = 22.sp) } },
            actions = {
                TextButton(onClick = { macOpen = true }, modifier = Modifier.semantics { contentDescription = "打开 Mac 工作台" }) { Text("Mac",fontSize = 13.sp) }
                TextButton(onClick = onToggleRight) { Text("▤ 预览" + if (artifacts > 0) " $artifacts" else "", fontSize = 13.sp, color = if (rightOn) MaterialTheme.colorScheme.primary else MaterialTheme.colorScheme.onSurfaceVariant) }
                TextButton(onClick = { vm.sheet.value = "model"; vm.loadModelOptions() }) { Text("模型", fontSize = 13.sp) }
                TextButton(onClick = { vm.sheet.value = "help"; vm.loadHelp() }) { Text("?", fontSize = 15.sp) }
                TextButton(onClick = onToggleTheme) { Text(if (dark) "◐" else "◑", fontSize = 16.sp) }
            },
            colors = TopAppBarDefaults.topAppBarColors(containerColor = MaterialTheme.colorScheme.background)
        )
        HorizontalDivider(color = MaterialTheme.colorScheme.outlineVariant)
        notice?.let { n ->
            Surface(color = MaterialTheme.colorScheme.surfaceContainerHigh, modifier = Modifier.fillMaxWidth()) {
                Row(Modifier.padding(horizontal = 12.dp, vertical = 6.dp), verticalAlignment = Alignment.CenterVertically) {
                    Text(n, fontSize = 13.sp, color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.weight(1f))
                    TextButton(onClick = { vm.notice.value = null }, contentPadding = PaddingValues(4.dp)) { Text("×", fontSize = 16.sp) }
                }
            }
        }
        route?.let { sel ->
            Row(verticalAlignment=Alignment.CenterVertically) {
                TextButton(onClick={macOpen=true}){ Text("Mac · "+sel.name+" · "+sel.modeTitle+if(sel.once)" · 仅下次" else " · 本会话") }
                TextButton(onClick={vm.bridgeSelection.value=null}){Text("取消")}
            }
        }
        Transcript(vm, Modifier.weight(1f))
        Composer(vm)
    }
}

/** 左栏：标题 / 搜索 / 新对话 / 定时任务·技能·命令 / 对话列表 / 用量 */
@Composable
private fun Sidebar(vm: ChatController, modifier: Modifier, onNewChat: () -> Unit) {
    val sessions by vm.sessions.collectAsState()
    val current by vm.sessionId.collectAsState()
    val conn by vm.conn.collectAsState()
    val usage by vm.usage.collectAsState()
    val scope = rememberCoroutineScope()
    var q by remember { mutableStateOf("") }
    Column(modifier.background(MaterialTheme.colorScheme.surfaceContainer)) {
        Row(Modifier.fillMaxWidth().height(56.dp).padding(start = 14.dp, end = 8.dp), verticalAlignment = Alignment.CenterVertically) {
            Text("Hermes", fontSize = 20.sp, fontWeight = FontWeight.Bold, color = MaterialTheme.colorScheme.primary, modifier = Modifier.weight(1f))
            Text(when (val c = conn) { is Conn.Connected -> "已连接"; is Conn.Connecting -> "连接中…"; is Conn.Disconnected -> "断开" }, fontSize = 11.sp, color = if (conn is Conn.Connected) Color(0xFF4CAF50) else MaterialTheme.colorScheme.error)
        }
        OutlinedTextField(q, { q = it }, placeholder = { Text("搜索对话", fontSize = 13.sp) }, modifier = Modifier.fillMaxWidth().padding(horizontal = 12.dp), singleLine = true,
            textStyle = androidx.compose.ui.text.TextStyle(fontSize = 14.sp, color = MaterialTheme.colorScheme.onBackground),
            colors = OutlinedTextFieldDefaults.colors(focusedBorderColor = MaterialTheme.colorScheme.primary, unfocusedBorderColor = MaterialTheme.colorScheme.outlineVariant, focusedContainerColor = MaterialTheme.colorScheme.surface, unfocusedContainerColor = MaterialTheme.colorScheme.surface))
        Button(onClick = onNewChat, modifier = Modifier.fillMaxWidth().padding(12.dp, 8.dp)) { Text("＋ 新对话") }
        Row(Modifier.padding(horizontal = 10.dp), horizontalArrangement = Arrangement.spacedBy(6.dp)) {
            AssistChip(onClick = { vm.sheet.value = "cron"; vm.refreshCron() }, label = { Text("⏱ 定时", fontSize = 12.sp) }, colors = AssistChipDefaults.assistChipColors(containerColor = MaterialTheme.colorScheme.surfaceContainerHigh, labelColor = MaterialTheme.colorScheme.onSurface))
            AssistChip(onClick = { vm.sheet.value = "skills"; vm.loadSkills() }, label = { Text("⚡ 技能", fontSize = 12.sp) }, colors = AssistChipDefaults.assistChipColors(containerColor = MaterialTheme.colorScheme.surfaceContainerHigh, labelColor = MaterialTheme.colorScheme.onSurface))
            AssistChip(onClick = { vm.sheet.value = "help"; vm.loadHelp() }, label = { Text("/ 命令", fontSize = 12.sp) }, colors = AssistChipDefaults.assistChipColors(containerColor = MaterialTheme.colorScheme.surfaceContainerHigh, labelColor = MaterialTheme.colorScheme.onSurface))
        }
        val list = if (q.isBlank()) sessions else sessions.filter { it.title.contains(q, true) || it.preview.contains(q, true) }
        Text("对话", fontSize = 11.sp, fontWeight = FontWeight.SemiBold, color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(start = 18.dp, top = 8.dp, bottom = 2.dp))
        LazyColumn(Modifier.weight(1f)) {
            items(list, key = { it.id }) { s ->
                val active = s.id == current
                Row(Modifier.fillMaxWidth().padding(horizontal = 6.dp, vertical = 1.dp), verticalAlignment = Alignment.CenterVertically) {
                    Box(Modifier.width(3.dp).height(if (active) 34.dp else 0.dp).background(MaterialTheme.colorScheme.primary, RoundedCornerShape(2.dp)))
                Column(Modifier.weight(1f).clipIf(active, MaterialTheme.colorScheme.surfaceContainerHigh).clickable { vm.resume(s.id) }.padding(10.dp, 8.dp)) {
                    Text(s.title.ifEmpty { s.preview.ifEmpty { "(无标题)" } }, maxLines = 1, overflow = TextOverflow.Ellipsis, fontSize = 14.sp, fontWeight = if (active) FontWeight.SemiBold else FontWeight.Normal)
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Text(rel(s.lastActive) + " · " + s.count + " 条" + if (s.running) " · 运行中" else "", fontSize = 12.sp, color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.weight(1f))
                        // 必须二次确认：此前一键直删，误触后列表上移、下一行滑到手指下面会连环误删
                        //（2026-12-12 三条历史对话就是这样丢的，只能靠 SQLite 空闲页取证部分找回）。
                        var confirmDelete by remember(s.id) { mutableStateOf(false) }
                        TextButton(onClick = { confirmDelete = true }, contentPadding = PaddingValues(4.dp)) { Text("删", fontSize = 12.sp, color = MaterialTheme.colorScheme.error) }
                        if (confirmDelete) {
                            val name = s.title.ifEmpty { s.preview.ifEmpty { "(无标题)" } }
                            AlertDialog(onDismissRequest = { confirmDelete = false },
                                title = { Text("删除这个对话？") },
                                text = { Text("「$name」的 ${s.count} 条消息将被永久删除，删除后无法恢复。") },
                                confirmButton = { TextButton(onClick = { confirmDelete = false; scope.launch { vm.deleteSession(s.id) } }) { Text("删除", color = MaterialTheme.colorScheme.error) } },
                                dismissButton = { TextButton(onClick = { confirmDelete = false }) { Text("取消") } })
                        }
                    }
                }
                }
            }
        }
        Divider(color = MaterialTheme.colorScheme.outlineVariant)
        Box(Modifier.padding(12.dp, 8.dp)) { SidebarUsage(vm) }
    }
}

private fun Modifier.clipIf(on: Boolean, color: Color) = if (on) this.background(color, RoundedCornerShape(8.dp)) else this

private fun rel(t: Double): String {
    val d = System.currentTimeMillis() / 1000.0 - t
    return when { d < 60 -> "刚刚"; d < 3600 -> "${(d / 60).toInt()} 分钟前"; d < 86400 -> "${(d / 3600).toInt()} 小时前"; else -> "${(d / 86400).toInt()} 天前" }
}

@Composable
private fun Transcript(vm: ChatController, modifier: Modifier = Modifier) {
    val items by vm.items.collectAsState()
    val stream by vm.stream.collectAsState()
    val sid by vm.sessionId.collectAsState()
    val list = rememberLazyListState()
    val count = items.size + (if (stream != null) 1 else 0)
    val lastLen = items.lastOrNull()?.let { itemLen(it) } ?: 0
    val streamLen = stream?.text?.length ?: 0
    var prevCount by remember { mutableIntStateOf(0) }
    var prevSid by remember { mutableStateOf<String?>(null) }
    LaunchedEffect(sid, count, lastLen, streamLen) {
        if (count == 0) { prevCount = 0; return@LaunchedEffect }
        // 打开会话 / 一次载入很多条：直接跳到最新；流式输出的小增量：本来就在底部才跟着走
        val big = prevCount == 0 || count - prevCount > 3 || sid != prevSid
        prevCount = count; prevSid = sid
        if (big) list.scrollToItem(count - 1)
        else {
            val visible = list.layoutInfo.visibleItemsInfo
            if (visible.isEmpty() || visible.last().index >= count - 2) list.scrollToItem(count - 1)
        }
    }
    if (count == 0) {
        Box(modifier, contentAlignment = Alignment.Center) {
            Text("在这里继续和 Hermes 对话。\n/ 调命令与技能 · @ 引用文件 · Enter 发送 · Shift+Enter 换行", color = MaterialTheme.colorScheme.onSurfaceVariant, fontSize = 15.sp)
        }
        return
    }
    Box(modifier) {
        LazyColumn(state = list, modifier = Modifier.fillMaxSize(), contentPadding = PaddingValues(horizontal = 16.dp, vertical = 8.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
            items(items, key = { it.id }) { Row(Modifier.fillMaxWidth()) { TranscriptItem(vm, it) } }
            stream?.let { s -> item(key = "stream") { AssistantBubble(s, streaming = true) } }
            item(key = "tail") { Spacer(Modifier.height(8.dp)) }
        }
        Scrollbar(list, Modifier.align(Alignment.CenterEnd).padding(vertical = 6.dp))
    }
}

/** 可拖动的竖向滚动条：按条目索引估算拇指位置（条目高度大致均匀时够用），拖动时按比例 scrollBy。 */
@Composable
private fun Scrollbar(state: LazyListState, modifier: Modifier = Modifier) {
    val info = state.layoutInfo
    val total = info.totalItemsCount
    if (total < 12) return
    val visible = info.visibleItemsInfo
    if (visible.isEmpty()) return
    val scope = rememberCoroutineScope()
    val density = LocalDensity.current
    val viewport = (info.viewportEndOffset - info.viewportStartOffset).toFloat().coerceAtLeast(1f)
    val minThumb = with(density) { 44.dp.toPx() }
    val first = visible.first(); val last = visible.last()
    val frac0 = (first.index - first.offset.toFloat() / first.size.coerceAtLeast(1)) / total
    val frac1 = ((last.index + 1).toFloat() / total).coerceAtLeast(frac0 + minThumb / viewport)
    val thumbH = ((frac1 - frac0) * viewport).coerceIn(minThumb, viewport)
    val trackH = viewport - thumbH
    val y = trackH * (frac0 / (1f - thumbH / viewport).coerceAtLeast(0.001f)).coerceIn(0f, 1f)
    Box(modifier.fillMaxHeight().width(22.dp).pointerInput(total) {
        detectVerticalDragGestures { change, dy ->
            change.consume()
            val n = visible.size.coerceAtLeast(1)
            scope.launch { state.scrollBy(dy * total / n) }
        }
    }) {
        Box(Modifier.offset { IntOffset(0, y.roundToInt()) }.width(5.dp).height(with(density) { thumbH.toDp() })
            .background(MaterialTheme.colorScheme.onSurfaceVariant.copy(alpha = 0.45f), RoundedCornerShape(3.dp)).align(Alignment.TopEnd))
    }
}

private fun itemLen(it: Item): Int = when (it) { is Item.Assistant -> it.text.length + it.reasoning.length; is Item.Tool -> it.result.length; else -> 0 }

@Composable
private fun TranscriptItem(vm: ChatController, it: Item) {
    val artifacts by vm.artifacts.collectAsState()
    when (it) {
        is Item.User -> {
            val dark = MaterialTheme.colorScheme.background.luminance() < 0.5f
            Box(Modifier.fillMaxWidth(), contentAlignment = Alignment.CenterEnd) {
                Surface(color = if (dark) Color(0xFF2B4C8C) else Color(0xFFDCE9FF), shape = RoundedCornerShape(14.dp, 14.dp, 4.dp, 14.dp), modifier = Modifier.widthIn(max = 640.dp)) {
                    Text(it.text, Modifier.padding(10.dp, 14.dp), fontSize = 15.sp, lineHeight = 21.sp, color = if (dark) Color.White else Color(0xFF10233F))
                }
            }
        }
        is Item.Assistant -> AssistantBubble(it, streaming = false)
        is Item.Tool -> ToolRow(it, artifacts, onOpen = { a -> vm.selectArtifact(a) })
        is Item.Info -> Surface(color = if (it.error) MaterialTheme.colorScheme.error.copy(alpha = 0.12f) else MaterialTheme.colorScheme.surfaceContainer, shape = RoundedCornerShape(8.dp), modifier = Modifier.fillMaxWidth()) {
            Markdown(it.text, mono = it.mono, color = if (it.error) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant)
        }
        is Item.Clarify -> Card(colors = CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.surfaceContainerHigh), border = BorderStroke(2.dp, MaterialTheme.colorScheme.primary), modifier = Modifier.fillMaxWidth()) {
            Column(Modifier.padding(12.dp)) {
                Text("Hermes 有个问题", fontWeight = FontWeight.SemiBold)
                Text(it.question, fontSize = 15.sp)
                if (it.choices.isNotEmpty()) FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                    val sel = remember(it.id) { mutableStateOf(setOf<String>()) }
                    if (!it.answered) for (c in it.choices) FilterChip(selected = c in sel.value, onClick = { sel.value = if (it.multi) sel.value + c else setOf(c) }, label = { Text(c) })
                    else for (c in it.choices) Text(c + if (c == it.answer) " ✓" else "", fontSize = 12.sp, color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(4.dp))
                    if (!it.answered) Row(horizontalArrangement = Arrangement.spacedBy(8.dp), modifier = Modifier.padding(top = 8.dp)) {
                        Button(onClick = { vm.respondClarify(it, sel.value.joinToString(", ")) }, enabled = sel.value.isNotEmpty()) { Text("提交") }
                        TextButton(onClick = { vm.respondClarify(it, "") }) { Text("跳过") }
                    }
                } else if (!it.answered) {
                    val txt = remember { mutableStateOf("") }
                    OutlinedTextField(value = txt.value, onValueChange = { txt.value = it }, modifier = Modifier.fillMaxWidth().padding(top = 6.dp), placeholder = { Text("请输入") })
                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        Button(onClick = { vm.respondClarify(it, txt.value) }, modifier = Modifier.padding(top = 6.dp)) { Text("提交") }
                        TextButton(onClick = { vm.respondClarify(it, "") }, modifier = Modifier.padding(top = 6.dp)) { Text("跳过") }
                    }
                }
            }
        }
        is Item.Approval -> Card(colors = CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.surfaceContainerHigh), border = BorderStroke(2.dp, Color(0xFFFFA726)), modifier = Modifier.fillMaxWidth()) {
            Column(Modifier.padding(12.dp)) {
                Text(it.title, fontWeight = FontWeight.SemiBold)
                if (it.body.isNotBlank()) Text(it.body, fontSize = 14.sp, color = MaterialTheme.colorScheme.onSurfaceVariant)
                if (it.command.isNotBlank()) CodeBlock(it.command)
                it.risk?.takeIf { it.isNotBlank() }?.let { Text(it, color = Color(0xFFFFA726), fontSize = 13.sp) }
                if (!it.answered) FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), modifier = Modifier.padding(top = 8.dp)) {
                    for (c in it.choices) {
                        val label = mapOf("once" to "允许一次", "session" to "本次会话允许", "always" to "总是允许", "deny" to "拒绝")[c] ?: c
                        if (c == "deny") OutlinedButton(onClick = { vm.respondApproval(it, c) }, border = BorderStroke(1.dp, MaterialTheme.colorScheme.error)) { Text(label, color = MaterialTheme.colorScheme.error) }
                        else Button(onClick = { vm.respondApproval(it, c) }) { Text(label) }
                    }
                } else Text("已选择：${it.choice}", fontSize = 12.sp, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
        }
    }
}

@Composable
private fun AssistantBubble(a: Item.Assistant, streaming: Boolean) {
    var open by remember(a.id) { mutableStateOf(false) }
    Column(Modifier.fillMaxWidth().widthIn(max = 900.dp)) {
        Text("Hermes", fontSize = 12.sp, fontWeight = FontWeight.SemiBold, color = MaterialTheme.colorScheme.primary)
        if (a.reasoning.isNotBlank()) {
            Text(if (open) "▾ 思考过程" else "▸ 思考过程", fontSize = 12.sp, color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.clickable { open = !open }.padding(vertical = 2.dp))
            if (open) CodeBlock(a.reasoning.take(6000))
        }
        Markdown(a.text.ifEmpty { if (streaming) " " else "" })
        if (streaming) Text("▍", color = MaterialTheme.colorScheme.primary, fontSize = 15.sp)
    }
}

/** 工具行：点开展开参数/结果；参数里带了已记录的产出文件时，右侧给一个「预览」入口 */
@Composable
private fun ToolRow(t: Item.Tool, artifacts: List<Artifact>, onOpen: (Artifact) -> Unit) {
    var open by remember(t.id) { mutableStateOf(false) }
    val hit = artifacts.firstOrNull { t.args.contains(it.path) }
    Surface(color = MaterialTheme.colorScheme.surfaceContainer, shape = RoundedCornerShape(8.dp), border = BorderStroke(1.dp, MaterialTheme.colorScheme.surfaceVariant), modifier = Modifier.fillMaxWidth().clickable { open = !open }) {
        Row(Modifier.padding(8.dp, 10.dp), verticalAlignment = Alignment.Top) {
            Box(Modifier.size(8.dp).background(if (t.done) Color(0xFF4CAF50) else Color(0xFFFFA726), RoundedCornerShape(4.dp)).align(Alignment.CenterVertically))
            Spacer(Modifier.width(8.dp))
            Column(Modifier.weight(1f)) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Text(t.name, color = MaterialTheme.colorScheme.primary, fontWeight = FontWeight.SemiBold, fontSize = 13.sp)
                    t.duration?.let { Text("  %.1fs".format(it), fontSize = 12.sp, color = MaterialTheme.colorScheme.onSurfaceVariant) }
                    Spacer(Modifier.weight(1f))
                    if (hit != null) TextButton(onClick = { onOpen(hit) }, contentPadding = PaddingValues(horizontal = 6.dp)) { Text("预览 →", fontSize = 12.sp) }
                }
                if (t.args.isNotBlank()) Text(t.args, fontFamily = FontFamily.Monospace, fontSize = 12.sp, color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = if (open) Int.MAX_VALUE else 2, overflow = TextOverflow.Ellipsis)
                if (t.result.isNotBlank()) Text(t.result, fontFamily = FontFamily.Monospace, fontSize = 12.sp, color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = if (open) Int.MAX_VALUE else 3, overflow = TextOverflow.Ellipsis)
            }
        }
    }
}

// ---------------------------------------------------------------- 输入框 + 菜单（/ 命令与技能、@ 文件/目录/配置）
@Composable
private fun Composer(vm: ChatController) {
    val scope = rememberCoroutineScope()
    val running by vm.running.collectAsState()
    // 用 TextFieldValue 而不是 String：绕过输入法写完字后要把光标明确放到末尾（String 重载不会动光标，
    // 输入法下次提交中文还按旧光标落笔，"/model" 后打字会插到 "/" 后面）。
    var tfv by remember { mutableStateOf(TextFieldValue(vm.draft.value)) }
    var focused by remember { mutableStateOf(false) }
    val focus = remember { FocusRequester() }
    val completions = remember { mutableStateOf<List<Completion>>(emptyList()) }
    var word by remember { mutableStateOf("") }
    var highlighted by remember { mutableIntStateOf(0) }
    val listState = rememberLazyListState()
    var lastDraft by remember { mutableStateOf(vm.draft.value) }
    fun set(t: String) { tfv = TextFieldValue(t, TextRange(t.length)) }
    // 技能 / 定时任务面板往输入框里填东西（vm.draft）
    LaunchedEffect(Unit) { vm.draft.collect { d -> if (d != lastDraft && d != tfv.text) { lastDraft = d; set(d) } } }
    LaunchedEffect(tfv.text) {
        lastDraft = tfv.text; vm.draft.value = tfv.text
        val w = currentWord(tfv.text)
        if (w != word) { word = w; highlighted = 0 }
        if (w.startsWith("/") || w.startsWith("@")) {
            delay(160)
            completions.value = if (w.startsWith("/")) vm.completeSlash(tfv.text) else vm.completePath(w)
        } else completions.value = emptyList()
    }
    fun pick(c: Completion) {
        val w = word; val idx = tfv.text.lastIndexOf(w)
        if (idx < 0) return
        val ins = if (c.replaceFrom > 0 && w.startsWith("/")) { val start = c.replaceFrom; tfv.text.substring(0, minOf(start, tfv.text.length)) + c.text + tfv.text.substring(minOf(idx + w.length, tfv.text.length)) }
        else tfv.text.substring(0, idx) + c.text + " " + tfv.text.substring(idx + w.length)
        set(ins); completions.value = emptyList(); word = ""
        focus.requestFocus()
    }
    fun submit() { if (tfv.text.isNotBlank() && !running) { vm.send(tfv.text); set(""); completions.value = emptyList() } }
    /** 输入框左侧的 / 和 @ 按钮：点一下把前缀放进输入框并聚焦，菜单就弹出来（不用手打） */
    fun openMenu(p: String) {
        val cur = tfv.text
        set(if (cur.isEmpty() || cur.endsWith(" ") || cur.endsWith("\n")) cur + p else cur + " " + p)
        focus.requestFocus()
    }
    var imeTick by remember { mutableIntStateOf(0) }
    DisposableEffect(focused) {
        vm.preImeKey = if (focused) { e: android.view.KeyEvent ->
            val w = currentWord(tfv.text)
            // 整条斜杠命令行（/model glm-4.7-flash 这种带参数的）都按 ASCII 处理，不然空格后面的参数又被输入法合成成拼音；
            // @ 引用只管到词尾，后面还是要正常打中文
            val ascii = currentLine(tfv.text).startsWith("/") || w.startsWith("@")
            val handled = when {
                e.keyCode == android.view.KeyEvent.KEYCODE_DEL && ascii -> { set(tfv.text.dropLast(1)); true }
                ascii -> when (e.keyCode) {
                    // 空格也自己写：交给输入法提交的话，它会按自己缓存的旧光标位置落笔（实测 "/model" 变成 "/ model"）
                    android.view.KeyEvent.KEYCODE_SPACE -> { set(tfv.text + " "); true }
                    android.view.KeyEvent.KEYCODE_ENTER, android.view.KeyEvent.KEYCODE_TAB -> false
                    else -> { val cp = e.unicodeChar; if (cp in 0x21..0x7E) { set(tfv.text + cp.toChar()); true } else false }
                }
                else -> false
            }
            if (handled) imeTick++
            handled
        } else null
        onDispose { vm.preImeKey = null }
    }
    Surface(color = MaterialTheme.colorScheme.surfaceContainer, tonalElevation = 0.dp) {
        Column(Modifier.fillMaxWidth().padding(horizontal = 10.dp, vertical = 8.dp)) {
            if (completions.value.isNotEmpty()) {
                Surface(color = MaterialTheme.colorScheme.surfaceContainerHigh, shape = RoundedCornerShape(10.dp), modifier = Modifier.fillMaxWidth().padding(bottom = 6.dp)) {
                    LazyColumn(state = listState, modifier = Modifier.heightIn(max = 240.dp)) {
                        items(completions.value) { c ->
                            val i = completions.value.indexOf(c)
                            Row(Modifier.fillMaxWidth().background(if (i == highlighted) MaterialTheme.colorScheme.surfaceVariant else Color.Transparent).clickable { pick(c) }.padding(10.dp, 7.dp), verticalAlignment = Alignment.CenterVertically) {
                                Text(c.display, color = MaterialTheme.colorScheme.primary, fontSize = 14.sp, fontWeight = FontWeight.Medium)
                                Spacer(Modifier.width(10.dp))
                                Text(c.meta, fontSize = 12.sp, color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
                            }
                        }
                    }
                }
            }
            UsageStrip(vm)
            Row(verticalAlignment = Alignment.Bottom) {
                TextButton(onClick = { openMenu("/") }, contentPadding = PaddingValues(horizontal = 8.dp), modifier = Modifier.height(52.dp)) { Text("/", fontSize = 20.sp, fontWeight = FontWeight.Bold) }
                TextButton(onClick = { openMenu("@") }, contentPadding = PaddingValues(horizontal = 8.dp), modifier = Modifier.height(52.dp)) { Text("@", fontSize = 18.sp, fontWeight = FontWeight.Bold) }
                if (running) Button(onClick = { vm.interrupt() }, colors = ButtonDefaults.buttonColors(containerColor = MaterialTheme.colorScheme.error), modifier = Modifier.height(52.dp).padding(end = 8.dp)) {
                    Text("■ 停止")
                } else Button(onClick = { submit() }, enabled = tfv.text.isNotBlank(), modifier = Modifier.height(52.dp).padding(end = 8.dp)) {
                    Icon(Icons.AutoMirrored.Filled.Send, null); Spacer(Modifier.width(4.dp)); Text("发送")
                }
                OutlinedTextField(
                    value = tfv, onValueChange = { tfv = it },
                    modifier = Modifier.weight(1f).focusRequester(focus).onFocusChanged { focused = it.isFocused }
                        .onPreviewKeyEvent { e ->
                            if (e.type != KeyEventType.KeyDown) false
                            else when (e.key) {
                                Key.Enter -> if (e.isShiftPressed) false else {
                                    // 补全里高亮的那条已经和敲的词一样（如整个 /pad-control 敲完了）→ 直接发送，而不是再“选中”一次
                                    val c = completions.value.getOrNull(highlighted)      // 列表为空时 getOrNull 给 null（coerceIn(0,-1) 会抛）
                                    if (c != null && c.text != word && c.display != word) pick(c) else submit(); true
                                }
                                Key.Tab -> if (completions.value.isNotEmpty()) { completions.value.getOrNull(highlighted)?.let { pick(it) }; true } else false
                                Key.DirectionDown -> if (completions.value.isNotEmpty()) { highlighted = (highlighted + 1).coerceAtMost(completions.value.lastIndex); scope.launch { listState.scrollToItem(highlighted) }; true } else false
                                Key.DirectionUp -> if (completions.value.isNotEmpty()) { highlighted = (highlighted - 1).coerceAtLeast(0); scope.launch { listState.scrollToItem(highlighted) }; true } else false
                                Key.Escape -> if (completions.value.isNotEmpty()) { completions.value = emptyList(); true } else false
                                else -> false
                            }
                        },
                    placeholder = { Text("输入消息…  / 命令与技能  @ 文件  Enter 发送  Shift+Enter 换行", fontSize = 13.sp) },
                    textStyle = androidx.compose.ui.text.TextStyle(fontSize = 15.sp, lineHeight = 21.sp, color = MaterialTheme.colorScheme.onBackground),
                    minLines = 1, maxLines = 6, shape = RoundedCornerShape(14.dp),
                    // 绕过输入法改文本后用 keyboardOptions 抖一下让它重连；Ascii/Text 来回切不影响硬键盘
                    keyboardOptions = KeyboardOptions(keyboardType = if (imeTick % 2 == 0) androidx.compose.ui.text.input.KeyboardType.Text else androidx.compose.ui.text.input.KeyboardType.Ascii, imeAction = androidx.compose.ui.text.input.ImeAction.Default),
                    colors = OutlinedTextFieldDefaults.colors(focusedBorderColor = MaterialTheme.colorScheme.primary, unfocusedBorderColor = MaterialTheme.colorScheme.surfaceVariant, focusedContainerColor = MaterialTheme.colorScheme.surface, unfocusedContainerColor = MaterialTheme.colorScheme.surface)
                )
            }
        }
    }
    LaunchedEffect(Unit) { focus.requestFocus() }
}

/** 光标所在行（最后一个换行之后） */
private fun currentLine(text: String): String = text.substring(text.lastIndexOf('\n') + 1)

/** 光标所在位置往前的词：以 / 或 @ 开头、不含空格 */
private fun currentWord(text: String): String {
    val i = text.lastIndexOfAny(charArrayOf(' ', '\n', '\t'))
    val w = if (i < 0) text else text.substring(i + 1)
    return if (w.startsWith("/") || w.startsWith("@")) w else ""
}
