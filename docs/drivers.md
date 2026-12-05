# 存储驱动契约

权威接口在 `lemuni-drive-core/internal/vfs/vfs.go`，本文补充写驱动时必须遵守的规则。总体设计见 `docs/spec.md` §6。

## 1. 新增一个驱动

1. 在 `lemuni-drive-core/internal/drivers/<id>/` 建包，实现 `vfs.Driver`（工厂）与 `vfs.Storage`（实例），按能力实现可选接口。
2. 在包的 `init()` 里 `vfs.Register(...)`，并在 `internal/drivers/all/all.go` 加空白导入。
3. 写 `docs/drivers/<id>.md`：接口来源（官方文档链接与查证日期，或「参考 OpenList 的接口行为，未复制代码」）、登录方式、已知限制（单文件上限、限流、目录限制）、哪些可选接口实现了。
4. 测试：`vfstest.Run` 一致性测试必须全部通过。没有可在 CI 里跑的服务端时，用 `httptest` 写接口回放测试（录制的响应不得含真实账号信息），并在 `scripts/manual/<id>.sh` 给出用真实账号手测的脚本（凭据只从 `.secrets/` 读取）。
5. 不复制任何 AGPL / GPL 代码。可以阅读 OpenList、BaiduPCS-Go 等项目理解接口，但实现必须自己写。可以复用 Lemi（MIT，同作者）的代码。

## 2. 必须遵守

- **网络**：只用 `Deps.HTTPClient` / `Deps.Dial`（已经装好出站防护、代理、超时），不自建客户端。
- **凭据**：刷新后的令牌 / Cookie 先 `Deps.SaveConfig` 成功再使用；日志与错误里不出现凭据、签名、Cookie。
- **错误**：一律归类到 `vfs.Err*`（用 `vfs.Wrap` / `vfs.Errorf`）。登录失效必须是 `ErrAuthExpired`；限流是 `ErrRateLimited` 并尽量填 `Retry`。
- **不留半个文件**：Put 失败、取消、长度不符时，正式路径上不能出现不完整的文件。
- **大小未知写入**：`Features.NeedSize` 为 false 时必须支持 `Size < 0`；做不到就声明 `NeedSize`，引擎会先暂存。
- **路径 → ID**：按 ID 寻址的网盘在驱动内部缓存路径到 ID 的映射（可持久化到 `Deps.CacheDir`），写操作后更新缓存，遇到 ID 失效时清缓存重查一次。
- **分页**：后端分页的列表必须用 `ListOptions.Cursor` / `ListPage.Next` 透传，不要一次拉完上万条。
- **重试**：网络错误、408 / 429 / 5xx 指数退避重试（最多 5 次），写操作重试必须幂等。
- **秒传**：后端支持按哈希秒传时，在 `Features.NeedHash` 声明需要的哈希，Put 时先尝试秒传。
- **合规**：网盘驱动只用账号本身的权益，不实现绕过限速、风控、会员限制的功能；遵守后端的频率限制。

## 3. 交互授权

需要扫码 / 设备码 / 验证码登录的驱动在 `DriverInfo.Auth` 声明登录方式，并实现 `vfs.Authenticator`：

