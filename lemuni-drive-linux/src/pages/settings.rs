//! 设置（对照 Web SettingsView）：通用（客户端自己的：语言、关窗行为、托盘、登录时打开、后台服务开机自启、
//! 命令行工具、数据目录）、内核（回收站天数、时区、本机目录白名单、本机默认 AI 权限、升级与日志等）、
//! 对外服务（开关、监听 / 反向代理，初始化流程含两步验证绑定二维码）。

use std::cell::RefCell;
use std::rc::Rc;

use gtk::prelude::*;
use lemuni_kit::{daemon, prefs, tr, JsonExt};
use serde_json::{json, Value};

use super::tokens::{cli_installed, scope_text, server_url};
use super::{Page, PageBase};
use crate::state::{self, api};
use crate::ui::{self, Choice, Form, Sheet, TextArea};

pub struct SettingsPage {
    base: PageBase,
    host: gtk::Box,
    tabs: Vec<gtk::ToggleButton>,
    current: RefCell<String>,
    settings: RefCell<Value>,
    server: RefCell<Value>,
}

const TABS: [&str; 3] = ["general", "core", "server"];

thread_local! {
    static GUARD: std::cell::Cell<bool> = const { std::cell::Cell::new(false) };
}

fn section(title: &str, f: &Form) -> gtk::Box {
    let v = ui::vbox(10);
    let t = ui::heading(title);
    v.append(&t);
    v.append(&f.grid);
    v
}

impl SettingsPage {
    pub fn new() -> Rc<SettingsPage> {
        let seg = ui::hbox(0);
        seg.add_css_class("linked");
        seg.set_halign(gtk::Align::Center);
        ui::margins(&seg, 12, 0, 6, 0);
        let mut tabs: Vec<gtk::ToggleButton> = Vec::new();
        for (i, k) in TABS.iter().enumerate() {
            let b = gtk::ToggleButton::with_label(&tr(&format!("settings.tab.{k}")));
            if i > 0 {
                b.set_group(tabs.first());
            }
            seg.append(&b);
            tabs.push(b);
        }
        tabs[0].set_active(true);
        let host = ui::vbox(0);
        host.set_vexpand(true);
        let v = ui::vbox(0);
        v.append(&seg);
        v.append(&host);
        let page = Rc::new(SettingsPage { base: PageBase::new(&v), host, tabs, current: RefCell::new("general".into()), settings: RefCell::new(Value::Null), server: RefCell::new(Value::Null) });
        for (i, b) in page.tabs.iter().enumerate() {
            let w = Rc::downgrade(&page);
            b.connect_toggled(move |b| {
                if b.is_active() {
                    if let Some(p) = w.upgrade() {
                        *p.current.borrow_mut() = TABS[i].into();
                        p.render();
                    }
                }
            });
        }
        page
    }

    pub fn select_tab(self: &Rc<Self>, tab: &str) {
        if let Some(i) = TABS.iter().position(|t| *t == tab) {
            self.tabs[i].set_active(true);
        }
        *self.current.borrow_mut() = tab.into();
        self.render();
    }

    fn render(self: &Rc<Self>) {
        while let Some(c) = self.host.first_child() {
            self.host.remove(&c);
        }
        let content = match self.current.borrow().as_str() {
            "core" => self.core_tab(),
            "server" => self.server_tab(),
            _ => self.general_tab(),
        };
        content.set_halign(gtk::Align::Center);
        content.set_size_request(640, -1);
        ui::margins(&content, 16, 28, 28, 28);
        let sw = gtk::ScrolledWindow::builder().hscrollbar_policy(gtk::PolicyType::Never).child(&content).vexpand(true).build();
        self.host.append(&sw);
    }

