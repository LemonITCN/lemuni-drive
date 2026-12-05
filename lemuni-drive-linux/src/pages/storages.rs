//! 存储管理（对照 Web StoragesView）：驱动表单按 /drivers 的字段声明通用渲染（不为某个驱动写死字段），
//! 密钥字段只写不读，测试连接，扫码 / 内嵌官方登录页登录（login.rs），状态与重新登录。

use std::cell::RefCell;
use std::collections::BTreeMap;
use std::rc::Rc;

use gtk::prelude::*;
use lemuni_kit::form::{self, FieldError, Values};
use lemuni_kit::{bi, tr, tr_args, JsonExt};
use serde_json::{json, Value};

use super::{icons, Page, PageBase};
use crate::state::{self, api};
use crate::ui::{self, Choice, Col, Sheet, Table};

pub struct StoragesPage {
    base: PageBase,
    table: Rc<Table>,
}

pub fn driver_name(id: &str) -> String {
    state::driver(id).map(|d| bi(&d, "name", "name_en")).unwrap_or_else(|| id.to_string())
}

pub fn status_view(s: &Value) -> gtk::Widget {
    let msg = s.s("status_message");
    let (text, kind) = match s.s("status").as_str() {
        "ok" => (tr("storages.status_ok"), "ok"),
        "auth_expired" | "needs_login" => (tr("files.needs_login"), "warn"),
        "disabled" => (tr("files.status_disabled"), "muted"),
        _ => (if msg.is_empty() { tr("files.status_error") } else { msg.clone() }, "error"),
    };
    let v = ui::status(&text, kind);
    if !msg.is_empty() {
        v.set_tooltip_text(Some(&msg));
    }
    v.upcast()
}

impl StoragesPage {
    pub fn new() -> Rc<StoragesPage> {
        let table = Table::new(vec![
            Col::icon_text("name", &tr("storages.col_name"), 200, |s| icons::driver(&s.s("driver")).into(), |s| s.s("name")).sort_str(|s| s.s("name")),
            Col::text("driver", &tr("storages.col_driver"), 150, |s| driver_name(&s.s("driver"))).secondary().sort_str(|s| s.s("driver")),
            Col::widget("status", &tr("storages.col_status"), 220, status_view),
            Col::text("flags", &tr("storages.col_flags"), 0, |s| {
                let mut f = Vec::new();
                if s.b("read_only") {
                    f.push(tr("storages.read_only"));
                }
                if s.b("hidden_from_ai") {
                    f.push(tr("storages.hidden_ai"));
                }
                if s.i("remote_id") > 0 {
                    f.push(tr("storages.from_remote"));
                }
                f.join(" · ")
            })
            .secondary()
            .expand(),
            Col::text("perm", &tr("storages.col_perm"), 90, |s| tr(&format!("perm.{}", if s.s("my_perm").is_empty() { "none".into() } else { s.s("my_perm") }))).secondary(),
        ]);
        let page = Rc::new(StoragesPage { base: PageBase::new(&table.scroll), table });
        let w = Rc::downgrade(&page);
        *page.table.on_activate.borrow_mut() = Some(Rc::new(move |s| {
            if let Some(p) = w.upgrade() {
                p.edit(Some(s), None);
            }
        }));
        let w = Rc::downgrade(&page);
        *page.table.on_delete.borrow_mut() = Some(Rc::new(move |sel| {
            if let (Some(p), Some(s)) = (w.upgrade(), sel.first()) {
                p.remove(s.clone());
            }
        }));
        let w = Rc::downgrade(&page);
        *page.table.on_menu.borrow_mut() = Some(Rc::new(move |sel| {
            let (Some(p), Some(s)) = (w.upgrade(), sel.first().cloned()) else { return Vec::new() };
            let mut m = Vec::new();
            let path = format!("/{}", s.s("name"));
            m.push(ui::mi(&tr("storages.browse"), "folder-open-symbolic", move || crate::app::show_page("files", Some(path.clone()))));
            let (a, s1) = (p.clone(), s.clone());
            m.push(ui::mi(&tr("common.edit"), "document-edit-symbolic", move || a.edit(Some(s1.clone()), None)));
            let (a, s1) = (p.clone(), s.clone());
            m.push(ui::mi(&tr("storages.test"), "emblem-ok-symbolic", move || a.test(&s1)));
            if state::driver(&s.s("driver")).is_some_and(|d| !d.at("auth").arr("modes").is_empty()) {
                let (a, s1) = (p.clone(), s.clone());
                m.push(ui::mi(&tr("storages.relogin"), "dialog-password-symbolic", move || a.login(&s1)));
            }
            m.push(ui::sep());
            let (a, s1) = (p.clone(), s);
            m.push(ui::mi_danger(&tr("common.delete"), "user-trash-symbolic", move || a.remove(s1.clone())));
            m
        }));
        page
    }

