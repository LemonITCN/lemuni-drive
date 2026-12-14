# oss_account — 阿里云账号（全部 Bucket）

实现：`lemuni-drive-core/internal/drivers/ossaccount` + `internal/drivers/oss/account.go`（账号级接口，复用 oss 包的 V4 签名、重试与错误归类）+ `internal/drivers/objacct`（spec §6.2）。
进入 Bucket 后与 [oss.md](oss.md) 相同：原生 REST + V4 签名、objfs 目录语义。单桶的 `oss` 驱动照旧保留。

## 配置

| 键 | 类型 | 说明 |
|---|---|---|
| `access_key_id` | text，必填 | RAM 用户的 AccessKey；需要 `oss:ListBuckets`，能看到 / 读写哪些 Bucket 由授权决定。不建议用主账号 AccessKey。 |
| `access_key_secret` | password，Secret，必填 | |
| `internal` | bool，Endpoint | 本机是阿里云 ECS 时打开：每个 Bucket 走它所在地域的内网域名（列表返回的 `IntranetEndpoint`）。只有与 ECS 同地域的 Bucket 能连上。 |
| `allow_create_bucket` | bool（高级），默认 false | 在根目录建目录 = 新建 Bucket（PutBucket，私有、标准存储）。 |
| `create_region` | text（高级），`show_if: allow_create_bucket` | 新建 Bucket 的地域 ID（可带 `oss-` 前缀），留空为 `cn-hangzhou`。 |
| `account` | text，FromAuth，`AccountField` | 列 Bucket 时返回的账号 UID（`Owner.ID`），驱动回写，只用于显示。 |

## 接口与查证（2026-12）

- 列 Bucket：阿里云文档「ListBuckets（GetService）」<https://help.aliyun.com/zh/oss/developer-reference/listbuckets>。`GET /` 发到服务域名 `oss-cn-hangzhou.aliyuncs.com`（任一地域的服务域名都返回账号下全部地域的 Bucket），`max-keys=1000`、`marker` 翻页（`IsTruncated` + `NextMarker`）。每个 Bucket 有 `Name`、`Location`（`oss-cn-hangzhou`）、`Region`（`cn-hangzhou`）、`ExtranetEndpoint`、`IntranetEndpoint`、`StorageClass`、`CreationDate`；`Owner.ID` 与 `DisplayName` 相同。
- 签名：OSS V4（`OSS4-HMAC-SHA256`），服务级请求的规范 URI 是 `/`（没有 Bucket，`signer.canonicalURI` 在 bucket 为空时这样处理），签名地域 `cn-hangzhou`。
- 进入 Bucket：Host = `<Bucket>.<ExtranetEndpoint>`（内网时 `IntranetEndpoint`）；返回的域名不是 `oss-*.aliyuncs.com` 形式时不信任，改按 `Region` 拼 `oss-<Region>[-internal].aliyuncs.com`。签名地域取 Bucket 的 `Region`。
- 新建 Bucket（可选）：PutBucket（`PUT /` 发到 `<Bucket>.oss-<地域>.aliyuncs.com`）。**没有用真实账号验证过**（默认关闭）。

## 访问链接

`DriverInfo.Links = [public_link]`，配置项 `link_domains`（高级，每个存储桶都可选这些手填域名）。每个存储桶的 objfs.FS 由 oss 驱动的后端提供访问链接（签名、域名发现、公共读判断见 [oss.md](oss.md)「访问链接」），按路径所在的桶转发由 objacct 负责。对象 ACL 与存储桶不一致、阻止公共访问的提示要等 objfs 支持后端的 `PublicWarnings`（单桶 oss 驱动已有）。

## 已知限制

- 2025-03-20 之后开通的阿里云账号，在中国内地地域用默认公网域名读写 Bucket 数据会被拒（`PublicEndpointForbidden`，oss.md）。账号型存储没有逐个 Bucket 绑定自定义域名的地方：这类 Bucket 进入后会显示该错误说明；请对它单独用 `oss` 驱动添加并填写自定义域名，或在同地域 ECS 上打开「内网访问」。列 Bucket 本身（服务域名）不受影响。
- 阿里云 RAM 有面向 Web 应用的 OAuth（「从 Web 应用登录阿里云」），但它要求在用户自己的账号里创建 OAuth 应用并配置回调地址，对本机运行的开源客户端不适用；本驱动不提供扫码登录，用 RAM 子用户 AccessKey。

## 测试

- `go test ./internal/drivers/ossaccount/`：HTTPS 测试服务器 + 任意主机名拨号；测试侧独立实现 V4 签名校验（服务级规范 URI `/`、Bucket 级 `/<Bucket>/<key>`、各自地域），服务域名的 ListBuckets 每页一个 Bucket（翻页、账号回写），Bucket 请求翻译成路径风格交给 gofakes3；断言每个 Bucket 按自己地域的域名访问、内网开关走 `-internal` 域名、新建 Bucket、在 `/photos-sh/套件` 下跑 `vfstest.Run`；密钥错误报 `ErrAuthExpired` 且不含密钥。
- `scripts/manual/oss_account.sh [测试用 Bucket]`：真实账号手测，配置从 `.secrets/oss_account.json` 读取。
