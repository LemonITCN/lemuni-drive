//! 访问链接（docs/spec.md §8.5 第 4 条）：文件上「生成访问链接」、目录上「导出访问链接」两个对话框，
//! 以及文件菜单按驱动的链接能力（DriverInfo.links）决定出现哪些入口。
//!
//! 接口：POST /fs/public-link/info（域名、公共读、最长有效期、提示）、POST /fs/public-link（生成）、
//! POST /fs/public-link/export（流式文本，响应头 X-Lemuni-Truncated / X-Lemuni-Count）。

use std::cell::{Cell, RefCell};
use std::collections::{HashMap, HashSet};
use std::path::PathBuf;
use std::rc::Rc;
use std::time::Duration;

use gtk::glib;
use gtk::prelude::*;
use lemuni_kit::publink::{self, Caps, ExpiryCheck, Initial};
use lemuni_kit::{fmt, paths, prefs, strings, tr, tr_args, JsonExt};
use serde_json::{json, Value};

use crate::pages::icons;
use crate::state::{self, api};
use crate::ui::{self, Choice, Sheet};

// ---------- 菜单入口：驱动的链接能力 ----------

thread_local! {
    /// 远程服务器根目录的列表（服务器名 → 条目），用来查远程存储在服务器那边的驱动 ID。
    static REMOTE: RefCell<HashMap<String, Vec<Value>>> = RefCell::new(HashMap::new());
    static FETCHING: RefCell<HashSet<String>> = RefCell::new(HashSet::new());
}

/// 统一路径所在存储的驱动 ID：本机存储看根目录条目；远程服务器下的存储看服务器根目录列表里的 driver
/// （没取到时 None，并在后台取一次）。
fn driver_of(path: &str) -> Option<String> {
    let c = paths::components(path);
    let top = c.first()?;
    let e = state::root_entry(top)?;
    if e.s("kind") != "remote" {
        return Some(e.s("driver"));
    }
    let name = c.get(1)?;
    let found = REMOTE.with(|r| r.borrow().get(top.as_str()).map(|list| list.iter().find(|x| x.s("name") == *name).map(|x| x.s("driver"))));
    match found {
        Some(d) => d,
        None => {
            prefetch_remote(path);
            None
        }
    }
}

/// 进入远程服务器下的目录时预先取服务器根目录（右键菜单是同步建的，到时直接查）。
pub fn prefetch_remote(path: &str) {
    let c = paths::components(path);
    let Some(top) = c.first().cloned() else { return };
    if c.len() < 2 || state::root_entry(&top).is_none_or(|e| e.s("kind") != "remote") {
        return;
    }
    if REMOTE.with(|r| r.borrow().contains_key(&top)) || !FETCHING.with(|f| f.borrow_mut().insert(top.clone())) {
        return;
    }
    ui::spawn(async move {
        let r = api::get("/fs/list", vec![("path", Some(format!("/{top}"))), ("limit", Some("1000".into()))]).await;
        if let Ok(v) = r {
            REMOTE.with(|m| m.borrow_mut().insert(top.clone(), v.items()));
        }
        FETCHING.with(|f| f.borrow_mut().remove(&top));
    });
}

/// 路径所在存储的链接能力；查不到驱动时 None（菜单保持原来的行为：显示「分享…」）。
pub fn caps_for(path: &str) -> Option<Caps> {
    let drivers = state::drivers();
    if drivers.is_empty() {
        return None;
    }
    driver_of(path).map(|d| publink::caps(&drivers, &d))
}

/// 本机有没有声明了原生分享的存储（「我的分享」入口；不认识 links 的旧服务端不显示）。
pub fn has_share_storage() -> bool {
    let drivers = state::drivers();
    if !publink::table_knows_links(&drivers) {
        return false;
    }
    state::with(|s| s.root_entries.clone()).iter().any(|e| e.s("kind") == "storage" && publink::caps(&drivers, &e.s("driver")).share)
}

// ---------- 对话框 ----------

