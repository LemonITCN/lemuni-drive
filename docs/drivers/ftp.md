# ftp — FTP / FTPS

实现：`lemuni-drive-core/internal/drivers/ftp`，基于 `github.com/jlaffaye/ftp`（ISC 许可）；连接池、TLS、临时文件清理改造自 Lemi（MIT，同作者）`lemi-service/internal/backup/target/ftp.go`。协议依据 RFC 959 / 2228（AUTH TLS）/ 2428（EPSV）/ 3659（MLST、SIZE、MDTM、REST STREAM）/ draft-somers-ftp-mfxx（MFMT）。

## 配置

| 键 | 类型 | 说明 |
|---|---|---|
| `host` | text，必填，Endpoint | 域名或 IP，不带 `ftp://` 与路径。 |
| `port` | number，Endpoint | 留空：普通与显式加密 21，隐式加密 990。 |
| `tls` | select，Endpoint | `explicit`（默认，AUTH TLS / FTPES）、`implicit`（FTPS，990）、`none`（明文，界面提示密码与数据明文传输）。 |
| `username` | text | 默认 `anonymous`。 |
| `password` | password，Secret | |
| `root` | text | 服务器上的根目录；留空为登录目录，相对路径按登录目录解析。不存在时第一次写入会创建。 |
| `insecure_skip_verify` | bool，高级，Endpoint | 不校验证书（自签名证书时用）。默认校验，自签名证书报 `ErrPermission` 并提示这个开关。 |
| `connections` | number，高级 | 同时打开的连接数上限 1-16，默认 4。 |

## 连接

- 控制连接与数据连接都经 `Deps.Dial`（出站防护）。被动模式：EPSV，不支持时 PASV；PASV 回复里的地址不信任，一律连控制连接的地址。
- TLS：最低 TLS 1.2；显式加密由库发 `AUTH TLS` 升级控制连接，数据连接（`PROT P`）由驱动包 TLS；控制与数据连接共用 TLS 会话缓存，兼容要求会话复用的服务器（vsftpd `require_ssl_reuse`）。
- 连接池：FTP 控制连接同一时间只能做一件事，每个操作独占一条连接，空闲连接放回池里；空闲超过 30 秒的连接复用前先 `NOOP`。总连接数（含正在读取的）不超过 `connections`，用满时等待（受 ctx 约束）。
- ctx 取消时直接关闭连接中断阻塞的读写；断线（网络错误、421）时作废连接，幂等操作换一条连接重试一次。
- 错误归类：530 → `ErrAuthExpired`，421 → `ErrUnavailable`，452 / 552 → `ErrQuotaExceeded`，550 / 553 → `ErrPermission`（不存在由驱动先查询判断，归 `ErrNotExist`），命令不支持 → `ErrNotSupported`。错误里不含密码。

## 读写

- 查询：服务器声明 MLST 时用 `MLST`，否则（或回复不标准时）用 `CWD` 判断目录、`SIZE` / `MDTM` 取文件信息。
- 列目录：先 `CWD` 再不带参数 `MLSD` / `LIST`（LIST 的参数在很多服务器上会被当成 ls 选项，带空格的路径不可靠）。一次取回整个目录，本地按名字排序分页，游标是上一页最后一个名字；符号链接、临时文件、名字不合法的条目不列出。
- 读取：`REST` + `RETR` 区间读取，读取期间独占连接；没读完就关闭时服务器会回 426，这条连接直接作废。
- 写入：`STOR` 到同目录 `.lemuni-part-<随机>` → 服务器支持 `SIZE` 时核对大小 → `MFMT` 设置修改时间（支持时）→ `RNFR` / `RNTO` 改名；服务器改名不覆盖已存在的文件（IIS）时先删再改名。数据源出错、长度不符、取消时删除临时文件（连接已断时换连接删除，Windows 服务器文件被占用时退避重试几次）。大小未知可以直接写。
- Mkdir：逐级 `MKD`；Remove：目录递归（`DELE` 文件、`RMD` 目录，删除前先离开该目录）。

## 可选接口

| 接口 | 实现 |
|---|---|
| Mover | `RNFR` / `RNTO`；覆盖时先把旧目标挪到旁边，成功后删除，失败还原。 |
| Tester | 进入根目录。 |

未实现：Copier（FTP 没有服务端复制）、Quotaer（没有标准命令）、Hasher（`HASH` / `XCRC` 等扩展各家不一，交给引擎下载计算）、Linker、Searcher、Trasher、Sharer。

## 测试

- `internal/drivers/ftp/ftp_test.go`：进程内最小 FTP 服务器（改造自 Lemi 的测试服务器，文件放在 `memfs` 里，各平台行为一致），分别以 MLSD 模式与 LIST 模式（改名不覆盖、绝对根目录）跑 `vfstest.Run`；另有显式 / 隐式 TLS（含默认拒绝自签名证书）、错误密码、根目录不存在、连接数上限与读取占用连接、上传中途取消后清理临时文件、配置校验。
- `real_test.go`（`TestReal`）：对真实服务器跑一致性测试，CI 的 `protocols` 任务用 vsftpd 服务容器（`delfer/alpine-ftp-server`，明文，不支持 MLST）跑；手测 `scripts/manual/ftp.sh`。