    fn general_tab(self: &Rc<Self>) -> gtk::Box {
        let v = ui::vbox(18);
        let lang = Choice::of(&[("system", tr("settings.lang_system")), ("zh-CN", "简体中文".into()), ("en", "English".into())], &prefs::get_str("lang", "system"));
        lang.on_change(|l| {
            prefs::set("lang", json!(l));
            ui::spawn(async { ui::alert(&tr("settings.language"), &tr("settings.lang_restart")).await });
        });
        let f = Form::new();
        f.add(&tr("settings.language"), &lang.widget);
        v.append(&section(&tr("settings.sec_appearance"), &f));
        v.append(&ui::separator());

        let tray_ok = crate::tray::available() || state::selftest();
        let close = Choice::of(&[("tray", tr("settings.close_tray")), ("quit", tr("settings.close_quit"))], &crate::app::close_action());
        if !tray_ok {
            close.widget.set_sensitive(false);
            close.widget.set_tooltip_text(Some(&tr("settings.tray_unavailable")));
        }
        close.on_change(|v| prefs::set("close_action", json!(v)));
        let tray_icon = ui::check(&tr("settings.tray_icon"), prefs::get_bool("tray_icon", true));
        tray_icon.set_sensitive(tray_ok);
        tray_icon.connect_toggled(|c| {
            prefs::set("tray_icon", json!(c.is_active()));
            if c.is_active() {
                crate::tray::init();
            } else {
                crate::tray::shutdown();
            }
        });
        let login = ui::check(&tr("settings.open_at_login"), crate::app::autostart_enabled());
        login.connect_toggled(|c| {
            if let Err(e) = crate::app::set_autostart(c.is_active()) {
                let t = e.to_string();
                ui::spawn(async move { ui::alert(&tr("common.failed"), &t).await });
            }
        });
        let f = Form::new();
        f.add(&tr("settings.close_action"), &ui::with_info(&close.widget, &tr("settings.close_info")));
        f.add_full(&tray_icon);
        f.add_full(&login);
        v.append(&section(&tr("settings.sec_window"), &f));
        v.append(&ui::separator());

        let f = Form::new();
        let service = ui::check(&tr("settings.daemon_autostart"), false);
        let appimage = std::env::var_os("APPIMAGE").is_some();
        service.set_sensitive(state::core().is_some() && !state::is_managing() && !appimage);
        if appimage {
            service.set_tooltip_text(Some(&tr("settings.appimage_no_service")));
        }
        // 先查当前状态再接上开关（避免设置初值时触发安装）
        {
            let service = service.clone();
            ui::spawn(async move {
                let Some(core) = state::core() else { return };
                let data = state::data_dir();
                let (code, out) = gtk::gio::spawn_blocking(move || daemon::run(&core, &["service", "status"], Some(&data))).await.unwrap_or((-1, String::new()));
                let lo = out.to_lowercase();
                let on = code == 0 && (out.contains("运行") || lo.contains("running") || out.contains("已安装") || lo.contains("installed")) && !out.contains("未安装") && !lo.contains("not installed");
                service.set_active(on);
                service.connect_toggled(|c| {
                    let on = c.is_active();
                    let c = c.clone();
                    ui::spawn(async move {
                        let Some(core) = state::core() else { return };
                        let data = state::data_dir();
                        let (code, out) = gtk::gio::spawn_blocking(move || daemon::run(&core, &["service", if on { "install" } else { "uninstall" }], Some(&data))).await.unwrap_or((-1, String::new()));
                        if code != 0 {
                            c.set_active(!on);
                            ui::alert(&tr("settings.daemon_autostart_failed"), &out).await;
                        }
                    });
                });
            });
        }
        f.add_full(&ui::with_info(&service, &tr("settings.daemon_autostart_info")));
        let cli = ui::vbox(4);
        match cli_installed() {
            Some(p) => cli.append(&ui::secondary(&lemuni_kit::tr_args("settings.cli_installed", &[("path", p)]))),
            None => cli.append(&ui::secondary(&tr("settings.cli_none"))),
        }
        let hint = ui::small(&tr("settings.cli_hint_linux"));
        hint.set_wrap(true);
        hint.set_max_width_chars(60);
        cli.append(&hint);
        f.add(&tr("settings.cli"), &ui::with_info(&cli, &tr("settings.cli_info")));
        let dd = ui::hbox(8);
        let data = state::data_dir();
        dd.append(&ui::mono(&data.display().to_string()));
        let d2 = data.clone();
        dd.append(&ui::button(&tr("about.reveal"), move || ui::open_path(&d2)));
        f.add(&tr("settings.data_dir"), &dd);
        v.append(&section(&tr("settings.sec_daemon"), &f));
        v
    }