/// 「生成访问链接」（export=false，path 是文件）与「导出访问链接」（export=true，path 是目录）。
pub struct LinkDialog {
    pub sheet: Rc<Sheet>,
    path: String,
    export: bool,
    info: RefCell<Value>,
    max: Cell<i64>,
    domains: RefCell<Vec<Value>>,
    /// 因为域名不能签名而自动切到「不带签名」（换回能签名的域名时恢复）
    forced_unsigned: Cell<bool>,
    suppress: Cell<bool>,
    perm: gtk::Box,
    loading: gtk::Box,
    form: gtk::Grid,
    domain: Choice,
    domain_note: gtk::Box,
    signed: gtk::ToggleButton,
    unsigned: gtk::ToggleButton,
    signed_note: gtk::Box,
    exp_box: gtk::Box,
    expiry: Choice,
    custom_box: gtk::Box,
    custom_num: gtk::Entry,
    custom_unit: Choice,
    exp_err: gtk::Label,
    download: gtk::CheckButton,
    download_row: gtk::Box,
    format: Choice,
    recursive: gtk::CheckButton,
    result: gtk::Box,
    warn_private: gtk::Label,
    url: gtk::Entry,
    copy: gtk::Button,
    expires_label: gtk::Label,
    qr: gtk::Box,
    exported: gtk::Box,
    exported_text: gtk::Label,
    exported_file: Rc<RefCell<Option<PathBuf>>>,
    warnings: gtk::Box,
}

fn clear(b: &gtk::Box) {
    while let Some(c) = b.first_child() {
        b.remove(&c);
    }
}

impl LinkDialog {
    pub fn new(path: &str, export: bool) -> Rc<LinkDialog> {
        let (title, ok) = if export { (tr("publink.title_export"), tr("publink.export")) } else { (tr("publink.title_create"), tr("publink.generate")) };
        let sheet = Sheet::new(&title, &ok, 520);
        let name = paths::base(path);

        // 顶部：图标、文件名、权限标签
        let head = ui::hbox(12);
        head.append(&ui::icon(&icons::file(&json!({"name": name, "is_dir": export})), 32));
        let hv = ui::vbox(2);
        let n = ui::heading(&name);
        ui::ellipsize(&n);
        hv.append(&n);
        let sub = ui::secondary(&paths::parent(path));
        ui::ellipsize(&sub);
        hv.append(&sub);
        hv.set_hexpand(true);
        head.append(&hv);
        let perm = ui::hbox(2);
        perm.set_valign(gtk::Align::Center);
        head.append(&perm);
        sheet.body.append(&head);

        let loading = ui::hbox(8);
        let sp = gtk::Spinner::new();
        sp.start();
        loading.append(&sp);
        loading.append(&ui::secondary(&tr("publink.loading")));
        ui::margins(&loading, 8, 0, 8, 0);
        sheet.body.append(&loading);

        let f = ui::Form::new();
        // 域名
        let domain = Choice::new(&[], "");
        domain.widget.set_hexpand(true);
        let domain_note = ui::hbox(0);
        let drow = ui::hbox(4);
        drow.append(&domain.widget);
        drow.append(&domain_note);
        f.add(&tr("publink.domain"), &drow);
        // 链接类型（分段）
        let seg = ui::hbox(0);
        seg.add_css_class("lmd-seg");
        let signed = gtk::ToggleButton::with_label(&tr("publink.signed"));
        let unsigned = gtk::ToggleButton::with_label(&tr("publink.unsigned"));
        unsigned.set_group(Some(&signed));
        signed.set_active(true);
        seg.append(&signed);
        seg.append(&unsigned);
        let signed_note = ui::hbox(0);
        let trow = ui::hbox(4);
        trow.append(&seg);
        trow.append(&signed_note);
        f.add(&tr("publink.type"), &trow);
        // 有效期
        let expiry = Choice::new(&[], "");
        let custom_num = ui::entry("", "");
        custom_num.set_width_chars(6);
        custom_num.set_input_purpose(gtk::InputPurpose::Digits);
        let units: Vec<(String, String)> = publink::UNITS.iter().map(|(u, _, k)| (u.to_string(), tr(k))).collect();
        let custom_unit = Choice::new(&units, "h");
        let custom_box = ui::hbox(6);
        custom_box.append(&custom_num);
        custom_box.append(&custom_unit.widget);
        let exp_line = ui::hbox(8);
        exp_line.append(&expiry.widget);
        exp_line.append(&custom_box);
        let exp_err = ui::small("");
        exp_err.add_css_class("lmd-error-text");
        exp_err.set_visible(false);
        let exp_box = ui::vbox(4);
        exp_box.append(&exp_line);
        exp_box.append(&exp_err);
        f.add(&tr("publink.expires"), &exp_box);
        // 下载时作为附件
        let download = ui::check(&tr("publink.download"), false);
        let download_row = ui::with_info(&download, &tr("publink.download_info"));
        f.add_full(&download_row);
        // 导出：格式、包括子文件夹
        let format = Choice::of(&[("txt", tr("publink.format_txt")), ("csv", tr("publink.format_csv"))], "txt");
        let recursive = ui::check(&tr("publink.recursive"), true);
        if export {
            f.add(&tr("publink.format"), &format.widget);
            f.add_full(&recursive);
        }
        f.grid.set_visible(false);
        sheet.body.append(&f.grid);

        // 生成结果
        let result = ui::vbox(10);
        result.set_visible(false);
        result.append(&ui::separator());
        let warn_private = ui::wrap(&tr("publink.private_warn"));
        warn_private.add_css_class("lmd-note-warn");
        warn_private.set_visible(false);
        result.append(&warn_private);
        let url = gtk::Entry::new();
        url.set_editable(false);
        url.set_hexpand(true);
        url.add_css_class("monospace");
        let copy = ui::button_icon("edit-copy-symbolic", &tr("common.copy"), || {});
        let urow = ui::hbox(8);
        urow.append(&url);
        urow.append(&copy);
        result.append(&urow);
        let expires_label = ui::secondary("");
        result.append(&expires_label);
        let qr = ui::hbox(0);
        qr.set_halign(gtk::Align::Center);
        result.append(&qr);
        sheet.body.append(&result);

        // 导出结果
        let exported = ui::vbox(8);
        exported.set_visible(false);
        exported.append(&ui::separator());
        let exported_text = ui::wrap("");
        exported_text.set_selectable(true);
        exported.append(&exported_text);
        sheet.body.append(&exported);

        let warnings = ui::vbox(4);
        sheet.body.append(&warnings);
        sheet.ok.set_sensitive(false);

        let d = Rc::new(LinkDialog {
            sheet,
            path: path.to_string(),
            export,
            info: RefCell::new(Value::Null),
            max: Cell::new(0),
            domains: RefCell::new(Vec::new()),
            forced_unsigned: Cell::new(false),
            suppress: Cell::new(false),
            perm,
            loading,
            form: f.grid,
            domain,
            domain_note,
            signed,
            unsigned,
            signed_note,
            exp_box,
            expiry,
            custom_box,
            custom_num,
            custom_unit,
            exp_err,
            download,
            download_row,
            format,
            recursive,
            result,
            warn_private,
            url,
            copy,
            expires_label,
            qr,
            exported,
            exported_text,
            exported_file: Rc::new(RefCell::new(None)),
            warnings,
        });
        d.wire();
        d
    }

