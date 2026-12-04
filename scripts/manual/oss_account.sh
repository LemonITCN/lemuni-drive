#!/usr/bin/env bash
# 阿里云账号（oss_account）驱动真实账号手测。凭据只放在仓库根目录的 .secrets/（已在 .gitignore 里），不要提交、不要贴进日志。
#
# 步骤：
#   1. 准备密钥：RAM 访问控制 → 用户 → AccessKey；需要 oss:ListBuckets。
#   2. 写好 .secrets/oss_account.json（权限 600），内容是驱动配置，例如：
#        {"access_key_id": "...", "access_key_secret": "..."}
#   3. 执行：
#        scripts/manual/oss_account.sh                 只列出存储桶，核对地域、存储类型、创建时间与账号 ID
#        scripts/manual/oss_account.sh my-test-bucket   另外在该存储桶的 /vfstest-manual-<随机> 下跑一致性测试（约 20 MiB，结束后删除）
#      建议用专门的测试存储桶。
#   4. 手测完成后在控制台确认没有残留目录与未完成的分片上传。不再使用时删除配置文件并停用密钥。
#   OSS_ACCOUNT_CONFIG 可以指定别的配置文件（相对仓库根目录或绝对路径）。
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
CONFIG="${OSS_ACCOUNT_CONFIG:-.secrets/oss_account.json}"
case "$CONFIG" in /*) ;; *) CONFIG="$ROOT/$CONFIG" ;; esac
[ -f "$CONFIG" ] || { echo "缺少 ${CONFIG}，按脚本开头的说明创建" >&2; exit 1; }
chmod 600 "$CONFIG" 2>/dev/null || true
export GOPROXY="${GOPROXY:-https://proxy.golang.org,direct}"
cd "$ROOT/lemuni-drive-core"
LEMUNI_OSS_ACCOUNT_CONFIG="$CONFIG" LEMUNI_OSS_ACCOUNT_BUCKET="${1:-}" \
  go test -count=1 -v -timeout 60m -run '^TestManualConformance$' ./internal/drivers/ossaccount/
