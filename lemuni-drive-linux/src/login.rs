//! 交互授权（vfs.Authenticator，docs/drivers.md §3）：按 AuthStep 渲染，按 poll_after 轮询（对照 Web StorageLoginDialog）。
//!   qrcode：内置编码画二维码（qr_image 时直接显示图片），已扫码时提示在手机上确认；
//!   url：设备码，打开授权页面；input：粘贴 Cookie / 令牌等（按字段声明渲染）；
//!   webview：内嵌官方登录页（§3.2）——由辅助程序 lemuni-drive-webview（WebKitGTK 6.0）或 lemuni-drive-webview41
//!   （WebKitGTK 4.1）显示；它判定登录成功后经管道交回 Cookie / 脚本结果，这里原样提交 `…/login/poll`。
//! 凭据只经过管道与本机控制通道，不写日志、不落盘。

use std::cell::{Cell, RefCell};
use std::io::{BufRead, BufReader, Write};
use std::path::PathBuf;
use std::process::{Command, Stdio};
use std::rc::Rc;
use std::sync::OnceLock;
use std::time::Duration;

use gtk::prelude::*;
use gtk::glib;
use lemuni_kit::webview::{self, Outcome, Spec};
use lemuni_kit::{fmt, form, tr, tr_args, JsonExt};
use serde_json::{json, Value};

use crate::pages::storages::DriverForm;
use crate::state::{self, api};
use crate::ui::{self, Sheet};

// ---------- 辅助程序 ----------

static HELPER: OnceLock<Option<PathBuf>> = OnceLock::new();

/// 可用的登录页辅助程序：优先 WebKitGTK 6.0 版，不可用（系统没有 libwebkitgtk-6.0）时用 4.1 版。
/// 环境变量 LEMUNI_WEBVIEW 可以指定（开发用）。第一次调用会各运行一次 `--probe` 检查依赖库能否加载。
pub fn helper() -> Option<PathBuf> {
    HELPER
        .get_or_init(|| {
            let mut cands = Vec::new();
            if let Ok(p) = std::env::var("LEMUNI_WEBVIEW") {
                if !p.is_empty() {
                    cands.push(PathBuf::from(p));
                }
            }
            if let Some(dir) = std::env::current_exe().ok().and_then(|e| e.parent().map(|p| p.to_path_buf())) {
                cands.push(dir.join("lemuni-drive-webview"));
                cands.push(dir.join("lemuni-drive-webview41"));
            }
            cands.into_iter().find(|p| lemuni_kit::daemon::is_executable(p) && probe(p))
        })
        .clone()
}

/// 启动时在后台线程预先探测，界面线程不等。
pub fn prewarm() {
    std::thread::spawn(|| {
        let _ = helper();
    });
}

fn probe(p: &PathBuf) -> bool {
    let Ok(mut c) = Command::new(p).arg("--probe").stdin(Stdio::null()).stdout(Stdio::null()).stderr(Stdio::null()).spawn() else { return false };
    for _ in 0..50 {
        match c.try_wait() {
            Ok(Some(s)) => return s.success(),
            Ok(None) => std::thread::sleep(Duration::from_millis(100)),
            Err(_) => return false,
        }
    }
    let _ = c.kill();
    let _ = c.wait();
    false
}

/// 运行辅助程序，直到它给出结果（或被取消）。pid 写进 cell 以便取消时结束它。
fn run_helper(path: PathBuf, input: Value, pid: std::sync::Arc<std::sync::atomic::AtomicI32>) -> Outcome {
    let fail = |reason: &str, message: String| Outcome { ok: false, reason: reason.into(), message, ..Default::default() };
    let mut child = match Command::new(&path).arg("--lang").arg(lemuni_kit::strings::lang()).stdin(Stdio::piped()).stdout(Stdio::piped()).stderr(Stdio::null()).spawn() {
        Ok(c) => c,
        Err(e) => return fail("unavailable", e.to_string()),
    };
    pid.store(child.id() as i32, std::sync::atomic::Ordering::SeqCst);
    if let Some(mut si) = child.stdin.take() {
        let _ = si.write_all(serde_json::to_string(&input).unwrap_or_default().as_bytes());
        let _ = si.write_all(b"\n");
    }
    let mut line = String::new();
    if let Some(so) = child.stdout.take() {
        // 结果最多 2 MiB（Cookie 上限 1 MiB）
        let mut r = BufReader::new(std::io::Read::take(so, 2 << 20));
        let _ = r.read_line(&mut line);
    }
    let _ = child.wait();
    pid.store(0, std::sync::atomic::Ordering::SeqCst);
    serde_json::from_str::<Outcome>(line.trim()).unwrap_or_else(|_| fail("canceled", String::new()))
}

