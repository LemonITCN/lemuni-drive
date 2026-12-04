# 存储驱动契约

权威接口在 `lemuni-drive-core/internal/vfs/vfs.go`，本文补充写驱动时必须遵守的规则。总体设计见 `docs/spec.md` §6。

## 1. 新增一个驱动

1. 在 `lemuni-drive-core/internal/drivers/<id>/` 建包，实现 `vfs.Driver`（工厂）与 `vfs.Storage`（实例），按能力实现可选接口。
2. 在包的 `init()` 里 `vfs.Register(...)`，并在 `internal/drivers/all/all.go` 加空白导入。
3. 写 `docs/drivers/<id>.md`：接口来源（官方文档链接与查证日期，或「参考 OpenList 的接口行为，未复制代码」）、登录方式、已知限制（单文件上限、限流、目录限制）、哪些可选接口实现了。
4. 测试：`vfstest.Run` 一致性测试必须全部通过。没有可在 CI 里跑的服务端时，用 `httptest` 写接口回放测试（录制的响应不得含真实账号信息），并在 `scripts/manual/<id>.sh` 给出用真实账号手测的脚本（凭据只从 `.secrets/` 读取）。
5. 不复制任何 AGPL / GPL 代码。可以阅读 OpenList、BaiduPCS-Go 等项目理解接口，但实现必须自己写。可以复用 Lemi（MIT，同作者）的代码。

## 2. 必须遵守

- **网络**：只用 `Deps.HTTPClient` / `Deps.Dial`（已经装好出站防护、代理、超时），不自建客户端。
- **凭据**：刷新后的令牌 / Cookie 先 `Deps.SaveConfig` 成功再使用；日志与错误里不出现凭据、签名、Cookie。
- **错误**：一律归类到 `vfs.Err*`（用 `vfs.Wrap` / `vfs.Errorf`）。登录失效必须是 `ErrAuthExpired`；限流是 `ErrRateLimited` 并尽量填 `Retry`。
- **不留半个文件**：Put 失败、取消、长度不符时，正式路径上不能出现不完整的文件。
- **大小未知写入**：`Features.NeedSize` 为 false 时必须支持 `Size < 0`；做不到就声明 `NeedSize`，引擎会先暂存。
- **路径 → ID**：按 ID 寻址的网盘在驱动内部缓存路径到 ID 的映射（可持久化到 `Deps.CacheDir`），写操作后更新缓存，遇到 ID 失效时清缓存重查一次。
- **分页**：后端分页的列表必须用 `ListOptions.Cursor` / `ListPage.Next` 透传，不要一次拉完上万条。
- **重试**：网络错误、408 / 429 / 5xx 指数退避重试（最多 5 次），写操作重试必须幂等。
- **秒传**：后端支持按哈希秒传时，在 `Features.NeedHash` 声明需要的哈希，Put 时先尝试秒传。
- **合规**：网盘驱动只用账号本身的权益，不实现绕过限速、风控、会员限制的功能；遵守后端的频率限制。

## 3. 交互授权

需要扫码 / 设备码 / 验证码登录的驱动在 `DriverInfo.Auth` 声明登录方式，并实现 `vfs.Authenticator`：

- `StartAuth` 返回 `AuthSession`；`Current()` 给出第一步（通常是 `qrcode`，`QRContent` 是要编码成二维码的文本，界面自己画；后端只给图片时用 `QRImage` data URL）。
- 界面每隔 `PollAfter` 调一次 `Poll`；扫码后 `Status` 变为 `scanned`，确认后 `Kind=done`，`Result()` 返回要写进配置的字段（Cookie、refresh_token、用户名等，标记了 `FromAuth` 的字段）。
- 过期返回 `Kind=expired`，界面提供「刷新二维码」（重新 `StartAuth`）。

## 4. 各驱动

见 `docs/drivers/` 目录。
