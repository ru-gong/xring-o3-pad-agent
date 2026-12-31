#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")"
ROOT="$(cd .. && pwd)"
OUT="$ROOT/build"
APP="$OUT/YingtianBridge.app"
SRC_BIN="${1:-}"
mkdir -p "$OUT"
if [ -z "$SRC_BIN" ]; then
   SRC_BIN="$OUT/bridge"
   (cd "$ROOT"; go build -trimpath -o "$SRC_BIN" ./cmd/bridge)
fi
test -x "$SRC_BIN" || { echo "请先构建 Go bridge" >&2; exit 1; }
swift build --scratch-path "$OUT/swift" -c release
BINDIR="$(swift build --scratch-path "$OUT/swift" -c release --show-bin-path)"
mkdir -p "$APP/Contents/MacOS"
cp Info.plist "$APP/Contents/Info.plist"
cp "$BINDIR/YingtianBridge" "$APP/Contents/MacOS/YingtianBridge"
# Remove local build paths in the linker debug map before signing the bundled copy.
xcrun strip -S "$APP/Contents/MacOS/YingtianBridge"
cp "$SRC_BIN" "$APP/Contents/MacOS/bridge"
(cd "$ROOT"; go build -trimpath -o "$OUT/role-search" ./cmd/role-search)
cp "$OUT/role-search" "$APP/Contents/MacOS/role-search"
codesign --force --sign - --timestamp=none "$APP/Contents/MacOS/role-search"
codesign --force --sign - --timestamp=none "$APP/Contents/MacOS/bridge"
codesign --force --sign - --timestamp=none "$APP"
plutil -lint "$APP/Contents/Info.plist"
codesign --verify --strict --deep --verbose=2 "$APP"
echo "Built $APP"
