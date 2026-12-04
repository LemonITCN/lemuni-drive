# webdav — WebDAV

实现：`lemuni-drive-core/internal/drivers/webdav`。按 RFC 4918（WebDAV）与 RFC 4331（配额属性）自己实现请求，没有使用 gowebdav，也没有参考任何 GPL / AGPL 代码。

## 配置

| 键 | 类型 | 说明 |
|---|---|---|
| `preset` | select | `generic`（默认）/ `jianguoyun` / `nextcloud` / `owncloud` / `openlist` / `synology` |
| `url` | text，Endpoint | WebDAV 根地址（含路径），必须 http(s)，不能带用户名密码、查询参数或 `#`。选坚果云时可留空，默认 `https://dav.jianguoyun.com/dav/`。 |
| `username` | text | 留空则不发 Authorization 头。 |
| `password` | password，Secret | Basic 认证。 |

只支持 Basic 认证。用明文 `http://` 且填了用户名时，日志里会给一条警告（不含凭据）；公网服务务必用 `https://`。

## 请求与错误

- 网络只走 `Deps.HTTPClient`；`Deps.HTTPClient` 为空时 `Open` 返回 `ErrInvalidConfig`。
- 幂等请求（PROPFIND、GET、MKCOL、DELETE、MOVE、COPY、可重放的 PUT）对网络错误与 408 / 429 / 5xx 指数退避重试，最多 5 次，遵守 `Retry-After`（上限 30 秒）。流式 PUT 不可重放，不重试。
- 状态码归类：401 → `ErrAuthExpired`；403 → `ErrPermission`；404 / 410 → `ErrNotExist`；405 → `ErrNotSupported`；409 → `ErrNotExist`（父目录不存在）；412 → `ErrExist`；413 → `ErrTooLarge`；423 → `ErrConflict`；429 → `ErrRateLimited`（带 `Retry`）；507 → `ErrQuotaExceeded`；207（部分失败）→ `ErrConflict`；其他 5xx → `ErrUnavailable`。
- 错误说明里不放响应体内容。URL 里没有凭据（凭据只在 Authorization 头里）。
- PROPFIND 响应上限 512 MiB；XML 解析不处理外部实体。

## 路径

- 每段用 `url.PathEscape` 编码（空格、`#`、`?`、`%`、非 ASCII 都会编码）。服务端返回的 `href` 解码后去掉根路径前缀得到规范路径（前缀不区分大小写匹配，兼容服务端规范化大小写）；无法表示的名字（反斜杠、控制字符等）跳过不列。
- 列目录用带结尾 `/` 的地址，其他操作不带（部分服务端对不带 `/` 的目录 PROPFIND 会 301，Go 会把重定向后的方法改成 GET）。

## 写入

- 先 PROPFIND 目标：是目录返回 `ErrIsDir`（防止 MOVE 用文件整体替换掉目录）；存在且不覆盖返回 `ErrExist`。
- PUT 到同目录 `.lemuni-part-<随机>`，成功后 `MOVE` 为正式名（`Overwrite: T/F`）；失败、取消、长度不符时 DELETE 临时文件（服务端可能还在收尾加锁，重试几次）。这样即使服务端（如 golang.org/x/net/webdav）在上传中断时留下半个文件，也只会是临时名，`List` 里隐藏。
- 大小未知（`Size < 0`）：先暂存到 `Deps.SpoolDir`（为空时用系统临时目录）再按已知长度上传。原因：坚果云、nginx 等很多服务端不接受分块传输编码。`Features.NeedSize` 保持 false，引擎不用再暂存一次。
- 长度校验：数据比声明的少 → `ErrSizeMismatch`（请求中止）；比声明的多 → 上传后检测到，删除临时文件并报 `ErrSizeMismatch`。
- Nextcloud / ownCloud 预设下，`PutOptions.ModTime` 通过 `X-OC-Mtime` 头设置修改时间；其他服务端修改时间为上传时间。
- 父目录不存在时逐级 MKCOL（已确认存在的目录缓存 30 秒，减少请求）。

## 读取

- `Open` 先用最近 30 秒内 List / Stat 看到的条目判断是否目录与文件大小，没有时 PROPFIND 一次。
- 区间读取用 `Range`；服务端忽略 `Range` 返回 200 时在本地跳过前面的字节；206 时核对 `Content-Range` 起点；416 视为读到末尾。
- OpenList / Alist 的 GET 会 302 到底层存储的直链：由 `Deps.HTTPClient` 跟随，Go 在跨主机重定向时不会带上 Authorization。

## 可选接口

| 接口 | 实现 |
|---|---|
| Mover | 服务端 `MOVE`。先 PROPFIND 目标，不覆盖时目标存在直接 `ErrExist`（不完全依赖服务端遵守 `Overwrite: F`）。 |
| Copier | 服务端 `COPY`，`Depth: infinity`。 |
| Quotaer | PROPFIND `quota-available-bytes` / `quota-used-bytes`；服务端不提供时 `ErrNotSupported`。 |
| Tester | PROPFIND 根地址，确认是集合。 |

未实现：Linker（WebDAV 下载需要认证，不能给出免认证直链）、Hasher（各服务端扩展不统一，由引擎下载计算）、Searcher、Trasher、Sharer、MultipartPutter、ChangeWatcher。

`List` 没有服务端分页（PROPFIND Depth:1 一次返回整个目录），驱动在本地按名字排序分页，游标是上一页最后一个名字。

## 各服务的已知限制

以下限制来自各服务的公开说明与使用经验，**本次开发没有在线核对官方最新文档**，以官方说明为准：

- **坚果云**：地址固定 `https://dav.jianguoyun.com/dav/`；密码必须用网页端「账户信息 → 安全选项 → 第三方应用管理」生成的应用密码，不是登录密码。WebDAV 根目录下只能是同步文件夹（如「我的坚果云」），不能直接在根目录放文件（会返回 403 → `ErrPermission`）。第三方应用有请求频率限制（按 30 分钟窗口计，免费账号额度较低），超限返回 503 / 429，驱动退避重试后报 `ErrRateLimited` / `ErrUnavailable`。单文件大小、每月上传流量也有限制。每次上传会多一个 MOVE 请求（保证不留半个文件），频率限制紧张时请注意。
- **Nextcloud / ownCloud**：地址 `https://主机/remote.php/dav/files/用户名/`；开启两步验证时必须用应用密码。上传单文件大小受服务端 PHP / 反向代理配置限制（超过返回 413 → `ErrTooLarge`）。Nextcloud 自带分块上传协议（v2），本驱动暂未使用。
- **OpenList / Alist**：地址 `http://主机:5244/dav/`；需要在 OpenList 用户权限里打开 WebDAV 读 / 写。下载走 302 直链。跨底层存储的 COPY / MOVE 可能在 OpenList 内部变成后台任务，返回成功时数据未必已经就位。底层存储本身的限制（单文件上限、不支持空文件等）同样适用。
- **群晖 WebDAV Server**：默认 HTTPS 端口 5006（HTTP 5005），需要在套件里启用并给账号共享文件夹权限。
- **通用**：只支持 Basic 认证（不支持 Digest / NTLM）；不支持 LOCK。

## 测试

`go test ./internal/drivers/webdav/`：用 `golang.org/x/net/webdav` 起进程内服务（`httptest`，带 Basic 认证，真实临时目录）跑 `vfstest.Run`，分别测有路径前缀（`/dav/`）与根路径两种部署；另有 401 归类且错误不含密码、上传中断后服务端磁盘上不留任何文件、特殊字符路径编码、配额解析（Nextcloud 风格响应）、配置校验的用例。