    fn core_tab(self: &Rc<Self>) -> gtk::Box {
        let s = self.settings.borrow().clone();
        let v = ui::vbox(18);
        let trash = ui::entry(&s.i("trash_retention_days").to_string(), "");
        trash.set_width_chars(6);
        let tz = ui::entry(&s.s("timezone"), "Asia/Shanghai");
        let conc = ui::entry(&s.i("task_concurrency").max(1).to_string(), "");
        conc.set_width_chars(6);
        let cache = ui::entry(&(s.i("cache_max_size") >> 30).to_string(), "");
        cache.set_width_chars(6);
        let log = Choice::of(&[("debug", "debug".into()), ("info", "info".into()), ("warn", "warn".into()), ("error", "error".into())], &if s.s("log_level").is_empty() { "info".into() } else { s.s("log_level") });
        let update_check = ui::check(&tr("settings.update_check"), s.b("update_check"));
        let auto_update = ui::check(&tr("settings.auto_update"), s.b("auto_update"));
        let user_storages = ui::check(&tr("settings.allow_user_storages"), s.b("allow_user_storages"));
        let roots = TextArea::new(&s.strs("local_allowed_roots").join("\n"), 70, true);
        roots.scroll.set_size_request(360, -1);
        let f = Form::new();
        let r = ui::hbox(6);
        r.append(&trash);
        r.append(&ui::secondary(&tr("settings.days")));
        f.add(&tr("settings.trash_days"), &ui::with_info(&r, &tr("settings.trash_info")));
        f.add(&tr("settings.concurrency"), &conc);
        let r = ui::hbox(6);
        r.append(&cache);
        r.append(&ui::secondary("GiB"));
        f.add(&tr("settings.cache_max"), &r);
        f.add(&tr("settings.timezone"), &ui::with_info(&tz, &tr("settings.timezone_info")));
        v.append(&section(&tr("settings.sec_files"), &f));
        v.append(&ui::separator());
        let f = Form::new();
        f.add(&tr("settings.local_roots"), &ui::with_info(&roots.scroll, &tr("settings.local_roots_info")));
        f.add_full(&user_storages);
        let ai = ui::hbox(8);
        ai.append(&ui::secondary(&scope_text(s.at("ai_default_scope"))));
        let w = Rc::downgrade(self);
        ai.append(&ui::button(&tr("common.edit"), move || {
            if let Some(p) = w.upgrade() {
                p.edit_ai_scope();
            }
        }));
        f.add(&tr("settings.ai_scope"), &ui::with_info(&ai, &tr("settings.ai_scope_info")));
        v.append(&section(&tr("settings.sec_security"), &f));
        v.append(&ui::separator());
        let f = Form::new();
        f.add_full(&update_check);
        f.add_full(&ui::with_info(&auto_update, &tr("settings.auto_update_info")));
        f.add(&tr("settings.log_level"), &log.widget);
        v.append(&section(&tr("settings.sec_update"), &f));
        let w = Rc::downgrade(self);
        let save = ui::primary(&tr("common.save"), move || {
            let Some(p) = w.upgrade() else { return };
            let mut b = json!({
                "trash_retention_days": trash.text().trim().parse::<i64>().unwrap_or(30),
                "timezone": tz.text().trim(),
                "task_concurrency": conc.text().trim().parse::<i64>().unwrap_or(4),
                "log_level": log.value(),
                "update_check": update_check.is_active(),
                "auto_update": auto_update.is_active(),
                "allow_user_storages": user_storages.is_active(),
                "local_allowed_roots": roots.text().lines().map(|l| l.trim().to_string()).filter(|l| !l.is_empty()).collect::<Vec<_>>(),
            });
            if let Ok(g) = cache.text().trim().parse::<i64>() {
                if g > 0 {
                    b["cache_max_size"] = json!(g << 30);
                }
            }
            ui::spawn(async move {
                match api::patch("/settings", b).await {
                    Ok(v) => *p.settings.borrow_mut() = v,
                    Err(e) => ui::error(&e).await,
                }
            });
        });
        save.set_halign(gtk::Align::End);
        v.append(&save);
        v
    }

    fn edit_ai_scope(self: &Rc<Self>) {
        let scope = self.settings.borrow().at("ai_default_scope").clone();
        let s2 = scope.clone();
        let w = Rc::downgrade(self);
        super::users::grants_sheet(
            &tr("settings.ai_scope"),
            Box::new(move || {
                let items = s2.arr("storages");
                Box::pin(async move { Ok(items) })
            }),
            Rc::new(move |items| {
                let (mut sc, w) = (scope.clone(), w.clone());
                Box::pin(async move {
                    if !sc.is_object() {
                        sc = json!({});
                    }
                    sc["storages"] = json!(items);
                    let v = api::patch("/settings", json!({"ai_default_scope": sc})).await?;
                    if let Some(p) = w.upgrade() {
                        *p.settings.borrow_mut() = v;
                        p.render();
                    }
                    Ok(())
                })
            }),
        );
    }

