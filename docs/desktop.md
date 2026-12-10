# LemuniDrive 原生客户端契约

本文是 LemuniDrive 三端原生图形客户端（macOS / Windows / Linux 图形版）的共同契约。三端界面、守护进程里为客户端加的接口都照这里实现；改握手、占位同步协议、界面清单之前先改这里。数据格式、接口总表、权限规则仍以 `docs/spec.md` 为准（本文引用为「spec §n」）。

## 1. 定位与原则

- 原生桌面客户端：拥有 Web 界面（`lemuni-drive-web`）的全部「使用 + 管理」功能（spec §10.4），另外承担 Web 做不到的系统集成：菜单栏 / 托盘、系统级占位（Finder 侧栏 / 资源管理器导航窗格）、开机自启、守护进程生命周期。**不是**把网页包一层，也不嵌 WebView（唯一例外：存储的「内嵌官方登录页」登录方式在独立窗口里打开网盘官方登录页，docs/drivers.md §3.2）。
- 三端各写一套原生界面：macOS Swift 6 + AppKit（SwiftPM，纯代码界面），Windows C# WPF（.NET Framework 4.8，纯代码界面），Linux Rust + GTK4。
- **界面只经本机控制通道调用守护进程的 HTTP 接口**（spec §3、§14、§15），与 Web、菜单、命令行、MCP 用的是同一套接口；不读写数据库、不直接调用驱动、不自己算权限。权限、审计、驱动、传输、挂载都只有守护进程里的一处实现。
- **公共逻辑尽量放在 Go 内核**：驱动表单（`/drivers` 的字段声明）、扫码登录步骤、错误文案（接口错误的 `message` 已是给人看的话）、占位同步的标识 / 版本 / 增量（§9）、版本协商（§4.3）。界面只做原生控件、原生绘制与系统集成。界面里需要而接口还没有的能力，先在内核加接口（并写进 spec §15.1 与本文 §12），不在某一端单独实现。
- 界面专业克制，像系统自带的应用（参照 Finder、Transmit、Google Drive for desktop）：图标用 SF Symbols（macOS）/ Segoe Fluent Icons（Windows）/ 符号图标主题（GTK），与 Web 同名图标语义一致，不用 emoji；不铺解释性小字，说明进「i」气泡；中英双语；浅色 / 深色跟随系统。
- 体积：界面层目标 macOS ≤ 8 MB（通用二进制）、Windows ≤ 4 MB、Linux ≤ 8 MB；内核是同一个 `lemuni-drive` 程序（约 30 MB）。

## 2. 端与最低系统

| | macOS | Windows | Linux 图形版 |
|---|---|---|---|
| 工程 | `lemuni-drive-macos/`（SwiftPM） | `lemuni-drive-windows/`（`LemuniDrive.csproj`） | `lemuni-drive-linux/`（Cargo） |
| 语言 / 框架 | Swift 6 + AppKit；File Provider 扩展同为 Swift | C# + WPF，.NET Framework 4.8，界面全部用代码构建 | Rust + gtk4-rs |
| 最低系统 | macOS 13 | Windows 10 1709（x64、ARM64） | GTK 4.6 起（Ubuntu 22.04、Debian 12、Fedora 36 起） |
| 架构 | arm64 + x86_64 通用二进制（界面、扩展、内核都是） | x64、ARM64 | x86_64、aarch64 |
| 菜单栏 / 托盘 | `NSStatusItem` | WinForms `NotifyIcon` | StatusNotifierItem（D-Bus）；桌面不支持时隐藏 |
| 系统级占位 | File Provider 扩展（§9.2） | Cloud Files 同步根（§9.3，内核 `internal/placeholder` 实现） | 无（虚拟盘 + 缓存，spec §9.2） |
| 第三方库 | 无 | 只有微软的 WebView2 SDK（内嵌官方登录页）与 Windows SDK 元数据（同步根外壳注册，运行时用系统自带实现） | gtk4、zbus、serde_json |

## 3. 进程模型

```
┌──────────────────────────┐ 本机控制通道（HTTP over Unix socket / 命名管道）┌───────────────────────────────┐
│ 界面 LemuniDrive          │ ─────────────────────────────────────────────▶ │ 守护进程 lemuni-drive-core     │
│  ├ 主窗口                 │ ◀──── SSE 事件流 /api/v1/events ────────────── │ daemon（每个系统用户一个）     │
│  └ 菜单栏 / 托盘          │                                                │  见 spec §3                    │
└──────────────────────────┘                                                └───────────────────────────────┘
┌──────────────────────────┐                                                        ▲
│ File Provider 扩展（Mac） │ ── 本机控制通道（独立进程，由系统按需拉起）──────────┘
└──────────────────────────┘
```

- **守护进程不是界面的子进程**：挂载、定时任务、Web 端、占位同步在界面关闭后都要继续运行。界面退出时**不**停止守护进程；「退出 LemuniDrive 并停止后台服务」是菜单里单独的一项（调 `POST /api/v1/daemon/stop`）。
- **界面启动时确保守护进程在运行**：
  1. 按 §5 的规则找到数据目录与 socket / 管道；连得上就进入握手（§4.3）。
  2. 连不上时找安装包里的内核（§6），以 `lemuni-drive-core daemon --detach` 拉起（`--detach` 就绪后才返回，最多 30 秒；返回非零时把它的标准错误显示给用户，并提供「查看日志」= `<数据目录>/logs/daemon-console.log`）。
  3. 拉起后重新连接并握手。界面自己不重试超过一次，避免与开机自启服务抢锁；`daemon.lock` 被占用而通道连不上（守护进程卡死）时显示「后台服务没有响应」，给出「强制重新启动」（结束占锁进程后重新拉起）。
- **版本不一致**：按握手结果的 `action`（§4.3）提示：本安装包的旧内核仍在运行时提示「重新启动后台服务」（调 `/daemon/stop`，等 socket 消失，再按上面拉起）；另外安装的守护进程（例如 `lemuni-drive service install` 装的无头版）协议兼容时不打扰，只在「关于」里显示两者版本；协议不兼容时整窗显示原因与处理办法，不进入主界面。
- **单实例**：每个系统用户只运行一个界面进程（macOS 用 `NSRunningApplication` 判断后激活已有实例；Windows 用命名互斥量 `Local\LemuniDrive-UI` + 窗口消息；Linux 用 `GApplication` 的唯一实例）。
- **断线**：通道断开（守护进程被停止或崩溃）时主窗口顶部出现横条「后台服务已停止」与「启动」按钮，不自动无限重启；SSE 断开后每 2 秒重连，重连成功后全量刷新当前页。
- 开发时可以用环境变量 `LEMUNI_CORE` 指定内核路径、`LEMUNI_DATA_DIR` 指定数据目录（与内核同一个变量，spec §4.2）。

## 4. 本机控制通道

### 4.1 连接方式

| 平台 | 地址 | 客户端实现 |
|---|---|---|
| macOS | `<数据目录>/daemon.sock`（Unix socket，0600，目录 0700） | `Network.framework` 的 `NWConnection(to: .unix(path:))` 上自写 HTTP/1.1（请求 `Host: lemuni-drive`）；或 `URLSession` 不支持 Unix socket，因此不用它 |
| Windows | 命名管道 `\\.\pipe\lemuni-drive-<用户 SID>` | `NamedPipeClientStream` 上自写 HTTP/1.1 |
| Linux | 同 macOS | `std::os::unix::net::UnixStream` 上的 HTTP/1.1（`hyper` 的 client 连接器或自写最小实现） |

- 每个请求一条连接（或 keep-alive 复用），HTTP/1.1，JSON 正文；事件流 `GET /api/v1/events` 用一条长连接读 SSE（`text/event-stream`，按空行分帧）。
- 身份：守护进程用 `LOCAL_PEERCRED` / `SO_PEERCRED` / 管道客户端令牌核对对端用户（spec §12.1），通过即本机所有者；**不需要登录，不带 Cookie，不需要 CSRF**。
- 大文件上传下载直接用 `PUT/GET /api/v1/fs/content`（支持 Range）与断点续传接口（spec §15），流式读写，不整块进内存。
- 所有调用异步，不阻塞主线程；超时：普通请求 30 秒、列目录 60 秒、等待任务按接口参数。

### 4.2 数据目录

界面与守护进程用同一个数据目录（spec §4.1 的默认位置：macOS `~/Library/Application Support/LemuniDrive`、Windows `%LOCALAPPDATA%\LemuniDrive`、Linux `~/.local/share/lemuni-drive`）。这样命令行、菜单、Web 与桌面客户端看到的是同一套存储与设置。界面自己的偏好（窗口位置、侧栏宽度、列表视图）存在平台惯常的位置（macOS `UserDefaults`、Windows `%LOCALAPPDATA%\LemuniDrive\ui.json`、Linux `GSettings` 或 `$XDG_CONFIG_HOME/lemuni-drive/ui.json`），不进守护进程。

### 4.3 握手与版本协商

界面连上通道后第一个请求：

`POST /api/v1/client/hello`（只限本机控制通道）

```json
{"name": "LemuniDrive", "platform": "macos", "version": "0.2.0", "protocol": 1,
 "core_path": "/Applications/LemuniDrive.app/Contents/Helpers/lemuni-drive-core"}
```

返回：

