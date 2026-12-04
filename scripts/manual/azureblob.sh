#!/usr/bin/env bash
# Azure Blob 存储驱动真实账号手测。凭据只放在仓库根目录的 .secrets/（已在 .gitignore 里），不要提交、不要贴进日志。
#
# 步骤：
#   1. 建议专门建一个测试用容器（或在已有容器里用专用前缀）。
#   2. 写好 .secrets/azureblob.json（权限 600），内容是驱动配置，例如：
#        {"account": "<存储账户>", "account_key": "<访问密钥>", "container": "lemuni-test", "prefix": "manual"}
#      中国区加 "cloud": "china"；用 SAS 令牌时把 account_key 换成 "sas": "sv=...&sig=..."（此时不测直链）。
#   3. 执行：
#        scripts/manual/azureblob.sh
#      会先做连通性检查，再在前缀下建临时目录 /vfstest-<随机>，上传约 40 MiB（含分块上传）、改名、复制、删除，
#      最后生成直链（服务 SAS）并下载核对。全部用例结束后删除临时目录。
#   4. 未提交的块（中断的上传）由 Azure 7 天后自动清理。不再使用时删除 .secrets/azureblob.json，并在 Azure 门户轮换访问密钥。
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
CONFIG="${AZUREBLOB_CONFIG:-.secrets/azureblob.json}"
case "$CONFIG" in /*) ;; *) CONFIG="$ROOT/$CONFIG" ;; esac
[ -f "$CONFIG" ] || { echo "缺少 ${CONFIG}，按脚本开头的说明创建" >&2; exit 1; }
chmod 600 "$CONFIG" 2>/dev/null || true
export GOPROXY="${GOPROXY:-https://proxy.golang.org,direct}"
cd "$ROOT/lemuni-drive-core"
LEMUNI_AZUREBLOB_CONFIG="$CONFIG" \
  go test -count=1 -v -timeout 60m -run '^TestManualConformance$' ./internal/drivers/azureblob/
