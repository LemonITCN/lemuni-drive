//! 应用生命周期：单实例（GApplication 唯一实例，§3）、启动握手、关窗行为（§8）、「管理服务器」模式切换、
//! 退出与「退出并停止后台服务」。

use std::rc::Rc;

use gtk::prelude::*;
use gtk::{gio, glib};
use lemuni_kit::{daemon, prefs, strings, tr, tr_args, JsonExt};
use serde_json::{json, Value};

use crate::boot::{self, BootResult};
use crate::state::{self, api};
use crate::ui;
use crate::window::{self, MainWindow};
use crate::Options;

pub const APP_ID: &str = "cn.lemonit.LemuniDrive";

pub fn run(opts: Options) -> glib::ExitCode {
    if let Some(out) = &opts.selftest {
        // 自测不碰真实的界面偏好
        std::env::set_var("LEMUNI_UI_PREFS", out.join("ui-prefs.json"));
    }
    let pref = opts.lang.clone().unwrap_or_else(|| prefs::get_str("lang", "system"));
    strings::set_lang(strings::resolve(&pref));
    let selftest = opts.selftest.clone();
    let flags = if selftest.is_some() { gio::ApplicationFlags::NON_UNIQUE } else { gio::ApplicationFlags::empty() };
    let app = gtk::Application::builder().application_id(APP_ID).flags(flags).build();
    let hidden = std::cell::Cell::new(opts.hidden);
    app.connect_activate(move |app| {
        if let Some(w) = window::main() {
            // 已在运行：激活已有窗口
            w.window.set_visible(true);
            w.window.present();
            return;
        }
        crate::theme::init();
        if let Some(out) = selftest.clone() {
            crate::selftest::start(app, out);
            return;
        }
        crate::preview::purge_old();
        state::init(daemon::data_dir(), false);
        let w = MainWindow::new(app);
        install_close(&w);
        if !hidden.replace(false) {
            w.window.present();
        } else {
            // 只启动托盘：桌面不支持托盘时还是打开窗口
            let w2 = w.clone();
            glib::timeout_add_local_once(std::time::Duration::from_secs(3), move || {
                if !crate::tray::available() {
                    w2.window.present();
                }
            });
        }
        let w2 = w.clone();
        ui::spawn(async move {
            let r = boot::connect(true).await;
            after_boot(&w2, r);
        });
    });
    app.run_with_args(&["LemuniDrive"])
}

/// 握手结束：进入主界面或整窗说明。
pub fn after_boot(w: &Rc<MainWindow>, r: BootResult) {
    match r {
        BootResult::Ready => {
            state::with_mut(|s| s.connected = true);
            state::start_events();
            let w = w.clone();
            ui::spawn(async move {
                // 先取到存储列表再进主界面：标签页要按它恢复上次的位置
                state::refresh_root().await;
                w.enter_main();
                state::refresh_summary().await;
                state::refresh_update().await;
                // 第一次调用 /fp/roots 让守护进程开始后台比对（Linux 没有系统级占位，这里不调用）
            });
            if !state::selftest() {
                crate::tray::init();
            }
        }
        BootResult::Blocked { kind, message, detail } => w.show_blocked(&kind, &message, &detail),
    }
}

/// 关窗行为（§8）：最小化到系统托盘（桌面支持托盘时的默认）或退出界面；守护进程都继续运行。
fn install_close(w: &Rc<MainWindow>) {
    w.window.connect_close_request(|win| {
        let action = close_action();
        if action == "tray" && crate::tray::available() {
            win.set_visible(false);
            return glib::Propagation::Stop;
        }
        // 第一次选择退出时用一次性提示说明后台服务仍在运行
        if !prefs::get_bool("quit_notice_shown", false) {
            prefs::set("quit_notice_shown", json!(true));
            let app = win.application();
            let win = win.clone();
            ui::spawn(async move {
                ui::alert(&tr("close.quit_notice_title"), &tr("close.quit_notice")).await;
                quit_ui(app.as_ref());
                win.destroy();
            });
            return glib::Propagation::Stop;
        }
        quit_ui(win.application().as_ref());
        glib::Propagation::Proceed
    });
}

pub fn close_action() -> String {
    let def = if crate::tray::available() { "tray" } else { "quit" };
    let v = prefs::get_str("close_action", def);
    if v == "tray" && !crate::tray::available() {
        "quit".into()
    } else {
        v
    }
}

/// 只结束界面进程（守护进程继续运行）。
pub fn quit_ui(app: Option<&gtk::Application>) {
    crate::tray::shutdown();
    state::stop_events();
    if let Some(a) = app {
        a.quit();
    } else if let Some(a) = gio::Application::default() {
        a.quit();
    }
}

