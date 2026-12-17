# cos_account — 腾讯云账号（全部存储桶）

实现：`lemuni-drive-core/internal/drivers/cosaccount`（账号级接口）+ `internal/drivers/objacct`（账号型公共层，spec §6.2）。
进入存储桶后与 [cos.md](cos.md) 完全相同：COS 的 S3 兼容接口（SigV4、虚拟主机寻址、ListObjects V1），复用 s3 驱动的 minio-go 后端与 `objfs`。
单桶的 `cos` 驱动照旧保留，两者互不影响。

## 配置

| 键 | 类型 | 说明 |
|---|---|---|
| `secret_id` | text，必填 | 访问管理 → API 密钥管理。主账号密钥能看到全部存储桶；子账号密钥需要 `cos:GetService`，能看到 / 读写哪些桶由它的授权决定。 |
| `secret_key` | password，Secret，必填 | |
| `allow_create_bucket` | bool（高级），默认 false | 打开后在根目录建目录 = 新建存储桶（名称必须是「名称-APPID」）。 |
| `create_region` | text（高级），`show_if: allow_create_bucket` | 新建存储桶的地域，留空为 `ap-guangzhou`。 |
| `account` | text，FromAuth，`AccountField` | 列出存储桶时返回的主账号 UIN（`Owner.DisplayName`，没有时从 `Owner.ID` 的 `uin/…` 里取），驱动经 `SaveConfig` 回写，只用于显示。 |

`DriverInfo.BucketRoot = true`，没有交互登录（`Auth` 为空）。

## 接口与查证（2026-12）

- 列存储桶：腾讯云文档「GET Service（List Buckets）」<https://cloud.tencent.com/document/product/436/8291>。`GET /` 发到 `service.cos.<域名>` 返回全部地域的存储桶（发到 `cos.<地域>.myqcloud.com` 只返回该地域的）；每个 `Bucket` 有 `Name`（名称-APPID）、`Location`（地域）、`CreationDate`、`BucketType`；`marker` / `max-keys`（默认与上限 2000）翻页，`IsTruncated` + `NextMarker`；`Owner.ID` 形如 `qcs::cam::uin/<主账号>:uin/<子账号>`。文档提示新建的存储桶可能不会立刻出现在列表里（最终一致）。
- 签名：GET Service 用 COS 原生签名（`q-sign-algorithm=sha1`，文档「请求签名」<https://cloud.tencent.com/document/product/436/7778>）：`SignKey = HMAC-SHA1(SecretKey, KeyTime)`，`HttpString = 小写方法\n路径\n参数\n头部\n`，`StringToSign = sha1\nKeyTime\nSHA1(HttpString)\n`，`Signature = HMAC-SHA1(SignKey 的十六进制串, StringToSign)`；参数与头部的键 URL 编码后转小写、按字典序排列。只签 `host` 头，有效期 10 分钟（起点往前 1 分钟容忍时钟偏差）。
- 进入存储桶：按 `Location` 访问 `<桶>.cos.<地域>.<域名>`，「访问域名」设置与 cos 驱动相同（默认自动，见 cos.md）。
- 新建存储桶（可选）：S3 兼容的 PUT Bucket（minio-go `MakeBucket`，地域 = `create_region`）。**没有用真实账号验证过**（默认关闭）。

## 行为

见 spec §6.2：根目录列存储桶（`extra.region`、`extra.created`、`extra.bucket`）；根目录不能放文件；不能删除、移动、改名存储桶；跨存储桶移动 / 复制由引擎读写复制；回收站在各桶自己的 `/.lemuni-trash`；没有容量；存储桶列表缓存 30 秒，`refresh` 强制重列。

## 扫码登录腾讯云账号（像 COS Browser 那样）的调研结论：不可行，不实现

问题：能不能像腾讯云官方的 COS Browser 那样「用腾讯云账号登录 / 微信扫码」直接列出全部存储桶，而不需要用户去建 API 密钥？

