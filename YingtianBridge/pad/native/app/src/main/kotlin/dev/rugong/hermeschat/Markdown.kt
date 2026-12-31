package dev.rugong.hermeschat

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

/** 块级元素：整段解析一次（remember 缓存），长会话滚动时不重复解析 */
private sealed class Md {
    class Code(val lang: String, val code: String) : Md()
    class Para(val text: String) : Md()
    class Heading(val level: Int, val text: String) : Md()
    class Quote(val text: String) : Md()
    class List_(val ordered: Boolean, val items: List<String>) : Md()
    class Table(val header: List<String>, val rows: List<List<String>>) : Md()
    object Rule : Md()
}

private val SEP_ROW = Regex("^\\s*\\|?\\s*:?-{2,}:?\\s*(\\|\\s*:?-{2,}:?\\s*)*\\|?\\s*$")
private val HEADING = Regex("^#{1,6}\\s")
private val RULE = Regex("^\\s{0,3}(-{3,}|\\*{3,}|_{3,})\\s*$")
private val BULLET = Regex("^\\s*[-*+]\\s+")
private val ORDERED = Regex("^\\s{0,3}(\\d+)[.)]\\s+(.*)$")

private fun splitCells(line: String): List<String> =
    line.trim().removePrefix("|").removeSuffix("|").replace("\\|", "\u0001").split("|").map { it.replace("\u0001", "|").trim() }

private fun parseMd(src: String): List<Md> {
    val out = ArrayList<Md>()
    val lines = src.replace("\r\n", "\n").split("\n")
    var i = 0
    val para = StringBuilder()
    fun flush() { if (para.isNotBlank()) out += Md.Para(para.toString().trim()); para.setLength(0) }
    while (i < lines.size) {
        val l = lines[i]
        val t = l.trimStart()
        when {
            t.startsWith("```") -> {
                flush(); val lang = t.removePrefix("```").trim(); val code = StringBuilder(); i++
                while (i < lines.size && !lines[i].trimStart().startsWith("```")) { code.append(lines[i]).append('\n'); i++ }
                i++; out += Md.Code(lang, code.toString().trimEnd())
            }
            // 表格：表头行 + |---|---| 分隔行 + 若干行
            t.startsWith("|") && i + 1 < lines.size && SEP_ROW.matches(lines[i + 1]) -> {
                flush(); val header = splitCells(l); i += 2; val rows = ArrayList<List<String>>()
                while (i < lines.size && lines[i].trimStart().startsWith("|")) { rows += splitCells(lines[i]); i++ }
                out += Md.Table(header, rows)
            }
            HEADING.containsMatchIn(t) -> { flush(); val level = t.takeWhile { it == '#' }.length; out += Md.Heading(level, t.dropWhile { it == '#' }.trim()); i++ }
            t.startsWith(">") -> {
                flush(); val q = ArrayList<String>()
                while (i < lines.size && lines[i].trimStart().startsWith(">")) { q += lines[i].trimStart().removePrefix(">").trim(); i++ }
                out += Md.Quote(q.joinToString("\n"))
            }
            RULE.matches(l) -> { flush(); out += Md.Rule; i++ }
            BULLET.containsMatchIn(l) -> {
                flush(); val items = ArrayList<String>()
                while (i < lines.size && BULLET.containsMatchIn(lines[i])) { items += lines[i].replace(BULLET, ""); i++ }
                out += Md.List_(false, items)
            }
            ORDERED.matches(l) -> {
                flush(); val items = ArrayList<String>()
                while (i < lines.size && ORDERED.matches(lines[i])) { val m = ORDERED.find(lines[i])!!; items += m.groupValues[1] + ". " + m.groupValues[2]; i++ }
                out += Md.List_(true, items)
            }
            t.isEmpty() -> { flush(); i++ }
            else -> { para.append(l).append('\n'); i++ }
        }
    }
    flush()
    return out
}

@Composable
fun mdInline(src: String): AnnotatedString = markdownInline(src, MaterialTheme.colorScheme.onSurface.copy(alpha = 0.10f), MaterialTheme.colorScheme.primary)

