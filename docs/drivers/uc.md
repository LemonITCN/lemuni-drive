# uc — UC 网盘

实现：`lemuni-drive-core/internal/drivers/uc`，完全复用夸克网盘的实现（`internal/drivers/quark`，见 [quark.md](quark.md)），只替换接口参数（`uc.Variant()`）。

只使用账号本身的权益：不做多线程加速下载、不绕过限速与会员限制。

## 接口来源与查证

查证日期：2026-12-04。UC 网盘与夸克网盘同属一家，网页端接口路径与字段相同。参数来源：阅读 OpenList（AGPL）`drivers/quark_uc/meta.go` 中两者的差异（接口地址、pr、Referer、User-Agent），**未复制代码**。

| 项 | 夸克 | UC |
|---|---|---|
| 接口 | `drive-pc.quark.cn/1/clouddrive` | `pc-api.uc.cn/1/clouddrive` |
| `pr` | `ucpro` | `UCBrowser` |
| Referer | `https://pan.quark.cn` | `https://drive.uc.cn` |
| User-Agent | `quark-cloud-drive/2.5.20` | `uc-cloud-drive/2.5.20` |
| 登录 Cookie 域名 | `quark.cn` | `uc.cn` |

### 不确定点（需真实账号手测确认，见 `scripts/manual/uc.sh`）

1. **扫码登录**：没有查证到 UC 网盘网页版可用的扫码接口（夸克用的 `uop.quark.cn` 不适用于 UC），所以 UC 只提供内嵌官方登录页与粘贴 Cookie 两种方式。
2. **登录 Cookie 名**：按与夸克相同的 `__pus` / `__puus` 处理（内嵌登录页以 `uc.cn` 下出现 `__pus` 判定成功）。若 UC 用别的名字，内嵌登录页会一直不判定成功，需要调整 `success_cookies`。
3. **下载**：OpenList 对 UC 标注只能代理下载（`OnlyProxy`），与我们的行为一致（驱动自己下载，不提供直链）。
4. **会员 / 容量接口、回收站、分享**：按与夸克相同的路径实现，未在 UC 上核对。
5. 其余同 [quark.md](quark.md) 的不确定点。

## 配置与登录

与夸克相同，只是没有 `web_qrcode`：`login_mode` 为 `web_login`（默认，内嵌官方登录页 `https://drive.uc.cn/`，只有图形客户端能用）或 `paste_cookie`。`cookie_urls`：`https://drive.uc.cn/`、`https://pc-api.uc.cn/`。

没有 `nickname` 字段、不声明 `AccountField`：UC 网盘没有查证到可用的账号信息接口（夸克用的 `pan.quark.cn/account/info` 没有 UC 对应地址），取不到昵称，按 docs/drivers.md §3.3 不留永远为空的账号字段，界面只显示「已登录」。

## 能力

同 [quark.md](quark.md)。

## 分享链接

与夸克共用实现（[quark.md](quark.md)「分享链接」），只是接口根地址（`pc-api.uc.cn`）与 `pr=UCBrowser` 不同。
- 域名：`drive.uc.cn`；链接形如 `https://drive.uc.cn/s/<id>?public=1`（`public` 参数忽略），提取码参数与子目录片段同夸克。规范化地址 `https://drive.uc.cn/s/<id>`。
- 待确认：UC 的分享页接口是否与夸克完全同参（`share/sharepage/token|detail|save`）没有用真实链接验证过；手测命令把 `QUARK` 换成 `UC`、`./internal/drivers/quark/` 换成 `./internal/drivers/uc/` 即可（`TestManualShare`）。

## 测试

- `uc_test.go`：用与夸克共用的模拟服务端（`quarkfake`，按 UC 的 `pr` 参数校验）跑 `vfstest.Run`，并检查 UC 不提供扫码方式。
- `share_test.go`：UC 分享链接解析表，以及按 UC 参数跑一遍匿名浏览、提取码与转存。
- 真实账号：按 `scripts/manual/uc.sh` 说明把 Cookie 写进 `.secrets/uc.json`，`login` 校验后 `test`。
