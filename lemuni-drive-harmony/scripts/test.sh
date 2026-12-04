#!/bin/bash
# 本机检查（不需要设备、不开模拟器）：文案一致性 + 纯逻辑单元测试 + （可选）编译出 HAP。
#   scripts/test.sh            文案 + 单元测试
#   scripts/test.sh --build    再编译一次 debug HAP（经 scripts/heavy.sh 串行）
set -euo pipefail
cd "$(dirname "$0")/.."
source scripts/env.sh
echo "== 文案"
python3 scripts/check-i18n.py
echo "== 纯逻辑单元测试"
"$NODE_HOME/bin/node" scripts/test-logic.js
if [ "${1:-}" = "--build" ]; then
  echo "== 编译"
  scripts/build.sh debug
fi
