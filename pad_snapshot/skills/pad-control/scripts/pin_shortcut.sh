#!/system/bin/sh
# 让 HyperOS 不再吞掉 Win/Meta、Alt+Tab 等快捷键（远程控制时把按键透传给前台 App）。
# 原理：MiuiKeyboardManager（system_server 内）每次亮屏约 300ms 后会把
# system 设置 is_custom_shortcut_effective 写回 1（1=系统拦截，0=透传给应用）。
# 这里监听它自己的日志行，每次亮屏后重写一次 0，事件驱动、不轮询。
# 必须以 shell uid 2000 运行（adb shell），普通 App 无权写该键。
# 用法（pad_ctl.ensure_shortcut_pin 会自动做，或手动）：
#   adb push pin_shortcut.sh /data/local/tmp/ && adb shell chmod 755 /data/local/tmp/pin_shortcut.sh
#   adb shell "setsid nohup sh /data/local/tmp/pin_shortcut.sh >/dev/null 2>&1 </dev/null &"
# 停止（注意 mksh 会无视 SIGTERM，必须 -9）：
#   adb shell 'pkill -9 -f "[p]in_shortcut.sh"; pkill -9 -f "logcat -b system -T 1 -s MiuiKeyboardManager"'
# 恢复系统默认：adb shell settings put system is_custom_shortcut_effective 1
KEY=is_custom_shortcut_effective
TAG=pin_shortcut

# 幂等：启动时先清掉其它实例（本脚本 sh 进程及其子 shell 命令行都含脚本名，pgrep 用 [p] 技巧避免匹配到自己这条命令）
for p in $(pgrep -f '[p]in_shortcut.sh' 2>/dev/null); do
  [ "$p" = "$$" ] && continue
  [ "$p" = "$PPID" ] && continue
  kill -9 "$p" 2>/dev/null
done
pkill -9 -f 'logcat -b system -T 1 -s MiuiKeyboardManager' 2>/dev/null

settings put system $KEY 0
log -t $TAG "started, pid=$$, initial write done"

while true; do
  logcat -b system -T 1 -s MiuiKeyboardManager:I 2>/dev/null | while read -r line; do
    case "$line" in
      *"screen state changed:true"*)
        sleep 1
        settings put system $KEY 0
        log -t $TAG "re-pinned after screen-on"
        ;;
    esac
  done
  # logcat 挂了（缓冲区重置/低内存）：退避后重新挂上
  log -t $TAG "logcat stream ended, restarting"
  sleep 5
done