    fn wire(self: &Rc<Self>) {
        let w = Rc::downgrade(self);
        let changed = move || {
            if let Some(d) = w.upgrade() {
                d.options_changed();
            }
        };
        let c = changed.clone();
        let w = Rc::downgrade(self);
        self.domain.on_change(move |_| {
            if let Some(d) = w.upgrade() {
                if !d.suppress.get() {
                    d.domain_changed();
                }
            }
            c();
        });
        let c = changed.clone();
        self.signed.connect_toggled(move |b| {
            if b.is_active() {
                c();
            }
        });
        let w = Rc::downgrade(self);
        let c = changed.clone();
        self.unsigned.connect_toggled(move |b| {
            if b.is_active() {
                // 用户自己选了不带签名，不再自动切回
                if let Some(d) = w.upgrade() {
                    if !d.suppress.get() {
                        d.forced_unsigned.set(false);
                    }
                }
                c();
            }
        });
        let c = changed.clone();
        self.expiry.on_change(move |_| c());
        let c = changed.clone();
        self.custom_num.connect_changed(move |_| c());
        let c = changed.clone();
        self.custom_unit.on_change(move |_| c());
        let c = changed.clone();
        self.download.connect_toggled(move |_| c());
        let c = changed.clone();
        self.format.on_change(move |_| c());
        let c = changed;
        self.recursive.connect_toggled(move |_| c());
        let u = self.url.clone();
        self.copy.connect_clicked(move |b| {
            ui::copy_text(&u.text());
            if let Some(l) = b.child().and_then(|c| c.last_child()).and_downcast::<gtk::Label>() {
                l.set_text(&tr("publink.copied"));
                let l2 = l.clone();
                glib::timeout_add_local_once(Duration::from_millis(1500), move || l2.set_text(&tr("common.copy")));
            }
        });
        let w = Rc::downgrade(self);
        self.sheet.on_ok(move || {
            let w = w.clone();
            async move {
                if let Some(d) = w.upgrade() {
                    if d.export {
                        d.do_export().await;
                    } else {
                        d.do_generate().await;
                    }
                }
                false
            }
        });
    }

