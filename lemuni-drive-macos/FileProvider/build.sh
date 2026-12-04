#!/usr/bin/env bash
# 构建 File Provider 扩展 LemuniDriveFileProvider.appex（arm64 + x86_64 通用二进制，docs/desktop.md §9.2、§13）。
#
# 用法：lemuni-drive-macos/FileProvider/build.sh [选项]
# 选项：
#   --out <目录>         输出目录（默认 <仓库>/dist/macos）；产物是 <目录>/LemuniDriveFileProvider.appex
#   --version <版本>     CFBundleShortVersionString（默认 LEMUNI_VERSION，否则 0.0.0；预发布后缀会去掉）
#   --build <构建号>     CFBundleVersion（默认 git 提交数，没有 git 时 1）
#   --app-group <组>     App Group（必须与主程序一致）。默认 auto：签名证书带团队 ID（Apple Development / Developer ID）时
#                        用 <团队 ID>.cn.lemonit.lemunidrive（不需要描述文件），否则（自签、临时签名、--no-sign）用
#                        group.cn.lemonit.lemunidrive。实际值写进扩展 Info.plist 的 LemuniDriveAppGroup，并打印出来
#   --bundle-id <标识>   扩展 Bundle ID（默认 cn.lemonit.lemunidrive.fileprovider）
#   --data-dir <路径>    守护进程数据目录，相对家目录（默认 Library/Application Support/LemuniDrive）。扩展连其中的
#                        daemon.sock：写进扩展 Info.plist 的 LemuniDriveDataDir，并写进 entitlements 的 sbpl 例外（只放行这一个 socket）。
#                        测试拷贝用不同的数据目录时改它（docs/desktop.md §9.2）
#   --sign <身份>        签名身份（证书名或 SHA-1；默认取 MACOS_SIGN_IDENTITY，都没有时临时签名 "-"）
#   --keychain <文件>    签名身份所在的钥匙串（例如 CI 临时导入证书的钥匙串；默认用搜索列表）
#   --profile <文件>     描述文件，放进 Contents/embedded.provisionprofile（Apple 证书签名、App Group 需要授权时用）
#   --no-sign            不签名（由调用方在拼进 .app 后统一签）
#   --debug              debug 配置（默认 release）
#   --arch <架构>        只编一个架构（arm64 或 x86_64，开发时用；默认两个都编并合成通用二进制）
#
# 与主程序打包脚本（仓库根目录 scripts/build-macos.sh，已按下面的约定实现）的约定：
#   1. 调用本脚本：FileProvider/build.sh --out "$STAGE" --version "$SHORT" --build "$BUILD" --no-sign
#      （或直接带 --sign 由本脚本签好）；
#   2. 把 "$STAGE/LemuniDriveFileProvider.appex" 复制到 LemuniDrive.app/Contents/PlugIns/；
#   3. 签名由内到外：内核 → 扩展（entitlements 用 "$STAGE/LemuniDriveFileProvider.entitlements"）→ 主程序
#      （entitlements 用 "$STAGE/LemuniDrive.host.entitlements"，与扩展同一个 App Group）。
#   本脚本把这两份 entitlements 也写到输出目录。
#
# 只构建，不安装、不注册扩展（不调用 pluginkit / lsregister），不打开任何程序。
# 注意：macOS 自带 bash 3.2 会把紧跟在 $变量 后面的中文字节当成变量名的一部分，变量后接中文一律写 ${V}。
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
ROOT="$(cd "$HERE/../.." && pwd)"

