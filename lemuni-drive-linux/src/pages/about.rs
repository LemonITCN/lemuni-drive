//! 关于与更新（对照 Web AboutView）：界面版本与守护进程版本、数据目录、日志、客户端整包升级（docs/desktop.md §10）、
//! 重新启动后台服务、退出并停止后台服务。
//!
//! 整包升级的检查、下载与验签都在后台服务里做（/api/v1/client/update*：官网与 GitHub 两边都查、Ed25519 验签、核对 SHA-256），
//! 这里只显示状态、进度与按钮。AppImage「重启并安装」后后台服务启动替换程序、界面立即退出，替换程序换掉 .AppImage 文件并重新打开；
//! deb / rpm 下载校验后给出包管理器命令。

use std::cell::{Cell, RefCell};
use std::rc::Rc;

use gtk::prelude::*;
use lemuni_kit::{daemon, fmt, tr, tr_args, JsonExt, VERSION};
use serde_json::{json, Value};

use super::{Page, PageBase};
use crate::state::{self, api};
use crate::ui::{self, Form};

pub struct AboutPage {
    base: PageBase,
    host: gtk::Box,
    upd: RefCell<Option<gtk::Box>>,
    info: RefCell<Value>,
    busy: Cell<bool>,
    polling: Cell<bool>,
}

impl AboutPage {
    pub fn new() -> Rc<AboutPage> {
        let host = ui::vbox(0);
        let sw = gtk::ScrolledWindow::builder().hscrollbar_policy(gtk::PolicyType::Never).child(&host).vexpand(true).build();
        let page = Rc::new(AboutPage { base: PageBase::new(&sw), host, upd: RefCell::new(None), info: RefCell::new(Value::Null), busy: Cell::new(false), polling: Cell::new(false) });
        let weak = Rc::downgrade(&page);
        state::on_event(move |t, _| {
            let Some(p) = weak.upgrade() else {
                return false;
            };
            if matches!(t, "client.update" | "update.available") {
                p.refresh_update();
            }
            true
        });
        page
    }

    fn render(self: &Rc<Self>, update: Value) {
        while let Some(c) = self.host.first_child() {
            self.host.remove(&c);
        }
        let h = state::with(|s| s.hello.as_ref().map(|h| h.raw.clone()).unwrap_or(Value::Null));
        let v = ui::vbox(16);
        v.set_halign(gtk::Align::Center);
        v.set_size_request(640, -1);
        ui::margins(&v, 28, 28, 28, 28);
        let head = ui::hbox(14);
        head.append(&ui::icon(crate::app::APP_ID, 64));
        let hv = ui::vbox(4);
        hv.set_valign(gtk::Align::Center);
        let t = ui::title("LemuniDrive");
        hv.append(&t);
        hv.append(&ui::secondary(&tr("about.tagline")));
        head.append(&hv);
        v.append(&head);
        v.append(&ui::separator());
        let f = Form::new();
        f.add(&tr("about.client_version"), &ui::mono(&format!("{VERSION} (linux, GTK {}.{}.{})", gtk::major_version(), gtk::minor_version(), gtk::micro_version())));
        let commit = h.s("commit");
        let mut dv = h.s("version");
        if !commit.is_empty() {
            dv.push_str("  ");
            dv.push_str(&commit.chars().take(12).collect::<String>());
        }
        dv.push_str("  · ");
        dv.push_str(&tr_args("about.protocol", &[("n", h.i("protocol").to_string())]));
        f.add(&tr("about.daemon_version"), &ui::mono(&dv));
        let exe = if h.s("executable").is_empty() { state::core().map(|p| p.display().to_string()).unwrap_or_else(|| "—".into()) } else { h.s("executable") };
        f.add(
            &tr("about.daemon"),
            &ui::mono(&format!("{exe}\nPID {} · {}/{} · {}", h.i("pid"), h.s("os"), h.s("arch"), tr_args("about.started", &[("t", fmt::date(&h.s("started_at")))]))),
        );
        f.add(&tr("about.daemon_kind"), &ui::label(&if h.b("bundled_core") { tr("about.bundled") } else { tr("about.external") }));
        let webview = match crate::login::helper() {
            Some(p) => p.file_name().map(|n| n.to_string_lossy().to_string()).unwrap_or_default(),
            None => tr("about.webview_none"),
        };
        f.add(&tr("about.webview"), &ui::with_info(&ui::label(&webview), &tr("about.webview_info")));
        let data = state::data_dir();
        let dd = ui::hbox(8);
        dd.append(&ui::mono(&data.display().to_string()));
        let d2 = data.clone();
        dd.append(&ui::button(&tr("about.reveal"), move || ui::open_path(&d2)));
        f.add(&tr("settings.data_dir"), &dd);
        let logs = ui::hbox(8);
        let d2 = data.clone();
        logs.append(&ui::button(&tr("about.open_logs"), move || ui::open_path(&daemon::logs_dir(&d2))));
        let d2 = data.clone();
        logs.append(&ui::button(&tr("boot.view_log"), move || ui::open_path(&daemon::console_log(&d2))));
        f.add(&tr("about.logs"), &logs);
        v.append(&f.grid);
        v.append(&ui::separator());
        v.append(&ui::heading(&tr("about.update")));
        let upd = ui::vbox(8);
        self.upd.replace(Some(upd.clone()));
        self.fill_update(&update);
        v.append(&upd);
        v.append(&ui::separator());
        let row = ui::hbox(8);
        let restart = ui::button(&tr("about.restart_daemon"), crate::app::restart_daemon_ui);
        restart.set_sensitive(h.b("bundled_core") && !state::is_managing());
        row.append(&ui::with_info(&restart, &tr("about.restart_info")));
        row.append(&ui::spacer());
        let stop = ui::button(&tr("menu.quit_stop"), crate::app::quit_and_stop);
        stop.add_css_class("destructive-action");
        row.append(&stop);
        v.append(&row);
        self.host.append(&v);
    }

