#!/usr/bin/env bash
# 构建 macOS 客户端 LemuniDrive.app（arm64 + x86_64 通用二进制）与 DMG（docs/desktop.md §5、§9.2、§13）。
#
# 用法：scripts/build-macos.sh [选项]
# 选项：
#   --sign <身份>        主程序、内核与 DMG 的签名身份。不给时按顺序取：MACOS_SIGN_IDENTITY →
#                        本机固定证书 ${LEMUNI_SECRETS:-~/.lemuni-drive-secrets}/macos-codesign.p12
#                        （20 年自签证书「LemuniDrive Code Signing」，与发版、GitHub Secrets MACOS_CERT_P12 是同一张；
#                        导入临时钥匙串，用完删除）→ 都没有（如 CI）才临时签名 "-"。
#                        每次都要用同一张证书：系统给的权限、在线升级的签名核对都认证书，换证书就失效。
#                        --sign - 强制临时签名
#   --fp-sign <身份>     File Provider 扩展的签名身份（默认取 MACOS_FP_SIGN_IDENTITY，否则同 --sign）。
#                        系统要加载扩展最好用带团队 ID 的苹果证书（Apple Development / Developer ID），见 docs/desktop.md §9.2
#   --keychain <文件>    --sign 身份所在的钥匙串（临时导入证书时用，不必加进搜索列表；默认取 MACOS_SIGN_KEYCHAIN）；
#                        --fp-sign 与 --sign 不同时，扩展的身份照常从钥匙串搜索列表里找
#   --fp-profile <文件>  扩展的描述文件（可选，放进 appex 的 embedded.provisionprofile）
#   --core-dir <目录>    用已编好（可已签名）的内核：<目录>/darwin-arm64/lemuni-drive 与 <目录>/darwin-amd64/lemuni-drive
#                        （CI 的 dist/build）；不给就调用 scripts/build.sh 编两个架构
#   --with-web           编内核前重新构建前端（默认：lemuni-drive-core/internal/web/dist 已有产物时直接用）
#   --version <版本>     版本号（默认同 scripts/build.sh：git describe 的 v* 标签，否则 0.0.0-dev）
#   --no-fp              不打 File Provider 扩展
#   --no-dmg             只出 LemuniDrive.app，不做 DMG
#   --debug              界面与扩展用 debug 配置编（默认 release）
#   --selftest           打包后运行离屏自测（--selftest），截图与 report.json 写到 <输出目录>/macos/selftest
# 环境变量：OUT 输出目录（默认 <仓库>/dist，已在 .gitignore）；DMGBUILD 指定 dmgbuild 命令（默认在 PATH 里找）
#
# 产物：
#   <输出目录>/macos/LemuniDrive.app
#     Contents/MacOS/LemuniDrive                      界面（Swift / AppKit，通用二进制）
#     Contents/Helpers/lemuni-drive-core              内核（Go，两个架构 lipo 合并，标识符 cn.lemonit.lemunidrive.core）
#     Contents/PlugIns/LemuniDriveFileProvider.appex  File Provider 扩展（lemuni-drive-macos/FileProvider/build.sh 产出）
#     Contents/Resources/AppIcon.icns、{en,zh-Hans}.lproj
#   <输出目录>/LemuniDrive-<版本>-macos-universal.dmg
#     LemuniDrive.app + 指向 /Applications 的快捷方式 + 窗口背景（装了 dmgbuild 时；没有时只有前两项，打印提示）
#
# 签名（由内到外，不用 --deep 签）：内核 → 扩展（App Sandbox + App Group）→ 主程序（同一个 App Group）→ DMG；
# 最后 codesign --verify --deep --strict 整包核对。自签证书签的包 spctl（Gatekeeper）会拒绝，这是预期，
# 用户首次打开要右键「打开」或在「系统设置 → 隐私与安全性」里允许（README）。
#
# 只构建，不安装、不打开程序、不注册扩展。
# 注意：macOS 自带 bash 3.2 会把紧跟在 $变量 后面的中文字节当成变量名的一部分，变量后接中文一律写 ${V}。
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
MACOS="$ROOT/lemuni-drive-macos"
CORE_SRC="$ROOT/lemuni-drive-core"

