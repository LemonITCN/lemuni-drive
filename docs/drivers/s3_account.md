# s3_account — S3 兼容账号（全部存储桶）

实现：`lemuni-drive-core/internal/drivers/s3account` + `internal/drivers/objacct`（账号型公共层，spec §6.2）。
进入存储桶后与 [s3.md](s3.md) 相同（minio-go 后端 + objfs）。单桶的 `s3` 驱动照旧保留。

## 配置

沿用 s3 驱动的 `provider`、`endpoint`、`region`、`access_key`、`secret_key`、`path_style`（去掉 `bucket`、`prefix`、`storage_class`），另加：

| 键 | 类型 | 说明 |
|---|---|---|
| `allow_create_bucket` | bool（高级），默认 false | 在根目录建目录 = 新建存储桶（minio-go `MakeBucket`，地域 = `region`）。 |
| `account` | text，FromAuth，`AccountField` | ListBuckets 返回的 `Owner.DisplayName`（没有时 `Owner.ID`），驱动回写，只用于显示。 |

`region` 的含义：列存储桶时的签名地域；单一端点的服务商（R2、MinIO 与填了 `endpoint` 的情况）所有存储桶都用它。

## 接口

- 列存储桶：自己发 `GET /`（ListBuckets，SigV4 用 minio-go 的 `signer.SignV4`，请求体为空，`X-Amz-Content-Sha256` 是空串的 SHA-256），这样能拿到 `Owner`；AWS 带 `max-buckets=1000` 与 `continuation-token` 翻页，并读取 2024 年起返回的 `BucketRegion`；其他实现不带这两个参数（多数会一次返回全部）。
- 地域：服务商端点模板含 `{region}`（Amazon S3、B2、七牛、华为 OBS、京东云、火山 TOS、金山 KS3、Wasabi、DigitalOcean）且用户没填 `endpoint` 时，存储桶地域取 `BucketRegion`，没有时用 GetBucketLocation（minio-go，空值按 S3 约定为 `us-east-1`；列表时最多并发查 64 个，结果缓存），按地域端点访问；否则一律用填写的端点与地域。
- 错误：服务端错误 XML 解析成 `minio.ErrorResponse` 后交给 s3 后端统一归类（`Backend.Classify`），说明里不含密钥。

## 已知限制

- 有些 S3 兼容实现不允许用受限密钥列存储桶（只给了单桶权限的密钥会 403）：这种情况用单桶的 `s3` 驱动。
- 新建存储桶在各家的地域约束写法不同，只在 gofakes3 上测过（默认关闭）。

## 测试

- `go test ./internal/drivers/s3account/`：gofakes3 上建多个存储桶，覆盖根目录列桶（地域、创建时间、账号回写）、两个桶互不影响、根目录不能放文件 / 删除 / 改名存储桶、默认不能建桶、跨桶移动返回 `ErrNotSupported` 而同桶正常、存储桶列表缓存与 `Refresh`、桶内回收站（隐藏、恢复、清空、非法引用）、允许时新建存储桶、密钥错误；并在 `/alpha/vfstest-套件` 下跑 `vfstest.Run` 全部用例。
- `scripts/manual/s3_account.sh [测试用存储桶]`：真实账号手测，配置从 `.secrets/s3_account.json` 读取。
