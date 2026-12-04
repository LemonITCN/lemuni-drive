//! LemuniDrive 内嵌官方登录页辅助程序（WebKitGTK 6.0 + GTK 4，docs/drivers.md §3.2）。
//!
//! 主程序经标准输入给一行 JSON：`{"spec": <webview 描述>, "message": "…", "title": "…"}`；
//! 本程序显示官方登录页（地址栏显示域名与 HTTPS 状态），用户在页面里自己完成登录与人机验证。
//! 判定成功（success_cookies 全部出现，或 success_js 返回非空字符串；每次加载完成与每秒检查一次）后，
//! 依次打开 after_urls 取补充 Cookie，再读出 cookie_domains 里的全部 Cookie（含 HttpOnly），
//! 以一行 JSON（lemuni_kit::webview::Outcome）写到标准输出后退出。关闭窗口 = 取消，超时 = 失败。
//!
//! 会话隔离：每次都是全新的临时会话（`NetworkSession::new_ephemeral`），结束即丢弃；第三方登录的弹窗
//! 用同一个会话（`related_view`）。程序只读页面（success_js 只读），不注入脚本、不自动填写或点击任何东西。
//! Cookie 只写到标准输出这一条管道，不写日志、不落盘。
//!
//!   lemuni-drive-webview --probe        依赖库能加载即退出 0（主程序据此选用 6.0 版或 4.1 版）
//!   lemuni-drive-webview --lang zh-CN   界面语言

use std::cell::{Cell, RefCell};
use std::io::{BufRead, Write};
use std::rc::Rc;
use std::time::Duration;

use gtk::prelude::*;
use gtk::{gio, glib};
use lemuni_kit::webview::{self, Cookie, Outcome, Spec};
use lemuni_kit::{strings, tr};
use serde_json::Value;
use webkit::prelude::*;

fn emit(o: &Outcome) -> ! {
    let mut out = std::io::stdout().lock();
    let _ = writeln!(out, "{}", serde_json::to_string(o).unwrap_or_default());
    let _ = out.flush();
    std::process::exit(0);
}

fn fail(reason: &str, message: &str) -> ! {
    emit(&Outcome { ok: false, reason: reason.into(), message: message.into(), ..Default::default() })
}

#[derive(Clone, Copy, PartialEq)]
enum Phase {
    Login,
    After(usize),
    Collect,
}

struct App {
    spec: Spec,
    view: webkit::WebView,
    session: webkit::NetworkSession,
    phase: Cell<Phase>,
    checking: Cell<bool>,
    result: RefCell<String>,
    addr: gtk::Label,
    lock: gtk::Image,
}

fn main() -> glib::ExitCode {
    let mut args = std::env::args().skip(1);
    while let Some(a) = args.next() {
        match a.as_str() {
            "--probe" => return glib::ExitCode::SUCCESS,
            "--lang" => {
                if let Some(l) = args.next() {
                    strings::set_lang(&l);
                }
            }
            _ => {}
        }
    }
    let mut line = String::new();
    if std::io::stdin().lock().read_line(&mut line).is_err() {
        fail("bad_spec", "no input");
    }
    let input: Value = serde_json::from_str(line.trim()).unwrap_or(Value::Null);
    let spec: Spec = match serde_json::from_value(input.get("spec").cloned().unwrap_or(Value::Null)) {
        Ok(s) => s,
        Err(e) => fail("bad_spec", &e.to_string()),
    };
    if let Err(e) = spec.validate() {
        fail("bad_spec", &e);
    }
    let message = input.get("message").and_then(Value::as_str).unwrap_or("").to_string();
    let title = input.get("title").and_then(Value::as_str).map(String::from).unwrap_or_else(|| tr("storages.login_title"));
    if gtk::init().is_err() {
        fail("unavailable", "cannot open display");
    }
    // 跟随系统深浅色（GTK 自己不读门户，这里只看 GTK 设置）
    let main_loop = glib::MainLoop::new(None, false);
    build(spec, &message, &title);
    main_loop.run();
    fail("canceled", "");
}