/// 退出界面并停止后台服务：有进行中的传输、未上传完的缓存文件、Web 端开着时先列出并确认（§8）。
pub fn quit_and_stop() {
    ui::spawn(async {
        let _ = state::refresh_running().await;
        let _ = state::refresh_mounts().await;
        let _ = state::refresh_server().await;
        let (running, pending, server_on) = state::with(|s| {
            (s.running.len(), s.mounts.iter().map(|m| m.i("pending_uploads")).sum::<i64>(), s.server.b("running"))
        });
        let mut lines = vec![tr("quit.stop_message")];
        if running > 0 {
            lines.push(tr_args("quit.pending_tasks", &[("n", running.to_string())]));
        }
        if pending > 0 {
            lines.push(tr_args("quit.pending_uploads", &[("n", pending.to_string())]));
        }
        if server_on {
            lines.push(tr("quit.server_on"));
        }
        if !ui::confirm(&tr("quit.stop_title"), &lines.join("\n"), &tr("menu.quit_stop"), running > 0 || pending > 0).await {
            return;
        }
        let _ = api::lpost("/daemon/stop", json!({})).await;
        let app = window::main().and_then(|w| w.window.application());
        quit_ui(app.as_ref());
    });
}

/// 进入「管理服务器」模式（spec §11）。
pub fn start_managing(remote: Value) {
    state::manage(Some(remote));
    ui::spawn(async {
        if let Ok(i) = api::get("/info", vec![]).await {
            state::with_mut(|s| s.info = i);
        }
        state::with_mut(|s| s.drivers.clear());
        state::refresh_summary().await;
        if let Some(w) = window::main() {
            w.refresh_sidebar();
            w.refresh_banners();
            w.reset_files();
            w.show("files", None);
        }
        crate::settings_window::reset();
    });
}

pub fn stop_managing() {
    state::manage(None);
    ui::spawn(async {
        if let Ok(i) = api::lget("/info", vec![]).await {
            state::with_mut(|s| s.info = i);
        }
        state::with_mut(|s| s.drivers.clear());
        state::refresh_summary().await;
        if let Some(w) = window::main() {
            w.refresh_sidebar();
            w.refresh_banners();
            w.reset_files();
            w.show("files", None);
        }
        crate::settings_window::reset();
    });
}

/// 横条「启动后台服务」。
pub fn start_daemon_from_banner() {
    ui::spawn(async {
        let r = boot::start_and_connect().await;
        if let Some(w) = window::main() {
            after_boot(&w, r);
        }
    });
}

/// 「立即重启」/ 关于页「重新启动后台服务」。
pub fn restart_daemon_ui() {
    if let Some(w) = window::main() {
        w.show_loading();
    }
    ui::spawn(async {
        let r = boot::restart_daemon().await;
        if let Some(w) = window::main() {
            after_boot(&w, r);
        }
    });
}

/// 打开主窗口并切到某页（托盘菜单用）；管理类页面打开设置窗口的对应分类。
pub fn show_page(id: &str, path: Option<String>) {
    if crate::settings_window::is_settings_id(id) {
        crate::settings_window::open(Some(id));
        return;
    }
    if let Some(w) = window::main() {
        w.window.set_visible(true);
        w.window.present();
        w.show(id, path);
    }
}

// ---------- 登录时打开（~/.config/autostart） ----------

fn autostart_file() -> std::path::PathBuf {
    let base = std::env::var("XDG_CONFIG_HOME").ok().filter(|x| x.starts_with('/')).map(std::path::PathBuf::from).unwrap_or_else(|| daemon::home().join(".config"));
    base.join("autostart").join(format!("{APP_ID}.desktop"))
}

pub fn autostart_enabled() -> bool {
    autostart_file().exists()
}

/// 只负责界面（§8）；守护进程开机自启用 `lemuni-drive service install`。
pub fn set_autostart(on: bool) -> std::io::Result<()> {
    let f = autostart_file();
    if !on {
        return match std::fs::remove_file(&f) {
            Err(e) if e.kind() != std::io::ErrorKind::NotFound => Err(e),
            _ => Ok(()),
        };
    }
    // AppImage 里运行时用 AppImage 文件本身，否则用当前程序
    let exe = std::env::var("APPIMAGE").ok().filter(|s| !s.is_empty()).map(std::path::PathBuf::from).or_else(|| std::env::current_exe().ok()).unwrap_or_default();
    if let Some(d) = f.parent() {
        std::fs::create_dir_all(d)?;
    }
    let quoted = format!("\"{}\"", exe.display().to_string().replace('\\', "\\\\").replace('"', "\\\""));
    std::fs::write(&f, format!("[Desktop Entry]\nType=Application\nName=LemuniDrive\nExec={quoted} --hidden\nIcon={APP_ID}\nX-GNOME-Autostart-enabled=true\nNoDisplay=false\n"))
}
