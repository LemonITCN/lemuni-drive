# googledrive — Google 云端硬盘

实现：`lemuni-drive-core/internal/drivers/googledrive`，按 Google Drive API v3 官方文档实现（2026-12 查证 files.list / get / create / update / delete / copy、permissions、about、multipart 与可续传上传、Google OAuth 2.0 桌面应用与 PKCE、设备码流程允许的范围）。OAuth 客户端部分共用 `onedrive/oauthflow`。

## 申请应用

1. Google Cloud Console 新建项目，「API 和服务」里启用 Google Drive API。
2. OAuth 同意屏幕选「外部」，把自己的账户加为测试用户。**测试状态下 refresh_token 7 天就会失效**，长期使用需要「发布应用」（个人使用可以不送审，登录时会提示「Google 未验证此应用」，点继续即可）。
3. 凭据 → 创建 OAuth 客户端 ID，应用类型「桌面应用」，把客户端 ID 与客户端密钥填到配置里（桌面应用的密钥按 Google 的说明并不保密，但换令牌时必须带上）。

为什么不用设备码：Google 的设备码流程（TV 与受限输入设备）只允许 `drive.file` / `drive.appdata` 范围，拿不到完整云端硬盘权限，所以只提供授权码 + PKCE。

## 配置

| 键 | 类型 | 说明 |
|---|---|---|
| `client_id` / `client_secret` | 必填（密钥为 Secret），client_id 为 Endpoint | 桌面应用 OAuth 客户端。 |
| `redirect_uri` | text，高级 | 默认 `http://127.0.0.1:53682/`（桌面应用客户端接受任意本机回环地址）。 |
| `drive_id` | text，高级 | 共享云端硬盘 ID；留空为「我的云端硬盘」。 |
| `root_folder_id` | text，高级 | 只用某个文件夹。 |
| `account` | FromAuth | 账户邮箱（`about.user.emailAddress`，没有时用显示名）。是 `AccountField`。 |
| `refresh_token` / `access_token` / `expires_at` | FromAuth | 登录后自动填写。 |

表单规则见 docs/drivers.md §3.3：`FromAuth` 字段不在表单里出现，由登录流程写入；每个字段的 `help` / `help_en` 写明是什么、去哪里拿、默认值含义（`internal/vfs/registry_fields_test.go` 强制检查）。

## 登录

授权码 + PKCE（S256），`access_type=offline`、`prompt=consent`（保证每次都给 refresh_token），范围 `https://www.googleapis.com/auth/drive`。步骤 `Kind=input`，`url` 是授权页；用户同意后浏览器跳到打不开的 `http://127.0.0.1:53682/?state=…&code=…`，把地址栏地址粘贴回来。换到令牌后调 `about?fields=user` 记下账户邮箱。Google 不轮换 refresh_token；刷新到的 access_token 也先写盘再用（同 OneDrive）。`invalid_grant`（被撤销、测试状态 7 天到期）→ `ErrAuthExpired`。

## 寻址与缓存

Drive 按 ID 寻址，而且**同一文件夹里允许同名条目**：

- 路径 → 条目缓存（内存，5 分钟有效），逐级用 `'<父 ID>' in parents and name = '<名字>' and trashed = false` 查找，同名时按 `createdTime` 取最早的；查询里的 `\` 与 `'` 转义。
- 写操作后更新或清除缓存；按缓存 ID 操作返回 404 时清缓存重查一次（别处删除、改名）。
- 新建文件夹串行化「查找或创建」，避免并发时建出同名文件夹。
- Google 文档 / 表格 / 幻灯片等在线文档（`application/vnd.google-apps.*`，没有文件内容）与快捷方式不显示；名字里含 `/` 等无法表示的条目也不显示。

## 读写

- 列目录：`files.list`，`orderBy=folder,name,createdTime`，游标是 `pageToken`（前面带文件夹 ID，防止拿别的目录的游标来用）。
- 读取：`alt=media` + `Range`，核对字节数。
- 写入：目标已存在且覆盖时**更新原文件内容**（保留 ID 与分享设置）；不超过 5 MiB 且大小已知用 multipart 上传；更大或大小未知用可续传上传：每片 8 MiB（256 KiB 的整数倍），大小未知时 `Content-Range: bytes a-b/*`，最后一片给出总长（正好整片结束时用 `bytes */总长` 收尾），每片核对服务端返回的 `Range`；完成前不可见，更新时旧内容保持不变；失败时取消会话。大小未知可以直接写（`NeedSize = false`）。
- Remove：`files.delete`（永久删除，不进回收站）。
- Move：`files.update` 的 `addParents` / `removeParents` / `name`；目标已存在且覆盖时先删除目标。
- Copy：`files.copy`；**Drive 不能在服务端复制文件夹**，文件夹返回 `ErrNotSupported`（引擎逐个复制）。

## 可选接口

| 接口 | 实现 |
|---|---|
| Quotaer | `about.storageQuota`（limit / usage / usageInDriveTrash；不限容量的账户 Total 为 -1）；共享云端硬盘返回 `ErrNotSupported`。 |
| Searcher | `name contains '…'`（不递归时加父文件夹条件），再沿父文件夹向上算出规范路径并按目录过滤。 |
| Trasher | `trashed=true` 进回收站，标识是文件 ID；`trashed=false` 恢复；`files.delete` 清除（已不在时视为成功）。 |
| Sharer | 加「知道链接的任何人可查看」权限（`type=anyone, role=reader`），返回 `webViewLink`；公开链接不支持提取码与有效期，传了就报 `ErrNotSupported`。`ListShares` 查 `visibility = 'anyoneWithLink'`；取消时删除 `anyoneWithLink` 权限。一次只能分享一个条目。 |
| Hasher | `md5Checksum` / `sha1Checksum` / `sha256Checksum`。 |
| Tester | 读账户并确认根文件夹存在。 |

未实现：Linker（Drive 的下载地址需要登录态，没有预签名地址）、ChangeWatcher（changes 接口，后续）、MultipartPutter、URLFetcher。

## 不确定点（需真实账号手测，`scripts/manual/googledrive.sh`）

1. 共享云端硬盘的 `corpora=drive` 查询与删除权限（需要管理员 / 内容管理员角色才能永久删除）。
2. 下载超过配额（`downloadQuotaExceeded`）与滥用文件（`cannotDownloadAbusiveFile`）的提示是否覆盖全部情况。

## 测试

`googledrive_test.go` + `fake_test.go`：按 Drive v3 文档语义写的 httptest 服务（q 查询子集、分页、multipart 与可续传上传——非最后一片必须是 256 KiB 整数倍、更新内容、回收站级联、复制、权限、about、令牌刷新）跑 `vfstest.Run`；另有根文件夹与同名条目取最早创建的、在线文档不显示、覆盖时保留 ID、缓存的 ID 失效后自动重查、回收站 / 分享 / 搜索（含单引号）/ 容量 / 文件夹复制不支持、大小未知（含正好整片结束）的可续传上传、令牌刷新与失效、授权页参数。
