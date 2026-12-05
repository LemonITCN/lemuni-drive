# aliyundrive — 阿里云盘

实现：`lemuni-drive-core/internal/drivers/aliyundrive`。只使用账号本身的权益：不实现绕过限速、风控、会员限制的功能，遵守服务端的频率限制（429 / `TooManyRequests` 退避重试）。

## 接口来源与查证

查证日期：2026-12-04。阿里云盘网页端接口没有公开文档；开放平台有官方文档（语雀「阿里云盘开放平台」，网页端只渲染标题，正文需登录后查看）。

- 网页端业务接口、换令牌、设备会话签名、秒传校验码：阅读 OpenList（AGPL）`drivers/aliyundrive` 的接口行为（地址、字段、错误码），**未复制代码**，实现完全自己写；secp256k1 签名用 `math/big` 自己实现（`secp256k1.go`），没有引入新依赖。
- 网页扫码登录（passport）：阅读社区项目 ImYrS/aliyundrive-qr-login 的接口说明（generate.do / query.do、`bizExt` 结构），未复制代码。
- 开放平台：阅读 OpenList `drivers/aliyundrive_open` 的接口行为与开放平台文档目录（`/oauth/authorize/qrcode`、`/oauth/qrcode/{sid}/status`、`/oauth/access_token`、`/adrive/v1.0/openFile/*`），未复制代码。

域名统一使用 2023 年改名后的 `alipan.com`：`api.alipan.com`（网页业务）、`auth.alipan.com`（网页换令牌）、`passport.alipan.com`（网页扫码）、`openapi.alipan.com`（开放平台）。

### 不确定点（需真实账号手测确认，见 `scripts/manual/aliyundrive.sh`）

1. **设备签名格式**：签名消息为 `<网页端 appId>:<device_id>:<user_id>:0` 的 SHA-256，secp256k1 ECDSA，输出 `r(32) || s(32) || v(1)` 的十六进制（s 取低半区），公钥为 X、Y 各 32 字节拼接、不带 `04` 前缀。社区实现里有固定追加 `01` 作为 v 的写法，说明服务端大概率只按公钥验签不用 v；如手测失败首先检查这里。
2. **设备会话请求字段**：`create_session` 里 `deviceName=LemuniDrive`、`modelName=Web`（如实标识本程序，没有冒充官方客户端）。若服务端将来校验设备名，需要调整。阿里云盘 App「登录设备管理」里会显示这个设备。
3. **X-Canary 版本号**：当前写死 `client=web,app=adrive,version=v6.4.2`，网页端升级后服务端可能拒绝过旧版本。
4. **网页扫码 `bizExt` 编码**：按 base64 的 JSON 解析，社区资料说明原始字符集为 GB18030；我们只取 ASCII 的 `refreshToken` / `userId`，昵称里的中文可能变成 Unicode 替换字符，不影响登录。
5. **覆盖上传**：`check_name_mode=overwrite` 时，合并（complete）前旧文件是否仍可见没有官方说明；按 OpenList 的用法推断旧文件在合并后才被替换。上传失败时驱动只删除本次新建的待上传记录，**绝不删除**与旧文件相同 file_id 的记录。
6. **网页端永久删除**：用 `/v3/batch` 子请求 `/file/delete`；单独的 `/v3/file/delete` 未查证，没有使用。
7. **文件名限制**：没有查到官方禁止字符清单，`Features.ForbiddenChars` 暂为空，名称上限按 1024 字节声明。
8. **开放平台扫码内容**：二维码内容用 `https://www.alipan.com/o/oauth/authorize?sid=<sid>`（官方扫码授权页）；服务端同时返回的 `qrCodeUrl` 是图片地址，没有使用。
9. **内嵌登录页（web_login，2026-12-04 查证）**：`www.alipan.com/sign/in` 由 `g.alicdn.com/aliyun-drive-fe/h5-sign/1.1.4` 渲染，读其公开的前端脚本确认：登录成功后令牌 JSON 用键 `token` 存进 `localStorage`（勾选「记住登录」）或 `sessionStorage`，含 `refresh_token`；登录框在 iframe 里，令牌写在 www.alipan.com 主框架的存储。社区脚本（如 scriptcat 的签到脚本）也用 `JSON.parse(localStorage.getItem('token')).refresh_token` 取令牌。**尚未用真实账号在内嵌浏览器里走通**；不确定点：登录后若弹出「设备数量超限」管理页，令牌已保存但用户可能需要先处理；有社区工具提到网页端令牌有防盗链检测（我们换令牌只调 auth.alipan.com，与扫码登录得到的令牌同一类，预计不受影响）；前端改版可能改键名，届时更新 `webLoginJS`。

