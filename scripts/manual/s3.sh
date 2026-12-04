#!/usr/bin/env bash
# S3 兼容存储驱动真实账号手测。凭据只放在仓库根目录的 .secrets/（已在 .gitignore 里），不要提交、不要贴进日志。
#
# 步骤：
#   1. 建议专门建一个测试用存储桶（或在已有存储桶里用专用前缀），并用只授权该存储桶的子账号密钥。
#   2. 写好 .secrets/s3.json（权限 600），内容是驱动配置，例如：
#        {"provider": "aws", "region": "ap-northeast-1", "bucket": "my-test-bucket", "access_key": "...", "secret_key": "...", "prefix": "lemuni-manual"}
#      其他服务商把 provider 换成 r2 / minio / b2 / qiniu / upyun / huawei / jdcloud / volcengine / ksyun / wasabi /
#      digitalocean / other；R2、MinIO、other 还要填 endpoint（如 "https://<账户 ID>.r2.cloudflarestorage.com"）。
#      预设端点里标注「需核对」的服务商（见 docs/drivers/s3.md），首次接入务必跑一遍本脚本。
#   3. 执行：
#        scripts/manual/s3.sh
#      会先做连通性检查，再在前缀下建临时目录 /vfstest-<随机>，上传约 20 MiB（含分片上传）、改名、复制、删除，
#      最后生成预签名地址并下载核对。全部用例结束后删除临时目录。
#   4. 手测完成后在控制台检查前缀下没有残留，并在「碎片 / 未完成的分片上传」里确认没有遗留（应已全部放弃）。
#      不再使用时删除 .secrets/s3.json 并在云控制台停用该密钥。
#   S3_CONFIG 可以指定别的配置文件（相对仓库根目录或绝对路径），便于对多个服务商分别手测。
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
CONFIG="${S3_CONFIG:-.secrets/s3.json}"
case "$CONFIG" in /*) ;; *) CONFIG="$ROOT/$CONFIG" ;; esac
[ -f "$CONFIG" ] || { echo "缺少 ${CONFIG}，按脚本开头的说明创建" >&2; exit 1; }
chmod 600 "$CONFIG" 2>/dev/null || true
export GOPROXY="${GOPROXY:-https://proxy.golang.org,direct}"
cd "$ROOT/lemuni-drive-core"
LEMUNI_S3_CONFIG="$CONFIG" \
  go test -count=1 -v -timeout 60m -run '^TestManualConformance$' ./internal/drivers/s3/
