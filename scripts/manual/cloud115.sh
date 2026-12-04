#!/usr/bin/env bash
# 115 网盘驱动真实账号手测（115 开放平台）。凭据只放在仓库根目录的 .secrets/（已在 .gitignore 里），不要提交、不要贴进日志。
#
# 步骤：
#   1. 扫码授权（需要你在 115 开放平台登记、已通过审核的应用 AppID）：
#        echo '{"login_mode":"open_qrcode","app_id":"<你的 AppID>"}' > .secrets/cloud115.json
#        scripts/manual/cloud115.sh login     # 生成 .secrets/cloud115-qr.png，用 115 App 扫码并确认授权
#      成功后 refresh_token 等写进 .secrets/cloud115.json（权限 600）。
#   2. 或者粘贴 refresh_token：
#        {"login_mode": "paste_token", "refresh_token": "..."}
#      再执行 login（会立即续期一次，原来的 refresh_token 随即失效，新的写回配置文件）。
#   3. 一致性测试（建临时目录、上传约 20 MiB 后删除）：
#        scripts/manual/cloud115.sh test
#   4. 115 的删除会进 115 回收站，手测完成后在 115 网页版清空回收站里的 vfstest-* 条目；不再使用时删除 .secrets/cloud115*。
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
CONFIG="${CLOUD115_CONFIG:-.secrets/cloud115.json}"
case "$CONFIG" in /*) ;; *) CONFIG="$ROOT/$CONFIG" ;; esac
mkdir -p "$(dirname "$CONFIG")"
chmod 700 "$(dirname "$CONFIG")" 2>/dev/null || true
export GOPROXY="${GOPROXY:-https://proxy.golang.org,direct}"
cd "$ROOT/lemuni-drive-core"

case "${1:-}" in
  login)
    [ -f "$CONFIG" ] || { echo "请先按脚本说明创建 ${CONFIG}（填 app_id 或 refresh_token）" >&2; exit 1; }
    chmod 600 "$CONFIG"
    LEMUNI_CLOUD115_LOGIN=1 LEMUNI_CLOUD115_CONFIG="$CONFIG" \
      go test -count=1 -v -timeout 15m -run '^TestManualLogin$' ./internal/drivers/cloud115/
    ;;
  test)
    [ -f "$CONFIG" ] || { echo "缺少 ${CONFIG}，先执行 login" >&2; exit 1; }
    LEMUNI_CLOUD115_CONFIG="$CONFIG" \
      go test -count=1 -v -timeout 60m -run '^TestManualConformance$' ./internal/drivers/cloud115/
    ;;
  *)
    echo "用法：scripts/manual/cloud115.sh login|test   （CLOUD115_CONFIG 指定配置文件，默认 .secrets/cloud115.json）" >&2
    exit 2
    ;;
esac
