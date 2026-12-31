@file:OptIn(androidx.compose.foundation.layout.ExperimentalLayoutApi::class)

package dev.rugong.hermeschat

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.luminance
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.launch
import org.json.JSONObject

/** 上下文占用分级色：<50% 正常，<75% 注意，≥75% 告警 */
@Composable
fun ctxColor(pct: Int): Color = if (pct >= 75) MaterialTheme.colorScheme.error else if (pct >= 50) Color(0xFFF2A93B) else Color(0xFF34A853)

private val PALETTE = listOf(Color(0xFF5B8DEF), Color(0xFF34A853), Color(0xFFF2A93B), Color(0xFFE8716D), Color(0xFF9B6BDF), Color(0xFF26A6A6), Color(0xFFD97BA6), Color(0xFF8A919E))

/** 输入框上方的状态条（参考 Codex 底部状态）：模型 · 生成速度 · 上下文条 · 本会话 in/out · 缓存命中。点一下开用量面板。 */
@Composable
fun UsageStrip(vm: ChatController, modifier: Modifier = Modifier) {
    val liveN by vm.liveUsage.collectAsState(); val live = liveN ?: LiveUsage()
    val tps by vm.streamTps.collectAsState()
    val running by vm.running.collectAsState()
    val cs = MaterialTheme.colorScheme
    Row(modifier.fillMaxWidth().clip(RoundedCornerShape(8.dp)).clickable { vm.openUsage() }.padding(horizontal = 6.dp, vertical = 3.dp), verticalAlignment = Alignment.CenterVertically) {
        val model = live.model.ifBlank { "—" }
        Text(model, fontSize = 11.sp, color = cs.primary, fontWeight = FontWeight.Medium, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.widthIn(max = 150.dp))
        Spacer(Modifier.width(10.dp))
        // 生成速度：流式输出时实时测，空闲时显示上一轮 / 服务端平均
        val speed = tps ?: live.avgTps
        Text(if (tps != null) "⚡ %.0f t/s".format(tps!!) else if (speed != null) "%.0f t/s".format(speed) else "— t/s", fontSize = 11.sp,
            color = if (tps != null) cs.primary else cs.onSurfaceVariant, fontWeight = if (tps != null) FontWeight.SemiBold else FontWeight.Normal)
        Spacer(Modifier.width(10.dp))
        if (live.contextMax > 0) {
            val pct = live.contextPercent
            Box(Modifier.width(110.dp).height(8.dp).clip(RoundedCornerShape(4.dp)).background(cs.surfaceVariant)) {
                Box(Modifier.fillMaxHeight().fillMaxWidth(pct.coerceIn(2, 100) / 100f).clip(RoundedCornerShape(4.dp)).background(ctxColor(pct)))
            }
            Spacer(Modifier.width(6.dp))
            Text("上下文 $pct%", fontSize = 11.sp, color = ctxColor(pct), fontWeight = FontWeight.Medium)
            Spacer(Modifier.width(4.dp))
            Text("${Fmt.tok(live.contextUsed)}/${Fmt.tok(live.contextMax)}", fontSize = 11.sp, color = cs.onSurfaceVariant)
        } else Text("上下文 —", fontSize = 11.sp, color = cs.onSurfaceVariant)
        Spacer(Modifier.width(10.dp))
        Text("in ${Fmt.tok(live.prompt.takeIf { it > 0 } ?: live.input)} · out ${Fmt.tok(live.output)}", fontSize = 11.sp, color = cs.onSurfaceVariant)
        if (live.cacheHitPct >= 0) { Spacer(Modifier.width(8.dp)); Text("缓存 ${live.cacheHitPct}%", fontSize = 11.sp, color = cs.onSurfaceVariant) }
        if (running) { Spacer(Modifier.width(8.dp)); Text("生成中", fontSize = 11.sp, color = cs.primary) }
        Spacer(Modifier.weight(1f))
        Text("用量 ▸", fontSize = 11.sp, color = cs.primary)
    }
}