```json
{"product": "LemuniDrive", "version": "0.2.0", "commit": "…", "protocol": 1, "min_client_protocol": 1,
 "os": "darwin", "arch": "arm64", "pid": 1234, "executable": "/Applications/…/lemuni-drive-core",
 "data_dir": "/Users/…/LemuniDrive", "started_at": "2026-12-04T10:00:00Z",
 "features": ["fileprovider", "mounts", "update", "server", "jobs"],
 "compatible": true, "same_version": true, "bundled_core": true, "action": "none", "message": ""}
```

- `protocol` 是本机控制通道协议版本（内核常量 `api.ClientProtocol`，当前 1）。接口只增不改时不升；删改了界面依赖的接口或语义时升，并把 `min_client_protocol` 提到仍兼容的最低值。
- `bundled_core`：守护进程的可执行文件（解析符号链接后）就是界面传来的 `core_path`（macOS / Windows 不区分大小写比较）。
- `action`：

| 值 | 条件 | 界面行为 |
|---|---|---|
| `none` | 协议兼容；版本相同，或守护进程是另外安装的 | 进入主界面 |
| `restart_daemon` | 守护进程是本安装包的内核，但版本与界面不同（升级了 .app 而旧守护进程还在运行）；或界面协议更新而守护进程是本包的旧内核 | 横条提示「后台服务需要重新启动以完成更新」+「立即重启」；`compatible` 为 false 时直接重启，不进主界面 |
| `upgrade_daemon` | 界面协议比守护进程新，守护进程是另外安装的 | 整窗说明：先升级那份 `lemuni-drive`（`lemuni-drive update`）或停掉它改用本包的内核 |
| `upgrade_client` | 界面协议低于 `min_client_protocol` | 整窗说明：升级 LemuniDrive |

- 其余信息（版本、平台、能力）照旧用 `GET /api/v1/info`；`features` 决定界面是否显示对应入口（例如没有 `mounts` 时不显示挂载页）。

## 5. 程序位置与安装包布局

| 平台 | 界面程序 | 内核（守护进程） | 系统集成 |
|---|---|---|---|
| macOS | `LemuniDrive.app/Contents/MacOS/LemuniDrive` | `LemuniDrive.app/Contents/Helpers/lemuni-drive-core` | `LemuniDrive.app/Contents/PlugIns/LemuniDriveFileProvider.appex`（File Provider 扩展） |
| Windows | `<安装目录>\LemuniDrive.exe` | `<安装目录>\lemuni-drive-core.exe` | 同步根注册与右键菜单由 `LemuniDrive.exe` 完成；WinFsp 运行库由安装程序安装 |
| Linux | `/opt/lemuni-drive/LemuniDrive`（deb / rpm）或 AppImage 内 | 同目录 `lemuni-drive-core` | `.desktop` 文件、图标 |

- 内核在安装包里叫 `lemuni-drive-core`（spec §3），避免与界面程序在不区分大小写的文件系统上重名；它就是无头版的同一个程序，可以单独运行任何子命令。可执行文件名为 `lemuni-drive-core` 时内核拒绝单独自升级（spec §16），升级跟随客户端整包（§10）。
- **命令行软链**：客户端在「设置 → 通用」提供「安装命令行工具」：
  - macOS：建软链 `/usr/local/bin/lemuni-drive → LemuniDrive.app/Contents/Helpers/lemuni-drive-core`（`/usr/local/bin` 不可写时改用 `~/.local/bin` 并提示加入 PATH；不提权）；
  - Windows：把安装目录里的 `bin\lemuni-drive.cmd`（转调 `lemuni-drive-core.exe`）加入用户 PATH；
  - Linux：deb / rpm 安装时建 `/usr/bin/lemuni-drive` 软链；AppImage 提示手动建。
  软链名是 `lemuni-drive`，但它指向 `lemuni-drive-core`，因此 `lemuni-drive update` 会提示「随客户端升级」。
- macOS 包内其余：`Contents/Info.plist`（Bundle ID `cn.lemonit.lemunidrive`，`LSUIElement` 为 false，`LSMinimumSystemVersion` 13.0）、`Contents/Resources/AppIcon.icns`、`Contents/Resources/{zh-Hans,en}.lproj`。扩展 Bundle ID `cn.lemonit.lemunidrive.fileprovider`，与主程序同一个 App Group（扩展连守护进程的 socket、扩展日志、域记录与「始终保留」记录都放在组容器里，§9.2）。App Group 的取值：用带团队 ID 的苹果证书签名时为 `<团队 ID>.cn.lemonit.lemunidrive`（不需要描述文件），自签 / 临时签名时为 `group.cn.lemonit.lemunidrive`；实际值写进主程序与扩展 Info.plist 的 `LemuniDriveAppGroup`，两边必须一致（`FileProvider/build.sh` 自动推断并输出两份 entitlements）。
- 签名（spec §9.2、§18）：主程序、内核与 DMG 用 20 年自签名证书「LemuniDrive Code Signing」；File Provider 扩展默认用同一张证书，可用 `--fp-sign` 另用苹果证书（此时 App Group 取该证书的团队 ID 前缀，主程序的 entitlements 与 `LemuniDriveAppGroup` 跟着变），实测结论与建议见 §9.2「签名与权限」。自签名包 `spctl --assess` 被拒是预期：没有苹果公证，用户首次打开需右键「打开」或在「系统设置 → 隐私与安全性」里允许（README「macOS 客户端」）。
- Windows 签名：LemuniDrive.exe、lemuni-drive-core.exe、安装包与卸载程序、无头版 lemuni-drive.exe 用另一张 20 年自签证书「LemuniDrive Code Signing」（Authenticode，到 2046-12-05，SHA-1 指纹 A3CFC9FD68FFFDA8850131266F6FA2835F36F8AB），`scripts/win-sign.ps1` 签名并逐个核对指纹；证书在 Secrets `WINDOWS_CERT_PFX_BASE64` / `WINDOWS_CERT_PASSWORD`，本机备份 `~/.lemuni-drive-secrets/windows/`。发版（release.yml）缺证书即失败；CI 在能读到 Secrets 时（推 main、手动运行）同样签名并核对，PR 不签名。不打时间戳。自签证书不在受信任根里，SmartScreen 仍会提示「未知发布者」，但每个版本的发布者一致。

## 6. 主窗口

### 6.1 布局（2026-12-04 用户拍板：管理功能收进设置窗口；2026-12-05 起视觉、视图、标签页与分屏、复制粘贴、自定义以 docs/design.md 为准）

主窗口只用来「用」存储，像 Finder / 网盘客户端；「管」存储的功能都在设置窗口里，不占主窗口侧栏。

- 左侧边栏：
  - 位置（2026-12-05 去掉「全部文件」）：每个存储（显示状态，需要重新登录的醒目标记，右键：重新登录 / 编辑 / 在设置中管理）、每个远程服务器（展开为它的存储）；末尾一项「添加存储…」直接打开添加对话框。
  - 文件：传输（徽标为进行中的任务数）、回收站、定时任务。
  - 底部：当前身份（本机所有者 / 管理的服务器名）与齿轮按钮（打开设置）。
  - 侧栏不再出现「存储 / 挂载 / 远程服务器 / 账号 / MCP 令牌 / 审计 / 设置 / 关于」这些管理页。
- 设置窗口（macOS「LemuniDrive → 设置…」⌘, 的偏好设置窗口，顶部图标标签页；Windows / Linux 为设置对话框，左侧分类列表）。标签页依次：
  通用（语言、关窗行为、登录时打开、开机自启后台服务、命令行工具）、存储（列表 + 添加 / 编辑 / 重新登录 / 测试 / 删除）、挂载（含系统级占位）、远程服务器（含「管理服务器」入口）、Web 端（开关、监听与反向代理、初始化向导）、账号与授权（管理员）、MCP 令牌与 AI 接入、审计（管理员）、高级（内核设置：回收站天数、时区、本机目录白名单、本机默认 AI 权限、自动升级等）、关于与更新。
- 右侧内容区：工具栏（macOS 统一标题栏工具栏 `NSToolbar`；Windows 窗口内工具栏；GTK 标题栏 `HeaderBar`），内容按页切换。
- 「管理服务器」模式（spec §11）：在设置的远程服务器页选「管理」后，设置窗口顶部显示服务器名与「返回本机」，各页数据改经 `/api/v1/remotes/{id}/proxy/...` 取得，页面与本机完全相同。
- 窗口最小 900 × 560；记住大小、位置、侧栏宽度。
- 手机端同理：主界面是文件与传输，存储管理等收进「设置」。Web 界面：顶部导航只有文件、传输、回收站、定时任务，其余进「设置」页的分组里。

### 6.1.1 存储表单（所有端一致，规则见 docs/drivers.md §3.3）

- 登录方式下拉的右边（同一行）就是登录按钮，文字随方式变化：扫码登录 / 打开官方登录页 / 粘贴 Cookie / 粘贴令牌 / 设备码授权 / 授权；按钮右边是状态：未登录、「已登录：<账号>」（`AuthStep.account` 或已保存配置里 `account_field` 对应的值，为空时只显示「已登录」）、需要重新登录。
- `from_auth` 字段一律不画成输入框（Cookie、令牌、账号名都由登录流程写入）；粘贴类方式在点按钮后弹出的登录步骤里粘贴。
- 每个字段右侧的「i」弹出该字段的 `help`（英文界面用 `help_en`），弹出内容不能为空；没有说明的字段不显示「i」。

### 6.2 功能清单（必须与 Web 逐项一致）

