#!/usr/bin/env bash
# OneDrive 驱动真实账号手测。凭据只放在仓库根目录的 .secrets/（已在 .gitignore 里），不要提交、不要贴进日志。
#
# 步骤：
#   1. 在 Azure 门户（世纪互联版用 portal.azure.cn）→ Microsoft Entra ID → 应用注册 → 新注册：
#      账户类型选「任何组织目录中的帐户和个人 Microsoft 帐户」；身份验证里添加「移动和桌面应用程序」平台，
#      重定向 URI 填 http://localhost，「允许公共客户端流」设为「是」；API 权限添加 Microsoft Graph 委托权限
#      Files.ReadWrite.All、User.Read、offline_access。
#   2. 写好 .secrets/onedrive.json（权限 600），建议用专用的空文件夹做根目录：
#        {"client_id": "<应用程序(客户端) ID>", "root_path": "/lemuni-manual"}
#      世纪互联版加 "region": "china"；想用授权码登录加 "login_mode": "auth_code"。
#   3. 登录（设备码：按提示打开链接输入代码；授权码：粘贴浏览器跳转到的 http://localhost 地址）：
#        scripts/manual/onedrive.sh login
#      令牌写回 .secrets/onedrive.json（refresh_token 会轮换，每次运行后文件里都是最新的）。
#   4. 一致性测试（在根目录下建 /vfstest-<随机>，上传约 20 MiB 后永久删除；最后试一遍原生回收站）：
#        scripts/manual/onedrive.sh test
#   5. 手测完成后在 OneDrive 网页版检查根目录与回收站没有残留；不再使用时删除 .secrets/onedrive.json，
#      并在 account.live.com/consent/Manage（个人账户）或 myapps.microsoft.com（工作学校账户）撤销应用授权。
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
CONFIG="${ONEDRIVE_CONFIG:-.secrets/onedrive.json}"
case "$CONFIG" in /*) ;; *) CONFIG="$ROOT/$CONFIG" ;; esac
[ -f "$CONFIG" ] || { echo "缺少 ${CONFIG}，按脚本开头的说明创建" >&2; exit 1; }
chmod 600 "$CONFIG"
export GOPROXY="${GOPROXY:-https://proxy.golang.org,direct}"
cd "$ROOT/lemuni-drive-core"
case "${1:-}" in
  login)
    BIN="$(mktemp -d)"
    trap 'rm -rf "$BIN"' EXIT
    go test -c -o "$BIN/onedrive.test" ./internal/drivers/onedrive/
    LEMUNI_MANUAL_LOGIN=1 LEMUNI_ONEDRIVE_CONFIG="$CONFIG" "$BIN/onedrive.test" -test.run '^TestManualLogin$' -test.v -test.timeout 20m
    ;;
  test)
    LEMUNI_ONEDRIVE_CONFIG="$CONFIG" go test -count=1 -v -timeout 60m -run '^TestManualConformance$' ./internal/drivers/onedrive/
    ;;
  *)
    echo "用法：scripts/manual/onedrive.sh login|test   （ONEDRIVE_CONFIG 指定配置文件，默认 .secrets/onedrive.json）" >&2
    exit 2
    ;;
esac
