# LemuniDrive

一个客户端，连接一切存储：百度网盘、阿里云盘、腾讯云 COS、阿里云 OSS、任何 S3 兼容存储、WebDAV、SFTP、本机目录……

- **统一管理**：所有存储在同一棵目录树里浏览、搜索、跨存储复制移动、断点续传、定时同步与备份。
- **挂载到本机**：把任意存储挂成本机磁盘（Linux FUSE、macOS 本机 NFS、Windows WinFsp，任意系统都可用内置 WebDAV 兜底）。
- **开放给 AI**：完整的 MCP（55 个工具），按令牌精确授权（哪些存储、哪些目录、读 / 写 / 删 / 管理），所有操作留审计。
- **自己的服务器**：任何一端都能打开「Web 端」，提供 Web 界面、远程管理与远程 MCP；账号强制两步验证（Google Authenticator 等 6 位验证码）。
- **客户端模式**：添加一台 LemuniDrive 服务器，它上面的全部存储自动出现在本机，经服务器中转；可以和本机直连的存储混用。
- **全平台**：Linux / macOS / Windows / FreeBSD 无头版（命令行 + 交互式菜单 + 后台服务 + 自升级）已可用；macOS 原生客户端（第二期）已可构建；Windows、Linux 图形客户端与 Android、iOS、HarmonyOS 按 [docs/spec.md §20](docs/spec.md) 分期推进。

设计文档：[docs/spec.md](docs/spec.md)，原生客户端契约 [docs/desktop.md](docs/desktop.md)；存储驱动契约：[docs/drivers.md](docs/drivers.md)，各驱动说明在 [docs/drivers/](docs/drivers/)。

## 当前状态

第一期（无头版）：Go 内核、9 个驱动（local、s3、oss、cos、baidu、aliyundrive、webdav、sftp、lemuni）、守护进程、命令行与交互式菜单、开机自启、自升级、挂载与缓存、Web 端 + Web 界面、账号 / 授权 / 两步验证 / 审计、MCP、定时任务、远程服务器、CI 与 Release。

第二期（macOS 客户端）：Swift + AppKit 原生界面，功能与 Web 界面逐页对应；内核作为常驻后台服务随安装包提供，界面退出后挂载、传输与定时任务照常运行；File Provider 扩展（Finder 里按需下载的系统级占位）已编入安装包，但守护进程的扩展专用通道尚未实现、系统能否加载自签名扩展尚未在真机确认（docs/desktop.md §9.2）。

尚未完成的部分（详见 spec 中标注「尚未实现」的条目）：Windows / Linux 图形客户端与手机端、客户端在线整包升级、Windows 系统级占位文件（cfapi 内核骨架已在，未真机验证）。百度网盘、阿里云盘只在模拟服务上测试过，真实账号的行为以 `scripts/manual/` 手测为准。

## 安装

### 下载发布包