SIGN="${MACOS_SIGN_IDENTITY:-}"
FP_SIGN="${MACOS_FP_SIGN_IDENTITY:-}"
KEYCHAIN="${MACOS_SIGN_KEYCHAIN:-}"
FP_PROFILE=""
WITH_FP=1
CORE_DIR=""
WITH_WEB=0
VERSION=""
DMG=1
CONFIG=release
SELFTEST=0
while [ $# -gt 0 ]; do
  case "$1" in
    --sign) SIGN="${2:-}"; shift 2 ;;
    --fp-sign) FP_SIGN="${2:-}"; shift 2 ;;
    --keychain) KEYCHAIN="${2:-}"; shift 2 ;;
    --fp-profile) FP_PROFILE="${2:-}"; shift 2 ;;
    --no-fp) WITH_FP=0; shift ;;
    --core-dir) CORE_DIR="${2:-}"; shift 2 ;;
    --with-web) WITH_WEB=1; shift ;;
    --version) VERSION="${2:-}"; shift 2 ;;
    --no-dmg) DMG=0; shift ;;
    --debug) CONFIG=debug; shift ;;
    --selftest) SELFTEST=1; shift ;;
    -h|--help) sed -n '2,37p' "$0"; exit 0 ;;
    *) echo "未知参数：${1}" >&2; exit 2 ;;
  esac
done
# 没指定身份：用本机备份的固定证书（与发版同一张），导入临时钥匙串，不改搜索列表，退出时删除
SECRETS="${LEMUNI_SECRETS:-$HOME/.lemuni-drive-secrets}"
TMP_KC=""
if [ -z "$SIGN" ] && [ -z "$KEYCHAIN" ] && [ -f "$SECRETS/macos-codesign.p12" ] && [ -f "$SECRETS/macos-codesign.pass" ]; then
  TMP_KC="$(mktemp -d "${TMPDIR:-/tmp}/lemuni-kc.XXXXXX")/sign.keychain-db"
  trap 'security delete-keychain "$TMP_KC" 2>/dev/null || true; rm -rf "$(dirname "$TMP_KC")"' EXIT
  KC_PASS="$(uuidgen)"
  security create-keychain -p "$KC_PASS" "$TMP_KC"
  security set-keychain-settings -lut 21600 "$TMP_KC"
  security unlock-keychain -p "$KC_PASS" "$TMP_KC"
  security import "$SECRETS/macos-codesign.p12" -P "$(cat "$SECRETS/macos-codesign.pass")" -A -t cert -f pkcs12 -k "$TMP_KC" >/dev/null
  security set-key-partition-list -S apple-tool:,apple:,codesign: -s -k "$KC_PASS" "$TMP_KC" >/dev/null
  SIGN="LemuniDrive Code Signing"
  KEYCHAIN="$TMP_KC"
fi
if [ -z "$SIGN" ]; then
  SIGN="-"
  echo "注意：没有签名证书（MACOS_SIGN_IDENTITY / ${SECRETS}/macos-codesign.p12 都没有），临时签名，只能用于 CI 与自测，不能装给用户" >&2
fi
[ -n "$FP_SIGN" ] || FP_SIGN="$SIGN"
if [ -n "$KEYCHAIN" ]; then
  [ -f "$KEYCHAIN" ] || { echo "钥匙串不存在：${KEYCHAIN}" >&2; exit 1; }
  KC_ARGS=(--keychain "$KEYCHAIN")
else
  KC_ARGS=()
fi

[ "$(uname -s)" = Darwin ] || { echo "只能在 macOS 上构建" >&2; exit 1; }
for tool in swift lipo codesign plutil iconutil; do
  command -v "$tool" >/dev/null 2>&1 || { echo "缺少 ${tool}（装 Xcode 或 Command Line Tools）" >&2; exit 1; }
done

# ---------- 版本（与 scripts/build.sh 同一规则，界面与内核用同一个版本号） ----------
if [ -z "$VERSION" ]; then
  VERSION="$(git -C "$ROOT" describe --tags --match 'v*' --always --dirty 2>/dev/null || true)"
  case "$VERSION" in
    v[0-9]*) VERSION="${VERSION#v}" ;;
    *) VERSION="0.0.0-dev" ;;
  esac