## 配置

| 键 | 类型 | 说明 |
|---|---|---|
| `login_mode` | select，Endpoint | `web_qrcode`（默认，网页扫码）/ `web_login`（内嵌阿里云盘官方登录页，只有图形客户端能用）/ `paste_token`（粘贴网页版 refresh_token）/ `openapi`（开放平台）。前三种都是网页模式 |
| `client_id` | text，Endpoint | 开放平台应用 ID（仅 openapi 显示，此时必填） |
| `client_secret` | password，Secret | 开放平台应用密钥（仅 openapi 显示，此时必填） |
| `drive` | select | `backup`（备份盘，默认）/ `resource`（资源库） |
| `root_folder_id` | text，高级 | 作为存储根的文件夹 file_id，默认 `root` |
| `drive_id` | text，高级 | 直接指定 drive_id，覆盖 `drive` |
| `refresh_token` | password，Secret，FromAuth | 登录后自动填写（`paste_token` 在登录步骤里粘贴） |
| `user_id` / `nickname` | text，FromAuth | 登录后自动填写。`nickname` 是 `AccountField`（界面显示「已登录：<昵称>」）：扫码结果里有就用；没有时用换令牌接口（`auth/v2/account/token`）的 `nick_name` 补上；`web_login` / `paste_token` 取换令牌接口的；`openapi` 取开放平台用户信息接口的 `name` |

表单规则见 docs/drivers.md §3.3：`FromAuth` 字段（令牌、用户 ID、昵称、设备会话）不在表单里出现；粘贴 refresh_token 的输入框在登录步骤（`input`）里。每个字段的 `help` / `help_en` 由 `internal/vfs/registry_fields_test.go` 强制检查。
| `device_id` / `device_key` | FromAuth（`device_key` 为 Secret） | 网页端设备会话，首次连接自动生成并保存 |

## 登录（vfs.Authenticator）

- **web_qrcode**：`GET passport/newlogin/qrcode/generate.do` 拿 `t`、`ck`、`codeContent`（二维码内容）；每 2 秒 `POST query.do`（表单 `t`、`ck`）。状态 `NEW` → `waiting_scan`，`SCANED` → `scanned`，`CONFIRMED` → 解 `bizExt` 得到 `pds_login_result.refreshToken`，`Kind=done`；`EXPIRED` → `expired`；`CANCELED` → `failed`。本地另有 5 分钟兜底过期。
- **web_login**（`web_login.go`，契约见 docs/drivers.md §3.2）：下发 `webview` 步骤
  - `url`：`https://www.alipan.com/sign/in`（网页版登录页；页面里嵌 passport.alipan.com 的登录框，支持账号密码、短信、扫码与第三方账号）；
  - `success_js`（在主框架执行，只读）：读 `sessionStorage.getItem('token') || localStorage.getItem('token')`，JSON 解析后返回 `{"refresh_token", "user_id", "nick_name"}` 的 JSON 文本（不返回 access_token），读不到返回空串；
  - 不需要 Cookie（`success_cookies`、`cookie_domains` 为空），`timeout_sec` 900，`user_agent` 空。
  - 驱动收到 `webview_result`（也接受单独的令牌字符串）后检查令牌形状（字母数字与 `._-`，16～4096 字符），用网页模式的 `POST auth.alipan.com/v2/account/token`（grant_type=refresh_token）换一次确认有效，保存**换回来的新 refresh_token**（旧的可能随之失效，客户端登录完应清掉内嵌浏览器数据），并补上 user_id / 昵称。之后的设备会话（首次连接自动生成 device_id / device_key）与文件操作和扫码登录完全相同。令牌接口 4xx → `failed`；网络错误 → 可重新提交。
