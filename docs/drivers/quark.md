# quark — 夸克网盘

实现：`lemuni-drive-core/internal/drivers/quark`（UC 网盘 `uc` 复用同一实现，见 [uc.md](uc.md)）。路径解析、路径 → ID 缓存、覆盖语义、暂存与哈希、区间下载、移动 / 复制组合、搜索结果还原路径由公共框架 `internal/drivers/netdisk` 完成（夸克、UC、115、123、天翼共用）。

只使用账号本身的权益：不做多线程加速下载、不绕过限速与会员限制、不处理验证码；遵守服务端频率限制（429 / 「频繁」退避重试）。

## 接口来源与查证

查证日期：2026-12-04。夸克网盘网页端接口没有公开文档。

- 文件接口（`drive-pc.quark.cn/1/clouddrive`）：阅读 OpenList（AGPL）`drivers/quark_uc` 的接口行为（地址、字段、上传签名串格式、Cookie 刷新），**未复制代码**，实现完全自己写。
- 扫码登录：阅读社区项目 AndroidCatVodSpider 的提交记录理解 `uop.quark.cn/cas/ajax/getTokenForQrcodeLogin`、`getServiceTicketByQrcodeToken` 与 `pan.quark.cn/account/info?st=` 的行为，未复制代码。
- 回收站、分享、搜索、容量接口：按夸克网页版的请求行为整理（`/file/recycle/*`、`/share`、`/share/password`、`/share/mypage/detail`、`/share/delete`、`/file/search`、`/member`），**没有找到可靠的公开资料逐字段核对**，列在下面的不确定点里。

### 不确定点（需真实账号手测确认，见 `scripts/manual/quark.sh`）

1. **扫码状态码**：只确认了成功是 `status=2000000` 并带 `data.members.service_ticket`。等待 / 已扫码 / 过期的状态码按 `50004001` / `50004003` / `50004002` 处理，另按消息里的「过期 / 失效 / expire」判定过期；不认识的状态一律当作等待。二维码内容是 `su.quark.cn/4_eMHBJ?token=…&client_id=532&ssb=weblogin&uc_biz_str=…`。
2. **service_ticket 换 Cookie**：取 `pan.quark.cn/account/info?st=…&lw=scan` 响应里全部 `Set-Cookie`，要求至少有 `__pus`。
3. **回收站**：删除进回收站后，按 `fid` 在 `/file/recycle/list` 里找 `record_id`，再 `/file/recycle/restore` 或 `/file/recycle/remove`（`select_mode=2`）。字段名未核对；失败时 `Remove` 只记警告（条目留在网盘回收站），`Trash` / `Restore` 返回错误。
4. **分享**：`POST /share`（`fid_list`、`title`、`url_type` 1 公开 / 2 带提取码、`expired_type` 1 永久 / 2 一天 / 3 七天 / 4 三十天、`passcode`）返回后台任务，任务结果里的 `share_id` 再调 `/share/password` 取链接。列表只给 `first_fid`，所以多文件分享只还原第一个路径。
5. **空文件**：上传 0 字节文件时按一个空分片走完整流程；服务端是否接受未确认（不接受时会报错，不会留下半个文件）。
6. **文件名**：网页端对 `file_name` 做了 HTML 转义（`&amp;` 等），驱动统一还原。禁止字符按 Windows 规则声明 `\ / : * ? " < > |`，未逐个实测。
7. **上传对象存储地址**：`https://<bucket>.<upload_url 的主机>`（`upload_url` 去掉协议），与网页端一致；如果服务端将来下发完整地址需要调整。

## 配置

