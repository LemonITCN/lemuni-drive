#!/usr/bin/env bash
# 串行执行吃内存的重型构建（多个智能体并行开发时必须用）：Gradle、xcodebuild、swift build、hvigor、cargo、dotnet、npm run build 等。
# 同一时间整机只放一个，避免内存挤爆（2026-12-03 LemonGalaxy 曾因并行 Gradle 把 64 GB 的 Mac 挤崩）。
#   scripts/heavy.sh ./gradlew --max-workers=4 assembleDebug
#   scripts/heavy.sh xcodebuild -scheme ...
# 锁是全机范围的（不同 worktree 共用），最长等 60 分钟。
set -euo pipefail
LOCK="${TMPDIR:-/tmp}/lemuni-drive-heavy.lock"
for i in $(seq 1 3600); do
  if mkdir "$LOCK" 2>/dev/null; then
    echo "$$ $*" > "$LOCK/owner"
    trap 'rm -rf "$LOCK"' EXIT
    "$@"
    exit $?
  fi
  # 持锁进程已经不在了就清掉残留的锁
  if [ -f "$LOCK/owner" ]; then
    pid="$(cut -d' ' -f1 "$LOCK/owner" 2>/dev/null || true)"
    if [ -n "$pid" ] && ! kill -0 "$pid" 2>/dev/null; then rm -rf "$LOCK"; continue; fi
  fi
  sleep 1
done
echo "等待重型构建锁超时：$LOCK（$(cat "$LOCK/owner" 2>/dev/null)）" >&2
exit 1