- **paste_token**：登录步骤是 `Kind=input`，字段 `refresh_token`（Secret）。用户在已登录 www.alipan.com 的浏览器开发者工具控制台执行 `JSON.parse(localStorage.token || sessionStorage.token).refresh_token`，复制结果（不含引号）。校验与保存同 web_login；无效时停在输入步骤并提示。开放平台工具得到的令牌不能用在这里。
- **openapi**：`POST /oauth/authorize/qrcode`（client_id、client_secret、scopes `user:base file:all:read file:all:write`）得到 `sid`；轮询 `GET /oauth/qrcode/{sid}/status`：`WaitLogin` / `ScanSuccess` / `LoginSuccess`（带 `authCode`）/ `QRCodeExpired`；成功后用 `authorization_code` 换 refresh_token，并尽量补上 user_id 与昵称。client_id / secret 错误报 `ErrInvalidConfig`。

## 令牌与会话

- access_token 只在内存里；refresh_token 每次刷新都会轮换：新值**先 `Deps.SaveConfig` 成功再使用**。保存失败时新令牌暂存内存、本次操作报 `ErrUnavailable`，下次使用前先补存。
- 网页端：`POST auth/v2/account/token`；开放平台：`POST /oauth/access_token`（grant_type=refresh_token）。令牌接口的 4xx 一律归为 `ErrAuthExpired`（存储状态变为「需要重新登录」）。
- 业务接口返回 `AccessTokenInvalid` / `AccessTokenExpired` / `I400JD` 时刷新一次再重试；网页端返回 `DeviceSessionSignatureInvalid` / `UserDeviceOffline` 时重建设备会话再重试一次。
- 网页端每个请求带 `Authorization`、`X-Device-Id`、`X-Signature`、`X-Request-Id`、`X-Canary`、`Origin` / `Referer`。

## 寻址与缓存

- 按 file_id 寻址。驱动内存里维护「路径 → 文件信息」与「file_id → 路径」缓存，条目 5 分钟过期；列目录时把一页里的子项全部写入缓存。
- 缓存未命中时：开放平台且根为 `root` 用 `openFile/get_by_path`；其他情况分页列父目录查找。
- Stat / Open / 写操作前对缓存命中的条目用 file_id 再确认一次名字与父目录，别的客户端改名、删除后旧路径立即失效（`ErrNotExist`）并重查。
- 缓存不持久化到 `Deps.CacheDir`（重启后按需重建）。

## 功能

| 能力 | 网页端 | 开放平台 | 说明 |
|---|---|---|---|
| 列表分页 | `/adrive/v3/file/list` | `openFile/list` | `ListOptions.Cursor` 透传 `next_marker`，每页最多 100 |
| 元信息 | `/v2/file/get` | `openFile/get` | 文件带 `sha1`（`content_hash`） |
| 读取 / 区间 | `get_download_url` | `getDownloadUrl` | 下载地址按 file_id 缓存到过期前 1 分钟；`Range` 读取，403 / 410 换地址重试，服务端忽略 Range 时跳过前缀；长度不足报错 |
| Linker | ✓ | ✓ | 默认 15 分钟，上限 4 小时；网页端带 `Referer` 头 |
| 上传 | `createWithFolders` → 分片 PUT → `complete` | `openFile/create` → … | 见下 |
| 新建目录 | `check_name_mode=refuse` | 同左 | 已存在视为成功，并发安全 |
| 改名 / 移动 | `/v3/file/update`、`/v3/batch` `/file/move` | `openFile/update`、`openFile/move` | 同父目录只改名；跨目录带 `new_name`；`overwrite` 时旧文件先进回收站 |
| 复制（Copier） | `/v3/batch` `/file/copy` | `openFile/copy` | `auto_rename` 后再改成目标名；复制不幂等，网络错误不重试 |
| 删除 | `/v3/batch` `/file/delete` | `openFile/delete` | `Remove` 为永久删除（契约要求） |
| 回收站（Trasher） | `recyclebin/trash`、`recyclebin/restore` | `openFile/recyclebin/trash` | 开放平台没有恢复接口，`Restore` 返回 `ErrNotSupported`；`Purge` 永久删除；标识为 `drive_id:file_id` |
| 搜索（Searcher） | `/adrive/v3/file/search` | `openFile/search` | `name match "…"`，非递归加 `parent_file_id = "…"`；结果沿 parent 链推出路径，过滤到搜索目录与存储根之下 |
| 容量（Quotaer） | `driveCapacityDetails` | `user/getSpaceInfo` | 回收站大小未知（-1） |
| 分享（Sharer） | `share_link/create`、`list`、`cancel` | 不支持 | 提取码必须 4 位字母或数字；`Expires=0` 为永久 |
| Hasher | sha1 | sha1 | 只返回服务端已有的 SHA1 |
| Tester | ✓ | ✓ | 查 drive 并列根目录一条 |