- `StartAuth` 返回 `AuthSession`；`Current()` 给出第一步（通常是 `qrcode`，`QRContent` 是要编码成二维码的文本，界面自己画；后端只给图片时用 `QRImage` data URL）。
- 界面每隔 `PollAfter` 调一次 `Poll`；扫码后 `Status` 变为 `scanned`，确认后 `Kind=done`，`Result()` 返回要写进配置的字段（Cookie、refresh_token、用户名等，标记了 `FromAuth` 的字段）。
- 过期返回 `Kind=expired`，界面提供「刷新二维码」（重新 `StartAuth`）。
- 粘贴类登录方式（粘贴 Cookie / 令牌）也走交互授权：第一步是 `Kind=input`（`Fields` 里是要粘贴的密钥字段），`Poll` 带上填写内容后驱动调接口确认有效才 `done`；无效时仍停在 `input`、`Message` 写明原因，用户改了再交。驱动用 `vfs.NewInputSession` 实现。
- 授权码类登录（OAuth 2 授权码 + PKCE，用于 OneDrive、Google 云端硬盘、Dropbox 等没有或不适合设备码的网盘）也是 `Kind=input`：步骤的 `url` 字段是授权页地址（`message` 里同时写一遍），界面应在输入框上方给出「打开授权页」按钮或链接；用户在浏览器里登录同意后，把页面显示的授权码或浏览器跳转到的完整地址粘贴进输入框（字段 `auth_code`）提交。驱动核对 state、用 PKCE 换令牌。设备码类登录用 `Kind=url`（`url` 是验证页，`user_code` 是代码），按 `poll_after` 轮询。三个网盘驱动共用的实现在 `internal/drivers/onedrive/oauthflow`。
- `Field.ShowIf` 的值可以是数组（等于其中任一个即显示），例如 Cookie 字段在多种网页登录方式下都显示：`{"login_mode": ["web_qrcode", "web_login", "paste_cookie"]}`。

### 3.1 登录方式与界面

| 界面 | 能用的方式 |
|---|---|
| Mac / Windows / Linux 图形客户端，安卓 / iOS / 鸿蒙客户端 | 全部，包括内嵌官方登录页（`webview`） |
| Web 界面、交互菜单、命令行、MCP | 扫码、设备码、粘贴 Cookie / 令牌、开放平台；**不显示** `AuthInfo.WebViewModes` 里的方式 |

- `AuthInfo.WebViewModes`（JSON `webview_modes`）列出需要内嵌浏览器的登录方式，`GET /api/v1/drivers` 原样返回，各界面据此隐藏（Web：`lib/driverForm.ts` 的 `webFields`；终端：`tui.TerminalOptions`；编辑已有存储时保留已保存的那一种，只是不能在这里重新登录）。
- 服务器只在请求声明了客户端能力时才允许开始这类登录：请求头 `X-Lemuni-Client-Caps: webview`（逗号分隔，也可用查询参数 `client_caps=webview`）。没有声明时 `/login/start` 返回 501 `not_supported`，提示去客户端登录或改用扫码 / 粘贴。MCP 没有这个能力。
- 远程服务器上的存储（spec §11）：本机客户端经 `/api/v1/remotes/{id}/proxy/storages/…/login/start|poll` 发起，守护进程把 `X-Lemuni-Client-Caps` 原样转发给服务器（代理请求头白名单），服务器下发的 `webview` 步骤原样回到本机客户端；客户端在本机显示登录页，取到的凭据经同一个 `/login/poll` 原样转发给服务器，由服务器上的驱动校验并保存。凭据只经过本机守护进程中转，不落本机磁盘。

### 3.2 内嵌官方登录页（`Kind=webview`）

用于「用户在网盘官方页面里用任意方式登录」：账号密码、短信验证码、扫码、微信 / QQ / 支付宝 / 微博等第三方。页面里的人机验证（滑块、点选、短信）由用户自己完成，**程序绝不自动填写、点击或破解验证码**，也不向页面注入会改变页面的脚本；客户端只做两件事：判定登录是否已经成功、读出凭据。

步骤里的 `webview`（`vfs.WebViewSpec`）：

