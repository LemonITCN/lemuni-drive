# cos — 腾讯云 COS

实现：`lemuni-drive-core/internal/drivers/cos`。走 COS 的 S3 兼容接口（SigV4），复用 s3 驱动的 minio-go 后端与 `objfs` 对象存储公共层（目录语义、写入、移动复制、可续传分片、错误归类见 [s3.md](s3.md)）。
以 Lemi（MIT，同作者）`lemi-service/internal/backup/target/s3.go` 里的 COS 部分为基础扩展；没有参考任何 GPL / AGPL 代码。

## 配置

| 键 | 类型 | 说明 |
|---|---|---|
| `region` | text，Endpoint | 地域，如 `ap-guangzhou`、`ap-shanghai`、`ap-beijing`、`ap-hongkong`。也是签名地域。 |
| `bucket` | text，Endpoint | 「名称-APPID」，如 `backup-1250000000`。 |
| `secret_id` | text | 访问管理 → API 密钥管理；建议用只授权该存储桶的子用户密钥。 |
| `secret_key` | password，Secret | |
| `prefix` | text | 只使用存储桶里的这个目录。 |
| `domain` | select（高级），Endpoint | 访问域名：`auto`（默认）/ `myqcloud.com` / `tencentcos.cn`。 |
| `accelerate` | bool（高级），Endpoint | 全球加速域名 `cos.accelerate.<域名>`（需先在控制台开启）。 |
| `endpoint` | text（高级），Endpoint | 自定义端点（私有化部署、代理），不含存储桶名，存储桶按虚拟主机风格拼在前面。 |
| `storage_class` | select（高级） | `STANDARD` / `STANDARD_IA` / `INTELLIGENT_TIERING` / `ARCHIVE` / `DEEP_ARCHIVE`；留空用存储桶默认。 |

端点：`https://<bucket>.cos.<region>.<域名>`（腾讯云文档「地域和访问域名」）。

- **访问域名「自动」**（`internal/drivers/cos/auto.go`）：读写先走 `myqcloud.com`，第一次请求前用 HEAD 探测；证书过期 / 不匹配，或它连不上而 `tencentcos.cn` 通时，改发到 `tencentcos.cn` 并重新签名，10 分钟后再试。原因：部分网络对 `tencentcos.cn` 限速（2026-12 实测同一入口 IP 只换域名，8 连接上传约 5.5 MB/s 对几乎没有增量），另一些网络下 `myqcloud.com` 返回过期证书。访问链接、预签名地址与列出存储桶在「自动」时一律用 `tencentcos.cn`。指定了域名就只用那个。旧版本新建存储时自动存下的 `tencentcos.cn`（当时的默认值）由数据库迁移 0002 改为「自动」。

- **内网**：COS 没有单独的内网域名，在同地域腾讯云 CVM 上访问默认域名会自动解析到内网，所以没有内网开关。
- **自定义域名**：不支持。COS 的 CDN 加速域名与自定义源站域名不能用 SigV4 的虚拟主机寻址签名访问（minio-go 会把存储桶拼进域名，签名里的 Host 对不上）。需要经由自定义域名分享文件时，用预签名直链或 CDN 自身的鉴权。

## 协议细节

- 寻址固定虚拟主机风格；列表用 ListObjects V1（`marker`，COS 的 S3 兼容层对 V2 的支持不完整，沿用 Lemi 的选择）。
- 签名 `UNSIGNED-PAYLOAD` + `Content-MD5`，不用 aws-chunked 与尾随校验头。
- ETag：单次上传的对象 ETag 是内容 MD5（SSE-KMS 加密的除外），作为 `md5` 哈希给出；`x-cos-hash-crc64ecma` 作为 `crc64` 给出（HEAD 时）。

## 可选接口

与 [s3.md](s3.md) 相同：Mover、Copier（5 GiB 以上分片复制）、Linker（预签名 SigV4，默认 15 分钟，上限 7 天）、Hasher、MultipartPutter、Tester。

## 已知限制

- 单对象上限按 48.8 TiB 声明；对象键最长 850 字节（`Features.NameMaxLen` 按单个文件名 850 字节声明，整条路径的上限由服务端报错）。
- 归档、深度归档对象需要先恢复才能读取。

## 测试

- `go test ./internal/drivers/cos/`：进程内 gofakes3 开启虚拟主机寻址（`WithHostBucketBase`），测试传输层把任意主机名拨到测试服务器，从而按真实的 `<bucket>.<端点>` 域名跑 `vfstest.Run` 全部用例，并断言只用虚拟主机域名、只用 ListObjects V1；另有配置解析（默认端点、全球加速、非法值）与「存储桶不存在」错误提示的用例。
- `scripts/manual/cos.sh`：真实账号手测，配置从 `.secrets/cos.json` 读取。
