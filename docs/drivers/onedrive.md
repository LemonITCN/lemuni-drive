# onedrive — OneDrive

实现：`lemuni-drive-core/internal/drivers/onedrive`，按 Microsoft Graph v1.0 官方文档实现（2026-12-04 查证 driveItem 的 children / content / createUploadSession / copy / delete / permanentDelete / restore / createLink / search、drive、Microsoft 身份平台的设备码与授权码流程）。三个网盘驱动共用的 OAuth 2 客户端在 `onedrive/oauthflow`。

支持个人版、工作或学校账户（OneDrive for Business、SharePoint 文档库）与世纪互联版。

## 申请应用

用户填自己注册的应用（不内置任何 client_id）：

1. Azure 门户（世纪互联版用 portal.azure.cn）→ Microsoft Entra ID → 应用注册 → 新注册，账户类型选「任何组织目录中的帐户和个人 Microsoft 帐户」。
2. 身份验证 → 添加平台「移动和桌面应用程序」，重定向 URI 填 `http://localhost`，「允许公共客户端流」设为「是」（设备码需要）。
3. API 权限 → Microsoft Graph 委托权限 `Files.ReadWrite.All`、`User.Read`、`offline_access`。
4. 概述页的「应用程序(客户端) ID」填到 `client_id`。公共客户端不需要客户端密码。

## 配置

| 键 | 类型 | 说明 |
|---|---|---|
| `region` | select，Endpoint | `global`（login.microsoftonline.com / graph.microsoft.com）、`china`（login.chinacloudapi.cn / microsoftgraph.chinacloudapi.cn）。 |
| `client_id` | text，必填，Endpoint | 应用程序(客户端) ID。 |
| `client_secret` | password，Secret，高级 | 只有注册成 Web 平台的应用需要。 |
| `login_mode` | select，必填 | `device_code`（默认）/ `auth_code`。 |
| `redirect_uri` | text，高级 | 授权码流程的回调地址，默认 `http://localhost`，必须与应用注册一致。 |
| `tenant` | text，高级，Endpoint | `common`（默认）/ `consumers` / `organizations` / 租户 ID 或域名。 |
| `drive_id` | text，高级 | 留空用 `/me/drive`；填了用 `/drives/{id}`（SharePoint 文档库等）。 |
| `root_path` | text，高级 | 只用驱动器里的这个文件夹；不存在时第一次写入会创建。 |
| `account` | FromAuth | 登录账户（userPrincipalName，没有时用 mail / displayName），两种方式授权后都查 Graph `/me` 填写。是 `AccountField`。 |
| `refresh_token` / `access_token` / `expires_at` | FromAuth（令牌为 Secret） | 登录后自动填写。 |

表单规则见 docs/drivers.md §3.3：`FromAuth` 字段不在表单里出现，由登录流程写入；每个字段的 `help` / `help_en` 写明是什么、去哪里拿、默认值含义（`internal/vfs/registry_fields_test.go` 强制检查）。

## 登录（vfs.Authenticator）

- **device_code**：`POST {login}/{tenant}/oauth2/v2.0/devicecode`，步骤 `Kind=url`（`url` 是验证页，`user_code` 是代码），按服务端给的 `interval` 轮询 `/token`（`authorization_pending` 继续、`slow_down` 加 5 秒、`expired_token` 过期、`access_denied` 失败）。
- **auth_code**：授权码 + PKCE（S256），步骤 `Kind=input`，`url` 字段是授权页地址（说明里也写一遍），用户登录后浏览器跳到打不开的 `http://localhost/?code=…&state=…`，把完整地址（或只有授权码）粘贴回来；驱动核对 state 后换令牌。
- 换到令牌后调 `GET /me` 确认可用并记下账户名。

令牌：access_token 剩余不到 5 分钟时刷新（刷新时带 scope）；微软会轮换 refresh_token，新令牌**先 `SaveConfig` 成功再使用**，写盘失败时本次操作报 `ErrUnavailable`、新令牌暂存内存，下次先补写（不再用旧 refresh_token 刷新）。接口返回 401 时强制刷新一次再试；`invalid_grant` → `ErrAuthExpired`。

## 读写

