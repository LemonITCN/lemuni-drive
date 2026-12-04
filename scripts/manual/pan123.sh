#!/usr/bin/env bash
# 123 云盘驱动真实账号手测（123 云盘开放平台）。凭据只放在仓库根目录的 .secrets/（已在 .gitignore 里），不要提交、不要贴进日志。
#
# 步骤：
#   1. 开发者密钥（推荐，无需交互）：在 123 云盘开放平台申请开发者权益，写 .secrets/pan123.json：
#        {"login_mode": "openapi", "client_id": "...", "client_secret": "..."}
#      直接执行 test（首次会换 access_token 并写回配置文件）。
#   2. 或者粘贴 access_token：
#        {"login_mode": "paste_token", "access_token": "..."}
#      执行 scripts/manual/pan123.sh login 校验。
#   3. 第三方应用授权（oauth_web）要在 LemuniDrive 客户端里打开官方授权页，命令行做不了。
#   4. 一致性测试（建临时目录、上传约 20 MiB 后删除；开放平台各接口有 QPS 限制，驱动会排队，测试约需几分钟）：
#        scripts/manual/pan123.sh test
#   5. 手测完成后在 123 云盘网页版检查回收站；不再使用时删除 .secrets/pan123*。
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
CONFIG="${PAN123_CONFIG:-.secrets/pan123.json}"
case "$CONFIG" in /*) ;; *) CONFIG="$ROOT/$CONFIG" ;; esac
mkdir -p "$(dirname "$CONFIG")"
chmod 700 "$(dirname "$CONFIG")" 2>/dev/null || true
export GOPROXY="${GOPROXY:-https://proxy.golang.org,direct}"
cd "$ROOT/lemuni-drive-core"

case "${1:-}" in
  login)
    [ -f "$CONFIG" ] || { echo "请先按脚本说明创建 ${CONFIG}" >&2; exit 1; }
    chmod 600 "$CONFIG"
    LEMUNI_PAN123_LOGIN=1 LEMUNI_PAN123_CONFIG="$CONFIG" \
      go test -count=1 -v -timeout 15m -run '^TestManualLogin$' ./internal/drivers/pan123/
    ;;
  test)
    [ -f "$CONFIG" ] || { echo "缺少 ${CONFIG}" >&2; exit 1; }
    chmod 600 "$CONFIG"
    LEMUNI_PAN123_CONFIG="$CONFIG" \
      go test -count=1 -v -timeout 60m -run '^TestManualConformance$' ./internal/drivers/pan123/
    ;;
  *)
    echo "用法：scripts/manual/pan123.sh login|test   （PAN123_CONFIG 指定配置文件，默认 .secrets/pan123.json）" >&2
    exit 2
    ;;
esac
