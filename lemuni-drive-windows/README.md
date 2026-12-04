# LemuniDrive Windows 客户端

C# WPF，.NET Framework 4.8，界面全部用代码构建（不含需要编译的 XAML），Windows 10 1709 起，x64 与 ARM64 原生运行（AnyCPU，同一个 `LemuniDrive.exe`）。契约见 [docs/desktop.md](../docs/desktop.md)。

- 界面只经命名管道 `\\.\pipe\lemuni-drive-<SID>` 上的 HTTP/1.1 调用守护进程（同目录的 `lemuni-drive-core.exe`，连不上时以 `daemon --detach` 拉起；连接后核对管道服务端属于当前用户）；不读写数据库、不直接调用驱动。
- 页面与 Web / macOS 一一对应：文件、传输、回收站、定时任务、存储（驱动表单通用渲染、扫码 / 设备码 / 粘贴 / 内嵌官方登录页）、挂载与系统级占位、远程服务器与「管理服务器」、账号与授权、MCP 令牌与接入片段、审计、设置（通用 / 内核 / 对外服务与初始化向导）、关于。另有托盘图标、单实例、开机启动、命令行工具（`bin\lemuni-drive.cmd` 加入用户 PATH）。
- 布局（docs/desktop.md §6.1，2026-12-04 起）：主窗口侧栏只有位置（全部文件、各存储、各远程服务器、添加存储）与文件（传输、回收站、定时任务），底部齿轮打开设置窗口；存储管理、挂载与系统级占位、远程服务器、对外服务、账号、MCP 令牌、审计、高级、关于都在设置窗口（左侧分类列表）里。
- 存储表单（docs/desktop.md §6.1.1）：登录方式下拉右边同一行是登录按钮（扫码登录 / 打开官方登录页 / 粘贴 Cookie / 粘贴令牌 / 设备码授权 / 授权）与状态（未登录 / 已登录：账号 / 需要重新登录）；`from_auth` 字段不画输入框；「i」悬停提示、点击弹出说明，没有说明的字段不画「i」。
- 内嵌官方登录页用 WebView2（每次登录用临时 UserDataFolder，结束后删除；`CookieManager.GetCookiesAsync("")` 读含 HttpOnly 的 Cookie；`ExecuteScriptAsync` 的结果再 JSON 解码一次）。
- 系统级占位：守护进程实现 Cloud Files 同步根（内核 `internal/placeholder`），界面用 `StorageProviderSyncRootManager` 注册资源管理器导航窗格入口（docs/desktop.md §9.3）。

## 目录

```
LemuniDrive/
  App/        入口、生命周期、主窗口、托盘与单实例、全局状态
  Core/       JSON、命名管道 HTTP、接口客户端、事件流、守护进程控制、驱动表单、二维码、文案
  Theme/      配色（浅色 / 深色跟随系统）、控件模板、图标（Segoe Fluent Icons / MDL2）
  Controls/   基础控件（按钮、表单、表格、对话框）
  Pages/      各页面与对话框
  Platform/   同步根外壳注册、内嵌登录页、开机启动与命令行工具
  SelfTest/   --selftest 离屏渲染
Tests/        纯逻辑单元测试（任意系统 dotnet run）
installer/    Inno Setup 脚本（内置 WebView2 运行库引导程序与 WinFsp）
scripts/      make-icon.swift（由 Web 的 favicon.svg 生成 .ico）
```

## 构建

```sh
scripts/build-windows.sh --test                      # 只跑单元测试（macOS / Linux 也可以）
scripts/build-windows.sh --arch x64                  # 编译内核与界面并组装（macOS / Linux 装了 .NET SDK 也可以）
scripts/build-windows.sh --installer --selftest      # 在 Windows（Git Bash）上出安装包并自测
```

本机多个构建并行时外面套 `scripts/heavy.sh`。自测输出 `<页>.<语言>[.dark].png` 与 `report.json`；`LEMUNI_SELFTEST_SYNCROOT=1` 时另外实测一次同步根注册（改变系统状态，只在 CI 上打开）。
