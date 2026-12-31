package dev.rugong.hermeschat

import android.os.Bundle
import android.view.KeyEvent
import android.widget.FrameLayout
import androidx.activity.ComponentActivity
import androidx.activity.enableEdgeToEdge
import androidx.compose.ui.platform.ComposeView
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel

/**
 * Hermes Pad Chat v0.2 —— Compose 纯原生。协议客户端在 [Gateway]/[ChatController]，
 * 连接经 Termux 侧车代理（从加密存储读取本机配置）。
 * manifest 里 configChanges 全声明，旋转/键盘弹出不重建 Activity，连接与状态常驻。
 */
class MainActivity : ComponentActivity() {
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main)
    private lateinit var vm: ChatController

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        vm = ChatController(applicationContext, scope).also { it.start() }
        setContentView(PreImeHost())
    }

    /**
     * 硬键盘按键会先经 ViewRootImpl 的 ImeInputStage 交给输入法（实测 Activity.dispatchKeyEvent 收不到字母，
     * 敲 /pad 时 p-a-d 全被百度输入法合成成拼音候选）。ComposeView 是 final 的，所以用这层 FrameLayout
     * 在 dispatchKeyEventPreIme 阶段先问 [ChatController.preImeKey]：返回 true 就吃掉，输入法碰不到。
     */
    private inner class PreImeHost : FrameLayout(this@MainActivity) {
        private val eaten = HashSet<Int>()

        init {
            addView(ComposeView(this@MainActivity).also { cv -> cv.setContent { ChatApp(vm) } })
        }

        override fun dispatchKeyEventPreIme(event: KeyEvent): Boolean {
            val hook = vm.preImeKey ?: return super.dispatchKeyEventPreIme(event)
            if (event.action == KeyEvent.ACTION_DOWN) {
                if (hook(event)) { if (event.repeatCount == 0) eaten += event.keyCode; return true }
                return super.dispatchKeyEventPreIme(event)
            }
            return if (eaten.remove(event.keyCode)) true else super.dispatchKeyEventPreIme(event)
        }
    }

    override fun onDestroy() {
        vm.gateway.disconnect()
        scope.cancel()
        super.onDestroy()
    }
}