以 `lemuni-drive-web/src/views` 为准，三端都要实现（实现时打开对应 Vue 文件对照，接口与行为照搬，界面用原生控件重新设计）：

| 页 | Web 位置 | 接口（spec §15.1） | 要点 |
|---|---|---|---|
| 文件浏览 | `views/files/*` | `/fs/*`、`/uploads`、`/shares`、`/quota` | 面包屑、列表 / 图标视图、排序、多选、拖拽上传（文件与文件夹，大文件走断点续传）、下载到本机（存储 → 本机，用 `download` 传输任务或流式下载）、新建文件夹、改名、复制 / 移动（跨存储自动转任务）、删除进回收站、搜索（`/fs/find`）、属性（哈希、直链）、分享、预览（图片 / 视频 / 音频 / PDF / 文本 / Markdown / 代码；macOS 用 Quick Look，Windows 用预览处理程序或内置查看器，GTK 用内置查看器）、根目录显示存储与远程服务器及其状态（需要重新登录的醒目标记） |
| 传输 | `views/TransfersView.vue` | `/tasks*`、事件 `task.progress`、`task.done` | 进行中 / 已完成 / 失败分组，速度、剩余时间，取消、重试、打开所在位置 |
| 回收站 | `views/TrashView.vue` | `/trash*` | 按存储筛选，还原（冲突策略）、永久删除、到期时间 |
| 定时任务 | `views/JobsView.vue` | `/jobs*` | copy / sync / backup / upload 四类，cron 或间隔，过滤条件，运行记录 |
| 存储管理与扫码登录 | `views/StoragesView.vue` | `/drivers`、`/storages*`、`/storages/*/login/*` | 驱动表单按 `/drivers` 的字段声明通用渲染（不为某个驱动写死字段），密钥字段只写不读，测试连接，扫码登录（二维码由界面用原生库生成：macOS `CIQRCodeGenerator`，Windows 内置 QR 编码，GTK 用 `qrcode` crate）；`input` 步骤带 `url` 时（OAuth 授权码登录）在输入框上方显示「打开授权页」按钮（用系统浏览器打开）；状态与重新登录 |
| 挂载 | `views/MountsView.vue` | `/mounts*` | 方式（`/mounts/backends`）、挂载点选择（Mac 默认 `~/LemuniDrive/<名字>`、Windows 盘符）、缓存模式、只读、释放缓存 / 固定、失败重试；另有「系统级占位」一栏（§9：Mac 的 File Provider 域、Windows 同步根）在这里新建与移除 |
| 远程服务器与管理代理 | `views/RemotesView.vue` | `/remotes*` | 添加（地址、账号、密码、两步验证码；明文 http 二次确认）、重新登录、删除、进入「管理服务器」模式 |
| 账号与授权 | `views/admin/UsersView.vue` | `/admin/users*`、`/grants` | 新建、停用、重置密码 / 两步验证、解锁、按存储授权（read / write / delete / manage + 子目录） |
| 个人与 MCP 令牌 | `views/me/*` | `/me*`、`/me/tokens*` | 改密码、两步验证与恢复码、登录设备；MCP 令牌新建（只显示一次）、授权范围编辑、吊销；AI 客户端接入配置（Claude Code、Cursor、Codex 等）一键复制（同 `lemuni-drive token` 与交互式菜单生成的片段） |
| 审计 | `views/admin/AuditView.vue` | `/admin/audit*` | 检索、筛选、导出 CSV |
| 设置 | `views/SettingsView.vue` | `/settings`、`/server` | 全部内核设置（回收站天数、时区、本机目录白名单、本机默认 AI 权限、自动升级等）、Web 端开关与监听 / 反向代理（初始化流程含两步验证绑定二维码）；另有客户端自己的页：通用（开机启动、关窗行为、命令行工具）、外观 |
| 关于与更新 | `views/AboutView.vue` | `/info`、`/client/update*`、`/client/hello` | 界面版本与守护进程版本、数据目录（在 Finder / 资源管理器中显示）、日志、检查更新（客户端整包升级，§10） |

### 6.3 交互规范

- 快捷键遵循平台习惯：macOS ⌘，Windows / Linux Ctrl。新建文件夹 ⌘⇧N、改名 回车（Mac）/ F2、删除 ⌘⌫ / Delete、刷新 ⌘R / F5、搜索 ⌘F、上一级 ⌘↑ / Alt+↑、复制路径 ⌥⌘C、设置 ⌘, / Ctrl+,。
- macOS 有完整系统菜单栏（LemuniDrive、文件、编辑、显示、前往、窗口、帮助）。
- 网络错误就地显示（列表区域内的空状态 + 重试），不连续弹对话框；接口错误直接显示 `error.message`。
- 无障碍：控件有可访问名称；列表全键盘可操作。

## 7. 菜单栏 / 托盘

- 图标：单色模板图标（macOS 模板图像随菜单栏深浅变色；Windows 按任务栏主题），状态用图标变体表示：空闲、同步 / 传输中（动画或带点）、需要处理（存储需要重新登录、上传失败、守护进程停止）。
- 菜单内容：
  1. 状态行：「已是最新」/「正在传输 3 项，12.4 MB/s」/「2 个存储需要重新登录」（点开主窗口对应页）；
  2. 最近传输（最多 5 项，进度条）；
  3. 挂载点与占位目录：每项一行，点击在 Finder / 资源管理器中打开；
  4. 「暂停全部传输」/「继续」（暂停在内核实现前先隐藏，spec §8.2 暂停为二期）；
  5. Web 端：开 / 关、复制访问地址；
  6. 打开 LemuniDrive、设置…、退出 LemuniDrive、退出并停止后台服务。
- 数据来源：事件流（`task.progress`、`task.done`、`storage.status`、`mount.status`、`fp.changed`、`server.status`、`update.available`）+ 打开菜单时刷新一次 `/tasks?state=running`、`/mounts`。

## 8. 关窗口行为

| 平台 | 选项（客户端设置 `close_action`） | 默认 |
|---|---|---|
| macOS | 「保留在菜单栏」`menubar`（关窗后程序坞图标消失，菜单栏图标保留）；「保留在程序坞」`dock`；「退出界面」`quit` | `menubar` |
| Windows | 「最小化到系统托盘」`tray`；「退出界面」`quit` | `tray` |
| Linux | 「最小化到系统托盘」`tray`（桌面不支持托盘时不可选）；「退出界面」`quit` | 支持托盘时 `tray`，否则 `quit` |

- 无论哪种，**守护进程都继续运行**（挂载、占位、定时任务、Web 端不受影响）。「退出界面」只结束界面进程；第一次选择退出时用一次性提示说明「后台服务仍在运行，可在菜单栏 / 托盘或设置里停止」。
- 停止守护进程前，若有进行中的传输、未上传完的缓存文件（`/mounts` 的 pending）、Web 端开着，先列出并确认。
- 开机启动：设置 → 通用「登录时打开 LemuniDrive」（macOS `SMAppService.mainApp`；Windows 注册表 `HKCU\...\Run`；Linux `~/.config/autostart`）。它只负责界面；守护进程开机自启用 `lemuni-drive service install`（spec §16），设置页里也有开关（调用内核的 `service install|uninstall`，以子进程运行 `lemuni-drive-core service …`）。

## 9. 系统级占位（spec §9.2）

### 9.1 公共模型

两个平台的系统框架模型相近：系统按需向我们要「目录内容」「某个条目」「文件内容」，并需要我们告诉它「哪些东西变了」。公共部分全部在内核 `internal/fileprovider`，经 §12 的 `/api/v1/fp/*` 接口提供：

| 概念 | LemuniDrive | macOS File Provider | Windows Cloud Files |
|---|---|---|---|
| 根 / 域 | 一个统一命名空间目录：一个存储（`/百度网盘`）、存储里的子目录、远程服务器上的目录（`/nas/照片`）。也允许 `/`（全部） | `NSFileProviderDomain`，`identifier` = 根的 `domain_id`，`displayName` = 根目录名 | 同步根，ID `LemuniDrive!<用户 SID>!<domain_id>`，目录 `%USERPROFILE%\LemuniDrive\<名字>` |
| 条目标识 | `id`：驱动给内部 ID（百度 fs_id、阿里云盘 file_id）时由「存储名 + 驱动 ID」派生（`i…`），改名移动后不变；否则由统一路径派生（`p…`），改名移动表现为「删除旧的 + 新增」。根自身为 `root` | `NSFileProviderItemIdentifier`（根为 `.rootContainer`） | 占位的 `FileIdentity`（写入 `id`） |
| 父标识 | `parent_id`（根下的条目为 `root`） | `parentItemIdentifier` | 由目录层级体现 |
| 版本 | `content_version`（大小 + 修改时间毫秒；修改时间未知时用后端哈希 / ETag）、`metadata_version`（内容版本 + 名字 + 父目录） | `NSFileProviderItemVersion(contentVersion:metadataVersion:)`（UTF-8 字节） | 存进占位的 `FileIdentity`，比较决定是否需要重新下载 |
| 同步锚点 | `anchor`：`v1.<纪元>.<序号>` | `NSFileProviderSyncAnchor`（UTF-8 字节） | 内核自用（cfapi 由内核实现，§9.3） |