| 字段 | 含义 |
|---|---|
| `url` | 登录页地址（https）。 |
| `user_agent` | 建议的 User-Agent；空表示用内嵌浏览器默认值（推荐，官方页面按平台自适应）。 |
| `success_cookies` | `[{domain, name}]`：这些 Cookie 全部出现且值非空即判定成功。`domain` 含子域名（`baidu.com` 匹配 `.baidu.com`、`pan.baidu.com`）。 |
| `success_js` | 只读 JavaScript 表达式，在当前页面**主框架**执行，返回非空字符串即判定成功；返回值作为 `webview_result` 提交。 |
| `after_urls` | 判定成功后依次在同一个内嵌浏览器里打开（每个等加载完成、重定向结束），用来拿补充 Cookie，然后再收集。 |
| `cookie_domains` | 要提交的 Cookie 所在域名（含子域名）；只提交这些域名下的 Cookie，**包括 HttpOnly**。空表示不需要 Cookie。 |
| `cookie_urls` | 给只能「按地址读 Cookie」的平台用：依次读这些地址可见的 Cookie，每条 `domain` 填该地址主机名。能枚举全部 Cookie 的平台忽略。 |
| `timeout_sec` | 建议超时；到时关闭登录页，按失败处理（用户可重新开始）。另有 `expires_at`。 |

`success_cookies` 与 `success_js` 任一满足即成功。客户端在每次页面加载完成后、以及每 1 秒左右检查一次（Cookie 变化通知可用时也检查）。

成功后调用 `POST …/login/poll`：

```json
{"session": "…", "inputs": {
  "webview_cookies": [{"name": "BDUSS", "value": "…", "domain": ".baidu.com", "path": "/", "expires": 1900000000, "httpOnly": true, "secure": true}],
  "webview_result": "<success_js 的返回值，没有则空串>",
  "webview_url": "<内嵌浏览器最后的地址>"
}}
```

- `inputs` 的值本来都是字符串；`webview_cookies` 可以直接放 JSON 数组（接口层转成 JSON 文本），也可以放数组的 JSON 文本。`expires` 为 Unix 秒（毫秒、RFC 3339 字符串也接受），会话 Cookie 省略或填 0。总大小上限 1 MiB、最多 2000 条。
- 没有 `webview_*` 键的 `poll` 原样返回当前步骤（不会推进），所以客户端不需要按 `poll_after` 轮询，判定成功后提交一次即可。
- 结果：`done`（凭据有效，已写入配置 / 暂存待添加）；`failed`（凭据无效或缺失，`message` 说明原因，重新 `start`）；接口错误 `unavailable` / `rate_limited`（网络或限流，会话保留，可以重新提交）；`expired`（超时）。
- 驱动侧：`vfs.NewWebViewSession(spec, message, verify)`；`verify` 里用 `WebViewResult.CookiesFor(域名…)` 只取自己域名下的 Cookie（其他域名一律丢弃、名字或值含 `;` 空白等非法字符的丢弃），调接口确认有效后返回结果字段。

客户端实现要点：

- **会话隔离**：每次登录用全新的、不持久化的浏览器数据（不复用用户系统浏览器，也不保留上次的 Cookie），登录结束（成功、失败、取消）后清掉；内嵌浏览器里只加载这个登录流程。
- **第三方登录与弹窗**：微信 / QQ / 支付宝 / 微博登录会跳到第三方域名或用 `window.open` 开新窗口，必须允许（在同一个视图里打开或开子窗口并共享同一份会话数据），并允许第三方 Cookie；不要限制可访问的域名。手机上第三方登录可能尝试拉起对应 App（自定义 scheme），可以交给系统处理，回来后页面继续。
- **只读**：`success_js` 只用来读，客户端不注入其他脚本，不自动填写表单、不点击任何按钮。
- **地址显示**：登录页窗口应显示当前地址（至少域名）与 HTTPS 状态，让用户确认是官方页面。
- **凭据**：取到的 Cookie / 令牌只经本机控制通道交给守护进程，不写日志、不落盘。

各平台读取 Cookie（含 HttpOnly）：