    pub fn edit(self: &Rc<Self>, s: Option<Value>, driver: Option<Value>) {
        let Some(d) = driver.or_else(|| state::driver(&s.as_ref().map(|x| x.s("driver")).unwrap_or_default())) else { return };
        let w = Rc::downgrade(self);
        storage_editor(d, s, move || {
            if let Some(p) = w.upgrade() {
                p.clone().reload();
            }
            ui::spawn(state::refresh_root());
        });
    }

    fn test(self: &Rc<Self>, s: &Value) {
        let (id, me) = (s.i("id"), self.clone());
        ui::spawn(async move {
            match api::post_t(&format!("/storages/{id}/test"), json!({}), 60).await {
                Ok(r) => ui::alert(&tr("storages.test_ok"), &r.s("message")).await,
                Err(e) => ui::error_titled(&tr("storages.test_failed"), &e).await,
            }
            me.reload();
        });
    }

    fn login(self: &Rc<Self>, s: &Value) {
        let w = Rc::downgrade(self);
        crate::login::LoginDialog::open(Some(s.i("id")), None, None, move |_, _| {
            if let Some(p) = w.upgrade() {
                p.reload();
            }
            ui::spawn(state::refresh_root());
        });
    }

    fn remove(self: &Rc<Self>, s: Value) {
        let me = self.clone();
        ui::spawn(async move {
            if !ui::confirm(&tr_args("storages.delete_title", &[("name", s.s("name"))]), &tr("storages.delete_detail"), &tr("common.delete"), true).await {
                return;
            }
            let id = s.i("id");
            let m2 = me.clone();
            super::run_op(
                async move {
                    api::delete(&format!("/storages/{id}"), vec![]).await?;
                    state::refresh_root().await;
                    Ok(())
                },
                move || m2.clone().reload(),
            );
        });
    }
}

impl Page for StoragesPage {
    fn id(&self) -> &'static str {
        "storages"
    }
    fn base(&self) -> &PageBase {
        &self.base
    }
    fn actions(self: Rc<Self>) -> Vec<gtk::Widget> {
        // 「添加存储」：按驱动分组的菜单
        let add = gtk::MenuButton::new();
        add.set_icon_name("list-add-symbolic");
        add.add_css_class("flat");
        add.set_tooltip_text(Some(&tr("storages.add")));
        let pop = gtk::Popover::new();
        let w = Rc::downgrade(&self);
        let p2 = pop.clone();
        let v = driver_picker(
            Rc::new(move |d: Value| {
                if let Some(p) = w.upgrade() {
                    p.edit(None, Some(d));
                }
            }),
            Rc::new(move || p2.popdown()),
        );
        ui::margin(&v, 4);
        pop.set_child(Some(&v));
        add.set_popover(Some(&pop));
        vec![super::refresh_button(&self), add.upcast()]
    }
    fn reload(self: Rc<Self>) {
        let me = self.clone();
        self.base.load(super::retry(&self), async move {
            if state::drivers().is_empty() {
                state::load_drivers().await;
            }
            let r = api::get("/storages", vec![]).await?;
            let rows = r.items();
            me.table.set_rows(rows.clone());
            crate::settings_window::refresh_header_of("storages");
            me.base.show_empty(&rows, "drive-harddisk-symbolic", &tr("files.no_storages"), &tr("files.no_storages_detail"), None);
            Ok(())
        });
    }
}