- **内容版本为什么不直接用哈希**：同一个文件经「列目录」与「单个查询」拿到的哈希集合常常不同（对象存储列表给 ETag、单个查询给更多），把哈希算进去会让版本来回跳、产生假的「已修改」。修改时间未知（零值）的后端才用哈希 / ETag。
- **工作集**：系统枚举过的目录（调用过 `/fp/list`）记为「跟踪目录」，只对跟踪目录生成变更；30 天没再列过的目录不再跟踪（根目录除外）。这与 File Provider 的工作集语义一致：系统没见过的目录，用户打开时会重新枚举。
- **变更日志**（`<数据目录>/fileprovider.db`，独立于元数据库，可随时删除重建——删除后旧锚点全部失效，客户端重新枚举）：
  - 扫描一个跟踪目录 = 列出全部子项（翻完所有页，上限 10 万）与上次记录比对，新增 / 修改写 `update`，消失写 `delete`（目录只写自身，删除目录即删除其子树），记录自增序号；
  - 触发扫描：引擎的 `fs.changed` 事件（经本机写入时立即知道，防抖 1 秒）；定期全量比对（每分钟取最久没比对的 20 个跟踪目录，单个目录间隔至少 10 分钟，发现在别处——网页版网盘、其他设备——做的修改）；系统列目录；取变更前先扫描该根下已知有变化的目录；
  - 有新变更时在事件总线发 `fp.changed`（`{root, domain_id, anchor}`），界面据此通知系统；
  - 保留 30 天、每个根最多 5 万条；清理后早于清理点的锚点失效。
- **身份**：占位同步以本机所有者身份访问存储，只在本机控制通道上提供；远程服务器上的目录也通过本机守护进程中转（spec §11），所以一样可以做成占位。

### 9.2 macOS File Provider

- 扩展：`LemuniDriveFileProvider.appex`，主类 `LemuniDriveFileProviderExtension` 实现 `NSFileProviderReplicatedExtension`（macOS 13 起）与 `NSFileProviderCustomAction`，经本机控制通道（同 §4.1 的 HTTP/1.1 over Unix socket）调用守护进程。代码在 `lemuni-drive-macos/FileProvider/`（独立 SwiftPM 包：`Sources/Kit` 通道客户端与纯映射逻辑、`Sources/Extension` 扩展、`Sources/Main` 入口、`Shared` 主程序用的域管理；主程序的 Package.swift 也可以把 `FileProvider/Sources` 当成一个单模块可执行目标编译，两种方式都能编出扩展），不依赖主程序的 `LemuniDriveKit`。扩展进程由系统按需拉起，不常驻；守护进程没在运行时扩展回 `NSFileProviderError(.serverUnreachable)`，系统稍后重试（扩展自己不拉起守护进程——它在沙盒里不能执行包外程序；守护进程由界面或开机自启服务保证）。
- **扩展怎么连守护进程**（2026-12-04 在 macOS 27.2.1 上实测，结论见下面「通道实测」）：扩展直接连**数据目录里的主 socket** `~/Library/Application Support/LemuniDrive/daemon.sock`，与界面、命令行同一个通道、同样按对端 UID 核对身份（§4.1）。File Provider 扩展必须在 App Sandbox 里，沙盒默认拒绝 `connect` 这个 socket（`EPERM`；`temporary-exception.files.*` 文件例外不管 Unix socket），所以扩展的 entitlements 带一条 `com.apple.security.temporary-exception.sbpl`，**只放行这一个路径**的连接：
  ```
  (allow network-outbound (home-literal "/Library/Application Support/LemuniDrive/daemon.sock"))
  ```
  - `FileProvider/build.sh --data-dir <相对家目录的路径>`（默认 `Library/Application Support/LemuniDrive`）同时写进 entitlements 的这条例外与扩展 Info.plist 的 `LemuniDriveDataDir`，两者必须一致；测试拷贝用别的数据目录时改它。主程序用环境变量 `LEMUNI_DATA_DIR` 换了数据目录时扩展连不上（开发用 `LEMUNI_FP_SOCKET` 只对非沙盒的测试有效）。
  - 扩展按顺序找 socket：环境变量 `LEMUNI_FP_SOCKET`（开发、测试）→ 数据目录（`LEMUNI_DATA_DIR`，否则 `~/<LemuniDriveDataDir>/daemon.sock`）→ 组容器里的 `daemon.sock`（只为兼容手动带 `--extra-socket` 跑的守护进程）。每个请求重新选。
  - 不再让守护进程在 App Group 容器里另开 socket（2026-12-04 上午的做法，用户实测失败）：macOS 15 起组容器受「App 数据」保护（TCC `kTCCServiceSystemPolicyAppDataDetailed`），**没有描述文件时只有创建这个容器的程序（及它直接拉起、没有放弃责任进程的子进程）能在里面建文件**；用户机器上的容器由 `fileproviderd` 先建出（`.com.apple.containermanagerd.metadata.plist` 的 `MCMMetadataCreator` 为 `com.apple.fileproviderd`），主程序与它拉起的内核都不是创建者，签名怎么换都 `bind` 失败；开机自启（launchd 拉起）的守护进程自己是责任进程，也一定失败。数据目录不受这层保护，任何方式拉起的守护进程都能监听。
  - 安全性：沙盒例外只放行 `network-outbound` 到这一个 socket 路径，不放行读写该目录的任何文件；守护进程照旧核对对端 UID（别的系统用户连不上：数据目录 0700、socket 0600、UID 不符即断开）。同一用户的其他进程本来就能连这个 socket（与界面、命令行同等），扩展没有扩大可信范围。
  - 不选的方案：主程序经 XPC / `NSFileProviderServiceSource` 中转（主程序退出后占位不能用，违背 §3）；守护进程改由 launchd 以 `MachServices` / 套接字激活拉起、扩展按「App Group 前缀的 Mach 服务」连（要把守护进程改成 launchd 任务、内核要接 libxpc，且开机自启以外的拉起方式都不行）；`responsibility_spawnattrs_setdisclaim`（实测放弃责任进程后子进程连自己创建的组容器都进不去，反而更糟）；127.0.0.1 + 随机令牌（需要把令牌交给扩展，交接位置又回到组容器的问题，且回环端口对本机所有用户可见）。
  - `temporary-exception.*` 只是 Mac App Store 审核不接受；本项目走 Developer ID / 自签发布，系统照常执行（自签与 Apple Development 签名实测都生效）。
- 内核 `daemon --extra-socket <路径>`（可重复）保留给开发与特殊部署；路径在 `~/Library/Group Containers/<组>/` 下时内核**不代为创建**容器目录（自己 `mkdir` 出来的是系统不认的「残缺容器」，containermanagerd 报 `PATH_IS_INCOMPLETE_CONTAINER`，之后连该 App Group 的程序也进不去），`bind` 被拒时报错里说明原因。主程序默认不再传它（只有设了环境变量 `LEMUNI_EXTRA_SOCKET` 时才传）。
- 域标识与根路径：系统的域标识就是内核的 `domain_id`；接口参数 `root` 要的是根路径，扩展第一次用到时查 `GET /fp/roots` 找到对应路径并缓存。主程序另在组容器的 `FileProvider/domains.json` 记下「域标识 → 根路径」，守护进程的 `fileprovider.db` 被删除重建后据此把系统里仍在的域重新登记（`domain_id` 由路径哈希派生，反推不出路径）。
- 域管理（主程序做，现成代码在 `FileProvider/Shared/FileProviderDomains.swift`，产品 `LemuniDriveFPShared`）：用户在「挂载 → 系统级占位」里选一个目录新建：`POST /api/v1/fp/roots {path}` → 返回 `domain_id` → `NSFileProviderManager.add(NSFileProviderDomain(identifier: domain_id, displayName: 名字))`；移除时先 `NSFileProviderManager.remove(domain)`，再 `DELETE /api/v1/fp/roots?root=`。域出现在 Finder 侧栏「位置」下。主程序启动时调 `GET /api/v1/fp/roots`（同时让守护进程开始后台比对），与 `NSFileProviderManager.getDomains` 对账（`reconcile()`）：系统里有而守护进程没有、且 `domains.json` 知道路径的重新登记；不知道路径的（`orphanedDomains`）与守护进程有而系统里没有的（`missingDomains`）询问用户。
- 枚举：
  - `enumerator(for: .rootContainer / 目录标识)` → `GET /fp/list?root=&id=&cursor=&limit=`；`enumerateItems` 翻页（`next_cursor` 即 `NSFileProviderPage`）；第一页返回的 `anchor` 取自扫描开始之前，作为该枚举器的 `currentSyncAnchor`；
  - `enumerator(for: .workingSet)` → `enumerateItems` 返回空（工作集由各目录的列表组成），`enumerateChanges(from:)` → `GET /fp/changes?root=&anchor=`，`update` 交给 `didUpdate`，`delete` 交给 `didDeleteItems`，`more` 为 true 时继续；`currentSyncAnchor` → `GET /fp/changes?root=`（不带 anchor 只回当前锚点）；
  - 410 `sync_anchor_expired` → `NSFileProviderError(.syncAnchorExpired)`，系统会丢掉本地记录重新枚举。
