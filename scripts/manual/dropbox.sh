#!/usr/bin/env bash
# Dropbox 驱动真实账号手测。凭据只放在仓库根目录的 .secrets/（已在 .gitignore 里），不要提交、不要贴进日志。
#
# 步骤：
#   1. Dropbox App Console（dropbox.com/developers/apps）→ Create app → Scoped access；访问范围选 App folder（推荐手测用）
#      或 Full Dropbox；Permissions 页勾选 account_info.read、files.metadata.read/write、files.content.read/write、
#      sharing.read/write 并提交。
#   2. 写好 .secrets/dropbox.json（权限 600）：
#        {"app_key": "...", "root_path": "/lemuni-manual"}
#   3. 登录：打开脚本打印的授权页，点「允许」后把页面上显示的授权码粘贴回终端：
#        scripts/manual/dropbox.sh login
#   4. 一致性测试（在根目录下建 /vfstest-<随机>，上传约 20 MiB 后删除；个人账户的删除会进入「已删除的文件」）：
#        scripts/manual/dropbox.sh test
#   5. 手测完成后在 dropbox.com 检查没有残留；不再使用时删除 .secrets/dropbox.json，
#      并在 dropbox.com/account/connected_apps 断开该应用。
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
CONFIG="${DROPBOX_CONFIG:-.secrets/dropbox.json}"
case "$CONFIG" in /*) ;; *) CONFIG="$ROOT/$CONFIG" ;; esac
[ -f "$CONFIG" ] || { echo "缺少 ${CONFIG}，按脚本开头的说明创建" >&2; exit 1; }
chmod 600 "$CONFIG"
export GOPROXY="${GOPROXY:-https://proxy.golang.org,direct}"
cd "$ROOT/lemuni-drive-core"
case "${1:-}" in
  login)
    BIN="$(mktemp -d)"
    trap 'rm -rf "$BIN"' EXIT
    go test -c -o "$BIN/dropbox.test" ./internal/drivers/dropbox/
    LEMUNI_MANUAL_LOGIN=1 LEMUNI_DROPBOX_CONFIG="$CONFIG" "$BIN/dropbox.test" -test.run '^TestManualLogin$' -test.v -test.timeout 20m
    ;;
  test)
    LEMUNI_DROPBOX_CONFIG="$CONFIG" go test -count=1 -v -timeout 60m -run '^TestManualConformance$' ./internal/drivers/dropbox/
    ;;
  *)
    echo "用法：scripts/manual/dropbox.sh login|test   （DROPBOX_CONFIG 指定配置文件，默认 .secrets/dropbox.json）" >&2
    exit 2
    ;;
esac