    /// 打开对话框并读取域名与权限。
    pub fn open(path: &str, export: bool) -> Rc<LinkDialog> {
        let d = LinkDialog::new(path, export);
        d.sheet.present();
        let w = Rc::downgrade(&d);
        let p = path.to_string();
        ui::spawn(async move {
            let r = api::post_t("/fs/public-link/info", json!({"path": p}), 60).await;
            let Some(d) = w.upgrade() else { return };
            match r {
                Ok(info) => d.apply_info(info),
                Err(e) => d.apply_error(&e.text()),
            }
        });
        d
    }

    pub fn apply_error(&self, text: &str) {
        self.loading.set_visible(false);
        self.sheet.show_error(text);
        self.sheet.ok.set_sensitive(false);
    }

    /// 填入 /fs/public-link/info 的结果。
    pub fn apply_info(self: &Rc<Self>, info: Value) {
        self.loading.set_visible(false);
        self.suppress.set(true);
        let public = publink::public_of(&info);
        // 权限标签
        clear(&self.perm);
        let (text, class) = match public {
            Some(true) => (tr("publink.public"), None),
            Some(false) => (tr("publink.private"), Some("warn")),
            None => (tr("publink.unknown"), Some("muted")),
        };
        let badge = gtk::Label::new(Some(&text));
        badge.add_css_class("lmd-badge");
        if let Some(c) = class {
            badge.add_css_class(c);
        }
        badge.set_valign(gtk::Align::Center);
        self.perm.append(&badge);
        if public.is_none() {
            self.perm.append(&ui::info(&tr("publink.unknown_info")));
        }
        // 域名
        let domains = info.arr("domains");
        let opts: Vec<(String, String)> = domains.iter().map(|d| (d.s("host"), publink::domain_label(d))).collect();
        self.domain.set_options(&opts, &publink::default_domain(&domains));
        *self.domains.borrow_mut() = domains.clone();
        // 有效期
        let max = info.i("max_expires_seconds");
        self.max.set(max);
        let mut eopts: Vec<(String, String)> = publink::presets(max).iter().map(|(s, k)| (s.to_string(), tr(k))).collect();
        eopts.push(("custom".into(), tr("publink.custom")));
        let saved = prefs::get("publink_expires").and_then(|v| v.as_i64());
        match publink::initial(saved, max) {
            Initial::Preset(s) => self.expiry.set_options(&eopts, &s.to_string()),
            Initial::Custom(n, u) => {
                self.expiry.set_options(&eopts, "custom");
                self.custom_num.set_text(&n.to_string());
                self.custom_unit.select(u);
            }
        }
        if self.custom_num.text().is_empty() {
            self.custom_num.set_text("1");
        }
        // 链接类型：公共读默认不带签名，私有读或未知默认带签名
        if publink::default_signed(public) {
            self.signed.set_active(true);
        } else {
            self.unsigned.set_active(true);
        }
        self.forced_unsigned.set(false);
        // 提示
        clear(&self.warnings);
        let (zh, en) = (info.arr("warnings"), info.arr("warnings_en"));
        let list = if strings::is_zh() || en.is_empty() { zh } else { en };
        for w in list {
            let l = ui::small(&lemuni_kit::json::as_text(&w));
            l.set_wrap(true);
            l.set_wrap_mode(gtk::pango::WrapMode::WordChar);
            l.set_max_width_chars(70);
            self.warnings.append(&l);
        }
        *self.info.borrow_mut() = info;
        self.suppress.set(false);
        self.domain_changed();
        self.form.set_visible(true);
        if domains.is_empty() {
            self.apply_error(&tr("publink.no_domains"));
        } else {
            self.sheet.ok.set_sensitive(true);
        }
        self.options_changed();
    }