| 键 | 类型 | 说明 |
|---|---|---|
| `login_mode` | select，Endpoint | `web_qrcode`（默认，扫码）/ `web_login`（内嵌官方登录页，只有图形客户端能用）/ `paste_cookie`（粘贴 Cookie） |
| `root_folder_id` | text，高级 | 作为存储根的文件夹 fid，默认 `0`（整个网盘） |
| `cookie` | password，Secret，FromAuth | 登录后自动填写；网盘会刷新其中的 `__puus` / `__pus`，驱动拿到新值后**先 `SaveConfig` 成功再使用** |
| `nickname` | text，FromAuth | 登录后自动填写（三种方式都经 `verifyCookie` 调 `pan.quark.cn/account/info`）。是 `AccountField`，界面显示「已登录：<昵称>」 |

表单规则见 docs/drivers.md §3.3：`FromAuth` 字段不在表单里出现，由登录流程写入；每个字段的 `help` / `help_en` 写明是什么、去哪里拿、默认值含义（`internal/vfs/registry_fields_test.go` 强制检查）。

## 登录

- **web_qrcode**：见上。界面每 2 秒 `Poll`；扫码后 `Status=scanned`；成功后用会员信息接口确认 Cookie 有效并取昵称。
- **web_login**（契约见 docs/drivers.md §3.2）：`webview` 步骤
  - `url`：`https://pan.quark.cn/`（未登录时网页版显示登录框：扫码、手机验证码等）；
  - `success_cookies`：`quark.cn` 下出现 `__pus`；`cookie_domains`：`quark.cn`；`cookie_urls`：`https://pan.quark.cn/`、`https://drive-pc.quark.cn/`；`timeout_sec` 900。
  - 驱动只取 `quark.cn` 及子域名下的 Cookie，同名取更具体的域名，拼成请求头后用会员信息接口确认有效。**尚未在内嵌浏览器里用真实账号走通**。
- **paste_cookie**：`input` 步骤，字段 `cookie`（textarea，Secret）。从已登录网页版的浏览器开发者工具里复制发往 `drive-pc.quark.cn` 的请求的完整 Cookie。无效时停在输入步骤并提示。

## 接口要点

- 每个请求带 `pr=ucpro&fr=pc`、`Cookie`、`Referer: https://pan.quark.cn/`、网页版客户端 User-Agent。返回 `{status, code, message, data, metadata}`，`code != 0` 为错误；`31001` / `require login` → `ErrAuthExpired`。
- 列表：`GET /file/sort?pdir_fid&_page&_size=100&_fetch_total=1&_sort=file_type:asc,file_name:asc`，按 `metadata._total` 翻页（游标为页码）。
- 新建目录 `POST /file`；改名 `POST /file/rename`；移动 `POST /file/move`、删除 `POST /file/delete` 返回后台任务，轮询 `GET /task?task_id&retry_index` 到 `status=2`。
- 下载：`POST /file/download` 取 `download_url`，下载时必须带 Cookie / Referer / User-Agent，所以**不提供直链**（`Link` 返回不支持）。
- 上传：`/file/upload/pre`（拿 task、bucket、obj_key、upload_id、auth_info、callback 与 `metadata.part_size`）→ `/file/update/hash`（MD5 + SHA1，命中即秒传）→ 每片先 `/file/upload/auth` 请网盘对规范串签名，再 `PUT https://<bucket>.<host>/<obj_key>?partNumber&uploadId` → 带 `x-oss-callback` 的合并（同样先签名）→ `/file/upload/finish`。合并前对象不可见；数据先完整暂存到本地并算好哈希，读源失败、长度不符都在碰网盘之前发现。
- 容量：`GET /member` 的 `total_capacity` / `use_capacity`。搜索：`GET /file/search?q=…`（全盘，框架按路径过滤范围）。

## 能力

