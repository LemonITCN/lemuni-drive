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

## 测试

- `quark_test.go` + `quarkfake`（httptest 模拟网页端，按真实语义校验对象存储签名串、分片 ETag、回调头、扫码状态与 Cookie 刷新）：`vfstest.Run` 全部通过，另测秒传、回收站、分享、搜索、扫码、内嵌登录页与粘贴 Cookie。
- 真实账号：`scripts/manual/quark.sh login` 生成 `.secrets/quark-qr.png` 扫码，`scripts/manual/quark.sh test` 跑一致性测试。
