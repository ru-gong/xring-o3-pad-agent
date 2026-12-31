package dev.rugong.hermeschat

import org.json.JSONArray
import org.json.JSONObject
import java.util.Calendar

/** 当前会话的累计用量（message.complete.usage / session.usage 事件里的 usage 对象，字段见 gateway/session_usage.py::tui_usage） */
data class LiveUsage(
    val model: String = "", val input: Int = 0, val output: Int = 0, val reasoning: Int = 0, val prompt: Int = 0, val completion: Int = 0,
    val total: Int = 0, val calls: Int = 0, val contextUsed: Int = 0, val contextMax: Int = 0, val contextPercent: Int = 0,
    val cacheHitPct: Int = -1, val avgTps: Double? = null, val avgLatency: Double? = null, val compressions: Int = 0, val estimated: Boolean = false,
    val at: Long = System.currentTimeMillis()) {
    companion object {
        fun from(o: JSONObject): LiveUsage {
            fun i(k: String) = if (o.has(k) && !o.isNull(k)) o.optInt(k) else 0
            fun d(k: String): Double? = if (o.has(k) && !o.isNull(k)) o.optDouble(k).takeIf { !it.isNaN() } else null
            return LiveUsage(model = o.os("model"), input = i("input"), output = i("output"), reasoning = i("reasoning"), prompt = i("prompt"), completion = i("completion"),
                total = i("total"), calls = i("calls"), contextUsed = i("context_used"), contextMax = i("context_max"), contextPercent = i("context_percent"),
                cacheHitPct = if (o.has("cache_hit_pct")) i("cache_hit_pct") else -1, avgTps = d("avg_tps"), avgLatency = d("avg_latency_s"),
                compressions = i("compressions"), estimated = o.optBoolean("context_estimated"))
        }
    }
    val hasData: Boolean get() = input > 0 || output > 0 || calls > 0
}

/** 一轮对话的增量用量（App 自己从累计计数器的差值算出来；旧会话没有逐轮数据） */
data class TurnUsage(val t: Long, val input: Int, val output: Int, val reasoning: Int, val contextUsed: Int, val contextMax: Int, val tps: Double?, val calls: Int)

/** state.db sessions 一行（侧车 /usage 导出） */
data class UsageRow(
    val id: String, val title: String, val source: String, val model: String, val startedAt: Double, val lastActive: Double,
    val messages: Int, val tools: Int, val input: Int, val output: Int, val cacheRead: Int, val reasoning: Int, val costEst: Double, val calls: Int, val endReason: String) {
    companion object {
        fun from(o: JSONObject): UsageRow = UsageRow(
            id = o.os("id"), title = o.os("title").ifEmpty { o.os("display_name") }, source = o.os("source"), model = o.os("model"),
            startedAt = o.optDouble("started_at"), lastActive = o.optDouble("last_activity_at").takeIf { it > 0 } ?: o.optDouble("started_at"),
            messages = o.optInt("message_count"), tools = o.optInt("tool_call_count"), input = o.optInt("input_tokens"), output = o.optInt("output_tokens"),
            cacheRead = o.optInt("cache_read_tokens"), reasoning = o.optInt("reasoning_tokens"), costEst = o.optDouble("estimated_cost_usd"),
            calls = o.optInt("api_call_count"), endReason = o.os("end_reason"))
    }
    val total: Int get() = input + output
}

data class DayStat(val dayStart: Long, val input: Int, val output: Int, val cache: Int, val sessions: Int, val cost: Double, val calls: Int) {
    val total: Int get() = input + output
}

class UsageHistory(val days: Int, val sessions: List<UsageRow>) {
    private fun dayStart(t: Double): Long { val c = Calendar.getInstance(); c.timeInMillis = (t * 1000).toLong(); c.set(Calendar.HOUR_OF_DAY, 0); c.set(Calendar.MINUTE, 0); c.set(Calendar.SECOND, 0); c.set(Calendar.MILLISECOND, 0); return c.timeInMillis }

    /** 最近 n 天（含今天），没有数据的天补零，按日期升序 */
    fun dayStats(n: Int = 14): List<DayStat> {
        val today = dayStart(System.currentTimeMillis() / 1000.0)
        val map = HashMap<Long, DayStat>()
        for (s in sessions) {
            val d = dayStart(s.lastActive); val cur = map[d]
            map[d] = DayStat(d, (cur?.input ?: 0) + s.input, (cur?.output ?: 0) + s.output, (cur?.cache ?: 0) + s.cacheRead, (cur?.sessions ?: 0) + 1, (cur?.cost ?: 0.0) + s.costEst, (cur?.calls ?: 0) + s.calls)
        }
        return (0 until n).map { i -> val d = today - i * 86400_000L; map[d] ?: DayStat(d, 0, 0, 0, 0, 0.0, 0) }.reversed()
    }
    /** today = 最近 24h；week = 最近 7 天 */
    fun sum(sinceMs: Long): DayStat {
        val now = System.currentTimeMillis(); var i = 0; var o = 0; var c = 0; var n = 0; var cost = 0.0; var calls = 0
        for (s in sessions) if (s.lastActive * 1000 >= sinceMs) { i += s.input; o += s.output; c += s.cacheRead; n++; cost += s.costEst; calls += s.calls }
        return DayStat(sinceMs, i, o, c, n, cost, calls)
    }
    fun byModel(): List<Triple<String, UsageRow, Int>> = sessions.groupBy { it.model.ifEmpty { "—" } }.map { (m, list) ->
        Triple(m, UsageRow("", "", "", m, 0.0, 0.0, list.sumOf { it.messages }, list.sumOf { it.tools }, list.sumOf { it.input }, list.sumOf { it.output }, list.sumOf { it.cacheRead }, list.sumOf { it.reasoning }, list.sumOf { it.costEst }, list.sumOf { it.calls }, ""), list.size)
    }.sortedByDescending { it.second.total }
    val hasCost: Boolean get() = sessions.any { it.costEst > 0 }
}

object Fmt {
    fun tok(n: Int): String = when { n < 1000 -> n.toString(); n < 10_000 -> "%.1fk".format(n / 1000.0).replace(".0k", "k"); n < 1_000_000 -> "%.0fk".format(n / 1000.0); else -> "%.2fM".format(n / 1_000_000.0) }
    fun tok(n: Long): String = tok(n.toInt())
    fun usd(v: Double): String = if (v <= 0) "—" else if (v < 0.01) "<$0.01" else "$%.2f".format(v)
    fun mdhm(ms: Long): String = java.text.SimpleDateFormat("MM-dd HH:mm", java.util.Locale.getDefault()).format(java.util.Date(ms))
    fun hm(ms: Long): String = java.text.SimpleDateFormat("MM/dd", java.util.Locale.getDefault()).format(java.util.Date(ms))
    fun ago(t: Double): String { val d = System.currentTimeMillis() / 1000.0 - t; return when { d < 60 -> "刚刚"; d < 3600 -> "${(d / 60).toInt()} 分钟前"; d < 86400 -> "${(d / 3600).toInt()} 小时前"; else -> "${(d / 86400).toInt()} 天前" } }
    fun dur(s: Double): String = if (s < 60) "%.0fs".format(s) else if (s < 3600) "%.0fm".format(s / 60) else "%.1fh".format(s / 3600)
}
