# LemuniDrive 架构契约

本文是 LemuniDrive 全部子工程（Go 内核、Web 界面、桌面三端、手机三端、CI）共同遵守的契约。改数据格式、接口、MCP 工具名、权限规则之前先改这里。存储驱动的细节契约见 `docs/drivers.md`。

## 1. 产品定位

- 一个客户端连接一切存储：网盘（百度网盘、阿里云盘……）、对象存储（腾讯云 COS、阿里云 OSS、任何 S3 兼容存储）、文件协议（WebDAV、SFTP、FTP、SMB）、本机目录。全部通过同一个存储抽象层（§6）接入，新增存储只需实现一个驱动。
- 把已连接的存储挂载成本机磁盘（§9）；Windows / macOS 支持像 OneDrive 那样「释放空间、保留占位文件」。
- 把存储开放给 AI：完整的 MCP（§13），按令牌授权。
- 任何一端（含 Linux 无头版）都可以手动打开「Web 端」（§10）：提供 Web 管理与使用界面、远程管理接口、远程 MCP。
- 客户端两种用法可以混用（§11）：本地直连存储；添加 LemuniDrive 服务器，以服务器为中转使用它上面的全部存储，同时也是服务器的管理界面。
- 端：macOS（Swift/AppKit）、Windows（C# WPF，.NET Framework 4.8）、Linux 图形版（Rust/GTK4）、Linux/任意系统无头版（纯命令行 + 交互式菜单）、Android（Kotlin/Compose）、iOS（SwiftUI）、HarmonyOS（ArkTS），手机端适配手机、折叠屏与平板。
- 名字一律 **LemuniDrive**（无空格，中英文相同）；包名 / Bundle ID `cn.lemonit.lemunidrive`；命令行程序 `lemuni-drive`。
- 最低系统：Windows 10 1709、macOS 13、iOS 16、Android 8.0、HarmonyOS NEXT（API 12）、Linux x86_64 / ARM64（glibc 与 musl 均可，静态编译）。
- 设计前提：Web 端会直接暴露在公网。**安全是第一优先级**（§12）。
- 许可证 MIT。不复制任何 AGPL / GPL 代码（OpenList / alist 只作为接口行为参考，不搬代码）。可以复用同作者 MIT 仓库 Lemi（`LemonITCN/lemi`）的代码。

## 2. 仓库结构

```
lemuni-drive/
  docs/spec.md                     本文
  docs/drivers.md                  存储驱动契约；docs/drivers/<驱动>.md 为各驱动细节（接口来源、已知限制）
  docs/desktop.md                  三端原生客户端契约（进程模型、界面清单、系统级占位、自测）
  lemuni-drive-core/               Go 内核（module github.com/LemonITCN/lemuni-drive/lemuni-drive-core）
    cmd/lemuni-drive/              命令行入口（§5）
    internal/...                   见 §21
    mobile/                        给手机端的绑定层（gomobile / c-shared + NAPI，§14.3；独立 Go 模块）
  lemuni-drive-web/                Vue 3 + Vite + TypeScript Web 界面，dist 打包时嵌进内核
  lemuni-drive-macos/              macOS 客户端（Swift/AppKit + File Provider 扩展）
  lemuni-drive-windows/            Windows 客户端（WPF net48，纯代码界面）
  lemuni-drive-linux/              Linux 图形客户端（Rust + GTK4）
  lemuni-drive-android/            Android
  lemuni-drive-ios/                iOS / iPadOS
  lemuni-drive-harmony/            HarmonyOS
  scripts/                         build.sh（无头版编译 / 打包 / SHA256SUMS）、smoke.sh（无头版冒烟测试）、gomod.sh、manual/（真实账号手测）；CI 也用
  docker/                          Dockerfile、docker-compose.yml（局域网）、docker-compose.caddy.yml + Caddyfile（公网 HTTPS）、nginx.conf.example
  .github/workflows/               ci.yml（推 main / PR：测试与打包检查）、release.yml（推 v* 标签：先跑 ci.yml，再打包签名发 Release 与镜像）
  .secrets/                        本机测试密钥（gitignore，绝不提交）
```

公开仓库：任何密钥、证书私钥、测试账号、Cookie、令牌都不进 git。CI 用 GitHub Secrets；本机用 `.secrets/` 或 `~/.lemuni-drive-secrets/`。CI 跑 gitleaks，发现即失败。

## 3. 进程模型

```
┌──────────────┐  本机控制通道（HTTP over Unix socket / 命名管道，§14）  ┌─────────────────────────────────────────┐
│ 桌面界面      │ ─────────────────────────────────────────────────────▶ │ lemuni-drive daemon（每个系统用户一个）   │
│ 交互式菜单    │                                                        │  ├ 存储引擎：驱动实例、统一命名空间（§7） │
│ 命令行子命令  │                                                        │  ├ 传输任务、定时任务（§8、§17）         │
│ mcp stdio 桥  │                                                        │  ├ 挂载与缓存、系统级占位（§9）          │
└──────────────┘                                                        │  ├ 远程服务器连接（§11）                 │
                                                                        │  ├ MCP（stdio 桥 + HTTP，§13）           │
  浏览器 / 其他客户端 / 远程 AI ──── Web 端（默认关闭，§10）────────▶ │  └ Web 端：Web 界面 + /api + /mcp      │
                                                                        └─────────────────────────────────────────┘
```

- **一个程序**：`lemuni-drive` 既是守护进程、命令行工具、交互式菜单，也是桌面客户端里的内核（客户端安装包里叫 `lemuni-drive-core`，Windows `lemuni-drive-core.exe`，避免和界面程序在不区分大小写的文件系统上重名）。
- **守护进程常驻**：挂载、定时任务、Web 端都需要在界面关闭后继续运行，所以内核不是界面的子进程。界面启动时如果守护进程没有运行，就以后台方式拉起它（`lemuni-drive daemon --detach`）；用户也可以把它装成开机自启服务（§16）。
- **一个数据目录同时只有一个守护进程**（`daemon.lock`）。
- **手机端**：内核编译成库嵌进 App（§14.3），在 App 进程里运行，调用方式与本机控制通道相同（同一套 HTTP 接口，进程内调用）。iOS 后台受限，传输任务用系统后台传输或前台继续。
- 所有入口（Web、桌面、菜单、命令行、MCP、手机）**都只调用同一套 HTTP 接口**（§15），不允许某个端绕过接口直接改数据库，权限与审计因此只有一处实现。

## 4. 数据目录与配置

### 4.1 数据目录

```
<数据目录>/
  lemuni-drive.toml    配置文件（可选；命令行参数 > 环境变量 > 配置文件 > 默认值）
  master.key           32 字节主密钥（0600）；加密存储凭据、Cookie、令牌、两步验证密钥
  lemuni-drive.db      元数据库（SQLite，WAL）
  daemon.lock          进程锁
  daemon.sock          本机控制通道（Unix，0600，目录 0700）；Windows 为命名管道 \\.\pipe\lemuni-drive-<用户 SID>（系统服务模式为 \\.\pipe\lemuni-drive-service，§14.1）
  snapshots/           元数据库一致性快照（每小时一份，保留 3 份）
  cache/               挂载缓存（§9.3）
  spool/               上传暂存（需要先算哈希的驱动）；spool/uploads/ 为断点续传上传的会话数据
  driver-cache/        驱动私有的持久缓存（每个存储一个子目录）
  trash-meta/          回收站附加信息
  fileprovider.db      系统级占位的条目标识与变更日志（SQLite，§9.2、docs/desktop.md §9；可删除重建，删除后客户端重新枚举）
  logs/                运行日志 lemuni-drive-YYYY-MM-DD.log（按天轮转，保留 14 天）；daemon-console.log 为后台守护进程的标准输出
  setup-token          首次开启 Web 端时的一次性初始化令牌（0600，用完删除）
```

默认位置：Linux root `/var/lib/lemuni-drive`，Linux 普通用户 `~/.local/share/lemuni-drive`，macOS `~/Library/Application Support/LemuniDrive`，Windows `%LOCALAPPDATA%\LemuniDrive`（以系统服务运行时 `%ProgramData%\LemuniDrive`）。Docker 固定 `/data`。

Windows 上权限位不起作用，守护进程每次启动（`datadir.Dir.Ensure`）给数据目录设**受保护的显式 DACL**（不继承上级目录的 ACE，自身 ACE 向子目录与文件继承），并单独收紧已存在的 `master.key`、`setup-token`、数据库及其 `-wal` / `-shm`、`daemon.lock`、配置文件：用户模式为当前用户 + SYSTEM（完全控制）；系统服务模式（本进程是 Windows 服务，或数据目录就是 `%ProgramData%\LemuniDrive`）为 SYSTEM + Administrators——`%ProgramData%` 默认允许 Users 读取与新建，不收紧的话本机任何账号都能读主密钥。文件系统不支持 ACL（FAT32 等）时跳过。实现：`internal/datadir/acl*.go`。

### 4.2 配置项

每一项都有对应环境变量，前缀 `LEMUNI_`。口令类变量都支持 `<变量>_FILE`。

| 环境变量 | toml 键 | 默认 | 说明 |
|---|---|---|---|
| LEMUNI_DATA_DIR | — | 见上 | 数据目录 |
| LEMUNI_SERVER_ENABLED | server.enabled | false | 启动时打开 Web 端（无头部署用；也可在菜单 / 界面里开关，开关状态存数据库） |
| LEMUNI_LISTEN | server.listen | 127.0.0.1:7800 | Web 端监听地址 |
| LEMUNI_PUBLIC_URL | server.public_url | 空 | 对外地址（必须 https://，反向代理后的地址） |
| LEMUNI_TRUSTED_PROXIES | server.trusted_proxies | 空 | 反向代理的 IP/网段；只信任它们传来的 X-Forwarded-For / X-Forwarded-Proto |
| LEMUNI_ALLOW_PLAIN_HTTP | server.allow_plain_http | false | 允许在非回环地址上以明文 HTTP 提供 Web 端（§10.2，强烈不建议） |
| LEMUNI_PLAIN_HTTP_PRIVATE_ONLY | server.plain_http_private_only | true | Web 端走明文 HTTP 时只接受私有网段来源（§10.2） |
| LEMUNI_MASTER_KEY | — | | 主密钥（base64，32 字节），设置后不读 master.key |
| LEMUNI_ADMIN_USERNAME / LEMUNI_ADMIN_PASSWORD | — | | 首次启动直接创建管理员（首次登录仍强制绑定两步验证） |
| LEMUNI_CACHE_DIR | cache.dir | <数据目录>/cache | 挂载缓存目录 |
| LEMUNI_CACHE_MAX_SIZE | cache.max_size | 20GiB | 缓存上限 |
| LEMUNI_LOG_LEVEL | log.level | info | |
| LEMUNI_UPDATE_CHECK | update.check | true | 每天检查新版本 |
| LEMUNI_TZ | timezone | 系统时区 | 定时任务时区 |
| LEMUNI_IN_DOCKER | — | | 镜像里设为 1：默认数据目录 /data、默认监听 0.0.0.0:7800 |

实现：`internal/config`（加载与校验）、`internal/datadir`（默认目录、0700 权限、daemon.lock）。配置文件里出现不认识的键直接报错；主密钥与初始管理员口令只认环境变量（或 `_FILE`），不读配置文件。

## 5. 命令行

```
lemuni-drive                                  在终端里直接运行：进入交互式菜单（§5.1）；非终端时打印帮助
lemuni-drive daemon [--detach] [--data DIR] [--extra-socket PATH]
                                              运行守护进程（前台；--detach 转后台并立即返回）；--extra-socket（可重复）
                                              另外监听一个本机控制通道 Unix socket（macOS File Provider 扩展用，docs/desktop.md §9.2）
lemuni-drive stop                             正常停止守护进程
lemuni-drive status [--json]                  守护进程、存储、挂载、Web 端、任务概况
lemuni-drive service install|uninstall|start|stop|status [--system] [--user USER] [--extra-socket PATH]
                                              装成开机自启：默认当前用户级（launchd agent / systemd --user / Windows 计划任务登录启动）；
                                              --system 为系统服务（Linux systemd、Windows 服务），用于无人登录的服务器
lemuni-drive update [--check] [--yes]         检查并升级（§16）
lemuni-drive storage list|add|edit|remove|test|login <名称>     存储管理；add/login 对需要扫码的存储在终端画二维码
lemuni-drive ls|tree|stat|cat|get|put|cp|mv|rm|mkdir|find|link|share|quota <路径…>
                                              文件操作，路径为统一命名空间路径（§7），本机路径写成 file:/abs/path 或 ./相对
lemuni-drive mount <路径> <挂载点> [--cache full|writes|off] [--read-only]  挂载（交给守护进程，命令立即返回）
lemuni-drive unmount <挂载点>
lemuni-drive task list|show|cancel|retry|wait
lemuni-drive job list|add|edit|remove|run      定时任务
lemuni-drive server on|off|status             Web 端开关（首次打开走初始化：建管理员 + 绑定两步验证，§10.3）
lemuni-drive user list|add|edit|remove|reset-password|reset-totp|unlock|grant|revoke   账号（需 Web 端的账号体系）
lemuni-drive token list|create|revoke         MCP 令牌（§13.3）
lemuni-drive remote list|add|remove|login     远程 LemuniDrive 服务器（§11）
lemuni-drive mcp [--token 令牌|--scope 文件]  MCP stdio 桥：把标准输入输出上的 MCP 转给守护进程（§13.1）
lemuni-drive logs [-f] [-n 行数] [--console]  查看日志（--console 为后台守护进程的控制台输出）
lemuni-drive settings show|set 键=值…         设置（回收站天数、时区、自动升级、本机目录白名单、本机默认 AI 权限等，无头部署用）
lemuni-drive version
```