fn build(spec: Spec, message: &str, title: &str) {
    let session = webkit::NetworkSession::new_ephemeral();
    if let Some(cm) = session.cookie_manager() {
        // 第三方登录（微信 / QQ / 支付宝 / 微博）需要第三方 Cookie
        cm.set_accept_policy(webkit::CookieAcceptPolicy::Always);
    }
    let settings = webkit::Settings::new();
    settings.set_enable_javascript(true);
    settings.set_javascript_can_open_windows_automatically(true);
    if !spec.user_agent.is_empty() {
        settings.set_user_agent(Some(&spec.user_agent));
    }
    let view = webkit::WebView::builder().network_session(&session).settings(&settings).build();
    view.set_vexpand(true);
    view.set_hexpand(true);

    let win = gtk::Window::builder().title(title).default_width(980).default_height(720).build();
    let header = gtk::HeaderBar::new();
    let addr_box = gtk::Box::new(gtk::Orientation::Horizontal, 6);
    let lock = gtk::Image::from_icon_name("channel-secure-symbolic");
    let addr = gtk::Label::new(None);
    addr.add_css_class("monospace");
    addr_box.append(&lock);
    addr_box.append(&addr);
    header.set_title_widget(Some(&addr_box));
    let reload = gtk::Button::from_icon_name("view-refresh-symbolic");
    reload.set_tooltip_text(Some(&tr("common.refresh")));
    header.pack_start(&reload);
    win.set_titlebar(Some(&header));
    let v = gtk::Box::new(gtk::Orientation::Vertical, 0);
    if !message.is_empty() {
        let m = gtk::Label::new(Some(message));
        m.set_wrap(true);
        m.set_xalign(0.0);
        m.add_css_class("dim-label");
        m.set_margin_top(6);
        m.set_margin_bottom(6);
        m.set_margin_start(12);
        m.set_margin_end(12);
        v.append(&m);
        v.append(&gtk::Separator::new(gtk::Orientation::Horizontal));
    }
    v.append(&view);
    win.set_child(Some(&v));

    let app = Rc::new(App { spec, view: view.clone(), session, phase: Cell::new(Phase::Login), checking: Cell::new(false), result: RefCell::new(String::new()), addr, lock });
    let v2 = view.clone();
    reload.connect_clicked(move |_| v2.reload());
    win.connect_close_request(|_| fail("canceled", ""));

    // 地址栏：当前页面的域名与 HTTPS 状态
    let a = app.clone();
    view.connect_uri_notify(move |v| a.show_uri(&v.uri().map(|u| u.to_string()).unwrap_or_default()));
    let a = app.clone();
    view.connect_load_changed(move |_, ev| {
        if ev == webkit::LoadEvent::Finished {
            a.on_loaded();
        }
    });
    // 第三方登录的弹窗：同一个会话里开子窗口
    let parent = win.clone();
    view.connect_create(move |v, _| {
        let child = webkit::WebView::builder().related_view(v).build();
        let w = gtk::Window::builder().transient_for(&parent).default_width(720).default_height(640).build();
        w.set_child(Some(&child));
        let w2 = w.clone();
        child.connect_ready_to_show(move |_| w2.present());
        let w3 = w.clone();
        child.connect_close(move |_| w3.destroy());
        Some(child.upcast())
    });
    // 每秒检查一次登录是否已经成功
    let a = app.clone();
    glib::timeout_add_local(Duration::from_secs(1), move || {
        if a.phase.get() == Phase::Login {
            a.check();
        }
        glib::ControlFlow::Continue
    });
    // 超时按失败处理
    glib::timeout_add_local_once(Duration::from_secs(app.spec.timeout()), || fail("timeout", ""));
    app.show_uri(&app.spec.url);
    view.load_uri(&app.spec.url);
    win.present();
    // 应用对象只在这里持有
    APP.with(|x| *x.borrow_mut() = Some(app));
}