// ---------- 驱动表单 ----------

/// 按 DriverInfo.Fields 通用渲染的表单（text / password / number / bool / select / textarea / path），show_if 联动，
/// 高级字段折叠，帮助文字进「i」气泡（没有说明的字段不显示「i」）。存储编辑与登录的 input 步骤共用。
/// 存储编辑时 from_auth 字段已由 form::editor_fields 去掉（docs/drivers.md §3.3）。
pub struct DriverForm {
    pub widget: gtk::Box,
    fields: Vec<Value>,
    pub values: Rc<RefCell<Values>>,
    rows: RefCell<BTreeMap<String, (gtk::Label, gtk::Widget)>>,
    main: ui::Form,
    on_change: RefCell<Option<Rc<dyn Fn()>>>,
}

impl DriverForm {
    pub fn new(fields: Vec<Value>, config: &Value) -> Rc<DriverForm> {
        Self::with_trailing(fields, config, None)
    }

    /// trailing：放在某个字段控件右边（同一行）的控件，例如登录方式下拉右边的登录按钮与状态（docs/desktop.md §6.1.1）。
    pub fn with_trailing(fields: Vec<Value>, config: &Value, trailing: Option<(String, gtk::Widget)>) -> Rc<DriverForm> {
        let values = Rc::new(RefCell::new(form::initial_values(&fields, config)));
        let advf = ui::Form::new();
        let adv = gtk::Expander::new(Some(&tr("storages.advanced")));
        adv.set_child(Some(&advf.grid));
        let widget = ui::vbox(10);
        let f = Rc::new(DriverForm { widget, fields: fields.clone(), values: values.clone(), rows: RefCell::new(BTreeMap::new()), main: ui::Form::new(), on_change: RefCell::new(None) });
        f.widget.append(&f.main.grid);
        let mut has_adv = false;
        for fd in &fields {
            let key = fd.s("key");
            let req = if fd.b("required") { " *" } else { "" };
            let help = if !lemuni_kit::strings::is_zh() && !fd.s("help_en").is_empty() { fd.s("help_en") } else { fd.s("help") };
            let cur = values.borrow().get(&key).cloned().unwrap_or(Value::Null);
            let weak = Rc::downgrade(&f);
            let set = {
                let (values, key) = (values.clone(), key.clone());
                move |v: Value, refresh: bool| {
                    values.borrow_mut().insert(key.clone(), v);
                    if refresh {
                        if let Some(f) = weak.upgrade() {
                            f.refresh();
                            let cb = f.on_change.borrow().clone();
                            if let Some(cb) = cb {
                                cb();
                            }
                        }
                    }
                }
            };
            let control: gtk::Widget = match fd.s("type").as_str() {
                "bool" => {
                    let c = gtk::CheckButton::new();
                    c.set_active(lemuni_kit::json::as_bool(&cur));
                    c.connect_toggled(move |c| set(Value::Bool(c.is_active()), true));
                    c.upcast()
                }
                "select" => {
                    let opts: Vec<(String, String)> = fd.arr("options").iter().map(|o| (o.s("value"), bi(o, "label", "label_en"))).collect();
                    let ch = Choice::new(&opts, &lemuni_kit::json::as_text(&cur));
                    ch.on_change(move |v| set(Value::String(v), true));
                    ch.widget.upcast()
                }
                "textarea" => {
                    let ta = ui::TextArea::new(if fd.b("secret") { "" } else { cur.as_str().unwrap_or("") }, 70, true);
                    ta.scroll.set_size_request(320, -1);
                    ta.view.buffer().connect_changed(move |b| set(Value::String(b.text(&b.start_iter(), &b.end_iter(), false).to_string()), false));
                    ta.scroll.upcast()
                }
                _ => {
                    let secret = fd.b("secret") || fd.s("type") == "password";
                    let mut ph = fd.s("placeholder");
                    if secret && form::is_secret_set(config.at(&key)) {
                        ph = tr("storages.secret_set");
                    }
                    if secret {
                        let e = ui::password(&ph);
                        e.set_size_request(320, -1);
                        e.connect_changed(move |e| set(Value::String(e.text().to_string()), false));
                        e.upcast()
                    } else {
                        let e = ui::entry(&if cur.is_null() { String::new() } else { lemuni_kit::json::as_text(&cur) }, &ph);
                        e.set_size_request(320, -1);
                        e.connect_changed(move |e| set(Value::String(e.text().to_string()), false));
                        e.upcast()
                    }
                }
            };
            let extra = trailing.as_ref().filter(|(k, _)| *k == key).map(|(_, w)| w.clone());
            let shown: gtk::Widget = if help.trim().is_empty() && extra.is_none() {
                control.clone()
            } else {
                let h = ui::with_info(&control, &help);
                if let Some(w) = extra {
                    h.set_spacing(8);
                    h.append(&w);
                }
                h.upcast()
            };
            let target = if fd.b("advanced") {
                has_adv = true;
                &advf
            } else {
                &f.main
            };
            let label = target.add(&format!("{}{req}", bi(fd, "label", "label_en")), &shown);
            f.rows.borrow_mut().insert(key, (label, shown));
        }
        if has_adv {
            f.widget.append(&adv);
        }
        f.refresh();
        f
    }