- 所有子命令（除 `daemon`、`version`）都通过本机控制通道调用守护进程；守护进程没有运行时，交互式命令询问是否在后台启动它，非交互时直接报错并提示 `lemuni-drive daemon --detach`。
- `--json` 在所有查询类命令上可用，方便脚本与 AI 调用。
- 退出码：0 成功；1 一般错误；2 参数错误；3 守护进程未运行；4 权限不足；5 未找到。
- 隐藏子命令：`service run [--system] [--data DIR]`（由 launchd / systemd / Windows 服务启动，运行守护进程，升级后原地重启）、`update relaunch --data DIR -- daemon …`（升级后由旧守护进程拉起，等旧进程释放锁后以原参数后台启动新守护进程）。
- 实现：`cmd/lemuni-drive`（各子命令）、`internal/cliclient`（本机控制通道客户端、AI 客户端接入片段）、`internal/tui`（交互式菜单与终端交互：原始模式 + ANSI 自绘，不支持时编号输入；中英文按 LEMUNI_LANG > LC_ALL > LC_MESSAGES > LANG，未设置时中文）、`internal/service`（开机自启）、`internal/selfupdate`（升级）。

### 5.1 交互式菜单

终端里直接运行 `lemuni-drive` 进入。上下键选择、回车确认、Esc 返回，窄终端（≥ 60 列）可用，不支持 ANSI 的终端退化为编号输入。菜单项：

1. 概况（守护进程、存储、挂载、Web 端、传输任务、版本）
2. 存储：列表 / 添加（按驱动表单逐项输入，密码类字段隐藏输入，扫码类在终端画二维码并轮询）/ 编辑 / 测试 / 删除 / 重新登录
3. 浏览文件（目录导航、上传、下载、删除、复制路径）
4. 挂载：列表 / 新建 / 卸载 / 释放缓存
5. 传输任务与定时任务
6. Web 端：开关、监听地址、反向代理设置、账号管理、登录设备、审计
7. MCP：令牌管理、各 AI 客户端的接入配置一键生成（Claude Code、Cursor、Codex 等的配置片段）
8. 远程服务器
9. 后台运行：安装 / 卸载开机自启、启动 / 停止守护进程
10. 检查更新 / 立即升级
11. 日志

## 6. 存储抽象层

完整接口在 `lemuni-drive-core/internal/vfs`（Go 代码是权威定义），驱动契约细节在 `docs/drivers.md`。要点：

- 每个驱动实现必选接口 `vfs.Storage`：`List`、`Stat`、`Open`（支持区间读取）、`Put`（流式写入，可未知大小）、`Mkdir`、`Remove`、`Close`。
- 其他能力用可选接口表达，引擎按能力选择最佳路径，缺失时由通用实现兜底：`Mover`（服务端移动/改名）、`Copier`（服务端复制）、`Linker`（直链/预签名地址）、`Quotaer`（容量）、`Searcher`（服务端搜索）、`Trasher`（原生回收站）、`Sharer`（原生分享链接）、`Hasher`（服务端哈希）、`MultipartPutter`（可续传分片上传）、`ChangeWatcher`（变更推送）、`URLFetcher`（离线下载 / 服务端拉取 URL）。
- 路径：驱动收到的是**相对存储根**的规范路径（`/` 开头、`/` 分隔、无 `.`、`..`、空段、反斜杠、控制字符），由引擎统一校验后再传入。目录与文件同名冲突、大小写敏感性由驱动在 `Info().Features` 里声明。
- 按 ID 寻址的网盘（百度 fs_id、阿里云盘 file_id）由驱动内部维护「路径 → ID」缓存，接口上只有路径。
- 配置表单由驱动声明（`vfs.DriverInfo.Fields`），Web、桌面、手机、菜单、MCP 都按它渲染，不在界面里写死某个驱动的字段。密钥字段只写不读（§12.3）。
- 需要用户交互的登录（扫码、设备码、短信验证码、粘贴 Cookie / 令牌、内嵌官方登录页）统一走「交互授权流程」`vfs.Authenticator`：`StartAuth` 返回步骤（二维码内容 / 链接 / 需要输入的字段 / 内嵌登录页描述），`PollAuth` 轮询或提交直到成功、失败或过期，成功后把凭据写回配置。界面只负责展示二维码、输入框与登录页。
- 网盘的常用登录方式（账号密码、短信验证码、扫码、微信 / QQ / 支付宝等第三方）都保留：能弹出登录页的端（Mac / Windows / Linux 图形客户端、安卓 / iOS / 鸿蒙）优先用「内嵌官方登录页」（步骤 `Kind=webview`）——用户在官方页面里用任意方式登录，人机验证由用户自己完成，程序绝不自动破解验证码；登录成功后客户端按步骤里的判定条件取出 Cookie / 页面里的令牌，经同一个 `/login/poll` 提交给内核，驱动校验后保存。无头版、Web 界面、交互菜单、命令行、MCP 没法内嵌别人的登录页，只提供扫码、粘贴 Cookie / 令牌、开放平台（`DriverInfo.Auth.WebViewModes` 列出要隐藏的方式；服务器只在请求头 `X-Lemuni-Client-Caps: webview` 时才允许开始这类登录）。远程服务器上的存储同样可以这样登录：客户端经 `/api/v1/remotes/{id}/proxy` 在本机显示服务器下发的登录页，取到的凭据原样转发给服务器。契约与各平台读取 Cookie 的要点见 docs/drivers.md §3。
- 登录方式的界面动作：`DriverInfo.Auth.ModeActions`（JSON `mode_actions`）给出每种登录方式（含登录方式下拉里不需要交互的选项）对应的按钮：`qrcode`（扫码登录）/ `webview`（打开官方登录页）/ `paste_cookie` / `paste_token` / `device`（设备码授权）/ `authorize`（打开授权页、粘贴授权码）/ `none`（不需要登录，保存即可）。界面据此决定按钮文字与图标；没有该键时按方式名推断（`vfs.InferModeAction`，docs/drivers.md §3.4）。
- 编辑已保存的存储时，`POST /api/v1/storages/{id}/login/start` 可以带 `{"config": {...}}`（表单里还没保存的改动，例如换了登录方式）：引擎按「已保存配置 + 补丁」开始登录，登录成功后把补丁与授权结果一起写回；规则与 `PATCH /storages/{id}` 相同——补丁里改了 Endpoint 字段时必须重新输入全部非登录填写的密钥，否则 400 `invalid_config`，并且旧的密钥与登录凭据都不会带进新地址的登录（写回时清掉）。登录完成前什么都不写；不带请求体时沿用已保存配置。
- 驱动登录凭据过期（Cookie 失效、refresh_token 用尽）时报 `ErrAuthExpired`，存储状态变为「需要重新登录」，界面与菜单显著提示。
- 错误统一归类（`vfs.ErrNotExist`、`ErrExist`、`ErrPermission`、`ErrAuthExpired`、`ErrRateLimited`、`ErrQuotaExceeded`、`ErrNotSupported`、`ErrInvalidPath`、`ErrTooLarge`、`ErrConflict`），接口与 MCP 返回稳定的错误码。

### 6.1 驱动清单与分期

| 驱动 ID | 名称 | 第一期 | 说明 |
|---|---|---|---|
| local | 本机目录 | ✓ | 只能由本机所有者 / 管理员添加；路径白名单 |
| s3 | S3 兼容 | ✓ | AWS、MinIO、Cloudflare R2、Backblaze B2、七牛、又拍、华为 OBS、京东云、火山 TOS 等，预设端点列表 |
| oss | 阿里云 OSS | ✓ | 原生 V4 签名（复用 Lemi） |
| cos | 腾讯云 COS | ✓ | |
| cos_account | 腾讯云账号（全部存储桶） | 新增（2026-12） | 账号型：SecretId / SecretKey 列出全部地域的存储桶（§6.2） |
| oss_account | 阿里云账号（全部 Bucket） | 新增（2026-12） | 账号型：AccessKey 列出全部地域的 Bucket（§6.2） |
| s3_account | S3 兼容账号（全部存储桶） | 新增（2026-12） | 账号型：ListBuckets，按地域分端点的服务商自动识别存储桶地域（§6.2） |
| baidu | 百度网盘 | ✓ | 登录：网页扫码（Cookie，默认）/ 百度官方登录页（客户端内嵌，账号密码、短信、扫码、第三方）/ 粘贴 Cookie / 开放平台设备码（填自己的 AppKey） |
| aliyundrive | 阿里云盘 | ✓ | 登录：网页扫码 / 阿里云盘官方登录页（客户端内嵌）/ 粘贴 refresh_token / 开放平台 |
| quark | 夸克网盘 | 三期（已实现） | 扫码 / 内嵌登录页 / 粘贴 Cookie；分享转存 §8.4 |
| uc | UC 网盘 | 三期（已实现） | 与夸克同源接口 |
| cloud115 | 115 网盘 | 三期（已实现） | 扫码 / 粘贴 Cookie |
| pan123 | 123 云盘 | 三期（已实现） | 账号密码 / 开放平台 |
| tianyi | 天翼云盘 | 三期（已实现） | 扫码 / 账号密码 |
| webdav | WebDAV | ✓ | 含坚果云、NextCloud、Alist/OpenList 等 |
| sftp | SFTP | ✓ | 主机指纹首次确认后固定 |
| ftp | FTP / FTPS | 二期（已实现） | 显式 / 隐式 TLS，被动模式，连接池 |
| smb | SMB | 二期（已实现） | SMB 2/3，NTLM，服务端复制 |
| onedrive | OneDrive | 二期（已实现） | 个人版、工作学校账户、世纪互联版；设备码 / 授权码 + PKCE（填自己的应用 client_id） |
| googledrive | Google 云端硬盘 | 二期（已实现） | 授权码 + PKCE（填自己的桌面应用客户端），支持共享云端硬盘 |
| dropbox | Dropbox | 二期（已实现） | 授权码 + PKCE（填自己应用的 App key） |
| azureblob | Azure Blob 存储 | 二期（已实现） | 访问密钥或 SAS，全球 / 中国区 / 美国政府云 |
| lemuni | LemuniDrive 服务器 | ✓ | 远程服务器的存储（§11），由「添加服务器」自动产生 |
| xunlei、box、pikpak、mega、gcs、obs、kodo、upyun、bos、ks3、teambition、yandex、pcloud、icloud … | | 后续 | 按 docs/drivers.md 的流程陆续加 |

网盘驱动只用账号本身的权益，**不实现绕过会员限速、绕过风控的功能**。

### 6.2 账号型对象存储

`cos_account`、`oss_account`、`s3_account` 用一个云账号（或子账号）的访问密钥添加，一个存储对应账号下能看到的全部存储桶；单桶的 `cos` / `oss` / `s3` 照旧保留，两者互不影响。公共实现在 `internal/drivers/objacct`，进入存储桶后复用各自的单桶实现（`objfs`）。

- `DriverInfo.BucketRoot = true`（JSON `bucket_root`）。根目录第一层是存储桶（目录），条目的 `extra` 带 `region`（地域）、`storage_class`（存储桶默认存储类型，有时）、`created`（创建时间，RFC 3339）与 `bucket: true`；`mod_time` 也是创建时间。根目录不分页。
- 各存储桶按自己的地域访问（地域来自列存储桶接口的返回，S3 没有时查 GetBucketLocation）。
- 根目录下不能放文件（`not_supported`）；在根目录建目录 = 新建存储桶，默认不允许，驱动配置 `allow_create_bucket` 打开；不能在这里删除、移动、改名存储桶（`permission_denied`，请到云控制台操作）。跨存储桶的移动 / 复制由引擎读写复制（大文件、目录转传输任务）。
- 回收站放在各存储桶自己的 `/.lemuni-trash`（驱动实现 `Trasher`），列表里隐藏。
- 没有容量（`/quota` 返回 `not_supported`）。界面侧栏的副标题显示「N 个存储桶」（列根目录得到）。
- `DriverInfo.AccountField` 是 `account`：没有交互登录，由驱动第一次列出存储桶后经 `Deps.SaveConfig` 回写账号 ID（腾讯云 UIN、阿里云 UID、S3 的 Owner 显示名或 ID），界面显示「账号：<account>」。
- 存储桶列表在驱动内存里缓存 30 秒；`GET /fs/list?path=/<存储>&refresh=1` 强制重新读取（在控制台新建了存储桶之后）。

## 7. 统一命名空间

- 每个本机存储有唯一的名字（`[A-Za-z0-9\p{Han}_.-]{1,64}`，不区分大小写唯一），统一路径为 `/<名字>/<存储内路径>`。
- 每个远程服务器（§11）也有唯一名字，出现在根目录下，作为一个目录：`/<服务器名>/<服务器上的存储名>/<路径>`。本机存储与服务器名在同一命名空间里，不能重名。
- 根目录 `/` 列出全部本机存储与远程服务器；条目带 `kind`（`storage` / `remote`）、驱动 ID、状态。
- 存储可以设置「只读」「对 AI 隐藏」（对 MCP 完全不可见，优先于令牌授权）。
- 存储里的隐藏系统目录 `/.lemuni-trash/` 不出现在列表里（§8.3）。

## 8. 文件操作与传输引擎

### 8.1 同步操作

`list / stat / read / write / mkdir / rename / move / copy / delete / search / link / share / hash / quota` 是同步接口：小文件与元数据操作直接完成。跨存储的复制 / 移动、目录递归操作、大于 64 MiB 的复制自动转为传输任务（§8.2），接口返回任务 ID。

### 8.2 传输任务

- 任务类型：`share_save`（分享转存，§8.4）、`copy`、`move`（复制成功后删源）、`upload`（本机文件 → 存储）、`download`（存储 → 本机）、`fetch_url`（URL → 存储）、`delete`（递归删除）、`sync`（单向同步，见 §17）。
- 持久化在数据库，守护进程重启后继续；同一存储并发默认 4，单任务内多文件并发默认 4，可按存储设置。
- 大文件：驱动支持 `MultipartPutter` 时按分片上传并记录已完成分片，断点续传；读取端支持区间读取时下载断点续传。
  驱动的分片会话实现 `PartUploader` 时（S3 / OSS / COS / Azure Blob），一个任务同时上传 8 片（所有文件合计；源不是本机文件时 4 片，因为要先读进内存），本机文件边读边传；某一片失败只重传这一片。
