# LemuniDrive

一个客户端，连接一切存储：百度网盘、阿里云盘、腾讯云 COS、阿里云 OSS、任何 S3 兼容存储、WebDAV、SFTP、本机目录……

- **统一管理**：所有存储在同一棵目录树里浏览、搜索、跨存储复制移动、断点续传。
- **挂载到本机**：把任意存储挂成本机磁盘；Windows / macOS 支持像 OneDrive 一样「释放空间、保留占位文件」。
- **开放给 AI**：完整的 MCP，按令牌精确授权（哪些存储、哪些目录、读 / 写 / 删 / 管理），所有操作留审计。
- **自己的服务器**：任何一端都能打开「对外服务」，提供 Web 界面、远程管理与远程 MCP；账号强制两步验证。
- **全平台**：macOS、Windows、Linux（图形版 / 无头版）、Android、iOS、HarmonyOS。

设计文档：[docs/spec.md](docs/spec.md)，存储驱动契约：[docs/drivers.md](docs/drivers.md)。

许可证：MIT。