thread_local! {
    static APP: RefCell<Option<Rc<App>>> = const { RefCell::new(None) };
}

impl App {
    fn show_uri(&self, uri: &str) {
        let (secure, host) = webview::display_origin(uri);
        self.addr.set_text(&host);
        self.lock.set_icon_name(Some(if secure { "channel-secure-symbolic" } else { "channel-insecure-symbolic" }));
        self.lock.set_tooltip_text(Some(&if secure { tr("login.secure") } else { tr("login.insecure") }));
    }

    fn on_loaded(self: &Rc<Self>) {
        match self.phase.get() {
            Phase::Login => self.check(),
            Phase::After(i) => self.next_after(i + 1),
            Phase::Collect => {}
        }
    }

    /// 判定登录是否成功：success_js（只读）或 success_cookies。
    fn check(self: &Rc<Self>) {
        if self.checking.replace(true) {
            return;
        }
        let me = self.clone();
        if !self.spec.success_js.trim().is_empty() {
            self.view.evaluate_javascript(&self.spec.success_js, None, None, None::<&gio::Cancellable>, move |r| {
                let s = r.ok().filter(|v| !v.is_undefined() && !v.is_null()).map(|v| v.to_str().to_string()).unwrap_or_default();
                if !s.trim().is_empty() {
                    *me.result.borrow_mut() = s;
                    me.checking.set(false);
                    me.succeed();
                    return;
                }
                me.check_cookies();
            });
        } else {
            me.check_cookies();
        }
    }

    fn check_cookies(self: &Rc<Self>) {
        if self.spec.success_cookies.is_empty() {
            self.checking.set(false);
            return;
        }
        let me = self.clone();
        self.all_cookies(move |cs| {
            me.checking.set(false);
            if me.phase.get() == Phase::Login && webview::cookies_satisfy(&me.spec, &cs) {
                me.succeed();
            }
        });
    }

    fn succeed(self: &Rc<Self>) {
        if self.phase.get() != Phase::Login {
            return;
        }
        self.next_after(0);
    }

    /// 依次打开 after_urls（每个等加载完成），然后收集 Cookie。
    fn next_after(self: &Rc<Self>, i: usize) {
        if let Some(u) = self.spec.after_urls.get(i).cloned() {
            self.phase.set(Phase::After(i));
            self.view.load_uri(&u);
            return;
        }
        self.phase.set(Phase::Collect);
        let me = self.clone();
        self.all_cookies(move |cs| {
            let cookies = webview::select_cookies(&me.spec, &cs);
            let url = me.view.uri().map(|u| u.to_string()).unwrap_or_default();
            emit(&Outcome { ok: true, cookies, result: me.result.borrow().clone(), url, ..Default::default() });
        });
    }

    /// 读当前会话的全部 Cookie（含 HttpOnly）。
    fn all_cookies(&self, cb: impl FnOnce(Vec<Cookie>) + 'static) {
        let Some(cm) = self.session.cookie_manager() else {
            cb(Vec::new());
            return;
        };
        cm.all_cookies(None::<&gio::Cancellable>, move |r| {
            let list = r.unwrap_or_default();
            let out = list
                .into_iter()
                .map(|mut c| Cookie {
                    name: c.name().map(|s| s.to_string()).unwrap_or_default(),
                    value: c.value().map(|s| s.to_string()).unwrap_or_default(),
                    domain: c.domain().map(|s| s.to_string()).unwrap_or_default(),
                    path: c.path().map(|s| s.to_string()).unwrap_or_default(),
                    expires: c.expires().map(|d| d.to_unix()).unwrap_or(0),
                    http_only: c.is_http_only(),
                    secure: c.is_secure(),
                })
                .collect();
            cb(out);
        });
    }
}