### 上传

- `Features.NeedHash = ["sha1"]`：引擎会先暂存并算出 SHA1。驱动在数据源同时实现 `io.ReaderAt` 与 `io.Seeker` 时计算 `proof_code`（v1：`md5(access_token)` 十六进制前 16 位当无符号整数，对文件大小取模得到偏移，取该处最多 8 字节 base64）先尝试秒传；`proof_code` 依赖当前令牌，每次重试按当时的令牌重新计算。
- 大小未知（`Size < 0`）时驱动自己暂存到 `Deps.SpoolDir` 并算 SHA1，然后同样先试秒传。
- 分片 10 MiB（超过 10000 片时按 MiB 放大），**按顺序**逐片 PUT 预签名地址（不带 Content-Type）；地址过期（403）时调 `get_upload_url` 重新获取；5xx / 429 / 网络错误退避重试，`PartAlreadyExist` 视为成功。
- 数据比声明短 / 长报 `ErrSizeMismatch`，读源出错或取消时放弃；合并前文件不可见，失败后删除本次的待上传记录。
- `Overwrite=false` 时先查同名，存在报 `ErrExist`，创建时再用 `refuse` 防并发；`Overwrite=true` 用 `overwrite`。

## 分享链接（打开别人的分享、转存，docs/drivers.md §5）

实现：`share.go`；模拟接口 `share_fake_test.go`，单测 `share_test.go`。接口来源（2026-12-05 查证）：阿里云 PDS 官方文档（阿里云盘底层是 PDS）的「文件分享相关操作」「GetAsyncTask」「Batch」三页，以及 OpenList `aliyundrive_share` 的接口行为（地址、字段、错误码，**未复制代码**）。