    fn current_domain(&self) -> Option<Value> {
        let host = self.domain.value();
        self.domains.borrow().iter().find(|d| d.s("host") == host).cloned()
    }

    /// 换了域名：「i」里的说明、能不能签名。
    fn domain_changed(&self) {
        let d = self.current_domain().unwrap_or(Value::Null);
        clear(&self.domain_note);
        let note = lemuni_kit::bi(&d, "note", "note_en");
        if !note.trim().is_empty() {
            self.domain_note.append(&ui::info(&note));
        }
        clear(&self.signed_note);
        let signable = d.b("signable");
        self.signed.set_sensitive(signable);
        self.suppress.set(true);
        if !signable {
            self.signed_note.append(&ui::info(&tr("publink.unsignable")));
            if self.signed.is_active() {
                self.unsigned.set_active(true);
                self.forced_unsigned.set(true);
            }
        } else if self.forced_unsigned.get() {
            self.signed.set_active(true);
            self.forced_unsigned.set(false);
        }
        self.suppress.set(false);
    }

    /// 选项变了：有效期 / 附件只在带签名时可用，自定义框跟着「自定义」，已生成的结果作废（要重新点「生成」）。
    fn options_changed(&self) {
        let signed = self.signed.is_active();
        self.exp_box.set_sensitive(signed);
        self.download_row.set_sensitive(signed);
        self.custom_box.set_visible(self.expiry.value() == "custom");
        self.check_custom(false);
        if !self.suppress.get() {
            self.result.set_visible(false);
            self.exported.set_visible(false);
        }
    }

    /// 选中的有效期（秒）；自定义填得不对时 None。
    fn expires_seconds(&self) -> Option<i64> {
        let v = self.expiry.value();
        if v == "custom" {
            publink::custom_seconds(&self.custom_num.text(), &self.custom_unit.value())
        } else {
            v.parse().ok()
        }
    }

    /// 校验有效期：超上限时就地提示「最长 7 天」；strict 时空 / 不是正整数也提示。返回是否可用。
    fn check_custom(&self, strict: bool) -> bool {
        if !self.signed.is_active() {
            self.exp_err.set_visible(false);
            return true;
        }
        let max = self.max.get();
        let msg = match publink::check_expires(self.expires_seconds(), max) {
            ExpiryCheck::Ok => None,
            ExpiryCheck::TooLong => Some(tr_args("publink.too_long", &[("max", publink::duration_text(max))])),
            ExpiryCheck::Invalid if strict || !self.custom_num.text().trim().is_empty() => Some(tr("publink.invalid_expiry")),
            ExpiryCheck::Invalid => None,
        };
        self.exp_err.set_text(msg.as_deref().unwrap_or(""));
        self.exp_err.set_visible(msg.is_some());
        msg.is_none()
    }

    /// 请求体（生成与导出共用的部分）；有效期不对时 None。
    fn body(&self) -> Option<Value> {
        let signed = self.signed.is_active();
        let mut b = json!({"path": self.path, "domain": self.domain.value(), "signed": signed});
        if signed {
            if !self.check_custom(true) {
                return None;
            }
            let secs = self.expires_seconds()?;
            b["expires_seconds"] = json!(secs);
            b["download"] = json!(self.download.is_active());
        }
        Some(b)
    }

    fn remember(&self, b: &Value) {
        if b.b("signed") {
            prefs::set("publink_expires", json!(b.i("expires_seconds")));
        }
    }

    async fn do_generate(self: &Rc<Self>) {
        let Some(b) = self.body() else { return };
        match api::post_t("/fs/public-link", b.clone(), 60).await {
            Ok(r) => {
                self.remember(&b);
                self.apply_result(&r);
            }
            Err(e) => self.sheet.show_error(&e.text()),
        }
    }