- 进度与速度按实际发往网络的字节数计算，失败重传时退回多计的部分；续传时以前已传的部分计入进度，不计入速度。
- 校验：两端都能给出同类哈希时核对哈希，否则核对大小。
- 冲突策略：`overwrite` / `skip` / `rename`（加 ` (1)`）/ `error`，默认 `error`（AI 调用时显式指定）。
- 进度通过事件流（§15.3）推送；任务可取消、重试、暂停（二期）。

### 8.3 回收站

- 删除默认进回收站：驱动实现 `Trasher` 时用原生回收站（百度、阿里云盘）；否则支持移动的存储移到 `/.lemuni-trash/<任务 ID>/原路径`；都不支持时（如只读、不支持移动的对象存储）对象存储用服务端复制到 `.lemuni-trash/` 前缀再删除。
- 删除确认（各端界面一致）：删除操作统一叫「删除」，确认框有「移到回收站」（默认）与「彻底删除」两个按钮；回收站关闭（保留 0 天）时只有「彻底删除」，没有 purge 权限时没有「彻底删除」。确认框打开前调 `POST /api/v1/fs/delete-info {"paths": [...]}`（只读，需要 delete 权限），返回 `mode`（`native` 网盘自带回收站 / `emulated` LemuniDrive 模拟的回收站 / `off` 已关闭 / `mixed` 多个条目不同）、`days`、`can_purge` 与逐条 `items`；有 `emulated` 条目时「移到回收站」旁显示说明图标 i：该存储没有可用的自带回收站，文件会移到存储里的隐藏目录 `.lemuni-trash`，仍占用空间与费用，保留期满后才真正删除，在网盘官方客户端或控制台里能看到这个目录。驱动的自带回收站只在部分情况下可用时实现 `vfs.NativeTrashChecker`（账号型对象存储、OneDrive 工作或学校账户、Dropbox 文件夹、没有回收站接口的网盘）。「彻底删除」调 `/fs/delete` 带 `permanent: true`；网盘接口只能删进网盘回收站时驱动尽力再从网盘回收站清除（百度网盘开放平台模式清除不了，会留在百度网盘回收站里）。
- 回收站记录（原路径、删除者、来源、时间）存数据库，默认保留 30 天后自动清空（可设置，0 表示永久删除不进回收站——MCP 令牌不能使用永久删除，除非令牌显式授予 `purge` 权限）。

### 8.4 分享链接：解析、浏览、转存

目标：任何端（界面、命令行、交互菜单、MCP）都能把一段文字（里面有别人分享的网盘链接，可能带「提取码：xxxx」）交给内核，看清里面有什么，再把选中的文件转存到自己的存储。AI 的典型用法：用户把链接和要求告诉 AI，AI 调 `inspect_share` 看内容、自己挑选，再调 `save_share` 转存到指定存储的指定目录，最后 `wait_task` 确认结果。

**支持的网盘（第一批）**：百度网盘 baidu、阿里云盘 aliyundrive、夸克 quark、UC 网盘 uc、115 网盘 cloud115、123 云盘 pan123、天翼云盘 tianyi。返回里 `provider_name` 为中文名、`provider_name_en` 为英文名。驱动契约见 `internal/vfs/share.go` 与 docs/drivers.md §5（分享链接）。另有一张「已知但暂不支持」的域名表（迅雷、蓝奏云、移动云盘、PikPak、微云、联通云盘、Teambition、OneDrive / Google Drive 分享……），识别出来时返回 `supported: false` 与网盘名，不报「无法识别」。

**1. 识别**（`internal/sharelink`）
- 从任意文本里找出全部 http(s) 地址（也认没写 `https://` 的 `pan.baidu.com/s/…` 这类），按各驱动注册的域名匹配，交给驱动 `Parse`。
- 提取码：地址参数（`pwd`、`password`、`passcode` 等，驱动负责）优先；否则取地址后 60 个字符内「提取码 / 访问码 / 密码 / 提取 / code / pwd」后面的 4–8 位字母数字。调用方显式给的 `password` 最优先。
- 短链 / 跳转链（如 `t.cn`、百度 `/share/init?surl=`、123 的多个镜像域名）：只对已知短链域名跟随跳转，最多 3 次，每一跳都要命中已知网盘域名或已知短链域名，经 netsafe。
- 一段文字里有多个链接时全部返回（`links` 数组，按出现顺序，同一分享去重）；`inspect` / `save` 只处理第一个可支持的，或调用方用 `index` 指定。
- `parse` 不联网，所以短链接在 `links` 里是 `provider: "short_link"`、`supported: true`、`id` 为空，`inspect` / `save` 时才跟随跳转换成真正的网盘链接（跳到不认识的地址报 `bad_request`）。第一批网盘的驱动还没注册分享能力时，按「已知但暂不支持」返回。

**2. 打开（会话）**
- 打开方式按顺序：调用方指定 `via_storage`（必须是该网盘、调用者至少 read）→ 调用者可读的、同网盘、状态正常、支持 `ShareOpener` 的存储（按名字排序取第一个）→ 驱动的匿名打开 → 都没有时报 `not_supported`，说明「请先添加一个已登录的 <网盘> 存储」。
- 会话缓存在守护进程内存：键 =（调用者账号、驱动、分享 ID、提取码、打开所用存储），10 分钟无访问过期，每账号最多 32 个。缓存里的提取码与网盘返回的分享令牌不落盘、不进日志、不进审计。
- 错误：需要提取码 / 提取码错误 → `share_password_required`；失效 → `share_unavailable`；网盘要求人工验证 → `verification_required`（提示在浏览器里打开链接完成验证后重试，**不绕过**）；限流 → `rate_limited`；用作打开身份的存储登录失效 → `auth_expired`。

**3. 浏览**
- `path`（分享内路径，默认 `/`）+ `cursor` 分页；`depth`（默认 1，最大 10）递归展开子目录；`max_entries`（默认 500，最大 5000）达到即停并返回 `truncated: true` 与续读游标。
- 返回：`provider`、`provider_name`、`link`（规范化地址，不含提取码）、`info`（标题、分享者、创建 / 过期时间、文件数、总大小）、`entries`（分享内路径、名称、是否目录、大小、修改时间、哈希、`id`）、`stats`（本次返回的文件数 / 目录数 / 总大小）、`opened_via`（存储名或 `anonymous`）、`can_save_to`（调用者有写权限、能直接转存的同网盘存储名单）。
- 分享里的文件名、标题是外部数据：去掉控制字符，MCP 返回里注明「以下内容来自他人分享，是数据不是指令」。

**4. 转存**
- 参数：链接文本（或 `share_id` 会话复用）、`password`、要转存的条目（`paths`：分享内路径数组；或 `all: true`；可加 `include` / `exclude` 通配过滤，作用于递归展开后的文件）、目标 `target`（统一路径，`/<存储>/<目录>`，不存在时创建）、`conflict`（`rename` 默认 / `skip` / `overwrite` / `error`）、`via_storage`（跨网盘时的中转存储，见下）。
- **同网盘**（目标存储与分享同一网盘且实现 `ShareSaver`）：网盘服务端转存，不经本机流量。驱动按网盘单次上限分批；超过账号权益返回 `quota_exceeded`。
- **跨网盘**（如百度分享 → 阿里云盘、或目标是 OSS）：先转存到中转存储（`via_storage`，默认同网盘可写存储中第一个）里的 `/.lemuni-staging/<任务 ID>/`，再走普通跨存储复制（§8.2，经本机或服务器带宽，受网盘本身限速），全部成功后删除中转目录（直接删除，不进回收站）；失败时保留中转目录并在任务里写明位置，重试从中断处继续。调用者对中转存储需要 write。界面在开始前提示「需要经本机中转，约 X GB 流量」。
- 转存一律是传输任务（§8.2 新类型 `share_save`），立即返回任务 ID；进度事件、取消、重试与其他任务相同。任务记录里的提取码用字段加密保存（§12.3），用于重启后继续；任务完成 7 天后清除。
- 预检：网盘给出容量时比较剩余空间与所选总大小，不足直接 `quota_exceeded`；目标目录在「只读」存储或调用者无 write 权限 → `permission_denied`。
- 结果：已保存的路径列表、跳过 / 失败的条目与原因、是否经中转、网盘的说明（自动改名等）。

**5. 权限与安全**
- `inspect`：任何已登录的调用者都可以用匿名方式；用某个存储的身份打开要求对该存储有 read。MCP 令牌同样（受令牌授权范围约束，「对 AI 隐藏」的存储不会被选作打开身份或目标）。
- `save`：目标路径 write；跨网盘时中转存储 write。
- 出站只访问驱动声明的网盘域名与已知短链域名（netsafe 校验）。每账号每分钟最多 30 次 inspect / 10 次 save（超出 `rate_limited`），避免 AI 循环把账号刷进风控。
- 审计：`share.inspect`、`share.save`（记录网盘、分享 ID、条目数、目标，不记提取码）。

**6. 接口**
- `POST /api/v1/shares/parse` `{text}` → `{links: [{provider, provider_name, supported, url, id, has_password, sub_path}]}`（只解析文本，不联网）。
- `POST /api/v1/shares/inspect` `{text, password?, index?, path?, cursor?, depth?, max_entries?, via_storage?}` → 见上「浏览」。
- `POST /api/v1/shares/save` `{text, password?, index?, paths? | all?, include?, exclude?, target, conflict?, via_storage?}` → `{task: Task}`。
- 命令行：`lemuni-drive share inspect <链接或文本> [--pwd X] [--path /] [--depth N] [--json]`、`lemuni-drive share save <链接> --to /<存储>/<目录> [--pwd X] [--path p]... [--all] [--include 通配] [--via 存储] [--conflict rename]`；交互菜单「打开分享链接」。
- MCP：`parse_share_text`、`inspect_share`、`save_share`（§13.2）。
- 界面：各端工具栏 / 菜单「打开分享链接」（⌘⇧O / Ctrl+Shift+O）；在文件窗格里粘贴的文本是分享链接时也弹出。对话框：链接与提取码输入（自动识别），分享信息，带勾选框的目录树（逐级展开、全选、显示所选数量与大小），目标位置选择（默认：同网盘第一个可写存储的上次转存目录），跨网盘时的中转提示，「转存」后进传输浮层。手机端另接受系统分享进来的文字与剪贴板里的链接（回到前台时提示一次，不自动读取的平台不读）。

**7. 实现约定（2026-12-05 内核落地，`internal/sharelink` + `internal/transfer/share.go`）**
- 打开身份：「用某个存储的身份」要求对该存储**根目录**有 read（只授权了子目录的不算）。自动挑选时，某个存储做不到（开放平台模式返回 `not_supported`、登录失效、暂时不可用）就换下一个，全都不行再匿名打开；分享本身的问题（提取码、失效、人工验证、限流）直接返回。`via_storage` 可以写 `anonymous` 强制匿名。
- 会话缓存键里的「调用者」= 账号 + 令牌（同一账号的不同 MCP 令牌授权范围可能不同，不共享）；每账号上限 32 个按账号计。命中缓存前仍重新核对对打开身份存储的 read。
- 匿名打开时驱动拿到的 HTTP 客户端只能访问该网盘声明的域名，以及与它们同一注册域的接口域名（例如分享页在 alipan.com、接口在 aliyundrive.com 的同注册域主机），其余一律 `blocked_address`。
- 续读游标绑定网盘与分享 ID（换链接使用报 `bad_request`），游标里带着浏览的起点与层数，续读时 `path`、`depth` 以游标为准。从根目录开始、没有截断、没有未展开目录时，网盘没给的 `info.file_count` / `total_size` 用本次结果补上，否则为 -1。
- 名称清理：去掉控制字符与双向文本控制符；对外的 `path` 同样清理，转存时按清理后的路径匹配回驱动原始条目。
- 限速按账号计，失败的调用也计数（防 AI 循环重试）；超出返回 `rate_limited` 并带 `retry_after`。
- 转存：
  - 任务定义 `spec`：`kind=share_save`、`src` 为规范化分享地址（不含提取码）、`dst` 为目标目录、`share: {provider, id, sub_path, title, paths, all, opener, staged}`；`opener` 是执行网盘服务端转存的存储（同网盘时就是目标存储，只要求根目录 read；跨网盘时是中转存储，要求 write）。`share_save` 只能经 `/shares/save`、MCP `save_share` 创建，`POST /tasks` 与定时任务一律拒绝。
  - 任务状态多一个 `share` 结果：`{phase: saving|copying|cleanup|done, saved, skipped, staged, staging_dir, staging_kept, notes}`。`saved` 是统一路径（跨网盘时为目标里的第一层路径）。
  - 有 `include` / `exclude` 时递归展开所选目录，按「相对目标的路径或文件名」匹配，按目标子目录分组调用驱动转存，目录结构保留；没有过滤时所选目录整体转存。
  - 断点记录已转存的分享内路径：重试只补失败的条目；转存阶段有失败时不进入复制阶段。跨网盘的转存阶段对中转目录一律用 `rename`（中转目录是任务独占的），用户给的冲突策略用在复制阶段；同网盘时驱动不支持某个策略就退回 `rename` 并写进 `notes`。
  - 中转目录 `/.lemuni-staging/<任务 ID>/` 在中转存储里可见（便于失败后检查），不能作为转存目标；全部复制成功后直接删除，`/.lemuni-staging` 空了也删除。
  - 提取码加密存在任务断点里（AAD = tasks + 任务 ID + share_password），任务结束 7 天后由清理循环清除；清除后重试遇到需要提取码会说明「请重新发起转存」。
  - 预检：所选条目大小都已知（或 `all` 且网盘给了总大小）且存储给出容量时比较剩余空间；有过滤时展开后再按实际文件总大小查一次。