OUT="$ROOT/dist/macos"
V="${LEMUNI_VERSION:-}"
BUILD=""
APP_GROUP="auto"
BUNDLE_ID="cn.lemonit.lemunidrive.fileprovider"
DATA_DIR="Library/Application Support/LemuniDrive"
SIGN="${MACOS_SIGN_IDENTITY:--}"
PROFILE=""
KEYCHAIN=""
DO_SIGN=1
CONFIG=release
ARCHS="arm64 x86_64"
while [ $# -gt 0 ]; do
  case "$1" in
    --out) OUT="${2:?}"; shift 2 ;;
    --version) V="${2:?}"; shift 2 ;;
    --build) BUILD="${2:?}"; shift 2 ;;
    --app-group) APP_GROUP="${2:?}"; shift 2 ;;
    --bundle-id) BUNDLE_ID="${2:?}"; shift 2 ;;
    --data-dir) DATA_DIR="${2:?}"; shift 2 ;;
    --sign) SIGN="${2:?}"; shift 2 ;;
    --profile) PROFILE="${2:?}"; shift 2 ;;
    --keychain) KEYCHAIN="${2:?}"; shift 2 ;;
    --no-sign) DO_SIGN=0; shift ;;
    --debug) CONFIG=debug; shift ;;
    --arch) ARCHS="${2:?}"; shift 2 ;;
    -h|--help) sed -n '2,32p' "$0"; exit 0 ;;
    *) echo "未知参数：${1}" >&2; exit 2 ;;
  esac
done

[ "$(uname -s)" = Darwin ] || { echo "只能在 macOS 上构建" >&2; exit 1; }
for tool in swift lipo codesign plutil; do
  command -v "$tool" >/dev/null 2>&1 || { echo "缺少 ${tool}（装 Xcode 或 Command Line Tools）" >&2; exit 1; }
done
if [ -n "$PROFILE" ] && [ ! -f "$PROFILE" ]; then echo "描述文件不存在：${PROFILE}" >&2; exit 1; fi
# 数据目录：去掉首尾的 /；只允许常见路径字符（要原样写进 sbpl 字符串与 plist，不能含引号、反斜杠、& 等）
DATA_DIR="${DATA_DIR#/}"; DATA_DIR="${DATA_DIR%/}"
case "$DATA_DIR" in
  ""|*..*) echo "--data-dir 不合法：${DATA_DIR}" >&2; exit 2 ;;
esac
if ! printf '%s' "$DATA_DIR" | LC_ALL=C grep -Eq '^[A-Za-z0-9 ._/-]+$'; then
  echo "--data-dir 只能包含字母、数字、空格与 . _ / -：${DATA_DIR}" >&2; exit 2
fi

# CFBundleShortVersionString 只能是数字与点
SHORT="$(printf '%s' "${V:-0.0.0}" | sed 's/^v//; s/[^0-9.].*$//')"
[ -n "$SHORT" ] || SHORT="0.0.0"
if [ -z "$BUILD" ]; then
  BUILD="$(git -C "$ROOT" rev-list --count HEAD 2>/dev/null || echo 1)"
fi

# ---------- App Group ----------
if [ "$APP_GROUP" = auto ]; then
  APP_GROUP="group.cn.lemonit.lemunidrive"
  if [ "$DO_SIGN" = 1 ] && [ "$SIGN" != "-" ]; then
    # 用这个身份签一个临时文件，读出团队 ID（自签证书没有团队 ID）
    PROBE="$(mktemp -d)/probe"
    cp /usr/bin/true "$PROBE"
    if codesign --force ${KEYCHAIN:+--keychain "$KEYCHAIN"} --sign "$SIGN" "$PROBE" >/dev/null 2>&1; then
      TEAM="$(codesign -dv "$PROBE" 2>&1 | sed -n 's/^TeamIdentifier=//p')"
      if [ -n "$TEAM" ] && [ "$TEAM" != "not set" ]; then APP_GROUP="${TEAM}.cn.lemonit.lemunidrive"; fi
    fi
    rm -rf "$(dirname "$PROBE")"
  fi
fi
echo "==> App Group：${APP_GROUP}"
echo "==> 守护进程数据目录：~/${DATA_DIR}"

