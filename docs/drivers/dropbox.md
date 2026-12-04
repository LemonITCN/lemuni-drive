# dropbox — Dropbox

实现：`lemuni-drive-core/internal/drivers/dropbox`，按 Dropbox API v2 官方文档实现（2026-12 查证 files/*、sharing/*、users/*、OAuth 指南与 PKCE、「HTTP 头安全的 JSON」）。OAuth 客户端部分共用 `onedrive/oauthflow`。

## 申请应用

Dropbox App Console（dropbox.com/developers/apps）→ Create app → Scoped access；访问范围选 Full Dropbox 或 App folder（只能访问「应用/<应用名>」文件夹）；Permissions 页勾选 `account_info.read`、`files.metadata.read`、`files.metadata.write`、`files.content.read`、`files.content.write`、`sharing.read`、`sharing.write` 并提交；Settings 页的 App key 填到配置里。不需要配置重定向地址，也不需要 App secret（PKCE）。

## 配置

| 键 | 类型 | 说明 |
|---|---|---|
| `app_key` | text，必填，Endpoint | App Console 里应用的 App key。 |
| `app_secret` | password，Secret，高级 | 一般留空。 |
| `root_path` | text，高级 | 只用 Dropbox 里的这个文件夹。 |
| `account` | FromAuth | 账户邮箱（没有时用显示名）。是 `AccountField`。 |
| `refresh_token` / `access_token` / `expires_at` | FromAuth | 登录后自动填写。 |

表单规则见 docs/drivers.md §3.3：`FromAuth` 字段不在表单里出现，由登录流程写入；每个字段的 `help` / `help_en` 写明是什么、去哪里拿、默认值含义（`internal/vfs/registry_fields_test.go` 强制检查）。

## 登录

Dropbox 没有设备码流程。授权码 + PKCE，`token_access_type=offline`，**不带 redirect_uri**：授权页在用户点「允许」后直接显示授权码，用户复制回来（步骤 `Kind=input`，`url` 是授权页）。refresh_token 长期有效、不轮换；短期 access_token（约 4 小时）快过期时刷新，先写盘再用。换到令牌后调 `users/get_current_account` 记下邮箱。

## 读写

- 按路径寻址（根目录为 `""`），路径不区分大小写；内容接口的参数放在 `Dropbox-API-Arg` 头里，非 ASCII 字符按文档写成 `\uXXXX`。
- 列目录：`list_folder`（limit）/ `list_folder/continue`，游标是 Dropbox 的 cursor（加前缀 `dbx1:`）。
- 读取：先 `get_metadata`，再按 `rev:<版本>` 下载（保证区间来自同一版本）+ `Range`，核对字节数。
- 写入：先查目标（已有文件夹 → `ErrIsDir`，不覆盖且已存在 → `ErrExist`）；大小已知且不超过 8 MiB 用 `upload`（mode `add` / `overwrite`，`autorename=false`，`mute=true`，可带 `client_modified`）；更大或大小未知用上传会话：`start`（带第一片）→ `append_v2` → `finish`（带最后一片并提交）。`finish` 之前文件不可见，中断的会话 7 天后清理。重试后服务端报 `incorrect_offset` 且正确偏移已经包含这一片时视为成功。大小未知可以直接写。
- Mkdir：`create_folder_v2`（自动建父目录，冲突时再查一次）。
- Remove：先试 `permanently_delete`（只有 Dropbox Business 团队可用）；账户不支持时退回 `delete_v2`（进「已删除的文件」，按账户的保留期自动清除）并记录日志，之后不再尝试。**个人账户无法通过接口彻底删除。**
- Move / Copy：`move_v2` / `copy_v2`（自动建父目录）；目标已存在且覆盖时先删除；条目太多（`too_many_files`）时返回 `ErrNotSupported`，引擎逐个处理。

## 特性

`CaseInsensitive`、名称 255 字节、`ForbiddenChars = \`（Dropbox 对其他字符的限制没有查到明确清单，服务端拒绝时报 `ErrInvalidPath`，见「不确定点」）。

## 可选接口

| 接口 | 实现 |
|---|---|
| Linker | `get_temporary_link`（4 小时有效）。 |
| Quotaer | `users/get_space_usage`（个人 allocated；团队用团队用量）。 |
| Searcher | `search_v2`（只按文件名，可限定目录）/ `search/continue_v2`，按目录与递归过滤。 |
| Trasher | **只用于文件**：`delete_v2` 删除，标识是「版本号 + 路径」，`files/restore` 按版本恢复（原位置已有条目时报 `ErrExist`）。文件夹不能按版本恢复，返回 `ErrNotSupported`，引擎改用 `/.lemuni-trash`。Purge：只有原位置没有新文件时才调 `permanently_delete`（它按路径删除，会删掉同名新文件）；个人账户不支持时条目留在「已删除的文件」里由 Dropbox 到期清除，视为完成。 |
| Sharer | `create_shared_link_with_settings`（公开、只读；有效期与提取码需要付费账户，不支持时报 `ErrNotSupported`）；已有链接时返回现有链接。`ListShares` 用 `list_shared_links`（只返回根目录下的，路径是小写形式）；取消用 `revoke_shared_link`（标识就是链接地址）。一次只能分享一个条目。 |
| Tester | 读账户并确认根目录存在。 |

未实现：Hasher（Dropbox 的 content_hash 不是标准算法，放在 `Entry.Hashes["dropbox_content_hash"]`）、ChangeWatcher（longpoll，后续）、MultipartPutter、URLFetcher（`save_url`，后续）。

## 不确定点（需真实账号手测，`scripts/manual/dropbox.sh`）

1. 个人账户调 `permanently_delete` 的确切错误形态（驱动把 400 / 403 / 409 非 not_found 都当成「不支持」）。
2. 文件名字符限制（反斜杠以外的 Windows 保留字符、结尾点号、emoji）。
3. 团队空间（需要 `Dropbox-API-Path-Root` 头）没有支持，团队账户只能用自己的成员文件夹。

## 测试

`dropbox_test.go` + `fake_test.go`：按 API v2 文档语义写的 httptest 服务（路径不区分大小写、分页、上传与上传会话含 incorrect_offset、按 rev 下载 + Range、移动复制、删除与恢复、共享链接、搜索、令牌刷新；`Dropbox-API-Arg` 头出现非 ASCII 字节时返回 400）以带中文根目录的配置跑 `vfstest.Run`（阈值调小以覆盖上传会话与大小未知写入）；另有团队账户永久删除、文件回收站与恢复、清除不误删同名新文件、令牌刷新不写回未轮换的 refresh_token、搜索 / 分享（含已存在链接）/ 容量 / 临时链接、头安全 JSON 编码、授权页参数。
