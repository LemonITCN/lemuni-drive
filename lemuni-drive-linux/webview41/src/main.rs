//! LemuniDrive 内嵌官方登录页辅助程序的 WebKitGTK 4.1 版（GTK 3，docs/drivers.md §3.2）。
//! 与 webview/（WebKitGTK 6.0）同一个协议与行为，给没有 WebKitGTK 6.0 的系统（例如 Ubuntu 22.04）用。
//!
//! 区别：4.1 的 Rust 绑定没有 2.42 才有的「读全部 Cookie」，这里按地址读（cookie_urls，再加上登录页、
//! after_urls 与当前页面的地址），每条的 domain 填该地址的主机名（drivers.md §3.2「只能按地址读 Cookie 的平台」）。
//! 临时会话：`WebContext::new_ephemeral`；弹窗用 `related_view` 共享同一个会话。只读页面，不注入脚本、不自动操作。

use std::cell::{Cell, RefCell};
use std::io::{BufRead, Write};
use std::rc::Rc;
use std::time::Duration;

type CookieCb = Rc<RefCell<Option<Box<dyn FnOnce(Vec<Cookie>)>>>>;

use gtk3::prelude::*;
use gtk3::{gio, glib};
use javascriptcore::ValueExt;
use lemuni_kit::webview::{self, Cookie, Outcome, Spec};
use lemuni_kit::{strings, tr};
use serde_json::Value;
use webkit2gtk::{CookieManagerExt, SettingsExt, WebContextExt, WebViewExt};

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
    view: webkit2gtk::WebView,
    context: webkit2gtk::WebContext,
    phase: Cell<Phase>,
    checking: Cell<bool>,
    result: RefCell<String>,
    addr: gtk3::Label,
    lock: gtk3::Image,
    /// 访问过的地址（按地址读 Cookie 用）
    seen: RefCell<Vec<String>>,
}

thread_local! {
    static APP: RefCell<Option<Rc<App>>> = const { RefCell::new(None) };
}

