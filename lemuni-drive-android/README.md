# LemuniDrive 安卓 App（lemuni-drive-android）

Kotlin + Jetpack Compose，minSdk 26（Android 8.0），包名 `cn.lemonit.lemunidrive`。内核以 gomobile 绑定层 AAR 嵌进 App 进程
（docs/spec.md §14.3），界面经进程内调用使用同一套 `/api/v1`，身份为本机所有者；不监听端口、不建 socket，
只有用户在「Web 端」里打开后才监听网络。

## 功能

主界面只用来「用」存储：文件、传输、回收站；「管」的功能（存储、远程服务器、Web 端、MCP 令牌与 AI 接入、通用、高级、关于）
都收进「设置」（docs/desktop.md §6.1）。

| 页 | 内容 |
|---|---|
| 文件 | 按 docs/design.md 的现代卡片式界面（见下「界面」）：侧栏存储卡片（没有「全部文件」）、卡片 / 列表两种视图、每个目录记住视图排序与卡片大小、加载骨架与缓存先显后刷、失败与空状态、平板与折叠屏左右分屏、应用内复制 / 剪切 / 粘贴、与系统分享互通；上传（系统文件选择器，可多选）、下载到「下载/LemuniDrive」、预览（图片、视频、音频、PDF、文本）、用其他应用打开、新建文件夹、重命名、复制 / 移动到（跨存储自动转为内核传输任务）、删除进回收站、搜索（`/fs/find`） |
| 打开分享链接 | docs/spec.md §8.4：文件页菜单 / 宽屏顶栏按钮 / 接键盘 Ctrl+Shift+O；Ctrl+V 时应用内剪贴板为空且系统剪贴板是分享链接也会打开（先调 `/shares/parse`，不联网）；其他应用分享进来的文字（`ACTION_SEND text/plain`）含链接时直接打开。手机是全屏页，平板 / 折叠屏展开是对话框。链接与提取码（本地识别只为显示，用户改过才作为显式提取码提交）、多链接切换、分享信息、带三态勾选框的目录树（逐级展开按需加载、分页加载更多、取消整目录里的一项时先读完该目录再拆成兄弟项、同目录全勾自动合并）、已选数量与大小、目标位置（页内选择器；默认同网盘第一个 `can_save_to` 存储上次转存的目录）、跨网盘中转提示与中转存储、冲突策略；转存后进传输页（任务 `share_save`）。错误（需要 / 错误提取码、已失效、人工验证（在浏览器打开）、不支持的网盘、没有同网盘登录存储（引导添加））都在页内显示。剪贴板只在用户点「从剪贴板粘贴」或按 Ctrl+V 时读。逻辑 `ui/shares/ShareBrowser.kt`（JVM 单元测试），界面 `ui/shares/ShareSavePage.kt` |
| 传输 | 本机上传下载与内核传输任务，进行中 / 已结束；取消、重试、打开下载好的文件；前台服务通知显示总进度 |
| 回收站 | 还原（同名自动改名）、永久删除、删除时间与到期时间 |
| 访问链接 | docs/spec.md §8.5：驱动声明 `public_link`（对象存储）时，文件菜单 / 单选底部栏有「生成访问链接…」（文件）与「导出访问链接…」（目录）；远程服务器下的存储按远程那边的驱动 ID 查 `/drivers`，旧服务器（驱动表没有 `links`）不出现。生成：权限标签（公共读 / 私有读 / 权限未知 +「i」）、域名下拉（类别名 · 主机，`note` 进「i」）、带签名（限时）/ 不带签名（永久）分段（默认按公共读与否；域名不能签名时置灰并说明）、有效期档位与自定义（按 `max_expires_seconds` 过滤与校验，默认 1 小时，记住上次选择）、下载时作为附件；结果显示地址、过期时间、复制、分享到…（系统分享）、二维码，不带签名且私有读时警告，`warnings` 列在底部。导出：同上 + 文本 / CSV + 包括子文件夹，结果写进缓存后「分享到…」或「保存到文件」（存储访问框架），截断时提示。界面 `ui/links/PublicLinkDialogs.kt`，逻辑 `logic/PublicLinks.kt` |
| 我的分享 | 侧栏「活动」分组（手机在抽屉里），只有本机存储里有驱动声明 `share` 时出现：`GET /shares` 的分享列表（名称、存储、创建时间、到期或「永久有效」、提取码），复制链接（「链接：… 提取码：…」）、取消分享（确认框）；`errors` 在顶部提示。`ui/shares/MySharesScreen.kt`。安卓端没有「创建分享」对话框，菜单里的「分享」仍是系统分享（发文件给其他 App），不按驱动能力隐藏 |
| 设置 → 外观 | 强调色（柠檬绿、海蓝、靛紫、珊瑚橙、石墨，Android 12 起可跟随系统取色）、外观（跟随系统 / 浅色 / 深色）、密度（舒适 / 紧凑）、默认视图与默认卡片大小、显示隐藏文件、显示文件扩展名；改动立即生效 |
| 设置 → 存储 | 列表与状态（账号名、需要重新登录醒目标记）、添加（选驱动 → 按 `/drivers` 字段声明通用渲染表单）、编辑（密钥只写不读，改端点必须重输密钥）、测试、重新登录、停用、删除。表单规则见下 |
| 交互登录 | 扫码（ZXing 生成二维码；内容是网址时可「在对应应用中打开」，因为手机扫不了自己屏幕）、设备码、粘贴 Cookie / 令牌（input 步骤）、内嵌官方登录页（webview 步骤，见下） |
| 设置 → 远程服务器 | 添加（地址、账号、密码、两步验证码；明文 http 需确认）、重新登录、删除 |
| 设置 → MCP 令牌与 AI 接入 | 新建（存储路径 + 权限、manage、purge、有效期；只显示一次）、吊销；创建后给 Claude Code / Cursor / Codex 的接入片段 |
| 设置 → Web 端 | 开关（首次打开走初始化：管理员 + 两步验证 + 恢复码）、监听地址、对外地址、受信任反向代理、明文 HTTP（红色警告）与只允许私有网段；开着时前台服务保活并常驻通知 |
| 设置 → 通用 / 高级 | 通用：预览缓存、语言与通知（跳系统设置）；高级：内核设置（回收站天数、并发、时区、日志级别、允许账号添加存储） |
| 设置 → 关于 | 应用与内核版本、数据目录、许可证、源代码与版本发布地址 |
| 系统文件选择器 | `DocumentsProvider`：一个根「LemuniDrive」，文档 ID 即统一路径；读用 `openProxyFileDescriptor` 按 Range 随机读取（不先整份下载），写（w）流式上传，读写（rw）先下载到缓存、关闭后有改动整份上传；支持新建、重命名、删除、搜索；`fs.changed` 事件通知系统刷新 |

