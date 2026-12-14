# LemuniDrive Windows 客户端

C# WPF，.NET Framework 4.8，界面全部用代码构建（不含需要编译的 XAML），Windows 10 1709 起，x64 与 ARM64 原生运行（AnyCPU，同一个 `LemuniDrive.exe`）。契约见 [docs/desktop.md](../docs/desktop.md)。

- 界面只经命名管道 `\\.\pipe\lemuni-drive-<SID>` 上的 HTTP/1.1 调用守护进程（同目录的 `lemuni-drive-core.exe`，连不上时以 `daemon --detach` 拉起；连接后核对管道服务端属于当前用户）；不读写数据库、不直接调用驱动。
- 页面与 Web / macOS 一一对应：文件、传输、回收站、定时任务、存储（驱动表单通用渲染、扫码 / 设备码 / 粘贴 / 内嵌官方登录页）、挂载与系统级占位、远程服务器与「管理服务器」、账号与授权、MCP 令牌与接入片段、审计、设置（通用 / 内核 / Web 端与初始化向导）、关于。另有托盘图标、单实例、开机启动、命令行工具（`bin\lemuni-drive.cmd` 加入用户 PATH）。
- 布局与视觉（docs/design.md，2026-12-05 起）：设计令牌（浅色 / 深色）、强调色五种加跟随系统、密度舒适 / 紧凑，都在设置 →「外观」里改，立即生效。主窗口侧栏（宽 248）是「存储」卡片（品牌色方块、名称、容量条或「N 个存储桶」、需要重新登录徽标，末尾虚线「添加存储」）与「活动」（传输、回收站、定时任务），底部身份与齿轮；没有「全部文件」。主区是标签栏 + 一个或两个浏览窗格（Ctrl+\ 左右分屏，有焦点的窗格顶部一条强调色线）+ 右下角传输浮层；点侧栏的存储回到它上次打开的目录，Ctrl 点击在新标签打开；关闭重开恢复全部标签。存储管理、挂载与系统级占位、远程服务器、Web 端、账号、MCP 令牌、审计、高级、关于都在设置窗口（左侧分类列表）里。
- 文件视图（docs/design.md §3、§6）：卡片视图（缩略图区 4:3，图片显示缩略图，文件夹为强调色文件夹，其他文件为按类型着色的标签；卡片宽 96–240 用滑块、Ctrl + 滚轮或 Ctrl + 加减号连续调；只为可见的行建卡片）与列表视图（点表头排序、拖表头边线调列宽、右键表头选列、斑马纹、行高随密度），Ctrl+1 / Ctrl+2 切换；每个目录记住自己的视图、排序与卡片大小。读过的目录先显示上次内容再后台刷新，没读过的显示骨架与「正在读取」，超过 10 秒提示网盘响应慢并可取消；失败与空目录在内容区内就地显示。账号型存储（cos_account 等）进去第一层是存储桶（地域、存储类别、创建时间）。
- 复制粘贴与拖放（docs/design.md §7）：Ctrl+C / Ctrl+X / Ctrl+V，存储之间走 /fs/copy、/fs/move（跨存储转传输任务）；复制到资源管理器用虚拟文件（CFSTR_FILEDESCRIPTORW + CFSTR_FILECONTENTS，粘贴时才按需从存储读取，文件夹递归展开；剪贴板数据对象放在专用 STA 线程上，下载再慢也不卡界面）；资源管理器复制或拖入的文件读 CF_HDROP 走 upload 任务；拖出到资源管理器同样是虚拟文件，两个窗格之间拖动为复制（按住 Alt 为移动）；同名时「替换 / 保留两者 / 跳过」，可对其余项同样处理。
- 删除（docs/spec.md §8.3「删除确认」）：右键菜单、Delete 键、多选的文字都是「删除」；先调 /fs/delete-info，再弹确认框：「移到回收站」（默认）、「彻底删除」（危险色）、「取消」，回收站关闭时只有「彻底删除」，没有 purge 权限时没有「彻底删除」；有 LemuniDrive 模拟回收站（.lemuni-trash）的条目时「移到回收站」说明旁有矢量绘制的 i，悬停显示、点击展开说明（多个存储方式不同时点名最多 3 个存储）；取说明失败时两个按钮都给、不显示 i。Shift+Delete 打开同一个确认框，默认焦点在「彻底删除」。显示方案在 Core/DeleteLogic.cs（有单元测试）。
- 打开分享链接（docs/spec.md §8.4）：窗格顶栏的链接按钮、「更多」菜单与 Ctrl+Shift+O；在文件窗格按 Ctrl+V 粘贴的文字是分享链接时（先调 /shares/parse，只解析文本不联网）也会弹出。对话框里输入链接与提取码（文字里的提取码就地识别显示，没有改动时由内核自己识别，不随请求重复发送），显示网盘与分享信息；带三态勾选框的目录树逐级展开按需加载（/shares/inspect，depth 1），分页「加载更多」，全选与已选数量 / 大小；目标位置默认是同网盘第一个可写存储（can_save_to）上次转存的目录，可选任意存储任意目录，目标不是同一网盘时显示中转提示与中转存储；同名策略；「转存」调 /shares/save 建 share_save 任务后关闭并展开传输浮层。需要提取码 / 提取码错误 / 已失效 / 需要人工验证（「在浏览器打开」）/ 不支持的网盘 / 没有已登录的同网盘存储（「添加存储」）/ 限流 / 存储登录失效都在对话框内显示。勾选逻辑在 Core/ShareLogic.cs（有单元测试）。
- 访问链接与我的分享（docs/spec.md §8.5）：文件菜单按驱动在 /drivers 声明的 links 出入口——声明 `public_link` 的存储里，单选文件「生成访问链接…」、单选目录「导出访问链接…」；声明 `share` 的「分享…」（原对话框）；远程服务器下的存储按它在服务器那边的驱动 ID 查驱动表（没列过 /服务器 时进目录后补列一次）；驱动表没有 links 字段（旧内核）时只给「分享…」。「生成访问链接」：公共读 / 私有读 / 权限未知标签（未知与目录时「i」说明），域名下拉（类别名 · 主机，note 进「i」），「带签名（限时）/ 不带签名（永久）」分段（公共读默认不带签名；域名不能签名时置灰并说明），有效期 10 分钟到 1 年加自定义（数字 + 分钟 / 小时 / 天，按 max_expires_seconds 过滤与校验，默认 1 小时，记在 ui.json 的 link_expiry），「下载时作为附件」；生成后显示可选中的地址、过期时间、复制与二维码，不带签名且私有读时警告，改了选项收起结果要重新生成；warnings 以小字列在底部。「导出访问链接」另有格式（文本 / CSV）与「包括子文件夹」，点「导出」后选保存位置，流式写入文件，读 X-Lemuni-Truncated / X-Lemuni-Count 提示数量与截断。「我的分享」在侧栏「活动」分组（有声明 share 的存储时才出现）：GET /shares 的 {items, errors}，名称（多项「等 N 项」）、存储、创建时间、过期时间（永久有效）、提取码，复制链接（「链接：… 提取码：…」）、取消分享（确认框）、在文件中显示，列出失败的存储在列表顶部提示。审计页给 link.public、link.public_export 显示中文 / 英文动作名。判断规则在 Core/LinkLogic.cs（有单元测试）。
- 存储表单（docs/desktop.md §6.1.1）：登录方式下拉右边同一行是登录按钮（扫码登录 / 打开官方登录页 / 粘贴 Cookie / 粘贴令牌 / 设备码授权 / 授权，按内核的 AuthInfo.mode_actions 决定，旧内核没有时按方式名推断）与状态（未登录 / 已登录：账号 / 需要重新登录）；编辑时换了登录方式可以直接登录（login/start 带上未保存的配置，旧内核仍需先保存）；`from_auth` 字段不画输入框；「i」悬停提示、点击弹出说明，没有说明的字段不画「i」。
- 在线播放（docs/spec.md §15.6）：双击、Enter、空格预览音视频文件或右键「在线播放」打开播放窗口（Pages/PlayerWindow.cs），不先下载整份文件。POST /fs/play 取原画与网盘转码流（HLS）；本机用 url，管理远程服务器时用 path 拼服务器地址。播放器是 WebView2 里的 video 元素（WPF MediaElement 不能播 HLS）：运行库原生能播 HLS 时直接播，否则按需加载嵌入程序集的 hls.js 精简版（经 MediaSource）；页面与 hls.js 都挂在播放地址的同源下（WebResourceRequested 返回）。媒体错误先自动恢复一次。默认选流：mp4 / mov / webm / mp3 / m4a / flac 等直接播原画，mkv 有转码流时用默认档，其余用转码流默认档，都没有时提示不能在线播放并给「下载」；播放失败时显示内核返回的错误说明并可改选原画 / 默认档。控制条：播放暂停、进度、音量、倍速 0.5–2、清晰度、全屏（无边框最大化）、画中画（置顶小窗）。选流规则在 Core/PlayLogic.cs（有单元测试）。
- 缩略图：卡片视图的图片与视频先取 /fs/thumb?size=small，没有时图片再读原图缩小；图片预览先显示 /fs/thumb?size=large 再换原图。
- 内嵌官方登录页用 WebView2（每次登录用临时 UserDataFolder，结束后删除；`CookieManager.GetCookiesAsync("")` 读含 HttpOnly 的 Cookie；`ExecuteScriptAsync` 的结果再 JSON 解码一次）。
- 系统级占位：守护进程实现 Cloud Files 同步根（内核 `internal/placeholder`），界面用 `StorageProviderSyncRootManager` 注册资源管理器导航窗格入口（docs/desktop.md §9.3）。