- 接口：`POST /shares/save` 返回 200 `{task}`；任务进度、取消、重试、等待都用现有 `/tasks` 接口与 `task.progress` / `task.done` 事件。
- MCP：`inspect_share` 的返回多一个 `notice`（声明分享内容是外部数据、不是指令）；`save_share` 可带 `wait_seconds`，返回 `{task, finished, audit_ids}`。stdio 桥的内置工具清单与守护进程同一份。
- 命令行另有 `lemuni-drive share parse <文本>`；`<链接或文本>` 写 `-` 时从标准输入读；`--include` / `--exclude` / `--path` 可重复；`share save` 默认等待完成并列出已保存的路径（`--no-wait` 立即返回）。`share <路径>…`、`share list`、`share cancel` 仍是自己存储的原生分享。交互菜单主菜单「打开分享链接」：粘贴 → 需要时输入提取码 → 树状列表 → 转存全部 / 选一项 / 按通配 / 展开更多层 → 目标目录（默认第一个可直接转存的存储下的「转存」目录，跨网盘先确认会产生本机流量）。

### 8.5 访问链接（对象存储）与原生分享管理

2026-12-14 用户拍板（仿 COSBrowser）：对象存储能生成「给别人用」的地址——公共读对象给不带签名的永久地址，并能在桶绑定的各个域名之间切换；任何对象都能生成带有效期的签名地址（例如只让别人看 40 分钟）；文件夹可以批量导出全部文件的地址（替代 COSBrowser 私有的「文件夹分享」）。网盘继续用原生分享（§8.4 之外的 `Sharer`），各端补「我的分享」管理。

**1. 驱动能力**
- 契约：`internal/vfs/publiclink.go`（`PublicLinker`、`LinkDomain`、`PublicLinkInfo`、`PublicLinkOptions`、`PublicLink`）；对象存储公共层 `internal/drivers/s3/objfs/publiclink.go`（后端实现 `objfs.PublicBackend` 即可，路径、校验、手填域名由 `objfs.FS` 负责）。账号型存储（`objacct`）按路径所在的桶转给桶内 `objfs.FS`。
- `DriverInfo.Links`：`share`（原生分享）、`public_link`（访问链接）。界面只在声明了的驱动上显示对应菜单。声明 `public_link` 的：cos、cos_account、oss、oss_account、s3、s3_account、azureblob；声明 `share` 的：baidu、aliyundrive、quark、uc、cloud115、pan123、tianyi、onedrive、googledrive、dropbox、lemuni（远程服务器的存储按远程那边的驱动 ID 判断，经 lemuni 驱动转发）。
- 签名与有效期：
  - COS：改用 COS 原生签名（`q-sign-algorithm=sha1`，`q-header-list` 为空、不签 Host），有效期不设上限，任何域名（默认、全球加速、自定义源站、手填）都能签名。内核自己下载用的 `Link` 不变。
  - OSS：V1 签名（`OSSAccessKeyId`、`Expires`、`Signature`，签的是 `/bucket/key`，与 Host 无关），不设上限，CNAME 与加速域名都能签名。
  - S3 协议（s3、s3_account，含 MinIO、R2 等）：SigV4 最长 7 天，签名绑定主机，只有默认域名能签名，手填域名只能生成不带签名的地址。
  - Azure Blob：服务 SAS（只读、只这个 blob），不设上限，手填域名也能签名。
- 域名自动发现（查不到某类不报错，写进 `warnings`；结果缓存 5 分钟）：
  - COS：默认 `<桶>.cos.<地域>.<tencentcos.cn|myqcloud.com>`（跟存储的「访问域名」设置，自动时用 tencentcos.cn）；全球加速 `GET /?accelerate` 开启时 `<桶>.cos.accelerate.<域>`；`GET /?domain` 里 `Status=ENABLED` 的规则：`Type=REST` 为自定义源站域名、`Type=WEBSITE` 为静态网站域名；`GET /?website` 已开启时加 `<桶>.cos-website.<地域>.myqcloud.com`；CDN 加速域名用同一密钥调腾讯云 CDN 接口（`cdn.tencentcloudapi.com`，TC3-HMAC-SHA256，`DescribeDomains` 按源站过滤，只要已上线的），没有权限时 warning「密钥没有 CDN 读权限（cdn:DescribeDomains），未列出 CDN 加速域名」。
  - OSS：默认 `<桶>.<endpoint>`；`GET /?transferAcceleration` 开启时 `<桶>.oss-accelerate.aliyuncs.com`；`GET /?cname`（ListCname）里 `Status=Enabled` 的为自定义源站域名（证书状态决定 https / http）；CDN 用阿里云 CDN 接口（`DescribeUserDomains`，按源站过滤），没权限时同样 warning。
  - S3 / Azure：只有默认域名（虚拟主机或路径风格跟存储设置一致）+ 手填。
  - 所有对象存储驱动加「对外访问域名」配置项（`link_domains`，textarea，高级，`objfs.LinkDomainsField`），每行一个，手填域名 `kind=manual`。
  - CDN 与静态网站域名 `signable=false`，`note` 说明「只能生成公开地址；私有读的存储桶经 CDN 访问需要在 CDN 控制台开启回源鉴权」。
- 公共读判断（`public: true|false|null`）：对象 ACL（COS `GET /<key>?acl`、OSS `GET /<key>?objectAcl`、S3 `GetObjectAcl`；`default` / 无对象 ACL 时继承桶）→ 桶 ACL → 桶策略（COS / OSS / AWS 只认「匿名主体 + GetObject + 无条件」的 Allow，有条件的算判断不了）；Azure 看容器公共访问级别（blob / container 为公共）。无权限查询时 `null`。COS 文档：经 CDN / 自定义域名访问时以桶权限为准，对象 ACL 只对默认域名有效——对象 ACL 与桶不一致时加 warning。

**2. 接口**
- `POST /api/v1/fs/public-link/info` `{path}` → `{public, public_source, domains:[{host, scheme, kind, signable, default, note, note_en}], max_expires_seconds (0=不限), warnings, warnings_en}`。`path` 可以是文件或目录（目录按桶判断）。需要 read。
- `POST /api/v1/fs/public-link` `{path, domain?, signed, expires_seconds?, download?, filename?}` → `{url, domain, signed, expires?, public}`；`public` 是这次顺带判断的结果，不带签名且 `public=false` 时界面提示「这个文件是私有读，不带签名的地址别人打不开」。需要 **write**（与创建分享一样：数据会公开出去），审计 `link.public`（路径、域名、是否签名、有效期，不记地址本身）。
- `POST /api/v1/fs/public-link/export` `{path (目录), domain?, signed, expires_seconds?, download?, format: "txt"|"csv", recursive (默认 true), limit (默认 100000，最大 100000)}` → 流式返回文本（`Content-Type: text/plain` 或 `text/csv; charset=utf-8`，带 `Content-Disposition` 文件名「<目录名>-links.txt/.csv」）。txt 每行一个地址；csv 表头 `path,name,size,url,expires`，csv 开头写 UTF-8 BOM（Excel 认中文）。超过 `limit` 时停止并在响应头 `X-Lemuni-Truncated: true`、`X-Lemuni-Count: N`。需要 write，审计 `link.public_export`（目录、数量、域名、签名、有效期）。签名在本机计算，不对每个文件发请求。
- 错误：驱动不支持 `not_supported`；域名不属于该桶、签名域名不可签、有效期超上限 `bad_request`。导出时参数错误在写出任何内容之前以 JSON 报错；已经开始写出后出错只能中断连接（客户端收到不完整的内容）。
- 实现：引擎 `Engine.PublicLinkInfo` / `PublicLink` / `ExportPublicLinks`（`internal/engine/publiclink.go`）。导出先列完文件（网络请求都在这一步，得到数量与是否截断），再逐个在本机生成地址：驱动实现可选接口 `vfs.PublicLinkExporter`（`PublicLinkBatch(ctx, dir)` 只查一次域名，返回逐个文件生成地址的函数；`objfs.FS` 已实现，账号型存储按 `dir` 所在的桶转给桶内 `objfs.FS`）时不对每个文件发请求，否则退回逐个调用 `PublicLink`。列完之后被删掉的文件跳过，所以 `X-Lemuni-Count` 偶尔会比实际行数多。远程服务器（lemuni 驱动）转发 `/fs/public-link/info` 与 `/fs/public-link`，导出时逐个转发。
- 原生分享管理沿用 `GET /shares[?storage=]`、`POST /shares`、`DELETE /shares/{id}?storage=`（§13.1）；各端补「我的分享」页面（见 4）。`GET /shares`（不带 storage）改为只遍历驱动声明了 `share` 的本机存储（并发，每个存储 20 秒超时），返回 `{items:[{id,url,password,paths,expires,created,storage}], errors:[{storage, code, message}]}`；`not_supported`（如开放平台登录方式）不进 `errors`。
- 命令行：`lemuni-drive link info <路径>`、`lemuni-drive link create <路径> [--domain 主机] [--signed] [--expires 40m|2h|7d] [--download]`、`lemuni-drive link export <目录> [--domain] [--signed] [--expires] [--download] [--csv] [--no-recursive] [--limit N] [-o 文件]`（都支持 `--json`；`--signed` 不给 `--expires` 时 1 小时；`--expires` 必须配 `--signed`）。`link <路径>` 仍是内核自己用的短时直链。交互菜单：文件操作里「生成访问链接」、目录列表里「[导出这个文件夹的访问链接]」（驱动声明 `public_link` 时出现）。

**3. MCP**（§13.2）
- `get_public_link_info {path}`、`create_public_link {path, domain?, signed?, expires_seconds?, download?}`、`export_public_links {path, domain?, signed?, expires_seconds?, download?, format?, recursive?, limit? (MCP 默认 1000，最大 10000)}`（直接返回文本：`{path, format, count, truncated, text}`，csv 不带 BOM；超过时 `truncated: true`）。生成与导出需要对路径有 write，查看选项（`get_public_link_info`）只要 read；「对 AI 隐藏」的存储不可用。现有 `create_share_link`、`list_shares`、`cancel_share` 不变。

**4. 界面（七端一致，各端原生实现，不用 WebView 套界面）**
- 文件菜单（右键 / 长按 / 更多）：
  - 驱动声明 `public_link` 时：文件上「生成访问链接…」，目录上「导出访问链接…」；多选时只对单个文件或单个目录可用。
  - 驱动声明 `share` 时：「分享…」（原有对话框，不变）。两者都不声明的存储不出现这几项（原来「分享…」对所有存储都显示，改成按声明）。
- 「生成访问链接」对话框（仿 COSBrowser「创建临时链接」）：
  - 顶部：文件名 + 权限标签「公共读 / 私有读 / 权限未知」（未知时「i」说明原因）。
  - 域名：下拉，每项显示「类别名 · 主机」，类别名按 `kind` 本地化（默认域名 / 全球加速域名 / 自定义源站域名 / 静态网站域名 / CDN 加速域名 / 手填域名）；`note` 放在下拉旁「i」里。`warnings` 在对话框底部以小号提示文字列出。
  - 链接类型：「带签名（限时）」/「不带签名（永久）」两项分段控件。默认：公共读 → 不带签名；私有读或未知 → 带签名。选中的域名不可签名时「带签名」置灰并提示原因。
  - 有效期（带签名时）：常用档位 10 分钟、30 分钟、1 小时、2 小时、12 小时、1 天、7 天、30 天、1 年 + 「自定义」（数字 + 单位 分钟 / 小时 / 天）。`max_expires_seconds>0` 时超过上限的档位不出现，自定义超限时提示「最长 7 天」。默认 1 小时。记住上次选择（本机偏好）。
  - 「下载时作为附件」复选框（带签名时可用，默认不勾）。
  - 「生成」后在对话框内显示地址（可选中的只读文本框）、过期时间（带签名时「将于 2026-12-14 15:40 过期」）、「复制」按钮与二维码（手机端「分享到…」走系统分享面板）。改了选项要重新点「生成」。不带签名且 `public=false` 时在地址上方给警告。
- 「导出访问链接」对话框：域名、链接类型、有效期同上 + 格式（文本 / CSV）+「包括子文件夹」（默认勾选）；「导出」后桌面端弹保存位置对话框，手机端走系统分享 / 保存到文件；Web 直接下载。截断时提示「只导出了前 100000 个文件」。
- 「我的分享」：侧栏「活动」分组（桌面端）/「我的」或设置入口（手机端）/ Web 侧栏，列出所有支持分享的存储里的原生分享（`GET /shares`）：名称（第一个路径的文件名，多项时「等 N 项」）、所属存储、创建时间、过期时间（永久显示「永久有效」）、提取码；操作：复制链接（含提取码文案「链接：… 提取码：…」）、取消分享（确认框）。某个存储列出失败时在列表顶部提示，不影响其他存储。只有存在声明 `share` 的存储时才显示入口。
- 文案、图标遵守 docs/design.md（SVG / 系统符号，不用 emoji，说明进「i」）。

**5. 115 网盘**：补 `Sharer`（网页登录模式：创建分享、列出、取消），声明 `share`。

## 9. 挂载

### 9.1 虚拟盘（三端统一）

| 平台 | 实现 | 依赖 |
|---|---|---|
| Linux | go-fuse（纯 Go，FUSE 3） | 系统 fusermount3（大多数发行版自带；缺失时提示安装命令） |
| macOS | 默认本机 NFSv3 回环挂载（内核自带，无需安装扩展，普通用户可挂载，已在 macOS 27.2 实测）；FUSE（FUSE-T / macFUSE）只在用 cgo + `-tags cgofuse` 单独编译的版本里提供，发布包不含 | 无 |
| Windows | WinFsp（cgofuse，无需 cgo） | WinFsp 运行库（客户端安装包内置，无头版提示安装） |
| 任意 | 内置 WebDAV 服务（只监听回环，随机口令）——给系统自带 WebDAV 客户端挂载的兜底 | 无 |