fi
VERSION="${VERSION#v}"
BUILD="$(git -C "$ROOT" rev-list --count HEAD 2>/dev/null || echo 1)"
SHORT="$(printf '%s' "$VERSION" | sed 's/[^0-9.].*$//')"
[ -n "$SHORT" ] || SHORT="0.0.0"

OUT="${OUT:-$ROOT/dist}"
mkdir -p "$OUT"
OUT="$(cd "$OUT" && pwd)"
WORK="$(mktemp -d "${TMPDIR:-/tmp}/lemuni-macos.XXXXXX")"
cleanup() {
  rm -rf "$WORK"
  if [ -n "$TMP_KC" ]; then security delete-keychain "$TMP_KC" 2>/dev/null || true; rm -rf "$(dirname "$TMP_KC")"; fi
}
trap cleanup EXIT
echo "LemuniDrive ${VERSION}（构建号 ${BUILD}），输出到 ${OUT}，签名：主程序 ${SIGN}，扩展 ${FP_SIGN}"

# ---------- 内核：两个架构 ----------
if [ -z "$CORE_DIR" ]; then
  args=(--version "$VERSION" --out "$WORK/core")
  if [ $WITH_WEB = 0 ] && [ -f "$CORE_SRC/internal/web/dist/index.html" ]; then args+=(--skip-web); fi
  echo "编内核（scripts/build.sh darwin/arm64 darwin/amd64）…"
  "$ROOT/scripts/build.sh" "${args[@]}" darwin/arm64 darwin/amd64
  CORE_DIR="$WORK/core/build"
fi
for a in arm64 amd64; do
  [ -x "$CORE_DIR/darwin-$a/lemuni-drive" ] || { echo "找不到内核：${CORE_DIR}/darwin-${a}/lemuni-drive" >&2; exit 1; }
done

# ---------- 界面：两个架构分别编，再 lipo ----------
echo "编界面（swift build -c ${CONFIG}，arm64 与 x86_64）…"
UI_BINS=()
for triple in arm64-apple-macosx13.0 x86_64-apple-macosx13.0; do
  # 每个架构单独的构建目录：新版 SwiftPM 不论目标架构都输出到同一个 Products 目录，共用会互相覆盖
  scratch="$MACOS/.build/${triple%%-*}"
  (cd "$MACOS" && swift build -c "$CONFIG" --triple "$triple" --scratch-path "$scratch" --product LemuniDrive)
  bin="$(cd "$MACOS" && swift build -c "$CONFIG" --triple "$triple" --scratch-path "$scratch" --show-bin-path)/LemuniDrive"
  [ -x "$bin" ] || { echo "编译产物不存在：${bin}" >&2; exit 1; }
  UI_BINS+=("$bin")
done

# ---------- File Provider 扩展：FileProvider/build.sh 编译、组装并签名（docs/desktop.md §9.2） ----------
HAS_FP=0
if [ $WITH_FP = 1 ] && [ -x "$MACOS/FileProvider/build.sh" ]; then
  HAS_FP=1
  echo "编 File Provider 扩展（签名身份 ${FP_SIGN}）…"
  fp_args=(--out "$WORK/fp" --version "$SHORT" --build "$BUILD" --sign "$FP_SIGN" --app-group auto)
  # --keychain 只用于与主程序相同的身份；扩展另用苹果证书时从默认钥匙串搜索列表里找
  if [ -n "$KEYCHAIN" ] && [ "$FP_SIGN" = "$SIGN" ]; then fp_args+=(--keychain "$KEYCHAIN"); fi
  [ -n "$FP_PROFILE" ] && fp_args+=(--profile "$FP_PROFILE")
  [ "$CONFIG" = debug ] && fp_args+=(--debug)
  mkdir -p "$WORK/fp"
  "$MACOS/FileProvider/build.sh" "${fp_args[@]}"
  APP_GROUP="$(/usr/libexec/PlistBuddy -c 'Print :LemuniDriveAppGroup' "$WORK/fp/LemuniDriveFileProvider.appex/Contents/Info.plist")"
  [ -n "$APP_GROUP" ] || { echo "扩展 Info.plist 里没有 LemuniDriveAppGroup" >&2; exit 1; }
fi