- 按路径寻址（`/root:/a/b:`，每段按 RFC 3986 编码），不需要「路径 → ID」缓存。
- 列目录：`children?$top=N`，游标是 `@odata.nextLink`（只接受本 Graph 地址开头的游标，防止拿游标请求别的主机）。列出空结果时再查一次区分「空目录」与「是文件」。
- 读取：先取条目拿 `@microsoft.graph.downloadUrl`（预授权地址，不带令牌），再按 `Range` 下载并核对字节数。
- 写入：先查目标（已有文件夹 → `ErrIsDir`，不覆盖且已存在 → `ErrExist`），逐级建父文件夹；不超过 4 MiB 用 `PUT …/content?@microsoft.graph.conflictBehavior=fail|replace`；更大的用 `createUploadSession`，每片 10 MiB（320 KiB 的整数倍），上传会话地址不带令牌，最后一片读完后多读一个字节核对长度，全部完成前文件不可见，失败时 `DELETE` 会话。指定了修改时间时上传后 PATCH `fileSystemInfo`。
- 上传会话要求在 `Content-Range` 里给出总大小，所以 `Features.NeedSize = true`（大小未知时引擎先暂存；不超过 4 MiB 的未知大小数据仍直接传）。
- Mkdir：`POST …/children`（`conflictBehavior=fail`，冲突时再查一次）。
- Remove：`POST /items/{id}/permanentDelete`（永久删除，个人版与工作学校账户都支持，见官方文档权限表）；驱动器返回不支持（400 / 405 / 501）时退回 `DELETE`（进回收站）并记录日志，之后不再尝试。
- Move：`PATCH /items/{id}`（parentReference、name，`conflictBehavior=fail`）；目标已存在且覆盖时先删除目标。只改大小写直接改名。
- Copy：`POST /items/{id}/copy`（异步），轮询 `Location` 进度地址（不带令牌，不跟随完成时的跳转）直到 `completed`，最长 30 分钟。

## 特性

`CaseInsensitive`、`NeedSize`、`ForbiddenChars = "*:<>?\|`、`NoTrailingDotSpace`、名称 255 字节、单文件 250 GiB、`DirMtime`。

## 可选接口

| 接口 | 实现 |
|---|---|
| Mover / Copier | 见上。 |
| Linker | 预授权下载地址（约 1 小时有效，声明 30 分钟）。 |
| Quotaer | `GET /drive` 的 quota（total / used / remaining / deleted）。 |
| Searcher | `…/search(q='…')`（单引号按 OData 规则写两遍），由父路径算出规范路径并按目录与递归过滤，只保留名称包含关键字的结果；工作学校账户的结果有时没有父路径，这些跳过。 |
| Trasher | 个人版：`DELETE` 进回收站，标识是条目 ID，`restore` 恢复到原位置，`permanentDelete` 清除（已不在时视为成功）。工作学校账户：官方文档写明 restore 只支持个人版，Trash 返回 `ErrNotSupported`，引擎改用 `/.lemuni-trash`。 |
| Sharer | `createLink`（type=view，scope=anonymous，可带有效期；提取码只有个人版付费账户支持，服务端拒绝时原样报错）。Graph 没有「列出我创建的全部分享链接」的接口，`ListShares` 返回本程序创建的（记录在 `CacheDir/onedrive-shares.json`），取消时删除对应权限。一次只能分享一个条目。 |
| Hasher | 个人版给出 SHA1 / SHA256；工作学校账户一般只有 quickXorHash（放在 `Entry.Hashes["onedrive_quickxor"]`）。 |
| Tester | 读驱动器信息并确认根目录存在。 |

未实现：ChangeWatcher（可以用 delta 接口，后续再做）、MultipartPutter、URLFetcher。

## 不确定点（需真实账号手测，`scripts/manual/onedrive.sh`）

1. 世纪互联版的设备码流程与不带资源前缀的 scope 是否可用（文档列出两个接口都支持 21Vianet，未实测）。
2. 回收站里条目的 `permanentDelete`（Purge）在个人版上的行为。
3. 搜索结果的 `parentReference.path` 在工作学校账户上是否齐全。
4. OneDrive 对名称的额外限制（`.lock`、`desktop.ini`、`~$` 开头、`_vti_` 等）没有在 Features 里声明，服务端拒绝时报 `ErrInvalidPath`。

## 测试

`onedrive_test.go` + `fake_test.go`：按 Graph 文档语义写的 httptest 服务（路径寻址、items、分页、简单上传与上传会话——非最后一片必须是 320 KiB 整数倍、上传与下载地址带令牌会被拒、异步复制、回收站、分享、搜索、令牌刷新），以根目录不存在的配置跑 `vfstest.Run`（上传会话阈值调小以覆盖分片）；另有 401 时刷新并先保存轮换的令牌、refresh_token 失效报 `ErrAuthExpired`、回收站恢复与清除、工作学校账户不用原生回收站、permanentDelete 不可用时退回、分享 / 搜索（含单引号）/ 容量 / 直链、授权码步骤参数与配置校验。`oauthflow_test.go` 覆盖设备码、授权码 + PKCE（state 校验、错误说明不带服务端跟踪信息）、写盘失败时不使用新令牌也不重复刷新。