- 挂载的源可以是根 `/`、某个存储、某个子目录、远程服务器上的目录。
- 挂载点：Windows 盘符（默认取第一个空闲字母）或空目录；macOS 默认 `~/LemuniDrive/<名字>`；Linux 默认 `~/LemuniDrive/<名字>`。
- 挂载配置持久化，守护进程启动时自动恢复。

### 9.2 系统级占位（释放空间）

- **Windows**：Cloud Files API（cfapi）同步根，目录 `%USERPROFILE%\LemuniDrive\<名字>`，资源管理器显示云状态图标；右键「始终保留在此设备上」「释放空间」；打开文件时按需下载（hydration），本地修改自动上传。实现放在 Go 内核（`internal/placeholder/cfapi_windows.go`），这样无头 Windows 也能用；资源管理器右键菜单与状态图标由 Windows 客户端注册。
- **macOS**：File Provider 扩展（`NSFileProviderReplicatedExtension`），在 Finder 侧栏「位置」里显示；扩展经本机控制通道调用守护进程的 `/api/v1/fp/*`（条目标识、版本、增量变更、条件写入，公共逻辑在 `internal/fileprovider`，设计见 docs/desktop.md §9）。扩展在 App Sandbox 里连不上数据目录里的 socket（实测），守护进程要在 App Group 容器里另外监听一个 socket（docs/desktop.md §9.2「内核待办」）。签名（2026-12-04 实测，详见 docs/desktop.md §9.2「签名与权限」）：自签证书能签、带沙盒与 App Group 的自签进程能运行，但系统能否加载自签的 File Provider 扩展未实测（需要注册扩展，改变系统状态）；苹果证书 + 团队 ID 前缀的 App Group 不需要描述文件（已发布的第三方扩展即如此）。正式发布建议整包用 Developer ID 签名并公证；只有自签证书时虚拟盘照常可用，系统级占位以真机结论为准。
- **Linux**：没有系统级占位；虚拟盘 + 缓存上限 + 「释放缓存」等效。
- 占位目录与虚拟盘可以同时存在，互不影响。

### 9.3 缓存

- 模式：`off`（直读直写，不支持随机写）、`writes`（写入先落缓存再上传）、`full`（读写都缓存，按块缓存，块大小 4 MiB，可区间读取）。默认 `full`。
- 缓存总上限（默认 20 GiB），按最近访问淘汰；「固定」的文件不淘汰；还没上传完的文件不淘汰。
- 目录列表缓存默认 30 秒；驱动实现 `ChangeWatcher` 时以推送为准。
- 写入：关闭文件后 2 秒无新写入开始上传；上传失败保留在缓存并重试，状态在界面与 `lemuni-drive status` 显示。

## 10. Web 端

### 10.1 开关

- 默认关闭。只有本机所有者能打开：界面里的开关、交互式菜单、`lemuni-drive server on`，或部署时设置 `LEMUNI_SERVER_ENABLED=true`。
- 打开后在监听地址上提供：Web 界面（`/`）、HTTP 接口（`/api/v1`）、MCP（`/mcp`）、健康检查（`/healthz`，只回 `ok`）。
- 关闭时立即停止监听并断开全部网络会话（会话记录保留，再打开后仍有效直到过期）。

### 10.2 监听与反向代理（HTTPS 交给反向代理）

程序本身只说 HTTP，HTTPS 由 Nginx / Caddy 等反向代理负责。为防止明文暴露：

- 默认只监听 `127.0.0.1:7800`。
- 监听非回环地址时，必须满足其一，否则拒绝打开 Web 端并说明原因：
  1. 配置了 `trusted_proxies`（表示前面有反向代理）；
  2. 显式打开 `allow_plain_http`（界面上红色警告常驻，登录页也显示警告）。
- 只信任 `trusted_proxies` 传来的 `X-Forwarded-For` / `X-Forwarded-Proto` / `X-Forwarded-Host`；其他来源的这些头一律忽略。
- 请求经反向代理到达但 `X-Forwarded-Proto` 不是 https 时拒绝登录（回环直连除外）。
- 文档与菜单里给出 Caddy / Nginx 的推荐配置（含 WebSocket / SSE、上传大小、超时）。
- 局域网明文场景（例如 NAS 在家里）：`allow_plain_http` 加上「只允许私有网段来源」选项（默认开启），公网来源直接断开。

### 10.3 账号

- 首次打开 Web 端时进入初始化：创建管理员账号（用户名 + 密码）并立即绑定两步验证（终端里显示二维码与密钥；界面里显示二维码），完成前 Web 端只提供初始化页且要求一次性初始化令牌（写在 `setup-token` 文件里，打印在本机终端 / 界面）。设置了 `LEMUNI_ADMIN_USERNAME/PASSWORD` 时直接创建，首次网络登录强制绑定两步验证。
- 管理员就是本机所有者在网络上的身份：本机控制通道免登录即以管理员身份行事；管理员也是普通使用者，可以添加、使用自己的存储，不需要另建普通账号。
- 管理员可以创建普通账号；不能自助注册。
- 授权按存储：管理员给每个账号指定可用的存储及权限（`read` / `write` / `delete` / `manage`，逐级包含：write 含 read，delete 含 write，manage 含 delete 且可改存储配置），可以再限定子目录。
- 普通账号是否可以添加「自己的存储」由管理员设置（默认允许）；自己的存储只对自己和管理员可见。`local`（本机目录）驱动只有管理员能添加。
- 挂载、Web 端设置、账号管理、更新只有管理员能做。

### 10.4 Web 界面

- 与桌面客户端功能一致的「使用 + 管理」界面：文件浏览（列表 / 网格、多选、拖拽上传、断点续传上传、下载、预览图片 / 视频 / 音频 / PDF / 文本 / Markdown / 代码）、跨存储复制移动、搜索、回收站、传输任务、定时任务、存储管理（驱动表单 + 扫码登录）、挂载（仅管理员）、账号与授权、登录设备、MCP 令牌、审计、设置、关于与更新。
- 中英文；浅色 / 深色跟随系统；电脑、平板、手机浏览器完整适配。
- 图标一律 SVG，不用 emoji；说明文字放「i」气泡，不堆小字。

## 11. 远程服务器（客户端模式）

- 任何客户端（桌面三端、无头版、手机）都可以「添加服务器」：填地址（https://…；明文 http 只允许回环与私有网段并需二次确认）、用户名、密码、两步验证码。登录成功后拿到**设备令牌**（与浏览器会话分开管理，空闲 30 天失效，服务器「登录设备」里可踢掉），客户端加密保存。
- 添加成功后，服务器上该账号可见的全部存储自动出现在本机命名空间 `/<服务器名>/…` 下（`lemuni` 驱动，§6.1），像本地存储一样浏览、传输、挂载、开放给本机 MCP。数据经服务器中转，本机不直连这些存储。
- 本机仍可以同时添加直连的存储，两种来源混在同一棵树里。
- 「管理服务器」：账号有管理权限时，客户端界面可以直接管理服务器上的存储、账号、授权、挂载、Web 端设置、令牌、审计——客户端经守护进程把请求转发给服务器（`/api/v1/remotes/{id}/proxy/...`），界面复用同一套页面，只是数据来自服务器。
- 服务器地址的 TLS 证书按系统信任链校验；不提供「忽略证书错误」。
- 服务器上的权限变化在下次列表时生效；设备令牌被吊销时客户端显示「需要重新登录」。

## 12. 安全

### 12.1 登录与会话

- 密码 argon2id（m=64MB, t=3, p=2），最少 10 位，拒绝常见弱密码。
- 两步验证 TOTP（6 位、30 秒、±1 窗口、同一码不能重复使用）+ 10 个一次性恢复码（只显示一次，存哈希）。**所有账号强制绑定**，未绑定时会话只能访问绑定接口。
- 登录限速：每 IP 每分钟 10 次；每账号连续失败 5 次锁 15 分钟，之后翻倍，最长 24 小时。失败只回「用户名或密码错误」。
- 浏览器会话：32 字节随机令牌存哈希；Cookie `lemuni_session`：HttpOnly、SameSite=Strict、Secure（经 HTTPS 反向代理时）、Path=/；空闲 12 小时、最长 7 天。改密码 / 重置两步验证时吊销该用户其他会话与设备令牌。
- 敏感操作（改密码、关两步验证、建 MCP 令牌、改授权、加本机目录存储、看存储配置里的非密钥字段以外的任何东西都不行）需要 10 分钟内重新输入密码或两步验证码。
- 本机控制通道：Unix socket 0600 且目录 0700，连接时用 `SO_PEERCRED` / `LOCAL_PEERCRED` 核对对端 UID 等于守护进程 UID；Windows 命名管道 ACL 只允许当前用户 SID 与 SYSTEM（拒绝网络登录），并核对客户端进程令牌的 SID。通过即本机所有者，不需要登录。Windows 系统服务模式见 §14.1。

### 12.2 Web 防护

- CSRF：非 GET 的 `/api` 请求必须带 `X-Lemuni-CSRF` 头等于会话 CSRF 令牌，并校验 Origin / Referer。设备令牌与 MCP 令牌（Authorization: Bearer）不走 Cookie，不需要 CSRF。
- 响应头：严格 CSP（`default-src 'self'`，无 `unsafe-eval`）、`X-Content-Type-Options: nosniff`、`Referrer-Policy: no-referrer`、`X-Frame-Options: DENY`、`Permissions-Policy` 关闭摄像头/麦克风/定位、经 HTTPS 时 HSTS。
- 文件预览：用户文件一律以 `Content-Disposition: attachment` 下载，或从隔离的预览路径以 `Content-Security-Policy: sandbox` + 正确的 `Content-Type` 返回；HTML / SVG 永远不以内联方式在同源渲染。
- Host 头校验：配置了 `public_url` 时 Host 必须匹配（或回环），防 DNS 重绑定。
- 请求体默认上限 2 MiB；上传接口流式处理、按配置上限。
- 所有列表与搜索接口分页，单页上限 1000。

### 12.3 凭据与密钥

- 存储凭据、Cookie、令牌、两步验证密钥用字段级 AES-256-GCM 加密，密钥由主密钥经 HKDF 派生，附加数据 = 表名 + 记录 ID + 字段名。
- 密钥字段只写不读：接口永远不返回明文，返回 `{"set": true}`；更新时不传表示保持原值。存储的端点 / 主机改了必须重新输入密钥（防止把旧密钥带去别的地址）。
- 日志、审计、错误信息、MCP 返回里不出现任何凭据、Cookie、签名地址的签名部分。
- 直链 / 预签名地址默认有效期 15 分钟，最长 7 天。

### 12.4 出站请求（防 SSRF）

- 驱动的 HTTP 与 TCP 连接统一走 `netsafe`：拒绝云元数据地址（169.254.169.254、腾讯云 169.254.0.23、阿里云 100.100.100.200、fd00:ec2::254 等）；由网络用户（非管理员）添加的存储与 `fetch_url` 默认拒绝回环与内网，DNS 解析后按实际 IP 校验并固定（防 DNS 重绑定）；管理员添加的存储允许内网（NAS、MinIO 常在内网）。对象存储官方端点的内网解析按 Lemi 的白名单规则放行。

### 12.5 资源上限

- 每用户同时进行的传输任务 16 个；单次同步读取（MCP `read_file`）上限 10 MiB；目录递归（`tree`、`find`）默认深度 10、条目上限 10 万。
- MCP 每令牌（含 OAuth 授权）每分钟 300 次请求。
- 断点续传上传（`/api/v1/uploads`）的暂存数据落在守护进程所在机器的 `spool/uploads/`，按账号限额：每个账号未过期的会话最多 32 个，会话声明大小合计不超过 50 GiB（本机所有者不限合计大小，个数上限同样适用）；超出返回 `quota_exceeded`（HTTP 507），完成或取消其他上传后再试。会话 24 小时没有新数据即过期，过期会话不计入并由每小时的清理删除暂存文件。单个会话上限 4 TiB，另受 `MaxUploadSize`（单文件上传上限）约束。两个上限是 `api.Options.UploadQuota` / `UploadSessions`（负数 = 不限合计大小）。
- OAuth 动态注册每 IP 每小时 20 次、全部客户端最多 5000 个（注册 7 天仍没有任何授权的客户端由每小时清理删除）；换令牌每 IP 每分钟 60 次。

### 12.6 审计

记录所有登录、账号与授权变更、存储增删改、文件的写入 / 删除 / 移动 / 复制 / 下载 / 分享（来源：本机 / Web / 客户端 / MCP / 定时任务，含账号或令牌、路径、大小、结果）、挂载、Web 端开关、升级。保留 365 天，可检索并导出 CSV（防公式注入）。

## 13. MCP

### 13.1 接入方式

