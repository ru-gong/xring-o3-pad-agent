package dev.rugong.hermeschat

import android.graphics.Bitmap
import android.graphics.BitmapFactory
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.foundation.Image
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.viewinterop.AndroidView
import android.webkit.WebView
import android.webkit.WebViewClient

/** 这次对话里 Hermes 产出的东西：write_file / patch / 图片生成等工具碰过的文件（同一路径只留最新一条） */
data class Artifact(val path: String, val op: String, val tool: String, var diff: String = "", val at: Long = System.currentTimeMillis()) {
    val name: String get() = path.substringAfterLast('/')
    val dir: String get() = path.substringBeforeLast('/', "").replace("/data/data/com.termux/files/home", "~")
    val ext: String get() = path.substringAfterLast('.', "").lowercase()
    val isImage: Boolean get() = ext in setOf("png", "jpg", "jpeg", "webp", "gif", "bmp")
    val isMarkdown: Boolean get() = ext in setOf("md", "markdown")
    val isHtml: Boolean get() = ext in setOf("html", "htm")
}

sealed class PreviewState {
    data object None : PreviewState()
    data object Loading : PreviewState()
    class Text(val content: String, val truncated: Boolean) : PreviewState()
    class Image(val bmp: Bitmap) : PreviewState()
    class Html(val content: String) : PreviewState()
    class Error(val msg: String) : PreviewState()
}

