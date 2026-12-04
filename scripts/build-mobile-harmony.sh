#!/usr/bin/env bash
# 编译 HarmonyOS NEXT 绑定层：Go 内核 c-shared 库 + NAPI 适配层（arm64-v8a），并核对导出符号。
#   scripts/build-mobile-harmony.sh
# 产物（dist/mobile/harmony/）：
#   arm64-v8a/libLemuniDriveCore.so     Go 内核（C 接口见 lemuni-drive-core/mobile/harmony-napi/include/lemuni_drive_core.h）
#   arm64-v8a/liblemunidrive_napi.so    NAPI 模块（ArkTS：import core from 'liblemunidrive_napi.so'）
#   types/liblemunidrive_napi/          ArkTS 类型声明（Index.d.ts + oh-package.json5）
#   include/lemuni_drive_core.h
# 需要：Go 1.26；OpenHarmony / HarmonyOS SDK 的 native 工具链（DevEco Studio 自带）。
# SDK 位置：OHOS_NDK_HOME（指向含 native/ 的目录）> DEVECO_SDK_HOME/default/openharmony > DevEco Studio 默认安装位置。
set -euo pipefail
source "$(dirname "$0")/build-mobile-common.sh"

ABI=arm64-v8a
NAPI_SRC="$MOBILE/harmony-napi"

if [ -z "${OHOS_NDK_HOME:-}" ]; then
  DEVECO_HOME="${DEVECO_HOME:-/Applications/DevEco-Studio.app/Contents}"
  DEVECO_SDK_HOME="${DEVECO_SDK_HOME:-$DEVECO_HOME/sdk}"
  OHOS_NDK_HOME="$DEVECO_SDK_HOME/default/openharmony"
fi
LLVM_BIN="$OHOS_NDK_HOME/native/llvm/bin"
SYSROOT="$OHOS_NDK_HOME/native/sysroot"
[ -x "$LLVM_BIN/clang" ] || die "找不到 OHOS 工具链（${LLVM_BIN}/clang），请设置 OHOS_NDK_HOME"
CC="$LLVM_BIN/aarch64-unknown-linux-ohos-clang"
if [ ! -x "$CC" ]; then
  # 有的 SDK 没带按目标命名的包装脚本：自己生成一份
  WRAP="$OUT/.tools/ohos"
  mkdir -p "$WRAP"
  printf '#!/bin/sh\nexec "%s/clang" --target=aarch64-linux-ohos --sysroot="%s" -D__MUSL__ "$@"\n' "$LLVM_BIN" "$SYSROOT" > "$WRAP/aarch64-unknown-linux-ohos-clang"
  chmod +x "$WRAP/aarch64-unknown-linux-ohos-clang"
  CC="$WRAP/aarch64-unknown-linux-ohos-clang"
fi
NM="$LLVM_BIN/llvm-nm"
READELF="$LLVM_BIN/llvm-readelf"
SDKVER="$(grep -o '"version": *"[^"]*"' "$OHOS_NDK_HOME/native/oh-uni-package.json" 2>/dev/null | head -n 1 | sed 's/.*"\([^"]*\)"$/\1/')"
log "OHOS native 工具链：${OHOS_NDK_HOME}（${SDKVER:-未知版本}）；版本 ${VERSION}"

DEST="$OUT/harmony"
rm -rf "$DEST"
mkdir -p "$DEST/$ABI" "$DEST/include" "$DEST/types"
CORE_SO="$DEST/$ABI/libLemuniDriveCore.so"
NAPI_SO="$DEST/$ABI/liblemunidrive_napi.so"

log "编译 Go 内核 c-shared（linux/arm64，OHOS musl）"
(cd "$MOBILE" && CGO_ENABLED=1 GOOS=linux GOARCH=arm64 CC="$CC" "$HEAVY" go build -trimpath -buildmode=c-shared \
  -ldflags "$LDFLAGS -extldflags=-Wl,-soname,libLemuniDriveCore.so" -o "$CORE_SO" ./harmony)
