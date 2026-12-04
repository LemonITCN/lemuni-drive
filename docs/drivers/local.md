# local — 本机目录

把守护进程所在机器上的一个目录作为存储。实现：`lemuni-drive-core/internal/drivers/local`。

## 配置

| 键 | 类型 | 说明 |
|---|---|---|
| `root` | path，必填 | 本机绝对路径。修改它需要重新确认（Endpoint 字段）。 |
| `watch_interval` | number，高级 | 变更检查间隔（秒），默认 10，0 关闭，最小 2。 |

## 安全

- `DriverInfo.AdminOnly`：只有管理员 / 本机所有者可以添加；`Open` 里再检查一次 `Deps.AdminOwned`，不满足返回 `ErrPermission`。
- `Deps.AllowedLocalRoots` 非空时，根目录必须位于其中某一项之下。检查两次：`Open` 时按字面路径检查；第一次访问时对根目录做 `filepath.EvalSymlinks` 得到真实路径再检查（防止「白名单内的符号链接指向白名单外」）。前缀比较按路径段（`/data` 不会放行 `/data2`），Windows 不区分大小写。
- 所有文件操作都经过 Go 的 `os.Root`（Go 1.24+）：经由符号链接或 `..` 指向根目录之外的访问在打开时就被拒绝，归类为 `ErrPermission`。根目录内部互相指向的符号链接正常可用。
- `List` 不列出指向根目录之外或已失效的符号链接，也不列出设备、管道、套接字等特殊文件；`Remove` 对符号链接只删除链接本身。
- 错误说明里不含本机绝对路径（底层错误只放在 `vfs.Error.Err` 里供日志排查）。

## 写入

- `Put`：先在目标目录写 `.lemuni-part-<随机>` 临时文件，`fsync` 后改名为正式名。失败、取消、长度不符时删除临时文件，正式路径上不会出现半个文件。
- 不覆盖（`Overwrite=false`）时用硬链接把临时文件挂到正式名：目标已存在则原子地失败；文件系统不支持硬链接（FAT、部分网络盘）时退化为「先检查再改名」。
- 覆盖时用 `rename` 原子替换。
- 临时名前缀 `.lemuni-part-` 的条目在 `List` 里隐藏，变更检查也忽略它们。

## Windows

- `Features.CaseInsensitive = true`，`ForbiddenChars = <>:"|?*`。
- 额外拒绝（`ErrInvalidPath`）：以点或空格结尾的名字（Win32 会悄悄去掉，写到另一个文件）、设备保留名（`CON`、`PRN`、`AUX`、`NUL`、`COM1-9`、`LPT1-9`，含带扩展名的形式）、冒号（会被解释成 NTFS 备用数据流）。
- 已知：`vfstest` 的特殊文件名用例里有 `trailing.dot.`，在 Windows 上会因上述规则失败；这是有意为之，CI 的 Windows 任务需要跳过该名字（需要在 vfstest 增加按平台跳过的选项，见遗留问题）。
- 只改大小写的改名（`a.txt` → `A.txt`）：识别为同一个文件后直接改名，不会误报「已存在」。macOS 也按不区分大小写处理。

## 可选接口

| 接口 | 实现 |
|---|---|
| Mover | 同一根目录内 `rename`；目标存在且允许覆盖时，文件直接原子替换，目录先把旧目标挪到旁边、改名成功后再删除，失败还原。跨文件系统（根目录里挂了别的盘）返回 `ErrNotSupported`，由引擎复制兜底。 |
| Copier | 文件流式复制（保留修改时间）；目录先完整复制到同级临时目录再改名。目录里指向文件的符号链接复制其内容，指向目录的符号链接跳过（防止循环）。 |
| Hasher | md5 / sha1 / sha256，本机读取计算。 |
| Quotaer | Linux / macOS / FreeBSD 用 `statfs`；Windows 用 `GetDiskFreeSpaceEx`（已考虑用户磁盘配额）；其他平台 `ErrNotSupported`。 |
| ChangeWatcher | 轮询：每隔 `watch_interval` 秒扫描目录树，比较每个目录直接子项的（名字、大小、修改时间、类型）签名，有变化的目录推送一条 `Change`。单次最多扫描 10 万个条目，超过部分不检查。没有引入 fsnotify 依赖，三端行为一致。 |
| Tester | 打开根目录并读一项。 |

未实现：Linker、Searcher、Trasher、Sharer、MultipartPutter、URLFetcher（引擎通用实现兜底）。

## 测试

`go test ./internal/drivers/local/`：`vfstest.Run`（`t.TempDir()`）全部通过；另有符号链接逃逸（绝对 / 相对 / 目录链接、经链接写入、删除链接不跟随）、白名单（前缀同名、符号链接根目录）、目录覆盖移动、大小写改名、目录复制、修改时间、临时文件隐藏、容量、变更推送的用例。
