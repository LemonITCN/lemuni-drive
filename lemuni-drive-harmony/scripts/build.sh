#!/bin/bash
# 一键出包：内核 .so（Go c-shared + NAPI 适配层）→ 依赖 → HAP → out/。
#   scripts/build.sh [debug|release] [--core] [--install]
#     默认 release；
#     --core     重新编译内核 .so（dist/mobile/harmony 不存在时总会编译）；
#     --install  装到 hdc 连着的设备并打开（需要签名）。
#
# 签名：用 DevEco Studio 打开本目录，File > Project Structure > Signing Configs 勾选「Automatically generate signature」，
# 把写进 build-profile.json5 的 material 挪到 signing.local.json（{"type":"HarmonyOS","material":{...}}，不入库），
# build-profile.json5 恢复成空数组。没有签名时只出未签名的 HAP。
# 重型步骤（Go 编译、hvigor）经仓库根的 scripts/heavy.sh 串行执行。
set -euo pipefail
cd "$(dirname "$0")/.."
HERE="$(pwd)"
REPO="$(cd .. && pwd)"
MODE=release
CORE=0
INSTALL=0
for a in "$@"; do
  case "$a" in
    debug|release) MODE="$a" ;;
    --core) CORE=1 ;;
    --install) INSTALL=1 ;;
    *) echo "未知参数：$a" >&2; exit 2 ;;
  esac
done
source scripts/env.sh
export PATH="$NODE_HOME/bin:$PATH"

DIST="$REPO/dist/mobile/harmony/arm64-v8a"
if [ "$CORE" = 1 ] || [ ! -f "$DIST/libLemuniDriveCore.so" ] || [ ! -f "$DIST/liblemunidrive_napi.so" ]; then
  echo "== 内核 .so"
  OHOS_NDK_HOME="$OHOS_NDK_HOME" "$REPO/scripts/build-mobile-harmony.sh"
fi
mkdir -p entry/libs/arm64-v8a
cp "$DIST/libLemuniDriveCore.so" "$DIST/liblemunidrive_napi.so" entry/libs/arm64-v8a/

echo "== 依赖"
"$OHPM" install

echo "== HAP（${MODE}）"
LOG="$(mktemp)"
trap 'rm -f "$LOG"' EXIT
set +e
"$REPO/scripts/heavy.sh" node "$HVIGORW" --mode module -p module=entry@default -p product=default -p buildMode="$MODE" \
  assembleHap --no-daemon > "$LOG" 2>&1
rc=$?
set -e
sed 's/\x1b\[[0-9;]*m//g' "$LOG" | grep -E -A4 "ArkTS:(ERROR|WARN)|ERROR:|BUILD (SUCCESSFUL|FAILED)|Error Message|At File|No signing" || true
[ "$rc" = 0 ] || { echo "HAP 构建失败（完整日志：重跑时去掉过滤）"; sed 's/\x1b\[[0-9;]*m//g' "$LOG" | tail -60; exit "$rc"; }

OUTDIR=entry/build/default/outputs/default
VERSION=$(python3 -c "import re;print(re.search(r'\"versionName\":\s*\"([^\"]+)\"', open('AppScope/app.json5').read()).group(1))")
mkdir -p out
if [ -f "$OUTDIR/entry-default-signed.hap" ]; then
  HAP="$OUTDIR/entry-default-signed.hap"
  NAME="LemuniDrive-harmony-$VERSION-$MODE.hap"
else
  HAP="$OUTDIR/entry-default-unsigned.hap"
  NAME="LemuniDrive-harmony-$VERSION-$MODE-unsigned.hap"
  echo "没有签名配置（signing.local.json），输出未签名的 HAP"
fi
cp "$HAP" "out/$NAME"
ls -la "out/$NAME"

if [ "$INSTALL" = 1 ]; then
  [ -f "$OUTDIR/entry-default-signed.hap" ] || { echo "安装需要签名的 HAP" >&2; exit 1; }
  "$HDC" install -r "$HAP"
  "$HDC" shell aa force-stop cn.lemonit.lemunidrive >/dev/null
  "$HDC" shell aa start -a EntryAbility -b cn.lemonit.lemunidrive
fi
echo "完成：$HERE/out/$NAME"
