# 百度网盘（baidu）

代码：`lemuni-drive-core/internal/drivers/baidu`。驱动 ID `baidu`，分组 `netdisk`。

只使用账号本身的权益：不实现任何绕过限速、风控、会员限制的功能。触发风控（errno -62 需要人工验证）时直接报错，让用户去官方网页 / App 处理。

## 1. 登录方式

字段 `login_mode`：

| 值 | 说明 | 写进配置的凭据 |
|---|---|---|
| `web_qrcode`（默认） | 百度账号网页扫码登录，之后调用网页端接口 | `cookie`（BDUSS、STOKEN、PTOKEN，Secret）、`username` |
| `openapi_device` | 用户自己在百度网盘开放平台（pan.baidu.com/union）创建应用，设备码授权，调用开放平台接口 | `access_token`、`refresh_token`（Secret）、`expires_at` |

两种方式共用一套文件逻辑（`storage.go`），区别只在 `client`（地址、认证、公共参数）。

### 1.1 网页扫码（`web_auth.go`）

1. `GET passport.baidu.com/v2/api/getqrcode?lp=pc&qrloginfrom=pc&apiver=v3&tpl=netdisk` → `sign`、`imgurl`。驱动下载 `imgurl` 的图片（只接受百度域名、image/*、≤1 MiB），以 `QRImage`（data URL）交给界面。
2. `GET passport.baidu.com/channel/unicast?channel_id=<sign>&callback=cb` 长轮询（单次最多 35 秒，超时视为无变化）。响应是 JSONP：
   - `errno=1`：无变化，继续等待；
   - `errno=0`，`channel_v`（字符串化的 JSON）里 `status=1`：已扫码（`Status=scanned`）；`status=2`：手机上取消，回到等待扫码；没有 `status` 且有 `v`：已确认；
   - 其他 errno：二维码失效（`Kind=expired`，界面重新 `StartAuth`）。另外本地 3 分钟后也视为过期。
3. `GET passport.baidu.com/v3/login/main/qrbdusslogin?bduss=<v>&tpl=netdisk&qrcode=1&loginVersion=v4&apiver=v3` → 单引号的宽松 JSON（`looseJSON` 统一整理），`code=110000` 成功；`data.session.bduss`、`ptoken`、`stokenList`（HTML 转义的数组，元素「产品#stoken」，取 `netdisk`）。
4. 拼成 `BDUSS=…; STOKEN=…; PTOKEN=…` 写进 `cookie`。

用户也可以把浏览器里的 Cookie 粘贴到 `cookie` 字段（至少含 BDUSS；分享需要 STOKEN）。Cookie 没有刷新机制，失效（errno -6 / 31045、bdstoken 取不到）时报 `ErrAuthExpired`，界面提示重新扫码。

### 1.2 开放平台设备码（`openapi_auth.go`）

改写自同作者 MIT 仓库 Lemi `lemi-service/internal/backup/target/baidu.go`：

- `GET openapi.baidu.com/oauth/2.0/device/code?response_type=device_code&client_id=<AppKey>&scope=basic,netdisk` → 展示 `qrcode_url` 图片（`Kind=qrcode`，下载失败则 `Kind=url`）、`verification_url` 与 `user_code`；
- 按 `interval`（至少 5 秒）轮询 `oauth/2.0/token?grant_type=device_token`：`authorization_pending` 继续、`slow_down` 间隔加 5 秒、`expired_token` 过期；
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

- 实现：`Storage`、`Mover`、`Copier`、`Linker`、`Quotaer`、`Searcher`、`Tester`、`Authenticator`；网页模式另有 `Trasher`、`Sharer`。未实现 `MultipartPutter`（百度上传任务有效期短，二期再做断点续传）、`Hasher`（网页端返回的 md5 经过百度变换，不能当标准 MD5，只放在 `Entry.Hashes["baidu_md5"]` 展示）、`ChangeWatcher`、`URLFetcher`（离线下载，后续）。
- `Features`：`NoEmptyFile`（开放平台明确不支持空文件；网页端未验证，统一按不支持）、文件名不能含 `\ ? | " < > : *`、文件名最长 255 字节。
- 分片串行上传；单文件上限取决于会员等级（普通用户 4 GB）。
- 搜索必须有关键字。

## 5. 接口来源与不确定点（查证日期 2026-12-04）

- 开放平台：百度网盘开放平台官方文档 pan.baidu.com/union/doc/（设备码授权、precreate / superfile2 / create、filemetas、list、search、filemanager、quota、错误码），沿用 Lemi 在 2026-11 查证的结论。
- 网页扫码登录：参考开源项目 BANKA2017/get-bduss 的公开行为描述（getqrcode → unicast → qrbdusslogin，stokenList 取 netdisk）理解流程，代码自行实现。
- 网页端文件接口：参考 OpenList（baidu_netdisk / baidu_photo 驱动）与 BaiduPCS-Go 的接口行为及百度网盘网页端请求理解，未复制任何代码（二者均为 AGPL / GPL）。

尚未用真实账号验证、手测时重点关注（`scripts/manual/baidu.sh`）：

1. 网页模式 dlink 下载要求的 User-Agent（默认 `netdisk`，可在高级设置 `user_agent` 里改），以及重定向后的地址是否只需 UA。
2. `/api/precreate` 在网页模式下是否按 `content-md5` / `slice-md5` 秒传，以及秒传时是否返回 `info`（不返回时驱动会再查一次）。
3. `/api/filemetas` 对不存在路径的返回（按 errno 12 + info[].errno -9 处理，也接受直接 -9）。
4. `/api/list` 对文件路径的返回（驱动在第一页为空时会再查一次元信息区分「不存在 / 不是目录」）。
5. unicast 除 1 以外的非 0 errno 的确切含义（一律按二维码失效处理）。
6. `/share/record` 是否返回提取码 `passwd`（不返回时 `ListShares` 里提取码为空）。
7. 网页模式空文件是否可以上传（目前声明不支持）。
8. 开放平台未审核应用的可写目录是否限于 `/apps/<应用名>`（字段说明里已提示）。