// ---------- 登录对话框 ----------

pub struct LoginDialog {
    pub sheet: Rc<Sheet>,
    storage_id: Option<i64>,
    driver: Option<String>,
    config: Option<Value>,
    session: RefCell<String>,
    step: RefCell<Value>,
    gen: Cell<u64>,
    content: gtk::Box,
    countdown: gtk::Label,
    input_form: RefCell<Option<Rc<DriverForm>>>,
    /// 登录完成：（会话 ID，账号显示名 AuthStep.account，可能为空）
    on_done: Rc<dyn Fn(String, String)>,
    fixed: Cell<bool>,
    helper_pid: std::sync::Arc<std::sync::atomic::AtomicI32>,
}

impl LoginDialog {
    pub fn open(storage_id: Option<i64>, driver: Option<String>, config: Option<Value>, on_done: impl Fn(String, String) + 'static) -> Rc<LoginDialog> {
        let d = Self::build(storage_id, driver, config, Rc::new(on_done));
        d.start();
        d.sheet.present();
        d
    }

    /// 自测：直接给定步骤，不调用接口。
    pub fn fixed(step: Value) -> Rc<LoginDialog> {
        let d = Self::build(None, Some("baidu".into()), None, Rc::new(|_, _| {}));
        d.fixed.set(true);
        d.apply(step);
        d.sheet.present();
        d
    }

    fn build(storage_id: Option<i64>, driver: Option<String>, config: Option<Value>, on_done: Rc<dyn Fn(String, String)>) -> Rc<LoginDialog> {
        let sheet = Sheet::new(&tr("storages.login_title"), &tr("storages.refresh_qr"), 440);
        sheet.cancel.set_label(&tr("common.close"));
        let content = ui::vbox(10);
        content.set_halign(gtk::Align::Center);
        content.set_size_request(380, 280);
        sheet.body.append(&content);
        let countdown = ui::secondary("");
        countdown.set_xalign(0.5);
        let d = Rc::new(LoginDialog {
            sheet,
            storage_id,
            driver,
            config,
            session: RefCell::new(String::new()),
            step: RefCell::new(Value::Null),
            gen: Cell::new(0),
            content,
            countdown,
            input_form: RefCell::new(None),
            on_done,
            fixed: Cell::new(false),
            helper_pid: Default::default(),
        });
        ui::keep_alive(&d.sheet.win, d.clone());
        let w = Rc::downgrade(&d);
        d.sheet.ok.connect_clicked(move |_| {
            let Some(d) = w.upgrade() else { return };
            if d.step.borrow().s("kind") == "input" {
                d.submit_inputs();
            } else {
                d.start();
            }
        });
        let w = Rc::downgrade(&d);
        d.sheet.on_close(move || {
            if let Some(d) = w.upgrade() {
                d.stop();
            }
        });
        // 每秒更新倒计时
        let w = Rc::downgrade(&d);
        glib::timeout_add_local(Duration::from_secs(1), move || match w.upgrade() {
            Some(d) => {
                d.tick();
                glib::ControlFlow::Continue
            }
            None => glib::ControlFlow::Break,
        });
        d
    }

    fn stop(&self) {
        self.gen.set(self.gen.get() + 1);
        let pid = self.helper_pid.swap(0, std::sync::atomic::Ordering::SeqCst);
        if pid > 0 {
            // SAFETY: 只结束我们自己拉起的登录页辅助程序
            unsafe { libc::kill(pid, libc::SIGTERM) };
        }
    }

