#!/usr/bin/env bash
# UC 网盘驱动真实账号手测。凭据只放在仓库根目录的 .secrets/（已在 .gitignore 里），不要提交、不要贴进日志。
#
# UC 网盘没有扫码方式（客户端里可用官方登录页），命令行手测用粘贴 Cookie：
#   1. 在已登录 drive.uc.cn 的浏览器开发者工具里复制发往 pc-api.uc.cn 的请求的完整 Cookie，写进 .secrets/uc.json：
#        {"login_mode": "paste_cookie", "cookie": "__pus=...; __puus=...; ..."}
#      然后执行 scripts/manual/uc.sh login 校验（校验通过后补写昵称等字段）。
#   2. 一致性测试（建临时目录、上传约 20 MiB 后删除）：
#        scripts/manual/uc.sh test
#   3. 手测完成后在 UC 网盘网页版检查回收站；不再使用时删除 .secrets/uc*。
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
CONFIG="${UC_CONFIG:-.secrets/uc.json}"
case "$CONFIG" in /*) ;; *) CONFIG="$ROOT/$CONFIG" ;; esac
mkdir -p "$(dirname "$CONFIG")"
chmod 700 "$(dirname "$CONFIG")" 2>/dev/null || true
export GOPROXY="${GOPROXY:-https://proxy.golang.org,direct}"
cd "$ROOT/lemuni-drive-core"

case "${1:-}" in
  login)
    [ -f "$CONFIG" ] || { echo "请先按脚本说明创建 ${CONFIG}（粘贴 Cookie）" >&2; exit 1; }
    chmod 600 "$CONFIG"
    LEMUNI_UC_LOGIN=1 LEMUNI_UC_CONFIG="$CONFIG" \
      go test -count=1 -v -timeout 15m -run '^TestManualLogin$' ./internal/drivers/uc/
    ;;
  test)
    [ -f "$CONFIG" ] || { echo "缺少 ${CONFIG}" >&2; exit 1; }
    LEMUNI_UC_CONFIG="$CONFIG" \
      go test -count=1 -v -timeout 60m -run '^TestManualConformance$' ./internal/drivers/uc/
    ;;
  *)
    echo "用法：scripts/manual/uc.sh login|test   （UC_CONFIG 指定配置文件，默认 .secrets/uc.json）" >&2
    exit 2
    ;;
esac
