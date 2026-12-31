@file:OptIn(androidx.compose.material3.ExperimentalMaterial3Api::class)

package dev.rugong.hermeschat

import androidx.compose.foundation.clickable
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.launch
import org.json.JSONArray

@Composable
fun Sheet(title: String, vm: ChatController, content: @Composable ColumnScope.() -> Unit) {
    val scope = rememberCoroutineScope()
    ModalBottomSheet(onDismissRequest = { vm.sheet.value = null }, containerColor = MaterialTheme.colorScheme.surfaceContainer) {
        Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(horizontal = 16.dp).padding(bottom = 24.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text(title, fontSize = 18.sp, fontWeight = FontWeight.SemiBold, modifier = Modifier.weight(1f))
                TextButton(onClick = { vm.sheet.value = null }) { Text("关闭") }
            }
            content()
        }
    }
}

/** 定时任务：cron.manage list / add / pause / resume / remove。列表放上面（建完立刻能看到），表单放下面 */
@Composable
fun CronSheet(vm: ChatController) {
    Sheet("定时任务", vm) {
        val jobs by vm.cronJobs.collectAsState()
        val notice by vm.notice.collectAsState()
        var expand by remember { mutableStateOf(jobs.isEmpty()) }
        notice?.let { Text(it, fontSize = 12.sp, color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(bottom = 4.dp)) }
        if (jobs.isEmpty() && !expand) Text("还没有定时任务", fontSize = 13.sp, color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(vertical = 8.dp))
        for (j in jobs) {
            Column(Modifier.fillMaxWidth().padding(vertical = 6.dp)) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Text(j.name, fontWeight = FontWeight.SemiBold, modifier = Modifier.weight(1f), maxLines = 1, overflow = TextOverflow.Ellipsis)
                    Text(if (j.paused) "已暂停" else "启用", fontSize = 12.sp, color = if (j.paused) MaterialTheme.colorScheme.onSurfaceVariant else Color(0xFF4CAF50))
                }
                Text(j.schedule + (if (j.next.isNotBlank()) "　下次：" + j.next.replace("T", " ").substringBefore("+") else ""), fontSize = 12.sp, color = MaterialTheme.colorScheme.onSurfaceVariant)
                if (j.prompt.isNotBlank()) Text(j.prompt, fontSize = 13.sp, maxLines = 3, overflow = TextOverflow.Ellipsis)
                Row(horizontalArrangement = Arrangement.spacedBy(6.dp), modifier = Modifier.padding(top = 2.dp)) {
                    TextButton(onClick = { vm.cronAction(if (j.paused) "resume" else "pause", j.name) }) { Text(if (j.paused) "恢复" else "暂停") }
                    TextButton(onClick = { vm.cronAction("remove", j.name) }) { Text("删除", color = MaterialTheme.colorScheme.error) }
                    TextButton(onClick = { vm.draft.value = "把定时任务「${j.name}」改成："; vm.sheet.value = null }) { Text("用对话改") }
                }
            }
            Divider()
        }
        if (expand) {
            var name by remember { mutableStateOf("") }; var schedule by remember { mutableStateOf("") }; var prompt by remember { mutableStateOf("") }
            Text("新建：计划写法如「every day 09:00」「every 30m」「monday 08:00」或 cron 表达式；到点后 Hermes 会用这条提示词自己开一轮。", fontSize = 12.sp, color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(top = 6.dp))
            OutlinedTextField(value = name, onValueChange = { name = it }, label = { Text("名称（可选，同名会覆盖）") }, modifier = Modifier.fillMaxWidth(), singleLine = true)
            OutlinedTextField(value = schedule, onValueChange = { schedule = it }, label = { Text("计划 / 时间") }, modifier = Modifier.fillMaxWidth(), singleLine = true)
            OutlinedTextField(value = prompt, onValueChange = { prompt = it }, label = { Text("到点要做什么（提示词）") }, modifier = Modifier.fillMaxWidth(), minLines = 2)
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp), modifier = Modifier.padding(top = 6.dp)) {
                Button(onClick = { vm.cronAdd(name.ifBlank { "job-" + System.currentTimeMillis() / 1000 }, schedule, prompt); name = ""; schedule = ""; prompt = "" },
                    enabled = schedule.isNotBlank() && prompt.isNotBlank()) { Text("创建定时任务") }
                if (jobs.isNotEmpty()) TextButton(onClick = { expand = false }) { Text("收起") }
            }
        } else TextButton(onClick = { expand = true }) { Text("＋ 新建定时任务") }
    }
}