结论：**没有对第三方开放、合规且稳定的方式，不实现。** 依据（2026-12-05 查证）：

1. COS Browser 桌面端的登录方式（文档「桌面端使用说明」<https://cloud.tencent.com/document/product/436/38103>）有「密钥登录（永久密钥）」「腾讯云账号登录（含子用户，可用微信、邮箱、QQ、微信公众号、企业微信）」「共享链接登录」「授权码登录」。其中「腾讯云账号登录」是腾讯云自家客户端走自家控制台登录态，文档没有公开它的协议，也没有说明可供第三方应用使用；文档同时说明这种方式「存在登录态失效问题」，大文件上传建议改用密钥。
2. 腾讯云没有面向第三方应用的「OAuth 授权后代表用户调用云 API」的开放平台：访问管理（CAM）的角色 SSO（「角色 SSO 概述」<https://cloud.tencent.com/document/product/598/30284>、「创建角色 OIDC 配置」<https://cloud.tencent.com/document/product/598/73473>、STS「申请 OIDC 角色临时访问凭证」AssumeRoleWithWebIdentity <https://cloud.tencent.com/document/product/1312/73070>）是**用户在自己账号里配置信任某个身份提供商并建角色**，再用该身份提供商签发的令牌换角色临时密钥——这要求用户先在控制台建身份提供商与角色，并且需要一个我们运营的、受信任的 OIDC 身份提供商，对本机运行的开源客户端不成立，也并不比建一对子账号密钥简单。
3. STS 的 `GetFederationToken`（获取联合身份临时访问凭证）必须用永久密钥调用（接口文档写明仅支持永久密钥调用），只能在已有密钥的前提下派生权限更小的临时密钥，解决不了「没有密钥」的问题。
4. 用内嵌浏览器打开腾讯云控制台登录页、取控制台 Cookie 再调控制台内部接口列桶：控制台内部接口不是公开 API，没有文档与稳定性承诺，等同于逆向控制台私有接口，违反 docs/drivers.md §2「合规」与本项目规则，**不做**。COS Browser 的「授权码」格式也是它的私有实现，不做兼容。

替代做法（界面「i」说明里已写）：在访问管理里建一个只授权 COS 的子账号（需要 `cos:GetService` 才能列出存储桶），用它的 SecretId / SecretKey 添加「腾讯云账号」存储；只需要一个桶时用单桶的 `cos` 驱动并给子账号只授权该桶。

可以考虑的后续扩展（未实现）：「粘贴临时密钥」登录方式——用户自己在 COS Browser「生成授权码」或用 STS 生成的 `TmpSecretId` / `TmpSecretKey` / `Token` 粘贴进来，签名带 `x-cos-security-token`；临时密钥会过期（默认 2 小时、最长 12 小时），过期后报 `ErrAuthExpired` 要求重新粘贴，适合临时访问别人分享的存储桶。

## 测试

- `go test ./internal/drivers/cosaccount/`：进程内 HTTPS 测试服务器 + 「任何主机名都拨到测试服务器」的传输层，按真实域名验证：
  - `service.cos.tencentcos.cn` 的 GET Service 由测试实现，按同样规则重算并校验原生签名，每页只给一个桶，验证翻页与账号 ID 回写；
  - 存储桶请求交给 gofakes3（虚拟主机寻址，`cos.ap-guangzhou.myqcloud.com`、`cos.ap-shanghai.myqcloud.com` 两个地域），断言每个桶都按自己地域的域名访问、只用 ListObjects V1；
  - 在 `/beta-1250000000/套件` 下跑 `vfstest.Run` 全部用例；签名错误报 `ErrAuthExpired` 且不含密钥；建桶名称缺 APPID 时提示带 APPID 的示例。
- 公共层（根目录规则、回收站、跨桶、存储桶列表缓存）的用例在 `internal/drivers/s3account`（gofakes3 多桶）。
- `scripts/manual/cos_account.sh [测试用存储桶]`：真实账号手测，配置从 `.secrets/cos_account.json` 读取。
