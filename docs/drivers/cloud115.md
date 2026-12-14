# cloud115 — 115 网盘

实现：`lemuni-drive-core/internal/drivers/cloud115`，走 115 开放平台（`proapi.115.com`、`passportapi.115.com`、`qrcodeapi.115.com`）。路径解析与缓存等由公共框架 `internal/drivers/netdisk` 完成。

只使用账号本身的权益：不做多线程加速下载、不绕过限速与会员限制；遵守开放平台的频率限制（「访问频繁」退避重试）。

## 接口来源与查证

查证日期：2026-12-04。

- 开放平台接口：阅读 OpenListTeam/115-sdk-go（Apache-2.0）的接口清单与字段（`/open/authDeviceCode`、`/open/deviceCodeToToken`、`/open/refreshToken`、`/open/ufile/files`、`/open/folder/get_info`、`/open/folder/add`、`/open/ufile/update|move|copy|delete|downurl|search`、`/open/upload/init|get_token`、`/open/user/info`），实现自己写。
- 扫码状态 `qrcodeapi.115.com/get/status/`（`status` 0 等待、1 已扫码、2 已确认、-1 过期、-2 取消）：参考 ChenyangGao 的 115 扫码登录说明。
- 上传数据：开放平台下发阿里云 OSS 临时凭据（STS），驱动按 OSS V1 签名自己实现分片上传（`oss.go`）。

### 为什么没有网页 Cookie / 内嵌登录页方式

115 网页端（Cookie 登录）的**下载地址接口与上传接口都要用客户端私有的加密算法**签名 / 加密参数（社区称为 m115 与 ECDH 上传签名），这类算法只能从 GPL 项目或客户端逆向得到，本项目不实现。开放平台是 115 官方提供的接入方式，文件操作完整，所以 115 只提供开放平台的两种登录方式：

- `open_qrcode`：用户自己在 115 开放平台登记的应用 AppID，设备码 + PKCE 扫码授权（不需要 AppSecret）；
- `paste_token`：粘贴开放平台的 refresh_token（例如通过其他工具授权得到的）。

开放平台也有网页授权码流程（`passportapi.115.com/open/authorize`），但回调的返回格式没有查证清楚（社区资料显示令牌经回调地址以 base64 形式带回），暂不提供内嵌授权页方式。

### 不确定点（需真实账号手测确认，见 `scripts/manual/cloud115.sh`）

1. **开放平台准入**：OpenList 的文档提到 115 曾暂停开放平台的新接入；能否申请 AppID 以 115 当前政策为准。没有自己的 AppID 时只能用 `paste_token`。
2. **PKCE**：`code_challenge = base64(sha256(code_verifier))`（标准 Base64，带填充），`code_challenge_method=sha256`。
3. **refresh_token 轮换**：每次续期都会换新、旧的立即失效（社区资料还提到同一应用最多 2～3 个同时登录，新登录会踢掉旧的）。驱动拿到新令牌后**先 `SaveConfig` 成功再使用**；粘贴 refresh_token 时会立即续期一次，原来的随即失效。
4. **错误码**：access_token 失效按 `40140123`～`40140126`、refresh_token 失效按 `40140116`/`40140117`/`40140119`/`40140120` 处理；其余按消息关键字归类。
5. **不存在的目录**：`/open/ufile/files` 对不存在的 cid 会回退到根目录列表，驱动比对返回的 `cid` 与请求的是否一致来判定不存在。
6. **秒传二次校验**：`/open/upload/init` 返回 `status` 6/7/8 时按 `sign_check`（`起-止`，闭区间）算 SHA1（大写）作为 `sign_val` 再提交一次；`status=2` 为秒传完成，`status=1` 需要上传。
7. **上传回调**：合并分片时带 `x-oss-callback` / `x-oss-callback-var`（init 返回的 JSON 原样 Base64），OSS 把 115 回调的结果（含 `file_id`、`pick_code`）作为合并请求的响应返回。
8. **下载地址与 User-Agent 绑定**：取地址与下载必须用同一个 User-Agent（驱动固定一个并在直链里返回这个请求头）。
9. **回收站**：开放平台的删除进 115 回收站（115 按自己的规则清理）；回收站的列表 / 恢复接口字段没有查证清楚，所以没有实现原生回收站（`Trash` 返回不支持，引擎改用自己的回收站：移动到 `/.lemuni-trash`）。`Remove` 之后条目会在 115 回收站里留一段时间。
10. **分享**：开放平台没有查到分享接口。创建 / 列出 / 取消自己的分享（见文末「我的分享」）与打开别人的分享、转存（见文末「分享链接」）都走网页版接口，需要填写 `web_cookie`；没填时返回不支持。

## 配置

