#!/usr/bin/env bash
# 夸克网盘驱动真实账号手测。凭据只放在仓库根目录的 .secrets/（已在 .gitignore 里），不要提交、不要贴进日志。
#
# 步骤：
#   1. 扫码登录（默认）：
#        scripts/manual/quark.sh login        # 生成 .secrets/quark-qr.png，用夸克 App 扫码并确认
#      登录成功后 Cookie 写进 .secrets/quark.json（权限 600），二维码图片自动删除。
#   2. 粘贴 Cookie：手工创建 .secrets/quark.json 后执行 login 只做校验：
#        {"login_mode": "paste_cookie", "cookie": "__pus=...; __puus=...; ..."}
#   3. 一致性测试（在网盘里建临时目录 vfstest-<随机>，上传约 20 MiB 后删除）：
#        scripts/manual/quark.sh test
#      建议 root_folder_id 指向专用空目录的 fid（默认 0 为整个网盘，测试只动它自己建的临时目录）。
#   4. 手测完成后在夸克网盘网页版检查回收站，确认没有残留；不再使用时删除 .secrets/quark*。
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
CONFIG="${QUARK_CONFIG:-.secrets/quark.json}"
case "$CONFIG" in /*) ;; *) CONFIG="$ROOT/$CONFIG" ;; esac
mkdir -p "$(dirname "$CONFIG")"
chmod 700 "$(dirname "$CONFIG")" 2>/dev/null || true
export GOPROXY="${GOPROXY:-https://proxy.golang.org,direct}"
cd "$ROOT/lemuni-drive-core"

case "${1:-}" in
  login)
    [ -f "$CONFIG" ] || echo '{"login_mode":"web_qrcode"}' > "$CONFIG"
    chmod 600 "$CONFIG"
    LEMUNI_QUARK_LOGIN=1 LEMUNI_QUARK_CONFIG="$CONFIG" \
      go test -count=1 -v -timeout 15m -run '^TestManualLogin$' ./internal/drivers/quark/
    ;;
  test)
    [ -f "$CONFIG" ] || { echo "缺少 ${CONFIG}，先执行 login" >&2; exit 1; }
    LEMUNI_QUARK_CONFIG="$CONFIG" \
      go test -count=1 -v -timeout 60m -run '^TestManualConformance$' ./internal/drivers/quark/
    ;;
  *)
    echo "用法：scripts/manual/quark.sh login|test   （QUARK_CONFIG 指定配置文件，默认 .secrets/quark.json）" >&2
    exit 2
    ;;
esac