- 通知系统：主程序订阅事件流，收到 `fp.changed` 后对该域 `NSFileProviderManager(for:)?.signalEnumerator(for: .workingSet)`（防抖 1 秒）。主程序没在运行时由系统在用户浏览时自行枚举。
- 条目：`item(for:)` → `GET /fp/item?root=&id=`（`root` 为 `.rootContainer`）；`Item` 映射：`filename` ← `name`，`contentType` 由扩展名推断（目录为 `.folder`），`documentSize` ← `size`，`contentModificationDate` ← `mod_time`，`itemVersion` ← 两个版本，`capabilities` 按根所在存储是否只读给出（只读存储只有读取与枚举）。
- 按需下载：`fetchContents(for:version:)` → `GET /api/v1/fs/content?path=` 流式写进系统给的临时文件（`NSFileProviderManager.temporaryDirectoryURL`），用 `Progress` 报告进度；下载完再 `GET /fp/item` 核对内容版本，与请求的版本不同时以实际版本返回。大文件下载中断后系统会重试（Range 续传由下次请求从头开始，不在扩展里维护半截文件）。
- 本地修改上传：
  - `createItem`：文件 → `PUT /fp/content?root=&path=<父目录路径>/<名字>&if_absent=1&size=&mod_time=`；目录 → `POST /fs/mkdir` 后 `GET /fp/item?path=`。已存在（409）时按冲突处理；
  - `modifyItem`：内容变了（`changedFields` 含 `.contents`）→ `PUT /fp/content?...&if_version=<系统记下的 contentVersion>`；改名 / 移动（`.filename` / `.parentItemIdentifier`）→ `POST /fs/rename` 或 `/fs/move` 后 `GET /fp/item?path=` 取新条目；
  - `deleteItem` → `POST /fs/delete`（进回收站，spec §8.3）；
  - 上传进度：直传 `PUT` 不经传输任务，没有 `task.progress` 事件，扩展按已发送的字节数自己报告 `Progress`。
- 冲突处理：条件写入返回 409 `conflict` 时：
  - `detail.current` 存在（云端改过）：把本地内容以「名字（与 <设备名> 冲突 2026-12-04 10.00）.扩展名」新建一份（`if_absent=1`），云端版本保持原名，并把云端条目回给系统（本地原文件随之更新为云端内容）——两份都保留，不丢任何一方的修改；
  - `detail.deleted` 为 true（云端已删除）：本地内容以原名重新创建（`if_absent=1`），用户的修改不丢；
  - 冲突副本的命名规则写进内核文案，三端一致。
- 释放空间 / 始终保留：macOS 13 起驱逐不再是能力位（`.allowsEvicting` 已废弃），由条目的 `contentPolicy` 决定：默认继承（根为按需下载、可驱逐），「始终保留」的条目报告 `.downloadEagerlyAndKeepDownloaded`（目录的子项继承）。Finder 右键菜单里有扩展声明的两个操作（Info.plist 的 `NSExtensionFileProviderActions`，中英文）：「始终保留在此 Mac 上」（记为保留并通知系统重新取该条目）、「释放空间」（取消保留，再对每个条目 `evictItem`；正在使用或未上传完的系统会拒绝并说明）。保留记录目前放在组容器的 `FileProvider/pins.json`（扩展与主程序共享），改了保留状态的条目记为「待报告」，在下一次工作集变更枚举里随其他变更一起报告；内核加上占位保留接口后改为以内核为准（见「内核待办」）。主程序菜单栏可对某个域「释放全部空间」（取消根的保留后 `evictItem(.rootContainer)`）。系统在磁盘紧张时自动驱逐未保留的文件。
- 与守护进程缓存的关系：File Provider 的本地副本由系统管理，**不使用**守护进程的挂载缓存（`cache/`，spec §9.3）。同一个存储可以同时挂载成虚拟盘与做成占位，两者各自缓存，互不影响；通过任一方写入都会经引擎发 `fs.changed`，另一方随之刷新。
- 扩展日志：写 App Group 容器里的 `Library/Logs/LemuniDriveFileProvider.log`（按天轮转，保留 7 天），「关于 → 日志」可打开。组容器不可写时（自签名的 `group.*` 被系统拒绝，见下）改写扩展自己的沙盒容器 `~/Library/Containers/<扩展 Bundle ID>/Data/Library/Logs/`。
- 改名 / 移动的标识：驱动给内部 ID 的条目（`i…`）改名移动后标识不变；路径派生的条目（`p…`）改名移动后 `modifyItem` 返回的是新标识的条目，随后的变更里旧标识为 `delete`、新标识为 `update`。系统是否接受 `modifyItem` 返回不同标识要真机确认；不接受时由随后的增量变更收敛（最坏情况是该文件被系统当作删除后新增，重新下载一次）。

#### 签名与权限（2026-12-04 实测与结论）

| 项目 | 结论 | 依据 |
|---|---|---|
| 扩展 entitlements | `com.apple.security.app-sandbox` + `com.apple.security.application-groups`；不需要 `network.client`（连 Unix socket 不需要） | `FileProvider/LemuniDriveFileProvider.entitlements` |
| 自签证书「LemuniDrive Code Signing」签扩展 | `codesign` 成功、`--verify --strict` 通过，`TeamIdentifier=not set`；带沙盒的自签进程能正常运行，sbpl 例外生效、能连数据目录里的 socket（2026-12-04 下午用同类一次性自签证书实测）。**但 `group.*` 组容器被拒绝**：containermanagerd 记「Requestor's signature does not allow it to access a TCC-protected group container」，`containerURL(forSecurityApplicationGroupIdentifier:)` 仍返回路径、但不可写（与上午「能使用组容器」的结论不同，以本次为准）。所以扩展不能依赖组容器：通道走数据目录，日志退回扩展自己的容器，`pins.json` 在自签版本里读写失败（保留记录待内核接口，见「内核待办」2）。`spctl --assess` 拒绝（Gatekeeper 只认 Developer ID / App Store，Apple Development 签的也同样被拒；只影响从网上下载、带隔离属性的包） | 用临时钥匙串导入、签名、运行测试程序，用完删除钥匙串 |
| 扩展能否被 pluginkit 加载、`NSFileProviderManager.add` 能否成功 | 两种签名都能：测试拷贝（下面「通道实测」）用 Apple Development 与一次性自签证书各打一份，`pluginkit -m` 列出扩展，`fileproviderd` 读到 provider，宿主调用 `NSFileProviderManager.add` 成功、`~/Library/CloudStorage/<名字>` 出现。宿主必须经 LaunchServices 启动（`open`）：直接在终端执行包里的程序时 `fileproviderd` 认不出调用方（`No provider found … for calling bundle`，`-2001/-2014`）。新加的域**默认是「用户停用」**（`fileproviderctl dump` 显示 `user-disabled`，访问报 `-2011 domainDisabled`「未启用同步」），要用户在「系统设置 → 通用 → 登录项与扩展 → 文件提供程序」里打开，这一步没有接口可以代劳；界面添加域后要提示用户去打开 | 2026-12-04 测试拷贝 |
| Apple Development 证书签扩展 | `codesign` 成功，`TeamIdentifier` 为证书团队；带沙盒 + `<团队 ID>.cn.lemonit.lemunidrive` 的进程不需要描述文件即可使用组容器 | 本机钥匙串里的 Apple Development 证书 |
| 现有第三方扩展的做法 | 微信的 File Provider 扩展：Developer ID 签名、App Group `<团队 ID>.com.tencent.xinWeChat`、**没有内嵌描述文件**；OneDrive：App Store 签名、App Group `<团队 ID>.OneDriveSyncClientSuite`。说明「苹果证书 + 团队 ID 前缀的 App Group + 无描述文件」是能发布的配置 | `pluginkit -m -p com.apple.fileprovider-nonui`（只读）+ `codesign -d` |
| `xcodebuild -allowProvisioningUpdates` | 没有执行：本机 Xcode 已登录开发者账号，自动签名会在该账号下注册 App ID 与 App Group（改动用户的开发者账号）。按上一行的结论，用团队 ID 前缀的 App Group 时**不需要描述文件**，因此也不需要这一步 | — |

建议：

1. 正式发布：扩展与主程序用 **Developer ID Application** 证书签名并公证（notarize），App Group 用 `<团队 ID>.cn.lemonit.lemunidrive`。这是唯一确定能被所有 Mac 加载、且下载后不被 Gatekeeper 拦下的方式；公证要求包内所有可执行代码（含内核）都用 Developer ID 签名，所以发布包整体用 Developer ID；客户端在线升级（§10）核对的签名要求也随之改成该团队。
2. 本机开发：`FileProvider/build.sh --sign "Apple Development: …"`（自动用团队 ID 前缀的 App Group），主程序用同一身份签名。
3. 只有自签证书时（当前发布方式）：2026-12-04 测试拷贝实测扩展能注册、域能添加、通道能连（见下「通道实测」），只是组容器不可用、域要用户在系统设置里手动启用；「挂载 → 系统级占位」新建域后应提示用户去「系统设置 → 通用 → 登录项与扩展 → 文件提供程序」打开 LemuniDrive。扩展进程经系统拉起后的完整浏览 / 下载还需用户打开开关后补测。

完整安装包签名流程（2026-12-04 本机实测，`scripts/build-macos.sh`）：

| 签法 | 结果 |
|---|---|
| 临时签名（默认，CI 的 ci.yml 用） | 三层都是 `adhoc`，App Group `group.cn.lemonit.lemunidrive`；`codesign --verify --deep --strict` 通过；`--selftest` 148/148 |
| 全部用「LemuniDrive Code Signing」（临时钥匙串导入 `macos-codesign.p12`，`--keychain` 指定，不改搜索列表，用完删除；release.yml 同样做法） | 内核、扩展、主程序 `Authority=LemuniDrive Code Signing`、`TeamIdentifier=not set`，App Group `group.cn.lemonit.lemunidrive`；整包与 DMG `--verify --strict` 通过，DMG 内的 .app `--deep --strict` 通过；`spctl` 拒绝（预期）；签名后的程序 `--selftest` 148/148 |
| 主程序与内核自签、扩展用 Apple Development（`--fp-sign`） | 扩展 `TeamIdentifier=7XU74H895V`，App Group 自动取 `7XU74H895V.cn.lemonit.lemunidrive`，主程序 entitlements 与 Info.plist 跟着一致；整包 `--deep --strict` 通过，`--selftest` 148/148 |