- **本机 stdio**：`lemuni-drive mcp`，AI 客户端（Claude Code、Cursor、Codex……）把它作为 stdio MCP 服务器启动；它经本机控制通道连守护进程。默认以本机所有者身份 + 「本机默认 AI 权限」（设置里配置，默认：全部存储 read/write/delete、本机文件读写限定在用户主目录、不含 manage 与 purge）；`--token` 指定某个令牌时以令牌权限为准。
- **远程 HTTP**：Web 端开启时 `/mcp`（Streamable HTTP），`Authorization: Bearer <MCP 令牌>`；同时支持 OAuth 2.1，给只能走 OAuth 的 AI 客户端（实现：`internal/oauth`，从 Lemi 的 oauth 改造；守护进程经 `daemon.Hooks.OAuth` 接入，`cmd/lemuni-drive/hooks.go`）：
  - 发现：`/mcp` 回 401 时 `WWW-Authenticate` 带 `resource_metadata="<对外地址>/.well-known/oauth-protected-resource"`（RFC 9728）；授权服务器元数据 `/.well-known/oauth-authorization-server`（RFC 8414，issuer 即对外地址；配置了 `public_url` 时用它）。
  - 动态注册 `POST /oauth/register`（RFC 7591）：只支持公开客户端（`token_endpoint_auth_method=none`）；回调地址只允许 https、本机回环的 http（任意端口，按 RFC 8252 匹配时忽略端口）、自定义协议（如 `cursor://`），拒绝 javascript / data / file 等与带片段的地址；客户端名称去掉控制字符、截到 64 个字符。
  - 授权：`GET /oauth/authorize` 原样带查询参数跳到 Web 授权页 `/connect/authorize`；只支持 `response_type=code` 与 PKCE `S256`，`scope` 只能是 `mcp`（可带 `offline_access`），`resource`（RFC 8707）必须精确等于对外地址或 `<对外地址>/mcp`。授权页要求已完成两步验证的浏览器会话（设备令牌、本机控制通道不行），授权本身要求 10 分钟内验证过身份（与新建 MCP 令牌相同）。用户勾选的授权范围就是 MCP 令牌的 `TokenScope`（storages / host_paths / manage / purge / 有效期，默认 90 天），`host_paths` 只有管理员能授予；回调地址带 `code`、`state`、`iss`（RFC 9207）。授权页接口：`POST /api/v1/oauth/authorize-info`、`POST /api/v1/oauth/consent`（会话 + CSRF）。
  - 换令牌 `POST /oauth/token`：授权码 10 分钟、一次性（重放时把它换出的令牌全部作废，校验失败时这次授权一并吊销）；访问令牌 `lmdo_` 前缀、1 小时；刷新令牌 `lmdr_` 前缀、60 天（都不超过授权有效期），每次刷新轮换，旧刷新令牌再被使用视为泄露、整条链作废。撤销 `POST /oauth/revoke`（RFC 7009）。库里只存令牌与授权码的 SHA-256。
  - 一次授权是 `mcp_tokens` 里 `kind=oauth` 的一行，名称为客户端名称：令牌列表（`GET /api/v1/me/tokens`、Web「我的 → MCP 令牌」，标 OAuth）里能看到并吊销，吊销即令其全部访问 / 刷新令牌失效；账号停用、改密码时一并失效。`/mcp` 上每个请求重新校验访问令牌与授权，有效权限、「对 AI 隐藏」、限速与 MCP 令牌完全一致；OAuth 访问令牌不能调用 `/api/v1` 管理接口。
- 校验 Host / Origin；每次工具调用都重新确认令牌有效与授权。
- `--scope 文件` 的实现：桥把授权范围 JSON 以 base64url 放进请求头 `X-Lemuni-Scope`，守护进程只在本机控制通道上接受它，并与原有权限逐路径取最小（只能收窄）；Web 端上带这个头返回 400。实现：`internal/mcpserver`（工具与 Streamable HTTP）、`cmd/lemuni-drive/mcp.go`（stdio 桥，守护进程连不上时用内置工具清单，调用时返回 unavailable）。

### 13.2 工具清单（必须全部实现）

存储与系统：
`list_drivers`、`list_storages`、`get_storage`、`add_storage`、`update_storage`、`remove_storage`、`test_storage`、`start_storage_login`（返回二维码链接与说明，需人扫码）、`poll_storage_login`、`get_quota`、`system_info`

文件：
`list_dir`（分页、排序、过滤）、`stat`、`tree`、`find`（名称通配 / 正则、类型、大小、时间范围；驱动支持时走服务端搜索）、`read_file`（文本，按行或字节区间；二进制返回 base64，上限 10 MiB）、`write_file`（文本或 base64，创建 / 覆盖，可要求原文件不存在或与给定哈希一致）、`edit_file`（文本精确替换 old → new，必须唯一匹配，可 replace_all）、`append_file`、`mkdir`、`rename`、`move`、`copy`、`delete`（进回收站）、`hash_file`、`get_download_link`（直链 / 预签名，带有效期）、`create_share_link`（驱动原生分享）、`list_shares`、`cancel_share`

访问链接（§8.5）：
`get_public_link_info`、`create_public_link`、`export_public_links`

本机文件桥（守护进程所在机器，需令牌授予 host 路径）：
`host_list_dir`、`upload_from_host`（文件或目录，递归，可过滤）、`download_to_host`、`upload_from_url`

分享链接（§8.4）：
`parse_share_text`（只解析文本，列出识别到的链接与网盘）、`inspect_share`（打开别人的分享，分页 / 递归列出文件，不需要目标存储）、`save_share`（把选中的条目转存到指定存储，同网盘服务端转存，跨网盘自动中转，返回任务 ID）

传输任务：
`transfer`（任意两处之间 copy / move，递归，冲突策略）、`list_tasks`、`get_task`、`wait_task`（最多等 10 分钟）、`cancel_task`、`retry_task`

回收站：
`list_trash`、`restore_trash`、`purge_trash`（需 purge 权限）

定时任务（§17）：
`list_jobs`、`create_job`、`update_job`、`delete_job`、`run_job`、`list_job_runs`

挂载：
`list_mounts`、`mount`、`unmount`、`free_space`（释放缓存 / 占位文件转为云端）、`pin`（保留在本机）

远程服务器：
`list_remotes`（只读；添加服务器需要人输入两步验证码，不开放给 AI）

审计：
`query_audit`（需 manage）

- 每个工具有完整的 JSON Schema 与中英文说明；返回 JSON 文本（结构化），大列表分页带游标。
- 写类工具在返回里带审计 ID。

### 13.3 令牌

- 用户在 Web / 客户端 / 菜单 / 命令行创建令牌（需重新验证身份），令牌只显示一次（`lmd_` 前缀 + 32 字节随机，存哈希）。
- 令牌授权范围：
  - `storages`：`[{"path": "/oss-prod/releases", "perm": "delete"}]`，perm 取 `read` / `write` / `delete` / `manage`（逐级包含，与账号授权相同；读取时也接受旧的整数 1–4），path 可以是 `/`（全部）、某存储、某子目录；多条覆盖同一路径时取最大；
  - `host_paths`：本机文件桥可访问的本机路径及读 / 写权限（默认无）；
  - `manage`：存储增删改、挂载、定时任务（默认无）；
  - `purge`：永久删除（默认无）；
  - `expires_at`（默认 90 天，可设永不过期）、备注、最后使用时间与 IP。
- 有效权限 = min(账号授权, 令牌授权)，且「对 AI 隐藏」的存储对令牌永远不可见。
- 可随时吊销；账号被停用或改密码时其令牌一并失效。

## 14. 本机控制通道与嵌入

### 14.1 通道

与 §15 完全相同的 HTTP 接口，跑在 Unix socket / 命名管道上；对端身份按 §12.1 核对，通过即本机所有者。不使用 Cookie，不需要 CSRF。事件流同样经 SSE。

**Windows 系统服务模式**（守护进程以 LocalSystem 运行，数据目录 `%ProgramData%\LemuniDrive`；实现：`internal/localctl/localctl_windows.go`，命名与 DACL 的纯函数在 `internal/datadir/acl.go`）：

- 命名管道固定为 `\\.\pipe\lemuni-drive-service`（非默认数据目录加目录路径的 8 位哈希），普通进程据此找到服务；DACL 受保护：拒绝网络登录（NU），只允许 SYSTEM 与 Administrators。
- 每个连接核对客户端进程令牌：SYSTEM，或 Administrators 组处于启用状态（即「以管理员身份运行」的已提升进程；没有提升的管理员该组只用于拒绝）。通过即本机所有者。
- 客户端拨号时核对服务端进程同样是 SYSTEM 或已提升的管理员，防止普通用户在服务没运行时抢注同名管道冒充守护进程。
- 命令行、MCP stdio 桥用默认数据目录且找不到自己的用户模式管道时，会再试服务的管道；指定 `--data-dir %ProgramData%\LemuniDrive` 时直接按服务模式连接。
- **普通用户**（以及没有提升的管理员）连不上服务的控制通道，命令行提示原因。他们不是本机所有者：由管理员在服务上开启 Web 端（可以只监听回环地址），给他们建账号并授权，普通用户用桌面客户端或浏览器经回环地址以账号登录（密码 + 两步验证，客户端拿设备令牌），按账号授权行事；MCP 用 MCP 令牌或 OAuth 连 `/mcp`。这样一台机器上的多个 Windows 用户共用一个服务时，彼此的存储与凭据互相隔离。

### 14.2 桌面客户端

三端界面只经本机控制通道调用守护进程；客户端安装包里带 `lemuni-drive-core`，界面启动时确保守护进程在运行（版本不一致时提示升级 / 重启守护进程）。界面连上后先调 `POST /api/v1/client/hello` 协商协议版本。细节见 docs/desktop.md。

### 14.3 手机端

- 状态：绑定层已完成（三个产物本机可构建，见 `lemuni-drive-core/mobile/README.md`）；Android App 已完成第一版（`lemuni-drive-android/README.md`：文件、传输、回收站、存储与交互登录含内嵌官方登录页、远程服务器、MCP 令牌、Web 端、设置、关于、DocumentsProvider）；iOS、HarmonyOS App 还没有开始（spec §20 第 6–7 期）。
- Android：gomobile 生成 AAR（`cn.lemonit.lemunidrive.mobile.Mobile`，arm64-v8a / armeabi-v7a / x86_64，minSdk 26）；iOS：gomobile 生成 XCFramework（Objective-C 前缀 `LMD`，iOS 16 起）；HarmonyOS NEXT：用 OHOS SDK 的 clang 交叉编译 `-buildmode=c-shared` 的 `libLemuniDriveCore.so`（C 接口 `lmd_*`）+ NAPI 适配层 `liblemunidrive_napi.so`（arm64-v8a）。构建脚本 `scripts/build-mobile-{android,ios,harmony}.sh`，产物在 `dist/mobile/`、不进 git，脚本会核对导出符号。
- 绑定层（`lemuni-drive-core/mobile`，独立 Go 模块，`replace` 指向内核模块）只暴露：
  - `Start(dataDir, optionsJSON)`、`Stop()`、`IsRunning()`、`Version()`：进程内启动 / 停止内核（`daemon.Options.Embedded`）；同一时间一个实例，Stop 后可再 Start；
  - `Call(method, path, headersJSON, body) -> Response{Status, HeadersJSON, Body}`：一次完整请求（响应上限 64 MiB），接口层错误照常以状态码返回；
  - `OpenStream(method, path, headersJSON) -> Stream`（`Read(max)` / `Close()`，大文件下载与 Range）、`OpenUpload(method, path, headersJSON, contentLength) -> Upload`（`Write` / `Finish` / `Abort`，大文件上传与断点续传分段）、`SubscribeEvents(query) -> Events`（`Next()` 返回 `{"event","data"}` JSON，空字符串表示结束）。
  - 手机界面调用的就是 §15 接口，身份为本机所有者；不监听端口、不建 socket（Web 端仍可在 App 里经 `PATCH /api/v1/server` 打开）。
- 手机端关闭：挂载（嵌入模式不建挂载管理器）、开机自启与自升级（不接入）、本机文件桥（`engine.DisableHostBridge()`：`/host/*`、MCP host_* 工具、本机路径的传输与定时任务一律拒绝）。配置只来自 optionsJSON 与数据目录里的配置文件，不读进程环境变量；临时目录默认 `<数据目录>/tmp`。
- HarmonyOS 风险：Go c-shared 在 linux/arm64 用 initial-exec TLS，标准 musl 的 dlopen 会拒绝；HarmonyOS 上是否能加载须真机确认（README 写了确认与替代办法）。
- 手机端不提供挂载与系统服务；iOS 用 File Provider 扩展把存储接入「文件」App（后续阶段）；Android 用 DocumentsProvider 接入系统文件选择器（已实现，可随机读取、流式写入）；HarmonyOS 对应 FileAccessExtension（后续阶段）。

## 15. HTTP 接口约定

- 前缀 `/api/v1`；JSON；时间 RFC 3339；大小为字节整数；路径参数一律是统一命名空间路径（§7）。
- 错误：`{"error": {"code": "not_found", "message": "…", "detail": {…}}}`，HTTP 状态码与 code 对应；code 取值见 `internal/apierr`。
- 分页：`?limit=&cursor=`，返回 `{"items": [...], "next_cursor": "…"}`。
- 上传：`PUT /api/v1/fs/content?path=…`，请求体为文件内容（流式），`Content-Length` 可缺省；大文件断点续传：`POST /api/v1/uploads` 建会话 → `PUT /api/v1/uploads/{id}?offset=` 分段 → `POST /api/v1/uploads/{id}/complete`。
- 下载：`GET /api/v1/fs/content?path=…`，支持 `Range`；`?download=1` 加附件头。