    fn client(&self) -> lemuni_kit::http::Client {
        // 有内嵌浏览器时声明能力，服务器才允许开始 webview 登录（docs/drivers.md §3.1）
        let mut c = state::api();
        if helper().is_some() {
            c.caps = "webview".into();
        }
        c
    }

    fn start(self: &Rc<Self>) {
        self.stop();
        let g = self.gen.get();
        self.render_loading();
        let me = self.clone();
        let (sid, driver, config, c) = (self.storage_id, self.driver.clone(), self.config.clone(), self.client());
        ui::spawn(async move {
            let r = match sid {
                // 编辑存储时表单里尚未保存的改动（例如换了登录方式）随请求带上，内核按它登录（form::login_accepts_config）
                Some(id) => api::call_with(c, "POST", format!("/storages/{id}/login/start"), vec![], Some(match config { Some(cfg) => json!({"config": cfg}), None => json!({}) }), 60).await,
                None => api::call_with(c, "POST", "/storages/login/start".into(), vec![], Some(json!({"driver": driver.unwrap_or_default(), "config": config.unwrap_or(json!({}))})), 60).await,
            };
            if me.gen.get() != g {
                return;
            }
            match r {
                Ok(v) => {
                    *me.session.borrow_mut() = v.s("session");
                    me.apply(v.at("step").clone());
                }
                Err(e) => me.render_error(&e.text()),
            }
        });
    }

    fn apply(self: &Rc<Self>, step: Value) {
        *self.step.borrow_mut() = step.clone();
        self.render();
        let kind = step.s("kind");
        if kind == "done" {
            self.stop();
            (self.on_done)(self.session.borrow().clone(), step.s("account"));
            if !self.fixed.get() {
                let s = self.sheet.clone();
                glib::timeout_add_local_once(Duration::from_millis(1200), move || s.close());
            }
            return;
        }
        if self.fixed.get() {
            return;
        }
        if kind == "qrcode" || kind == "url" {
            let g = self.gen.get();
            let w = Rc::downgrade(self);
            glib::timeout_add_local_once(Duration::from_secs_f64(form::poll_delay(step.at("poll_after"))), move || {
                if let Some(d) = w.upgrade() {
                    d.poll(g, None);
                }
            });
        }
        if kind == "webview" {
            self.launch_webview();
        }
    }

    fn poll(self: &Rc<Self>, g: u64, inputs: Option<Value>) {
        if g != self.gen.get() || self.session.borrow().is_empty() {
            return;
        }
        let me = self.clone();
        let body = json!({"session": self.session.borrow().clone(), "inputs": inputs.unwrap_or(json!({}))});
        let path = match self.storage_id {
            Some(id) => format!("/storages/{id}/login/poll"),
            None => "/storages/login/poll".into(),
        };
        let c = self.client();
        ui::spawn(async move {
            let r = api::call_with(c, "POST", path, vec![], Some(body), 60).await;
            if me.gen.get() != g {
                return;
            }
            match r {
                Ok(v) => me.apply(if v.has("step") { v.at("step").clone() } else { v }),
                // 通道抖动、限流时继续轮询（会话保留）
                Err(e) if e.is_channel() || matches!(e.code(), "unavailable" | "rate_limited") => {
                    let w = Rc::downgrade(&me);
                    glib::timeout_add_local_once(Duration::from_secs(3), move || {
                        if let Some(d) = w.upgrade() {
                            d.poll(g, None);
                        }
                    });
                }
                Err(e) => me.render_error(&e.text()),
            }
        });
    }

    fn submit_inputs(self: &Rc<Self>) {
        let Some(f) = self.input_form.borrow().clone() else { return };
        let mut m = serde_json::Map::new();
        for (k, v) in f.values() {
            m.insert(k, Value::String(lemuni_kit::json::as_text(&v)));
        }
        self.poll(self.gen.get(), Some(Value::Object(m)));
    }