| 平台 | 组件 | 读 Cookie | 执行 `success_js` | 隔离 |
|---|---|---|---|---|
| macOS / iOS | WKWebView | `WKWebsiteDataStore.httpCookieStore.getAllCookies`（`HTTPCookie` 含 `isHTTPOnly`、`domain`、`expiresDate`），在主线程调用；`WKHTTPCookieStoreObserver.cookiesDidChange` 可作检查时机 | `evaluateJavaScript`（默认主框架；返回 `String`）；`WKNavigationDelegate.didFinish` 后检查 | `WKWebsiteDataStore.nonPersistent()`；`WKUIDelegate.createWebViewWith` 处理弹窗（用同一个 `configuration`） |
| Windows | WebView2 | `CoreWebView2.CookieManager.GetCookiesAsync("")`（空地址返回该配置下全部 Cookie，含 `IsHttpOnly`、`Domain`、`Expires`） | `ExecuteScriptAsync` 返回的是 **JSON 编码** 的结果，字符串要再 JSON 解码一次 | 每次登录用临时 `UserDataFolder`（或 InPrivate 配置），结束后删除；`NewWindowRequested` 里把新窗口放进同一环境 |
| Linux | WebKitGTK | `webkit_cookie_manager_get_all_cookies`（WebKitGTK 2.42+，`SoupCookie` 含 http-only 标记）；旧版本用 `webkit_cookie_manager_get_cookies(uri)` 按 `cookie_urls` 逐个读 | `webkit_web_view_evaluate_javascript`，结果 `JSCValue` 取字符串 | 临时会话：WebKitGTK 6 `webkit_network_session_new_ephemeral()`，4.x `webkit_web_context_new_ephemeral()`；`create` 信号处理弹窗（`related-view`） |
| 安卓 | Android WebView | `CookieManager.getCookie(url)` 只返回 `name=value; …`（包括 HttpOnly，但没有 domain 等属性）：按 `cookie_urls` 逐个读，`domain` 填该地址主机名 | `evaluateJavascript`，回调值是 **JSON 编码** 的字符串，要 JSON 解码 | WebView 的 Cookie 是应用全局的：登录前后 `removeAllCookies` + `flush`，或用 androidx.webkit 多配置（Profile）隔离；`setAcceptThirdPartyCookies(webView, true)`；`onCreateWindow` 处理弹窗；`WebSettings` 开启 JavaScript 与 DOM Storage |
| 鸿蒙 | ArkWeb（`Web` 组件） | `webview.WebCookieManager.fetchCookieSync(url)` / `fetchCookie(url)` 按地址读（同安卓，按 `cookie_urls` 逐个读，`domain` 填主机名）；是否包含 HttpOnly 需在真机确认（预期包含，读的是内核 Cookie 库） | `WebviewController.runJavaScript` / `runJavaScriptExt` | `Web` 组件开 `incognitoMode`，结束后 `clearAllCookiesSync(true)`；`onWindowNew` 处理弹窗；开启 `domStorageAccess` |

macOS 客户端的实现（`lemuni-drive-macos`，2026-12-04）：

