# LemuniDrive 鸿蒙端（HarmonyOS NEXT，手机、折叠屏、平板）

ArkTS + ArkUI 原生应用（状态管理 V2），Bundle 名 `cn.lemonit.lemunidrive`，API 12（HarmonyOS 5.0.0）起。
内核是同一份 Go 内核，编成 c-shared 的 `libLemuniDriveCore.so`，经 NAPI 适配层 `liblemunidrive_napi.so` 在 App 进程里运行
（绑定层见 `lemuni-drive-core/mobile/README.md`，契约见 `docs/spec.md` §14.3）。界面调用的就是 `/api/v1` 接口，身份是本机所有者，
不监听端口；打开「对外服务」后才监听网络。

## 功能

与安卓端、桌面端同一份功能清单（`docs/desktop.md` §6.2，去掉手机上没有的挂载、账号、审计、定时任务）：

- **文件**：根目录列出全部存储与远程服务器；目录浏览（面包屑、列表 / 图标视图、排序、下拉刷新、分页加载）、文件名搜索（`/fs/find`）、
  长按多选；新建文件夹、上传（系统文件选择器 / 图库，流式分块上传）、保存到本机（系统「另存为」，流式下载）、分享给其他应用（系统分享面板）、
  改名、复制 / 移动到（跨存储自动转为传输任务）、删除进回收站、属性（服务端哈希、直链 / 预签名地址）、网盘原生分享链接；
  预览：图片、视频、音频在应用内，文本 / Markdown / 代码读前 1 MiB 等宽显示（HTML、SVG 一律按文本），PDF 与 Office 文档交给系统预览。
- **传输**：本机上传下载与内核传输任务，进行中 / 已完成 / 失败，速度、剩余时间，取消、重试、打开所在位置（事件流推送进度）。
- **回收站**：按存储筛选、还原（重名自动改名）、永久删除、到期时间。
- **存储**（在「设置」里）：状态（需要重新登录的醒目标记）、添加 / 编辑（驱动表单按 `/drivers` 的字段声明通用渲染，密钥只写不读，改了端点必须重填密钥）、
  测试连接、重新登录、删除。表单规则（`docs/desktop.md` §6.1.1、`docs/drivers.md` §3.3）：登录方式下拉右边同一行是登录按钮
  （扫码登录 / 打开官方登录页 / 粘贴 Cookie / 粘贴令牌 / 设备码授权 / 授权），按钮右边是状态（未登录 / 已登录：<账号> / 需要重新登录，
  窄屏时状态在下一行）；`from_auth` 字段（Cookie、令牌、账号名）不画输入框，粘贴类方式在登录步骤里粘贴；每个字段的说明在标签旁的「i」气泡里
  （英文界面用 `help_en`），没有说明的字段不显示「i」；授权码登录的输入步骤带地址时有「打开授权页」按钮（系统浏览器）。
  交互授权：二维码（ArkUI `QRCode` 画）、设备码、粘贴 Cookie / 令牌、**内嵌官方登录页**（本端支持，`webview_modes` 照常显示）。
- **内嵌官方登录页**（`docs/drivers.md` §3.2）：ArkWeb `Web` 组件开无痕模式，登录前后 `clearAllCookiesSync(true)`；
  不注入脚本、不自动填写或点击，只执行步骤给的只读 `success_js`；每次页面加载完成后与每秒检查一次，按 `cookie_urls`
  （为空时按 `cookie_domains`、`success_cookies` 的域名）用 `fetchCookieSync(url, true)` 读 Cookie；成功后依次打开 `after_urls`，
  只收集 `cookie_domains` 内的 Cookie 经 `/login/poll` 交给内核；顶部显示当前域名与 HTTPS 状态；第三方登录的跳转与 `window.open`
  在同一个视图里打开，允许第三方 Cookie。凭据只在内存里，不写日志、不落盘。
- **远程服务器**（spec §11）：添加（可扫码填地址；明文 http 二次确认）、重新登录、删除、进入「管理服务器」模式（请求经 `/remotes/{id}/proxy` 转发）。
- **MCP 令牌**：按存储路径授权、管理与永久删除开关、有效期；令牌只显示一次，附 Claude Code / Cursor / Codex 接入配置；吊销。
- **对外服务**：开关、监听地址、对外地址、可信反向代理、明文 HTTP 与只允许私有网段；第一次打开前在本机初始化管理员并绑定两步验证（显示恢复码）。
- **设置**：内核设置（时区、回收站天数、传输并发、普通账号能否添加存储）；语言（跟随系统 / 中文 / English）、清除预览缓存；深浅色跟随系统。
- **关于**：应用与内核版本、平台、数据目录、源代码与许可证。

布局（`docs/desktop.md` §6.1，管理功能收进「设置」）：主界面只有文件、传输、回收站；存储、远程服务器、对外服务、MCP 令牌、通用设置、关于都在「设置」里。
窗口宽度 < 600vp（手机竖屏、折叠屏折叠）用底部标签栏（文件、传输、回收站、设置），「设置」页按分组列出各分类；
≥ 600vp（折叠屏展开、平板、分屏）用左侧栏（位置：全部文件、每个存储与远程服务器（长按：重新登录 / 编辑 / 在设置中管理）、添加存储；
文件：传输、回收站；底部：当前身份与齿轮）+ 右侧内容，点齿轮进入设置，侧栏换成设置分类列表，左上角返回；
存储卡片按断点 1 / 2 / 3 列（`GridRow`），图标视图按宽度自动定列数；表单在手机上是子页面，宽屏上是居中面板。折叠、旋转、分屏时随窗口尺寸切换。

