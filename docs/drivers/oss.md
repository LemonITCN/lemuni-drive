# oss — 阿里云 OSS

实现：`lemuni-drive-core/internal/drivers/oss`（配置、V4 签名、原生 REST 后端）+ `internal/drivers/s3/objfs`（对象存储公共层，与 s3 / cos 共用，目录语义、写入、移动复制、可续传分片见 [s3.md](s3.md)）。
以 Lemi（MIT，同作者）`lemi-service/internal/backup/target/oss.go` 与 `retry.go` 为基础扩展；没有参考任何 GPL / AGPL 代码。

## 为什么不走 S3 兼容接口

沿用 Lemi 2026-11 查证阿里云文档「使用 AWS SDK 访问 OSS」与「V4 签名」的结论：

- S3 兼容接口的端点与 SigV4 签名地域在文档里说法不一；OSS 不支持 aws-chunked 传输，兼容层行为随 SDK 版本漂移；
- 2025-03-20 起新开通的账号用默认公网域名访问中国内地地域存储桶的数据接口会被拒（`PublicEndpointForbidden`），必须绑定自定义域名（CNAME），而自定义域名下 S3 SDK 的虚拟主机寻址不好处理。

所以用 OSS 原生 REST 接口 + OSS V4 签名（`OSS4-HMAC-SHA256`），请求全部由本包控制。

## 配置

| 键 | 类型 | 说明 |
|---|---|---|
| `region` | text，Endpoint | 地域 ID，如 `cn-hangzhou`（写成 `oss-cn-hangzhou` 也认）。也是签名地域。 |
| `bucket` | text，Endpoint | 3~63 位小写字母、数字与 `-`。 |
| `access_key_id` | text | 建议用只授权该 Bucket 的 RAM 子用户。 |
| `access_key_secret` | password，Secret | |
| `prefix` | text | 只使用 Bucket 里的这个目录。 |
| `internal` | bool，Endpoint | 内网访问：`<bucket>.oss-<region>-internal.aliyuncs.com`（同地域 ECS 上用，不产生外网流量费）。 |
| `custom_domain` | text，Endpoint | 已绑定到该 Bucket 的自定义域名（CNAME），可带 `https://` / `http://` 与端口，直接访问该域名（路径就是对象键）。 |
| `endpoint` | text（高级），Endpoint | 覆盖默认端点：`*.aliyuncs.com`（如传输加速 `oss-accelerate.aliyuncs.com`）按虚拟主机风格拼上 Bucket；其他域名按自定义域名访问。 |
| `storage_class` | select（高级） | `Standard` / `IA` / `Archive` / `ColdArchive` / `DeepColdArchive`，写入 `x-oss-storage-class`；留空用 Bucket 默认。 |

端点优先级：`custom_domain` > `endpoint` > 按地域生成（`internal` 开关）。默认端点 `https://<bucket>.oss-<region>.aliyuncs.com`。

## 签名

- 请求头签名：规范请求 = 方法 / 规范 URI（`/<bucket>/<URI 编码的键>`，自定义域名下也是这个形式）/ 规范查询串 / 规范头（`x-oss-*`、`content-type`、`content-md5`）/ 附加头（空）/ `UNSIGNED-PAYLOAD`；签名密钥按 `aliyun_v4` + Secret → 日期 → 地域 → `oss` → `aliyun_v4_request` 逐级 HMAC-SHA256。规范请求的拼法用阿里云文档「在 Header 中包含 V4 签名」的示例逐字节核对过（`TestCanonicalRequestDocVector`）。
- 预签名（Linker）：「在 URL 中包含 V4 签名」，查询参数 `x-oss-signature-version`、`x-oss-credential`、`x-oss-date`、`x-oss-expires`、`x-oss-signature`，不签任何请求头。**只做过本地模拟服务端的独立校验，没有对真实 OSS 验证过**，首次使用请跑 `scripts/manual/oss.sh`（它会下载预签名地址核对内容）。
- 所有写请求带 `Content-MD5`，服务端校验请求体。

## 用到的接口

PutObject、GetObject（`Range` + `x-oss-range-behavior: standard`）、HeadObject（错误在 base64 的 `x-oss-err` 头里）、DeleteObject、DeleteMultipleObjects（`Quiet`，键里有 XML 不能表示的字符时改为逐个删除）、ListObjectsV2（`delimiter`、`start-after`、`encoding-type=url`）、CopyObject（`x-oss-copy-source`，1 GB 以内）、UploadPartCopy（`x-oss-copy-source-range`，1 GB 以上分 512 MiB 一片复制）、InitiateMultipartUpload、UploadPart、ListParts（翻页）、CompleteMultipartUpload、AbortMultipartUpload。

复制类接口可能返回 200 但响应体是 `<Error>`，按错误处理。

## 重试与错误

- 请求体都在内存里，每次重试重新生成并重新签名；网络错误、408 / 429 / 5xx 指数退避（起始 1 秒、上限 30 秒、带抖动），最多 5 次，遵守 `Retry-After`（上限 5 分钟）。证书错误、域名不存在、出站检查拒绝不重试。
- 网络只走 `Deps.HTTPClient`（为空时 `Open` 返回 `ErrInvalidConfig`）。
- 错误归类：`NoSuchKey` / 404 → `ErrNotExist`；`NoSuchBucket`、`RequestTimeTooSkewed` → `ErrInvalidConfig`；`InvalidAccessKeyId`、`SignatureDoesNotMatch`、`SecurityTokenExpired` → `ErrAuthExpired`；`AccessDenied` / 403 → `ErrPermission`（`PublicEndpointForbidden` 时提示绑定自定义域名或打开内网访问）；`QpsLimitExceeded`、流量限速、429 → `ErrRateLimited`（Retry 取 `Retry-After`，至少 5 秒）；5xx → `ErrUnavailable`；`InvalidObjectState`（归档未解冻）→ `ErrPermission`；`EntityTooLarge` → `ErrTooLarge`。
- 错误说明不含请求地址、签名与密钥。

## 可选接口

与 [s3.md](s3.md) 相同（Mover、Copier、Linker、Hasher、MultipartPutter、Tester），差异：

- Hasher：`md5` 优先取 HEAD 返回的 `Content-MD5`，其次是 `Normal` 类型对象且未用 KMS 加密时的 ETag；`crc64` 取 `x-oss-hash-crc64ecma`（十进制转成 16 位十六进制）。
- 最小分片 100 KiB，单对象上限按 48.8 TiB 声明。

## 已知限制

- 归档、冷归档对象需要先在控制台解冻才能读取。
- 不处理对象版本与追加上传（Appendable）对象的追加写；追加对象可以正常读取与删除。
- 2025-03-20 之后开通的账号在中国内地地域，不填自定义域名（或内网访问）时数据接口会被拒。

## 测试

- `go test ./internal/drivers/oss/`：
  - 规范请求按文档示例逐字节核对；规范查询串与 URI 编码；
  - 假 OSS：测试服务端**独立实现**一遍 V4 签名校验（请求头签名与 URL 签名都校验），通过后把请求翻译成 S3 请求交给进程内 gofakes3，在它上面跑 `vfstest.Run` 全部用例（默认分片与 256 KiB 小分片各一遍），并断言没有任何签名校验失败；
  - 503 重试、预签名下载、错误归类与密钥不外泄、服务端忽略 Range、分片复制的请求形状。
- `scripts/manual/oss.sh`：真实账号手测，配置从 `.secrets/oss.json` 读取。