手机端不提供挂载、定时任务、账号与审计管理（内核在手机上关闭了挂载与本机文件桥，见 spec §14.3）。

自适应布局：手机（宽度紧凑或横屏高度紧凑）侧栏收进左侧抽屉（左上角菜单按钮，有进行中的传输时带数字）；折叠屏展开、平板为常驻侧栏，
宽屏且不分屏时文件页右侧是预览窗格。非紧凑宽度下设置为左右两栏（左侧列表、右侧内容）。中英文跟随系统（Android 13 起可在系统设置里单独给 App 选语言）。

## 界面（docs/design.md，2026-12-05）

全部用 Jetpack Compose 原生绘制，不用 WebView 承载界面（只有「内嵌官方登录页」那一步是网盘自己的网页）。

- 令牌：`logic/Palette.kt`（颜色值，单元测试校验强调色三件套在深浅色下的对比度）→ `ui/theme/Theme.kt`（`Lemuni.colors`，并映射到 Material 配色，设置等页面一起换色）。
- 侧栏 `ui/Sidebar.kt`：每个存储一张卡片——品牌色方块（两字以内缩写）、名称、容量条（`/quota`）或「N 个存储桶」（账号型）、需要重新登录徽标；
  末尾「添加存储」虚线按钮；「活动」分组：传输（进行中数量）、回收站；底部身份 + 设置。点存储回到该存储**上次打开的目录**；分屏时长按存储卡片可在另一侧窗格打开。