/** 侧栏底部：今日 / 7 天用量（来自 state.db 历史）+ 当前会话实时计数 */
@Composable
fun SidebarUsage(vm: ChatController) {
    val hist by vm.usageHistory.collectAsState()
    val liveN by vm.liveUsage.collectAsState(); val live = liveN ?: LiveUsage()
    val cs = MaterialTheme.colorScheme
    val now = System.currentTimeMillis()
    val today = hist?.sum(now - 86_400_000L)
    val week = hist?.sum(now - 7 * 86_400_000L)
    Column(Modifier.fillMaxWidth().clickable { vm.openUsage() }.padding(vertical = 4.dp)) {
        if (today != null && today.sessions > 0) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text("今日", fontSize = 11.sp, color = cs.onSurfaceVariant); Spacer(Modifier.width(6.dp))
                Text(Fmt.tok(today.total) + " tok", fontSize = 12.sp, fontWeight = FontWeight.SemiBold)
                Spacer(Modifier.width(8.dp)); Text("${today.sessions} 会话", fontSize = 11.sp, color = cs.onSurfaceVariant)
                if (today.cache > 0 && today.input > 0) { Spacer(Modifier.width(8.dp)); Text("缓存 ${Math.round(today.cache * 100.0 / (today.cache + today.input))}%", fontSize = 11.sp, color = cs.onSurfaceVariant) }
            }
            if (week != null && week.sessions > 0) Text("7 天 ${Fmt.tok(week.total)} tok · ${week.sessions} 会话 · ${Fmt.tok(week.calls)} 次调用", fontSize = 11.sp, color = cs.onSurfaceVariant, maxLines = 1, overflow = TextOverflow.Ellipsis)
        } else {
            Text("今日用量读取中…", fontSize = 11.sp, color = cs.onSurfaceVariant)
        }
        if (live.hasData) Text("本会话 in ${Fmt.tok(live.input)} · out ${Fmt.tok(live.output)} · ${live.calls} 次调用", fontSize = 11.sp, color = cs.onSurfaceVariant, maxLines = 1, overflow = TextOverflow.Ellipsis)
    }
}

@Composable
private fun Kpi(label: String, value: String, sub: String = "", accent: Color? = null) {
    Column(Modifier.padding(horizontal = 6.dp, vertical = 4.dp)) {
        Text(label, fontSize = 11.sp, color = MaterialTheme.colorScheme.onSurfaceVariant)
        Text(value, fontSize = 17.sp, fontWeight = FontWeight.SemiBold, color = accent ?: MaterialTheme.colorScheme.onSurface, maxLines = 1)
        if (sub.isNotBlank()) Text(sub, fontSize = 10.5.sp, color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = 1, overflow = TextOverflow.Ellipsis)
    }
}