- 存储表单的登录方式下拉照常显示 `webview_modes` 里的方式（桌面客户端有这个能力），选中后按钮显示「登录」；`LemuniClient` 给每个请求都带 `X-Lemuni-Client-Caps: webview`（包括经 `/remotes/{id}/proxy` 的远程服务器存储）。
- 登录对话框遇到 `webview` 步骤时自动打开登录窗口（`Pages/WebLoginWindow.swift`）：WKWebView + `WKWebsiteDataStore.nonPersistent()`；顶部栏有后退、重新载入、锁图标 + 当前地址（主机名加粗）、状态、取消；`window.open` 用系统给的同一个 configuration 开子窗口（同样显示地址，页面 `window.close()` 时关闭）；http / https 以外的 scheme 只在用户点击链接时交给系统打开；页面的 alert / confirm 以 sheet 显示。
- 判定：每次 `didFinish` 与每 1 秒在主线程 `getAllCookies` 检查 `success_cookies`，有 `success_js` 时再 `evaluateJavaScript`（主框架，只认非空字符串）；成功后依次打开 `after_urls`（等 `didFinish` / 失败且不在加载、再稳定 0.6 秒，单个最多 20 秒），然后收集 `cookie_domains` 内的 Cookie（含 HttpOnly，同名同域同路径去重）提交一次 `/login/poll`；`timeout_sec` / `expires_at` 到时按超时关闭。
- 结果：`done` 进入「登录成功」；`failed` / `expired` 显示原因与「重新开始」；接口错误 `unavailable` / `rate_limited`（及 502~504、通道错误）保留会话与提交内容（只在内存里），显示「重新提交」；关闭对话框即丢弃。窗口结束（成功、取消、超时、对话框关闭）时关闭弹窗并 `removeData` 清掉全部浏览数据。
- 纯逻辑（解析、域名匹配、成功判定、筛选、inputs 生成）在 `LemuniDriveKit/WebLogin.swift`，有单元测试；`--selftest` 出对话框（`09f-login-webview`）与登录窗口（`09g-weblogin-window`，`loadHTMLString` 渲染固定的本地假页面，不访问网络，网页内容用 `takeSnapshot` 取图）。
- 已知限制：WKWebView 默认开启「智能防跟踪」（ITP），没有公开接口关掉，跨站 iframe 里的第三方 Cookie 可能被拦；顶层跳转与弹窗的第三方登录不受影响。真实百度 / 阿里云盘登录尚未在真机走通（需要用户操作）。

各驱动的地址、判定条件与查证情况见 `docs/drivers/baidu.md` §1.2、`docs/drivers/aliyundrive.md`「登录」一节。

### 3.3 表单字段规则（2026-12-04 用户实测后定）

- 每个字段都必须有 `help` 与 `help_en`，写清楚是什么、去哪里拿、默认值的含义；select 的每个选项的区别写在 `help` 里（`vfstest` 外另有注册表测试强制检查）。
- `show_if` 必须精确：某个登录方式用不到的字段在该方式下不显示。
- `from_auth` 字段（Cookie、令牌、过期时间、账号名等）不在表单里显示为输入框：由登录流程写入。粘贴 Cookie / 令牌是独立的登录方式，粘贴框在登录步骤（`input`）里，不在表单里。
- 有账号概念的驱动声明 `DriverInfo.AccountField`（一个 `from_auth` 的非密钥字段，如 `username` / `nickname` / `email`），登录结果必须填它；引擎在 `done` 步骤里回填 `AuthStep.Account`，界面显示「已登录：<账号>」。驱动拿不到账号名时不声明这个字段，界面只显示「已登录」，也不要留一个永远为空的账号字段。
- 例外：没有交互登录的账号型对象存储（`BucketRoot`，`cos_account` / `oss_account` / `s3_account`）可以把 `AccountField` 指向一个 `from_auth` 字段（`account`），由驱动第一次列出存储桶后经 `Deps.SaveConfig` 回写账号 ID；注册表测试只对这种情况放宽「from_auth 必须有交互登录」。

### 3.4 登录方式的界面动作（`mode_actions`）

`AuthInfo.ModeActions`（JSON `mode_actions`）：`{登录方式: 动作}`，界面据此决定登录按钮的文字与图标（docs/desktop.md「登录方式下拉的右边就是登录按钮」）。取值：

| 动作 | 按钮 | 对应步骤 |
|---|---|---|
| `qrcode` | 扫码登录 | `Kind=qrcode` |
| `webview` | 打开官方登录页 | `Kind=webview`（必须同时在 `WebViewModes` 里，反之亦然） |
| `paste_cookie` | 粘贴 Cookie | `Kind=input` |
| `paste_token` | 粘贴令牌 | `Kind=input` |
| `device` | 设备码授权 | `Kind=url` + `user_code` |
| `authorize` | 授权（打开授权页，粘贴授权码） | `Kind=input` + `url` |
| `none` | 无按钮：保存即可 | 不需要交互登录的选项（如 123 云盘开发者密钥） |

