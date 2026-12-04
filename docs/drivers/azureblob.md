# azureblob — Azure Blob 存储

实现：`lemuni-drive-core/internal/drivers/azureblob`。用 REST 接口手写，不引入 Azure SDK：Shared Key 签名与 SAS 处理改造自 Lemi（MIT，同作者）`lemi-service/internal/backup/target/azure.go`；目录语义、分片写入、移动复制、断点续传由 `s3/objfs` 实现，本包只实现 `objfs.Backend`。

## 接口来源

微软 Blob 服务 REST 文档（2026-12 查证）：Put Blob、Get Blob（`x-ms-range`）、Get Blob Properties、Delete Blob（`x-ms-delete-snapshots: include`）、List Blobs（`delimiter`、`marker`、`include=metadata`）、Copy Blob、Put Block、Get Block List、Put Block List、「Authorize with Shared Key」、「Create a service SAS」（2020-12-06 及以后版本的待签名串格式）。请求头 `x-ms-version: 2024-11-04`（与 Lemi 相同，中国区与 Azurite 3.33+ 支持）。

## 配置

| 键 | 类型 | 说明 |
|---|---|---|
| `account` | text，必填，Endpoint | 存储账户名（3-24 位小写字母或数字）。 |
| `container` | text，必填，Endpoint | 容器名，必须已存在。 |
| `account_key` | password，Secret | 访问密钥（base64）。 |
| `sas` | password，Secret，高级 | SAS 令牌，代替访问密钥（需要读写删列加创建权限，资源类型含容器与对象）。 |
| `prefix` | text | 只用容器里的这个目录。 |
| `cloud` | select，Endpoint | `global`（`blob.core.windows.net`）、`china`（世纪互联 `blob.core.chinacloudapi.cn`）、`usgov`。 |
| `endpoint` | text，高级，Endpoint | 自定义端点（私有终结点、Azurite 路径风格 `http://127.0.0.1:10000/devstoreaccount1`）。 |
| `access_tier` | select，高级 | 新写入 blob 的访问层：账户默认 / Hot / Cool / Cold / Archive。 |

## 行为

- 目录：与其他对象存储一致，用以 `/` 结尾的空 blob 作占位（objfs 约定）；开了分层命名空间（Data Lake）的账户里目录本身是带 `hdi_isfolder=true` 元数据的 blob，HEAD / GET 时按「不是文件」处理，分隔列表里当成公共前缀（**未用真实 HNS 账户验证**）。
- 写入：不超过 16 MiB 一次 Put Blob（带 Content-MD5）；更大的 Put Block（每块带 Content-MD5，失败重试）→ 全部成功后 Put Block List 提交。提交前正式名下不可见，中断时不提交，未提交的块 7 天后由服务端清理。块 ID 为 `base64(<16 位十六进制会话 ID>-<8 位序号>)`，同一 blob 的块 ID 等长。
- 断点续传（MultipartPutter）：会话 ID 随机生成，续传时用 Get Block List（uncommitted）找回本会话已上传的块；Azure 不能单独删除未提交的块，Abort 不做任何事。
- 分页：Azure 的 NextMarker 不透明，不能由键算出；objfs 的游标是键，驱动在内存里记录「下一页起点键 → NextMarker」（最多 4096 条），查不到时（重启后）从头扫到该键之后。
- 复制：Copy Blob（同账户通常同步完成；返回 pending 时轮询目标的 `x-ms-copy-status`，最长 30 分钟）。SAS 模式下复制源地址带上同一个 SAS 令牌。
- 删除：Delete Blob 带 `x-ms-delete-snapshots: include`；账户开了软删除时删除可在门户里恢复，这是账户策略。批量删除并发逐个调用（没有用 Blob Batch）。
- 直链（Linker）：用访问密钥现签只读服务 SAS（`sp=r`、`sr=b`、`st` 提前 5 分钟容忍时钟偏差、https 端点限定 `spr=https`，可带 `rscd` 附件头），默认 15 分钟、最长 7 天。**SAS 模式不生成直链**（不能把用户的令牌放进分享出去的地址），返回 `ErrNotSupported`。
- 错误：`AuthenticationFailed` → `ErrAuthExpired`（提示检查密钥 / SAS 与本机时间）；`ContainerNotFound` → `ErrInvalidConfig`；授权类错误 → `ErrPermission`；`ServerBusy` / 429 → `ErrRateLimited`；存档层读取 → `ErrPermission`（提示先解除冻结）。错误里不含密钥、签名与请求地址。

## 特性

`MaxFileSize` = 50000 块 × 4000 MiB；名称 1024 字节；`NoTrailingDotSpace`（微软文档建议 blob 名不要以点结尾）。

## 可选接口

objfs 提供：Mover、Copier、Linker、Hasher（MD5：Put Blob 时带了 Content-MD5 的 blob；分块上传的 blob 没有整体 MD5）、MultipartPutter、Tester。未实现：Quotaer（Blob 没有容量上限概念）、Searcher、Trasher、Sharer。

## 测试

- `azureblob_test.go`：httptest 写的最小 Blob 服务，**独立实现一遍 Shared Key 与服务 SAS 的签名校验**（防止两边犯同样的错），路径风格端点 + 前缀跑 `vfstest.Run`（含分块上传与服务端复制）；另有 SAS 模式（复制源带令牌、不生成直链、错误令牌）、直链下载带附件头、pending 复制轮询、分页标记缓存失效后从头扫、断点续传、配置校验、错误里不含密钥与地址。
- 手测：`scripts/manual/azureblob.sh`（真实存储账户，含直链下载）。