- 窗格 `ui/files/Workspace.kt`（状态，纯 Kotlin，可在 JVM 上测）+ `FilesScreen.kt`（界面）：每个窗格有自己的位置与前进后退、选择、搜索；
  退出重开恢复窗格位置。手机不分屏；窗口宽度 ≥ 640dp（平板、折叠屏展开）时顶栏有分屏按钮，左右两个窗格，有焦点的窗格顶部一条强调色线；
  窗口窄于 1000dp 时分屏期间侧栏收进抽屉，把宽度让给两个窗格。安卓端不做标签页。
- 视图 `ui/files/Views.kt`：卡片视图（4:3 缩略图区：文件夹强调色图形、图片取回后显示缩略图（8 MB 以内）、其他文件按类型着色的扩展名标签；
  卡片宽度 96–240dp 连续可调——双指缩放、宽屏顶栏滑块、手机菜单「卡片大小」与设置里的默认值）；列表视图（表头点按排序、拖表头分隔线调列宽、
  长按表头或点列按钮选择显示哪些列：修改日期、大小、种类、位置、哈希、存储类别；斑马纹；行高随密度）。窄于 520dp 时列表是两行（名称 + 其余列的值），表头变成排序标签。
  每个目录记住自己的视图、排序与卡片大小（没记过的沿用上级目录，再没有用外观里的默认值），见 `logic/ViewMemory.kt`。
- 加载：看过的目录先立即显示缓存（`logic/DirCache.kt`），顶部细进度条，后台刷新后替换；没看过的显示骨架卡片 / 骨架行与「正在读取「目录」…」，
  超过 10 秒变成「仍在读取，网盘响应较慢」并可取消。失败在内容区显示原因与重试（已有内容时是内容上方一条提示）；空目录是插图式空状态。
- 账号型存储（`cos_account` / `oss_account` / `s3_account`）：根目录第一层是存储桶，卡片显示桶名、地域 · 存储类别，列表默认列为桶名、地域、创建时间（`Entry.extra`）。
- 复制粘贴：选择后底部操作栏有「复制到… / 移动到…」（选目录）与「复制 / 剪切」（应用内剪贴板）；到目标目录点底部「粘贴到这里」，
  同名时询问替换 / 保留两者 / 跳过（可对其余项同样处理），跨存储由内核转传输任务。接键盘时 Ctrl+C / X / V、Ctrl+1 / 2、Ctrl+= / -、Ctrl+\ 分屏。
- 系统分享：分享出去先下载到缓存再交给系统分享面板；其他应用分享进来（`ACTION_SEND` / `SEND_MULTIPLE`）时回到文件页，底部出现「上传到这里」。
- 登录按钮：内核给了 `AuthInfo.mode_actions` 时按它决定文字与图标，没有时按登录方式名推断；编辑存储时换了登录方式，内核支持（有 `mode_actions`）就把表单里的方式随
  `/login/start` 的 `config` 一起提交直接登录，不支持时先保存登录方式再登录。

## 存储表单（docs/desktop.md §6.1.1、docs/drivers.md §3.3）

逻辑在 `logic/DriverForm.kt`（有单元测试），界面在 `ui/storages/DriverFormView.kt`、`StoragesScreen.kt`：

