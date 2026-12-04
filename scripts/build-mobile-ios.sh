#!/usr/bin/env bash
# 编译 iOS 绑定层 XCFramework（gomobile bind -target ios,iossimulator，iOS 16 起），并核对导出符号与最低系统版本。
#   scripts/build-mobile-ios.sh            产物：dist/mobile/ios/LemuniDriveCore.xcframework
# 需要：macOS、Xcode 命令行工具、Go 1.26。
# Objective-C 前缀 LMD：LMDMobileStart / LMDMobileCall / LMDMobileResponse …；Swift 里 import LemuniDriveCore
# （包级函数是 C 函数，错误经最后一个 NSError** 参数返回；Stream / Upload / Events 的方法在 Swift 里是 throws）。
set -euo pipefail
source "$(dirname "$0")/build-mobile-common.sh"

IOS_VERSION=16.0
[ "$(uname -s)" = Darwin ] || die "只能在 macOS 上编译 iOS 产物"
command -v xcrun >/dev/null || die "需要 Xcode 命令行工具"
log "Xcode：$(xcodebuild -version 2>/dev/null | head -n 1)；版本 ${VERSION}"

ensure_gomobile
DEST="$OUT/ios"
mkdir -p "$DEST"
XCF="$DEST/LemuniDriveCore.xcframework"
rm -rf "$XCF"

log "gomobile bind（ios, iossimulator，iOS ${IOS_VERSION}）"
(cd "$MOBILE" && "$HEAVY" gomobile bind -v -target=ios,iossimulator -iosversion "${IOS_VERSION%.0}" -prefix LMD \
  -trimpath -ldflags "$LDFLAGS" -o "$XCF" .)
[ -d "$XCF" ] || die "没有生成 XCFramework"

# ---- 核对 ----
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
cat > "$WORK/want.txt" <<'EOF'
_LMDMobileStart
_LMDMobileStop
_LMDMobileIsRunning
_LMDMobileVersion
_LMDMobileCall
_LMDMobileOpenStream
_LMDMobileOpenUpload
_LMDMobileSubscribeEvents
_OBJC_CLASS_$_LMDMobileResponse
_OBJC_CLASS_$_LMDMobileStream
_OBJC_CLASS_$_LMDMobileUpload
_OBJC_CLASS_$_LMDMobileEvents
_proxymobile__Start
_proxymobile__Call
_proxymobile_Stream_Read
_proxymobile_Upload_Write
_proxymobile_Events_Next
EOF
slices=0
for bin in "$XCF"/*/LemuniDriveCore.framework/LemuniDriveCore "$XCF"/*/LemuniDriveCore.framework/Versions/A/LemuniDriveCore; do
  [ -f "$bin" ] || continue
  [ -L "$bin" ] && continue
  slice="$(basename "$(dirname "$(dirname "$bin")")")"
  [ "$slice" = Versions ] && slice="$(basename "$(dirname "$(dirname "$(dirname "$(dirname "$bin")")")")")"
  slices=$((slices + 1))
  xcrun nm -gU "$bin" 2>/dev/null | awk '{print $NF}' | sort -u > "$WORK/have.txt"
  expect_symbols "ios ${slice}" "$WORK/want.txt" "$WORK/have.txt"
  log "ios ${slice}：架构 $(xcrun lipo -archs "$bin")"
  # 每个架构的最低系统版本都必须是 IOS_VERSION
  for arch in $(xcrun lipo -archs "$bin"); do
    minos="$(xcrun otool -arch "$arch" -l "$bin" | awk '/LC_BUILD_VERSION/{f=1} f&&/minos/&&!d{print $2; d=1}')"
    [ "$minos" = "$IOS_VERSION" ] || die "ios ${slice} ${arch} 的最低系统版本是 ${minos}，应为 ${IOS_VERSION}"
  done
done
[ "$slices" -ge 2 ] || die "XCFramework 里应至少有真机与模拟器两个切片，实际 ${slices} 个"
grep -rq "LMDMobileCall" "$XCF"/*/LemuniDriveCore.framework/Headers/ || die "头文件里缺少 LMDMobileCall"
ls -la "$XCF"
log "完成：${XCF}"
