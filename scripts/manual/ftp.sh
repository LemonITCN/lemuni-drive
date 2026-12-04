#!/usr/bin/env bash
# FTP / FTPS 驱动对真实服务器的手测（NAS、虚拟主机等）。CI 里已经用 vsftpd 服务容器跑同一个测试。
# 凭据只放在仓库根目录的 .secrets/ftp.env（已在 .gitignore 里），不要提交、不要贴进日志。
#
# 步骤：
#   1. 写好 .secrets/ftp.env（权限 600）：
#        LEMUNI_TEST_FTP_ADDR=nas.local:21
#        LEMUNI_TEST_FTP_USER=bob
#        LEMUNI_TEST_FTP_PASSWORD=...
#        LEMUNI_TEST_FTP_TLS=explicit          # none / explicit / implicit
#        LEMUNI_TEST_FTP_INSECURE=1            # 服务器用自签名证书时
#   2. 执行 scripts/manual/ftp.sh：在登录目录下建 lemuni-test-<随机>，跑一致性测试（约 9 MiB）后删除，
#      最后用错误密码确认报「需要重新登录」且错误里没有密码。
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
ENVF="${FTP_ENV:-$ROOT/.secrets/ftp.env}"
[ -f "$ENVF" ] || { echo "缺少 ${ENVF}，按脚本开头的说明创建" >&2; exit 1; }
chmod 600 "$ENVF" 2>/dev/null || true
set -a
# shellcheck disable=SC1090
. "$ENVF"
set +a
export GOPROXY="${GOPROXY:-https://proxy.golang.org,direct}"
cd "$ROOT/lemuni-drive-core"
go test -count=1 -v -timeout 30m -run '^TestReal$' ./internal/drivers/ftp/
