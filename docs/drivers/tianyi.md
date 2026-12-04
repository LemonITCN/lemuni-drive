# tianyi — 天翼云盘

实现：`lemuni-drive-core/internal/drivers/tianyi`，走天翼云盘网页版接口（`cloud.189.cn`、`upload.cloud.189.cn`）与天翼账号统一认证（`open.e.189.cn`）。路径解析与缓存等由公共框架 `internal/drivers/netdisk` 完成。

只使用账号本身的权益：不做多线程加速下载、不绕过限速与会员限制、不处理验证码。

## 接口来源与查证

查证日期：2026-12-04。

- 天翼云盘没有面向个人开发者开放的开放平台（搜索只找到天翼云 ctyun.cn 的其他产品文档），所以没有开放平台登录方式。
- 网页版文件接口（`/api/open/file/listFiles.action`、`createFolder.action`、`renameFile.action` / `renameFolder.action`、`/api/open/batch/createBatchTask.action` 与 `checkBatchTask.action`、`/api/portal/getFileInfo.action`、`/api/portal/getUserSizeInfo.action`）：阅读 OpenList（AGPL）`drivers/189` 与 `drivers/189pc` 的接口行为，**未复制代码**。
- 网页版加密上传（`/person/initMultiUpload`、`getMultiUploadUrls`、`commitMultiUploadFile`，AES + HMAC + RSA 加密签名）：同上，按行为自己实现（`upload.go`）。所有密钥都在运行时向网盘获取（`/api/security/generateRsaKey.action` 的公钥、`/v2/getUserBriefInfo.action` 的 sessionKey）。
- 扫码登录（`appConf.do`、`getUUID.do`、`image.do`、`qrcodeLoginState.do`，状态 `-106` 等待、`-11002` 已扫码、`-11001` 过期、`0` 成功）：同上。

### 不确定点（需真实账号手测确认，见 `scripts/manual/tianyi.sh`）

1. **加密细节**：AES-128-ECB + PKCS#7、密文用**小写**十六进制；HMAC-SHA1 签名用小写十六进制；RSA 用 PKCS#1 v1.5、Base64；`fileMd5` / `sliceMd5` / 分片 MD5 用**大写**十六进制，多片时 `sliceMd5 = MD5(各片大写 MD5 以换行连接)`。网页端 JS 的大小写如有不同，上传会报签名或校验错误，需要按手测结果调整。
2. **文件名编码**：上传参数里的 `fileName` 只做一次查询串编码（社区实现有先 `QueryEscape` 再编码的写法，可能是双重编码）。中文名上传后若出现 `%E4…` 这样的名字，需要改成双重编码。
3. **commit 的 `opertype`**：用 `1`（不覆盖；框架已确认目标不存在，覆盖由框架先以临时名上传再替换完成）。
4. **扫码流程**：`loginUrl.action` 跳转到登录页取 `lt` / `reqId`，`appConf.do` 取 `returnUrl` / `paramId`；二维码图片用 `image.do?uuid=<encodeuuid>`（作为 `QRImage` 下发），取不到时退回直接编码 `uuid`（扫不扫得出未确认）。成功后依次打开 `redirectUrl` 的重定向链，收集 `cloud.189.cn` 设置的 Cookie，要求有 `COOKIE_LOGIN_USER`。手动跟随重定向用的是 `Deps.HTTPClient` 的浅拷贝（同一个 Transport，即同一套出站防护与代理，只改了不自动跟随重定向）。
5. **下载**：`getFileInfo.action` 的 `fileDownloadUrl` 是协议相对地址，第一跳带 Cookie，网盘 302 到带签名的 CDN 地址（作为直链，不含凭据）；若没有重定向则带 Cookie 直接下载（不作为直链）。
6. **搜索**：`/api/open/file/searchFiles.action`（`folderId`、`filename`、`recursive=1`），结果条目需要带 `parentId` 才能还原路径，没有的会被丢弃。
7. **分享**：`/api/open/share/createShareLink.action`（`expireTime` 1 / 7 / 2099 天、`shareType=3`）、`/api/portal/listShares.action`、`/api/portal/cancelShare.action`；一次只分享一个条目，访问码由网盘生成（不能自定义）。
8. **回收站**：删除（`DELETE` 批量任务）进回收站；恢复用 `RESTORE`、彻底删除用 `CLEAR_RECYCLE` 批量任务，回收站标识把类型、ID、名字编码在一起。
9. **新建目录重名**：网页版对重名目录的行为（报错或自动改名）未确认；框架先确认不存在，若网盘自动改了名会删掉多出来的目录并重试。

