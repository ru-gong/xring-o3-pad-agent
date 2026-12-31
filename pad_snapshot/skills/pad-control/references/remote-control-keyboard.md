# 远程控制（网易UU远程 等）时的键盘透传与 Mac 键位

## Win/Meta、Alt+Tab 被平板吞掉
- 根因：HyperOS 由 system_server 里的 `MiuiKeyboardManager` 控制 `system` 设置 `is_custom_shortcut_effective`（1=系统拦截 Meta/Win、Alt+Tab 等，0=透传给前台 App），且**每次亮屏约 300ms 后强制写回 1**，设置里的开关/一次性 `settings put` 都活不过下一次解锁。普通 App 无权写该键，只有 shell uid（adb）能写。
- 解决：`pin_shortcut.sh` 常驻（见 references/adb-and-device-daemons.md）。恢复系统默认：`adb shell settings put system is_custom_shortcut_effective 1` 并 kill 守护。
- 网易UU官方说明还要求在 UU App 的键盘设置里开【全键盘控制】；UU 的无障碍服务 `com.netease.uuremote/...UURemoteAccessibilityService` 未启用时 Win/Shift 等可能不透传，可建议用户开启。

## 控 Mac 时 Win/Alt 位置对不上
- 判断顺序：用户 Mac 平时也单独用 → 不能在 Mac 端改修饰键；HyperOS 设置里没有任何修饰键重映射入口（Settings APK 字串里无“修饰键/按键映射”），`.kl` 文件目录需要 system 权限；UU 安卓端 APK 只有四个固定“按键替代”（`Alt+Caps=Alt+Tab`、`右Alt=Esc`、`右Ctrl=Cmd`、`右Ctrl=Win`），没有 Windows 端那个“远控 macOS 按键映射”。所以只能在本机做：`kb_proxy`（uinput 代理，见 references/adb-and-device-daemons.md）。
- kb_proxy `--mode auto`：仅 UU 在前台时 左/右 Alt ↔ 左/右 Meta 对调（空格旁的 Alt=⌘，Win=⌥），其它 App 键盘原样；用户明确要求“UU 不在前台时自动关”，所以不要改成常开。
- 若用户愿意在 Mac 端改：系统设置 → 键盘 → 键盘快捷键 → 修饰键，选 UU 对应键盘把 ⌥ 与 ⌘ 互换；下拉里没有 UU 键盘时用 Karabiner-Elements 按设备交换。

## 验证
- UU 会话里按 Alt+C 应为 ⌘C、Win 应为 ⌥；切回平板桌面键盘正常。`tail /data/local/tmp/kb_proxy.log` 应看到 `swap -> ON (target app foreground) (resume event)` / `swap -> OFF (resume event)` 随前台切换即时变化。