#### 通道实测（2026-12-04 下午，macOS 27.2.1，测试拷贝，测完已全部移除）

测试拷贝：`~/Applications/LemuniDriveFPTest.app`（Bundle ID `cn.lemonit.lemunidrive.fptest` / 自签版 `…fptestss`，App Group `7XU74H895V.cn.lemonit.lemunidrive.fptest` / `group.cn.lemonit.lemunidrive.fptestss`，数据目录 `~/Library/Application Support/LemuniDriveFPTest`，扩展由 `FileProvider/build.sh --data-dir` 构建）；守护进程用 **`launchctl submit` 由 launchd 拉起**（等同开机自启，与主程序无关）。

| 实验 | 结果 |
|---|---|
| 组容器由 A 程序（经 containermanagerd）创建后，A 自己 / A 直接拉起的子进程（内核、自签或不签都行）在里面 `bind` | 成功 |
| 同上，子进程用 `responsibility_spawnattrs_setdisclaim` 放弃责任进程 | `EPERM`（不论子进程签名与 App Group 权限） |
| 组容器由同团队、同 App Group 权限的另一个程序创建后，主程序在里面 `bind` | `EPERM`（不是创建者；用户机器上的容器由 fileproviderd 创建，即这种情况） |
| launchd 拉起的内核 / 包内带 App Group 权限的辅助 .app 在组容器里 `bind` | `EPERM` |
| 组容器目录被别的进程直接 `mkdir` 出来（残缺容器）后，主程序 `bind` | `EPERM`，日志 `PATH_IS_INCOMPLETE_CONTAINER` |
| 沙盒进程（扩展同款 entitlements，Apple Development 与自签各一）用扩展的通道代码（`Sources/Kit`）连数据目录里的 socket：选 socket → `GET /fp/roots` → 列根目录 → 下载文件 | 成功（launchd 拉起的守护进程）；去掉 sbpl 例外则 `connect` 报 `EPERM` |
| 扩展注册与添加域 | 见上表；域默认「用户停用」，系统没有拉起扩展进程，所以**扩展进程本身经 fileproviderd 拉起后连守护进程这一步没有走到**，要用户在系统设置里打开测试域后补测（步骤见下） |

真机补测步骤（需要用户在系统设置里点一次开关）：按上面做出测试拷贝并 `open` 一次 → 宿主 `add` 一个域 → 在「系统设置 → 通用 → 登录项与扩展 → 文件提供程序」打开 LemuniDriveFPTest → `ls ~/Library/CloudStorage/LemuniDriveFPTest-*` 应列出存储里的文件、`cat` 能读到内容 → 扩展日志（组容器或扩展容器的 `Library/Logs/LemuniDriveFileProvider.log`）记有「扩展启动 … socket ~/Library/Application Support/LemuniDriveFPTest/daemon.sock」。之后移除域、`pluginkit -r`、删除拷贝与 `~/Library/Group Containers`、`~/Library/Containers` 里的测试目录。

两种签法的可行性：

- 发布版（20 年自签证书「LemuniDrive Code Signing」，App Group `group.cn.lemonit.lemunidrive`）：扩展能注册、能添加域、经 sbpl 例外能连守护进程；组容器不可用（日志退回扩展容器，`pins.json` 不可用），域要用户手动启用。Gatekeeper 对下载的包照旧拦截（右键打开）。
- 本机开发（Apple Development，App Group `7XU74H895V.cn.lemonit.lemunidrive`）：同上，且组容器可用（containermanagerd「APPROVED」）。注意组容器的创建者：若容器先被 fileproviderd 建出，主程序（非沙盒）对它没有写权限——主程序不应往组容器写东西（当前主程序也不写）。
- 两种签法下通道都不依赖组容器，守护进程无论由主程序、命令行还是 launchd 拉起都一样。

#### 内核待办（扩展需要、本阶段未改内核）

1. **组容器 socket（2026-12-04 上午实现，下午改为不用）**：`daemon --extra-socket` / `service install --extra-socket` 与 `localctl.ListenPath` 保留（开发与特殊部署用），但扩展改连数据目录里的主 socket（见上「扩展怎么连守护进程」），主程序默认不再传 `--extra-socket`。`ListenPath` 新增：路径在 `~/Library/Group Containers/<组>/` 下而容器不存在时拒绝（不代为创建），`bind` 被拒时报错里说明是组容器保护。已经用旧版 `service install --extra-socket …` 装过开机自启的，额外通道会在启动时记一条警告，不影响使用；重装开机自启即去掉。
2. **占位的保留接口（建议）**：`POST /api/v1/fp/pin {root, id, pinned}`，条目 JSON 增加 `pinned`，变更里带上保留状态的变化；这样 Windows 同步根的「始终保留」与 Mac 共用一处记录。加上后扩展改用它，组容器里的 `pins.json` 只作缓存。
3. **`root` 参数接受 `domain_id`（可选）**：扩展就不必先查 `/fp/roots`。
4. **冲突副本命名进内核文案（建议）**：目前扩展按系统语言生成「名字（与 <设备名> 冲突 2026-12-04 10.00）.扩展名」/「name (conflict with <device> 2026-12-04 10.00).ext」（`ConflictNamer`）；Windows 端实现时应改为由内核统一给出，三端一致。

### 9.3 Windows Cloud Files

- 实现在内核 `internal/placeholder/cfapi_windows.go`（无头 Windows 也能用），守护进程直接注册同步根、处理 hydration（`CF_CALLBACK_TYPE_FETCH_DATA`）与本地修改上传；Windows 客户端负责：资源管理器导航窗格入口与图标（`StorageProviderSyncRootManager.Register`，ID 同 §9.1）、右键菜单「始终保留在此设备上」「释放空间」（Shell 扩展调用内核的 `/mounts/{id}/pin`、`/free`）、状态覆盖图标。
- 标识、版本、增量与 macOS 共用 `internal/fileprovider`：同步根第一次连接时按 `/fp/list` 的结果建占位，`FileIdentity` 写条目 `id` 与 `content_version`；之后定期（以及收到 `fp.changed` 时）按 `/fp/changes` 更新占位（`CfUpdatePlaceholder`，内容版本变化时把已下载的文件标记为需要重新下载、`CfDehydratePlaceholder`），删除对应 `delete`。
- 本地修改上传走条件写入（同 §9.2），冲突同样保留两份。
- 「释放空间」= `CfDehydratePlaceholder`（只保留占位）；「始终保留」= 设置 pin 状态并立即 hydrate；与守护进程的挂载缓存无关。
- **守护进程侧**（2026-12-04 实现）：`internal/placeholder/manager.go` 管理全部同步根，配置存 `<数据目录>/syncroots.json`（名字、源目录、本机目录，不含凭据），第一次调用 `/fp/syncroots` 时按配置连接（`internal/api/h_syncroots.go`，§12）；连接失败的保留配置并在列表里给出原因，可「重新连接」。握手的 `features` 在本机支持 Cloud Files 时带 `syncroots`。
- **资源管理器外壳**（Windows 客户端 `Platform/SyncRootShell.cs`）：新建同步根后用 `StorageProviderSyncRootManager.Register` 注册导航窗格入口、图标与状态列（ID `LemuniDrive!<SID>!<id>`，`HydrationPolicy=Progressive`、`PopulationPolicy=Full`、Windows 10 1803 起 `AllowPinning`）；界面启动时与守护进程对账，守护进程有而外壳没有的补注册。注册成功后资源管理器自带「始终保留在此设备上 / 释放空间」：它们只改文件的 `PINNED` / `UNPINNED` 属性，`cfapi_windows.go` 的目录监视收到属性变化后补做下载（`CfHydratePlaceholder`）或释放（`CfDehydratePlaceholder`，未同步的修改不释放）。外壳注册失败（系统组件缺失等）时退而在 `HKCU\Software\Classes\{*,Directory}\shell\LemuniDrive.Pin|Free` 登记同名右键菜单（`AppliesTo` 限定在同步根目录里），由 `LemuniDrive.exe --pin|--free <路径>` 调 `/fp/syncroots/pin|free`。卸载程序运行 `LemuniDrive.exe --unregister-shell` 注销全部同步根与右键菜单。状态覆盖图标由 Cloud Files 平台按占位状态自己画，不需要 Shell 扩展 DLL。
- 当前状态：守护进程 `CfRegisterSyncRoot` 与外壳 `StorageProviderSyncRootManager.Register` 对同一目录的先后注册是否冲突、Windows 10 1709 上的表现，以 CI（windows-2025，`LEMUNI_SELFTEST_SYNCROOT=1` 时自测实测一次注册、填充与按需下载，结果在 `report.json` 的 `integration`）与真机为准；远端变化目前只在系统重新列目录时体现，接入 `internal/fileprovider` 的增量变更（`CfUpdatePlaceholder`）尚未完成。

### 9.4 Linux

没有系统级占位；虚拟盘（FUSE）+ 缓存上限 +「释放缓存」等效（spec §9.2）。

## 10. 客户端在线升级（整包升级）