安全：内核主密钥放在系统关键资产存储（Asset Store），以 `master_key` 交给内核，数据目录里不留 `master.key`（关键资产存储不可用时退回内核默认做法并记住）；
存储凭据由内核字段级加密保存；本 App 不把任何凭据写进日志或偏好设置。

## 目录

| 路径 | 内容 |
| --- | --- |
| `entry/src/main/ets/core/` | 内核调用（`Api.ets`，含管理代理与错误归类）、接口类型、驱动表单逻辑（`DriverForm.ets`，与 Web 的 `lib/driverForm.ts` 同规则）、内嵌登录页逻辑（`WebLogin.ets`）、格式化、文案（`I18n.ets`、`Strings.ets`）、主密钥（`MasterKey.ets`） |
| `entry/src/main/ets/model/` | 全局状态（内核启停、断点、导航、事件分发、对话框）、文件页状态、传输（流式上传下载）、系统文件操作（选择器、分享、预览） |
| `entry/src/main/ets/views/` | 各页面；`storages/` 下是存储编辑、交互授权与 ArkWeb 官方登录页 |
| `entry/src/main/ets/components/` | 图标、按钮、表单控件、面板、提示条 / 对话框 / 操作菜单 |
| `entry/src/main/ets/theme/` | 颜色与字号（与 Web 同一套取值）、图标路径（`Icons.ets`，由 Web 的图标生成） |
| `scripts/` | `build.sh` 一键出包、`test.sh` 本机检查、`check-i18n.py` 文案检查、`test-logic.js` 纯逻辑单元测试、`gen-icons.py` 生成图标与应用图标 |

NAPI 类型声明直接引用 `lemuni-drive-core/mobile/harmony-napi/types/liblemunidrive_napi`（`entry/oh-package.json5`），不复制。

## 构建

需要 DevEco Studio（自带 HarmonyOS SDK、hvigor、ohpm、node、hdc，不用加 PATH，见 `scripts/env.sh`）与 Go 1.26（编内核）。

```bash
scripts/build.sh debug          # 内核 .so（没有时自动编）→ 依赖 → HAP，产物在 out/
scripts/build.sh release --core # 重新编内核 .so 再出包
scripts/test.sh --build         # 文案检查 + 纯逻辑单元测试 + 编译
```

内核 .so 由仓库根的 `scripts/build-mobile-harmony.sh` 生成到 `dist/mobile/harmony/arm64-v8a/`，`build.sh` 复制到 `entry/libs/arm64-v8a/`（不入库）。
重型步骤（Go 编译、hvigor）经仓库根的 `scripts/heavy.sh` 串行执行。只支持 arm64-v8a 真机（没有 x86_64 模拟器版内核）。

### 签名（装真机必须）

用 DevEco Studio 打开本目录，File > Project Structure > Project > Signing Configs 勾选「Automatically generate signature」（华为账号）。
它会把签名写进 `build-profile.json5`：把其中 `signingConfigs[0]` 的 `type` 与 `material` 挪到本目录的 `signing.local.json`（不入库）：

```json
{ "type": "HarmonyOS", "material": { "certpath": "...", "keyAlias": "debugKey", "keyPassword": "...", "profile": "...", "signAlg": "SHA256withECDSA", "storeFile": "...", "storePassword": "..." } }
```

再把 `build-profile.json5` 的 `signingConfigs` 恢复成 `[]`。构建时 `hvigorfile.ts` 读这个文件注入签名（也可以用环境变量
`LEMUNIDRIVE_OHOS_SIGNING` 指向同格式文件）。没有签名时 `build.sh` 输出未签名的 HAP（`out/*-unsigned.hap`，只用于检查编译）。

装到 hdc 连着的设备并打开：

```bash
scripts/build.sh debug --install
```

日志：`hdc shell hilog -x | grep LemuniDrive`。内核数据目录在应用沙箱 `files/lemuni-drive`。

## 已知限制与待真机确认

- **内核 .so 能否加载**：Go c-shared 在 linux/arm64 上有 initial-exec TLS 重定位，标准 musl 的 dlopen 会拒绝；鸿蒙的 musl 是否放宽要真机确认
  （绑定层 README「HarmonyOS 已知风险」）。加载失败时 App 显示「内核没有启动」与原因，不会闪退。
- `fetchCookieSync` 是否包含 HttpOnly Cookie 需要真机确认（预期包含，读的是内核 Cookie 库）；百度 BDUSS、阿里云盘令牌都依赖它。
- 对外服务只在 App 运行时可用：手机上没有常驻后台服务，传输任务在 App 被系统冻结时会暂停，回到前台继续。
- 系统「文件管理」接入（FileAccessExtension）属于后续阶段。