    /// 显示生成的地址（自测也直接调用）。
    pub fn apply_result(&self, r: &Value) {
        let url = r.s("url");
        self.url.set_text(&url);
        let public = if r.at("public").is_boolean() { publink::public_of(r) } else { publink::public_of(&self.info.borrow()) };
        self.warn_private.set_visible(!r.b("signed") && public == Some(false));
        let exp = r.s("expires");
        self.expires_label.set_text(&if r.b("signed") && !exp.is_empty() { tr_args("publink.expires_at", &[("time", fmt::date(&exp))]) } else { tr("publink.permanent") });
        clear(&self.qr);
        if lemuni_kit::qr::encode(&url).is_some() {
            let q = ui::qr_widget(&url, "", 168);
            let frame = ui::hbox(0);
            frame.add_css_class("lmd-qr");
            frame.append(&q);
            self.qr.append(&frame);
        }
        self.result.set_visible(true);
        self.sheet.cancel.set_label(&tr("common.close"));
    }

    async fn do_export(self: &Rc<Self>) {
        let Some(mut b) = self.body() else { return };
        let format = self.format.value();
        b["format"] = json!(format);
        b["recursive"] = json!(self.recursive.is_active());
        let name = publink::export_filename(&self.path, &format);
        let Some(to) = save_dialog(&tr("publink.title_export"), &name).await else { return };
        let to2 = to.clone();
        let r = api::run(state::api(), move |c| c.post_to_file("/fs/public-link/export", b, &to2, Duration::from_secs(600), None)).await;
        match r {
            Ok(head) => {
                let count = head.header("x-lemuni-count").and_then(|v| v.parse::<i64>().ok()).unwrap_or(0);
                let truncated = head.header("x-lemuni-truncated").is_some_and(|v| v.eq_ignore_ascii_case("true"));
                let body = self.body().unwrap_or(Value::Null);
                self.remember(&body);
                self.apply_exported(count, truncated, &to);
            }
            Err(e) => self.sheet.show_error(&e.text()),
        }
    }

    /// 显示导出结果（自测也直接调用）。
    pub fn apply_exported(&self, count: i64, truncated: bool, file: &std::path::Path) {
        let mut text = tr_args("publink.exported", &[("n", count.to_string()), ("file", file.display().to_string())]);
        if truncated {
            text.push('\n');
            text.push_str(&tr_args("publink.truncated", &[("n", count.to_string())]));
        }
        self.exported_text.set_text(&text);
        if truncated {
            self.exported_text.add_css_class("lmd-note-warn");
        } else {
            self.exported_text.remove_css_class("lmd-note-warn");
        }
        *self.exported_file.borrow_mut() = Some(file.to_path_buf());
        // 「在文件夹中显示」只加一次
        if self.exported.last_child().is_some_and(|c| c.downcast_ref::<gtk::Button>().is_none()) {
            let f = self.exported_file.clone();
            let btn = ui::button_icon("folder-open-symbolic", &tr("publink.show_folder"), move || {
                if let Some(p) = f.borrow().clone() {
                    ui::open_path(p.parent().unwrap_or(&p));
                }
            });
            btn.set_halign(gtk::Align::Start);
            self.exported.append(&btn);
        }
        self.exported.set_visible(true);
        self.sheet.cancel.set_label(&tr("common.close"));
    }

    /// 自测：选一个域名（看不可签名时的样子）。
    pub fn select_domain(&self, host: &str) {
        self.domain.select(host);
    }

    /// 自测：选自定义有效期。
    pub fn set_custom(&self, num: &str, unit: &str) {
        self.expiry.select("custom");
        self.custom_num.set_text(num);
        self.custom_unit.select(unit);
        self.check_custom(true);
    }

    pub fn set_signed(&self, on: bool) {
        if on {
            self.signed.set_active(true);
        } else {
            self.unsigned.set_active(true);
        }
    }
}

/// 保存位置对话框；取消时 None。
async fn save_dialog(title: &str, name: &str) -> Option<PathBuf> {
    if state::selftest() {
        return None;
    }
    let d = gtk::FileChooserNative::new(Some(title), ui::parent_window().as_ref(), gtk::FileChooserAction::Save, Some(&tr("common.save")), Some(&tr("common.cancel")));
    d.set_modal(true);
    d.set_current_name(name);
    let (tx, rx) = async_channel::bounded::<Option<PathBuf>>(1);
    d.connect_response(move |d, r| {
        let p = if r == gtk::ResponseType::Accept { d.file().and_then(|f| f.path()) } else { None };
        let _ = tx.try_send(p);
    });
    d.show();
    let r = rx.recv().await.unwrap_or(None);
    drop(d);
    r
}