/** 右栏：产出物列表 + 预览（Markdown 渲染 / 原文 / 变更 / 图片 / 网页） */
@Composable
fun PreviewPanel(vm: ChatController, modifier: Modifier = Modifier, onClose: () -> Unit) {
    val arts by vm.artifacts.collectAsState()
    val sel by vm.selectedArtifact.collectAsState()
    val state by vm.preview.collectAsState()
    var tab by remember(sel?.path) { mutableIntStateOf(0) }
    val s = sel
    // 切换文件 / 切到「变更」时重新读（渲染↔原文不重读）
    LaunchedEffect(s?.path, tab) { s?.let { a -> val wantDiff = tab == 2 && a.diff.isNotBlank(); vm.loadPreview(a, wantDiff) } }
    Column(modifier.fillMaxHeight().background(MaterialTheme.colorScheme.surface)) {
        // 栏头
        Row(Modifier.fillMaxWidth().height(56.dp).padding(start = 14.dp, end = 4.dp), verticalAlignment = Alignment.CenterVertically) {
            Text("产出物", fontSize = 15.sp, fontWeight = FontWeight.SemiBold)
            Spacer(Modifier.width(8.dp))
            Text(if (arts.isEmpty()) "" else "${arts.size} 个文件", fontSize = 12.sp, color = MaterialTheme.colorScheme.onSurfaceVariant)
            Spacer(Modifier.weight(1f))
            TextButton(onClick = { vm.openExternal(sel) }, enabled = sel != null) { Text("复制路径", fontSize = 12.sp) }
            IconButton(onClick = onClose) { Text("»", fontSize = 20.sp) }
        }
        if (arts.isEmpty()) {
            Box(Modifier.fillMaxWidth().padding(20.dp), contentAlignment = Alignment.TopStart) {
                Text("这次对话里 Hermes 写出的文件、改动和图片会列在这里，点一下就能在下方预览；宽度可以拖着分隔条调，» 可以收起这一栏。", fontSize = 13.sp, color = MaterialTheme.colorScheme.onSurfaceVariant, lineHeight = 20.sp)
            }
        } else {
            LazyColumn(Modifier.fillMaxWidth().heightIn(max = 230.dp)) {
                items(arts.asReversed(), key = { it.path }) { a ->
                    val on = a.path == sel?.path
                    Row(Modifier.fillMaxWidth().background(if (on) MaterialTheme.colorScheme.surfaceVariant else Color.Transparent).clickable { vm.selectArtifact(a) }.padding(horizontal = 12.dp, vertical = 8.dp), verticalAlignment = Alignment.CenterVertically) {
                        Text(when { a.isImage -> "🖼"; a.isMarkdown -> "≡"; a.isHtml -> "🌐"; else -> "⎘" }, fontSize = 15.sp, modifier = Modifier.width(24.dp))
                        Column(Modifier.weight(1f)) {
                            Text(a.name, fontSize = 14.sp, color = if (on) MaterialTheme.colorScheme.primary else MaterialTheme.colorScheme.onSurface, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            Text(a.dir, fontSize = 11.sp, color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = 1, overflow = TextOverflow.Ellipsis)
                        }
                        Text(a.op, fontSize = 11.sp, color = if (a.op == "新建") Color(0xFF4CAF50) else Color(0xFFFFA726))
                    }
                }
            }
        }
        HorizontalDivider(color = MaterialTheme.colorScheme.outlineVariant)
        // 预览区
        if (s == null) {
            Box(Modifier.fillMaxWidth().weight(1f), contentAlignment = Alignment.Center) {
                Text("选一个文件查看", fontSize = 13.sp, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
        } else {
            val tabs = ArrayList<Pair<String, Int>>()   // label, kind(0 渲染 1 原文 2 变更)
            if (s.isMarkdown) tabs += "渲染" to 0
            tabs += "原文" to 1
            if (s.diff.isNotBlank()) tabs += "变更" to 2
            if (tabs.size > 1) Row(Modifier.padding(start = 10.dp, top = 4.dp)) {
                tabs.forEachIndexed { i, (label, _) ->
                    val on = i == tab.coerceIn(0, tabs.lastIndex)
                    TextButton(onClick = { tab = i }, colors = ButtonDefaults.textButtonColors(contentColor = if (on) MaterialTheme.colorScheme.primary else MaterialTheme.colorScheme.onSurfaceVariant)) { Text(label, fontSize = 13.sp, fontWeight = if (on) FontWeight.SemiBold else FontWeight.Normal) }
                }
            }
            Column(Modifier.fillMaxWidth().weight(1f).verticalScroll(rememberScrollState()).padding(horizontal = 10.dp, vertical = 6.dp)) {
                when (val st = state) {
                    is PreviewState.Loading -> Row(Modifier.padding(10.dp), verticalAlignment = Alignment.CenterVertically) { CircularProgressIndicator(Modifier.size(18.dp), strokeWidth = 2.dp); Spacer(Modifier.width(8.dp)); Text("读取中…", fontSize = 12.sp, color = MaterialTheme.colorScheme.onSurfaceVariant) }
                    is PreviewState.Error -> Text(st.msg, color = MaterialTheme.colorScheme.error, fontSize = 13.sp)
                    is PreviewState.None -> {}
                    is PreviewState.Html -> key(st) {
                        AndroidView(factory = { c -> WebView(c).apply {
                            settings.javaScriptEnabled = false
                            settings.allowFileAccess = false
                            settings.allowContentAccess = false
                            settings.blockNetworkLoads = true
                            settings.cacheMode = android.webkit.WebSettings.LOAD_NO_CACHE
                            webViewClient = object: WebViewClient() {
                                override fun shouldOverrideUrlLoading(view:WebView,request:android.webkit.WebResourceRequest) = true
                            }
                            loadData(android.util.Base64.encodeToString(st.content.toByteArray(Charsets.UTF_8), android.util.Base64.NO_WRAP), "text/html; charset=UTF-8", "base64")
                        } }, modifier = Modifier.fillMaxWidth().heightIn(min = 400.dp))
                    }
                    is PreviewState.Image -> Image(st.bmp.asImageBitmap(), null, Modifier.fillMaxWidth(), contentScale = ContentScale.FillWidth)
                    is PreviewState.Text -> when (tabs.getOrNull(tab.coerceIn(0, tabs.lastIndex))?.second ?: 1) {
                        0 -> Markdown(st.content)
                        2 -> DiffView(st.content)
                        else -> CodeBlock(st.content + if (st.truncated) "\n\n…（文件较大，只显示前一部分）" else "")
                    }
                }
            }
        }
    }
}

/** 统一 diff：加行绿、删行红、块头蓝 */
@Composable
fun DiffView(diff: String) {
    val bg = MaterialTheme.colorScheme.surfaceVariant.copy(alpha = 0.5f)
    Column(Modifier.fillMaxWidth().background(bg, RoundedCornerShape(6.dp)).padding(8.dp).horizontalScroll(rememberScrollState())) {
        for (line in diff.split("\n")) {
            val c = when { line.startsWith("+") -> Color(0xFF7BD88F); line.startsWith("-") -> Color(0xFFEF9A9A); line.startsWith("@@") -> Color(0xFF8AB4F8); else -> MaterialTheme.colorScheme.onSurfaceVariant }
            Text(line.ifEmpty { " " }, fontFamily = FontFamily.Monospace, fontSize = 12.sp, lineHeight = 16.sp, color = c, maxLines = 1, softWrap = false)
        }
    }
}
