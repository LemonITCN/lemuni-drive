#!/usr/bin/env bash
# 阿里云 OSS 驱动真实账号手测。凭据只放在仓库根目录的 .secrets/（已在 .gitignore 里），不要提交、不要贴进日志。
#
# 步骤：
#   1. 建议专门建一个测试用存储桶（或在已有存储桶里用专用前缀），并用只授权该存储桶的子账号密钥。
#   2. 写好 .secrets/oss.json（权限 600），内容是驱动配置，例如：
#        {"region": "cn-hangzhou", "bucket": "my-test-bucket", "access_key_id": "...", "access_key_secret": "...", "prefix": "lemuni-manual"}
#      2025-03-20 之后开通的账号在中国内地地域要加 "custom_domain": "files.example.com"（已绑定到该存储桶的域名）。
#      预签名地址（URL 中包含 V4 签名）只做过本地模拟校验，本脚本是它对真实 OSS 的唯一验证，请务必跑通。
#   3. 执行：
#        scripts/manual/oss.sh
#      会先做连通性检查，再在前缀下建临时目录 /vfstest-<随机>，上传约 20 MiB（含分片上传）、改名、复制、删除，
#      最后生成预签名地址并下载核对。全部用例结束后删除临时目录。
#   4. 手测完成后在控制台检查前缀下没有残留，并在「碎片 / 未完成的分片上传」里确认没有遗留（应已全部放弃）。
#      不再使用时删除 .secrets/oss.json 并在云控制台停用该密钥。
#   OSS_CONFIG 可以指定别的配置文件（相对仓库根目录或绝对路径），便于对多个服务商分别手测。
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
CONFIG="${OSS_CONFIG:-.secrets/oss.json}"
case "$CONFIG" in /*) ;; *) CONFIG="$ROOT/$CONFIG" ;; esac
[ -f "$CONFIG" ] || { echo "缺少 ${CONFIG}，按脚本开头的说明创建" >&2; exit 1; }
chmod 600 "$CONFIG" 2>/dev/null || true
export GOPROXY="${GOPROXY:-https://proxy.golang.org,direct}"
cd "$ROOT/lemuni-drive-core"
LEMUNI_OSS_CONFIG="$CONFIG" \
  go test -count=1 -v -timeout 60m -run '^TestManualConformance$' ./internal/drivers/oss/