内核：`internal/clientupdate`（接口与替换程序）、`internal/selfupdate`（检查、下载、验签，与无头版共用）；接口 `/api/v1/client/update*` 只在本机控制通道上提供（§12）。界面只显示状态、进度与按钮，不自己下载或校验任何东西。参照同作者 Lemon Note `docs/desktop.md` §16 的已实现方案，差别在守护进程常驻：替换前守护进程先正常退出，替换后由重新打开的界面按 §3 拉起新内核。

### 10.1 检查

- 来源与校验同无头版（spec §16）：**官网镜像 `product.lemonit.cn/lemuni-drive/releases/current.json` 与 GitHub Releases 两边都查，取版本号大的；一样新用官网**，官网的文件下载失败时改从 GitHub 下载同一个文件；一边失败用另一边，官网 404 当作没有；`LEMUNI_UPDATE_PORTAL=off|<地址>` 关闭或替换官网。两边都经同一把 Ed25519 公钥验签，不接受降级与同版本。
- 守护进程每天自动检查一次（设置 `update_check`，默认开；启动后随机等 1～10 分钟），发现新版本发 `update.available`；界面收到事件、或启动时 `GET /client/update` 发现有可以安装的新版本时，在主窗口顶部横条提示「LemuniDrive <版本> 可以更新了」+「查看」（打开设置 → 关于；点过后本次运行不再提示同一版本）。「检查更新」按钮调 `POST /client/update`。
- 安装方式（`kind`）由内核按自己（`lemuni-drive-core`）的位置判断，界面一般不用传：

| 安装方式 | 判断 | 安装包（与 release.yml 一致，`clientupdate.PackageName`） | 安装动作 |
|---|---|---|---|
| `app_bundle` | macOS，内核在 `<X>.app/Contents/Helpers/` | `LemuniDrive-<版本>-macos-universal.dmg` | 自动替换 .app |
| `installer` | Windows，程序目录里有 Inno Setup 的 `unins*.exe` | `LemuniDrive-<版本>-windows-<x64\|arm64>-setup.exe` | 静默运行新安装包 |
| `portable` | Windows，没有卸载程序（免安装 zip 解压的） | `LemuniDrive-<版本>-windows-<x64\|arm64>-portable.zip` | 替换程序目录 |
| `appimage` | Linux，界面传来 `appimage`（它的 `APPIMAGE` 环境变量）或内核继承了 `APPIMAGE` | `LemuniDrive-<版本>-linux-<x86_64\|aarch64>.AppImage` | 替换 .AppImage 文件 |
| `deb` / `rpm` | Linux，内核是 `/opt/lemuni-drive/lemuni-drive-core`（有 `/var/lib/dpkg/info/lemuni-drive.list` 为 deb） | `lemuni-drive_<版本>_<amd64\|arm64>.deb` / `lemuni-drive-<版本>-1.<x86_64\|aarch64>.rpm`（`-` 换成 `~`） | 下载校验后给出 `sudo apt install …` / `sudo dnf install …` 等命令 |

- 不能在线安装时 `can_install` 为 false、`reason` 是给人看的原因，界面显示原因与「前往下载页」：守护进程不是本客户端自带的内核（另外安装的 `lemuni-drive`，请用 `lemuni-drive update` 升级它）、开发版（内核不在 .app / 程序目录 / AppImage 里）、从 DMG 或下载位置直接运行（App Translocation）、程序所在目录不可写、这个版本没有本机的安装包或缺签名清单。

### 10.2 下载

`POST /client/update/download` 立即返回，下载在守护进程后台进行：先取 `SHA256SUMS` 与 `SHA256SUMS.sig` 用内置公钥验签（失败直接拒绝，不下载安装包），再把安装包下载到 `<数据目录>/update/<文件名>.part`、边下边算 SHA-256，与签名清单一致才改名留下并写 `verified.json`（文件名、版本、哈希、大小）。进度在 `GET /client/update` 的 `download`（`state: idle|downloading|ready|failed`、`done`、`total`、`error`）与事件 `client.update`（最多每 300 毫秒一次）里；界面下载中每 0.6 秒刷新一次。`DELETE /client/update/download` 取消。已下载并校验过同一个包时不重下。

### 10.3 安装

1. 界面点「重启并安装」：确认框列出进行中的传输与未上传完的缓存（传输在重启后继续，挂载短暂断开），然后 `POST /client/update/apply {pid: 界面进程号}`。
2. 内核再核对一次安装包的 SHA-256（下载后被改动就删除并拒绝），把自己拷到 `<数据目录>/update/helper-*/lemuni-drive-core` 当替换程序独立启动（`desktop-update --data … --kind … --package … --sha256 … --version … --from … --target … --wait-pid <界面> --wait-pid <守护进程> --relaunch …`），返回 `{action: "quit"}`；界面停掉事件流后立即退出，守护进程 1.5 秒后正常退出（卸载挂载、上传完缓存、停任务、写快照）。deb / rpm 返回 `{action: "manual", command}`，界面显示命令，不退出。
3. 替换程序（同一时间只运行一个，`helper.lock`）等界面与守护进程退出（最多 10 分钟，超时不安装也不重新打开），再核对一次哈希与版本号，然后：
   - macOS：`hdiutil attach -nobrowse` 挂载 DMG（不出现在 Finder）→ `ditto` 拷出 LemuniDrive.app 到同一卷上的临时目录 → `codesign --verify --deep --strict -R=<当前 .app 的 designated 要求>`（签名完整且是同一张证书；临时签名的开发版不满足，不能在线升级）→ 新内核 `version` 对得上 → `renamex_np(RENAME_SWAP)` 原子交换 → 卸载 DMG → `open` 重新打开。File Provider 扩展随 .app 一起换，系统重新加载扩展，域不变（`domain_id` 由根路径派生）。
   - Windows 安装版：静默运行新安装包 `/VERYSILENT /SUPPRESSMSGBOXES /NORESTART /CLOSEAPPLICATIONS /SP- /MERGETASKS=!winfsp /LOG=<数据目录>\logs\update-setup.log`（按用户安装，不弹 UAC；不重复安装 WinFsp），再打开 `LemuniDrive.exe`。
   - Windows 免安装版：zip 解压到程序目录旁边的临时目录（只接受普通文件与目录、路径不能跳出、大小与文件数有上限）→ 界面与内核都在、新内核版本对 → 整目录两次改名换掉（第二步失败改回去）→ 打开新的 `LemuniDrive.exe`。
   - Linux AppImage：新 AppImage 拷到原文件旁边的临时目录 → `--appimage-extract opt/lemuni-drive/lemuni-drive-core` 解出内核确认版本对 → 改名替换原文件 → 打开新的 AppImage。
4. 任何一步失败都保留原程序，原因写进 `<数据目录>/logs/update.log` 与 `<数据目录>/update/last.json`，并照样重新打开（旧的）LemuniDrive。新守护进程启动时读走 `last.json`，`GET /client/update` 的 `last_result` 带回（`{ok, from, to, message, at}`），失败时关于页显示原因；同时清理用过的替换程序、没下完的文件与不再需要的安装包。
5. 重新打开的界面按 §3 拉起新内核的守护进程并握手（§4.3）；守护进程以开机自启服务运行时由服务管理器重新拉起，若仍是旧内核，握手结果 `restart_daemon` 横条提示重启。

### 10.4 界面（三端一致，原生控件，不用 WebView）

设置 → 关于 →「更新」一节：当前版本（界面版本与后台服务版本在上方表格里）、状态行（有新版本 / 已是最新（检查时间）/ 还没有检查过 / 检查失败原因）、「检查更新」、有新版本时「下载更新」→ 下载中显示进度条、已下载 / 总大小与「取消」→「重启并安装」；不能在线安装时显示原因与「前往下载页」；版本说明（`notes`）；上次更新失败的原因；一行说明「每天自动检查一次」+「i」气泡（两边查、签名校验）。实现：macOS `Pages/UpdatePane.swift`，Windows `Pages/UpdateSection.cs`，Linux `src/pages/about.rs`；横条提示在各端主窗口的横条区。

## 11. 自测（`--selftest`）

- 每个界面程序带 `--selftest <输出目录>` 模式：用**临时数据目录**拉起真实的内核守护进程（`daemon --detach --data <临时目录>`），经本机控制通道建好示例数据（`memtest` 之类的测试驱动不在发布内核里，用 `local` 驱动指向临时目录里生成的示例文件树；示例文件由界面的自测代码写出，内容固定），依次打开每个页面（文件列表 / 图标视图、属性、传输、回收站、定时任务、存储与新建存储表单、扫码对话框（假二维码内容）、挂载与占位、远程服务器、账号、令牌、审计、设置各页、关于、菜单栏菜单、握手失败的整窗提示），**离屏**渲染成 PNG 写到输出目录，并写 `report.json`（每页是否成功、报错）。结束时停止临时守护进程并删除临时数据目录。
- 中英文对照：每页各出 `zh-CN` 与 `en` 两张（文件名 `<页>.<语言>.png`），另出深色外观一套（`<页>.<语言>.dark.png`）；`report.json` 列出每页缺失的翻译键（界面文案键在两种语言里都必须有）。
- macOS：激活策略 `.prohibited`，窗口不 `orderFront`，用 `bitmapImageRepForCachingDisplay` 取图；Windows：`RenderTargetBitmap`；Linux：Xvfb 或 `GDK_BACKEND=broadway`，`gtk::WidgetPaintable` 取图。
- 自测绝不弹窗、不截取真实屏幕、不操控用户桌面、不碰真实数据目录与真实挂载；File Provider 扩展不在自测里加载（`NSFileProviderManager` 需要已安装的 .app），扩展的映射逻辑另有单元测试（`swift test`），用假的 HTTP 响应驱动。
- 开发时不要把程序装进 /Applications、不要 `open` 启动给用户看；CI 上传自测截图与 `report.json`，有失败项即失败。