fn main() {
    let mut args = std::env::args().skip(1);
    while let Some(a) = args.next() {
        match a.as_str() {
            "--probe" => std::process::exit(0),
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
    if gtk3::init().is_err() {
        fail("unavailable", "cannot open display");
    }
    build(spec, &message, &title);
    gtk3::main();
    fail("canceled", "");
}

fn build(spec: Spec, message: &str, title: &str) {
    let context = webkit2gtk::WebContext::new_ephemeral();
    if let Some(cm) = context.cookie_manager() {
        cm.set_accept_policy(webkit2gtk::CookieAcceptPolicy::Always);
    }
    let view = webkit2gtk::WebView::with_context(&context);
    if let Some(s) = WebViewExt::settings(&view) {
        s.set_enable_javascript(true);
        s.set_javascript_can_open_windows_automatically(true);
        if !spec.user_agent.is_empty() {
            s.set_user_agent(Some(&spec.user_agent));
        }
    }
    let win = gtk3::Window::new(gtk3::WindowType::Toplevel);
    win.set_title(title);
    win.set_default_size(980, 720);
    let header = gtk3::HeaderBar::new();
    header.set_show_close_button(true);
    let addr_box = gtk3::Box::new(gtk3::Orientation::Horizontal, 6);
    let lock = gtk3::Image::from_icon_name(Some("channel-secure-symbolic"), gtk3::IconSize::Menu);
    let addr = gtk3::Label::new(None);
    addr_box.pack_start(&lock, false, false, 0);
    addr_box.pack_start(&addr, false, false, 0);
    header.set_custom_title(Some(&addr_box));
    let reload = gtk3::Button::from_icon_name(Some("view-refresh-symbolic"), gtk3::IconSize::Button);
    reload.set_tooltip_text(Some(&tr("common.refresh")));
    header.pack_start(&reload);
    win.set_titlebar(Some(&header));
    let v = gtk3::Box::new(gtk3::Orientation::Vertical, 0);
    if !message.is_empty() {
        let m = gtk3::Label::new(Some(message));
        m.set_line_wrap(true);
        m.set_xalign(0.0);
        m.set_margin_top(6);
        m.set_margin_bottom(6);
        m.set_margin_start(12);
        m.set_margin_end(12);
        v.pack_start(&m, false, false, 0);
        v.pack_start(&gtk3::Separator::new(gtk3::Orientation::Horizontal), false, false, 0);
    }
    v.pack_start(&view, true, true, 0);
    win.add(&v);

    let app = Rc::new(App {
        spec,
        view: view.clone(),
        context,
        phase: Cell::new(Phase::Login),
        checking: Cell::new(false),
        result: RefCell::new(String::new()),
        addr,
        lock,
        seen: RefCell::new(Vec::new()),
    });
    let v2 = view.clone();
    reload.connect_clicked(move |_| v2.reload());
    win.connect_delete_event(|_, _| fail("canceled", ""));
    let a = app.clone();
    view.connect_uri_notify(move |v| {
        let u = v.uri().map(|u| u.to_string()).unwrap_or_default();
        a.show_uri(&u);
        if u.starts_with("https://") && !a.seen.borrow().contains(&u) {
            a.seen.borrow_mut().push(u);
        }
    });
    let a = app.clone();
    view.connect_load_changed(move |_, ev| {
        if ev == webkit2gtk::LoadEvent::Finished {
            a.on_loaded();
        }
    });
    let parent = win.clone();
    view.connect_create(move |v, _| {
        let child = webkit2gtk::WebView::builder().related_view(v).build();
        let w = gtk3::Window::new(gtk3::WindowType::Toplevel);
        w.set_transient_for(Some(&parent));
        w.set_default_size(720, 640);
        w.add(&child);
        let w2 = w.clone();
        child.connect_ready_to_show(move |_| w2.show_all());
        let w3 = w.clone();
        child.connect_close(move |_| unsafe { w3.destroy() });
        Some(child.upcast())
    });
    let a = app.clone();
    glib::timeout_add_local(Duration::from_secs(1), move || {
        if a.phase.get() == Phase::Login {
            a.check();
        }
        glib::ControlFlow::Continue
    });
    glib::timeout_add_local_once(Duration::from_secs(app.spec.timeout()), || fail("timeout", ""));
    app.show_uri(&app.spec.url);
    view.load_uri(&app.spec.url);
    win.show_all();
    APP.with(|x| *x.borrow_mut() = Some(app));
}

impl App {
    fn show_uri(&self, uri: &str) {
        let (secure, host) = webview::display_origin(uri);
        self.addr.set_text(&host);
        self.lock.set_from_icon_name(Some(if secure { "channel-secure-symbolic" } else { "channel-insecure-symbolic" }), gtk3::IconSize::Menu);
        self.lock.set_tooltip_text(Some(&if secure { tr("login.secure") } else { tr("login.insecure") }));
    }

    fn on_loaded(self: &Rc<Self>) {
        match self.phase.get() {
            Phase::Login => self.check(),
            Phase::After(i) => self.next_after(i + 1),
            Phase::Collect => {}
        }
    }

    fn check(self: &Rc<Self>) {
        if self.checking.replace(true) {
            return;
        }
        let me = self.clone();
        if !self.spec.success_js.trim().is_empty() {
            #[allow(deprecated)]
            self.view.run_javascript(&self.spec.success_js, None::<&gio::Cancellable>, move |r| {
                let s = r.ok().and_then(|jr| jr.js_value()).filter(|v| !v.is_undefined() && !v.is_null()).map(|v| v.to_str().to_string()).unwrap_or_default();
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
        self.collect(move |cs| {
            me.checking.set(false);
            if me.phase.get() == Phase::Login && webview::cookies_satisfy(&me.spec, &cs) {
                me.succeed();
            }
        });
    }

    fn succeed(self: &Rc<Self>) {
        if self.phase.get() == Phase::Login {
            self.next_after(0);
        }
    }

    fn next_after(self: &Rc<Self>, i: usize) {
        if let Some(u) = self.spec.after_urls.get(i).cloned() {
            self.phase.set(Phase::After(i));
            self.view.load_uri(&u);
            return;
        }
        self.phase.set(Phase::Collect);
        let me = self.clone();
        self.collect(move |cs| {
            let cookies = webview::select_cookies(&me.spec, &cs);
            let url = me.view.uri().map(|u| u.to_string()).unwrap_or_default();
            emit(&Outcome { ok: true, cookies, result: me.result.borrow().clone(), url, ..Default::default() });
        });
    }

    /// 按地址读 Cookie：cookie_urls + 登录页 + after_urls + 访问过的页面，逐个读完再合并。
    fn collect(&self, cb: impl FnOnce(Vec<Cookie>) + 'static) {
        let Some(cm) = self.context.cookie_manager() else {
            cb(Vec::new());
            return;
        };
        let mut urls: Vec<String> = self.spec.cookie_urls.clone();
        for u in std::iter::once(self.spec.url.clone()).chain(self.spec.after_urls.iter().cloned()).chain(self.seen.borrow().iter().cloned()) {
            if !urls.contains(&u) {
                urls.push(u);
            }
        }
        urls.truncate(40);
        let acc: Rc<RefCell<Vec<Cookie>>> = Rc::new(RefCell::new(Vec::new()));
        let cb: CookieCb = Rc::new(RefCell::new(Some(Box::new(cb))));
        let left = Rc::new(Cell::new(urls.len()));
        if urls.is_empty() {
            if let Some(f) = cb.borrow_mut().take() {
                f(Vec::new());
            }
            return;
        }
        for u in urls {
            let host = webview::host_of(&u);
            let (acc, cb, left) = (acc.clone(), cb.clone(), left.clone());
            cm.cookies(&u, None::<&gio::Cancellable>, move |r| {
                for mut c in r.unwrap_or_default() {
                    let domain = c.domain().map(|s| s.to_string()).filter(|d| !d.is_empty()).unwrap_or_else(|| host.clone());
                    acc.borrow_mut().push(Cookie {
                        name: c.name().map(|s| s.to_string()).unwrap_or_default(),
                        value: c.value().map(|s| s.to_string()).unwrap_or_default(),
                        domain,
                        path: c.path().map(|s| s.to_string()).unwrap_or_else(|| "/".into()),
                        expires: c.expires().map(|d| d.to_unix()).unwrap_or(0),
                        http_only: c.is_http_only(),
                        secure: c.is_secure(),
                    });
                }
                left.set(left.get() - 1);
                if left.get() == 0 {
                    if let Some(f) = cb.borrow_mut().take() {
                        f(acc.borrow().clone());
                    }
                }
            });
        }
    }
}
