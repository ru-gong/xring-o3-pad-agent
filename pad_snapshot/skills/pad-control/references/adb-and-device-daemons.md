# ADB 回环连接与设备端常驻进程

## 回环自动发现
- 本机无线调试只听 `127.0.0.1`，换网络/换 IP 无影响；端口会在重开无线调试、Wi-Fi 重连、重启后变化。
- `pad_ctl.discover_loopback_adb()`：扫 1024-65535 的回环开放端口 → 用 TLS ClientHello 剔除明文服务（sshd/http 回 WRONG_VERSION_NUMBER 直接跳过）→ 逐个 `adb connect` 直到 `adb devices` 出现 `device` 状态 → 清掉探测留下的 offline transport。约 15~25 秒。
- Termux 的 adb 没编 mdns（`adb mdns` 不可用），只能扫端口；`~/.hermes/logs` 里的历史端口都是过期数据。
- `am start -a android.settings.ADB_WIRELESS_SETTINGS` 在本机 HyperOS 无法解析，不能替用户跳转无线调试页。

## 配对（一次性，通常不需要）
- 配对是永久的；提示 unauthorized 才需要重新配对。
- `使用配对码配对设备` 弹窗一离开设置页端口立刻关闭，本机 HyperOS 设置页不支持分屏，所以靠对话无法完成配对；只能让用户把 Termux 开成小窗浮在设置页上，或从电脑 SSH 进来执行 `adb pair`。
- `adb pair` 对已关闭的端口报的是 `protocol fault (couldn't read status message): Success` 而不是 connection refused —— 看到它等于“弹窗已关/端口已死”，先用 Python `socket.create_connection` 探测再判断，不要反复让用户重发配对码。

## 设备端常驻进程（都以 adb shell 身份 setsid 常驻，`ensure_shortcut_pin()` 在自动重连时幂等拉起，`~/boot-hermes.sh` 也会拉起）
| 进程 | 作用 | 验证 |
|---|---|---|
| `/data/local/tmp/pin_shortcut.sh`（源 scripts/pin_shortcut.sh） | 监听 `logcat -b system -s MiuiKeyboardManager:I` 的 `screen state changed:true`，每次亮屏后把 `is_custom_shortcut_effective` 写回 0，否则 HyperOS 会吞掉 Win/Meta、Alt+Tab | `adb shell settings get system is_custom_shortcut_effective` 为 0 |
| `/data/local/tmp/kb_proxy`（源 scripts/kb_proxy.c） | EVIOCGRAB 独占实体键盘，uinput 重建同名虚拟键盘转发；UU 远程在前台时 Alt↔Meta 对调；另提供 `kb_type` 打字通道（见下） | `adb shell dumpsys input` 应有两个 "Xiaomi Keyboard"；日志 `/data/local/tmp/kb_proxy.log` |
| `VDisplay create HermesVD 2272 3408 400`（源 scripts/VDisplay.java → vd.jar） | 按需创建的虚拟屏 + ImageReader 截图服务，见 references/virtual-display-and-dark-mode.md | `pad_ctl.py vd` 返回 display_id |
| `VDisplay power off` | 暗屏模式持 SCREEN_BRIGHT_WAKE_LOCK，见 references/virtual-display-and-dark-mode.md | `dumpsys power` 里有 Hermes:DarkScreen |

## kb_proxy 细节
- 工作方式：找名字恰为 "Xiaomi Keyboard" 且编号最小的 /dev/input/event*（物理节点），`open(O_RDONLY)` 后 `EVIOCGRAB`；HyperOS 的 shell 域对 /dev/input 只读（O_RDWR/sendevent 都 Permission denied），但 EVIOCGRAB 不要求写权限，LED 回写只能放弃；`/dev/uinput` 对 shell 可读写。
- 交换策略 `--mode auto`：事件驱动订阅 `logcat -b events -v raw -T 1 -s wm_set_resumed_activity`（行形如 `[0,com.pkg/.Activity,reason]`），目标包（默认 com.netease.uuremote）一到前台立刻交换、离开立刻恢复；启动时和每 30s 用 `dumpsys activity activities | grep -m1 -E 'topResumedActivity|^ *ResumedActivity:'` 兜底（息屏时没有 topResumedActivity 行）。`-T 1` 只回放最近 1 条，不带 -T 会回放整个环形缓冲区导致启动时 ON/OFF 抖动。读管道必须用 `read()` 自己分行，不能用 stdio fgets（无数据时会阻塞整个事件循环）。
- 打字通道 `kb_type`：inotify 监听 /data/local/tmp，出现 `kb_type` 文件就读走内容、删文件、用虚拟键盘逐键打出（支持 0-9 a-z 空格 回车，按键间隔 40ms）。用途：在锁屏输 PIN 时让 PIN 不出现在任何命令行/logcat —— 调用方用 `adb shell 'cat > /data/local/tmp/kb_type'` 并把内容走 stdin。文件被消费即代表已打出。
- 幂等：第二个实例 EVIOCGRAB 得到 EBUSY 后退出；设备被拆下/重连会自动重新查找抓取。
- 重建：`clang -O2 -o kb_proxy kb_proxy.c`（Termux 自带 clang，产物只依赖 /system 的 libc/libdl）。

## 杀进程与排查的坑
- 设备端 mksh 无视 SIGTERM，杀守护必须 `kill -9`。
- 不要用 `pkill -f <模式>`：Hermes 自己的 bash 包装进程整条命令行都含模式文本，pkill 会去杀它并报 EPERM/137。用 `pad_ctl.kill_matching(pattern, serial)`：`ps -A -o PID,USER,ARGS | grep -E '[k]b_proxy' | grep -w shell` 取 PID 再 `kill -9`。
- app_process 里异常时 stdout 什么都看不到（rc=137 被 KillApplicationHandler 杀），去 `logcat -d | grep AndroidRuntime` 看栈。
