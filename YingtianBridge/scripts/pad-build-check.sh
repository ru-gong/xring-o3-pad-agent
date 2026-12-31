#!/bin/bash
# Compile only. No adb, installer, emulator, VPN action or real chat secret.
set -eu
umask 077
cd "$(dirname "$0")/.."
: "${GRADLE_BIN:?Path to Gradle 8.11.1 or newer}"
: "${ANDROID_HOME:?Local Android SDK directory}"
export GRADLE_USER_HOME="$PWD/build/gradle-home"
export ANDROID_USER_HOME="$PWD/build/android-home"
mkdir -p "$GRADLE_USER_HOME" "$ANDROID_USER_HOME"
chmod 700 "$ANDROID_USER_HOME"
test ! -f pad/native/app/src/main/assets/hermes_config.json || { echo "拒绝打包本机凭据" >&2; exit 1; }
"$GRADLE_BIN" -p pad/native --no-daemon --console=plain --max-workers=4 -Pandroid.builder.sdkDownload=false -Pandroid.useAndroidX=true -Pkotlin.compiler.execution.strategy=in-process -Dorg.gradle.jvmargs=-Xmx3g :app:testDebugUnitTest :app:assembleDebug