| 能力 | 支持 | 说明 |
|---|---|---|
| 列表分页 / 元信息 | 是 | 列表不给哈希，`Hash` 只对本次上传的文件可用 |
| 区间下载 | 是 | Range 请求；地址过期自动换新 |
| 上传 / 秒传 | 是 | MD5 + SHA1 秒传；未知大小先暂存 |
| 新建目录 / 改名 / 移动 | 是 | |
| 复制 | 否 | 网页端没有复制接口，引擎回退为读写复制 |
| 删除 | 是 | 进回收站后尽力从回收站清除 |
| 原生回收站 | 是 | 见不确定点 3 |
| 搜索 / 容量 / 分享 | 是 | 见不确定点 4 |
| 直链 | 否 | 下载需要账号 Cookie |
| 打开别人的分享链接 | 是 | 匿名浏览与以本账号身份浏览都支持，见下「分享链接」 |
| 转存分享到本账号 | 是 | 网盘服务端完成，不经本机流量 |

## 分享链接（打开别人的分享、转存）

契约见 docs/drivers.md §5 与 `internal/vfs/share.go`，实现在 `quark/share.go`（UC 网盘共用）。

**识别**（`ShareProvider` 在包 `init` 注册）
- 域名：`pan.quark.cn`（网页版与 App 分享出来的地址）、`drive.quark.cn`、`drive-h.quark.cn`。后两个是网盘的其他网页域名，没有查到官方说明，按「见过同样的 `/s/` 地址」收录；`Parse` 只认 `/s/<pwd_id>`，首页、文件列表页一律返回 false，不会误判。
- 形态：`/s/<pwd_id>`（4–48 位字母数字，可带结尾 `/`）；提取码取地址参数 `pwd` / `passcode` / `password` / `pass`，没有时用引擎从附近文字识别的提取码；
  网页版进入子目录后的地址 `#/list/share/<fid>-<名字>/<fid>-<名字>…`（名字里的 `-` 写成 `*101`，可能百分号编码）解析成 `SubPath`（如 `/电影/第一季`），fid 链保留在规范化地址里，打开会话时直接定位子目录。只有 fid 没有名字时 `SubPath` 为空（从根开始浏览）。
- 规范化地址：`https://pan.quark.cn/s/<pwd_id>`（+ 子目录片段），不含提取码。

**接口**（与网页版相同，pr / fr 参数同普通接口）
- `POST /1/clouddrive/share/sharepage/token` `{pwd_id, passcode}` → `stoken`、标题、分享者昵称、过期时间。不需要登录，所以实现了 `OpenAnonymous`；分享要求登录才能看时，匿名打开返回 `not_supported`（引擎改用已登录的存储）。
- `GET /1/clouddrive/share/sharepage/detail` `pwd_id, stoken, pdir_fid（根为 0）, _page, _size=50, _fetch_total=1, _fetch_share=1` → 条目（`fid`、`file_name`、`size`、`dir`、`updated_at`、`share_fid_token`、`thumbnail`）与分享信息（创建时间、`file_num`）。分享信息里没有总大小时 `TotalSize` 为 -1，由引擎统计。
- `POST /1/clouddrive/share/sharepage/save?app=clouddrive` `{fid_list, fid_token_list, to_pdir_fid, pwd_id, stoken, pdir_fid, scene:"link"}` → `task_id`；轮询 `GET /1/clouddrive/task`：`status` 2 完成（`save_as.save_as_top_fids` 是新条目 fid，按顺序对应），3 失败（按任务说明归类）。

**会话**
- 分享内路径由驱动按名字拼出，内部维护「路径 → fid」与 fid → `share_fid_token`；同目录重名时第二个起加 ` (2)`（文件加在扩展名前，如 `a (2).txt`），同一 fid 的路径在会话内保持不变。名字里的 `/` 换成全角 `／`、去掉控制字符。
- 列没列过的深层目录时从上级逐页查找；会话可并发调用，`stoken` 失效（接口说明里带 token）时用提取码重新换取一次再重试。
- 已登录打开：存储实例实现 `ShareOpener` / `ShareSaver`（三种登录方式都是网页 Cookie，都支持）。

