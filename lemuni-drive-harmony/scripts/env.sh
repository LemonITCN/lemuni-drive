#!/bin/bash
# 鸿蒙构建环境：DevEco Studio 自带的 SDK、hvigor、ohpm、node、hdc（不在 PATH 里）。
# 用法：source scripts/env.sh。DevEco Studio 装在别处时先设 DEVECO_HOME。
DEVECO_HOME="${DEVECO_HOME:-/Applications/DevEco-Studio.app/Contents}"
export DEVECO_SDK_HOME="${DEVECO_SDK_HOME:-$DEVECO_HOME/sdk}"
export OHOS_NDK_HOME="${OHOS_NDK_HOME:-$DEVECO_SDK_HOME/default/openharmony}"
export NODE_HOME="${NODE_HOME:-$DEVECO_HOME/tools/node}"
export HVIGORW="$DEVECO_HOME/tools/hvigor/bin/hvigorw.js"
export OHPM="$DEVECO_HOME/tools/ohpm/bin/ohpm"
export HDC="${HDC:-$OHOS_NDK_HOME/toolchains/hdc}"
