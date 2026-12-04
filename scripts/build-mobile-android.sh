#!/usr/bin/env bash
# 编译 Android 绑定层 AAR（gomobile bind，arm64-v8a / armeabi-v7a / x86_64，minSdk 26），并核对导出符号。
#   scripts/build-mobile-android.sh            产物：dist/mobile/android/LemuniDriveCore.aar（另带 -sources.jar）
# 需要：Go 1.26、JDK 17+、Android SDK（ANDROID_HOME）与 NDK（ANDROID_NDK_HOME，缺省取 $ANDROID_HOME/ndk 下最新版）。
# Java 包名 cn.lemonit.lemunidrive.mobile，入口类 Mobile（Mobile.start / Mobile.call / Mobile.openStream …）。
set -euo pipefail
source "$(dirname "$0")/build-mobile-common.sh"

ANDROID_API=26
TARGETS="android/arm64,android/arm,android/amd64"
ABIS="arm64-v8a armeabi-v7a x86_64"

if [ -z "${ANDROID_HOME:-}" ]; then
  for d in "${ANDROID_SDK_ROOT:-}" "$HOME/Library/Android/sdk" "$HOME/Android/Sdk"; do
    if [ -n "$d" ] && [ -d "$d" ]; then export ANDROID_HOME="$d"; break; fi
  done
fi
[ -n "${ANDROID_HOME:-}" ] || die "找不到 Android SDK，请设置 ANDROID_HOME"
if [ -z "${ANDROID_NDK_HOME:-}" ]; then
  if [ -n "${ANDROID_NDK_LATEST_HOME:-}" ] && [ -d "$ANDROID_NDK_LATEST_HOME" ]; then
    export ANDROID_NDK_HOME="$ANDROID_NDK_LATEST_HOME"
  elif [ -d "$ANDROID_HOME/ndk" ]; then
    latest="$(ls "$ANDROID_HOME/ndk" | sort -V | tail -n 1)"
    [ -n "$latest" ] && export ANDROID_NDK_HOME="$ANDROID_HOME/ndk/$latest"
  fi
fi
[ -n "${ANDROID_NDK_HOME:-}" ] && [ -d "$ANDROID_NDK_HOME" ] || die "找不到 Android NDK，请设置 ANDROID_NDK_HOME"
command -v javac >/dev/null || die "需要 JDK（javac）"
log "Android SDK：${ANDROID_HOME}；NDK：${ANDROID_NDK_HOME}；版本 ${VERSION}"

ensure_gomobile
DEST="$OUT/android"
mkdir -p "$DEST"
AAR="$DEST/LemuniDriveCore.aar"
rm -f "$AAR" "$DEST/LemuniDriveCore-sources.jar"

log "gomobile bind（${TARGETS}，minSdk ${ANDROID_API}）"
(cd "$MOBILE" && "$HEAVY" gomobile bind -v -target="$TARGETS" -androidapi "$ANDROID_API" \
  -javapkg cn.lemonit.lemunidrive -trimpath -ldflags "$LDFLAGS" -o "$AAR" .)
[ -f "$AAR" ] || die "没有生成 AAR"

# ---- 核对 ----
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
(cd "$WORK" && unzip -q "$AAR")
grep -q "minSdkVersion=\"${ANDROID_API}\"" "$WORK/AndroidManifest.xml" || die "AndroidManifest 里的 minSdkVersion 不是 ${ANDROID_API}"

NM="$(ls "$ANDROID_NDK_HOME"/toolchains/llvm/prebuilt/*/bin/llvm-nm 2>/dev/null | head -n 1)"
[ -x "$NM" ] || die "NDK 里找不到 llvm-nm"
cat > "$WORK/want.txt" <<'EOF'
proxymobile__Start
proxymobile__Stop
proxymobile__IsRunning
proxymobile__Version
proxymobile__Call
proxymobile__OpenStream
proxymobile__OpenUpload
proxymobile__SubscribeEvents
proxymobile_Stream_Read
proxymobile_Stream_Close
proxymobile_Upload_Write
proxymobile_Upload_Finish
proxymobile_Upload_Abort
proxymobile_Events_Next
proxymobile_Events_Close
proxymobile_Response_Status_Get
proxymobile_Response_HeadersJSON_Get
proxymobile_Response_Body_Get
EOF
for abi in $ABIS; do
  so="$WORK/jni/$abi/libgojni.so"
  [ -f "$so" ] || die "AAR 里缺少 ${abi} 的 libgojni.so"
  "$NM" -D --defined-only "$so" | awk '{print $NF}' > "$WORK/have-$abi.txt"
  expect_symbols "android ${abi}" "$WORK/want.txt" "$WORK/have-$abi.txt"
done
# Java 侧入口类
(cd "$WORK" && unzip -q -o classes.jar -d classes)
for c in Mobile Response Stream Upload Events; do
  [ -f "$WORK/classes/cn/lemonit/lemunidrive/mobile/$c.class" ] || die "classes.jar 里缺少 cn.lemonit.lemunidrive.mobile.${c}"
done
if command -v javap >/dev/null; then
  javap -cp "$WORK/classes" cn.lemonit.lemunidrive.mobile.Mobile > "$WORK/javap.txt"
  for m in start stop call openStream openUpload subscribeEvents; do
    grep -q "static native .* ${m}(" "$WORK/javap.txt" || die "Mobile 缺少 ${m} 方法"
  done
fi
ls -la "$DEST"
log "完成：${AAR}"