rm -f "$DEST/$ABI/libLemuniDriveCore.h" # cgo 生成的头文件不对外，统一用 include/lemuni_drive_core.h

log "编译 NAPI 适配层"
"$CC" -shared -fPIC -O2 -Wall -Wextra -Werror -std=c11 -D_GNU_SOURCE \
  -I"$NAPI_SRC/include" "$NAPI_SRC/src/lemunidrive_napi.c" \
  -L"$DEST/$ABI" -lLemuniDriveCore -lace_napi.z \
  -Wl,-soname,liblemunidrive_napi.so -Wl,--no-undefined -Wl,-z,relro,-z,now \
  -o "$NAPI_SO"
"$LLVM_BIN/llvm-strip" --strip-unneeded "$NAPI_SO" 2>/dev/null || true

cp "$NAPI_SRC/include/lemuni_drive_core.h" "$DEST/include/"
cp -R "$NAPI_SRC/types/liblemunidrive_napi" "$DEST/types/"

# ---- 核对 ----
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
# 头文件里声明的 lmd_ 函数 = 内核必须导出的符号
grep -oE '\blmd_[a-z_]+\(' "$NAPI_SRC/include/lemuni_drive_core.h" | tr -d '(' | sort -u > "$WORK/want-core.txt"
"$NM" -D --defined-only "$CORE_SO" | awk '{print $NF}' | sort -u > "$WORK/have-core.txt"
expect_symbols "harmony libLemuniDriveCore.so" "$WORK/want-core.txt" "$WORK/have-core.txt"
# 先写文件再 grep：grep -q 提前退出会让 pipefail 下的管道失败
"$READELF" -h -d "$CORE_SO" > "$WORK/core-dyn.txt"
grep -q 'AArch64' "$WORK/core-dyn.txt" || die "libLemuniDriveCore.so 不是 AArch64"
grep -q 'SONAME.*libLemuniDriveCore.so' "$WORK/core-dyn.txt" || die "libLemuniDriveCore.so 缺少 SONAME"

# NAPI 模块：依赖内核与 libace_napi，引用了全部 lmd_ 函数，并有模块注册构造函数
"$READELF" -d "$NAPI_SO" > "$WORK/napi-dyn.txt"
grep -q 'NEEDED.*\[libLemuniDriveCore.so\]' "$WORK/napi-dyn.txt" || die "NAPI 模块没有依赖 libLemuniDriveCore.so"
grep -q 'NEEDED.*\[libace_napi.z.so\]' "$WORK/napi-dyn.txt" || die "NAPI 模块没有依赖 libace_napi.z.so"
"$NM" -D --undefined-only "$NAPI_SO" | awk '{print $NF}' | sort -u > "$WORK/napi-undef.txt"
expect_symbols "harmony liblemunidrive_napi.so 引用" "$WORK/want-core.txt" "$WORK/napi-undef.txt"
grep -qx napi_module_register "$WORK/napi-undef.txt" || die "NAPI 模块没有调用 napi_module_register"
grep -q INIT_ARRAY "$WORK/napi-dyn.txt" || die "NAPI 模块缺少注册构造函数"

# Go 运行时在 c-shared 下用 initial-exec 模型访问 TLS（R_AARCH64_TLS_TPREL64）；
# 标准 musl 的 dlopen 会拒绝这类库，HarmonyOS 上能否加载必须真机确认（见 mobile/README.md「HarmonyOS 已知风险」）。
"$READELF" -r "$CORE_SO" > "$WORK/core-rel.txt"
tls="$(grep -c 'TLS_TPREL' "$WORK/core-rel.txt" || true)"
log "注意：libLemuniDriveCore.so 含 ${tls} 处 initial-exec TLS 重定位，首次接入请在真机上确认 dlopen 成功"

ls -la "$DEST/$ABI"
log "完成：${DEST}"