/** 按天的堆叠柱状图（输入在下、输出在上），最后一列是今天 */
@Composable
private fun DayBars(data: List<DayStat>, showCost: Boolean) {
    val cs = MaterialTheme.colorScheme
    val maxV = data.maxOf { it.total }.coerceAtLeast(1)
    val costMax = if (showCost) data.maxOf { it.cost }.coerceAtLeast(0.0001) else 0.0
    val inC = PALETTE[0]; val outC = PALETTE[2]
    Column(Modifier.fillMaxWidth()) {
        Row(Modifier.fillMaxWidth().padding(start = 44.dp)) {
            Text(Fmt.tok(maxV), fontSize = 10.sp, color = cs.onSurfaceVariant)
            Spacer(Modifier.weight(1f)); Text("每天 tokens（输入 / 输出）", fontSize = 10.sp, color = cs.onSurfaceVariant)
        }
        Canvas(Modifier.fillMaxWidth().height(120.dp).padding(start = 44.dp, top = 2.dp, bottom = 2.dp)) {
            val w = size.width; val h = size.height; val n = data.size; val slot = w / n; val bw = slot * 0.62f
            // 网格线
            for (g in 1..3) drawLine(cs.outlineVariant.copy(alpha = 0.5f), Offset(0f, h * g / 4f), Offset(w, h * g / 4f), 1f)
            data.forEachIndexed { i, d ->
                val x = slot * i + (slot - bw) / 2
                val hi = h * d.input / maxV; val ho = h * d.output / maxV
                drawRect(inC.copy(alpha = 0.85f), Offset(x, h - hi), Size(bw, hi))
                drawRect(outC.copy(alpha = 0.95f), Offset(x, h - hi - ho), Size(bw, ho))
                if (showCost && d.cost > 0) drawCircle(Color(0xFFE8716D), 3f, Offset(x + bw / 2, h - (h * d.cost / costMax).toFloat().coerceIn(3f, h)), 2f)
            }
        }
        Row(Modifier.fillMaxWidth().padding(start = 44.dp)) {
            data.forEachIndexed { i, d -> Box(Modifier.weight(1f), contentAlignment = Alignment.Center) { Text(if (i == data.lastIndex) "今天" else Fmt.hm(d.dayStart), fontSize = 9.5.sp, color = if (i == data.lastIndex) cs.primary else cs.onSurfaceVariant, maxLines = 1) } }
        }
        Row(Modifier.padding(start = 44.dp, top = 4.dp), horizontalArrangement = Arrangement.spacedBy(12.dp)) {
            Legend(inC, "输入"); Legend(outC, "输出"); if (showCost) Legend(Color(0xFFE8716D), "费用")
        }
    }
}

@Composable
private fun Legend(c: Color, label: String) {
    Row(verticalAlignment = Alignment.CenterVertically) { Box(Modifier.size(9.dp).background(c, RoundedCornerShape(2.dp))); Spacer(Modifier.width(4.dp)); Text(label, fontSize = 10.5.sp, color = MaterialTheme.colorScheme.onSurfaceVariant) }
}

/** 本会话逐轮输出 tokens 柱状图（只统计 App 在线时看到的轮次），柱下标 t/s */
@Composable
private fun TurnBars(turns: List<TurnUsage>) {
    val cs = MaterialTheme.colorScheme
    val data = turns.takeLast(30)
    val maxV = data.maxOf { it.output }.coerceAtLeast(1)
    val outC = PALETTE[2]; val inC = PALETTE[0]
    Column(Modifier.fillMaxWidth()) {
        Canvas(Modifier.fillMaxWidth().height(96.dp).padding(start = 44.dp, top = 2.dp)) {
            val w = size.width; val h = size.height; val n = data.size; val slot = w / n; val bw = slot * 0.6f
            for (g in 1..3) drawLine(cs.outlineVariant.copy(alpha = 0.5f), Offset(0f, h * g / 4f), Offset(w, h * g / 4f), 1f)
            data.forEachIndexed { i, d ->
                val x = slot * i + (slot - bw) / 2
                val hi = h * d.input / maxV; val ho = h * d.output / maxV
                drawRect(inC.copy(alpha = 0.55f), Offset(x, h - hi), Size(bw, hi))
                drawRect(outC.copy(alpha = 0.95f), Offset(x, h - ho), Size(bw, ho))
            }
        }
        Row(Modifier.fillMaxWidth().padding(start = 44.dp)) {
            data.forEach { Box(Modifier.weight(1f), contentAlignment = Alignment.Center) { Text(it.tps?.let { "%.0f".format(it) } ?: "·", fontSize = 9.sp, color = cs.onSurfaceVariant, maxLines = 1) } }
        }
        Text("柱：每轮输出 tokens（底色淡蓝为该轮输入）；柱下数字 = 该轮 t/s（服务端平均速度）", fontSize = 10.sp, color = cs.onSurfaceVariant, modifier = Modifier.padding(start = 44.dp, top = 2.dp))
    }
}