    /// 在主表单末尾加一行（不属于驱动字段，例如只有一种登录方式时的登录行）。
    pub fn add_row(&self, label: &str, w: &impl IsA<gtk::Widget>) -> gtk::Label {
        self.main.add(label, w)
    }

    pub fn set_on_change(&self, cb: impl Fn() + 'static) {
        *self.on_change.borrow_mut() = Some(Rc::new(cb));
    }

    /// 按 show_if 显示 / 隐藏行。
    pub fn refresh(&self) {
        let values = self.values.borrow().clone();
        for fd in &self.fields {
            if let Some((l, w)) = self.rows.borrow().get(&fd.s("key")) {
                let vis = form::visible(fd, &values, &self.fields);
                l.set_visible(vis);
                w.set_visible(vis);
            }
        }
    }

    pub fn values(&self) -> Values {
        self.values.borrow().clone()
    }
}

fn field_error_text(fields: &[Value], errors: &BTreeMap<String, FieldError>) -> String {
    let Some((k, e)) = errors.iter().next() else { return String::new() };
    let label = fields.iter().find(|f| f.s("key") == *k).map(|f| bi(f, "label", "label_en")).unwrap_or_else(|| k.clone());
    tr_args(&format!("storages.field_error.{}", e.key()), &[("field", label)])
}

fn login_icon(kind: &str) -> &'static str {
    match kind {
        "webview" => "web-browser-symbolic",
        "cookie" | "token" => "edit-paste-symbolic",
        _ => "dialog-password-symbolic",
    }
}

/// 存储表单里的登录按钮与状态（docs/desktop.md §6.1.1）。
struct LoginRow {
    widget: gtk::Box,
    button: gtk::Button,
    icon: gtk::Image,
    text: gtk::Label,
    state: gtk::Label,
}

impl LoginRow {
    fn new() -> LoginRow {
        let button = gtk::Button::new();
        let h = ui::hbox(6);
        let icon = ui::icon("dialog-password-symbolic", 16);
        let text = gtk::Label::new(None);
        h.append(&icon);
        h.append(&text);
        button.set_child(Some(&h));
        button.set_valign(gtk::Align::Center);
        let state = ui::label("");
        ui::ellipsize(&state);
        state.set_max_width_chars(28);
        state.set_valign(gtk::Align::Center);
        let widget = ui::hbox(8);
        widget.append(&button);
        widget.append(&state);
        LoginRow { widget, button, icon, text, state }
    }

    fn set_state(&self, text: &str, class: &str) {
        for c in ["success", "warning", "dim-label"] {
            self.state.remove_css_class(c);
        }
        self.state.add_css_class(class);
        self.state.set_text(text);
        self.state.set_tooltip_text(Some(text));
    }
}