    /// 打开内嵌官方登录页（辅助程序），拿到结果后提交一次 poll。
    fn launch_webview(self: &Rc<Self>) {
        let step = self.step.borrow().clone();
        let spec: Spec = serde_json::from_value(step.at("webview").clone()).unwrap_or_default();
        if let Err(e) = spec.validate() {
            self.render_error(&format!("{}（{e}）", tr("login.bad_spec")));
            return;
        }
        let Some(path) = helper() else {
            self.render_error(&tr("login.webview_missing"));
            return;
        };
        let g = self.gen.get();
        let me = self.clone();
        let input = json!({"spec": spec, "message": step.s("message"), "title": tr("storages.login_title")});
        let pid = self.helper_pid.clone();
        ui::spawn(async move {
            let out = gtk::gio::spawn_blocking(move || run_helper(path, input, pid)).await.unwrap_or_default();
            if me.gen.get() != g {
                return;
            }
            if out.ok {
                me.render_loading();
                me.poll(g, Some(webview::poll_inputs(&out)));
            } else {
                let msg = match out.reason.as_str() {
                    "timeout" => tr("login.webview_timeout"),
                    "load_failed" => tr_args("login.webview_load_failed", &[("e", out.message.clone())]),
                    "unavailable" | "bad_spec" => format!("{} {}", tr("login.webview_missing"), out.message),
                    _ => tr("login.webview_closed"),
                };
                me.render_webview_closed(&msg);
            }
        });
    }

    fn tick(&self) {
        let exp = fmt::parse_time(&self.step.borrow().s("expires_at"));
        match exp {
            Some(t) => {
                let s = (t - fmt::now()).max(0);
                self.countdown.set_text(&tr_args("storages.expires_in", &[("s", s.to_string())]));
            }
            None => self.countdown.set_text(""),
        }
    }

    fn clear(&self) {
        while let Some(c) = self.content.first_child() {
            self.content.remove(&c);
        }
        self.sheet.ok.set_label(&tr("storages.refresh_qr"));
        self.sheet.ok.set_visible(true);
    }

    fn msg(text: &str) -> gtk::Label {
        let l = ui::wrap(text);
        l.set_justify(gtk::Justification::Center);
        l.set_xalign(0.5);
        l.add_css_class("dim-label");
        l.set_max_width_chars(46);
        l
    }

    fn big_icon(name: &str, class: &str) -> gtk::Image {
        let i = ui::icon(name, 44);
        i.add_css_class(class);
        i
    }

    fn render_loading(&self) {
        self.clear();
        let sp = gtk::Spinner::new();
        sp.set_size_request(32, 32);
        sp.start();
        sp.set_vexpand(true);
        self.content.append(&sp);
    }

    fn render_error(&self, text: &str) {
        self.clear();
        self.content.append(&Self::big_icon("dialog-warning-symbolic", "warning"));
        self.content.append(&Self::msg(text));
    }

    fn render_webview_closed(self: &Rc<Self>, text: &str) {
        self.clear();
        self.content.append(&Self::big_icon("dialog-warning-symbolic", "warning"));
        self.content.append(&Self::msg(text));
        let w = Rc::downgrade(self);
        let again = ui::button(&tr("login.webview_reopen"), move || {
            if let Some(d) = w.upgrade() {
                d.render();
                d.launch_webview();
            }
        });
        again.set_halign(gtk::Align::Center);
        self.content.append(&again);
        self.sheet.ok.set_label(&tr("login.restart"));
    }