- 登录方式下拉右边同一行是登录按钮，文字随方式变化（扫码登录 / 打开官方登录页 / 粘贴 Cookie / 粘贴令牌 / 设备码授权 / 授权，按登录方式取值推断，
  `webview_modes` 里的一律为「打开官方登录页」）；按钮右边是状态：未登录、「已登录：<账号>」（`AuthStep.account`，或已保存配置里
  `account_field` 的值，为空时只显示「已登录」）、需要重新登录。手机竖屏放不下时状态换到下一行右对齐，按钮仍紧跟下拉。
  驱动只有一种登录方式时按钮与状态在表单最上面。
- `from_auth` 字段（Cookie、令牌、账号名等）一律不画输入框；粘贴类方式在点按钮后的登录步骤（`input`）里粘贴，步骤带 `url` 时有「打开授权页」。
- 每个字段的「i」弹出 `help`（英文界面 `help_en`，缺一种语言时用另一种）；没有说明的字段不显示「i」。
- 系统没有可用 WebView 时登录方式下拉里不出现 `webview_modes` 的方式（编辑时保留已保存的那一种）。
- 编辑已有存储时换了登录方式：点登录按钮先只保存登录方式，再按新方式重新登录。

## 内嵌官方登录页（docs/drivers.md §3.2）

`ui/storages/WebLoginDialog.kt` + 纯逻辑 `logic/WebLogin.kt`（有单元测试）：

- 会话隔离：WebView 的 Cookie 是整个 App 共用的（本 App 没有别处用 WebView），打开登录页前清空 Cookie 与网页存储并等待清完，关闭时再清一次。
- 判定成功：每次页面加载完成与每 1 秒检查一次：`success_cookies` 按规则域名根地址、`cookie_urls` 与当前页用 `CookieManager.getCookie` 读；
  `success_js` 用 `evaluateJavascript`，回调值是 JSON 编码的，先解码，只认非空字符串。
- 成功后依次打开 `after_urls`（等加载完成，单个最多 20 秒），再按 `cookie_urls` 逐个读 Cookie（`domain` 填该地址主机名），只保留 `cookie_domains` 内的，
  以 `webview_cookies` / `webview_result` / `webview_url` 经 `/login/poll` 提交一次。
- 第三方登录：允许第三方 Cookie；`window.open` 在同一界面叠一层子 WebView；非 http(s) 地址（拉起微信、支付宝等）交给系统；`javascript:`、`file:`、`content:`、`data:` 不打开。
- 只读：不注入其他脚本、不自动填写、不点击；顶部显示当前主机名与 HTTPS 锁。超时（`timeout_sec` 与 `expires_at` 取早者，默认 15 分钟）关闭并提示重新开始。
- 凭据只在内存里交给内核，不写日志、不落盘。

## 安全

- 内核主密钥（加密存储凭据）由 Android Keystore 里不可导出的 AES-GCM 密钥包装后存在 `noBackupFilesDir`，启动时以 `master_key` 传给内核，
  数据目录里没有明文 `master.key`（设备不支持 Keystore 时退回内核自己生成的 `master.key`，在 App 私有目录里）。
- 关闭备份与换机迁移（`allowBackup=false` + `data_extraction_rules.xml`），`usesCleartextTraffic=false`。
- 复制令牌、两步验证密钥、恢复码时标记为敏感剪贴内容（Android 13 起不在剪贴板预览里显示）。
- 分享给其他 App 用 FileProvider 只读地址；DocumentsProvider 只对持有 `MANAGE_DOCUMENTS` 的系统文件选择器开放。

## 构建

先在仓库根目录编出内核绑定层 AAR（不进 git）：

```bash
scripts/build-mobile-android.sh            # dist/mobile/android/LemuniDriveCore.aar
```

然后（Gradle 在多个工作同时进行时必须经 `scripts/heavy.sh` 串行，且 `--max-workers=4`）：

