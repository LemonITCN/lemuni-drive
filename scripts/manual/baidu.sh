#!/usr/bin/env bash
# 百度网盘驱动真实账号手测。凭据只放在仓库根目录的 .secrets/（已在 .gitignore 里），不要提交、不要贴进日志。
#
# 步骤：
#   1. 网页扫码模式（默认）：
#        scripts/manual/baidu.sh login            # 生成 .secrets/baidu-qr.png，用百度网盘 App 扫码并确认
#      登录成功后 Cookie 写进 .secrets/baidu.json（权限 600）。
#      也可以手工创建 .secrets/baidu.json：
#        {"login_mode": "web_qrcode", "cookie": "BDUSS=...; STOKEN=...", "root_path": "/lemuni-manual"}
#   2. 开放平台模式：先在 .secrets/baidu-openapi.json 写好自己应用的密钥
#        {"login_mode": "openapi_device", "app_key": "...", "secret_key": "...", "root_path": "/apps/<应用名>"}
#      再执行  BAIDU_CONFIG=.secrets/baidu-openapi.json scripts/manual/baidu.sh login
#      注意：未审核的应用每小时只能调用 10 次接口，一致性测试会远超这个次数，只适合验证授权流程。
#   3. 一致性测试（在 root_path 下建临时目录，上传约 20 MiB 后删除）：
#        scripts/manual/baidu.sh test
#      建议 root_path 指向专用的空目录，例如 /lemuni-manual。
#   4. 手测完成后在百度网盘网页端检查回收站，确认没有残留；不再使用时删除 .secrets/baidu*.json 与二维码图片。
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
CONFIG="${BAIDU_CONFIG:-.secrets/baidu.json}"
case "$CONFIG" in /*) ;; *) CONFIG="$ROOT/$CONFIG" ;; esac
mkdir -p "$(dirname "$CONFIG")"
chmod 700 "$(dirname "$CONFIG")" 2>/dev/null || true
export GOPROXY="${GOPROXY:-https://proxy.golang.org,direct}"
cd "$ROOT/lemuni-drive-core"

case "${1:-}" in
  login)
    [ -f "$CONFIG" ] || echo '{"login_mode":"web_qrcode","root_path":"/lemuni-manual"}' > "$CONFIG"
    chmod 600 "$CONFIG"
    LEMUNI_BAIDU_LOGIN=1 LEMUNI_BAIDU_CONFIG="$CONFIG" \
      go test -count=1 -v -timeout 15m -run '^TestManualLogin$' ./internal/drivers/baidu/
    ;;
  test)
    [ -f "$CONFIG" ] || { echo "缺少 ${CONFIG}，先执行 login" >&2; exit 1; }
    LEMUNI_BAIDU_CONFIG="$CONFIG" \
      go test -count=1 -v -timeout 60m -run '^TestManualConformance$' ./internal/drivers/baidu/
    ;;
  *)
    echo "用法：scripts/manual/baidu.sh login|test   （BAIDU_CONFIG 指定配置文件，默认 .secrets/baidu.json）" >&2
    exit 2
    ;;
esac