- **识别**：`Hosts` = `.alipan.com`、`.aliyundrive.com`（含 www、无 www 与子域）。`Parse` 认 `/s/<share_id>`、`/s/<share_id>/folder/<file_id>`（子目录）、`/s/<share_id>/preview/<file_id>`（按整个分享打开），也认放在 `#` 后的同样路径；规范地址统一为 `https://www.alipan.com/s/<share_id>[/folder/<file_id>]`；地址参数 `pwd` / `password` / `passcode` / `share_pwd` / `code` 里的提取码优先于引擎从文本识别出的。首页、`/drive/...`（自己的网盘）、快传 `/t/...` 不认。
- **子目录链接**：链接只给出目录的 file_id，`Parse` 是纯函数拿不到路径，所以 `SubPath` 先给占位 `/:folder/<file_id>`（阿里云盘文件名不允许冒号，不会与真实路径冲突）；打开会话时用 `/adrive/v2/file/get_by_share` 沿父目录链走到分享顶层条目，换成真实分享内路径（如 `/资料/子目录`），`Ref().SubPath` 返回真实路径，`List` 也接受占位路径。链接指向文件时从它的上级目录开始；目录不在分享里报 `ErrNotExist`。
- **匿名打开**：`POST /adrive/v3/share_link/get_share_by_anonymous?share_id=`（标题、分享者、过期时间、顶层条目）→ `POST /v2/share_link/get_share_token`（`share_id`、`share_pwd`）换分享令牌 → `POST /adrive/v3/file/list`（`share_id`、`parent_file_id`，根为 `root`，每页 100，按名称升序，`marker` 即续读游标），请求头 `X-Share-Token` 与 `X-Canary: client=web,app=share,...`，不带登录凭据。网盘不给整个分享的文件数与总大小，`FileCount` / `TotalSize` 为 -1，由引擎递归统计。
- **本账号打开**（`ShareOpener`）：网页登录三种模式可用，先确认登录有效（登录失效尽早报 `auth_expired`），浏览走与匿名相同的接口。开放平台模式返回 `ErrNotSupported`，说明改用网页登录（开放平台没有分享转存接口，见下「不确定点」）。
- **会话**：内部维护「分享内路径 → file_id」与「目录 → file_id → 路径」；同目录重名的第二个起加 ` (2)`、` (3)`，同一 file_id 在会话里始终得到同一路径（并发列出也一致）。`ShareEntry.Name` 是真实名字。分享令牌约 2 小时有效，过期前 1 分钟、或服务端报 `ShareLinkTokenInvalid` / `ShareLinkToken.*` 时用提取码自动重新换取（只重试一次）。浏览请求网络错误、429、5xx 退避重试。
- **转存**（`ShareSaver`，只在网页登录模式）：`/v3/batch`，`resource=file`，子请求 `POST /file/copy`，body `file_id`、`share_id`、`auto_rename: true`、`to_parent_file_id`（目标目录）、`to_drive_id`（存储配置的备份盘 / 资源库），外层请求带登录凭据、设备签名与 `X-Share-Token`。每批 50 条（接口上限 100）。子响应带 `async_task_id`（目录转存）时轮询 `POST /v2/async_task/get` 到 `Succeed` / `PartialSucceed` / `Failed`（间隔 1 秒起，最长 30 分钟）。转存不是幂等的：网络错误与 5xx 不重试（这次顺带把存储通用请求里非幂等请求的 5xx 重试也去掉了，复制同理），分享令牌失效的条目换新令牌后只重试一次。匿名会话也能用来转存（分享令牌与账号无关）。
- **冲突策略**：`rename`（默认，阿里云盘自动改名为 `名称(1)`，结果 `Note` 里说明）；`skip` / `error` 由驱动先列目标目录比对同名（`error` 遇到同名直接报 `ErrExist`，一项都不转存）；`overwrite` 返回 `ErrNotSupported`（引擎退回 rename）。
- **结果**：`Saved` 为 `目标目录/真实名字`（自动改名后的名字网盘不返回，以网盘为准）；单项普通错误记在 `Failed`；异步任务部分成功写进 `Note`。容量不足、超过单次转存上限、要求人工验证、限流、登录失效、分享失效属于「其余条目也不会成功」的错误：记完本批已返回的各项结果后停止，返回错误与已完成的部分结果。
- **缓存**：转存结束后清掉驱动自己对目标目录的「路径 → file_id」缓存。`vfs.Deps` 目前没有目录缓存失效的回调（drivers.md §5 第 5 条提到的），引擎需要在 `SaveShare` 返回后自己让目标目录的列表缓存失效。
- **错误**：`InvalidResource.SharePwd`（含其他带 `SharePwd` 的码）→ `ErrSharePassword`（没给提取码说「需要提取码」，给了说「提取码不正确」）；`ShareLink.Expired` / `Cancelled` / `Forbidden` / `NotFound.ShareLink` / `InvalidParameter.ShareId` / 其他 `ShareLink.*` → `ErrShareUnavailable`；错误码含 captcha / verif / slider / risk / punish，或返回 HTML 滑块 / 验证码拦截页 → `ErrVerificationRequired`（不重试、不绕过，提示到浏览器里打开链接完成验证）；`ParamFlowException` / `TooManyRequests` / 429 → `ErrRateLimited`；`QuotaExhausted.*`、含 `Exceed` / `OverLimit` / `LimitReached` / `TooManyFiles` 的码 → `ErrQuotaExceeded`。说明里不含令牌、提取码。
- **只用账号自身权益**：不绕过单次转存上限、限速与风控；服务端拒绝就如实返回。

