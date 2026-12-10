#!/usr/bin/env bash
# 无头版冒烟测试（CI 与本机共用）：在临时数据目录里跑一遍守护进程的基本链路，结束后清理。
#
#   scripts/smoke.sh <lemuni-drive 程序> [端口]
#
# 覆盖：version、daemon --detach、status、settings（本机目录白名单）、storage add local、put / cat / ls / cp / mv / rm、
# server on（回环）、/healthz、/api/v1/info（needs_setup）、首页与安全响应头、外来 Host 被拒、server off、stop。
# 不需要网络与管理员权限。数据目录放在系统临时目录（Unix socket 路径有长度上限，目录不能太深）。
set -euo pipefail
# 下面按中文输出做检查：固定界面语言，不受运行环境（如 macOS runner 的 en_US）影响
export LANG=zh_CN.UTF-8 LC_ALL=zh_CN.UTF-8 LC_MESSAGES=zh_CN.UTF-8

B="${1:?用法：scripts/smoke.sh <lemuni-drive 程序> [端口]}"
PORT="${2:-17811}"
case "$B" in /*) ;; *) B="$PWD/$B" ;; esac

BASE_TMP="${RUNNER_TEMP:-${TMPDIR:-/tmp}}"
WORK="$(mktemp -d "${BASE_TMP%/}/lmds.XXXXXX")"
# macOS 的 /var 是 /private/var 的符号链接，白名单按真实路径比较
WORK="$(cd "$WORK" && pwd -P)"
export LEMUNI_DATA_DIR="$WORK/d"
FILES="$WORK/files"
mkdir -p "$FILES" "$WORK/in"

fail() {
  echo "::error::冒烟测试失败：$*" >&2
  echo "----- 守护进程日志 -----" >&2
  cat "$LEMUNI_DATA_DIR"/logs/*.log 2>/dev/null | tail -50 >&2 || true
  exit 1
}
cleanup() {
  "$B" stop >/dev/null 2>&1 || true
  rm -rf "${WORK:?}"
}
trap cleanup EXIT

step() { echo "== $*"; }
# 不用 grep -q：它找到第一处就退出，前面的命令写管道会收到 SIGPIPE，在 pipefail 下整条管道随机失败
qgrep() { grep "$@" >/dev/null; }

step version
"$B" version | qgrep '^LemuniDrive ' || fail "version 输出格式不对"

step "daemon --detach"
"$B" daemon --detach || fail "守护进程启动失败"
"$B" status | qgrep '运行中' || fail "status 没有显示运行中"

step "本机目录存储"
"$B" settings set "local_allowed_roots=[\"$FILES\"]" >/dev/null || fail "settings set"
printf '{"root":"%s"}' "$FILES" > "$WORK/loc.json"
"$B" storage add loc --driver local --config "$WORK/loc.json" >/dev/null || fail "storage add"

step "文件操作"
echo "hello smoke" > "$WORK/in/hello.txt"
"$B" put "$WORK/in/hello.txt" /loc/a/hello.txt >/dev/null || fail "put"
[ "$("$B" cat /loc/a/hello.txt)" = "hello smoke" ] || fail "cat 内容不对"
"$B" ls /loc/a | qgrep hello.txt || fail "ls"
"$B" cp /loc/a/hello.txt /loc/b.txt >/dev/null || fail "cp"
"$B" mv /loc/b.txt /loc/c.txt >/dev/null || fail "mv"
[ "$(cat "$FILES/c.txt")" = "hello smoke" ] || fail "mv 后磁盘上的文件不对"
"$B" rm /loc/c.txt >/dev/null || fail "rm"
[ ! -e "$FILES/c.txt" ] || fail "rm 后文件仍在"

step "Web 端（回环 127.0.0.1:${PORT}）"
"$B" server on --listen "127.0.0.1:$PORT" </dev/null >/dev/null || fail "server on"
URL="http://127.0.0.1:$PORT"
ok=0
for _ in $(seq 1 30); do
  if [ "$(curl -fsS "$URL/healthz" 2>/dev/null)" = ok ]; then ok=1; break; fi
  sleep 1
done
[ "$ok" = 1 ] || fail "/healthz 没有响应"
curl -fsS "$URL/api/v1/info" | qgrep '"needs_setup":true' || fail "/api/v1/info 没有 needs_setup"
[ -s "$LEMUNI_DATA_DIR/setup-token" ] || fail "没有生成初始化令牌"
curl -fsS -D "$WORK/h.txt" -o "$WORK/index.html" "$URL/" || fail "首页"
qgrep -i '^content-security-policy:' "$WORK/h.txt" || fail "首页缺少 CSP"
qgrep -i '^x-frame-options: *deny' "$WORK/h.txt" || fail "首页缺少 X-Frame-Options"
code="$(curl -s -o /dev/null -w '%{http_code}' -H 'Host: evil.example' "$URL/api/v1/info")"
[ "$code" = 403 ] || fail "外来 Host 应返回 403，实际 $code"
code="$(curl -s -o /dev/null -w '%{http_code}' "$URL/api/v1/fs/list?path=/")"
[ "$code" != 200 ] || fail "未登录不应能列目录"
"$B" server off >/dev/null || fail "server off"
sleep 1
if curl -fsS -m 3 "$URL/healthz" >/dev/null 2>&1; then fail "server off 后仍在监听"; fi

step stop
"$B" stop >/dev/null || fail "stop"
for _ in $(seq 1 20); do
  "$B" status >/dev/null 2>&1 || break
  sleep 0.5
done
if "$B" status >/dev/null 2>&1; then fail "stop 后守护进程仍在运行"; fi
echo "冒烟测试通过"
