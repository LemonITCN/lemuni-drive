# LemuniDrive 安卓 App（lemuni-drive-android）

Kotlin + Jetpack Compose，minSdk 26（Android 8.0），包名 `cn.lemonit.lemunidrive`。内核以 gomobile 绑定层 AAR 嵌进 App 进程
（docs/spec.md §14.3），界面经进程内调用使用同一套 `/api/v1`，身份为本机所有者；不监听端口、不建 socket，
只有用户在「对外服务」里打开后才监听网络。

## 功能

主界面只用来「用」存储：文件、传输、回收站；「管」的功能（存储、远程服务器、对外服务、MCP 令牌与 AI 接入、通用、高级、关于）
都收进「设置」（docs/desktop.md §6.1）。

| 页 | 内容 |
|---|---|
| 文件 | 面包屑、列表 / 网格、排序（名称自然序 / 时间 / 大小 / 类型，目录在前）、长按多选、上传（系统文件选择器，可多选）、下载到「下载/LemuniDrive」、预览（图片、视频、音频、PDF、文本）、分享到其他 App、用其他应用打开、新建文件夹、重命名、复制 / 移动到（跨存储自动转为内核传输任务）、删除进回收站、搜索（`/fs/find`）、容量条 |
| 传输 | 本机上传下载与内核传输任务，进行中 / 已结束；取消、重试、打开下载好的文件；前台服务通知显示总进度 |
| 回收站 | 还原（同名自动改名）、永久删除、删除时间与到期时间 |
| 设置 → 存储 | 列表与状态（账号名、需要重新登录醒目标记）、添加（选驱动 → 按 `/drivers` 字段声明通用渲染表单）、编辑（密钥只写不读，改端点必须重输密钥）、测试、重新登录、停用、删除。表单规则见下 |
| 交互登录 | 扫码（ZXing 生成二维码；内容是网址时可「在对应应用中打开」，因为手机扫不了自己屏幕）、设备码、粘贴 Cookie / 令牌（input 步骤）、内嵌官方登录页（webview 步骤，见下） |
| 设置 → 远程服务器 | 添加（地址、账号、密码、两步验证码；明文 http 需确认）、重新登录、删除 |
| 设置 → MCP 令牌与 AI 接入 | 新建（存储路径 + 权限、manage、purge、有效期；只显示一次）、吊销；创建后给 Claude Code / Cursor / Codex 的接入片段 |
| 设置 → 对外服务 | 开关（首次打开走初始化：管理员 + 两步验证 + 恢复码）、监听地址、对外地址、受信任反向代理、明文 HTTP（红色警告）与只允许私有网段；开着时前台服务保活并常驻通知 |
| 设置 → 通用 / 高级 | 通用：预览缓存、语言与通知（跳系统设置）；高级：内核设置（回收站天数、并发、时区、日志级别、允许账号添加存储） |
| 设置 → 关于 | 应用与内核版本、数据目录、许可证、源代码与版本发布地址 |
| 系统文件选择器 | `DocumentsProvider`：一个根「LemuniDrive」，文档 ID 即统一路径；读用 `openProxyFileDescriptor` 按 Range 随机读取（不先整份下载），写（w）流式上传，读写（rw）先下载到缓存、关闭后有改动整份上传；支持新建、重命名、删除、搜索；`fs.changed` 事件通知系统刷新 |

手机端不提供挂载、定时任务、账号与审计管理（内核在手机上关闭了挂载与本机文件桥，见 spec §14.3）。

自适应布局（窗口尺寸类）：宽度紧凑或横屏高度紧凑时底部导航（文件、传输、回收站、设置），设置是列表、点进各页；
中等宽度（折叠屏展开、平板竖屏）为侧边导航栏（设置在底部）；宽屏（平板横屏）为常驻侧边栏，文件页右侧是预览窗格。
非紧凑宽度下设置为左右两栏（左侧列表、右侧内容）。浅色 / 深色跟随系统；中英文跟随系统（Android 13 起可在系统设置里单独给 App 选语言）。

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

单元测试在 JVM 上跑（`app/src/test`）：接口层（假内核，含错误映射、能力请求头、登录请求体、令牌）、流式上传下载与 Range 随机读、
驱动表单规则（与 Web 的 `lib/driverForm.ts` 一致）、内嵌登录页的 Cookie 读取与判定、格式化与排序、MCP 片段、中英文文案键与占位符一致。
不开模拟器；界面与真机行为需要在真机上验证。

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