    fn server_tab(self: &Rc<Self>) -> gtk::Box {
        let s = self.server.borrow().clone();
        let v = ui::vbox(16);
        let running = s.b("running");
        let (text, kind) = if !s.s("error").is_empty() {
            (s.s("error"), "error")
        } else if running {
            (lemuni_kit::tr_args("server.running", &[("url", server_url(&s))]), "ok")
        } else {
            (tr("server.stopped"), "muted")
        };
        let head = ui::hbox(12);
        let hv = ui::vbox(4);
        hv.append(&ui::title(&tr("server.title")));
        hv.append(&ui::status(&text, kind));
        head.append(&hv);
        head.append(&ui::spacer());
        let sw = gtk::Switch::new();
        sw.set_active(s.b("enabled"));
        sw.set_sensitive(s.b("can_toggle") && !state::is_managing());
        sw.set_valign(gtk::Align::Center);
        let w = Rc::downgrade(self);
        sw.connect_state_set(move |sw, on| {
            if GUARD.with(|g| g.get()) {
                return gtk::glib::Propagation::Proceed;
            }
            if let Some(p) = w.upgrade() {
                p.set_enabled(on, sw.clone());
            }
            gtk::glib::Propagation::Stop
        });
        head.append(&ui::with_info(&sw, &tr("server.info")));
        v.append(&head);
        if s.b("needs_setup") {
            let b = ui::hbox(10);
            b.add_css_class("lmd-banner");
            b.add_css_class("info");
            b.append(&ui::icon("avatar-default-symbolic", 16));
            let l = ui::wrap(&tr("server.needs_setup"));
            l.set_hexpand(true);
            b.append(&l);
            let w = Rc::downgrade(self);
            b.append(&ui::button(&tr("setup.start"), move || {
                if let Some(p) = w.upgrade() {
                    p.setup();
                }
            }));
            v.append(&b);
        }
        if s.b("allow_plain_http") {
            let b = ui::hbox(10);
            b.add_css_class("lmd-banner");
            b.add_css_class("error");
            b.append(&ui::icon("security-low-symbolic", 16));
            let l = ui::wrap(&tr("server.plain_warning"));
            b.append(&l);
            v.append(&b);
        }
        v.append(&ui::separator());
        let pinned = s.strs("pinned");
        let listen = ui::entry(&s.s("listen"), "127.0.0.1:7800");
        let public_url = ui::entry(&s.s("public_url"), "https://drive.example.com");
        public_url.set_width_chars(34);
        let proxies = ui::entry(&s.strs("trusted_proxies").join(", "), "127.0.0.1, 10.0.0.0/8");
        proxies.set_width_chars(34);
        let plain = ui::check(&tr("server.allow_plain"), s.b("allow_plain_http"));
        let private = ui::check(&tr("server.private_only"), s.b("private_only"));
        for (k, e) in [("listen", &listen), ("public_url", &public_url), ("trusted_proxies", &proxies)] {
            if pinned.iter().any(|p| p == k) {
                e.set_sensitive(false);
            }
        }
        let f = Form::new();
        f.add(&tr("server.listen"), &ui::with_info(&listen, &tr("server.listen_info")));
        f.add(&tr("server.public_url"), &ui::with_info(&public_url, &tr("server.public_url_info")));
        f.add(&tr("server.trusted_proxies"), &ui::with_info(&proxies, &tr("server.proxies_info")));
        f.add_full(&ui::with_info(&plain, &tr("server.plain_info")));
        f.add_full(&private);
        v.append(&section(&tr("server.sec_listen"), &f));
        if !pinned.is_empty() {
            let mut p = pinned.clone();
            p.sort();
            v.append(&ui::small(&lemuni_kit::tr_args("server.pinned", &[("keys", p.join(", "))])));
        }
        let w = Rc::downgrade(self);
        let save = ui::primary(&tr("common.save"), move || {
            let Some(p) = w.upgrade() else { return };
            let b = json!({
                "listen": listen.text().trim(),
                "public_url": public_url.text().trim(),
                "trusted_proxies": proxies.text().split(',').map(|x| x.trim().to_string()).filter(|x| !x.is_empty()).collect::<Vec<_>>(),
                "allow_plain_http": plain.is_active(),
                "private_only": private.is_active(),
            });
            ui::spawn(async move {
                match api::patch("/server", b).await {
                    Ok(v) => {
                        *p.server.borrow_mut() = v;
                        p.render();
                    }
                    Err(e) => ui::error(&e).await,
                }
            });
        });
        save.set_halign(gtk::Align::End);
        v.append(&save);
        v
    }

