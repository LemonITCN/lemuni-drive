# sftp — SFTP

实现：`lemuni-drive-core/internal/drivers/sftp`，基于 `github.com/pkg/sftp`（BSD-2）与 `golang.org/x/crypto/ssh`（BSD-3）。

## 配置

| 键 | 类型 | 说明 |
|---|---|---|
| `host` | text，必填，Endpoint | 域名或 IP（IPv6 可带方括号）。 |
| `port` | number，Endpoint | 默认 22。 |
| `username` | text，必填 | |
| `password` | password，Secret | 同时用于 password 与 keyboard-interactive 认证。 |
| `private_key` | textarea，Secret | OpenSSH / PEM 私钥全文。`Open` 时就解析，格式错、缺私钥密码、私钥密码错都返回 `ErrInvalidConfig`。 |
| `passphrase` | password，Secret | 私钥密码。 |
| `root` | text | 服务器上的根目录；留空为登录目录，相对路径按登录目录解析。 |
| `host_key_fingerprint` | text | `SHA256:<base64>`。留空时首次连接自动记录。也接受不带 `SHA256:` 前缀、带 `=` 填充的写法。 |
| `connections` | number，高级 | SSH 连接数 1-8，默认 2。 |
| `server_hash` | bool，高级 | 允许通过 SSH exec 在服务器上算哈希，默认开。 |

密码与私钥至少填一项；都填时先试私钥。

## 主机指纹（防中间人）

- 首次连接（配置里没有指纹）：握手时记下服务器公钥的 SHA256 指纹，**先调用 `Deps.SaveConfig({"host_key_fingerprint": 指纹})`，成功后才继续使用这条连接**；保存失败则关闭连接并返回 `ErrUnavailable`。
- 之后每次连接都在握手阶段（发送密码之前）比对指纹，不一致直接断开，返回 `ErrPermission`，说明里给出已保存与实际的指纹，并提示「可能是服务器重装或换了密钥，也可能是中间人攻击，核实后清空主机指纹再连接」。指纹不是机密，可以出现在错误里。
- 首次信任本身无法防御首次连接时的中间人：对安全要求高的场景，请在添加时先填好指纹（服务器上 `ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub`）。
- 修改主机 / 端口（Endpoint 字段）时，如果换了服务器，需要同时清空指纹，否则会因指纹不一致被拒绝。

## 连接

- TCP 只通过 `Deps.Dial`（为空时 `Open` 返回 `ErrInvalidConfig`）。握手超时 30 秒（受 ctx 截止时间约束，ctx 取消会立即中断握手）。
- 连接池：`connections` 条 SSH 连接轮流使用，每条连接上一个 SFTP 会话（内部本身支持并发请求，开启并发读写）。
- 断线重连：每 30 秒发 `keepalive@openssh.com`，15 秒无响应或连接结束即标记失效；下次使用时自动重连。只读与幂等操作遇到断线会重连后再试一次；`Put` 不重试（源数据已经读过），由引擎重试。
- 认证失败归类为 `ErrAuthExpired`（「用户名、密码或私钥不正确」），说明里不含任何凭据。

## 写入

- 写同目录 `.lemuni-part-<随机>`（`O_EXCL` 创建），写完关闭后改名：
  - 不覆盖：`SSH_FXP_RENAME`，OpenSSH 用 link + unlink 实现，目标存在时原子失败 → `ErrExist`；
  - 覆盖：服务器支持 `posix-rename@openssh.com` 时原子替换；不支持时先把旧文件挪到旁边、改名成功后再删除，失败还原。
- 失败、取消、长度不符时删除临时文件（当前连接已断时换一条连接再删）。临时名在 `List` 里隐藏。
- 大小未知（`Size < 0`）直接流式写入，`Features.NeedSize` 为 false。
- `PutOptions.ModTime` 通过 `setstat` 设置。

## 可选接口

| 接口 | 实现 |
|---|---|
| Mover | 服务端改名；规则同上（不覆盖原子失败、覆盖优先 posix-rename、目录覆盖先挪开旧目标）。只改大小写的改名直接执行。 |
| Hasher | 通过 SSH exec 执行 `sha256sum` / `sha1sum` / `md5sum`，找不到时试 `shasum -a 256` / `shasum -a 1` / `md5 -q`（BSD / macOS）。路径用 POSIX 单引号转义（路径不含 NUL 与控制字符）。服务器不允许 exec（只开放 SFTP 的账号）时返回 `ErrNotSupported` 并在本实例内不再尝试；命令不存在、输出不是对应长度的十六进制也返回 `ErrNotSupported`，引擎退回下载计算。输出最多读 4 KiB。`server_hash=false` 时直接 `ErrNotSupported`。 |
| Quotaer | `statvfs@openssh.com` 扩展；不支持时 `ErrNotSupported`。 |
| Tester | 连接并 stat 根目录。 |

未实现：
- Copier：SFTP v3 没有服务端复制（`copy-data` 扩展 pkg/sftp 不支持），用 exec `cp` 依赖服务器 shell 环境且不可移植，因此交给引擎的通用实现（读后写）。
- Linker、Searcher、Trasher、Sharer、MultipartPutter、ChangeWatcher。

## 其他行为

- 根目录之外：驱动把规范路径拼在根目录之后，不会产生 `..`；服务器上的符号链接按服务器语义跟随（SFTP 账号本身就能访问这些位置，不额外限制）。
- `List` 一次读取整个目录，本地按名字排序分页，游标是上一页最后一个名字；失效的符号链接与特殊文件不列出；名字里有反斜杠、控制字符的条目跳过。
- v3 服务器用 `SSH_FX_FAILURE` 表示大多数失败，驱动无法进一步区分，这类错误不归入具体类别（引擎按 internal 处理），说明为「SFTP 服务器拒绝了此操作」。

## 测试

`go test ./internal/drivers/sftp/`：用 `x/crypto/ssh` 服务端 + `pkg/sftp` 的 `sftp.NewServer` 起进程内 SFTP 服务（服务一个临时目录）跑 `vfstest.Run`；另有主机指纹首次记录 / 固定后通过 / 不一致拒绝且不覆盖已保存指纹 / 保存失败不使用连接、错误密码归类且不泄漏、带密码私钥、服务器掐断连接后自动重连、相对根目录、服务端哈希（测试服务端用 Go 模拟 sha256sum，含单引号文件名）、禁止 exec 的服务器、上传中断不留文件的用例。