/// 新建 / 编辑存储。登录方式下拉右边是登录按钮（文字随方式变化）与状态；from_auth 字段不画输入框；
/// 粘贴 Cookie / 令牌在点按钮后的登录步骤里粘贴；没有内嵌浏览器时不列出官方登录页方式。
pub fn storage_editor(driver: Value, storage: Option<Value>, on_saved: impl Fn() + 'static) -> Rc<Sheet> {
    let title = match &storage {
        None => tr_args("storages.add_title", &[("driver", bi(&driver, "name", "name_en"))]),
        Some(s) => tr_args("storages.edit_title", &[("name", s.s("name"))]),
    };
    let s = Sheet::new(&title, &tr("common.save"), 600);
    let head = ui::hbox(8);
    head.append(&ui::icon(icons::driver(&driver.s("id")), 22));
    head.append(&ui::heading(&bi(&driver, "name", "name_en")));
    s.body.append(&head);
    let name = ui::entry(&storage.as_ref().map(|x| x.s("name")).unwrap_or_default(), &tr("storages.name_ph"));
    name.set_size_request(320, -1);
    let nf = ui::Form::new();
    nf.add(&tr("storages.col_name"), &ui::with_info(&name, &tr("storages.name_info")));
    s.body.append(&nf.grid);
    let config = storage.as_ref().map(|x| x.at("config").clone()).unwrap_or(Value::Null);
    let editing = storage.is_some();
    let saved_mode = if editing { form::current_mode(&driver, &form::initial_values(&driver.arr("fields"), &config)) } else { String::new() };
    let fields = form::editor_fields(&driver, crate::login::helper().is_some(), &saved_mode);
    let interactive = !driver.at("auth").arr("modes").is_empty();
    let mode_field = driver.at("auth").s("mode_field");
    let row = Rc::new(LoginRow::new());
    let inline = interactive && !mode_field.is_empty() && fields.iter().any(|f| f.s("key") == mode_field);
    let form_ = DriverForm::with_trailing(fields.clone(), &config, if inline { Some((mode_field.clone(), row.widget.clone().upcast())) } else { None });
    if interactive && !inline {
        form_.add_row(&tr("storages.login_row"), &row.widget);
    }
    s.body.append(&form_.widget);
    s.body.append(&ui::separator());
    let read_only = ui::check(&tr("storages.read_only"), storage.as_ref().is_some_and(|x| x.b("read_only")));
    let hidden_ai = ui::check(&tr("storages.hidden_ai"), storage.as_ref().is_some_and(|x| x.b("hidden_from_ai")));
    let disabled = ui::check(&tr("storages.disabled"), storage.as_ref().is_some_and(|x| x.b("disabled")));
    s.body.append(&ui::with_info(&read_only, &tr("storages.read_only_info")));
    s.body.append(&ui::with_info(&hidden_ai, &tr("storages.hidden_ai_info")));
    s.body.append(&disabled);

    // 新建时登录完成拿到的会话 ID；本对话框里登录完成后的账号显示名（None 表示还没在这里登录过）
    let auth_session = Rc::new(RefCell::new(String::new()));
    let done_account: Rc<RefCell<Option<String>>> = Rc::new(RefCell::new(None));
    let saved_account = form::saved_account(&driver, &config);
    let saved_status = storage.as_ref().map(|x| x.s("status")).unwrap_or_default();
    let update_auth: Rc<dyn Fn()> = {
        let (driver, f, row, done_account, saved_mode) = (driver.clone(), form_.clone(), row.clone(), done_account.clone(), saved_mode.clone());
        Rc::new(move || {
            let vals = f.values();
            let needs = form::needs_interactive_auth(&driver, &vals);
            row.widget.set_visible(needs);
            if !needs {
                return;
            }
            let mode = form::current_mode(&driver, &vals);
            let kind = form::login_kind(&driver, &mode);
            row.text.set_text(&tr(&format!("storages.btn.{kind}")));
            row.icon.set_icon_name(Some(login_icon(kind)));
            // 内核支持 login/start 带未保存的配置时，换了登录方式也可以直接登录
            let mode_changed = editing && mode != saved_mode && !form::login_accepts_config(&driver);
            let has_helper = kind != "webview" || crate::login::helper().is_some();
            row.button.set_sensitive(has_helper && !mode_changed);
            let tip = if !has_helper {
                tr("login.webview_missing")
            } else if mode_changed {
                tr("storages.login_after_save_info")
            } else {
                String::new()
            };
            row.button.set_tooltip_text(if tip.is_empty() { None } else { Some(tip.as_str()) });
            let signed_in = |acc: &str| if acc.is_empty() { tr("storages.state_in") } else { tr_args("storages.state_in_as", &[("account", acc.to_string())]) };
            if let Some(acc) = done_account.borrow().clone() {
                row.set_state(&signed_in(&acc), "success");
            } else if mode_changed {
                row.set_state(&tr("storages.login_after_save"), "dim-label");
            } else if editing {
                if matches!(saved_status.as_str(), "auth_expired" | "needs_login") {
                    row.set_state(&tr("storages.state_expired"), "warning");
                } else {
                    row.set_state(&signed_in(&saved_account), "success");
                }
            } else {
                row.set_state(&tr("storages.state_none"), "dim-label");
            }
        })
    };
    let u = update_auth.clone();
    form_.set_on_change(move || u());
    update_auth();
    {
        let (driver, f, auth_session, done_account, storage, update_auth) = (driver.clone(), form_.clone(), auth_session.clone(), done_account.clone(), storage.clone(), update_auth.clone());
        row.button.connect_clicked(move |_| {
            let cfg = form::auth_prefill(&driver.arr("fields"), &f.values());
            let (auth_session, done_account, update_auth, is_new) = (auth_session.clone(), done_account.clone(), update_auth.clone(), storage.is_none());
            let pass_cfg = is_new || form::login_accepts_config(&driver);
            crate::login::LoginDialog::open(storage.as_ref().map(|x| x.i("id")), if is_new { Some(driver.s("id")) } else { None }, if pass_cfg { Some(cfg) } else { None }, move |session, account| {
                if is_new {
                    *auth_session.borrow_mut() = session;
                } else {
                    // 已有存储：登录结果已由后台服务保存
                    ui::spawn(state::refresh_root());
                }
                *done_account.borrow_mut() = Some(account);
                update_auth();
            });
        });
    }
    let weak = Rc::downgrade(&s);
    let on_saved = Rc::new(on_saved);
    s.on_ok(move || {
        let weak = weak.clone();
        let (driver, storage, fields, on_saved, saved_mode) = (driver.clone(), storage.clone(), fields.clone(), on_saved.clone(), saved_mode.clone());
        let logged_in_here = done_account.borrow().is_some();
        let n = name.text().trim().to_string();
        let vals = form_.values();
        let session = auth_session.borrow().clone();
        let (ro, hai, dis) = (read_only.is_active(), hidden_ai.is_active(), disabled.is_active());
        let label_now = row.text.text().to_string();
        async move {
            let Some(s) = weak.upgrade() else { return true };
            if !form::valid_storage_name(&n) {
                s.show_error(&tr("storages.bad_name"));
                return false;
            }
            let original = storage.as_ref().map(|x| x.at("config").clone()).unwrap_or(Value::Null);
            let (config, errors) = form::build(&fields, &vals, storage.is_some(), &original, !session.is_empty() || storage.is_some());
            if !errors.is_empty() {
                s.show_error(&field_error_text(&fields, &errors));
                return false;
            }
            let needs = form::needs_interactive_auth(&driver, &vals);
            if storage.is_none() && needs && session.is_empty() {
                s.show_error(&tr_args("storages.need_login", &[("button", label_now)]));
                return false;
            }
            let mut b = json!({"name": n, "config": config, "read_only": ro, "hidden_from_ai": hai, "disabled": dis});
            let r = match &storage {
                Some(st) => api::patch(&format!("/storages/{}", st.i("id")), b).await,
                None => {
                    b["driver"] = json!(driver.s("id"));
                    if !session.is_empty() {
                        b["auth_session"] = json!(session);
                    }
                    api::post_t("/storages", b, 60).await
                }
            };
            match r {
                Ok(_) => {
                    on_saved();
                    // 编辑时换了登录方式：保存后接着用新方式登录
                    if let Some(st) = &storage {
                        if needs && form::current_mode(&driver, &vals) != saved_mode && !logged_in_here {
                            // 等这个表单关掉再开（对话框随父窗口一起销毁）
                            let id = st.i("id");
                            gtk::glib::timeout_add_local_once(std::time::Duration::from_millis(200), move || {
                                crate::login::LoginDialog::open(Some(id), None, None, |_, _| ui::spawn(state::refresh_root()));
                            });
                        }
                    }
                    true
                }
                Err(e) => {
                    s.show_error(&e.text());
                    false
                }
            }
        }
    });
    s.present();
    s
}

