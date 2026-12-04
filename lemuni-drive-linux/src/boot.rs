//! 启动与握手（docs/desktop.md §3、§4.3）：连得上就握手；连不上就用安装包里的内核 `daemon --detach` 拉起，
//! 拉起后重新连接并握手（界面自己只重试一次，避免与开机自启服务抢锁）；握手结果决定进入主界面、
//! 横条提示还是整窗说明。守护进程不是界面的子进程，界面退出时不停止它。

use std::time::Duration;

use gtk::prelude::*;
use lemuni_kit::daemon::{self, Hello};
use lemuni_kit::{tr, tr_args, VERSION};

use crate::state::{self, api};
use crate::ui;

pub enum BootResult {
    Ready,
    /// 整窗说明（不进入主界面）：种类、原因、详情。
    Blocked { kind: String, message: String, detail: String },
}

fn blocked(kind: &str, message: String, detail: String) -> BootResult {
    BootResult::Blocked { kind: kind.into(), message, detail }
}

pub async fn connect(allow_start: bool) -> BootResult {
    let client = state::local();
    let core = state::core();
    let res = api::run(client, move |c| Hello::perform(c, VERSION, core.as_deref())).await;
    match res {
        Ok(h) => accept(h, allow_start).await,
        Err(e) if e.is_channel() => {
            let data = state::data_dir();
            if daemon::lock_held(&data) {
                // daemon.lock 被占而通道连不上：守护进程卡死
                return blocked("unresponsive", tr("boot.unresponsive"), e.text());
            }
            if !allow_start {
                return blocked("stopped", tr("boot.stopped"), e.text());
            }
            Box::pin(start_and_connect()).await
        }
        Err(e) => blocked("failed", tr("boot.failed"), e.text()),
    }
}

pub async fn start_and_connect() -> BootResult {
    let Some(core) = state::core() else {
        return blocked("nocore", tr("boot.nocore"), state::data_dir().display().to_string());
    };
    let data = state::data_dir();
    let r = gtk::gio::spawn_blocking(move || daemon::start(&core, &data, Duration::from_secs(40))).await;
    match r {
        Ok(Ok(())) => {}
        Ok(Err(e)) => return blocked("failed", tr("boot.start_failed"), e.to_string()),
        Err(_) => return blocked("failed", tr("boot.start_failed"), String::new()),
    }
    Box::pin(connect(false)).await
}

async fn accept(h: Hello, allow_restart: bool) -> BootResult {
    let action = h.action();
    let compatible = h.compatible();
    let msg = h.message();
    let version = h.version();
    state::with_mut(|s| s.hello = Some(h));
    match action.as_str() {
        "upgrade_client" => return blocked("upgrade_client", tr("boot.upgrade_client"), msg),
        "upgrade_daemon" => return blocked("upgrade_daemon", tr_args("boot.upgrade_daemon", &[("version", version)]), msg),
        "restart_daemon" => {
            if !compatible {
                // 本安装包的旧内核且协议不兼容：直接重启，不进主界面
                if !allow_restart {
                    return blocked("failed", tr("boot.restart_failed"), msg);
                }
                return Box::pin(restart_daemon()).await;
            }
            state::with_mut(|s| s.needs_restart = true);
        }
        _ => state::with_mut(|s| s.needs_restart = false),
    }
    if let Ok(i) = api::lget("/info", vec![]).await {
        state::with_mut(|s| s.info = i);
    }
    BootResult::Ready
}

/// 重新启动后台服务：/daemon/stop → 等 socket 消失 → 拉起 → 握手。
pub async fn restart_daemon() -> BootResult {
    state::stop_events();
    let _ = api::lpost("/daemon/stop", serde_json::json!({})).await;
    let sock = daemon::socket_path(&state::data_dir());
    let _ = gtk::gio::spawn_blocking(move || daemon::wait_gone(&sock, Duration::from_secs(15))).await;
    start_and_connect().await
}

