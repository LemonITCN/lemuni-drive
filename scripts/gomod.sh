#!/usr/bin/env bash
# 串行执行改动 go.mod / go.sum 的命令（多个智能体并行开发时用）：
#   scripts/gomod.sh go get example.com/pkg@v1.2.3
#   scripts/gomod.sh go mod tidy
set -euo pipefail
cd "$(dirname "$0")/../lemuni-drive-core"
LOCK="${TMPDIR:-/tmp}/lemuni-drive-gomod.lock"
for i in $(seq 1 600); do
  if mkdir "$LOCK" 2>/dev/null; then
    trap 'rmdir "$LOCK"' EXIT
    export GOPROXY="${GOPROXY:-https://proxy.golang.org,direct}"
    "$@"
    exit $?
  fi
  sleep 1
done
echo "等待 go.mod 锁超时：$LOCK" >&2
exit 1