    fn set_enabled(self: &Rc<Self>, on: bool, sw: gtk::Switch) {
        // 程序改开关时不再触发请求
        let revert = |sw: &gtk::Switch, v: bool| {
            GUARD.with(|g| g.set(true));
            sw.set_active(v);
            GUARD.with(|g| g.set(false));
        };
        if on && self.server.borrow().b("needs_setup") {
            revert(&sw, false);
            self.setup();
            return;
        }
        let me = self.clone();
        ui::spawn(async move {
            match api::lpatch("/server", json!({"enabled": on})).await {
                Ok(v) => {
                    sw.set_state(on);
                    state::with_mut(|s| s.server = v.clone());
                    *me.server.borrow_mut() = v;
                    state::emit_changed();
                    me.render();
                }
                Err(e) => {
                    revert(&sw, !on);
                    ui::error(&e).await;
                }
            }
        });
    }

    pub fn setup(self: &Rc<Self>) {
        let w = Rc::downgrade(self);
        setup_wizard(move || {
            let w = w.clone();
            ui::spawn(async move {
                let v = api::lpatch("/server", json!({"enabled": true})).await;
                state::refresh_server().await;
                if let Some(p) = w.upgrade() {
                    if let Ok(v) = v {
                        *p.server.borrow_mut() = v;
                    }
                    p.render();
                }
            });
        });
    }
}

impl Page for SettingsPage {
    fn id(&self) -> &'static str {
        "settings"
    }
    fn base(&self) -> &PageBase {
        &self.base
    }
    fn reload(self: Rc<Self>) {
        let me = self.clone();
        self.base.load(super::retry(&self), async move {
            let s = api::get("/settings", vec![]).await?;
            let v = api::get("/server", vec![]).await?;
            *me.settings.borrow_mut() = s;
            if !state::is_managing() {
                state::with_mut(|st| st.server = v.clone());
            }
            *me.server.borrow_mut() = v;
            me.render();
            Ok(())
        });
    }
    fn as_settings(self: Rc<Self>) -> Option<Rc<SettingsPage>> {
        Some(self)
    }
}

// ---------- 初始化对外服务 ----------

pub struct SetupWizard {
    pub sheet: Rc<Sheet>,
    step: RefCell<&'static str>,
    username: gtk::Entry,
    password: gtk::PasswordEntry,
    password2: gtk::PasswordEntry,
    code: gtk::Entry,
    user_id: RefCell<i64>,
    secret: RefCell<String>,
    uri: RefCell<String>,
    codes: RefCell<Vec<String>>,
    on_finished: Rc<dyn Fn()>,
}

pub fn setup_wizard(on_finished: impl Fn() + 'static) -> Rc<SetupWizard> {
    let sheet = Sheet::new(&tr("setup.title"), &tr("common.continue"), 560);
    let w = Rc::new(SetupWizard {
        sheet,
        step: RefCell::new("account"),
        username: ui::entry("admin", ""),
        password: ui::password(""),
        password2: ui::password(""),
        code: ui::entry("", "123456"),
        user_id: RefCell::new(0),
        secret: RefCell::new(String::new()),
        uri: RefCell::new(String::new()),
        codes: RefCell::new(Vec::new()),
        on_finished: Rc::new(on_finished),
    });
    w.code.set_width_chars(10);
    ui::keep_alive(&w.sheet.win, w.clone());
    w.render();
    let weak = Rc::downgrade(&w);
    w.sheet.on_ok(move || {
        let weak = weak.clone();
        async move {
            match weak.upgrade() {
                Some(w) => w.next().await,
                None => true,
            }
        }
    });
    w.sheet.present();
    w
}