## 配置

| 键 | 类型 | 说明 |
|---|---|---|
| `login_mode` | select，Endpoint | `web_qrcode`（默认）/ `web_login`（内嵌官方登录页，只有图形客户端能用）/ `paste_cookie` |
| `root_folder_id` | text，高级 | 作为存储根的目录 ID，默认 `-11`（个人云根目录） |
| `cookie` | password，Secret，FromAuth | 登录后自动填写（至少包含 `COOKIE_LOGIN_USER`） |
| `account` | text，FromAuth | 登录账号（网盘返回的脱敏形式，没有时用昵称），三种方式都经 `getUserBriefInfo` 填写。是 `AccountField`，界面显示「已登录：<账号>」 |

表单规则见 docs/drivers.md §3.3：`FromAuth` 字段不在表单里出现，由登录流程写入；每个字段的 `help` / `help_en` 写明是什么、去哪里拿、默认值含义（`internal/vfs/registry_fields_test.go` 强制检查）。

## 登录

- **web_qrcode**：见上，二维码以图片（`QRImage`）下发，每 2 秒 `Poll`。
- **web_login**（契约见 docs/drivers.md §3.2）：`webview` 步骤 `url` 为 `https://cloud.189.cn/web/login.html`；`success_cookies`：`cloud.189.cn` 下出现 `COOKIE_LOGIN_USER`；`cookie_domains`：`cloud.189.cn`；`cookie_urls`：`https://cloud.189.cn/`；`timeout_sec` 900。驱动只取 `cloud.189.cn` 下的 Cookie，用 `getUserBriefInfo` 确认有效。**尚未在内嵌浏览器里用真实账号走通**。
- **paste_cookie**：`input` 步骤，字段 `cookie`。缺少 `COOKIE_LOGIN_USER` 或网盘不接受时停在输入步骤并说明原因。
- 会话失效（`InvalidSessionKey` 等）一律报 `ErrAuthExpired`，存储状态变为「需要重新登录」。

## 能力

| 能力 | 支持 | 说明 |
|---|---|---|
| 列表分页 / 元信息 | 是 | 页码翻页；列表带 MD5，`Hash(md5)` 可用 |
| 区间下载 / 直链 | 是 | 直链为 CDN 签名地址 |
| 上传 / 秒传 | 是 | 10 MiB 分片，MD5 秒传（`fileDataExists`） |
| 新建目录 / 改名 / 移动 / 复制 | 是 | 移动、复制走批量任务 |
| 删除 | 是 | 进回收站后清除 |
| 原生回收站 / 搜索 / 容量 / 分享 | 是 | 见不确定点 |

## 测试

- `tianyi_test.go` + `mock_test.go`（HTTPS httptest 模拟网页版：Cookie 会话、`noCache`、`fileListAO` 分页、批量任务轮询、下载 302 到 CDN、上传接口**真实地用 RSA 私钥解出密钥并校验 HMAC 签名与 AES 参数**、分片 MD5、`sliceMd5`、扫码登录全流程与重定向 Cookie）：`vfstest.Run` 全部通过，另测秒传、回收站、分享、搜索、扫码、内嵌登录页与粘贴 Cookie。
- 真实账号：`scripts/manual/tianyi.sh login`（扫码图片 `.secrets/tianyi-qr.png`）与 `test`。