/// 强制重新启动：结束占着 daemon.lock 的进程后重新拉起（守护进程卡死时）。
pub async fn force_restart() -> BootResult {
    let data = state::data_dir();
    let d2 = data.clone();
    let _ = gtk::gio::spawn_blocking(move || {
        for pid in daemon::lock_holders(&d2) {
            // SAFETY: 只向占着本数据目录锁的进程发信号
            unsafe { libc::kill(pid, libc::SIGTERM) };
        }
        std::thread::sleep(Duration::from_millis(1500));
        for pid in daemon::lock_holders(&d2) {
            unsafe { libc::kill(pid, libc::SIGKILL) };
        }
        std::thread::sleep(Duration::from_millis(300));
        let _ = std::fs::remove_file(daemon::socket_path(&d2));
    })
    .await;
    start_and_connect().await
}

/// 整窗说明（不进入主界面）：标题、原因、处理办法。
pub fn blocked_view(kind: &str, message: &str, detail: &str, on_retry: impl Fn(BootResult) + Clone + 'static) -> gtk::Widget {
    let page = ui::vbox(14);
    page.set_valign(gtk::Align::Center);
    page.set_halign(gtk::Align::Center);
    ui::margin(&page, 40);
    let icon = ui::icon(if kind == "unresponsive" || kind == "failed" { "dialog-warning-symbolic" } else { "system-software-update-symbolic" }, 56);
    icon.add_css_class("dim-label");
    page.append(&icon);
    let t = ui::title(&tr(&format!("boot.title.{kind}")));
    t.set_xalign(0.5);
    page.append(&t);
    let m = ui::wrap(message);
    m.set_justify(gtk::Justification::Center);
    m.set_xalign(0.5);
    page.append(&m);
    if !detail.is_empty() {
        let d = ui::mono(detail);
        d.add_css_class("dim-label");
        d.set_xalign(0.5);
        d.set_justify(gtk::Justification::Center);
        d.set_max_width_chars(80);
        page.append(&d);
    }
    let row = ui::hbox(8);
    row.set_halign(gtk::Align::Center);
    let spinner = gtk::Spinner::new();
    let run = {
        let spinner = spinner.clone();
        let row = row.clone();
        move |fut: std::pin::Pin<Box<dyn std::future::Future<Output = BootResult>>>, cb: Box<dyn Fn(BootResult)>| {
            spinner.start();
            row.set_sensitive(false);
            let spinner = spinner.clone();
            let row = row.clone();
            ui::spawn(async move {
                let r = fut.await;
                spinner.stop();
                row.set_sensitive(true);
                cb(r);
            });
        }
    };
    match kind {
        "unresponsive" => {
            let (r, cb) = (run.clone(), on_retry.clone());
            row.append(&ui::primary(&tr("boot.force_restart"), move || r(Box::pin(force_restart()), Box::new(cb.clone()))));
        }
        "stopped" | "failed" => {
            let (r, cb) = (run.clone(), on_retry.clone());
            row.append(&ui::primary(&tr("banner.start"), move || r(Box::pin(start_and_connect()), Box::new(cb.clone()))));
        }
        "upgrade_daemon" if state::core().is_some() => {
            let (r, cb) = (run.clone(), on_retry.clone());
            row.append(&ui::primary(&tr("boot.use_bundled"), move || r(Box::pin(restart_daemon()), Box::new(cb.clone()))));
        }
        _ => {}
    }
    if kind != "nocore" && kind != "upgrade_client" {
        let (r, cb) = (run.clone(), on_retry.clone());
        row.append(&ui::button(&tr("common.retry"), move || r(Box::pin(connect(false)), Box::new(cb.clone()))));
    }
    row.append(&ui::button(&tr("boot.view_log"), || ui::open_path(&daemon::console_log(&state::data_dir()))));
    row.append(&spinner);
    page.append(&row);
    page.upcast()
}
