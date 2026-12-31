---
name: pad-control
description: 读取并操控小米平板主屏与虚拟屏：控件树读屏、自动解锁、暗屏模式、ADB自动重连。
---
# 小米平板单机操控与自进化指南

所有命令通过 `/data/data/com.termux/files/usr/bin/python3 $HERMES_SKILL_DIR/scripts/pad_ctl.py <action>`（下文简写 `pad_ctl.py`；务必显式用 Termux 原生 python3，RapidOCR/ONNX Runtime 在那个环境）。actions：`inspect | tap | swipe | paste | key | intent | clipboard | vd | vd-off | dark | undark | unlock | lock | keyguard`。

## 0. 先决：ADB 回环自动重连（不用端口、不依赖局域网 IP）
- 无在线设备时 `pad_ctl.py` 自动扫回环端口重连（约 20 秒），前提只是 开发者选项 → 无线调试 开着；配对是永久的，提示 unauthorized 才需重新配对（靠对话做不到，见 references/adb-and-device-daemons.md）。
- 自动重连时会顺手幂等拉起设备端常驻进程 `pin_shortcut.sh`（防 HyperOS 亮屏后吞 Win/Alt+Tab）和 `kb_proxy`（远程控 Mac 时 Alt↔Win 按前台自动对调，并提供无明文的打字通道）。验证：`adb shell settings get system is_custom_shortcut_effective` 为 0，`adb shell pgrep -x kb_proxy` 有 PID。细节与排查全在 references/adb-and-device-daemons.md。
- 不要 `pkill -f`，用 `pad_ctl.kill_matching()`；守护只能 `kill -9`。

## 1. 读屏（优先执行，主屏和虚拟屏都拿控件树）
- 给模型读屏默认用 `pad_ctl.py inspect --compact --brief`：丢掉无文字/描述的纯布局节点，节点输出为 `[id, cls, text|desc, cx, cy, "C"]` 数组，实测同一屏 21KB → 6.8KB（省 68% token）；需要 bounds/rid 做精细操作或给 `--img-ocr` 裁图时再用完整格式。需要识别聊天图片气泡文字加 `--img-ocr`；虚拟屏加 `--display vd`（或具体 id）。每次操作后对比 `screen_hash` 判断界面是否实质变化，单次最多 255 个节点（`--max-items`）。
- 读屏效率设计参考 typesafe-computer-use（jev）的 perception：a11y 控件优先、OCR 只补文字，合并后按阅读序截断；连续 3 次动作 `screen_hash` 不变即视为卡住，换策略而不是盲点。它的“小分类器每步选动作、大模型只写自由文本”需要 TypeSafe（typesafe.ai）付费 API key，当前未接入；没有 key 时决策由主模型做，先用 `--brief` 控制成本。
- 返回 `status: HUMAN_REQUIRED` 有两种含义，都立即停止点击、通知用户：FLAG_SECURE 安全黑屏（密码/支付页）；锁屏且无法自动解锁。
- 控件树底层是 `VDisplay dump <displayId>`（按屏取窗口，不受“活动窗口”漂移影响）；空树/毒树（小程序、H5、应用商店页）自动降级 RapidOCR，属正常现象。虚拟屏的焦点/活动窗口规则见 references/virtual-display-and-dark-mode.md。
- 用户质疑“为什么不能用 X 方案”时，先用 `dumpsys`（accessibility/window/display/input）看系统层面到底有没有这个能力，再下结论；“系统工具不支持”不等于“系统不支持”，常常自己写个工具就能绕过工具层的限制。
- 微信节点 `clickable` 常失真为 false，含 text/content-desc 的节点一律按坐标可点。

## 2. 执行动作
- 拟人点击 `tap --x --y`；滑动 `swipe --x --y --x2 --y2 --dur`；中文先 tap 输入框再 `paste --text "..."`（剪贴板 + KEYCODE_PASTE 279）；按键 `key --keycode`（返回=4 桌面=3 回车=66 亮屏=224 息屏=223）；DeepLink `intent --uri "snssdk1128://search"`；读剪贴板 `clipboard`。
- 所有动作支持 `--display vd|<id>` 定向到虚拟屏。
- 动手前先看谁在前台（`adb shell dumpsys activity activities | grep -m1 topResumedActivity`）：用户很可能正在同一块屏上用浏览器里的 Hermes Dashboard 跟你对话，会把前台抢回去；关键点击序列在一个 terminal 调用里连做（打开→inspect→tap），别拆成多轮。息屏中不要主动唤醒用户屏幕除非任务需要；测试完恢复原状态。

