# LemuniDrive · Linux 图形客户端

Rust + GTK 4（gtk4-rs，最低 GTK 4.6：Ubuntu 22.04、Debian 12、Fedora 36 起），x86_64 与 aarch64。契约见 `docs/desktop.md`，内嵌官方登录页见 `docs/drivers.md` §3.2。

界面只经本机控制通道（`<数据目录>/daemon.sock` 上的 HTTP/1.1）调用守护进程 `lemuni-drive-core`，与 Web、命令行、MCP 用同一套接口；守护进程不是界面的子进程，界面退出后挂载、定时任务、Web 端照常运行。

## 目录

| 路径 | 内容 |
|---|---|
| `kit/` | 纯逻辑（不依赖 GTK，任何系统上都能 `cargo test`）：设计令牌与样式表生成（`design`）、文件浏览逻辑（`browse`：文件类型、每个目录的视图、标签页会话、剪贴板格式）、通道客户端（流式上传下载、断点续传、取消）、事件流（SSE 解析与 2 秒重连）、数据目录与拉起守护进程、`daemon.lock`、握手、驱动表单规则、MCP 接入片段、文案表、格式化、二维码、内嵌登录页的成功判定与 Cookie 筛选、分享链接的提取码识别与目录树勾选（`sharelink`）、访问链接的有效期档位与校验、驱动链接能力、分享名称与复制文案（`publink`） |
| `src/` | 主程序 `LemuniDrive`（界面按 `docs/design.md`，全部是 GTK 4 原生控件，不用 WebView）：`window.rs` 主窗口（侧栏存储卡片、活动、身份与设置；横条）、`pages/files.rs` 标签页（GtkNotebook）与分屏（GtkPaned）、`pages/pane.rs` 浏览窗格（卡片 / 列表视图、排序与列、加载骨架与缓存、空与失败状态）、`pages/cards.rs` 卡片与缩略图、`clip.rs` 与文件管理器互通的复制粘贴、`pages/appearance.rs` 设置 → 外观、`theme.rs` 设计令牌生成的样式与深浅色 / 强调色、`settings_window.rs` 设置窗口（存储、挂载、远程服务器、Web 端、账号、令牌、审计等管理功能，docs/desktop.md §6.1）、`pages/` 各功能页、`login.rs` 扫码 / 设备码 / 粘贴 / 内嵌登录页、`shareopen.rs` 打开分享链接（spec §8.4：解析、带勾选的目录树、转存与跨网盘中转提示）、`publink.rs` 访问链接（spec §8.5：文件菜单按驱动的 `links` 出现「生成访问链接…」「导出访问链接…」「分享…」，生成与导出对话框）、`pages/shares.rs` 我的分享（侧栏「活动」，只有存在支持分享的存储时出现）、`transfers.rs` 界面里的上传下载、`preview.rs` 内置预览、`tray.rs` 托盘（StatusNotifierItem + dbusmenu，zbus）、`selftest.rs` 离屏自测 |
| `webview/` | 登录页辅助程序 `lemuni-drive-webview`（WebKitGTK 6.0，GTK 4） |
| `webview41/` | 同一个辅助程序的 WebKitGTK 4.1 版 `lemuni-drive-webview41`（GTK 3），没有 6.0 的系统上用 |
| `packaging/` | 菜单项、AppStream 元数据、图标、RPM 描述 |
| `scripts/check-anywhere.sh` | 没有 GTK 的机器（例如 macOS）上做类型检查：假的 pkg-config 版本 + `cargo check --target x86_64-unknown-linux-gnu` |

内嵌登录页放在独立的辅助程序里：GTK 3 与 GTK 4 不能在同一个进程里，WebKitGTK 6.0 也不是每个发行版都有。主程序按「6.0 版 → 4.1 版」的顺序找同目录的辅助程序并用 `--probe` 确认依赖库能加载，有可用的才在请求里声明 `X-Lemuni-Client-Caps: webview`。辅助程序每次用全新的临时会话，判定登录成功后把 Cookie（含 HttpOnly）/ 脚本结果以一行 JSON 写到标准输出交给主程序，主程序原样提交 `…/login/poll`；凭据不写日志、不落盘，程序不自动填写或点击页面上的任何东西。

## 构建与测试

```sh
# 任何系统：纯逻辑单元测试
(cd lemuni-drive-linux && scripts/heavy.sh cargo test -p lemuni-kit)     # 在仓库根目录运行 scripts/heavy.sh
# 没有 GTK 的机器：整个工作区类型检查 / clippy
lemuni-drive-linux/scripts/check-anywhere.sh [clippy]
# Linux（装好 libgtk-4-dev，可选 libwebkitgtk-6.0-dev / libwebkit2gtk-4.1-dev、xvfb、dpkg-dev、rpm、squashfs-tools）：
scripts/build-linux-gui.sh --selftest            # 编译、Xvfb 离屏自测、deb / rpm / AppImage → lemuni-drive-linux/dist/
```

开发时可以用 `LEMUNI_CORE` 指定内核、`LEMUNI_DATA_DIR` 指定数据目录、`LEMUNI_WEBVIEW` 指定登录页辅助程序。

## 安装包

- deb / rpm：程序在 `/opt/lemuni-drive/`，另建 `/usr/bin/lemuni-drive`（命令行工具，指向内核）与 `/usr/bin/LemuniDrive`；依赖 GTK 4.6+，推荐 fuse3 与 WebKitGTK（6.0 或 4.1）。
- AppImage：同一套文件，使用系统的 GTK 4（不打包 GTK）。AppImage 每次运行路径不同，不能装成后台服务开机自启。

## 自测

`LemuniDrive --selftest <目录>`：临时数据目录里拉起真实内核、建示例数据（local 驱动指向自测写出的文件树），依次打开各页面与对话框，
中英文 × 浅色 / 深色各出一张 PNG，写 `report.json`（失败项、缺失与未登记的翻译键）。只在 Xvfb 之类的虚拟显示上运行，不碰真实数据目录与界面偏好。