## 第三方组件

- [hls.js](https://github.com/video-dev/hls.js) 1.7.4 精简版（`LemuniDrive/ThirdParty/hlsjs/hls.light.min.js`，嵌入程序集），Apache License 2.0，Copyright (c) 2017 Dailymotion；许可随程序发布在 `Resources\licenses\hls.js-LICENSE.txt`。
- Microsoft.Web.WebView2、Microsoft.Windows.SDK.Contracts（NuGet，微软）。

## 目录

```
LemuniDrive/
  App/        入口、生命周期、主窗口、托盘与单实例、全局状态
  Core/       JSON、命名管道 HTTP、接口客户端、事件流、守护进程控制、驱动表单、二维码、文案
  Theme/      配色（浅色 / 深色跟随系统）、控件模板、图标（Segoe Fluent Icons / MDL2）
  Controls/   基础控件（按钮、表单、表格、对话框）
  Pages/      各页面与对话框
  Platform/   同步根外壳注册、内嵌登录页、开机启动与命令行工具
  ThirdParty/ 嵌入程序集的第三方脚本（hls.js）
  SelfTest/   --selftest 离屏渲染
Tests/        纯逻辑单元测试（任意系统 dotnet run）
installer/    Inno Setup 脚本（内置 WebView2 运行库引导程序与 WinFsp）
scripts/      （应用图标 LemuniDrive.ico 由仓库根目录 scripts/brand/gen-brand.py 生成）
```

## 构建

```sh
scripts/build-windows.sh --test                      # 只跑单元测试（macOS / Linux 也可以）
scripts/build-windows.sh --arch x64                  # 编译内核与界面并组装（macOS / Linux 装了 .NET SDK 也可以）
scripts/build-windows.sh --installer --selftest      # 在 Windows（Git Bash）上出安装包并自测
```

本机多个构建并行时外面套 `scripts/heavy.sh`。自测输出 `<页>.<语言>[.dark].png` 与 `report.json`（含卡片视图大中小、列表与紧凑列表、搜索、空目录、分屏、多标签、加载骨架与慢速提示、失败、存储桶卡片与列表、海蓝强调色、外观设置页、同名冲突对话框、删除确认框（自带回收站 / 模拟回收站说明展开 / 多个存储方式不同 / 回收站已关闭）、打开分享链接的加载 / 目录树 / 已选 / 跨网盘 / 需要提取码 / 已失效 / 不支持 / 人工验证 / 匿名浏览、生成访问链接的默认 / 结果与二维码 / 私有读不带签名警告 / 公共读 CDN 域名 / S3 手填域名不能签名 / 有效期超限、导出访问链接与截断提示、三份右键菜单的入口规则、我的分享（含列出失败提示），接口用固定数据）；`LEMUNI_SELFTEST_SYNCROOT=1` 时另外实测一次同步根注册（改变系统状态，只在 CI 上打开）。