| 键 | 类型 | 说明 |
|---|---|---|
| `login_mode` | select，Endpoint | `open_qrcode`（默认）/ `paste_token` |
| `app_id` | text，Endpoint | 开放平台应用 AppID（仅 open_qrcode 显示，此时必填） |
| `root_folder_id` | text，高级 | 作为存储根的目录 cid，默认 `0` |
| `refresh_token` | password，Secret，FromAuth | 登录后自动填写，续期后自动更新 |
| `access_token` / `token_expiry` | FromAuth，高级 | 当前访问令牌（Secret）与到期时间 |
| `web_cookie` | password，Secret，高级，可选 | 网页版 Cookie，只用于分享：我的分享（创建、列出、取消）与分享浏览、转存（见文末「我的分享」「分享链接」） |
| `user_id` / `user_name` | text，FromAuth | 登录后自动填写（两种方式都经用户信息接口）。`user_name` 是 `AccountField`，界面显示「已登录：<账号>」 |

表单规则见 docs/drivers.md §3.3：`FromAuth` 字段不在表单里出现，由登录流程写入；每个字段的 `help` / `help_en` 写明是什么、去哪里拿、默认值含义（`internal/vfs/registry_fields_test.go` 强制检查）。

## 能力

| 能力 | 支持 | 说明 |
|---|---|---|
| 列表分页 / 元信息 | 是 | offset 翻页；列表带 SHA1，`Hash(sha1)` 可用 |
| 区间下载 / 直链 | 是 | 直链需带固定 User-Agent |
| 上传 / 秒传 | 是 | SHA1 + 前 128 KiB SHA1 秒传，含二次校验；OSS 分片 8 MiB |
| 新建目录 / 改名 / 移动 / 复制 | 是 | 复制用 `nodupli=1`，不自动改名 |
| 删除 | 是 | 进 115 回收站 |
| 原生回收站 | 否 | 见不确定点 9 |
| 原生分享 | 填写 `web_cookie` 时 | `DriverInfo.Links` 声明 `share`；见文末「我的分享」 |
| 搜索 / 容量 | 是 | |

## 测试

- `cloud115_test.go` + `mock_test.go`（httptest 模拟开放平台与 OSS：独立重算 OSS V1 签名、校验分片 ETag 与回调、refresh_token 轮换、不存在目录回退根目录、秒传二次校验、PKCE 校验）：`vfstest.Run` 全部通过，另测续期、扫码、粘贴令牌。
- 真实账号：`scripts/manual/cloud115.sh login`（扫码图片 `.secrets/cloud115-qr.png`）与 `test`。

## 分享链接（打开别人的分享、转存，2026-12-05）

契约见 docs/drivers.md §5、`internal/vfs/share.go`；实现在 `internal/drivers/cloud115/share.go`（`sharetree.go` 是路径映射与转存预检）。

- **识别**：域名 `115.com`、`115cdn.com`、`anxia.com`（含子域名）；形态 `/s/<分享码>`（可带结尾 `/`、`#`）、旧形态 `/?share_code=&receive_code=`；访问码取地址参数 `password`（115 复制链接自带）/ `pwd` / `receive_code`，也认 `#?password=`；地址里的优先于引擎从附近文字识别的。规范化为 `https://115.com/s/<分享码>`。
- **接口**：网页版 `webapi.115.com/share/snap`（`share_code`、`receive_code`、`offset`、`limit`、`cid`，根目录 `cid` 为空）列出；`share/receive`（POST 表单 `user_id`、`share_code`、`receive_code`、`file_id` 逗号分隔、`cid` 目标目录）转存，同步完成。开放平台没有分享接口。
- **凭据**：115 存储只有开放平台登录方式，所以新增可选的高级字段 `web_cookie`（Secret）：网页版登录后的 Cookie（UID / CID / SEID / KID），只用于分享浏览与转存。第一次使用时调 `my.115.com/?ct=ajax&ac=nav` 核对它与本存储的 `user_id` 是同一账号，不一致报 `invalid_config`，失效报 `auth_expired`。没填时 `OpenShare` / `SaveShare` 返回 `not_supported` 并说明去哪里填。
- **匿名打开**：实现了（不带 Cookie 调 `share/snap`）；若 115 要求登录，返回 `not_supported`（说明添加 115 存储并填写网页 Cookie）。**是否允许匿名查看没有实测**。
- **会话**：115 每次请求都带分享码与访问码，没有分享令牌，不存在令牌过期。目录条目没有 `fid`（ID 用 `cid`），文件用 `fid`；同目录重名第二个起加 ` (2)`；名字去控制字符、`/` 换成 `_`。
- **转存**：每批 100 个 ID；同一次选了目录和它下面的条目时只提交目录。冲突策略：先列目标目录预检，`skip` 跳过已存在的、`error` 报 `already_exists`；`overwrite` 不支持（返回 `not_supported`，引擎退回 rename）；`rename` 直接提交，115 允许同名，结果里注明可能出现同名的两份。转存后对目标目录做一次 `Refresh` 列表，让路径缓存失效。
- **错误映射**：消息含「访问码 / 提取码 / 接收码」→ `share_password_required`；errno `911` 或「验证 / 风控 / 安全」→ `verification_required`（不重试）；errno `990001` 或「登录」→ 匿名时 `not_supported`、带 Cookie 时 `auth_expired`；「取消 / 过期 / 失效 / 不存在 / 删除 / 违规 / 屏蔽 / 审核」→ `share_unavailable`；「上限 / 超过 / 空间不足 / 会员」→ `quota_exceeded`；「频繁」→ `rate_limited`。返回非 JSON 的 403 按风控处理。
- **不确定点**（需要真实链接手测）：匿名能否查看；用假分享码请求时 115 返回「参数错误」（errno 990002，2026-12-05 实测），现在按普通错误（`unavailable`）处理，拿真实链接确认后再细分；`share/receive` 一次能带多少个 `file_id`、非会员上限的报错文字；各 errno 的确切含义。
- **手测**：`LEMUNI_MANUAL_SHARE_URL=<链接> [LEMUNI_MANUAL_SHARE_PWD=<访问码>] [LEMUNI_CLOUD115_CONFIG=<配置>] go test -run TestManualShare -v ./internal/drivers/cloud115`：列出根目录与第一个子目录；有配置（且填了 `web_cookie`）时把最小的文件转存到 `/lemuni-share-test/`，核对大小后删除该目录。