/** Markdown 渲染：代码块 / 表格 / 标题 / 引用 / 列表 / 分隔线 + 行内（粗体、行内代码、链接、删除线）。够看，不求全。 */
@Composable
fun Markdown(text: String, mono: Boolean = false, color: Color = Color.Unspecified) {
    if (mono) { CodeBlock(text); return }
    val blocks = remember(text) { parseMd(text) }
    SelectionContainer {
        Column(verticalArrangement = Arrangement.spacedBy(5.dp)) {
            for (b in blocks) when (b) {
                is Md.Code -> CodeBlock(b.code)
                is Md.Para -> Text(mdInline(b.text), color = color, fontSize = 15.sp, lineHeight = 22.sp)
                is Md.Heading -> Text(mdInline(b.text), color = color, fontSize = when (b.level) { 1 -> 21.sp; 2 -> 18.sp; else -> 16.sp }, lineHeight = 26.sp, fontWeight = FontWeight.SemiBold, modifier = Modifier.padding(top = 4.dp))
                is Md.Quote -> Row(Modifier.fillMaxWidth()) {
                    Box(Modifier.width(3.dp).heightIn(min = 18.dp).background(MaterialTheme.colorScheme.primary.copy(alpha = 0.5f), RoundedCornerShape(2.dp)))
                    Spacer(Modifier.width(8.dp))
                    Text(mdInline(b.text), color = MaterialTheme.colorScheme.onSurfaceVariant, fontSize = 14.sp, lineHeight = 21.sp)
                }
                is Md.List_ -> Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    b.items.forEach { item ->
                        Row(Modifier.fillMaxWidth()) {
                            Text(if (b.ordered) item.substringBefore(" ") + " " else "•", color = MaterialTheme.colorScheme.primary, fontSize = 15.sp, lineHeight = 22.sp)
                            Spacer(Modifier.width(6.dp))
                            Text(mdInline(if (b.ordered) item.substringAfter(" ") else item), color = color, fontSize = 15.sp, lineHeight = 22.sp)
                        }
                    }
                }
                is Md.Table -> MdTable(b.header, b.rows)
                Md.Rule -> HorizontalDivider(Modifier.padding(vertical = 4.dp), color = MaterialTheme.colorScheme.outlineVariant)
            }
        }
    }
}

/**
 * 表格：列宽先按该列最长单元格估（中文算 2 个字宽），再按**所在栏的实际宽度**（BoxWithConstraints 的 maxWidth）自适应：
 * 有富余 → 最后一列吃掉剩余；略超 → 各列按比例压缩到不小于 44dp（单元格自动换行）；还超 → 整表横向滚动。
 * 之前用 screenWidthDp 当可用宽度，中栏被拖窄后表格比栏还宽。
 */
@Composable
private fun MdTable(header: List<String>, rows: List<List<String>>) {
    val outline = MaterialTheme.colorScheme.outlineVariant
    BoxWithConstraints(Modifier.fillMaxWidth()) {
        val avail = maxWidth
        val cols = maxOf(header.size, rows.maxOfOrNull { it.size } ?: 0).coerceAtLeast(1)
        val minW = 56.dp   // 再窄就把 decision 这种词拆成两行，不如让别的列多让一点
        val want = (0 until cols).map { c ->
            val maxLen = (listOf(header.getOrNull(c) ?: "") + rows.map { it.getOrNull(c) ?: "" })
                .maxOf { s_ -> s_.replace(Regex("`|\\*"), "").sumOf { if (it.code > 0x2E80) 15.0 else 8.0 } }   // 13sp 字：英文约 8dp/字，中文约 15dp/字
            maxLen.coerceIn(44.0, 260.0).dp
        }
        val total = want.fold(0.dp) { a, b -> a + b }
        val widths: List<Dp> = when {
            cols == 1 -> listOf(avail)
            total <= avail -> want.dropLast(1) + (want.last() + (avail - total))
            else -> {
                val shrinkable = total - minW * cols
                val over = total - avail
                if (shrinkable > 0.dp) want.map { w -> (w - over * ((w - minW) / shrinkable)).coerceAtLeast(minW) } else want
            }
        }
        val tableW = widths.fold(0.dp) { a, b -> a + b }
        Column(Modifier.width(tableW).horizontalScroll(rememberScrollState()).border(1.dp, outline, RoundedCornerShape(6.dp))) {
            Row(Modifier.background(MaterialTheme.colorScheme.surfaceVariant.copy(alpha = 0.7f))) {
                for (c in 0 until cols) Box(Modifier.width(widths[c]).padding(6.dp, 5.dp)) { Text(mdInline(header.getOrNull(c) ?: ""), fontSize = 13.sp, lineHeight = 18.sp, fontWeight = FontWeight.SemiBold) }
            }
            for (r in rows) {
                HorizontalDivider(color = outline)
                Row(Modifier.fillMaxWidth()) {
                    for (c in 0 until cols) Box(Modifier.width(widths[c]).padding(6.dp, 5.dp)) { Text(mdInline(r.getOrNull(c) ?: ""), fontSize = 13.sp, lineHeight = 18.sp) }
                }
            }
        }
    }
}