    fn refresh_update(self: &Rc<Self>) {
        let w = Rc::downgrade(self);
        ui::spawn(async move {
            if let Ok(u) = api::lget("/client/update", query()).await {
                if let Some(p) = w.upgrade() {
                    p.fill_update(&u);
                }
            }
        });
    }

    fn fill_update(self: &Rc<Self>, u: &Value) {
        let Some(b) = self.upd.borrow().clone() else { return };
        self.info.replace(u.clone());
        state::note_update(u);
        while let Some(c) = b.first_child() {
            b.remove(&c);
        }
        let dl = u.at("download").clone();
        let st = if dl.s("state").is_empty() { "idle".to_string() } else { dl.s("state") };
        let available = u.b("available");
        let can_install = u.b("can_install");
        let line = if !u.s("error").is_empty() && !available {
            tr_args("update.failed_check", &[("e", u.s("error"))])
        } else if available {
            tr_args("about.update_available", &[("v", u.s("latest"))])
        } else if fmt::parse_time(&u.s("checked_at")).is_some() {
            tr_args("about.up_to_date", &[("t", fmt::date(&u.s("checked_at")))])
        } else {
            tr("about.not_checked")
        };
        // 程序已经换成新版本、后台服务还是旧的：先重启后台服务完成更新（更新只有「关于」这一个入口）
        if state::with(|s| s.needs_restart) {
            let r = ui::hbox(8);
            let l = ui::label(&tr("banner.restart"));
            l.add_css_class("heading");
            r.append(&l);
            r.append(&ui::spacer());
            let btn = ui::button(&tr("banner.restart_now"), crate::app::restart_daemon_ui);
            btn.add_css_class("suggested-action");
            r.append(&btn);
            b.append(&r);
        }
        let row = ui::hbox(8);
        let l = ui::label(&line);
        if available {
            l.add_css_class("heading");
        }
        row.append(&l);
        row.append(&ui::spacer());
        let w = Rc::downgrade(self);
        let check = ui::button(&tr("about.check"), move || {
            let w = w.clone();
            ui::spawn(async move {
                if let Some(p) = w.upgrade() {
                    p.busy.set(true);
                    let cur = p.info.borrow().clone();
                    p.fill_update(&cur);
                }
                let r = api::lpost_t("/client/update", update_body(), 60).await;
                let Some(p) = w.upgrade() else { return };
                p.busy.set(false);
                match r {
                    Ok(u) => p.fill_update(&u),
                    Err(e) => {
                        p.refresh_update();
                        ui::error(&e).await
                    }
                }
            });
        });
        check.set_sensitive(!self.busy.get() && st != "downloading");
        row.append(&check);
        if available && can_install {
            if st == "ready" {
                let w = Rc::downgrade(self);
                row.append(&ui::primary(&tr("update.install"), move || {
                    if let Some(p) = w.upgrade() {
                        p.install();
                    }
                }));
            } else if st != "downloading" {
                let w = Rc::downgrade(self);
                row.append(&ui::primary(&tr("update.download"), move || {
                    let w = w.clone();
                    ui::spawn(async move {
                        match api::lpost_t("/client/update/download", update_body(), 60).await {
                            Ok(u) => {
                                if let Some(p) = w.upgrade() {
                                    p.fill_update(&u);
                                }
                            }
                            Err(e) => ui::error(&e).await,
                        }
                    });
                }));
            }
        } else if available {
            let url = if u.s("url").is_empty() { "https://github.com/LemonITCN/lemuni-drive/releases/latest".to_string() } else { u.s("url") };
            row.append(&ui::primary(&tr("about.download"), move || ui::open_uri(&url)));
        }
        b.append(&row);
        if st == "downloading" {
            let (done, total) = (dl.i("done"), dl.i("total"));
            let prow = ui::hbox(8);
            prow.append(&ui::small(&tr_args("update.downloading", &[("v", dl.s("version"))])));
            let bar = gtk::ProgressBar::new();
            bar.set_size_request(280, -1);
            bar.set_valign(gtk::Align::Center);
            if total > 0 {
                bar.set_fraction((done as f64 / total as f64).clamp(0.0, 1.0));
            } else {
                bar.pulse();
            }
            prow.append(&bar);
            let text = if total > 0 { format!("{} / {}", fmt::bytes(done), fmt::bytes(total)) } else { fmt::bytes(done) };
            prow.append(&ui::mono(&text));
            let w = Rc::downgrade(self);
            prow.append(&ui::button(&tr("common.cancel"), move || {
                let w = w.clone();
                ui::spawn(async move {
                    if let Ok(u) = api::ldelete("/client/update/download", query()).await {
                        if let Some(p) = w.upgrade() {
                            p.fill_update(&u);
                        }
                    }
                });
            }));
            b.append(&prow);
            self.schedule_poll();
        }
        if st == "ready" && available && can_install {
            b.append(&ui::small(&tr_args("update.ready", &[("v", dl.s("version"))])));
        }
        if st == "failed" && !dl.s("error").is_empty() {
            let e = ui::wrap(&tr_args("update.download_failed", &[("e", dl.s("error"))]));
            e.add_css_class("error");
            b.append(&e);
        }
        if available && !can_install && !u.s("reason").is_empty() {
            let r = ui::wrap(&u.s("reason"));
            r.add_css_class("dim-label");
            b.append(&r);
        }
        let last = u.at("last_result");
        if last.is_object() && !last.b("ok") {
            let t = ui::wrap(&tr_args("update.last_failed", &[("v", last.s("to")), ("e", last.s("message"))]));
            t.add_css_class("warning");
            b.append(&t);
        }
        if available && !u.s("notes").is_empty() {
            b.append(&ui::heading(&tr("update.notes")));
            let n = ui::wrap(&u.s("notes"));
            n.add_css_class("dim-label");
            n.set_selectable(true);
            b.append(&n);
        }
        b.append(&ui::with_info(&ui::small(&tr("update.hint")), &tr("update.info")));
    }

