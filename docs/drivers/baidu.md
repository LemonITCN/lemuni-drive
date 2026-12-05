# 百度网盘（baidu）

代码：`lemuni-drive-core/internal/drivers/baidu`。驱动 ID `baidu`，分组 `netdisk`。

只使用账号本身的权益：不实现任何绕过限速、风控、会员限制的功能。触发风控（errno -62 需要人工验证）时直接报错，让用户去官方网页 / App 处理。

## 1. 登录方式

字段 `login_mode`：

| 值 | 说明 | 哪些界面能用 | 写进配置的凭据 |
|---|---|---|---|
| `web_qrcode`（默认） | 百度账号网页扫码登录，之后调用网页端接口 | 全部 | `cookie`（BDUSS、STOKEN、PTOKEN，Secret）、`username` |
| `web_login` | 客户端内嵌百度官方登录页：账号密码、短信验证码、扫码、QQ / 微信 / 微博等第三方，安全验证由用户在页面里完成；之后同网页模式 | 只有图形客户端（`AuthInfo.WebViewModes`） | 同上 |
| `paste_cookie` | 粘贴已登录浏览器的 Cookie，校验后同网页模式 | 全部 | 同上 |
| `openapi_device` | 用户自己在百度网盘开放平台（pan.baidu.com/union）创建应用，设备码授权，调用开放平台接口 | 全部 | `access_token`、`refresh_token`（Secret）、`expires_at`、`username` |

表单（docs/drivers.md §3.3）：`cookie`、`username`、`access_token`、`refresh_token`、`expires_at` 都是 `from_auth`，不在表单里出现；粘贴 Cookie 的输入框在登录步骤（`input`）里。`app_key` / `secret_key` 只在 `openapi_device` 下显示且必填。`DriverInfo.AccountField = "username"`：四种方式登录成功后都填写百度账号名，界面显示「已登录：<账号>」——网页三种方式取 `gettemplatevariable` 的 `username`（扫码登录在换到 Cookie 后也调一次，2026-12-04 用户实测扫码接口的 `user.username` 对部分账号为空，界面账号一栏是空的；取不到时才退回扫码接口给的用户名 / 显示名），开放平台取 `xpan/nas?method=uinfo` 的 `baidu_name`（没有时用 `netdisk_name`）。2026-12-04 用真实账号确认这两个接口都能返回账号名。

前三种是网页模式（Cookie，支持回收站与分享），和开放平台共用一套文件逻辑（`storage.go`），区别只在 `client`（地址、认证、公共参数）。三种网页方式得到的 `cookie` 格式相同，切换方式不影响已有文件操作。

### 1.1 网页扫码（`web_auth.go`）

