#!/bin/bash
# Developer artifacts only. No credential import, device pairing or publishing.
set -euo pipefail
cd "$(dirname "$0")/.."
: "${ANDROID_HOME:?Path to Android SDK}"
TOOLS="$ANDROID_HOME/build-tools/${ANDROID_TOOLS_VERSION:-35.0.0}"
APK="build/Hermes-Pad-Chat-0.4.2-bridge-debug.apk"
MAC="build/YingtianBridge-macOS-$(uname -m).zip"
cp pad/native/app/build/outputs/apk/debug/app-debug.apk "$APK"
"$TOOLS/apksigner" verify --verbose "$APK" >build/apk-verify.log
"$TOOLS/aapt2" dump badging "$APK" >build/apk-badging.log
grep -F "package: name='dev.rugong.hermeschat.bridge.dev'" build/apk-badging.log
codesign --verify --deep --strict build/YingtianBridge.app
ditto -c -k --sequesterRsrc --keepParent build/YingtianBridge.app "$MAC"
python3 -B scripts/source_bundle.py
shasum -a 256 "$MAC" "$APK" build/yingtian-bridge-hermes.zip build/YingtianBridge-source.zip > build/SHA256SUMS
cat build/SHA256SUMS