**转存**
- 匿名会话或别的账号打开的会话：先用本账号重新打开同一分享再转存。
- 选了文件夹又选了它里面的条目时只转存文件夹；同一条目只转存一次。
- 按分享里的上级目录分组，每次请求最多 100 个（网页端单次接口上限）；**不**为了绕开非会员单次转存上限而拆得更小，超过时原样返回 `quota_exceeded`。
- 冲突策略：`rename`（默认）交给网盘，同名时网盘自动改名，结果里按新 fid 找到实际路径并在 `Note` 里说明；`skip` / `error` 先列目标目录比对名字；`overwrite` 只覆盖同名文件（旧文件进网盘回收站），同名文件夹记为失败（网盘不会合并文件夹内容）。
- 目录缓存：框架的「路径 → fid」缓存只记已有条目，新条目在下次解析时从列表取到；`overwrite` 删除走框架的 `Remove`，同时失效缓存。`vfs.Deps` 里目前没有单独的缓存失效回调（见下「待确认」）。

**错误映射**（按接口说明文字归类，错误码只作参考）

| 网盘说明 | 统一错误 |
|---|---|
| 需要提取码、提取码错误 | `share_password_required`（说明区分「需要」与「不正确」） |
| 分享失效、过期、已取消、违规屏蔽、不存在、已删除 | `share_unavailable` |
| 验证码、安全验证、人机验证、滑块、风控、访问异常 | `verification_required`（提示在浏览器里打开链接完成验证，不重试） |
| 请求频繁 / HTTP 429 | `rate_limited` |
| 转存时：超过上限、会员、容量不足 | `quota_exceeded` |
| 未登录（已登录存储） | `auth_expired`；匿名打开时为 `not_supported` |
| stoken / token 失效 | 自动重新换取一次；仍失败为 `share_unavailable` |

错误说明不含提取码、stoken、Cookie。

**待确认（需要真实分享链接手测）**
1. 各种失败的确切错误码与文案（失效 / 取消 / 违规 / 风控 / 非会员上限）——实现按文案关键字归类，覆盖常见说法；遇到没覆盖的说法会落到通用错误，手测后补关键字。
2. `detail` 的分享信息里有没有总大小字段（目前取 `share.size`，没有时为未知）。
3. 转存任务失败时的 `status` 值与说明字段（目前按 3 + `message` / `err_msg`）。
4. `drive.quark.cn`、`drive-h.quark.cn` 是否真的出现在分享链接里。

**手测**：`LEMUNI_QUARK_CONFIG=.secrets/quark.json LEMUNI_MANUAL_SHARE_URL='<分享链接>' LEMUNI_MANUAL_SHARE_PWD='<提取码>' go test -count=1 -v -run '^TestManualShare$' ./internal/drivers/quark/`（在 `lemuni-drive-core` 下执行）：解析 → 匿名打开 → 以本账号打开 → 列出 → 转存一个条目到 `/lemuni-share-test/<时间>/` → 核对类型与大小 → 用 skip 再存一次应跳过 → 删除（进回收站）。不打印链接与提取码。

## 测试

- `quark_test.go` + `quarkfake`（httptest 模拟网页端，按真实语义校验对象存储签名串、分片 ETag、回调头、扫码状态与 Cookie 刷新）：`vfstest.Run` 全部通过，另测秒传、回收站、分享、搜索、扫码、内嵌登录页与粘贴 Cookie。
- 分享链接：`share_test.go`（链接解析表、匿名浏览、重名、分页、深层目录、子目录链接、提取码、失效 / 风控 / 需要登录、令牌过期重取、转存、匿名会话转存、分批、单次上限、任务失败、冲突策略）与 `share_internal_test.go`（错误映射表、名字整理）；`quarkfake/share.go` 模拟分享者网盘与分享页接口。
- 真实账号：`scripts/manual/quark.sh login` 生成 `.secrets/quark-qr.png` 扫码，`scripts/manual/quark.sh test` 跑一致性测试。