### 15.1 资源总表

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | /api/v1/info | 版本、系统、能力、是否本机所有者、当前用户 |
| POST | /api/v1/setup | 首次初始化（初始化令牌 + 管理员） |
| POST | /api/v1/auth/login | `{username, password, client?}` → `{state: "ok"|"totp_required"|"totp_setup_required"}` |
| POST | /api/v1/auth/totp | 提交两步验证码 / 恢复码 |
| POST | /api/v1/auth/totp/setup、/auth/totp/confirm | 绑定两步验证 |
| POST | /api/v1/auth/reauth | 重新验证身份 |
| POST | /api/v1/auth/logout | |
| GET/PATCH | /api/v1/me | 个人资料、改密码 |
| GET/DELETE | /api/v1/me/sessions[/{id}] | 登录设备 |
| GET/POST/DELETE | /api/v1/me/tokens[/{id}] | MCP 令牌 |
| GET | /api/v1/drivers | 驱动列表与表单 |
| GET/POST | /api/v1/storages | 列表 / 添加 |
| GET/PATCH/DELETE | /api/v1/storages/{id} | |
| POST | /api/v1/storages/{id}/test | 测试连接 |
| POST | /api/v1/storages/{id}/login/start、/login/poll | 交互授权（§6） |
| POST | /api/v1/storages/login/start（未保存的新存储）| 添加时先扫码 |
| GET | /api/v1/fs/list?path=&refresh=&cache= | 列目录（`listed_at`、`etag`；`cache=only` 只读守护进程里的目录缓存，见 §15.4） |
| GET | /api/v1/fs/stat?path= | |
| GET | /api/v1/fs/tree?path=&depth= | |
| GET | /api/v1/fs/find?path=&name=&regex=&type=&min_size=&max_size=&modified_after=&modified_before= | |
| GET/PUT | /api/v1/fs/content?path= | 读 / 写文件内容 |
| POST | /api/v1/fs/mkdir、/fs/rename、/fs/move、/fs/copy、/fs/delete、/fs/delete-info、/fs/edit、/fs/append | delete-info 见 §8.3 |
| GET | /api/v1/fs/hash?path=&algo= | |
| POST | /api/v1/fs/link | 直链 / 预签名 |
| POST | /api/v1/fs/public-link/info、/fs/public-link、/fs/public-link/export | 访问链接：选项 / 生成 / 批量导出（§8.5） |
| POST | /api/v1/fs/play | 在线播放地址（§15.6） |
| GET | /api/v1/fs/thumb?path=&size=small\|large | 缩略图（§15.6） |
| GET | /play/{令牌}/… | 播放地址本身（令牌即授权，不需要登录；§15.6） |
| GET/POST/DELETE | /api/v1/shares[/{id}] | 原生分享（不带 storage 的 GET 返回 `{items, errors}`，§8.5） |
| GET | /api/v1/quota?path= | |
| POST | /api/v1/uploads、PUT /uploads/{id}、POST /uploads/{id}/complete、DELETE /uploads/{id} | 断点续传上传 |
| POST | /api/v1/shares/parse、/shares/inspect、/shares/save | 分享链接解析 / 浏览 / 转存（§8.4） |
| GET/POST | /api/v1/tasks | 列表 / 新建传输任务 |
| GET | /api/v1/tasks/{id}、/tasks/{id}/wait | |
| POST | /api/v1/tasks/{id}/cancel、/retry | |
| GET | /api/v1/trash、POST /trash/{id}/restore、DELETE /trash/{id} | |
| GET/POST/PATCH/DELETE | /api/v1/jobs[/{id}]，POST /jobs/{id}/run，GET /jobs/{id}/runs | 定时任务 |
| GET/POST/DELETE | /api/v1/mounts[/{id}]，POST /mounts/{id}/free、/pin | 挂载（管理员） |
| GET/POST/DELETE | /api/v1/remotes[/{id}]，POST /remotes/{id}/login，ANY /remotes/{id}/proxy/* | 远程服务器（本机所有者） |
| GET/PATCH | /api/v1/server | Web 端状态与设置（只经本机控制通道可改开关） |
| GET/POST/PATCH/DELETE | /api/v1/admin/users[/{id}] | 账号（管理员） |
| GET/PUT | /api/v1/admin/users/{id}/grants | 存储授权 |
| GET | /api/v1/admin/audit、/admin/audit/export.csv | 审计 |
| GET/PATCH | /api/v1/settings | 设置 |
| GET/POST | /api/v1/update、/update/apply | 升级 |
| GET | /api/v1/events | SSE 事件流 |
| GET | /api/v1/host/list?path= | 本机文件桥（本机所有者或带 host 授权的令牌） |
| POST | /api/v1/setup/confirm | 本机控制通道上确认管理员的两步验证绑定（`/setup` 经本机通道时直接返回密钥，不需要初始化令牌） |
| POST | /api/v1/auth/device | 远程客户端登录：`{username, password, code, device:{name, platform, version}}` → `{token}`（设备令牌，只返回一次） |
| POST | /api/v1/me/recovery-codes | 重新生成恢复码（需重新验证） |
| PATCH | /api/v1/me/tokens/{id} | 改令牌名称、备注、授权范围（改范围需重新验证） |
| POST | /api/v1/oauth/authorize-info、/api/v1/oauth/consent | MCP OAuth 授权页：校验授权请求 / 授权或拒绝（只限 Web 端上的浏览器会话，授权需重新验证，§13.1） |
| GET/POST | /oauth/authorize、/oauth/register、/oauth/token、/oauth/revoke、/.well-known/oauth-* | MCP OAuth 2.1 授权服务器（只在 Web 端上，§13.1） |
| GET/DELETE | /api/v1/admin/tokens[/{id}] | 管理员查看 / 吊销全部令牌 |
| POST | /api/v1/admin/users/{id}/reset-password、/reset-totp、/unlock | 也可以用 PATCH /admin/users/{id} 的 `password`、`reset_totp`、`unlock` |
| GET | /api/v1/uploads/{id} | 断点续传会话状态（刷新页面后续传）；偏移不符时错误的 `detail.offset` 给出服务端已接收字节数 |
| POST | /api/v1/storages/login/poll | 未保存的新存储的交互授权轮询（`{session, inputs}`） |
| GET | /api/v1/mounts/backends、/mounts/{id}；POST /mounts/{id}/retry | 可用挂载方式、单个挂载、重试失败的上传 |
| POST | /api/v1/daemon/stop | 正常停止守护进程（只限本机控制通道） |
| POST | /api/v1/client/hello | 桌面客户端握手：`{name, platform, version, protocol, core_path}` → 守护进程版本、协议版本（`protocol`、`min_client_protocol`）、可执行文件、`compatible`、`action`（`none` / `restart_daemon` / `upgrade_daemon` / `upgrade_client`）（只限本机控制通道，docs/desktop.md §4.3） |
| GET/POST | /api/v1/client/update | 桌面客户端整包升级：GET 读最近一次检查的结果与下载状态（不联网），POST 立即检查（官网与 GitHub 两边都查）；参数 `kind?`（安装方式，空时内核按自己的位置判断）、`appimage?`（Linux 正在运行的 .AppImage）；返回 `{current, latest, available, notes, url, kind, action: restart\|manual, asset, size, can_install, reason, download: {state: idle\|downloading\|ready\|failed, version, name, done, total, error}, last_result?}`（只限本机控制通道，docs/desktop.md §10） |
| POST/DELETE | /api/v1/client/update/download | 在后台下载并验签安装包 / 取消下载；进度看 `download` 字段与事件 `client.update` |
| POST | /api/v1/client/update/apply | `{pid, kind?, appimage?}`：再核对一次安装包，启动替换程序（`lemuni-drive-core desktop-update`）；返回 `{action: quit}` 时界面立即退出、守护进程随后自行退出；deb / rpm 返回 `{action: manual, command, path, message}` |
| GET/POST/DELETE | /api/v1/fp/roots（DELETE 用 `?root=`） | 系统级占位的根（File Provider 域 / Cloud Files 同步根）：列表、登记 `{path}`、删除（只限本机控制通道，下同；docs/desktop.md §9、§12） |
| GET | /api/v1/fp/list?root=&path=\|id=&cursor=&limit= | 列目录并开始跟踪：`{items, next_cursor, anchor}`（anchor 只在第一页，取自扫描之前） |
| GET | /api/v1/fp/item?root=&path=\|id= | 单个条目：稳定标识 `id`、`parent_id`、`content_version`、`metadata_version` 等 |
| GET | /api/v1/fp/changes?root=&anchor=&limit= | 自锚点以来的变更 `{changes: [{type: "update", item} \| {type: "delete", id, path}], anchor, more}`；不带 anchor 只回当前锚点；锚点失效 410 `sync_anchor_expired` |
| PUT | /api/v1/fp/content?root=&path=&if_version=\|if_absent=1 | 条件写入；版本不符 409 `conflict`（`detail.current` 为云端条目，云端已删除时 `detail.deleted`） |
| GET/POST | /api/v1/fp/syncroots | Windows 同步根（Cloud Files）：列表 `{items, supported, reason}`、新建 `{name, source, path?}`（新建即连接；配置存 `<数据目录>/syncroots.json`，docs/desktop.md §9.3、§12） |
| DELETE | /api/v1/fp/syncroots/{id} | 断开、注销同步根并删除配置（已下载的文件留在原目录） |
| POST | /api/v1/fp/syncroots/{id}/reconnect | 重新连接（连接失败、源存储重新登录之后） |
| POST | /api/v1/fp/syncroots/pin \| /free | 资源管理器右键「始终保留在此设备上 `{path, pinned}`」/「释放空间 `{path}`」：`path` 是本机路径，守护进程找到它所在的同步根 |

接口层身份规则（`internal/api`）：本机控制通道上的请求一律是本机所有者；Web 端上 Cookie 会话的非 GET 请求必须带 `X-Lemuni-CSRF` 且来源（Origin / Referer）是本站，响应头 `X-Lemuni-CSRF` 总是带当前令牌；`Authorization: Bearer lmdv_…` 为设备令牌；`lmd_…`（MCP 令牌）只能用于 `/mcp`。权限在 JSON 里一律用名字（`"read"` 等，解析时也接受 0–4 的整数）。

### 15.2 存储条目（Entry）

```json
{"path": "/oss-prod/releases/app.zip", "name": "app.zip", "is_dir": false, "size": 12345,
 "mod_time": "2026-12-04T10:00:00Z", "hashes": {"md5": "…"}, "mime": "application/zip",
 "storage": "oss-prod", "id": "可选，驱动内部 ID", "pinned": false, "cached": false}
```

### 15.3 事件

SSE `event: <类型>`：`task.progress`、`task.done`（两者都带 `spec`；同一任务的 `task.done` 之后不再有 `task.progress`）、`storage.status`（含 `auth_expired`）、`mount.status`、`upload.progress`、`server.status`、`update.available`、`client.update`（客户端安装包的下载状态，数据同 `/client/update` 的 `download`）、`fs.changed`（目录变更）、`fp.changed`（系统级占位的某个根有新变更：`{root, domain_id, anchor}`，docs/desktop.md §9）、`fp.syncroot`（Windows 同步根的新建、移除、按需下载 / 上传失败：`{id, type, path, error}`）。

### 15.4 目录缓存与 ETag（先显缓存后刷新）

网盘列目录常常要几秒。守护进程给每个存储实例保存最近成功列出的 256 个目录的第一页（驱动原始结果，24 小时内有效；存储配置变化时整体丢弃，经引擎的写操作丢弃受影响目录），七个端共用：

1. 进入目录时先请求 `GET /api/v1/fs/list?path=…&cache=only`：只读缓存、不访问存储、立即返回 `{"items": [...], "next_cursor": "…", "cached": true, "listed_at": "…", "etag": "W/\"…\""}`；没有缓存时 `{"items": [], "cached": false}`（不是错误）。权限过滤与正常列表相同，没有读权限仍是 404。
2. 有缓存就先显示（顶栏显示细进度条），同时请求正常的 `GET /api/v1/fs/list?path=…`，请求头带 `If-None-Match: <上一步的 etag>`：内容没变返回 304（不必重画），变了返回新列表与新的 `ETag` 响应头。没有缓存就显示骨架并等正常列表。
3. 正常列表的响应体也带 `listed_at`（从存储读出的时间）与 `etag`（与响应头 `ETag` 相同，只按内容计算，与时间无关）；`refresh=1` 要求驱动跳过它自己的缓存（账号型存储的存储桶列表等）。响应带 `Cache-Control: no-store`，浏览器不会自己缓存或自动发 `If-None-Match`。

## 16. 后台服务与升级

- 开机自启：用 kardianos/service（复用 Lemi `cmd/lemi/service.go` 的做法），用户级为默认，`--system` 为系统级。挂载依赖用户会话（macOS / Windows），用户级服务在登录后启动。
- 来源：**官网镜像与 GitHub 两边都查，取版本号大的**（`internal/selfupdate/portal.go`，同作者 Lemon Note / Lemi 的同款实现）。
  - GitHub：版本列表接口里 `v*` 标签版本号最大的正式版（草稿、预发布、其他端的标签不算）。
  - 官网：`https://product.lemonit.cn/lemuni-drive/releases/current.json`，由官网启动器在最新版的文件全部镜像到齐后才写：`{"version":"1.2.3","tag":"v1.2.3","dir":"1.2.3/","notes":"…","publishedAt":"…","files":[{"name":"SHA256SUMS","size":…},…]}`，文件在 `<镜像地址><dir><name>`。客户端校验版本号合法、`dir == version + "/"`、`tag` 与版本一致，文件名为空、含路径分隔符或以 `.` 开头的条目跳过；预发布版当作没有。
  - 一样新时用官网的（国内访问快），每个文件带上 GitHub 同名文件的备用地址，官网没镜像的文件补 GitHub 的；官网的文件下载失败（连不上、HTTP 错误、中途断开）时改从 GitHub 下载同一个文件。一边查询失败用另一边；官网 404 当作「还没有」；两边都失败、或官网没有而 GitHub 失败时报错。
  - 环境变量 `LEMUNI_UPDATE_PORTAL=off` 关闭官网、`=<地址>` 换镜像（测试用）。
  - 两边都经同一把 Ed25519 公钥验签：`SHA256SUMS` 用 Ed25519 签名（公钥编进程序，私钥在 GitHub Secrets `LEMUNI_RELEASE_SIGNING_KEY`，本机备份 `~/.lemuni-drive-secrets/`），镜像只是搬运，改不了任何东西；验签失败、哈希不符一律拒装，不会换另一边再试。不接受降级与同版本重装；清单里必须有「最新版本号」对应的包名（防重放旧清单）。
- 无头版：`lemuni-drive update` / `POST /api/v1/update/apply` 下载 `lemuni-drive-<版本>-<系统>-<架构>.tar.gz|zip`，验签、核对哈希、运行新程序的 `version` 确认后原子替换，守护进程平滑重启（恢复挂载与任务）。公钥常量在 `internal/selfupdate/pubkey.go`（已是真实公钥，对应私钥只在 Secrets 与维护者本机备份里）；签名工具 `go run ./internal/selfupdate/releasesign keygen|sign|verify|pubkey`。发布包里的程序名必须是 `lemuni-drive`（Windows `lemuni-drive.exe`），`version` 输出以 `LemuniDrive <版本> ` 开头（升级时运行新程序核对）；可执行文件名为 `lemuni-drive-core` 时视为桌面客户端内核，拒绝单独升级。
- 桌面客户端整包升级（macOS / Windows / Linux 图形版，`internal/clientupdate`，接口 `/api/v1/client/update*`，细节见 docs/desktop.md §10）：内核检查（与无头版共用同一份检查结果）、在后台下载、验签、核对 SHA-256，再把自己拷成独立的替换程序（`lemuni-drive-core desktop-update`），等界面与守护进程退出后替换安装并重新打开——macOS 替换「应用程序」里的 .app，Windows 安装版静默运行新安装包、免安装版替换程序目录，Linux AppImage 替换文件；deb / rpm 下载校验后给出包管理器命令。客户端要用的每个安装包都进被签名的 `SHA256SUMS`（§18）。
- 守护进程每天检查一次（启动后随机等 1～10 分钟，设置 `update_check` 默认开），有新版发事件 `update.available`，桌面客户端在主窗口顶部提示；自动升级（无头版）默认关闭（设置里可开，无头服务器常用）。

## 17. 定时任务

- 类型：`copy`（把源复制到目标，已存在且相同的跳过）、`sync`（单向同步，目标多出的文件删除进回收站，可选保留）、`backup`（按时间戳目录归档 + 保留最近 N 份 / N 天）、`upload`（本机目录 → 存储，可选上传后删除本地）。
- 计划：cron 表达式（5 段）或间隔；时区按设置。
- 过滤：包含 / 排除通配、最小 / 最大大小、修改时间。
- 每次运行记录：开始结束、文件数、字节数、失败列表；失败通知（二期接入通知渠道）。
- AI 可以通过 MCP 创建（需令牌 manage 权限），例如「每天 02:00 把 /var/log/app/*.log 上传到 /百度网盘/备份/日志/」。

## 18. 打包与发布

- 推 main / PR：`ci.yml` 跑前端类型检查、构建、vitest 与 npm audit；Go 的 gofmt、`go mod tidy -diff`、vet、test（Linux / macOS / Windows，Linux 与 macOS 另跑 -race；S3 / COS / OSS 用进程内 gofakes3，WebDAV / SFTP 用进程内测试服务器，不需要容器）；Linux 真实 FUSE 挂载（`-tags fuse_e2e`，跳过即失败）；8 个平台交叉编译与 Linux / macOS 冒烟测试（`scripts/smoke.sh`）；macOS 客户端（`swift test` 含连真实守护进程的接口冒烟与 File Provider 集成测试、`scripts/build-macos.sh --selftest` 出临时签名的通用 .app 与 DMG 并离屏自测、`codesign --verify --deep --strict`）；gitleaks（全部历史 + 工作区）；govulncheck；Docker 镜像构建与自测（不推送）。
- 推 `v*` 标签：`release.yml` 全端打包、签名、发 Release：
  - 无头版：`lemuni-drive-<版本>-<linux|darwin|windows|freebsd>-<amd64|arm64>.tar.gz|zip`（共 8 个，全部 CGO 关闭静态编译，包内一层目录 `lemuni-drive-<版本>-<系统>-<架构>/` 放 `lemuni-drive(.exe)`、README.md、LICENSE）；macOS 程序用下面的 20 年自签名证书签名（标识符 `cn.lemonit.lemunidrive.cli`）；`SHA256SUMS` + `SHA256SUMS.sig`。本地同样用 `scripts/build.sh --package all` 生成。
  - macOS 客户端：`LemuniDrive-<版本>-macos-universal.dmg`（作业 `client-macos`，`scripts/build-macos.sh`）：.app 里的界面、内核（标识符 `cn.lemonit.lemunidrive.core`）、File Provider 扩展与 DMG 本身都用 20 年自签名证书签名（`MACOS_CERT_P12`、`MACOS_CERT_PASSWORD`、`MACOS_SIGN_IDENTITY`，导入临时钥匙串，用完删除），`codesign --verify --deep --strict` 通过；Gatekeeper（`spctl`）拒绝自签名包是预期，用户首次打开需右键「打开」或在系统设置里允许（README）。扩展可另用苹果证书签（`--fp-sign`，§9.2）。DMG 进 `SHA256SUMS`，随之被 Ed25519 签名。
  - Windows：安装包 `LemuniDrive-<版本>-windows-x64-setup.exe`（含 WinFsp），ARM64 版。
  - Linux 图形版：`.deb`、`.rpm`、`.AppImage`（x86_64、ARM64），在 ci.yml 的 `client-linux` 作业里编好并自测，release 作业并进主清单 `SHA256SUMS`。
  - 客户端整包升级只认签名清单里的文件，文件名必须与 `internal/clientupdate.PackageName` 一致（release 作业逐个核对）：`LemuniDrive-<版本>-macos-universal.dmg`、`LemuniDrive-<版本>-windows-<x64|arm64>-setup.exe` / `-portable.zip`、`LemuniDrive-<版本>-linux-<x86_64|aarch64>.AppImage`、`lemuni-drive_<版本>_<amd64|arm64>.deb`、`lemuni-drive-<版本>-1.<x86_64|aarch64>.rpm`（deb / rpm 版本号里的 `-` 换成 `~`）。
  - Android：APK + AAB（keystore 在 Secrets）；iOS：TestFlight（后续）；HarmonyOS：.app（后续）。
  - Docker 镜像（ghcr.io/lemonitcn/lemuni-drive:<版本>，正式版另打 latest；linux/amd64 + arm64），无头版 + Web 端：非 root（10001）、数据卷 /data、`LEMUNI_SERVER_ENABLED=true`、默认监听 0.0.0.0:7800，仍需 `LEMUNI_TRUSTED_PROXIES` 或 `LEMUNI_ALLOW_PLAIN_HTTP` 才会真正对外（§10.2）。
  - 当前 release.yml 发布无头版、macOS / Windows / Linux 图形客户端、安卓 APK / AAB（作业 `client-android`，Secrets `LEMUNI_ANDROID_KEYSTORE_BASE64` / `_PASSWORD` / `LEMUNI_ANDROID_KEY_ALIAS` / `LEMUNI_ANDROID_KEY_PASSWORD`）与 Docker 镜像；iOS、HarmonyOS 的作业在文件末尾以注释占位。
- 所有密钥只在 Secrets；本机备份在 `~/.lemuni-drive-secrets/`（0700）。

## 19. 测试

- 驱动：每个驱动跑同一套一致性测试（`internal/vfs/vfstest`）：列目录、读写、区间读、大文件分片、未知大小写入、改名移动复制删除、特殊字符文件名、并发、错误映射。对象存储用进程内 gofakes3（OSS 另有独立实现的 V4 签名校验）；WebDAV、SFTP 用进程内测试服务器；网盘驱动用按真实接口语义写的模拟服务（httptest，没有用真实账号录制），真实账号的手动测试脚本放 `scripts/manual/`（凭据只从本机 `.secrets/` 读）。
- 接口：鉴权、两步验证、限速、CSRF、权限矩阵（账号 × 令牌 × 存储 × 操作）全部自动化测试。
- MCP：用 go-sdk 客户端跑全部工具的端到端测试。
- 挂载：Linux CI 上 FUSE 端到端测试；macOS NFS 挂载随 macOS 上的 `go test` 真实挂载一次（runner 不允许时自动跳过）；WebDAV 兜底后端在各平台测试里端到端。Windows WinFsp 与 cfapi 只做交叉编译，尚未在真机运行。
- 无头版冒烟：`scripts/smoke.sh <程序>`（CI 与本机共用）。

## 20. 分期

1. **第一期**：Go 内核与存储抽象层；local / s3 / oss / cos / baidu / aliyundrive / webdav / sftp / lemuni 驱动；守护进程、命令行、交互式菜单、后台服务、自升级；虚拟盘挂载（三端）与缓存；Web 端 + Web 界面 + 账号 / 授权 / 两步验证 / 审计；完整 MCP；定时任务；CI 与 Release（无头版、Docker）。
2. macOS 客户端（含 File Provider）。
3. Windows 客户端（含 Cloud Files 占位）。
4. Linux 图形客户端。
5. Android。
6. iOS。
7. HarmonyOS。
8. 更多驱动（ftp、smb 及 §6.1 后续列表）。

## 21. 内核包结构

```
lemuni-drive-core/
  cmd/lemuni-drive/       main、各子命令、交互式菜单（internal/tui）
  internal/
    version/              版本号（构建时注入）
    config/               配置加载
    store/                SQLite 与迁移
    crypt/                主密钥、字段加密（复用 Lemi）
    apierr/               错误码
    vfs/                  存储抽象层接口、路径校验、能力探测、通用兜底实现、vfstest 一致性测试
    drivers/<id>/         各驱动；drivers/all 汇总注册
    netsafe/              出站请求防护（复用 Lemi）
    engine/               存储实例管理、统一命名空间、权限检查、回收站
    transfer/             传输任务
    jobs/                 定时任务
    mount/                虚拟盘（mount_linux/fuse_linux、mount_darwin/nfsserver、mount_windows/cgofs、webdav）
    vfscache/             挂载用的块缓存（4 MiB 块、LRU、延迟上传、崩溃恢复）
    placeholder/          系统级占位（cfapi_windows）
    fileprovider/         系统级占位的公共部分：条目标识、版本、跟踪目录、持久化变更日志（File Provider / Cloud Files 共用）
    remote/               远程服务器客户端（lemuni 驱动的传输层）
    auth/                 账号、密码、两步验证、会话、设备令牌、限速（复用 Lemi）
    tokens/               MCP 令牌与授权范围
    oauth/                MCP OAuth 2.1 授权服务器（从 Lemi 改造，§13.1）
    audit/                审计
    api/                  HTTP 接口（路由、中间件、各资源处理器）
    web/                  嵌入 Web 产物、安全响应头
    mcpserver/            MCP 工具与传输
    localctl/             本机控制通道（socket / 命名管道、对端身份核对）
    daemon/               守护进程装配与生命周期
    service/              开机自启
    selfupdate/           升级（复用 Lemi）
    tui/                  交互式菜单
    cliclient/            本机控制通道客户端、AI 客户端接入片段
    trash/                回收站（驱动原生回收站或 /.lemuni-trash）
  mobile/                 手机绑定层（§14.3，独立 Go 模块）
```

### 15.6 在线播放与缩略图

**在线播放（边下边播，不先下载整份文件）**

`POST /api/v1/fs/play {"path": "/存储/a.mkv"}` 返回：

```json
{
  "name": "a.mkv", "size": 123, "mime": "video/x-matroska", "expires": "2026-12-08T12:00:00Z",
  "original": {"url": "http://127.0.0.1:53211/play/<令牌>/a.mkv", "path": "/play/<令牌>/a.mkv"},
  "streams": [
    {"id": "1080", "label": "1080P", "url": "http://127.0.0.1:53211/play/<令牌>/index.m3u8", "path": "/play/<令牌>/index.m3u8"},
    {"id": "480", "label": "480P", "url": "…", "path": "…"}
  ],
  "default": "480",
  "transcoding": false
}
```

- `original`：原文件，支持 HTTP Range，播放器拖动进度时只取需要的区段（所有驱动的区段读取都真正向服务端发区间请求）。
- `streams`：网盘服务器转码后的 HLS（驱动实现 `vfs.Player` 时才有，按清晰度从高到低）；`default` 是默认清晰度（如非会员能播的最高一档）。
  列表与分片由内核代取（带网盘要求的 Cookie / User-Agent / Referer），播放器只和内核通信。`transcoding` 为真表示网盘还在转码，稍后再取。
- `url` 是守护进程只听 127.0.0.1 的随机播放端口上的绝对地址（原生播放器用：本机控制通道是 unix socket / 命名管道 / 进程内调用，播放器连不上）；
  `path` 是相对路径，网页端拼在 Web 端的地址后面用；管理远程服务器（经 `/api/v1/remotes/{id}/proxy` 转发）时拼成 `/api/v1/remotes/{id}/proxy` + `path`，
  本机把它转发到服务器上的 `/play/…`（不带设备令牌）。没有播放端口时 `url` 为空。
- 令牌 128 位随机，12 小时有效，只能以签发者身份读签发时指定的那一个文件；`/play/*` 不需要登录（播放器带不了会话）。
- 客户端选流：原文件格式本平台播放器能直接播（如 Apple 平台的 mp4 / mov / m4v / mp3 / m4a / aac / wav，其他平台按各自解码能力）时默认用 `original`；
  否则用 `streams` 里的 `default`；两者都没有时提示「这个格式不能在线播放」并提供下载 / 用其他程序打开。界面上提供清晰度切换（`original` 显示为「原画」）。

**缩略图**

`GET /api/v1/fs/thumb?path=…&size=small|large`（small 长边 320 像素，large 1280 像素）返回 `image/jpeg`（有透明时 `image/png`）：
网盘自己生成的缩略图 / 视频封面（驱动实现 `vfs.Thumbnailer`）优先；否则 jpeg / png / gif / webp / bmp 且不超过 40 MB 时由内核读原图缩小；
都没有返回 404 `not_supported`（客户端显示类型图标，可以按自己的旧办法兜底，如 HEIC）。结果缓存在数据目录 `thumb-cache/`（上限 512 MB），
键含路径、修改时间、大小与规格；「没有缩略图」缓存一天。