## 12. 内核为客户端提供的接口

全部只在本机控制通道上提供（Web 端上返回 403），已写进 spec §15.1：

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | /api/v1/client/hello | 版本协商（§4.3） |
| GET/POST | /api/v1/client/update?kind=&appimage= | 客户端整包升级：读状态（不联网）/ 立即检查（§10） |
| POST/DELETE | /api/v1/client/update/download | 后台下载并验签安装包 / 取消 |
| POST | /api/v1/client/update/apply | `{pid}`：启动替换程序，返回 `quit`（界面立即退出）或 `manual`（deb / rpm 命令） |
| GET | /api/v1/fp/roots | 占位根列表：`{items: [{domain_id, path, anchor, tracked_dirs, items, last_scan_at, created_at}]}`；同时启动守护进程里的占位同步服务（第一次调用任何 `/fp/*` 时启动） |
| POST | /api/v1/fp/roots | `{path}` 登记根（必须是已存在的目录），已登记时直接返回 |
| DELETE | /api/v1/fp/roots?root= | 删除根及其全部状态（标识、变更日志） |
| GET | /api/v1/fp/list?root=&path=\|id=&cursor=&limit= | 列目录（`path`、`id` 都不给为根）：`{items, next_cursor, anchor}`，第一页先扫描并开始跟踪该目录，`anchor` 只在第一页给出、取自扫描之前；按名字排序，单页上限 1000 |
| GET | /api/v1/fp/item?root=&path=\|id= | 单个条目，总是向存储重新查询，与记录不同时更新记录并写变更；`id` 未枚举过时 404 |
| GET | /api/v1/fp/changes?root=&anchor=&limit= | 自锚点以来的变更：`{changes: [{type: "update", item} \| {type: "delete", id, path}], anchor, more}`，同一条目只给最后状态；不带 `anchor` 只返回当前锚点；锚点失效 410 `sync_anchor_expired`，格式错误 400 |
| PUT | /api/v1/fp/content?root=&path=&if_version=\|if_absent=1&size=&mod_time= | 条件写入（本地修改上传 / 新建），成功返回新条目；云端版本已变 409 `conflict` 且 `detail.current` 为云端条目，云端已删除 409 且 `detail.deleted: true`。版本检查与写入之间不加锁（两个写入者几乎同时修改时以后写者为准，与网盘本身一致） |
| GET | /api/v1/fp/syncroots | Windows 同步根列表：`{items: [{id, name, source, path, created_at, connected, hydrations, uploads, pending, last_error, since, error}], supported, reason}`；第一次调用时连接已配置的同步根 |
| POST | /api/v1/fp/syncroots | `{name, source, path?}` 新建并连接（`path` 空为 `%USERPROFILE%\LemuniDrive\<name>`；名字不能含 Windows 文件名禁用字符，本机目录不能与已有的重叠）；连接失败时不保存；非 Windows 501 `not_supported` |
| DELETE | /api/v1/fp/syncroots/{id} | 断开、注销并删除配置 |
| POST | /api/v1/fp/syncroots/{id}/reconnect | 重新连接 |
| POST | /api/v1/fp/syncroots/pin | `{path, pinned}`：本机路径（文件或目录）「始终保留在此设备上」/ 取消；路径不在任何同步根里 404 |
| POST | /api/v1/fp/syncroots/free | `{path}`：释放本机路径占用的空间 |

条目（Item）：

```json
{"id": "p3f0c…", "parent_id": "root", "path": "/百度网盘/文档/a.txt", "name": "a.txt", "is_dir": false, "size": 12345,
 "mod_time": "2026-12-04T10:00:00Z", "content_version": "c1a2b…", "metadata_version": "m9f8e…",
 "hashes": {"md5": "…"}, "mime": "text/plain", "driver_id": "可选，驱动内部 ID"}
```

事件（spec §15.3）新增 `fp.changed`：`{root, domain_id, anchor}`。

实现：`internal/fileprovider`（根、跟踪目录、条目、变更日志、扫描与定期比对、条件写入），`internal/api/h_desktop.go`（路由与错误映射），引擎新增 `Engine.OnClose`（依附模块随引擎关闭）。占位同步服务在接口层第一次被调用时打开，引擎关闭时关闭；守护进程启动后不会自动开始比对，直到界面（或扩展）第一次调用 `/fp/*`——桌面客户端启动时调一次 `GET /fp/roots` 即可。

## 13. 构建、签名与仓库布局

```
lemuni-drive/
  lemuni-drive-core/            内核（客户端安装包里的 lemuni-drive-core）
  lemuni-drive-macos/           Package.swift；Sources/LemuniDrive（界面）、Sources/LemuniDriveKit（通道客户端、模型）、Tests/；
                                FileProvider/（扩展的独立 SwiftPM 包：Sources/{Kit,Extension,Main}、Shared、Tests、build.sh、
                                Info.plist 与 entitlements 模板）；scripts/make-dmg-background.swift（应用图标 Packaging/AppIcon.icns 由仓库根目录 scripts/brand/gen-brand.py 生成）
  scripts/build-macos.sh        macOS 打包（.app + DMG，签名）
  lemuni-drive-windows/         LemuniDrive.csproj（纯代码 WPF）、安装程序脚本
  lemuni-drive-linux/           Cargo.toml、打包脚本
  docs/spec.md  docs/desktop.md
```

- macOS 打包脚本在仓库根目录 `scripts/build-macos.sh`（图标与 DMG 背景生成脚本在 `lemuni-drive-macos/scripts/`）：
  - 界面：`swift build -c release --triple {arm64,x86_64}-apple-macosx13.0`（每个架构单独的构建目录）后 `lipo`；
  - 内核：`scripts/build.sh` 交叉编译 darwin/amd64 与 darwin/arm64（或 `--core-dir` 用已编好的）后 `lipo` 合成通用二进制放进 `Contents/Helpers/`；
  - 扩展：调用 `lemuni-drive-macos/FileProvider/build.sh --out <暂存目录> --version <版本> --build <构建号> --sign <扩展身份> --app-group auto`，产出已签名的 `LemuniDriveFileProvider.appex` 与两份 entitlements，`ditto` 到 `Contents/PlugIns/`；扩展的 `Info.plist` 声明 `NSExtensionPointIdentifier = com.apple.fileprovider-nonui`、`NSExtensionPrincipalClass = LemuniDriveFileProviderExtension`、`NSExtensionFileProviderDocumentGroup = <App Group>`、`LemuniDriveAppGroup`；脚本把同一个 `LemuniDriveAppGroup` 写进主程序 Info.plist；
  - 签名由内到外：内核（hardened runtime，标识符 `cn.lemonit.lemunidrive.core`）→ 扩展（App Sandbox + App Group，由 FileProvider/build.sh 签）→ 主程序（`LemuniDrive.host.entitlements`：同一个 App Group，不进沙盒）→ DMG；之后 `codesign --verify --deep --strict` 整包核对、核对两边签名里的 App Group，`spctl --assess` 只打印结果；
  - 选项：`--sign <身份>`（默认 `MACOS_SIGN_IDENTITY`；没有时自动用本机备份的固定证书 `~/.lemuni-drive-secrets/macos-codesign.p12`——与发版、Secrets `MACOS_CERT_P12` 同一张「LemuniDrive Code Signing」，导入临时钥匙串、用完删除；都没有（CI）才临时签名并打印提示。本机装给用户的包必须是这张证书，换证书会让系统权限与在线升级的签名核对失效）、`--fp-sign <身份>`（默认同 `--sign`）、`--keychain <钥匙串>`（临时导入的证书，不必加进搜索列表）、`--core-dir`、`--version`、`--no-fp`、`--no-dmg`、`--debug`、`--selftest`；
  - DMG：`LemuniDrive-<版本>-macos-universal.dmg`（HFS+、UDZO），内含 LemuniDrive.app 与指向 /Applications 的快捷方式；装了 `dmgbuild`（CI 固定 1.6.5）时再加 600×380 的浅色背景（箭头 + 一行中英文安装提示，1x/2x 合成 TIFF）、图标位置与隐藏工具栏——dmgbuild 直接写 `.DS_Store`，不经 Finder、不弹窗口；没有 dmgbuild 时退回无布局的 DMG。深色模式下 Finder 图标标签在浅色背景上的可读性没有目视确认（不允许在开发机上打开 Finder 窗口）。
- CI：`ci.yml` 的 `macos-client` 作业在 macos-26 上构建临时签名的通用 .app 与 DMG、跑 `--selftest`（报告有失败页或缺失翻译键即失败，上传截图与 `report.json`）、`swift test`（`LEMUNI_CORE` / `LEMUNI_FP_CORE` 指向包内内核，跑真实守护进程的接口冒烟与扩展集成测试）；`release.yml` 的 `client-macos` 作业用自签名证书签名后出 DMG、核对（签名、架构、版本、DMG 内的程序），交给 `release` 并入 `SHA256SUMS`。Windows、Linux 各自阶段加入。
