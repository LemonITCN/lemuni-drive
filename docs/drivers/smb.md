# smb — SMB 共享

实现：`lemuni-drive-core/internal/drivers/smb`，基于 `github.com/cloudsoda/go-smb2`（BSD-2-Clause，SMB 2/3、NTLM 认证）；连接管理改造自 Lemi（MIT，同作者）`lemi-service/internal/backup/target/smb.go`。

## 配置

| 键 | 类型 | 说明 |
|---|---|---|
| `host` | text，必填，Endpoint | NAS / Windows 电脑的 IP 或主机名，不带 `\\` 与共享名。 |
| `port` | number，Endpoint | 默认 445。 |
| `share` | text，必填，Endpoint | 共享名（`\\nas\public` 里的 `public`），首尾的 `\` `/` 会去掉。 |
| `username` | text | 默认 `guest`（来宾访问，密码留空）。 |
| `password` | password，Secret | |
| `domain` | text，高级 | 加入 Windows 域时填，工作组留空。 |
| `root` | text | 共享里的子目录，留空为共享根目录；不存在时第一次写入会创建。 |

## 连接

- 只经 `Deps.Dial` 拿 TCP 连接，30 秒内完成握手与挂载；SMB 3 服务器要求加密时由 go-smb2 协商加密。
- 一个存储共用一条会话（go-smb2 支持同一会话上并发请求）；连接断开后下次操作自动重连，幂等操作重连后再试一次，`Put` 不重试（由引擎重试）。
- 登录失败（`STATUS_LOGON_FAILURE` 等）→ `ErrAuthExpired`；账号停用 / 锁定 / 密码过期 → `ErrAuthExpired` 并说明；共享不存在 → `ErrInvalidConfig`；没有共享权限 → `ErrPermission`。错误里不含密码。
- 其他 NTSTATUS：磁盘满 / 配额 → `ErrQuotaExceeded`，目录非空 → `ErrNotEmpty`，非法文件名 → `ErrInvalidPath`，共享冲突（文件被占用）→ `ErrConflict`。

## 读写

- 写入：同目录 `.lemuni-part-<随机>`（`O_EXCL` 创建）→ 核对服务器上的大小 → 设置修改时间 → 改名（go-smb2 的改名带 `ReplaceIfExists`；个别服务器不支持替换时先删再改名）。失败、取消、长度不符时关闭并删除临时文件（关不掉句柄时断开连接让服务器释放，再重连删除）。
- 读取：打开后 `Seek` 到起点，按区间长度截断并核对字节数。
- 列目录一次取回全部，本地按名字分页（游标是上一页最后一个名字）；符号链接等重解析点、临时文件不列出。
- Remove：目录递归（`RemoveAll`）。

## 特性

`CaseInsensitive`、`ForbiddenChars = \/:*?"<>|`、`NoTrailingDotSpace`（Windows 与默认配置的 Samba 不区分大小写、不接受 Windows 保留字符，结尾的点与空格会被去掉）、`DirMtime`、名称 255 字节。

## 可选接口

| 接口 | 实现 |
|---|---|
| Mover | 改名；目标存在且覆盖时先把旧目标挪到旁边，成功后删除，失败还原。 |
| Copier | 文件走服务端复制（`FSCTL_SRV_COPYCHUNK`，go-smb2 在同一共享内自动使用，服务器不支持时退回经本机读写）；目录逐个复制；都先写临时名再改名。 |
| Quotaer | `FileFsFullSizeInformation`（调用者可用的空间）。 |
| Tester | 查询根目录。 |

未实现：Hasher、Linker、Searcher、Trasher（SMB 没有标准回收站接口；NAS 的「回收站」是服务器配置，驱动删除走 SMB 删除）、Sharer。

## 测试

- `smb_test.go`：本机没有 SMB 服务器，单元测试覆盖配置解析与路径映射、错误归类、连接被拒。
- `TestReal`：设置 `LEMUNI_TEST_SMB_ADDR` / `SHARE` / `USER` / `PASSWORD` 时对真实服务器跑 `vfstest.Run`，再测容量、断线重连、目录复制、共享不存在、密码错误。CI 的 `protocols` 任务用 Samba 服务容器（`dperson/samba`）跑；手测 `scripts/manual/smb.sh`（Windows、群晖、威联通）。
