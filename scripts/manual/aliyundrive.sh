#!/usr/bin/env bash
# 阿里云盘驱动真实账号手测。凭据只放在仓库根目录的 .secrets/（已在 .gitignore 里），不要提交、不要贴进日志。
#
# 步骤：
#   1. 网页扫码模式（默认）：
#        scripts/manual/aliyundrive.sh login       # 生成 .secrets/aliyundrive-qr.png，用阿里云盘 App 扫码并确认
#      登录成功后 refresh_token 写进 .secrets/aliyundrive.json（权限 600）。
#   2. 开放平台模式：先在 .secrets/aliyundrive-openapi.json 写好自己应用的密钥
#        {"login_mode": "openapi", "client_id": "...", "client_secret": "..."}
#      再执行  ALIYUNDRIVE_CONFIG=.secrets/aliyundrive-openapi.json scripts/manual/aliyundrive.sh login
#   3. 一致性测试会在存储根目录下建临时目录 /vfstest-<随机>，上传约 20 MiB 后删除（永久删除，不进回收站）。
#      强烈建议先在阿里云盘里建一个专用空文件夹，把它的 file_id 写进配置的 root_folder_id：
#        {"root_folder_id": "<文件夹 file_id>", "drive": "backup"}
#      然后执行：
#        scripts/manual/aliyundrive.sh test
#   4. 手测完成后在阿里云盘里检查，确认没有残留；不再使用时删除 .secrets/aliyundrive*.json 与二维码图片，
#      并在阿里云盘 App「设置 - 登录设备管理」里移除名为 LemuniDrive 的设备。
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
CONFIG="${ALIYUNDRIVE_CONFIG:-.secrets/aliyundrive.json}"
case "$CONFIG" in /*) ;; *) CONFIG="$ROOT/$CONFIG" ;; esac
mkdir -p "$(dirname "$CONFIG")"
chmod 700 "$(dirname "$CONFIG")" 2>/dev/null || true
export GOPROXY="${GOPROXY:-https://proxy.golang.org,direct}"
cd "$ROOT/lemuni-drive-core"

case "${1:-}" in
  login)
    [ -f "$CONFIG" ] || echo '{"login_mode":"web_qrcode","drive":"backup"}' > "$CONFIG"
    chmod 600 "$CONFIG"
    LEMUNI_ALIYUNDRIVE_LOGIN=1 LEMUNI_ALIYUNDRIVE_CONFIG="$CONFIG" \
      go test -count=1 -v -timeout 15m -run '^TestManualLogin$' ./internal/drivers/aliyundrive/
    ;;
  test)
    [ -f "$CONFIG" ] || { echo "缺少 ${CONFIG}，先执行 login" >&2; exit 1; }
    LEMUNI_ALIYUNDRIVE_CONFIG="$CONFIG" \
      go test -count=1 -v -timeout 60m -run '^TestManualConformance$' ./internal/drivers/aliyundrive/
    ;;
  *)
    echo "用法：scripts/manual/aliyundrive.sh login|test   （ALIYUNDRIVE_CONFIG 指定配置文件，默认 .secrets/aliyundrive.json）" >&2
    exit 2
    ;;
esac
