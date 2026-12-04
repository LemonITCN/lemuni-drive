# lemuni — LemuniDrive 服务器

实现：
- 驱动：`lemuni-drive-core/internal/drivers/lemuni`（服务器上一个存储的 `vfs.Storage`）；
- 传输层与服务器管理：`lemuni-drive-core/internal/remote`（`Client`、`Manager`、管理代理）。

接口来源：本项目自己的 HTTP 接口（docs/spec.md §15），不涉及第三方服务。

## 1. 用法（spec §11）

- 「添加服务器」：填名字、地址、用户名、密码、两步验证码。客户端调用服务器的 `POST /api/v1/auth/device` 换取设备令牌（`lmdv_…`），字段级加密保存在本机 `remotes` 表里。
- 添加后，服务器上该账号可见的全部存储出现在本机命名空间 `/<服务器名>/<存储名>/…`，可以像本地存储一样浏览、传输、挂载、开放给本机 MCP。数据经服务器中转，本机不直连这些存储。
- 这个驱动在「添加存储」列表里隐藏（`Hidden`），也不能用 `POST /storages` 单独添加（`Open` 返回 `not_supported`）；实例由 `remote.Manager` 通过 `OpenRemote` 创建。
- 「管理服务器」：本机界面把请求发到 `/api/v1/remotes/{id}/proxy/<rest>`，守护进程带设备令牌转发为服务器上的 `/api/v1/<rest>`。
- 服务器上网盘存储的登录（扫码、粘贴 Cookie / 令牌、内嵌官方登录页）也走这条代理：`…/proxy/storages/login/start|poll`、`…/proxy/storages/{id}/login/start|poll`。客户端能力头 `X-Lemuni-Client-Caps` 在转发白名单里，服务器据此下发 `webview` 步骤；步骤与客户端提交的 `inputs` 都原样转发（docs/drivers.md §3.1）。

## 2. 地址规则

| 地址 | 处理 |
|---|---|
| `https://…` | 允许。TLS 按系统信任链校验，**不提供忽略证书错误**。 |
| `http://` + 回环 / 私有网段 / 链路本地 / `100.64.0.0/10`（Tailscale 等） | 允许，但必须二次确认（`confirm_plain_http: true`；未确认时错误 `detail.confirm_plain_http = true`）。域名要求全部解析结果都在这些网段里。 |
| `http://` + 公网地址 | 拒绝。 |
| 云元数据地址、`0x7f.1` 之类的数字写法、带用户名口令、带查询参数或 `#` | 拒绝。 |

- 可以带路径前缀（服务器挂在反向代理的子路径下）；结尾的 `/` 与 `/api/v1` 会自动去掉。
- 出站走 `netsafe`（本机所有者添加，允许内网；元数据地址始终拒绝；不走环境代理）。
- 明文 http 的服务器每次拨号后都核对实际连接的 IP 仍是回环 / 私有地址，防止域名被重绑定到公网。
- 不跟随任何重定向（3xx 当错误），防止设备令牌被带去别的地址。

## 3. 设备令牌

- 只出现在发往该服务器的 `Authorization: Bearer` 头里；不进日志、错误、审计、接口响应（`store.Remote.DeviceToken` 是 `json:"-"`）。
- 服务器回 401（令牌过期、被「登录设备」踢掉、改密码 / 重置两步验证后被吊销）时，本机把该服务器标为 `auth_expired`，推送 `storage.status` 事件（`kind: "remote"`），之后的操作直接报 `auth_expired`，直到 `POST /remotes/{id}/login` 重新登录。只有被拒绝的正是当前保存的令牌时才标记（重新登录后旧令牌的迟到请求不会把新令牌标成失效）。
- 重新登录成功后顺手吊销旧令牌；删除服务器时先到服务器上注销设备令牌（`POST /auth/logout`，尽力而为）。添加失败（例如保存时重名）也会立即注销刚拿到的令牌，不在服务器「登录设备」里留垃圾。

## 4. 存储列表与权限

- `GET /storages` 的结果缓存 10 秒（失败缓存 5 秒，服务器不可达时不必每个操作都等连接超时）；服务器上权限变化、存储增删在下次刷新时生效。
- 服务器上的「远程服务器存储」不再转出（不层层中转）；`disabled` 的存储状态显示为 `disabled`。
- 服务器给的 `my_perm` 交给本机引擎（本机只有本机所有者 / 管理员能访问远程存储）；真正的权限检查在服务器上做。
- 服务器上的「对 AI 隐藏」原样带到本机：本机 MCP 看不到这些存储。
- 每 5 分钟最多同步一次「最近同步时间」与「是否服务器管理员」。

## 5. 驱动能力

