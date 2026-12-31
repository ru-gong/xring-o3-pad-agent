# 虚拟屏（VDisplay）与暗屏模式

## 何时用
- 用户要求“息屏也能干”或不想被打扰当前主屏：主屏任务用 `dark`（暗屏不锁屏）；要并行/隔离的 App 用虚拟屏 `--display vd`。
- 用户真按电源键 = 系统休眠 → 所有 App（含虚拟屏上的）全部 pause，虚拟屏解决不了这一点，只有 dark 模式能让息屏后继续跑。

## VDisplay.java（scripts/，纯反射不依赖 android.jar，编译成 vd.jar）
命令：
- `create NAME W H DPI`：`DisplayManager.createVirtualDisplay(VirtualDisplayConfig)`，flags = PUBLIC(1) | SHOULD_SHOW_SYSTEM_DECORATIONS(1<<9) | TRUSTED(1<<10) | OWN_DISPLAY_GROUP(1<<11) | ALWAYS_UNLOCKED(1<<12)，Surface 用自己的 ImageReader（RGBA_8888, maxImages 3）；循环 `acquireLatestImage` 保留最新帧，看到 `/data/local/tmp/vd_shot` 就写 `/data/local/tmp/vd_frame.png`（先写 tmp 再 rename）。进程退出 = 虚拟屏销毁。
- `dump <displayId>`：输出 uiautomator 同款 XML（控件树），是 pad_ctl 所有 `inspect` 的底层。
- `power off|lock`：只持 SCREEN_BRIGHT_WAKE_LOCK（tag Hermes:DarkScreen）；`power on` 是空操作（亮度由 pad_ctl 恢复）。
- `probe`：打印 SurfaceControl/DisplayManager 里含 display 的隐藏方法签名，排查系统 API 变动时用。

pad_ctl 侧：`vd` 返回 display_id；`inspect|tap|swipe|intent --display vd`（其它子命令 `--display <id>`）；`vd-off` 销毁；`dark`/`undark`；`vd_grab()` 用触发文件取帧；`vd_dump_tree()` 取树。

## 读屏：控件树优先
- 主屏：`UiAutomation.connect(FLAG_DONT_SUPPRESS_ACCESSIBILITY_SERVICES)` 后 `getWindows()` 全量窗口（比 uiautomator 更全，连无文字的可点行都有）。
- 虚拟屏：Android 17 的 `getWindows()` **不包含虚拟屏窗口**（系统 AccessibilityManager 的 dumpsys 里能看到，但客户端 API 过滤掉了），退而取 `getRootInActiveWindow()`，并用 `dumpsys accessibility` 核对该窗口 id 确实在目标 display 上，核不上就返回空树。
- **活动窗口是全局的、会被最近启动/聚焦的 App 抢走**：`uiautomator dump` 只给活动窗口，虚拟屏存在时它可能返回任一屏的树，所以已弃用（仅作主屏兜底）。虚拟屏要成为活动窗口必须持有焦点：`am start --display` 会抢到焦点，用户一碰主屏焦点就回去；`inspect --display vd` 拿到空树时自动 `input -d <id> tap 10 40`（状态栏左上角，触摸会把焦点带到那块屏）再重试，仍空才降级 OCR。
- 截图：`screencap -d <虚拟屏id>` 报 `Display Id not valid`，只能用 ImageReader 的 `vd_frame.png`（仅用于 OCR 兜底和看图）。

## 暗屏模式
- `dark`：记住当前亮度（写到 /data/local/tmp/hermes_dark_brightness）→ 启动 `VDisplay power off` 守护持亮屏锁 → `cmd display set-brightness 0`（系统夹到最低 0.0017）。系统不休眠、不锁屏，截图/控件树/点击/虚拟屏全部照常。
- `undark`：kill 守护 → 恢复亮度（自动亮度随后会自己再调）。
- 真面板熄灭做不了：Android 17 的 `SurfaceControl.Builder().build()` 无父图层不再产生 display，`android.window.DisplayControl` 加了 services.jar 也找不到，`getInternalDisplayToken/setDisplayPowerMode(IBinder)` 都不存在。

## 编译与运行
- `pkg install ecj d8`（会带 openjdk-21）→ `javac -Xlint:-options --release 8 VDisplay.java` → `d8 --output vd.jar --min-api 29 VDisplay.class 'VDisplay$Callable.class'`。
- 运行：`CLASSPATH=/data/local/tmp/vd.jar LD_LIBRARY_PATH=/system/lib64 app_process /system/bin VDisplay <cmd>`；常驻进程用 `setsid nohup sh -c '...' > log 2>&1 </dev/null &`。

## 写 app_process 工具的坑（按步骤）
1. 拿 Context：`ActivityThread.systemMain()` 前必须 `Looper.prepare()/prepareMainLooper()`，否则 ActivityThread$H 构造抛异常。
2. 系统上下文的包名是 android(uid 1000)，与 shell uid 不符会被拒（`packageName must match the owner uid`），要 `createPackageContext("com.android.shell", 3)`；唤醒锁也从这个上下文拿。
3. `EVIOCGBIT`/`ImageReader.newInstance` 等 int 常量直接写数值（RGBA_8888=1）；EVIOCGBIT 的 len 必须是 sizeof(long) 整数倍否则 EINVAL。
4. `Bitmap.copyPixelsFromBuffer` 参数是 `java.nio.Buffer`，不是 ByteBuffer。
5. 用 UiAutomation：`AccessibilityInteractionClient` 构造时要 `new Handler(Looper.getMainLooper())`，主线程必须先 prepare；取节点的流程必须跑在 HandlerThread 上，若在主 looper 线程调用会走“同线程消息”路径而主线程不 loop → 死锁；`HandlerThread.getLooper()` 在线程尚未 alive 时返回 null，要轮询；非 daemon 的 HandlerThread 让进程不退出、`adb shell` 会挂死，打完必须 `System.exit(0)`。
6. stdout 是 XML/结果通道，调试信息一律走 stderr；异常去 logcat 看。