- 每个驱动的每种登录方式都必须声明（`Auth.Modes` 全部、登录方式下拉里登记在注册表测试 `nonInteractiveModes` 的选项为 `none`），注册表测试 `TestRegistryFormRules` 强制检查。
- 界面遇到没有 `mode_actions` 的老内核时按方式名推断，规则与 `vfs.InferModeAction` 相同：含 `cookie` → `paste_cookie`，含 `token` → `paste_token`，含 `qr` → `qrcode`，含 `device` → `device`，含 `login` / 在 `webview_modes` 里 → `webview`，含 `auth` / `code` → `authorize`，其他按 `qrcode`。

### 3.5 编辑存储时带未保存的改动登录

`POST /api/v1/storages/{id}/login/start` 可以带 `{"config": {...}}`：表单里尚未保存的改动（换了登录方式、改了 client_id 等），引擎按「已保存配置 + 补丁」调用 `StartAuth`，登录成功（`done`）后把补丁与授权结果一起写回。改了 `Endpoint` 字段时必须在补丁里重新给出全部非 `from_auth` 的密钥（否则 400 `invalid_config`），旧密钥与旧登录凭据不会带进新地址的登录，写回时清掉没有重新给出的旧密钥。驱动不需要为此做任何事。

## 5. 分享链接（解析、浏览、转存）

契约：`internal/vfs/share.go`；产品规则：docs/spec.md §8.4。网盘驱动按下面做：

1. **注册**：包的 `init` 里 `vfs.RegisterShareProvider`，`Hosts` 写全该网盘分享链接用过的全部域名（含镜像、旧域名、移动端域名），`Parse` 只认分享地址（首页、文件页返回 false），解析出分享 ID、地址里的提取码、子目录。`Parse` 是纯函数，必须有表驱动单元测试覆盖真实见过的链接形态。
2. **匿名打开**：网盘允许不登录看分享时实现 `OpenAnonymous`（只用 `deps.HTTPClient`）；不允许时设为 nil。
3. **已登录打开**：存储实例实现 `vfs.ShareOpener`；开放平台模式等做不到的模式返回 `ErrNotSupported` 并在 Message 里说明「请改用网页登录（扫码 / 内嵌登录页 / 粘贴 Cookie）」。
4. **会话**：`ShareSession.List` 按分享内路径工作，驱动内部维护「分享内路径 → ID」；同目录重名时第二个起加 ` (2)`。会话对象要能并发调用，持有的分享令牌过期时自动用提取码重新换取。
5. **转存**：存储实例实现 `vfs.ShareSaver`，调用网盘自己的「保存到我的网盘」接口（服务端完成，不下载）。网盘有单次条目上限时分批；返回的是异步任务时轮询到完成；冲突策略网盘不支持时返回 `ErrNotSupported`（引擎退回 rename）。转存后调用 `Deps` 里的目录缓存失效（与 Put / Mkdir 相同）。
6. **错误**：提取码相关 → `ErrSharePassword`；过期 / 取消 / 违规屏蔽 / 不存在 → `ErrShareUnavailable`；网盘返回验证码、滑块、风控提示 → `ErrVerificationRequired`（绝不自动破解或重试绕过）；限流 → `ErrRateLimited`；单次转存超过非会员上限 / 容量不足 → `ErrQuotaExceeded`。Message 是给人看的中文说明，不含令牌、Cookie、提取码。
7. **测试**：`<驱动>/sharefake`（或现有 fake 里加分享端点）模拟分享页、提取码、分页、嵌套目录、转存、上限、失效、风控；单元测试覆盖解析、匿名与登录打开、重名、分页、分批转存、全部错误映射。`manual_test.go` 增加 `LEMUNI_MANUAL_SHARE_URL`（+ `_PWD`）环境变量的真实链接手测：列出、转存到 `/lemuni-share-test/` 后核对再删除。
8. **只用账号自身权益**：不绕过非会员单次转存上限、不绕过限速与风控。

## 4. 各驱动

见 `docs/drivers/` 目录。
