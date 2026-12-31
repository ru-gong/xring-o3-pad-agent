@file:OptIn(androidx.compose.foundation.layout.ExperimentalLayoutApi::class)
package dev.rugong.hermeschat

import android.app.Activity
import android.content.Context
import android.content.ContextWrapper
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import androidx.compose.ui.window.SecureFlagPolicy
import kotlinx.coroutines.*
import org.json.*
import java.util.UUID

private tailrec fun Context.activity():Activity = if(this is Activity)this else (this as ContextWrapper).baseContext.activity()
private fun JSONArray.entries()=List(length()){getJSONObject(it)}
private val states=mapOf("pending" to "待评审","reviewing" to "评审中","approved" to "待本人批准","revise" to "请修订","conflict" to "原文或权限变化","running" to "执行中","uncertain" to "待核实 · 禁止重发","failed" to "未完成","completed" to "已完成","cancelled" to "已取消","rejected" to "已拒绝")
@Composable fun BridgeSheet(vm:ChatController,close:()->Unit){
    val ctx=LocalContext.current
    val scope=rememberCoroutineScope()
    var configured by remember{mutableStateOf(BridgeSecrets.configured(ctx))}
    var pairedKey by remember{mutableStateOf("")}
    var busy by remember{mutableStateOf(false)}
    var status by remember{mutableStateOf(if(configured)"请连接已配置的系统 WireGuard" else "先导入 Mac 导出的 pad.json")}
    var page by remember{mutableStateOf(0)}
    var projects by remember{mutableStateOf<List<JSONObject>>(emptyList())}
    var project by remember{mutableStateOf(vm.bridgeSelection.value?.project.orEmpty())}
    var name by remember{mutableStateOf(vm.bridgeSelection.value?.name.orEmpty())}
    var mode by remember{mutableStateOf(vm.bridgeSelection.value?.mode ?: BridgeMode.AUTOMATIC.code)}
    val selectedMode = BridgeMode.fromCode(mode)
    var once by remember{mutableStateOf(vm.bridgeSelection.value?.once?:true)}
    var path by remember(project){mutableStateOf("")}
    var output by remember(project,mode,path){mutableStateOf("")}
    var tasks by remember(project){mutableStateOf<List<JSONObject>>(emptyList())}
    var detail by remember(project){mutableStateOf<JSONObject?>(null)}
    var fullDraft by remember(project,detail){mutableStateOf(false)}
    var question by remember(project){mutableStateOf("")}
    fun launch(block:suspend ()->Unit){
        if(busy)return
        busy=true;status=""
        scope.launch{
            try{block()}
            catch(e:CancellationException){status="已取消"}
            catch(e:RemoteError){status=e.detail}
            catch(_:Exception){status="操作未完成。请核对配对、系统 WG、Mac 在线状态和生物认证。写入结果需刷新核对。"}
            finally{busy=false}
        }
    }
    fun args()=JSONObject().put("project",project).put("mode",mode)
    fun ref(t:JSONObject)=taskArgs(project,mode,t,true)
    suspend fun remote(tool:String,a:JSONObject):Any=withContext(Dispatchers.IO){BridgeSecrets.client(ctx).call(tool,a)}
    fun loadProjects()=launch{
        projects=(remote("project_list",JSONObject()) as JSONArray).entries()
        if(projects.none{it.getString("id")==project}){project="";name="";vm.bridgeSelection.value=null}
        status="已连接 · "+projects.size+" 个已授权项目"
    }
    fun loadTasks()=launch{
        tasks=(remote("task_list",args()) as JSONArray).entries()
        status="近期任务 "+tasks.size+" 项"
        detail?.let{detail=remote("task_status",taskArgs(project,mode,it)) as JSONObject}
    }
    fun change(tool:String,t:JSONObject,extra:String="")=launch{
        val a=ref(t);if(extra.isNotBlank())a.put("text",extra)
        detail=remote(tool,a) as JSONObject;question=""
        status="已提交，请刷新查看最新结果"
    }
    val pick=rememberLauncherForActivityResult(ActivityResultContracts.OpenDocument()){uri->
        if(uri!=null)launch{
            withContext(Dispatchers.IO){
                val data=checkNotNull(ctx.contentResolver.openInputStream(uri)).use{readImport(it)}
                BridgeSecrets.store(ctx,data)
            }
            configured=true;project="";name="";projects=emptyList();vm.bridgeSelection.value=null
            status="已保存配对 · 点击连接"
        }
    }
    val gatewayPick=rememberLauncherForActivityResult(ActivityResultContracts.OpenDocument()){uri->
        if(uri!=null)launch{
            withContext(Dispatchers.IO){
                val data=checkNotNull(ctx.contentResolver.openInputStream(uri)).use{readImport(it)}
                BridgeSecrets.storeGateway(ctx,data)
            }
            vm.start()
            status="已保存本机 Hermes 配置，正在连接平板侧车"
        }
    }
    Dialog(onDismissRequest=close,properties=DialogProperties(usePlatformDefaultWidth=false,securePolicy=SecureFlagPolicy.SecureOn)){
        Surface(modifier=Modifier.fillMaxWidth(.94f).widthIn(max=1080.dp).fillMaxHeight(.91f),shape=MaterialTheme.shapes.extraLarge){
            Column(Modifier.padding(20.dp)){
                Row(verticalAlignment=Alignment.CenterVertically) {
                    Text("Mac 工作台",style=MaterialTheme.typography.titleLarge,modifier=Modifier.weight(1f))
                    TextButton(onClick=close){Text("返回对话")}
                }
                FlowRow(horizontalArrangement=Arrangement.spacedBy(8.dp)) {
                    listOf("项目与模式","资料与工具","任务与评审","配对").forEachIndexed{i,label->
                        FilterChip(selected=i==page,onClick={page=i},label={Text(label)},enabled=!busy)
                    }
                }
                if(busy) LinearProgressIndicator(Modifier.fillMaxWidth())
                Text(status,style=MaterialTheme.typography.bodySmall,color=MaterialTheme.colorScheme.primary)
                HorizontalDivider(Modifier.padding(vertical=10.dp))
                key(page,project){
                Column(Modifier.fillMaxWidth().weight(1f).verticalScroll(rememberScrollState()),verticalArrangement=Arrangement.spacedBy(10.dp)){
                    if(page==3||!configured){
                        Text("系统 WireGuard 由平板管理。本应用不建立 VPN。")
                        FlowRow(horizontalArrangement=Arrangement.spacedBy(8.dp)){
                            Button(enabled=!busy,onClick={pick.launch(arrayOf("application/json","text/plain","application/octet-stream"))}){Text("导入 pad.json")}
                            if(configured)OutlinedButton(enabled=!busy,onClick={launch{
                                BridgeSecrets.forget(ctx);configured=false;pairedKey="";projects=emptyList();project="";vm.bridgeSelection.value=null;status="已移除本机配对，请在 Mac 撤销旧凭据"
                            }}){Text("移除本机配对")}
                        }
                        Text("仅连接 ytb-lab 独立侧车 ${LAB_SIDECAR.removePrefix("http://")}。请使用独立令牌，勿外传。")
                        OutlinedButton(enabled=!busy&&!vm.running.value,onClick={gatewayPick.launch(arrayOf("application/json","text/plain","application/octet-stream"))}){Text("导入 hermes_config.json")}
                        if(configured){
                            Text("可选 · 远程确认需设备强生物认证。将下方公钥在 Mac 上登记并核对。未登记时请在 Mac 上确认。")
                            OutlinedButton(enabled=!busy,onClick={launch{pairedKey=BridgeSecrets.publicKey(ctx)}}){Text("显示审批公钥")}
                            if(pairedKey.isNotEmpty())SelectionContainer{Text(pairedKey)}
                        }
                    }else if(page==0){
                        Button(onClick=::loadProjects,enabled=!busy){Text("连接并刷新项目")}
                        projects.forEach{p->
                            val pid=p.os("id")
                            OutlinedButton(enabled=!busy,modifier=Modifier.fillMaxWidth(),onClick={
                                project=pid;name=p.os("name");mode=p.os("defaultMode").ifBlank{BridgeMode.AUTOMATIC.code}
                            }){Text((if(project==pid)"✓  " else "")+p.os("name")+"   ·   "+pid)}
                        }
                        if(project.isNotEmpty()){
                            Text("当前项目 · "+name)
                            Text("工作模式", style=MaterialTheme.typography.titleSmall)
                            FlowRow(horizontalArrangement=Arrangement.spacedBy(8.dp)){
                                BridgeMode.entries.forEach { option ->
                                    FilterChip(selected=selectedMode==option,onClick={mode=option.code},label={Text(option.title)},enabled=!busy)
                                }
                            }
                            Text(selectedMode?.detail ?: "请重新选择工作模式。")
                            Text("实际可用范围由 Mac 上的项目授权决定。", style=MaterialTheme.typography.bodySmall)
                            Row(verticalAlignment=Alignment.CenterVertically){
                                Checkbox(checked=once,onCheckedChange={once=it});Text("只用于下一条普通消息")
                            }
                            Button(enabled=!busy && selectedMode!=null,onClick={vm.bridgeSelection.value=BridgeSelection(project,name,mode,once);close()}){Text("在 Hermes 对话中使用")}
                        }
                    }else if(project.isEmpty()){Text("请先选择已授权的项目。")}
                    else if(selectedMode==null){Text("请在「项目与模式」中重新选择工作模式。")}
                    else if(page==1){
                        Text(name+" · "+selectedMode.title)
                        OutlinedTextField(path,{path=it;status=""},enabled=!busy,label={Text("相对路径或搜索词")},modifier=Modifier.fillMaxWidth(),singleLine=true)
                        FlowRow(horizontalArrangement=Arrangement.spacedBy(6.dp)){
                            listOf("目录" to "project_tree","读取" to "project_read","搜索" to "project_search","Git" to "project_git_status","差异" to "project_diff","工具" to "capability_list").forEach{(label,tool)->
                                OutlinedButton(enabled=!busy,onClick={launch{
                                    output=""
                                    val a=args()
                                    if(tool=="project_search")a.put("query",path)
                                    else if(tool in listOf("project_tree","project_read","project_diff"))a.put("path",path)
                                    val value=remote(tool,a)
                                    output=when(value){
                                        is JSONObject->value.os("text").ifEmpty{value.toString(2)}
                                        is JSONArray->value.toString(2)
                                        else->value.toString()
                                    }
                                }}){Text(label)}
                            }
                        }
                        SelectionContainer{Text(output)}
                    }else{
                        Row(verticalAlignment=Alignment.CenterVertically){
                            Text(name,Modifier.weight(1f))
                            OutlinedButton(enabled=!busy,onClick=::loadTasks){Text("刷新任务")}
                        }
                        if(detail==null)tasks.forEach{t->
                            OutlinedButton(modifier=Modifier.fillMaxWidth(),enabled=!busy,onClick={launch{
                                detail=remote("task_status",taskArgs(project,mode,t)) as JSONObject;question=""
                            }}){Text((states[t.os("status")]?:"")+" · "+t.os("title"))}
                        }
                        detail?.let{t->
                            val st=t.os("status")
                            TextButton(enabled=!busy,onClick={detail=null;question=""}){Text("‹ 全部任务")}
                            Text(t.os("title")+" · v"+t.getInt("version")+" · "+states[st],style=MaterialTheme.typography.titleMedium)
                            Text(t.os("id"),style=MaterialTheme.typography.labelMedium)
                            if(t.os("diff").isNotEmpty()){
                                Text(if(t.os("kind")=="tool")t.os("service")+" / "+t.os("tool") else t.os("path"))
                                SelectionContainer{Text(t.os("diff"))}
                                TextButton(onClick={fullDraft=!fullDraft}){Text(if(fullDraft)"收起全文" else "查看完整提案")}
                                if(fullDraft)SelectionContainer{Text(t.os("content"))}
                            }else if(t.os("kind")=="analysis")SelectionContainer{Text(t.os("content"))}
                            if(st=="approved" && t.optLong("deadline")<=System.currentTimeMillis()/1000)
                                Text("此版本已过期，请重新评审",color=MaterialTheme.colorScheme.error)
                            if(t.os("error").isNotEmpty())Text(t.os("error"),color=MaterialTheme.colorScheme.error)
                            t.getJSONArray("messages").entries().forEach{m->
                                Text(if(m.os("role")=="user")"补充意见" else "Mac 独立 Agent",color=MaterialTheme.colorScheme.primary)
                                SelectionContainer{Text(m.os("text"))}
                            }
                            if(t.os("receipt").isNotEmpty()&&t.os("receipt")!=t.os("review"))SelectionContainer{Text(t.os("receipt"))}
                            if(st in listOf("approved","revise","pending")||t.os("kind")=="analysis"&&st=="completed"){
                                OutlinedTextField(question,{question=it},label={Text("追加意见或输入完整替换草案")},modifier=Modifier.fillMaxWidth())
                                FlowRow(horizontalArrangement=Arrangement.spacedBy(8.dp)){
                                    if(t.os("kind")=="analysis")Button(enabled=!busy&&question.isNotBlank(),onClick={change("agent_continue",t,question)}){Text("继续分析")}
                                    else{
                                        OutlinedButton(enabled=!busy,onClick={change(if(question.isBlank())"review_request" else "review_discuss",t,question)}){Text("讨论并重审")}
                                        OutlinedButton(enabled=!busy&&question.isNotBlank(),onClick={change("proposal_revise",t,question)}){Text("替换草案并重审")}
                                        OutlinedButton(enabled=!busy,onClick={change("task_cancel",t)}){Text("取消提案")}
                                    }
                                }
                            }
                            if(st=="approved")Button(enabled=!busy&&question.isBlank()&&t.optLong("deadline")>System.currentTimeMillis()/1000,onClick={launch{
                                val a=ref(t)
                                val client=withContext(Dispatchers.IO){BridgeSecrets.client(ctx)}
                                val c=withContext(Dispatchers.IO){client.device("challenge",a)}
                                val latest=c.getJSONObject("task")
                                for(k in listOf("id","version","title","diff","content","base","project","review","nonce","scope","deadline","kind","path","tool","service")) require(t.get(k)==latest.get(k))
                                val signed=BridgeSecrets.sign(ctx.activity(),t,c.getString("payload"))
                                detail=withContext(Dispatchers.IO){client.device("signed",a.put("signature",signed))}
                            }}){Text("本人核验并执行此版本")}
                        }
                    }
                }}
            }
        }
    }
}
