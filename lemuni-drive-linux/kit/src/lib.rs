//! LemuniDrive Linux 客户端的纯逻辑部分（docs/desktop.md）：不依赖 GTK，在任何系统上都能编译与单元测试。
//!
//! - `http`：本机控制通道客户端（`daemon.sock` 上的 HTTP/1.1，§4.1），流式上传下载、断点续传；
//! - `sse`：事件流 `/api/v1/events` 的解析与断线重连（§3「断线」）；
//! - `daemon`：数据目录、内核位置、拉起守护进程、`daemon.lock`、握手（§3、§4.2、§4.3）；
//! - `form`：驱动表单的显示条件、初始值、校验与提交内容（与 Web 的 lib/driverForm.ts 同一套规则）；
//! - `snippets`：AI 客户端的 MCP 接入片段（与内核 cliclient/snippets.go 逐字一致）；
//! - `webview`：内嵌官方登录页的成功判定与 Cookie 收集（docs/drivers.md §3.2），主程序与登录页辅助程序共用；
//! - `design`：全端统一的设计令牌与由它生成的 GTK 样式表（docs/design.md）；
//! - `browse`：文件浏览的纯逻辑（文件类型、显示名、每个目录的视图、标签页会话、剪贴板格式）；
//! - `play`：在线播放的清晰度列表、默认选流与播放地址（spec §15.6）；
//! - `publink`：访问链接与「我的分享」的有效期档位与校验、驱动链接能力、分享名称与复制文案（spec §8.5）；
//! - `sharelink`：「打开分享链接」的提取码识别、默认转存位置、分享目录树与勾选；
//! - `strings` / `fmt` / `paths` / `prefs` / `qr` / `json`：文案、格式化、统一路径、界面偏好、二维码、JSON 取值。

pub mod browse;
pub mod daemon;
pub mod design;
pub mod fmt;
pub mod form;
pub mod http;
pub mod json;
pub mod paths;
pub mod play;
pub mod prefs;
pub mod publink;
pub mod qr;
pub mod sharelink;
pub mod snippets;
pub mod sse;
pub mod strings;
mod strings_linux;
mod strings_table;
pub mod webview;

pub use json::JsonExt;
pub use strings::{bi, tr, tr_args};

/// 界面版本：构建时由环境变量 LEMUNI_VERSION 写入（与内核同一个版本号），开发时为 0.0.0-dev。
pub const VERSION: &str = match option_env!("LEMUNI_VERSION") {
    Some(v) => v,
    None => "0.0.0-dev",
};
