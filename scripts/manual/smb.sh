#!/usr/bin/env bash
# SMB 驱动对真实共享的手测（Windows 共享、群晖 / 威联通 NAS）。CI 里已经用 Samba 服务容器跑同一个测试。
# 凭据只放在仓库根目录的 .secrets/smb.env（已在 .gitignore 里），不要提交、不要贴进日志。
#
# 步骤：
#   1. 写好 .secrets/smb.env（权限 600）：
#        LEMUNI_TEST_SMB_ADDR=192.168.1.10:445
#        LEMUNI_TEST_SMB_SHARE=public
#        LEMUNI_TEST_SMB_USER=bob
#        LEMUNI_TEST_SMB_PASSWORD=...
#   2. 执行 scripts/manual/smb.sh：在共享里建 lemuni-test-<随机>，跑一致性测试（约 9 MiB）、容量、断线重连、目录复制，
#      再确认共享不存在与密码错误的提示，结束后删除临时目录。
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
ENVF="${SMB_ENV:-$ROOT/.secrets/smb.env}"
[ -f "$ENVF" ] || { echo "缺少 ${ENVF}，按脚本开头的说明创建" >&2; exit 1; }
chmod 600 "$ENVF" 2>/dev/null || true
set -a
# shellcheck disable=SC1090
. "$ENVF"
set +a
export GOPROXY="${GOPROXY:-https://proxy.golang.org,direct}"
cd "$ROOT/lemuni-drive-core"
go test -count=1 -v -timeout 30m -run '^TestReal$' ./internal/drivers/smb/