# ---------- 组装 LemuniDrive.app ----------
APP="$OUT/macos/LemuniDrive.app"
rm -rf "$APP"
mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Helpers" "$APP/Contents/Resources"
lipo -create -output "$APP/Contents/MacOS/LemuniDrive" "${UI_BINS[@]}"
lipo -create -output "$APP/Contents/Helpers/lemuni-drive-core" "$CORE_DIR/darwin-arm64/lemuni-drive" "$CORE_DIR/darwin-amd64/lemuni-drive"
chmod 755 "$APP/Contents/MacOS/LemuniDrive" "$APP/Contents/Helpers/lemuni-drive-core"
sed -e "s/__SHORT__/${SHORT}/" -e "s/__VERSION__/${VERSION}/" -e "s/__BUILD__/${BUILD}/" "$MACOS/Packaging/Info.plist" > "$APP/Contents/Info.plist"
printf 'APPL????' > "$APP/Contents/PkgInfo"
cp -R "$MACOS/Packaging/en.lproj" "$MACOS/Packaging/zh-Hans.lproj" "$APP/Contents/Resources/"
# 应用图标由 scripts/brand/gen-brand.py 生成入库
cp "$MACOS/Packaging/AppIcon.icns" "$APP/Contents/Resources/AppIcon.icns"
if [ $HAS_FP = 1 ]; then
  mkdir -p "$APP/Contents/PlugIns"
  # ditto 保留扩展已有的签名
  ditto "$WORK/fp/LemuniDriveFileProvider.appex" "$APP/Contents/PlugIns/LemuniDriveFileProvider.appex"
  # 主程序与扩展必须是同一个 App Group（主程序的域管理从 Bundle.main 读这个键）
  /usr/libexec/PlistBuddy -c "Add :LemuniDriveAppGroup string ${APP_GROUP}" "$APP/Contents/Info.plist"
fi
plutil -lint "$APP/Contents/Info.plist" >/dev/null
lipo -info "$APP/Contents/MacOS/LemuniDrive" "$APP/Contents/Helpers/lemuni-drive-core"

# ---------- 签名：先里后外，不用 --deep 签 ----------
sign() { codesign --force --timestamp=none ${KC_ARGS[@]+"${KC_ARGS[@]}"} --sign "$SIGN" "$@"; }
# 内核用固定标识符，系统防火墙等授权在升级后保留。
# 带扩展时内核要在组容器里另开扩展能连的 socket（daemon --extra-socket）：macOS 只允许签名里带同一个
# App Group、且与组的团队前缀一致的程序往组容器里建文件（2026-12-04 本机实测：自签名内核 bind 报
# operation not permitted）。所以扩展用苹果证书签时，内核也用同一张证书并带上 App Group 权限。
APP_ENT=()
if [ $HAS_FP = 1 ]; then
  # 扩展已由 FileProvider/build.sh 用 FP_SIGN 签好；主程序带同一个 App Group（不进沙盒）
  APP_ENT=(--entitlements "$WORK/fp/LemuniDrive.host.entitlements")
fi
if [ $HAS_FP = 1 ] && [ "$FP_SIGN" != "$SIGN" ]; then
  codesign --force --timestamp=none --sign "$FP_SIGN" --options runtime --identifier cn.lemonit.lemunidrive.core \
    "${APP_ENT[@]}" "$APP/Contents/Helpers/lemuni-drive-core"
else
  sign --options runtime --identifier cn.lemonit.lemunidrive.core ${APP_ENT[@]+"${APP_ENT[@]}"} "$APP/Contents/Helpers/lemuni-drive-core"
fi
sign --options runtime ${APP_ENT[@]+"${APP_ENT[@]}"} "$APP"

# ---------- 核对 ----------
codesign --verify --deep --strict --verbose=2 "$APP"
for item in "$APP/Contents/Helpers/lemuni-drive-core" "$APP/Contents/PlugIns/LemuniDriveFileProvider.appex" "$APP"; do
  [ -e "$item" ] || continue
  echo "--- ${item#"$OUT"/}"
  codesign -d --verbose=2 "$item" 2>&1 | grep -E '^(Identifier|Authority|TeamIdentifier|Signature|Format)' || true
done
if [ $HAS_FP = 1 ]; then
  echo "App Group：${APP_GROUP}"
  codesign -d --entitlements - --xml "$APP/Contents/PlugIns/LemuniDriveFileProvider.appex" 2>/dev/null | plutil -p - | grep -q "$APP_GROUP" \
    || { echo "扩展签名里没有 App Group ${APP_GROUP}" >&2; exit 1; }
  codesign -d --entitlements - --xml "$APP" 2>/dev/null | plutil -p - | grep -q "$APP_GROUP" \
    || { echo "主程序签名里没有 App Group ${APP_GROUP}" >&2; exit 1; }