@Composable
fun CodeBlock(code: String, maxLines: Int = Int.MAX_VALUE) {
    val bg = MaterialTheme.colorScheme.surfaceVariant.copy(alpha = 0.6f)
    Column(Modifier.fillMaxWidth().background(bg, MaterialTheme.shapes.small).padding(8.dp).horizontalScroll(rememberScrollState())) {
        Text(code, fontFamily = FontFamily.Monospace, fontSize = 12.5.sp, lineHeight = 17.sp, color = MaterialTheme.colorScheme.onSurface, maxLines = maxLines)
    }
}

private val BOLD = Regex("\\*\\*([^*]+)\\*\\*")
private val INLINE_CODE = Regex("`([^`]+)`")
private val LINK = Regex("\\[([^\\]]+)\\]\\((https?://[^\\s)]+)\\)")
private val STRIKE = Regex("~~([^~]+)~~")

/** 行内标记：先收集所有片段区间再按起点排序拼接，避免嵌套时重复/错位 */
/** 行内标记（主题色版本）：行内代码底色取 onSurface 的淡色，链接用 primary */
fun markdownInline(src: String, codeBg: Color = Color(0x22FFFFFF), link: Color = Color(0xFF8AB4F8)): AnnotatedString = buildAnnotatedString {
    class Tok(val s: Int, val e: Int, val k: Int, val inner: String, val url: String = "")
    val toks = ArrayList<Tok>()
    BOLD.findAll(src).forEach { toks += Tok(it.range.first, it.range.last + 1, 1, it.groupValues[1]) }
    STRIKE.findAll(src).forEach { toks += Tok(it.range.first, it.range.last + 1, 4, it.groupValues[1]) }
    INLINE_CODE.findAll(src).forEach { toks += Tok(it.range.first, it.range.last + 1, 2, it.groupValues[1]) }
    LINK.findAll(src).forEach { toks += Tok(it.range.first, it.range.last + 1, 3, it.groupValues[1], it.groupValues[2]) }
    toks.sortBy { it.s }
    var i = 0
    for (t in toks) {
        if (t.s < i) continue
        append(src.substring(i, t.s))
        when (t.k) {
            1 -> { pushStyle(SpanStyle(fontWeight = FontWeight.SemiBold)); append(t.inner); pop() }
            2 -> { pushStyle(SpanStyle(fontFamily = FontFamily.Monospace, background = codeBg)); append(t.inner); pop() }
            3 -> { pushStyle(SpanStyle(color = link, textDecoration = TextDecoration.Underline)); append(t.inner); addStringAnnotation("URL", t.url, length - t.inner.length, length); pop() }
            else -> { pushStyle(SpanStyle(textDecoration = TextDecoration.LineThrough)); append(t.inner); pop() }
        }
        i = t.e
    }
    append(src.substring(i))
}