# ---------- 编译 ----------
ARCH_FLAGS=""
for a in $ARCHS; do ARCH_FLAGS="$ARCH_FLAGS --arch $a"; done
echo "==> 编译扩展（${CONFIG}，${ARCHS}）"
# shellcheck disable=SC2086
swift build --package-path "$HERE" -c "$CONFIG" $ARCH_FLAGS --product LemuniDriveFileProvider
# shellcheck disable=SC2086
BIN_DIR="$(swift build --package-path "$HERE" -c "$CONFIG" $ARCH_FLAGS --show-bin-path)"
BIN="$BIN_DIR/LemuniDriveFileProvider"
[ -x "$BIN" ] || { echo "没有找到编译产物：${BIN}" >&2; exit 1; }
for a in $ARCHS; do
  lipo "$BIN" -verify_arch "$a" || { echo "产物缺少架构 ${a}" >&2; exit 1; }
done

# ---------- 组装 appex ----------
APPEX="$OUT/LemuniDriveFileProvider.appex"
echo "==> 组装 ${APPEX}"
rm -rf "$APPEX"
mkdir -p "$APPEX/Contents/MacOS" "$APPEX/Contents/Resources"
cp "$BIN" "$APPEX/Contents/MacOS/LemuniDriveFileProvider"
strip -x "$APPEX/Contents/MacOS/LemuniDriveFileProvider" 2>/dev/null || true
# 模板里的 App Group / Bundle ID 是默认值，按参数替换；去掉注释
sed -e "s/__VERSION__/${SHORT}/g" -e "s/__BUILD__/${BUILD}/g" -e "s/group\.cn\.lemonit\.lemunidrive/${APP_GROUP}/g" \
  -e "s/cn\.lemonit\.lemunidrive\.fileprovider/${BUNDLE_ID}/g" -e "s|__DATA_DIR__|${DATA_DIR}|g" "$HERE/Info.plist" | perl -0pe 's/<!--.*?-->\n?//gs' > "$APPEX/Contents/Info.plist"
plutil -lint "$APPEX/Contents/Info.plist" >/dev/null
for l in en zh-Hans; do
  mkdir -p "$APPEX/Contents/Resources/$l.lproj"
  for f in "$HERE/Resources/$l.lproj/"*.strings; do
    plutil -convert binary1 -o "$APPEX/Contents/Resources/$l.lproj/$(basename "$f")" "$f"
  done
done
printf 'XPC!????' > "$APPEX/Contents/PkgInfo"
if [ -n "$PROFILE" ]; then cp "$PROFILE" "$APPEX/Contents/embedded.provisionprofile"; fi

# entitlements（扩展与主程序各一份，主程序打包脚本签名时用）
sed -e "s/group\.cn\.lemonit\.lemunidrive/${APP_GROUP}/g" -e "s|__DATA_DIR__|${DATA_DIR}|g" "$HERE/LemuniDriveFileProvider.entitlements" | perl -0pe 's/<!--.*?-->\n?//gs' > "$OUT/LemuniDriveFileProvider.entitlements"
sed -e "s/group\.cn\.lemonit\.lemunidrive/${APP_GROUP}/g" "$HERE/LemuniDrive.host.entitlements" | perl -0pe 's/<!--.*?-->\n?//gs' > "$OUT/LemuniDrive.host.entitlements"
plutil -lint "$OUT/LemuniDriveFileProvider.entitlements" "$OUT/LemuniDrive.host.entitlements" >/dev/null

# ---------- 签名 ----------
if [ "$DO_SIGN" = 1 ]; then
  echo "==> 签名扩展（${SIGN}）"
  RUNTIME="--options runtime"
  [ "$SIGN" = "-" ] && RUNTIME=""
  # shellcheck disable=SC2086
  codesign --force ${KEYCHAIN:+--keychain "$KEYCHAIN"} --sign "$SIGN" $RUNTIME --timestamp=none --identifier "$BUNDLE_ID" \
    --entitlements "$OUT/LemuniDriveFileProvider.entitlements" "$APPEX"
  codesign --verify --strict --verbose=1 "$APPEX"
fi

SIZE="$(du -sk "$APPEX" | awk '{print $1}')"
echo "==> 完成：${APPEX}（${SIZE} KB，$(lipo -archs "$APPEX/Contents/MacOS/LemuniDriveFileProvider")）"