```bash
cd lemuni-drive-android
../scripts/heavy.sh ./gradlew --max-workers=4 :app:testDebugUnitTest :app:assembleDebug   # 调试签名 APK
../scripts/heavy.sh ./gradlew --max-workers=4 :app:lintDebug
```

需要 JDK 17+ 与 Android SDK（`ANDROID_HOME` 或 `local.properties` 的 `sdk.dir`）。AAR 在别处时用 `-Plemuni.coreAar=<路径>`。

单元测试在 JVM 上跑（`app/src/test`）：界面设计的纯逻辑（外观、对比度、视图记忆、列、目录缓存、粘贴计划、账号型存储、mode_actions）、
窗格与工作区（假数据源：记住上次目录、缓存先显后刷、骨架与慢提示、取消、分屏恢复、粘贴）、接口层（假内核，含错误映射、能力请求头、登录请求体、令牌）、流式上传下载与 Range 随机读、
驱动表单规则（与 Web 的 `lib/driverForm.ts` 一致）、内嵌登录页的 Cookie 读取与判定、格式化与排序、MCP 片段、中英文文案键与占位符一致。
不开模拟器；界面与真机行为需要在真机上验证。

### 截图自测

`ScreenshotTest` 用 Robolectric 在 JVM 上离屏渲染 Compose、Roborazzi 存 PNG（不需要模拟器），覆盖手机卡片 / 列表（中英文、深浅色、大小卡片、紧凑密度）、
骨架与慢提示、刷新中、失败、空目录、未添加存储、选择与底部操作栏、剪贴板「粘贴到这里」、存储桶卡片 / 列表、侧栏抽屉、外观设置页、平板常驻侧栏与分屏、
折叠屏横竖屏分屏；`LinkScreenshotTest` 覆盖访问链接对话框（公共读、私有读带签名、不可签名域名 + 私有读警告、权限未知 + 自定义超限、导出截断）与「我的分享」（手机、平板侧栏）：

```bash
../scripts/heavy.sh ./gradlew --max-workers=4 :app:testDebugUnitTest --tests '*ScreenshotTest*'
# 产物：app/build/outputs/roborazzi/<页面>_<zh|en>_<light|dark>.png
```

## 正式签名与发布

`release.yml` 推 `v*` 标签时的 `client-android` 作业：用标签版本号重编 AAR，读 Secrets 正式签名，出
`LemuniDrive-<版本>-android.apk` 与 `.aab`，并入 Release 与 `SHA256SUMS`。Secrets：

| 名称 | 说明 |
|---|---|
| `LEMUNI_ANDROID_KEYSTORE_BASE64` | keystore 文件的 base64 |
| `LEMUNI_ANDROID_KEYSTORE_PASSWORD` | keystore 口令 |
| `LEMUNI_ANDROID_KEY_ALIAS` | 密钥别名 |
| `LEMUNI_ANDROID_KEY_PASSWORD` | 密钥口令（缺省同 keystore 口令） |

`app/build.gradle.kts` 只从这些环境变量读签名；缺少时 release 构建（assembleRelease / bundleRelease）直接失败，绝不回退调试签名，本机开发只构建 debug。签名证书一经发布就不能更换（换了用户无法覆盖升级），keystore 要离线备份。

## 目录

```
app/src/main/java/cn/lemonit/lemunidrive/
  LemuniDriveApp.kt  MainActivity.kt
  core/        绑定层封装（CoreBridge / GoCore）、/api/v1 调用与错误、接口模型、内核生命周期与事件流、主密钥保管
  logic/       纯逻辑（可在 JVM 上测）：驱动表单、内嵌登录页、格式化、路径、文件类别、排序、MCP 片段
  transfer/    流式上传下载、Range 随机读、本机传输队列、内核任务状态、前台服务、下载落点、预览 / 分享缓存
  provider/    DocumentsProvider
  ui/          Compose 界面（自适应外壳与各页）
```