## 我的分享（创建、列出、取消，2026-12-14）

规格见 docs/spec.md §8.5 第 5 条；实现在 `internal/drivers/cloud115/myshare.go`（backend 实现 `netdisk.ShareBackend`，与 `share.go` 共用网页账号 `webAcct`，同样第一次使用时核对网页 Cookie 与本存储是同一账号）。

- **前提**：填写 `web_cookie`。没填时 `CreateShare` / `ListShares` / `CancelShare` 返回 `not_supported` 并说明去高级设置里填写（「我的分享」汇总列表不把它算作错误）。
- **接口**（社区资料整理，没有官方文档，**未用真实账号验证**）：
  - 创建：`POST webapi.115.com/share/send`，表单 `file_ids`（逗号分隔，可多个文件 / 目录）、`user_id`、`ignore_warn=1`、`is_asc=1`、`order=file_name`；从 `data` 取 `share_code`、`receive_code`（系统生成的访问码）、`create_time`。重复提交会多出分享，不自动重试。115 分享会忽略空目录，只有空目录时失败。
  - 设置：紧接着 `POST share/updateshare`，`share_code`、`share_duration`（天数，`-1` 长期），自定义访问码时加 `receive_code` + `is_custom_code=1`。这一步失败时把刚创建的分享取消（`action=cancel`）再报错，不留下设置不对的分享。
  - 列出：`GET share/slist`，`offset`、`limit`（每页 100）、`show_cancel_share=0`；`count`、`list` 在顶层（也兼容放在 `data` 里）。每项取 `share_code`、`receive_code`、`create_time`、`expire_time`（`0` / `-1` / 空为长期）、`file_ids` 或 `file_id`；没有条目 ID 时用自己的分享码 + 访问码调 `share/snap` 查分享根目录（并发 4 个）补出条目，框架再把 ID 还原成路径（不在本存储根目录之下的分享不列出）。
  - 取消：`POST share/updateshare`，`share_code` + `action=cancel`（ID 不允许带逗号，避免一次取消多个）。
- **有效期**：115 按天设置，向上取档：≤1 天 → 1 天，≤7 天 → 7 天，≤15 天 → 15 天，超过 15 天或不限 → 长期。长期分享 115 可能要求会员，失败时把 115 的提示原样带给用户。
- **访问码**：自定义时必须是 4 位字母或数字（本地先校验）；不填用 115 生成的。115 拒绝自定义访问码时报 `invalid_config`（不是「需要访问码」）。
- **地址**：`https://115.com/s/<分享码>`（不带 `?password=`，访问码在 `password` 字段单独给出）。
- **不确定点**（需要真实账号手测）：`share/send` 与 `share/slist` 返回字段的确切名字（尤其 slist 里有没有条目 ID、`expire_time` 的长期取值）；`share_duration` 是否接受 15 以外的任意天数；非会员能否设长期；自定义访问码的长度限制与报错文字。
- **手测**：`LEMUNI_CLOUD115_CONFIG=<配置> LEMUNI_MANUAL_MYSHARE=1 go test -run TestManualMyShare -v ./internal/drivers/cloud115`：在 `/lemuni-myshare-test/` 放一个小文件，分享目录（40 分钟 → 1 天档，自定义访问码），核对列表里的路径、有效期、访问码，取消后确认消失；再建一个永久分享核对后取消（非会员被拒只记录提示）；最后删除测试目录。链接与访问码不打印。