在 [Releases](https://github.com/LemonITCN/lemuni-drive/releases) 下载对应平台的包：`lemuni-drive-<版本>-<linux|darwin|windows|freebsd>-<amd64|arm64>.tar.gz|zip`。每个包里只有一个静态程序 `lemuni-drive`（Windows 为 `lemuni-drive.exe`）。

```sh
sha256sum -c SHA256SUMS --ignore-missing      # 校验
tar -xzf lemuni-drive-*-linux-amd64.tar.gz
sudo install lemuni-drive-*-linux-amd64/lemuni-drive /usr/local/bin/
```

以后用 `lemuni-drive update` 在线升级：只接受版本号更大的正式版，并用编进程序的 Ed25519 公钥校验 `SHA256SUMS.sig`。

### macOS 客户端

下载 `LemuniDrive-<版本>-macos-universal.dmg`（macOS 13 起，Apple 芯片与 Intel 通用），打开后把 LemuniDrive 拖到「应用程序」。

安装包用本项目自己的 20 年代码签名证书「LemuniDrive Code Signing」签名，没有经过苹果公证，所以第一次打开时系统会提示「无法验证开发者」：

- 在「应用程序」里**右键**（或按住 Control 点按）LemuniDrive，选「打开」，再在对话框里点「打开」；或者
- 先正常双击一次，再到「系统设置 → 隐私与安全性」底部点「仍要打开」。

只需要做一次。以后同一张证书签名的新版本覆盖安装后，系统授权（登录项、防火墙等）保持不变。可以用下面的命令核对签名：

```sh
codesign --verify --deep --strict --verbose=2 /Applications/LemuniDrive.app
codesign -d --verbose=2 /Applications/LemuniDrive.app 2>&1 | grep Authority   # Authority=LemuniDrive Code Signing
```

客户端第一次启动时拉起后台服务（`LemuniDrive.app/Contents/Helpers/lemuni-drive-core`，就是无头版内核）；关闭窗口后程序留在菜单栏，退出界面不会停止后台服务。「设置 → 通用」可以安装命令行工具 `lemuni-drive`（指向包内内核）。

### Docker

```sh
cd docker
mkdir -p data && sudo chown 10001:10001 data
# 公网服务器：Caddy 自动 HTTPS（先在 .env 里写 LEMUNI_DOMAIN=drive.example.com）
docker compose -f docker-compose.caddy.yml up -d
# 局域网 NAS：明文 HTTP，只接受私有网段来源
docker compose up -d
docker compose logs lemuni-drive | grep 初始化令牌
```

镜像 `ghcr.io/lemonitcn/lemuni-drive`：非 root 运行、数据全部在 `/data`。在容器里进交互式菜单：`docker exec -it lemuni-drive lemuni-drive`。

### 从源码构建

需要 Go（版本见 `lemuni-drive-core/go.mod`）与 Node.js 22。

```sh
scripts/build.sh                      # 构建前端并编译本机版本 → dist/lemuni-drive
scripts/build.sh --package all        # 全部平台的发布包与 SHA256SUMS → dist/
scripts/smoke.sh dist/lemuni-drive    # 冒烟测试
```

macOS 客户端需要 Xcode 26（Swift 6.2）与 Go，输出 `dist/macos/LemuniDrive.app` 与 `dist/LemuniDrive-<版本>-macos-universal.dmg`：

```sh
pip install dmgbuild                  # 可选：DMG 窗口背景与图标布局；没有时 DMG 只含程序与「应用程序」快捷方式
scripts/build-macos.sh                # 临时签名，本机开发用
scripts/build-macos.sh --selftest     # 另外离屏渲染全部页面（中英文、深浅色）→ dist/macos/selftest/
scripts/build-macos.sh --sign "LemuniDrive Code Signing" --keychain <临时钥匙串>   # 与发布相同的签名
```

## 快速开始

```sh
lemuni-drive                          # 在终端里直接运行：交互式菜单（上下键选择，Esc 返回）

lemuni-drive daemon --detach          # 后台启动守护进程（菜单和其他命令会自动询问是否启动）
lemuni-drive service install          # 开机自启（当前用户级；服务器用 --system）

lemuni-drive storage add              # 按驱动表单添加存储；网盘扫码登录会在终端里画二维码
lemuni-drive storage list
lemuni-drive ls /                     # 根目录下是全部存储与远程服务器
lemuni-drive put ./report.pdf /我的OSS/docs/
lemuni-drive cp /百度网盘/照片 /我的OSS/备份/照片        # 跨存储复制（目录自动成为传输任务，显示进度）
lemuni-drive mount /我的OSS ~/LemuniDrive/oss          # 挂载到本机
lemuni-drive job add                  # 定时任务：复制 / 同步 / 备份 / 上传
lemuni-drive status
```

本机目录（`local` 驱动）只能添加白名单里的目录：`lemuni-drive settings set 'local_allowed_roots=["/data","/srv/share"]'`。

所有查询类命令都支持 `--json`；退出码 0 成功、1 一般错误、2 参数错误、3 守护进程未运行、4 权限不足、5 未找到。

## Web 端

默认关闭，只有本机能打开：

```sh
lemuni-drive server on                # 首次打开在终端里完成初始化：创建管理员、绑定两步验证、显示恢复码
lemuni-drive server status
lemuni-drive server off               # 立即停止监听并断开全部连接
```

程序本身只说 HTTP，默认只监听 `127.0.0.1:7800`，HTTPS 交给反向代理。监听非回环地址时必须配置 `trusted_proxies`（前面有反向代理）或显式打开 `allow_plain_http`，否则拒绝打开 Web 端。

**Caddy**（自动申请证书，完整示例见 [docker/Caddyfile](docker/Caddyfile)）：

```caddyfile
drive.example.com {
	request_body {
		max_size 0
	}
	reverse_proxy 127.0.0.1:7800 {
		flush_interval -1
	}
}
```

**Nginx**：见 [docker/nginx.conf.example](docker/nginx.conf.example)（关闭请求与响应缓冲、放开上传大小、长超时）。

再设置对外地址：`lemuni-drive server on --public-url https://drive.example.com`（反向代理在别的机器 / 容器时加 `--trusted-proxies 10.0.0.5`）。

安全要点：所有账号强制两步验证；登录按 IP 限速并按账号锁定；Cookie 会话带 CSRF 校验与 Origin 检查；Host 头校验防 DNS 重绑定；严格 CSP；存储凭据用主密钥字段级加密，接口永不返回明文；出站请求拒绝云元数据地址，普通用户添加的存储不能访问内网；全部操作写审计。详见 [docs/spec.md §12](docs/spec.md)。

## MCP（让 AI 管理你的存储）

### 本机（stdio）

AI 客户端把 `lemuni-drive mcp` 当作 stdio MCP 服务器启动，经本机控制通道连守护进程，权限为设置里的「本机默认 AI 权限」（默认：全部存储读 / 写 / 删，本机文件读写限定在主目录，不含管理与永久删除）。

```sh
# Claude Code
claude mcp add lemuni-drive -- lemuni-drive mcp
# 用指定令牌的权限（令牌放环境变量，不出现在进程参数里）
claude mcp add lemuni-drive -e LEMUNI_MCP_TOKEN=lmd_xxx -- lemuni-drive mcp
```

Cursor / Claude Desktop（`~/.cursor/mcp.json`、`claude_desktop_config.json`）：

```json
{ "mcpServers": { "lemuni-drive": { "command": "lemuni-drive", "args": ["mcp"] } } }
```

Codex（`~/.codex/config.toml`）：

```toml
[mcp_servers.lemuni-drive]
command = "lemuni-drive"
args = ["mcp"]
```

### 远程（HTTP）

Web 端打开后，`/mcp` 提供 Streamable HTTP，用 MCP 令牌鉴权。令牌在 Web 界面「我的 → MCP 令牌」、菜单或 `lemuni-drive token create` 创建，可精确限定存储路径与权限（read / write / delete / manage）、本机路径、是否允许管理与永久删除、有效期；只显示一次。

```sh
claude mcp add --transport http lemuni-drive https://drive.example.com/mcp \
  --header "Authorization: Bearer lmd_xxx"
```

`lemuni-drive token create` 与 Web 界面会直接生成 Claude Code、Cursor、Codex、VS Code 等客户端的配置片段。

只支持 OAuth 的客户端（或者不想手动粘贴令牌）可以只填地址：客户端会自动发现授权服务器、打开浏览器，在 LemuniDrive 的授权页用账号登录（含两步验证）后勾选授权范围（与 MCP 令牌相同）。授权在「我的 → MCP 令牌」里标为 OAuth，可随时吊销。

```sh
claude mcp add --transport http lemuni-drive https://drive.example.com/mcp
```

工具覆盖存储管理与扫码登录、文件读写编辑追加、搜索、直链与分享、本机文件桥（`upload_from_host` / `download_to_host` / `upload_from_url`）、跨存储传输任务、回收站、定时任务、挂载、审计，例如：

- 「把 `~/project/dist/app.zip` 上传到 `/我的OSS/releases/1.2.0/`，返回 15 分钟的下载链接」
- 「每天 02:00 把 `/var/log/app/*.log` 上传到 `/百度网盘/备份/日志/`」（需要令牌有 manage 权限）

## 许可证

MIT。不包含任何 AGPL / GPL 代码（OpenList / alist 等只作为接口行为参考）。