### 分享相关的不确定点（需真实链接手测）

1. **转存接口**：PDS 文档写的是单独的 `/v2/file/copy`（带 `share_id`，同时要登录令牌与分享令牌）；网页端常见用法是 `/v3/batch` 子请求 `/file/copy`。我们用后者（与本驱动已实测的复制同一个批量接口），没实测过带 `share_id` 的转存。
2. **异步任务查询**：用 PDS 标准的 `/v2/async_task/get`；网页端是否另有 `/adrive/...` 前缀的版本未查证。状态字段先读 `state`，没有时读旧的 `status`。
3. **非会员单次转存上限**：没查到阿里云盘的具体错误码，按含 `Exceed` / `OverLimit` 等关键词归为 `quota_exceeded`；如手测报出别的码，需要补进映射。
4. **风控**：没查到阿里云盘分享接口的验证码错误码，按关键词与 HTML 拦截页识别。
5. **`get_share_by_anonymous` 字段**：`file_count` 只是顶层条目数，所以不填 `ShareInfo.FileCount`；创建时间字段可能没有。
6. **开放平台**：没查到开放平台提供分享浏览 / 转存接口，按不支持处理；开放平台模式的存储打开分享时引擎会退回匿名浏览，转存需要另添加一个网页登录的存储。

手测：`LEMUNI_ALIYUNDRIVE_CONFIG=<网页登录的配置文件> LEMUNI_MANUAL_SHARE_URL=<分享地址> LEMUNI_MANUAL_SHARE_PWD=<提取码，可省> go test ./internal/drivers/aliyundrive -run TestManualShare -v`：匿名与本账号各列一次，选一项（优先最小的文件）转存到 `/lemuni-share-test/`，核对类型与大小后删除该目录（永久删除）。

## 错误归类

`NotFound.*` → `ErrNotExist`；`AlreadyExist.*` → `ErrExist`；`QuotaExhausted.*` → `ErrQuotaExceeded`；`TooManyRequests` / 429 → `ErrRateLimited`（带 `Retry`）；`Forbidden*` / 403 → `ErrPermission`；令牌类错误 / 401 → `ErrAuthExpired`；5xx → `ErrUnavailable`；其他 4xx → `ErrConflict`；错误码像验证码 / 风控，或返回 HTML 拦截页 → `ErrVerificationRequired`（不重试）。错误说明只保留服务端的 code / message（截掉 `http` 之后的内容并限长），不包含请求地址（下载、上传地址带签名）与任何令牌。

## 测试

- `aliyundrive_test.go` + `fake_test.go`：httptest 模拟两套接口（含 refresh_token 轮换、secp256k1 验签、分片顺序与 Content-Type 校验、秒传 proof_code 校验、回收站、分享、搜索），对网页端、开放平台、开放平台子目录根三种配置各跑一遍 `vfstest.Run`；另有扫码状态机（两种方式）、令牌先保存后使用、保存失败暂存、会话重建、外部改名失效、分片 503 重试、secp256k1 测试向量等单测。
- `share_test.go` + `share_fake_test.go`：分享链接解析表、匿名浏览（重名、嵌套、分页、重复列出路径不变、并发）、提取码、失效 / 风控、令牌过期重取、子目录链接、转存（异步任务、分批 50/50/20、冲突策略、上限、单项失败、任务失败、容量不足、令牌过期、匿名会话转存）、开放平台不支持。
- 真实账号：`scripts/manual/aliyundrive.sh login|test`（凭据只在 `.secrets/`）；分享链接手测见上「分享链接」。