1. `GET passport.baidu.com/v2/api/getqrcode?lp=pc&qrloginfrom=pc&apiver=v3&tpl=netdisk` → `sign`、`imgurl`。驱动下载 `imgurl` 的图片（只接受百度域名、image/*、≤1 MiB），以 `QRImage`（data URL）交给界面。
2. `GET passport.baidu.com/channel/unicast?channel_id=<sign>&callback=cb` 长轮询（单次最多 35 秒，超时视为无变化）。响应是 JSONP：
   - `errno=1`：无变化，继续等待；
   - `errno=0`，`channel_v`（字符串化的 JSON）里 `status=1`：已扫码（`Status=scanned`）；`status=2`：手机上取消，回到等待扫码；没有 `status` 且有 `v`：已确认；
   - 其他 errno：二维码失效（`Kind=expired`，界面重新 `StartAuth`）。另外本地 3 分钟后也视为过期。
3. `GET passport.baidu.com/v3/login/main/qrbdusslogin?bduss=<v>&tpl=netdisk&qrcode=1&loginVersion=v4&apiver=v3` → 单引号的宽松 JSON（`looseJSON` 统一整理），`code=110000` 成功；`data.session.bduss`、`ptoken`、`stokenList`（HTML 转义的数组，元素「产品#stoken」，取 `netdisk`）。
4. 拼成 `BDUSS=…; STOKEN=…; PTOKEN=…` 写进 `cookie`。
5. 用这组 Cookie 调一次 `gettemplatevariable`（同 §1.2 第 3 步）确认对网盘有效并取账号名；百度报登录失效 → `failed`，网络错误不阻断登录（账号名退回扫码接口给的）。

Cookie 没有刷新机制，失效（errno -6 / 31045、bdstoken 取不到）时报 `ErrAuthExpired`，界面提示重新登录。

### 1.2 内嵌百度官方登录页（`web_login`，`web_login.go`）

下发的 `webview` 步骤（契约见 docs/drivers.md §3.2）：

| 项 | 值 |
|---|---|
| `url` | `https://passport.baidu.com/v2/?login&tpl=netdisk&u=https%3A%2F%2Fpan.baidu.com%2Fdisk%2Fmain`（百度账号独立登录页，`tpl=netdisk` 表示登录网盘，登录后回网盘首页） |
| `success_cookies` | `[{domain: "baidu.com", name: "BDUSS"}]` |
| `after_urls` | `https://passport.baidu.com/v3/login/api/auth/?return_type=5&tpl=netdisk&u=https%3A%2F%2Fpan.baidu.com%2Fdisk%2Fhome`（已登录时 passport 带着网盘的 STOKEN 重定向回 pan.baidu.com，把 STOKEN 写在 pan.baidu.com 域） |
| `cookie_domains` | `["baidu.com"]` |
| `cookie_urls` | `https://pan.baidu.com/`、`https://passport.baidu.com/`、`https://www.baidu.com/` |
| `user_agent` | 空（用内嵌浏览器默认值；手机上 passport 会自动换成移动版页面） |
| `timeout_sec` | 900 |

驱动校验：

1. 只取 `baidu.com` 及其子域名的 Cookie，其他域名（包括 `evilbaidu.com`、`baidu.com.x.y` 这类）与名字 / 值含非法字符的一律丢弃；
2. `BDUSS`（优先 `.baidu.com`）必须有；`STOKEN` 只取 `pan.baidu.com` 域（或其他非 passport 域）的——`passport.baidu.com` 域下的 STOKEN 是账号中心自己的，不能用于网盘；`PTOKEN` 取 `passport.baidu.com` 域的；其他 Cookie 不保存；
3. 拼成 `BDUSS=…; STOKEN=…; PTOKEN=…`，调 `GET pan.baidu.com/api/gettemplatevariable?fields=["bdstoken","token","uk","username"]` 确认能拿到 bdstoken（同时取账号名）；errno -6 等登录失效 → `failed`，网络错误 → 可重新提交；
4. 结果 `{login_mode: "web_login", cookie, username}`，之后的文件操作与扫码登录完全相同。没有 STOKEN 时仍可用，只是分享功能不可用。

### 1.3 粘贴 Cookie（`paste_cookie`）

登录步骤是 `Kind=input`，字段 `cookie`（多行、Secret）。用户在已登录 pan.baidu.com 的浏览器里打开开发者工具 → 网络，复制任一网盘请求的请求头 `Cookie` 整段粘贴（可带「Cookie:」前缀与换行，会整理成一行）。至少要有 BDUSS；分享功能还需要 STOKEN。驱动调同一个 gettemplatevariable 确认有效后保存整段 Cookie；无效时停在输入步骤并提示原因。

### 1.4 开放平台设备码（`openapi_auth.go`）

改写自同作者 MIT 仓库 Lemi `lemi-service/internal/backup/target/baidu.go`：

- `GET openapi.baidu.com/oauth/2.0/device/code?response_type=device_code&client_id=<AppKey>&scope=basic,netdisk` → 展示 `qrcode_url` 图片（`Kind=qrcode`，下载失败则 `Kind=url`）、`verification_url` 与 `user_code`；
- 按 `interval`（至少 5 秒）轮询 `oauth/2.0/token?grant_type=device_token`：`authorization_pending` 继续、`slow_down` 间隔加 5 秒、`expired_token` 过期；
- 授权成功后用新令牌调一次 `GET pan.baidu.com/rest/2.0/xpan/nas?method=uinfo` 取 `baidu_name` 作为账号名（失败只是不显示账号，不影响授权）；
- access_token 30 天，剩余不到 24 小时主动刷新；refresh_token 只能用一次，新令牌先 `Deps.SaveConfig` 再使用；同进程多个实例共享刚换到的令牌；接口报令牌失效（errno -6 / 20016 / 20017 / 31045，PCS error_code 110 / 111）时强制刷新一次。
- **未审核的应用每小时只能调用 10 次接口、最多 10 个用户**（字段说明里已写明），只适合试用；日常使用要在开放平台提交审核，或改用网页扫码登录。

## 2. 接口对照

| 能力 | 网页模式（Cookie + `app_id=250528&web=1&clienttype=0&channel=chunlei`，写操作带 `bdstoken`） | 开放平台模式（`access_token`） |
|---|---|---|
| bdstoken | `GET /api/gettemplatevariable?fields=["bdstoken",…]` | — |
| 列表（分页） | `GET /api/list?dir&page&num&order=name` | `GET /rest/2.0/xpan/file?method=list&dir&start&limit&order=name` |
| 元信息 | `GET /api/filemetas?target=["路径"]&dlink=0/1`（按路径） | 列父目录按名字匹配；下载地址用 `GET /rest/2.0/xpan/multimedia?method=filemetas&fsids=[id]&dlink=1` |
| 下载 | dlink + Cookie + UA（默认 `netdisk`），支持 Range | dlink + `access_token` + UA `pan.baidu.com`，支持 Range |
| 预上传 | `POST /api/precreate` | `POST /rest/2.0/xpan/file?method=precreate` |
| 上传域名 | `GET d.pcs.baidu.com/rest/2.0/pcs/file?method=locateupload&appid=250528&upload_version=2.0` | 同左 |
| 分片 | `POST <上传域名>/rest/2.0/pcs/superfile2?method=upload&type=tmpfile&uploadid&partseq` | 同左 |
| 合并 / 建目录 | `POST /api/create`（`isdir=0/1`，`rtype` 0 冲突报错 / 3 覆盖） | `POST /rest/2.0/xpan/file?method=create` |
| 移动 / 复制 / 改名 / 删除 | `POST /api/filemanager?opera=…&async=0` | `POST /rest/2.0/xpan/file?method=filemanager&opera=…` |
| 搜索 | `GET /api/search?key&dir&recursion&page&num` | `GET /rest/2.0/xpan/file?method=search…` |
| 容量 | `GET /api/quota?checkfree=1` | 同左（带 access_token） |
| 回收站 | `POST /api/recycle/restore`、`/api/recycle/delete`（`fidlist=[fs_id]`） | 不支持 |
| 分享 | `POST /share/set`（`fid_list`、`period`、`pwd`、`schannel=4`）、`GET /share/record`、`POST /share/cancel` | 不支持 |

## 3. 实现要点

- **上传**：先暂存到 `Deps.SpoolDir`（预上传必须先给出每片 MD5），同时算整文件 MD5 与前 256 KiB 的 MD5（`content-md5` / `slice-md5`），云端已有相同内容时秒传（`return_type=2`）。分片大小：≤4 GB 用 4 MiB，≤16 GB 用 16 MiB，否则 32 MiB（最多 1024 片），超过账号权益时由百度返回错误（31365 → `ErrTooLarge`）。文件在 `create` 之前不可见，数据源出错、取消、长度不符都不会留下半个文件。每片上传后核对返回的 MD5。`locateupload` 返回的域名只接受百度自己的 https 域名，否则退回默认 PCS 地址。
- **NeedHash 不声明**：驱动自己暂存并计算全部需要的哈希（每片 MD5 本来就要读一遍数据），声明了反而让引擎多暂存一次。调用方给了 `Hashes["md5"]` 时会核对，不一致报 `ErrConflict`。
- **路径 → fs_id 缓存**：列表、查询、上传、建目录后记录；删除、移动、回收后按前缀清除；开放平台下载先用缓存里的 fs_id，查不到或路径不符时清缓存重查一次。缓存只在内存里。
- **删除**：百度的删除一律进网盘回收站。`Remove`（永久删除）在网页模式下随后用 `fs_id` 从回收站清除（尽力而为，失败只记警告日志）；开放平台没有回收站接口，条目会留在百度回收站里，按百度规则过期。`Trash` / `Restore` / `Purge`（网页模式）的 trashID 就是 `fs_id`。
- **移动 / 复制**：先确认源存在、目标冲突（`overwrite=false` 报 `ErrExist`，目标是目录时不覆盖），自动建目标父目录；同目录改名走 `opera=rename`。
- **直链（Linker）**：不自动跟随重定向，取 dlink 302 之后的地址返回——返回的地址里不含 Cookie / access_token，只需要带 `Header` 里的 User-Agent。最终地址可能与服务端 IP 绑定。
- **分享**：提取码 4 位字母数字（不填时随机生成）；有效期只能是 1 / 7 / 30 / 365 天或永久，取不短于要求的最小值；返回的链接带 `?pwd=`。
- **错误**：errno -9 / -3 / 31066 → `ErrNotExist`；-6 / 31045 / 20016 / 20017（PCS 110 / 111）→ `ErrAuthExpired`；31034 / 20012 / 9013 / -62 → `ErrRateLimited`（31034 先按 3 / 10 / 30 秒退避三次）；-8 / 31061 → `ErrExist`；-10 → `ErrQuotaExceeded`；-7 / 31062 / 31064 → `ErrInvalidPath`。批量操作 errno 12 时取 `info` 里第一个失败项的错误码。网络错误、408 / 429 / 5xx 指数退避重试最多 5 次。错误文本里不出现地址、Cookie、令牌（`url.Error` 只取内层错误）。
- **凭据**：Cookie 只发给百度自己的域名（`trusted`），dlink / 上传域名同样校验；日志与错误不含凭据。

## 4. 特性与限制

- 实现：`Storage`、`Mover`、`Copier`、`Linker`、`Quotaer`、`Searcher`、`Tester`、`Authenticator`（四种登录方式）；网页模式（`web_qrcode` / `web_login` / `paste_cookie`）另有 `Trasher`、`Sharer`。打开与转存别人的分享见 §6（`ShareOpener` / `ShareSaver` 两种模式都实现，开放平台模式返回 `not_supported`）。未实现 `MultipartPutter`（百度上传任务有效期短，二期再做断点续传）、`Hasher`（网页端返回的 md5 经过百度变换，不能当标准 MD5，只放在 `Entry.Hashes["baidu_md5"]` 展示）、`ChangeWatcher`、`URLFetcher`（离线下载，后续）。
- `Features`：`NoEmptyFile`（开放平台明确不支持空文件；网页端未验证，统一按不支持）、文件名不能含 `\ ? | " < > : *`、文件名最长 255 字节。
- 分片串行上传；单文件上限取决于会员等级（普通用户 4 GB）。
- 搜索必须有关键字。

## 5. 接口来源与不确定点（查证日期 2026-12-04）

- 内嵌登录页（2026-12-04 查证）：`curl` 确认 `passport.baidu.com/v2/?login&tpl=netdisk&u=…` 返回「登录百度账号」页面；`pan.baidu.com/disk/home` 未登录时 302 到 `pan.baidu.com/login?redirecturl=…`（网盘自己的登录落地页，内嵌 passport 登录框，也可作为备选入口）；`passport.baidu.com/v3/login/api/auth/?return_type=5&tpl=netdisk&u=…` 未登录时 302 到 wappass 再回网盘（带 errno），登录后带 STOKEN 回网盘的行为参考 BaiduPCS-Go 等开源项目的公开描述（未复制代码），**尚未用真实账号在内嵌浏览器里走通**；用真实账号确认 gettemplatevariable 的 fields 可以要 `username`。不确定点：百度是否对内嵌浏览器的 User-Agent 区别对待；登录后 STOKEN 是否总在 pan.baidu.com 域（驱动兼容 .baidu.com 域）；手机上第三方登录（微信 / QQ）拉起 App 后能否回到内嵌页面。

- 开放平台：百度网盘开放平台官方文档 pan.baidu.com/union/doc/（设备码授权、precreate / superfile2 / create、filemetas、list、search、filemanager、quota、错误码），沿用 Lemi 在 2026-11 查证的结论。
- 网页扫码登录：参考开源项目 BANKA2017/get-bduss 的公开行为描述（getqrcode → unicast → qrbdusslogin，stokenList 取 netdisk）理解流程，代码自行实现。
- 网页端文件接口：参考 OpenList（baidu_netdisk / baidu_photo 驱动）与 BaiduPCS-Go 的接口行为及百度网盘网页端请求理解，未复制任何代码（二者均为 AGPL / GPL）。分享接口（§6）参考 BaiduPanFilesTransfers（GPL-3.0）的公开请求参数与错误码说明理解流程，并用公开分享链接匿名实测，未复制代码。

尚未用真实账号验证、手测时重点关注（`scripts/manual/baidu.sh`）：

1. 网页模式 dlink 下载要求的 User-Agent（默认 `netdisk`，可在高级设置 `user_agent` 里改），以及重定向后的地址是否只需 UA。
2. `/api/precreate` 在网页模式下是否按 `content-md5` / `slice-md5` 秒传，以及秒传时是否返回 `info`（不返回时驱动会再查一次）。
3. `/api/filemetas` 对不存在路径的返回（按 errno 12 + info[].errno -9 处理，也接受直接 -9）。
4. `/api/list` 对文件路径的返回（驱动在第一页为空时会再查一次元信息区分「不存在 / 不是目录」）。
5. unicast 除 1 以外的非 0 errno 的确切含义（一律按二维码失效处理）。
6. `/share/record` 是否返回提取码 `passwd`（不返回时 `ListShares` 里提取码为空）。
7. 网页模式空文件是否可以上传（目前声明不支持）。
8. 开放平台未审核应用的可写目录是否限于 `/apps/<应用名>`（字段说明里已提示）。

## 6. 分享链接：打开、浏览、转存（`share.go`，2026-12-05）

契约见 docs/drivers.md §5、`internal/vfs/share.go`。

### 6.1 识别（`parseShareURL`）

域名：`pan.baidu.com`、`yun.baidu.com`、`wangpan.baidu.com`（2026-12-05 实测三个都能打开 `/s/` 链接；`m.pan.baidu.com`、`www.yun.baidu.com` 等不存在）。移动端链接同样在 `pan.baidu.com` 下。

| 形态 | 分享 ID |
|---|---|
| `/s/1xxxx`（可带 `?pwd=abcd`、`#list/path=…`） | `1xxxx` |
| `/e/1xxxx` | `1xxxx` |
| `/share/init?surl=xxxx[&pwd=]`、`/wap/init?surl=xxxx` | `1` + surl（这两个页面的 surl 是短链去掉开头的 1） |
| `/wap/link?surl=1xxxx` | surl（带 1） |

分享 ID 必须以 `1` 开头（百度短链都是）；规范地址 `https://pan.baidu.com/s/<ID>`。提取码取地址里的 `pwd`（4–8 位字母数字，否则丢弃），没有时用引擎从附近文本识别的。旧的 `/share/link?shareid=&uk=` 百度已下线（实测 404），不识别。`#list/path=` 里是分享者网盘的真实路径，无法对应到分享内路径，`SubPath` 一律为空。

### 6.2 接口（2026-12-05 用 GitHub 上公开的分享链接匿名实测，转存接口未用真实账号验证）

| 步骤 | 请求 | 说明 |
|---|---|---|
| 校验提取码 | `POST /share/verify?surl=<ID 去掉开头的 1>&t=<毫秒>`，表单 `pwd`、`vcode=`、`vcode_str=`，Referer `https://pan.baidu.com/share/init?surl=…` | 成功返回 `randsk`，之后以 Cookie `BDCLND=<randsk>` 访问；错误提取码 `-9` |
| 分享信息 | `GET /api/shorturlinfo?shorturl=<ID>&root=1` | `shareid`、`uk`、`title`、`ctime`、`share_username`（打码的昵称）；未校验时 `-9`，取消 `-21`，不存在 `140` |
| 列表 | `GET /share/list?shorturl=<ID 去掉 1>&root=1`（根）或 `&dir=<真实路径>`，`page`、`num=100`、`order=name` | 根目录条目的 `path` 是分享者网盘里的真实路径；数字字段在根目录是字符串、子目录是数字（`bdInt` 兼容）；`dir` 不在分享里时 `errno 2` |
| 转存 | `POST /share/transfer?shareid&from=<uk>&sekey=<randsk 解码>&ondup&async=1`（带 `bdstoken` 与 `BDCLND`），表单 `fsidlist=[fs_id,…]`、`path=<目标目录>` | 返回 `extra.list[]`（`from`、`to`、`from_fs_id`）；`task_id` 非 0 时轮询 `GET /share/taskquery?taskid=` 到 `status=success / failed` |

公共参数与文件接口相同（`app_id=250528&web=1&clienttype=0&channel=chunlei`，实测 `web=1` 与网页端用的 `web=5` 都可以）。

### 6.3 实现

- **匿名打开**：实测不登录可以校验提取码、取信息、列目录，所以注册了 `OpenAnonymous`（只用 `deps.HTTPClient`，不带任何账号 Cookie）。
- **登录打开**：网页三种登录方式用本账号 Cookie 走同一套请求；`openapi_device` 返回 `not_supported`，说明改用网页登录。
- **会话**：内部维护「分享内路径 → 真实路径」与每个目录的命名表（按 `fs_id` 记住分配过的名字，翻页、重复列出时名字不变）。同目录重名时第二个起加 ` (2)`、` (3)`……（文件加在扩展名之前，如 `报告 (2).pdf`；目录加在末尾）。只能列出此前列出过的目录（或根），否则 `not_found`。分页游标是页码。
- **令牌过期**：任何请求返回提取码校验失败（`-9` / `-12`）且会话有提取码时，重新校验一次再试；并发请求只有一个去重新校验。
- **转存**：匿名会话或别的存储打开的会话先用本账号重新校验一次。每次请求最多 100 个条目（`shareSaveBatch`，百度批量操作上限 999），按批顺序执行并汇报进度。冲突策略：`rename` → `ondup=newcopy`（网盘自动改名，结果里说明）；`overwrite` → `ondup=overwrite`；`skip` / `error` 由驱动先列出目标目录比对名字（跳过 / 报 `already_exists`），之后不带 `ondup`。转存后清掉目标目录下的路径缓存。`Saved` 取网盘返回的 `to`，拿不到时为「目标目录/名字」。
- **单次转存上限**：上限由百度按账号会员等级决定（返回 `errno 12`，带 `target_file_nums` / `target_file_nums_limit` 时写进说明）。驱动映射为 `quota_exceeded` 并停止，**不会**为了绕过上限自动拆得更小重试。
- 提取码、randsk 只在内存里，不进日志与错误信息。

### 6.4 错误映射（分享接口的 errno 与文件接口含义不同，单独映射）

| errno | 统一错误 |
|---|---|
| -9、-12 | `share_password_required`（有提取码时说明「提取码错误」，没有时「需要提取码」） |
| -62（输错次数过多，要求验证码）、-19、-20、9019（need verify）、9400、9500 | `verification_required`（提示在浏览器里打开链接完成验证，不重试） |
| -7、-8、-21、105、115、116、117、140、-70，打开阶段的 2 | `share_unavailable` |
| 列表阶段的 2 | `not_found`（分享里没有这个目录） |
| 转存：-30、4、-8 | `already_exists` |
| 转存：-32、-10、20（空间不足）、-33（单次条目过多）、12（超过单次转存上限） | `quota_exceeded` |
| 转存：111（其他转存任务进行中）、-31、31、114 | `unavailable` |
| -6、-4、31045，转存的 3 | `auth_expired` |
| 31034 等限流 | `rate_limited` |
| 9100、9200、9300（账号违规被限制） | `permission_denied` |

### 6.5 不确定点（需要真实账号手测：`LEMUNI_MANUAL_SHARE_URL` / `LEMUNI_MANUAL_SHARE_PWD`）

1. `/share/transfer` 的 `ondup=overwrite` 是否被接受（不接受时百度会报错，可改为引擎退回 rename）；
2. 超过单次转存上限时是否总是 `errno 12` 且带 `target_file_nums_limit`；
3. 异步任务 `taskquery` 的 `status` 取值与成功时返回的列表字段；
4. 分享的过期时间：`shorturlinfo.expiredtype` 的含义未确认（0 是永久），所以 `ShareInfo.Expires` 暂时一律为空；`fcount` 只是顶层条目数，`FileCount` / `TotalSize` 给 -1 由引擎统计；
5. 匿名访问频繁时百度是否更容易要求验证（`9019` / `-62`），出现时只报错不重试。

手测：`LEMUNI_MANUAL_SHARE_URL='https://pan.baidu.com/s/1…?pwd=…' go test ./internal/drivers/baidu -run TestManualShare -v`：只设链接时匿名打开并列出（2026-12-05 已用公开链接跑通，提取码错误 / 已取消 / 不存在的链接也已核对映射）；同时设 `LEMUNI_BAIDU_CONFIG`（网页登录的配置文件）时再以本账号打开，把根目录里最小的文件转存到 `/lemuni-share-test/<时间>/`，核对大小后删除整个 `/lemuni-share-test`。