impl SetupWizard {
    /// 自测：直接显示某一步。
    pub fn show_step(&self, step: &'static str, secret: &str, uri: &str, codes: Vec<String>) {
        *self.step.borrow_mut() = step;
        *self.secret.borrow_mut() = secret.into();
        *self.uri.borrow_mut() = uri.into();
        *self.codes.borrow_mut() = codes;
        self.render();
    }

    fn render(&self) {
        let body = &self.sheet.body;
        while let Some(c) = body.first_child() {
            body.remove(&c);
        }
        for w in [self.username.upcast_ref::<gtk::Widget>(), self.password.upcast_ref(), self.password2.upcast_ref(), self.code.upcast_ref()] {
            if let Some(p) = w.parent() {
                if let Some(g) = p.downcast_ref::<gtk::Grid>() {
                    g.remove(w);
                } else if let Some(b) = p.downcast_ref::<gtk::Box>() {
                    b.remove(w);
                }
            }
        }
        let step = *self.step.borrow();
        let idx = ["account", "totp", "codes"].iter().position(|s| *s == step).unwrap_or(0);
        let bar = ui::hbox(18);
        for (i, k) in ["setup.step_account", "setup.step_totp", "setup.step_codes"].iter().enumerate() {
            let l = ui::label(&format!("{}. {}", i + 1, tr(k)));
            l.add_css_class("lmd-step");
            if i == idx {
                l.add_css_class("current");
            }
            bar.append(&l);
        }
        body.append(&bar);
        match step {
            "account" => {
                body.append(&ui::wrap(&tr("setup.account_hint")));
                let f = Form::new();
                f.add(&tr("users.col_username"), &self.username);
                f.add(&tr("remotes.password"), &ui::with_info(&self.password, &tr("users.password_rule")));
                f.add(&tr("me.repeat_password"), &self.password2);
                body.append(&f.grid);
                self.sheet.ok.set_label(&tr("common.continue"));
            }
            "totp" => {
                body.append(&ui::wrap(&tr("setup.totp_hint")));
                let row = ui::hbox(18);
                row.append(&ui::qr_widget(&self.uri.borrow(), "", 190));
                let right = ui::vbox(8);
                right.append(&ui::small(&tr("setup.secret")));
                let secret = self.secret.borrow().clone();
                let chunked: String = secret.chars().collect::<Vec<_>>().chunks(4).map(|c| c.iter().collect::<String>()).collect::<Vec<_>>().join(" ");
                right.append(&ui::mono(&chunked));
                let s2 = secret.clone();
                let copy = ui::button_icon("edit-copy-symbolic", &tr("common.copy"), move || ui::copy_text(&s2));
                copy.set_halign(gtk::Align::Start);
                right.append(&copy);
                right.append(&ui::small(&tr("remotes.code")));
                right.append(&self.code);
                row.append(&right);
                body.append(&row);
                self.sheet.ok.set_label(&tr("setup.verify"));
            }
            _ => {
                body.append(&ui::wrap(&tr("setup.codes_hint")));
                let (b, _) = ui::code_block(&self.codes.borrow().join("\n"), 150);
                body.append(&b);
                self.sheet.ok.set_label(&tr("setup.finish"));
                self.sheet.cancel.set_visible(false);
            }
        }
    }

    async fn next(self: &Rc<Self>) -> bool {
        let step = *self.step.borrow();
        let r = match step {
            "account" => {
                if self.password.text() != self.password2.text() {
                    self.sheet.show_error(&tr("me.password_mismatch"));
                    return false;
                }
                api::lpost("/setup", json!({"username": self.username.text().trim(), "password": self.password.text().to_string()})).await.map(|r| {
                    *self.user_id.borrow_mut() = r.i("user_id");
                    *self.secret.borrow_mut() = r.s("secret");
                    *self.uri.borrow_mut() = r.s("otpauth_uri");
                    *self.step.borrow_mut() = "totp";
                })
            }
            "totp" => {
                let id = *self.user_id.borrow();
                api::lpost("/setup/confirm", json!({"user_id": id, "code": self.code.text().trim()})).await.map(|r| {
                    *self.codes.borrow_mut() = r.strs("recovery_codes");
                    *self.step.borrow_mut() = "codes";
                })
            }
            _ => {
                (self.on_finished)();
                return true;
            }
        };
        match r {
            Ok(()) => {
                self.render();
                false
            }
            Err(e) => {
                self.sheet.show_error(&e.text());
                false
            }
        }
    }
}
