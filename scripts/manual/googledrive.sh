#!/usr/bin/env bash
# Google 云端硬盘驱动真实账号手测。凭据只放在仓库根目录的 .secrets/（已在 .gitignore 里），不要提交、不要贴进日志。
#
# 步骤：
#   1. Google Cloud Console 新建项目 → 启用 Google Drive API → OAuth 同意屏幕选「外部」，把自己的账户加为测试用户
#      （测试状态下 refresh_token 7 天失效，长期使用需发布为正式版）→ 凭据 → 创建 OAuth 客户端 ID，类型「桌面应用」。
#   2. 写好 .secrets/googledrive.json（权限 600），建议用专用的空文件夹做根目录：
#        {"client_id": "...apps.googleusercontent.com", "client_secret": "...", "root_folder_id": "<文件夹 ID>"}
#      文件夹 ID 是打开文件夹时地址栏 folders/ 后面那一段。
#   3. 登录：打开脚本打印的授权页，同意后浏览器跳到打不开的 127.0.0.1 页面，把地址栏的完整地址粘贴回终端：
#        scripts/manual/googledrive.sh login
#   4. 一致性测试（在根文件夹下建 /vfstest-<随机>，上传约 20 MiB 后永久删除；最后试一遍回收站）：
#        scripts/manual/googledrive.sh test
#   5. 手测完成后在 drive.google.com 检查根文件夹与回收站没有残留；不再使用时删除 .secrets/googledrive.json，
#      并在 myaccount.google.com/permissions 移除该应用的访问权限。
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
CONFIG="${GOOGLEDRIVE_CONFIG:-.secrets/googledrive.json}"
case "$CONFIG" in /*) ;; *) CONFIG="$ROOT/$CONFIG" ;; esac
[ -f "$CONFIG" ] || { echo "缺少 ${CONFIG}，按脚本开头的说明创建" >&2; exit 1; }
chmod 600 "$CONFIG"
export GOPROXY="${GOPROXY:-https://proxy.golang.org,direct}"
cd "$ROOT/lemuni-drive-core"
case "${1:-}" in
  login)
    BIN="$(mktemp -d)"
    trap 'rm -rf "$BIN"' EXIT
    go test -c -o "$BIN/googledrive.test" ./internal/drivers/googledrive/
    LEMUNI_MANUAL_LOGIN=1 LEMUNI_GOOGLEDRIVE_CONFIG="$CONFIG" "$BIN/googledrive.test" -test.run '^TestManualLogin$' -test.v -test.timeout 20m
    ;;
  test)
    LEMUNI_GOOGLEDRIVE_CONFIG="$CONFIG" go test -count=1 -v -timeout 60m -run '^TestManualConformance$' ./internal/drivers/googledrive/
    ;;
  *)
    echo "用法：scripts/manual/googledrive.sh login|test   （GOOGLEDRIVE_CONFIG 指定配置文件，默认 .secrets/googledrive.json）" >&2
    exit 2
    ;;
esac