fi
# Gatekeeper：只有 Developer ID 签名并公证的包会被接受；自签 / 临时签名在这里被拒是预期，只打印不失败
if spctl --assess --type execute -vv "$APP" >"$WORK/spctl.txt" 2>&1; then
  echo "spctl：接受"
else
  echo "spctl：拒绝（自签 / 临时签名时是预期：用户首次打开需右键「打开」或在系统设置里允许）"
fi
sed 's/^/  /' "$WORK/spctl.txt"
"$APP/Contents/Helpers/lemuni-drive-core" version
"$APP/Contents/MacOS/LemuniDrive" --version
du -sh "$APP/Contents/MacOS/LemuniDrive" "$APP/Contents/Helpers/lemuni-drive-core" "$APP"
if [ $HAS_FP = 1 ]; then du -sh "$APP/Contents/PlugIns/LemuniDriveFileProvider.appex"; fi

# ---------- DMG ----------
if [ $DMG = 1 ]; then
  command -v hdiutil >/dev/null 2>&1 || { echo "缺少 hdiutil" >&2; exit 1; }
  DMG_PATH="$OUT/LemuniDrive-${VERSION}-macos-universal.dmg"
  rm -f "$DMG_PATH"
  DMGBUILD="${DMGBUILD:-$(command -v dmgbuild 2>/dev/null || true)}"
  if [ -n "$DMGBUILD" ]; then
    # 有窗口布局的 DMG：背景、图标位置、隐藏工具栏（dmgbuild 直接写 .DS_Store，不经 Finder、不弹窗口）
    swift "$MACOS/scripts/make-dmg-background.swift" "$WORK/bg.png" "$WORK/bg@2x.png"
    tiffutil -cathidpicheck "$WORK/bg.png" "$WORK/bg@2x.png" -out "$WORK/bg.tiff" >/dev/null
    cat > "$WORK/dmg-settings.py" <<'PY'
# dmgbuild 设置（build-macos.sh 生成）；坐标与 make-dmg-background.swift 一致
import os.path
app = defines["app"]
files = [app]
symlinks = {"Applications": "/Applications"}
hide_extension = [os.path.basename(app)]
icon_locations = {os.path.basename(app): (160, 170), "Applications": (440, 170)}
background = defines["background"]
window_rect = ((200, 160), (600, 380))
default_view = "icon-view"
show_status_bar = False
show_tab_view = False
show_toolbar = False
show_pathbar = False
show_sidebar = False
show_icon_preview = False
arrange_by = None
icon_size = 112
text_size = 13
format = "UDZO"
compression_level = 9
filesystem = "HFS+"
PY
    "$DMGBUILD" -s "$WORK/dmg-settings.py" -D app="$APP" -D background="$WORK/bg.tiff" "LemuniDrive" "$DMG_PATH"
  else
    echo "没有找到 dmgbuild（pip install dmgbuild），DMG 不带窗口背景与图标布局"
    STAGE="$WORK/dmg"
    mkdir -p "$STAGE"
    ditto "$APP" "$STAGE/LemuniDrive.app"
    ln -s /Applications "$STAGE/Applications"
    hdiutil create -volname "LemuniDrive" -srcfolder "$STAGE" -fs HFS+ -format UDZO -imagekey zlib-level=9 -ov -quiet "$DMG_PATH"
  fi
  [ "$SIGN" = "-" ] || sign "$DMG_PATH"
  hdiutil verify -quiet "$DMG_PATH"
  [ "$SIGN" = "-" ] || codesign --verify --strict --verbose=1 "$DMG_PATH"
  echo "DMG：${DMG_PATH}（$(du -h "$DMG_PATH" | cut -f1)）"
fi

# ---------- 离屏自测 ----------
if [ $SELFTEST = 1 ]; then
  ST="$OUT/macos/selftest"
  rm -rf "$ST"
  echo "离屏自测，输出到 ${ST} …"
  "$APP/Contents/MacOS/LemuniDrive" --selftest "$ST"
fi
echo "完成：${APP}"