/** 模型选择：model.options → session.mutate model（受保护目标会弹确认） */
@Composable
fun ModelSheet(vm: ChatController) {
    Sheet("模型", vm) {
        val providers by vm.modelProviders.collectAsState()
        val notice by vm.notice.collectAsState()
        val current by vm.title.collectAsState()
        if (vm.sessionId.value == null) Text("新对话还没建立会话，切换模型会在第一条消息发出后生效于该会话；也可以直接用 /model <名称>。", fontSize = 12.sp, color = MaterialTheme.colorScheme.onSurfaceVariant)
        notice?.let { Text(it, fontSize = 12.sp, color = MaterialTheme.colorScheme.error) }
        val arr = providers
        if (arr == null) { CircularProgressIndicator(Modifier.padding(16.dp)); Text("读取中…", fontSize = 12.sp); return@Sheet }
        LazyColumn(Modifier.fillMaxWidth().heightIn(max = 560.dp)) {
            items((0 until arr.length()).toList()) { pi ->
                val p = arr.getJSONObject(pi)
                var open by remember { mutableStateOf(p.optBoolean("is_current")) }
                Row(Modifier.fillMaxWidth().clickable { open = !open }.padding(vertical = 8.dp), verticalAlignment = Alignment.CenterVertically) {
                    Text((if (open) "▾ " else "▸ ") + p.os("name"), fontWeight = FontWeight.SemiBold, modifier = Modifier.weight(1f))
                    if (p.optBoolean("is_current")) Text("当前", fontSize = 12.sp, color = Color(0xFF4CAF50))
                }
                if (open) {
                    val models = p.optJSONArray("models") ?: JSONArray()
                    Column(Modifier.padding(start = 16.dp)) {
                        for (mi in 0 until models.length()) {
                            val m = models.getString(mi)
                            Text(m, fontSize = 14.sp, modifier = Modifier.fillMaxWidth().clickable { vm.pickModel(m, p.os("slug")) }.padding(vertical = 6.dp))
                        }
                    }
                }
                Divider()
            }
        }
    }
}

/** 技能：complete.slash "/" 里 kind=skill 的项；点一下把 /<skill> 填进输入框 */
@Composable
fun SkillsSheet(vm: ChatController) {
    Sheet("技能", vm) {
        val skills by vm.skillList.collectAsState()
        Text("点一项填入输入框，后面跟你的要求；也可以直接敲 /看补全。", fontSize = 12.sp, color = MaterialTheme.colorScheme.onSurfaceVariant)
        Spacer(Modifier.height(6.dp))
        if (skills.isEmpty()) { CircularProgressIndicator(Modifier.padding(12.dp)); Text("读取中…", fontSize = 12.sp) }
        LazyColumn(Modifier.fillMaxWidth().heightIn(max = 560.dp)) {
            items(skills) { s ->
                Column(Modifier.fillMaxWidth().clickable { vm.draft.value = "/" + s.text.trim() + " "; vm.sheet.value = null }.padding(vertical = 8.dp)) {
                    Text(s.display, color = MaterialTheme.colorScheme.primary, fontWeight = FontWeight.SemiBold)
                    Text(s.meta, fontSize = 12.sp, color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
                Divider()
            }
        }
    }
}

/** 命令目录：commands.catalog */
@Composable
fun HelpSheet(vm: ChatController) {
    Sheet("命令", vm) {
        val pairs by vm.helpPairs.collectAsState()
        Text("本地处理：/new /stop /model /cron /skills /rename <标题>；其余命令发给 Hermes（含技能）。@ 可引用文件、目录、git diff 等。", fontSize = 12.sp, color = MaterialTheme.colorScheme.onSurfaceVariant)
        Spacer(Modifier.height(6.dp))
        if (pairs.isEmpty()) { CircularProgressIndicator(Modifier.padding(12.dp)) }
        LazyColumn(Modifier.fillMaxWidth().heightIn(max = 560.dp)) {
            items(pairs) { (c, d) ->
                Row(Modifier.fillMaxWidth().padding(vertical = 5.dp)) {
                    Text(c, color = MaterialTheme.colorScheme.primary, fontSize = 13.sp, modifier = Modifier.width(150.dp))
                    Text(d, fontSize = 13.sp, color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = 2, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
                }
            }
        }
    }
}