| 接口 | 服务器接口 | 说明 |
|---|---|---|
| List | `GET /fs/list` | 游标分页透传，单页最多 1000 |
| Stat | `GET /fs/stat` | |
| Open | `GET /fs/content?download=1` + `Range` | 核对 `Content-Range` 起点与收到的字节数，中途断开报错；起点超出文件末尾返回空 |
| Put | `PUT /fs/content` | 流式；大小未知时分块传输。数据比声明的短或长都在交出最后一个字节前报 `size_mismatch`，请求在服务器收全之前就被中断，服务器的引擎放弃写入，不留半个文件 |
| Mkdir / Remove | `POST /fs/mkdir`、`POST /fs/delete {permanent:true}` | |
| Mover / Copier | `POST /fs/move`、`/fs/copy` | 服务器转成传输任务时（目录、大文件、后端不支持服务端操作）长轮询 `/tasks/{id}/wait` 直到结束 |
| Trasher | `POST /fs/delete {permanent:false}`；`/trash/{id}/restore`；`DELETE /trash/{id}` | 删除进服务器的回收站（本机不留记录），在服务器回收站里能看到 |
| MultipartPutter | `POST /uploads` → `PUT /uploads/{id}?offset=` → `POST /uploads/{id}/complete` | 服务器持久化已接收字节数；本机或服务器重启后 `ResumeUpload` 继续；服务器只收到一片的一部分时跳过已收到的字节续传；合并前目标不可见 |
| Linker | `POST /fs/link` | 由服务器上的存储给直链（对象存储预签名等）；服务器上的驱动不支持时 `not_supported`。网盘直链可能与服务器 IP 绑定，本机下载未必可用 |
| Hasher | `GET /fs/hash` | 服务器能直接给出或替本机读一遍计算，数据不经本机 |
| Quotaer | `GET /quota` | |
| Searcher | `GET /fs/find` | 名称包含（`*关键字*`），非递归时 `max_depth=1` |
| Sharer | `/shares` | 服务器上的存储支持原生分享时 |
| URLFetcher | `POST /tasks {kind: fetch_url}` | 让服务器拉取 URL（出站受服务器的安全策略约束），返回服务器上的任务 ID |
| Tester | `GET /fs/stat` 存储根 | |

`Features` 只有 `ReadOnly`（来自服务器）；空文件、需要大小 / 哈希等限制由服务器的引擎兜底。

没有实现 `ChangeWatcher`（服务器的 `/events` 里有 `fs.changed`，后续可以接上挂载缓存失效）。

## 6. 错误映射

服务器错误码（`internal/apierr`）映射回 `vfs.Err*`：`not_found`→`ErrNotExist`、`already_exists`→`ErrExist`、`permission_denied` / `forbidden` / `reauth_required`→`ErrPermission`、`unauthorized`（设备令牌失效）与 `auth_expired`（服务器上该存储自身登录失效）→`ErrAuthExpired`、`rate_limited`→`ErrRateLimited`（带 `Retry-After`）、`unavailable` / `timeout` / 502–504 / 连接失败→`ErrUnavailable`，其余一一对应。说明文字以「服务器：」开头，来自服务器（服务器保证不含凭据）；连接错误不含请求地址。

只有 GET / HEAD 且无请求体的请求在网络错误、408、429、502–504 时指数退避重试（最多 4 次）；写操作不自动重试。

## 7. 管理代理的安全处理

- 只转发到该服务器的固定地址：`rest` 只作为路径拼在 `/api/v1` 之后；拒绝 `..`、反斜杠、`?`、`#`；接口层另外拒绝 `/remotes` 前缀（不层层转发）。
- 请求头白名单：`Accept`、`Accept-Language`、`Content-Type`、`Range`、`If-*`、`Last-Event-ID`。本机的 Cookie、CSRF、Authorization、Origin、Referer、`X-Forwarded-*` 一律不转发。
- 响应头白名单；不回传 `Set-Cookie`、`X-Lemuni-CSRF`。
- 所有响应都按隔离预览处理：`Content-Type` 经 `web.SafeInlineType`（HTML / XML / JS 当纯文本），加 `CSP: sandbox`。服务器即使被攻破也不能借本机界面的源执行脚本。
- 服务器的 3xx 不交给浏览器；服务器的 `unauthorized` / `totp_required` / `totp_setup_required` / `setup_required` 改写成 424 `auth_expired`（本机界面不会误以为自己的会话失效而跳回登录页）。
- SSE（`/events`）逐条刷新。

## 8. 已知限制

- 「管理服务器」里遇到服务器要求重新验证（`reauth_required`）时，界面需要把重新验证请求也发到 `/remotes/{id}/proxy/auth/reauth`（设备令牌支持重新验证）。
- 设备令牌空闲 30 天失效（服务器规则），之后需要重新登录。
- 本机的存储列表缓存 10 秒：服务器上刚撤销的授权在这段时间内本机仍会尝试访问（服务器会拒绝）。
