//! LemuniDrive · Linux 图形客户端（Rust + GTK 4，docs/desktop.md）。
//!
//! 界面只经本机控制通道（`<数据目录>/daemon.sock` 上的 HTTP/1.1）调用守护进程 `lemuni-drive-core`，
//! 与 Web、命令行、MCP 用同一套接口；权限、驱动、传输、挂载都在守护进程里。代码结构：
//!   lemuni-kit（kit/）通道客户端、事件流、驱动表单、文案等纯逻辑；
//!   state 全局状态与异步调用；ui 控件与对话框；window 主窗口；pages 各功能页；
//!   boot 启动与握手；tray 托盘；transfers 界面里的上传下载；login 扫码与内嵌登录页；shareopen 打开分享链接；selftest 离屏自测。
//!
//! 用法：
//!   LemuniDrive                         打开主窗口（已运行时激活已有窗口）
//!   LemuniDrive --hidden                只启动托盘（开机自启用）
//!   LemuniDrive --selftest <输出目录>    离屏把各页面渲染成 PNG 并写 report.json（§11）
//!   LemuniDrive --lang zh-CN|en         这次启动用的界面语言
//!   LemuniDrive --version

#![allow(clippy::type_complexity, clippy::too_many_arguments, clippy::new_ret_no_self, clippy::result_large_err)]

mod app;
mod boot;
mod clip;
mod login;
mod pages;
mod player;
mod preview;
mod publink;
mod selftest;
mod settings_window;
mod shareopen;
mod state;
mod theme;
mod transfers;
mod tray;
mod ui;
mod window;

use std::path::PathBuf;

#[derive(Default)]
pub struct Options {
    pub selftest: Option<PathBuf>,
    pub hidden: bool,
    pub lang: Option<String>,
}

fn main() -> gtk::glib::ExitCode {
    let mut opts = Options::default();
    let mut args = std::env::args().skip(1);
    while let Some(a) = args.next() {
        match a.as_str() {
            "--version" | "-v" => {
                println!("LemuniDrive {} (linux)", lemuni_kit::VERSION);
                return gtk::glib::ExitCode::SUCCESS;
            }
            "--selftest" => match args.next() {
                Some(d) => opts.selftest = Some(PathBuf::from(d)),
                None => {
                    eprintln!("--selftest <输出目录>");
                    return gtk::glib::ExitCode::FAILURE;
                }
            },
            s if s.starts_with("--selftest=") => opts.selftest = Some(PathBuf::from(&s["--selftest=".len()..])),
            "--hidden" => opts.hidden = true,
            "--lang" => opts.lang = args.next(),
            s if s.starts_with("--lang=") => opts.lang = Some(s["--lang=".len()..].to_string()),
            _ => {}
        }
    }
    app::run(opts)
}