/// 选驱动再打开「添加存储」（侧栏「添加存储…」与设置窗口共用）。
pub fn driver_picker(on_pick: Rc<dyn Fn(Value)>, close: Rc<dyn Fn()>) -> gtk::Box {
    let v = ui::vbox(0);
    let drivers: Vec<Value> = state::drivers().into_iter().filter(|d| !d.b("hidden") && d.s("group") != "lemuni").collect();
    let mut first = true;
    for g in ["netdisk", "object", "protocol", "local"] {
        let ds: Vec<&Value> = drivers.iter().filter(|d| d.s("group") == g).collect();
        if ds.is_empty() {
            continue;
        }
        if !first {
            v.append(&ui::separator());
        }
        first = false;
        let h = ui::small(&tr(&format!("drivers.group.{g}")));
        ui::margins(&h, 6, 8, 2, 8);
        v.append(&h);
        let items: Vec<ui::MenuItem> = ds
            .into_iter()
            .map(|d| {
                let (pick, d2) = (on_pick.clone(), d.clone());
                ui::mi(&bi(d, "name", "name_en"), icons::driver(&d.s("id")), move || pick(d2.clone()))
            })
            .collect();
        v.append(&ui::menu_box(&items, close.clone()));
    }
    v
}

/// 「添加存储…」：先选类型，再打开存储表单；保存后刷新侧栏与设置窗口的存储页。
pub fn add_storage_dialog() {
    ui::spawn(async move {
        if state::drivers().is_empty() {
            state::load_drivers().await;
        }
        let s = Sheet::new(&tr("storages.add"), "", 380);
        s.ok.set_visible(false);
        let win = s.win.clone();
        let picker = driver_picker(
            Rc::new(|d: Value| {
                storage_editor(d, None, || {
                    ui::spawn(state::refresh_root());
                    crate::settings_window::reload_page("storages");
                });
            }),
            Rc::new(move || win.close()),
        );
        let sw = gtk::ScrolledWindow::builder().hscrollbar_policy(gtk::PolicyType::Never).propagate_natural_height(true).max_content_height(520).child(&picker).build();
        s.body.append(&sw);
        s.present();
    });
}

/// 按名字找到存储后重新登录 / 编辑（侧栏右键与文件页用）。
pub fn relogin_by_name(name: String) {
    ui::spawn(async move {
        let Ok(r) = api::get("/storages", vec![]).await else { return };
        if let Some(st) = r.items().into_iter().find(|x| x.s("name") == name) {
            crate::login::LoginDialog::open(Some(st.i("id")), None, None, |_, _| {
                ui::spawn(state::refresh_root());
                crate::settings_window::reload_page("storages");
            });
        }
    });
}

pub fn edit_by_name(name: String) {
    ui::spawn(async move {
        if state::drivers().is_empty() {
            state::load_drivers().await;
        }
        let Ok(r) = api::get("/storages", vec![]).await else { return };
        if let Some(st) = r.items().into_iter().find(|x| x.s("name") == name) {
            if let Some(d) = state::driver(&st.s("driver")) {
                storage_editor(d, Some(st), || {
                    ui::spawn(state::refresh_root());
                    crate::settings_window::reload_page("storages");
                });
            }
        }
    });
}