## 3. 锁屏与主动解锁（已实测通过：锁屏 20 秒后 5.5 秒解锁，numFailures=0）
- **PIN 永远不进对话**：不要问、不要让用户发到聊天里、不要 cat 这个文件。用户自己在 Termux 写入 `~/.hermes/secrets/pad_pin`（`nano ~/.hermes/secrets/pad_pin`，末尾多个回车没关系会 strip；目录 0700，文件 0600，adb shell 读不到），`pad_ctl.py keyguard` 看 `pin_configured`。
- `inspect`/`tap` 前检测到 `isKeyguardShowing=true` 会自动走 `unlock`：`KEYCODE_WAKEUP` → **从底边快速上滑**（`input swipe w/2 h-30 → h*0.22`，250ms；中部慢滑不会弹 PIN 盘）→ `dumpsys activity service com.android.systemui` 看 `mBouncerVisible=true` 确认 PIN 盘已出（最多 3 次）→ 解析同一份 dump 的锁屏视图树拿 `NumPadKey` 的 `app:id/key0..key9` 坐标 → 逐位 `human_tap` 数字键 → 校验。`unlock`/`lock`（息屏即锁）/`keyguard` 可单独调用。做任务期间用 `dark` 持亮屏锁，平板不会中途自动锁屏。
- 坐标算法：dump 里 View.toString 的坐标是**相对父容器**的，按缩进层级把各级 left/top 累加成绝对坐标；bouncer 子树有两份取第一份；正则里 rid 必须写成 `[^\s\}]+`（排除空白和右花括号；用 `\S+` 会把 `}` 一起吃掉导致整行不匹配）。
- 踩过的坑：① 锁屏会丢弃**所有键盘注入**（`input text`、kb_proxy 虚拟键盘打的数字全石沉大海，`numFailures` 保持 0 即证明没进 PIN 框），只能点屏幕上的 PIN 盘；② 锁屏在 a11y 树里只有 NotificationShade 外壳（时钟/人脸解锁/通知），PIN 盘 EditText 和按钮都不在，找 EditText 聚焦那条路找不到东西；③ 锁屏截图全黑（FLAG_SECURE），`screencap` 均值 0，要靠 `isKeyguardShowing` 和支付页黑屏区分；④ 锁屏约 10 秒就息屏，流程里每次 input 都续命，中间别停顿；⑤ 刚锁屏几秒内上滑就能直接开（宽限期），测 PIN 路径要先等 20 秒。
- 若 `unlock` 返回 unlocked=false，报告 method 与 reason，不要盲重试（错 5 次会触发系统锁定延时）。

## 4. 虚拟屏与暗屏模式（息屏也能干活）
- `pad_ctl.py vd` 建/复用 2272x3408 虚拟屏，`am start --display <id>` 把 App 开上去，主屏不受影响；`vd-off` 销毁。`dark`（亮度压到最低 + 亮屏唤醒锁，不锁屏）/`undark`。用户按电源键 = 系统休眠，虚拟屏上的 App 也会 pause，这一点只有 dark 模式能避免。原理、截图方式、编译与 app_process 的坑：references/virtual-display-and-dark-mode.md。

## 5. 装 App 的固定套路（小米应用商店）
- `pad_ctl.py intent --uri "market://details?id=<包名>"` 直达详情页（无 ADB 时 Termux 里 `am start -a android.intent.action.VIEW -d "market://..."` 同样能拉起），`inspect` 找“安装（xxMB）”主按钮坐标再 `tap`；页面下方“安装过该应用的用户还喜欢”全是其他 App 的安装按钮，只点主按钮。
- 完成判定用 `adb shell pm list packages | grep <包名>`（Termux 里直接跑 pm 受包可见性过滤，“没列出 ≠ 没装”；无 ADB 用 `am start -n <包名>/<Activity>` 报 `Error type 3` = 没装），并用 `adb shell dumpsys package <包名> | grep installerPackageName` 确认来源 `com.xiaomi.market`。

## 6. Termux 本机环境陷阱
- `ip addr` 报 netlink Permission denied，取 IP 用 `ifconfig wlan0`；`settings get global ...` 报 INTERACT_ACROSS_USERS；`termux-open` 的参数是 `--view` 没有 `-v`。

## 7. 远程控制（网易UU 等）
- 透传问题靠第 0 条的两个守护；控 Mac 时 Win/Alt 位置对不上由 kb_proxy auto 模式解决（UU 不在前台自动恢复原键位，用户明确要求，不要改成常开）。UU 安卓端没有 macOS 按键映射，只有四个固定按键替代。判断顺序与 Mac 端备选：references/remote-control-keyboard.md。

## 8. 自我编程改造原则
- 遇到特定 App 的重复复杂流程、脚本能力不足或系统 API 变动时，直接用 `skill_manage`（`patch`/`write_file`）升级 `$HERMES_SKILL_DIR/scripts/` 下的文件，不要新建一次性技能。构建：C 用 Termux clang（`clang -O2 -o kb_proxy kb_proxy.c`）；Java 用 `javac --release 8` + `d8 --output vd.jar --min-api 29`（需 `pkg install ecj d8`）。改完必须 push 到 `/data/local/tmp/` 并重启守护才算生效。