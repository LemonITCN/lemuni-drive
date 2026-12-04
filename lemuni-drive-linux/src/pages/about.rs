//! 关于与更新（对照 Web AboutView）：界面版本与守护进程版本、数据目录、日志、检查更新（客户端整包升级，§10）、
//! 重新启动后台服务、退出并停止后台服务。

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
}

impl AboutPage {
    pub fn new() -> Rc<AboutPage> {
        let host = ui::vbox(0);
        let sw = gtk::ScrolledWindow::builder().hscrollbar_policy(gtk::PolicyType::Never).child(&host).vexpand(true).build();
        Rc::new(AboutPage { base: PageBase::new(&sw), host })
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
        self.fill_update(&upd, &update);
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

    fn fill_update(self: &Rc<Self>, b: &gtk::Box, u: &Value) {
        while let Some(c) = b.first_child() {
            b.remove(&c);
        }
        let line = if !u.s("error").is_empty() {
            u.s("error")
        } else if u.b("available") {
            tr_args("about.update_available", &[("v", u.s("latest"))])
        } else if fmt::parse_time(&u.s("checked_at")).is_some() {
            tr_args("about.up_to_date", &[("t", fmt::date(&u.s("checked_at")))])
        } else {
            tr("about.not_checked")
        };
        let row = ui::hbox(8);
        row.append(&ui::label(&line));
        row.append(&ui::spacer());
        let (w, b2) = (Rc::downgrade(self), b.clone());
        row.append(&ui::button(&tr("about.check"), move || {
            let (w, b2) = (w.clone(), b2.clone());
            ui::spawn(async move {
                match api::lpost_t("/update", json!({}), 60).await {
                    Ok(u) => {
                        if let Some(p) = w.upgrade() {
                            p.fill_update(&b2, &u);
                        }
                    }
                    Err(e) => ui::error(&e).await,
                }
            });
        }));
        if u.b("available") {
            let url = if u.s("url").is_empty() { "https://github.com/LemonITCN/lemuni-drive/releases/latest".to_string() } else { u.s("url") };
            row.append(&ui::primary(&tr("about.download"), move || ui::open_uri(&url)));
        }
        b.append(&row);
        b.append(&ui::with_info(&ui::small(&tr("about.update_hint")), &tr("about.update_info")));
        if u.b("available") && !u.s("notes").is_empty() {
            let n = ui::wrap(&u.s("notes"));
            n.add_css_class("dim-label");
            b.append(&n);
        }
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
            let u = api::lget("/update", vec![]).await.unwrap_or(Value::Null);
            me.render(u);
            Ok(())
        });
    }
}