    fn render(self: &Rc<Self>) {
        self.clear();
        let step = self.step.borrow().clone();
        let message = step.s("message");
        match step.s("kind").as_str() {
            "qrcode" => {
                let qr = ui::qr_widget(&step.s("qr_content"), &step.s("qr_image"), 216);
                qr.set_halign(gtk::Align::Center);
                self.content.append(&qr);
                let scanned = step.s("status") == "scanned";
                let st = ui::label(&if scanned { tr("storages.scanned") } else { tr("storages.scan_hint") });
                st.set_xalign(0.5);
                st.add_css_class("heading");
                if scanned {
                    st.add_css_class("success");
                }
                self.content.append(&st);
                if !message.is_empty() {
                    self.content.append(&Self::msg(&message));
                }
                self.tick();
                self.content.append(&self.countdown);
            }
            "url" => {
                self.content.append(&Self::big_icon("send-to-symbolic", "accent"));
                let text = if message.is_empty() { tr("storages.open_url_hint") } else { message.clone() };
                self.content.append(&Self::msg(&text));
                let code = step.s("user_code");
                if !code.is_empty() {
                    let row = ui::hbox(6);
                    row.set_halign(gtk::Align::Center);
                    let l = gtk::Label::new(Some(&code));
                    l.add_css_class("title-1");
                    l.add_css_class("monospace");
                    l.set_selectable(true);
                    row.append(&l);
                    row.append(&ui::icon_button("edit-copy-symbolic", &tr("common.copy"), move || ui::copy_text(&code)));
                    self.content.append(&row);
                }
                let url = step.s("url");
                if url.starts_with("https://") || url.starts_with("http://") {
                    let b = ui::button_icon("web-browser-symbolic", &tr("storages.open_url"), move || ui::open_uri(&url));
                    b.set_halign(gtk::Align::Center);
                    self.content.append(&b);
                }
                self.tick();
                self.content.append(&self.countdown);
            }
            "input" => {
                if !message.is_empty() {
                    self.content.append(&Self::msg(&message));
                }
                // 需要先去某个页面拿 Cookie / 令牌时，步骤带 url：给一个「打开授权页」按钮
                let url = step.s("url");
                if url.starts_with("https://") || url.starts_with("http://") {
                    let b = ui::button_icon("web-browser-symbolic", &tr("login.open_auth_page"), move || ui::open_uri(&url));
                    b.set_halign(gtk::Align::Center);
                    self.content.append(&b);
                }
                let f = DriverForm::new(step.arr("fields"), &Value::Null);
                self.content.set_halign(gtk::Align::Fill);
                self.content.append(&f.widget);
                *self.input_form.borrow_mut() = Some(f);
                self.sheet.ok.set_label(&tr("common.continue"));
            }
            "webview" => {
                // 登录页在单独的窗口里：这里显示它打开的是哪个网站（域名与 HTTPS 状态），让用户确认是官方页面
                let spec: Spec = serde_json::from_value(step.at("webview").clone()).unwrap_or_default();
                let (secure, host) = webview::display_origin(&spec.url);
                self.content.append(&Self::big_icon("web-browser-symbolic", "accent"));
                let addr = ui::hbox(6);
                addr.add_css_class("lmd-addr");
                addr.set_halign(gtk::Align::Center);
                let lock = ui::icon(if secure { "channel-secure-symbolic" } else { "channel-insecure-symbolic" }, 14);
                lock.add_css_class(if secure { "success" } else { "error" });
                addr.append(&lock);
                addr.append(&ui::label(&host));
                self.content.append(&addr);
                let text = if message.is_empty() { tr("login.webview_hint") } else { message.clone() };
                self.content.append(&Self::msg(&text));
                let note = Self::msg(&tr("login.webview_note"));
                note.add_css_class("lmd-small");
                self.content.append(&note);
                self.tick();
                self.content.append(&self.countdown);
                self.sheet.ok.set_label(&tr("login.restart"));
            }
            "done" => {
                self.content.append(&Self::big_icon("emblem-ok-symbolic", "success"));
                let l = ui::label(&tr("storages.login_ok"));
                l.set_xalign(0.5);
                l.add_css_class("heading");
                self.content.append(&l);
                let account = step.s("account");
                if !account.is_empty() {
                    self.content.append(&Self::msg(&tr_args("storages.state_in_as", &[("account", account)])));
                }
                self.sheet.ok.set_visible(false);
            }
            k => {
                self.content.append(&Self::big_icon("dialog-warning-symbolic", "warning"));
                let text = if k == "expired" { tr("storages.qr_expired") } else if message.is_empty() { tr("storages.login_failed") } else { message };
                self.content.append(&Self::msg(&text));
            }
        }
    }
}