    /// 下载中每 0.6 秒刷新一次进度（同时也听 client.update 事件）。
    fn schedule_poll(self: &Rc<Self>) {
        if self.polling.replace(true) {
            return;
        }
        let w = Rc::downgrade(self);
        gtk::glib::timeout_add_local_once(std::time::Duration::from_millis(600), move || {
            if let Some(p) = w.upgrade() {
                p.polling.set(false);
                if p.base.root().is_mapped() {
                    p.refresh_update();
                }
            }
        });
    }

    /// 重启并安装：确认（列出进行中的传输与未上传完的缓存）→ 后台服务启动替换程序 → 界面立即退出；deb / rpm 给出命令。
    fn install(self: &Rc<Self>) {
        let w = Rc::downgrade(self);
        let ver = self.info.borrow().at("download").s("version");
        ui::spawn(async move {
            let _ = state::refresh_running().await;
            let _ = state::refresh_mounts().await;
            let (running, pending) = state::with(|s| (s.running.len(), s.mounts.iter().map(|m| m.i("pending_uploads")).sum::<i64>()));
            let mut lines = vec![tr_args("update.install_message", &[("v", ver)])];
            if running > 0 {
                lines.push(tr_args("quit.pending_tasks", &[("n", running.to_string())]));
            }
            if pending > 0 {
                lines.push(tr_args("quit.pending_uploads", &[("n", pending.to_string())]));
            }
            if !ui::confirm(&tr("update.install_title"), &lines.join("\n"), &tr("update.install"), false).await {
                return;
            }
            let mut body = update_body();
            body["pid"] = json!(std::process::id());
            match api::lpost_t("/client/update/apply", body, 60).await {
                Ok(r) if r.s("action") == "quit" => crate::app::quit_ui(None),
                Ok(r) => ui::alert(&r.s("message"), &r.s("command")).await,
                Err(e) => {
                    if let Some(p) = w.upgrade() {
                        p.refresh_update();
                    }
                    ui::error(&e).await
                }
            }
        });
    }
}

/// 告诉后台服务正在运行的 AppImage 文件（后台服务按自己的位置判断 deb / rpm）。
fn appimage() -> String {
    std::env::var("APPIMAGE").unwrap_or_default()
}

fn query() -> api::Q {
    let a = appimage();
    if a.is_empty() {
        vec![]
    } else {
        vec![("appimage", Some(a))]
    }
}

fn update_body() -> Value {
    let a = appimage();
    if a.is_empty() {
        json!({})
    } else {
        json!({ "appimage": a })
    }
}

impl Page for AboutPage {
    fn id(&self) -> &'static str {
        "about"
    }
    fn base(&self) -> &PageBase {
        &self.base
    }
    fn reload(self: Rc<Self>) {
        let me = self.clone();
        self.base.load(super::retry(&self), async move {
            let u = api::lget("/client/update", query()).await.unwrap_or(Value::Null);
            me.render(u);
            Ok(())
        });
    }
}
