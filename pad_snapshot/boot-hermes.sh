#!/data/data/com.termux/files/usr/bin/bash
export PREFIX=/data/data/com.termux/files/usr
export HOME=/data/data/com.termux/files/home
export TMPDIR=$PREFIX/tmp
export ESBUILD_BINARY_PATH=$PREFIX/bin/esbuild
export PATH=$PREFIX/bin:$PATH
mkdir -p "$TMPDIR" "$HOME/.hermes/logs"

# 参数全部可省略：不传端口时会自动扫描本机回环端口找到无线调试 adbd 并连接（配对是永久的）。
PORT=$1
PAIR_PORT=$2
PAIR_CODE=$3
PAD_CTL="$HOME/.hermes/skills/pad-control/scripts/pad_ctl.py"

termux-wake-lock 2>/dev/null || true
pgrep -x sshd >/dev/null 2>&1 || sshd 2>/dev/null || true

adb start-server </dev/null >/dev/null 2>&1
if [ -n "$PAIR_PORT" ] && [ -n "$PAIR_CODE" ]; then
  echo "正在执行本机无线调试配对 (127.0.0.1:$PAIR_PORT)..."
  adb pair "127.0.0.1:$PAIR_PORT" "$PAIR_CODE"
fi

if [ -n "$PORT" ]; then
  echo "正在连接本机无线调试 (127.0.0.1:$PORT)..."
  adb connect "127.0.0.1:$PORT"
else
  echo "未指定端口，自动扫描本机回环端口连接无线调试（约 20 秒）..."
  /data/data/com.termux/files/usr/bin/python3 -c "import sys; sys.path.insert(0, '$(dirname "$PAD_CTL")'); import pad_ctl; s = pad_ctl.discover_loopback_adb(); print('已连接:', s) if s else (print('未找到无线调试端口，请确认 开发者选项 → 无线调试 已开启'), sys.exit(1))"
fi
adb devices -l

# HyperOS 每次亮屏会把 is_custom_shortcut_effective 写回 1（吞掉 Win/Alt+Tab），确保设备端守护在跑
SERIAL=$(adb devices | awk 'NR>1 && $2=="device" && $1 ~ /^127\.0\.0\.1:/ {print $1; exit}')
if [ -n "$SERIAL" ]; then
  /data/data/com.termux/files/usr/bin/python3 -c "import sys; sys.path.insert(0, '$(dirname "$PAD_CTL")'); import pad_ctl; pad_ctl.ensure_shortcut_pin('$SERIAL')"
fi

tmux has-session -t hermes-gw 2>/dev/null || tmux new-session -d -s hermes-gw "hermes gateway run"
tmux has-session -t hermes-web 2>/dev/null || tmux new-session -d -s hermes-web "unset LD_PRELOAD; export TMPDIR=/data/data/com.termux/files/usr/tmp ESBUILD_BINARY_PATH=/data/data/com.termux/files/usr/bin/esbuild; hermes dashboard --no-open"

echo "Hermes 网关 (tmux: hermes-gw)、大屏面板 (tmux: hermes-web) 与本机 ADB 已全部就绪！"