/** 用量面板：当前会话 KPI → 上下文占用（分类）→ 生成速度 → 历史（按天 / 按模型 / 最近会话） */
@Composable
fun UsageSheet(vm: ChatController) {
    Sheet("用量 · 上下文 · 速度", vm) {
        val liveN by vm.liveUsage.collectAsState(); val live = liveN ?: LiveUsage()
        val tps by vm.streamTps.collectAsState()
        val turns by vm.turns.collectAsState()
        val hist by vm.usageHistory.collectAsState()
        val histErr by vm.usageError.collectAsState()
        val ctx by vm.ctxBreakdown.collectAsState()
        val ctxMeta by vm.ctxMeta.collectAsState()
        val cs = MaterialTheme.colorScheme
        val scope = rememberCoroutineScope()
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text("当前会话" + if (live.model.isNotBlank()) " · ${live.model}" else "", fontSize = 12.sp, color = cs.onSurfaceVariant, modifier = Modifier.weight(1f))
            TextButton(onClick = { vm.loadUsageHistory(); vm.loadContextBreakdown() }) { Text("刷新", fontSize = 12.sp) }
        }
        Row(Modifier.fillMaxWidth().horizontalScrollable()) {
            Kpi("输入 tokens", Fmt.tok(live.prompt.takeIf { it > 0 } ?: live.input), if (live.cacheHitPct >= 0) "缓存命中 ${live.cacheHitPct}%" else "")
            Kpi("输出 tokens", Fmt.tok(live.output), if (live.reasoning > 0) "推理 ${Fmt.tok(live.reasoning)}" else "")
            Kpi("API 调用", live.calls.toString(), "压缩 ${live.compressions} 次")
            Kpi("生成速度", if (tps != null) "%.0f t/s".format(tps!!) + "（实时）" else live.avgTps?.let { "%.0f t/s".format(it) + "（平均）" } ?: "—", live.avgLatency?.let { "首字延迟 %.1fs".format(it) } ?: "", accent = cs.primary)
        }
        Spacer(Modifier.height(10.dp)); Divider()

        // ---- 上下文占用
        Text("上下文占用", fontSize = 13.sp, fontWeight = FontWeight.SemiBold, modifier = Modifier.padding(top = 8.dp))
        val max = ctxMeta?.optInt("context_max")?.takeIf { it > 0 } ?: live.contextMax
        val used = ctxMeta?.optInt("context_used")?.takeIf { it > 0 } ?: live.contextUsed
        val pct = if (max > 0) (used * 100L / max).toInt() else live.contextPercent
        val estimated = ctxMeta?.optBoolean("context_estimated") ?: live.estimated
        val ctxL: List<Pair<String, Int>> = ctx ?: emptyList()
        Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.padding(top = 4.dp)) {
            Box(Modifier.weight(1f).height(14.dp).clip(RoundedCornerShape(7.dp)).background(cs.surfaceVariant)) {
                if (ctxL.isEmpty()) Box(Modifier.fillMaxHeight().fillMaxWidth(pct.coerceIn(1, 100) / 100f).background(ctxColor(pct)))
                else Row(Modifier.fillMaxHeight()) { val tot = ctxL.sumOf { it.second }.coerceAtLeast(1); ctxL.forEachIndexed { i, (_, t) -> Box(Modifier.weight(t.toFloat() / tot).fillMaxHeight().background(PALETTE[i % PALETTE.size])) } }
            }
            Spacer(Modifier.width(8.dp))
            Text(if (max > 0) "${Fmt.tok(used)} / ${Fmt.tok(max)} · $pct%" else "服务端未给出上下文窗口", fontSize = 12.sp, fontWeight = FontWeight.Medium, color = if (max > 0) ctxColor(pct) else cs.onSurfaceVariant)
        }
        Row(Modifier.padding(top = 2.dp), verticalAlignment = Alignment.CenterVertically) {
            if (estimated) Text("估算值", fontSize = 10.sp, color = Color(0xFFF2A93B), modifier = Modifier.padding(end = 8.dp))
            Text(if (max > 0) "还剩 ${Fmt.tok((max - used).coerceAtLeast(0))}（${(100 - pct).coerceIn(0, 100)}%）；到压缩阈值前大约还能聊 ${(100 - pct) / 4} 轮" else "发一条消息后显示", fontSize = 10.5.sp, color = cs.onSurfaceVariant)
        }
        if (ctxL.isNotEmpty()) {
            FlowRow(horizontalArrangement = Arrangement.spacedBy(10.dp), verticalArrangement = Arrangement.spacedBy(4.dp), modifier = Modifier.padding(top = 6.dp)) {
                ctxL.forEachIndexed { i, (label, t) -> Row(verticalAlignment = Alignment.CenterVertically) { Box(Modifier.size(9.dp).background(PALETTE[i % PALETTE.size], RoundedCornerShape(2.dp))); Spacer(Modifier.width(4.dp)); Text("$label ${Fmt.tok(t)}", fontSize = 10.5.sp, color = cs.onSurfaceVariant) } }
            }
        } else Text("分类明细（系统提示 / 工具定义 / 技能 / 对话…）只对网关里活着的会话可用；旧会话显示累计值。", fontSize = 10.5.sp, color = cs.onSurfaceVariant, modifier = Modifier.padding(top = 4.dp))
        Spacer(Modifier.height(10.dp)); Divider()

        // ---- 生成速度（逐轮）
        Text("生成速度 · 逐轮", fontSize = 13.sp, fontWeight = FontWeight.SemiBold, modifier = Modifier.padding(top = 8.dp))
        if (turns.isEmpty()) Text("这个会话还没有在 App 里完成的轮次；发一条消息后这里会出现每轮的 tokens 与 t/s。", fontSize = 11.sp, color = cs.onSurfaceVariant, modifier = Modifier.padding(top = 4.dp))
        else TurnBars(turns)
        Spacer(Modifier.height(10.dp)); Divider()

        // ---- 历史
        Text("历史用量", fontSize = 13.sp, fontWeight = FontWeight.SemiBold, modifier = Modifier.padding(top = 8.dp))
        histErr?.let { Text(it, fontSize = 11.sp, color = cs.error, modifier = Modifier.padding(top = 2.dp)) }
        if (hist == null) { CircularProgressIndicator(Modifier.padding(8.dp).size(20.dp)); Text("读取中…", fontSize = 11.sp, color = cs.onSurfaceVariant); return@Sheet }
        val h = hist!!
        val now = System.currentTimeMillis(); val today = h.sum(now - 86_400_000L); val week = h.sum(now - 7 * 86_400_000L); val all = h.sum(0)
        Row(Modifier.fillMaxWidth().padding(top = 4.dp)) {
            Kpi("今天", Fmt.tok(today.total), "${today.sessions} 会话")
            Kpi("7 天", Fmt.tok(week.total), "${week.sessions} 会话")
            Kpi("${h.days} 天", Fmt.tok(all.total), "${all.sessions} 会话")
            Kpi("缓存命中", if (all.cache + all.input > 0) "${Math.round(all.cache * 100.0 / (all.cache + all.input))}%" else "—", "省下 ${Fmt.tok(all.cache)} 重读")
            if (h.hasCost) Kpi("费用", Fmt.usd(all.cost), "估算")
        }
        Spacer(Modifier.height(6.dp))
        DayBars(h.dayStats(14), h.hasCost)
        Spacer(Modifier.height(10.dp)); Divider()

        Text("按模型", fontSize = 13.sp, fontWeight = FontWeight.SemiBold, modifier = Modifier.padding(top = 8.dp))
        Row(Modifier.fillMaxWidth().padding(top = 4.dp, bottom = 2.dp)) {
            Text("模型", fontSize = 10.5.sp, color = cs.onSurfaceVariant, modifier = Modifier.weight(1.2f)); Text("会话", fontSize = 10.5.sp, color = cs.onSurfaceVariant, modifier = Modifier.width(36.dp))
            Text("输入", fontSize = 10.5.sp, color = cs.onSurfaceVariant, modifier = Modifier.width(56.dp)); Text("输出", fontSize = 10.5.sp, color = cs.onSurfaceVariant, modifier = Modifier.width(56.dp))
            Text("缓存读", fontSize = 10.5.sp, color = cs.onSurfaceVariant, modifier = Modifier.width(56.dp)); Text("消息", fontSize = 10.5.sp, color = cs.onSurfaceVariant, modifier = Modifier.width(40.dp))
        }
        h.byModel().forEach { t -> val m = t.first; val r = t.second; val n = t.third
            Row(Modifier.fillMaxWidth().padding(vertical = 2.dp)) {
            Text(m, fontSize = 12.sp, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1.2f)); Text(n.toString(), fontSize = 12.sp, modifier = Modifier.width(36.dp))
            Text(Fmt.tok(r.input), fontSize = 12.sp, modifier = Modifier.width(56.dp)); Text(Fmt.tok(r.output), fontSize = 12.sp, modifier = Modifier.width(56.dp))
            Text(Fmt.tok(r.cacheRead), fontSize = 12.sp, color = cs.onSurfaceVariant, modifier = Modifier.width(56.dp)); Text(r.messages.toString(), fontSize = 12.sp, color = cs.onSurfaceVariant, modifier = Modifier.width(40.dp))
        } }
        Spacer(Modifier.height(10.dp)); Divider()

        Text("最近会话（按时间）", fontSize = 13.sp, fontWeight = FontWeight.SemiBold, modifier = Modifier.padding(top = 8.dp))
        val rows = h.sessions.sortedByDescending { it.lastActive }
        // 最近 15 条用普通 Column：LazyColumn 套在 verticalScroll 里会让整个面板不渲染（实测）
        Column(Modifier.fillMaxWidth()) {
            for (s in rows.take(15)) {
                Row(Modifier.fillMaxWidth().clickable { vm.resume(s.id); vm.sheet.value = null }.padding(vertical = 6.dp), verticalAlignment = Alignment.CenterVertically) {
                    Column(Modifier.weight(1f)) {
                        Text(s.title.ifBlank { "(无标题)" } + if (s.id == vm.sessionId.value) " · 当前" else "", fontSize = 12.5.sp, maxLines = 1, overflow = TextOverflow.Ellipsis, fontWeight = if (s.id == vm.sessionId.value) FontWeight.SemiBold else FontWeight.Normal)
                        Text("${Fmt.ago(s.lastActive)} · ${s.model} · ${s.messages} 条消息 · ${s.tools} 次工具" + if (s.endReason.isNotBlank() && s.endReason != "null") " · ${s.endReason}" else "", fontSize = 10.5.sp, color = cs.onSurfaceVariant, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    }
                    Column(horizontalAlignment = Alignment.End) {
                        Text(Fmt.tok(s.total) + " tok", fontSize = 12.sp, fontWeight = FontWeight.Medium)
                        Text("in ${Fmt.tok(s.input)} · out ${Fmt.tok(s.output)}" + if (s.costEst > 0) " · ${Fmt.usd(s.costEst)}" else "", fontSize = 10.5.sp, color = cs.onSurfaceVariant)
                    }
                }
            }
        }
        Text("数据来自 ~/.hermes/state.db（侧车只读导出）；费用只有在配置了模型单价时才有。", fontSize = 10.sp, color = cs.onSurfaceVariant, modifier = Modifier.padding(top = 6.dp))
        @Suppress("UNUSED_VARIABLE") val keep = scope
    }
}

@Composable fun Modifier.horizontalScrollable(): Modifier = this.horizontalScroll(rememberScrollState())
