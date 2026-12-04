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
        crate::login::LoginDialog::open(Some(s.i("id")), None, None, move |_| {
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
        let v = ui::vbox(0);
        ui::margin(&v, 4);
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
                    let (w, d2) = (Rc::downgrade(&self), d.clone());
                    ui::mi(&bi(d, "name", "name_en"), icons::driver(&d.s("id")), move || {
                        if let Some(p) = w.upgrade() {
                            p.edit(None, Some(d2.clone()));
                        }
                    })
                })
                .collect();
            let p2 = pop.clone();
            v.append(&ui::menu_box(&items, Rc::new(move || p2.popdown())));
        }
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
            if let Some(w) = crate::window::main() {
                if w.current_id() == "storages" {
                    w.refresh_header();
                }
            }
            me.base.show_empty(&rows, "drive-harddisk-symbolic", &tr("files.no_storages"), &tr("files.no_storages_detail"), None);
            Ok(())
        });
    }
}

// ---------- 驱动表单 ----------

/// 按 DriverInfo.Fields 通用渲染的表单（text / password / number / bool / select / textarea / path），show_if 联动，
/// 高级字段折叠，帮助文字进「i」气泡。存储编辑与登录的 input 步骤共用。
pub struct DriverForm {
    pub widget: gtk::Box,
    fields: Vec<Value>,
    pub values: Rc<RefCell<Values>>,
    rows: RefCell<BTreeMap<String, (gtk::Label, gtk::Widget)>>,
    on_change: RefCell<Option<Rc<dyn Fn()>>>,
}

impl DriverForm {
    pub fn new(fields: Vec<Value>, config: &Value, editing: bool, hide_from_auth: bool) -> Rc<DriverForm> {
        let values = Rc::new(RefCell::new(form::initial_values(&fields, config)));
        let main = ui::Form::new();
        let advf = ui::Form::new();
        let adv = gtk::Expander::new(Some(&tr("storages.advanced")));
        adv.set_child(Some(&advf.grid));
        let widget = ui::vbox(10);
        widget.append(&main.grid);
        let f = Rc::new(DriverForm { widget, fields: fields.clone(), values: values.clone(), rows: RefCell::new(BTreeMap::new()), on_change: RefCell::new(None) });
        let mut has_adv = false;
        for fd in &fields {
            if hide_from_auth && fd.b("from_auth") && !fd.b("secret") && fd.b("advanced") && !editing {
                continue;
            }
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
            let shown: gtk::Widget = if help.is_empty() { control.clone() } else { ui::with_info(&control, &help).upcast() };
            let target = if fd.b("advanced") {
                has_adv = true;
                &advf
            } else {
                &main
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

/// 新建 / 编辑存储。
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
    let fields = driver.arr("fields");
    let form_ = DriverForm::new(fields.clone(), &config, storage.is_some(), true);
    s.body.append(&form_.widget);
    let auth_session = Rc::new(RefCell::new(String::new()));
    let login_btn = ui::button_icon("dialog-password-symbolic", &tr("storages.scan_login"), || {});
    let auth_state = ui::label("");
    auth_state.add_css_class("success");
    let lrow = ui::hbox(8);
    lrow.append(&ui::spacer());
    lrow.append(&auth_state);
    lrow.append(&login_btn);
    s.body.append(&lrow);
    s.body.append(&ui::separator());
    let read_only = ui::check(&tr("storages.read_only"), storage.as_ref().is_some_and(|x| x.b("read_only")));
    let hidden_ai = ui::check(&tr("storages.hidden_ai"), storage.as_ref().is_some_and(|x| x.b("hidden_from_ai")));
    let disabled = ui::check(&tr("storages.disabled"), storage.as_ref().is_some_and(|x| x.b("disabled")));
    s.body.append(&ui::with_info(&read_only, &tr("storages.read_only_info")));
    s.body.append(&ui::with_info(&hidden_ai, &tr("storages.hidden_ai_info")));
    s.body.append(&disabled);

    let update_auth = {
        let (driver, f, login_btn, auth_state, auth_session, editing) = (driver.clone(), form_.clone(), login_btn.clone(), auth_state.clone(), auth_session.clone(), storage.is_some());
        Rc::new(move || {
            let vals = f.values();
            let needs = form::needs_interactive_auth(&driver, &vals);
            let webview = form::is_webview_mode(&driver, &vals);
            login_btn.set_visible(needs);
            let label = if webview {
                tr("storages.web_login")
            } else if editing {
                tr("storages.relogin")
            } else {
                tr("storages.scan_login")
            };
            if let Some(l) = login_btn.child().and_then(|c| c.last_child()).and_downcast::<gtk::Label>() {
                l.set_text(&label);
            }
            // 内嵌登录页需要辅助程序；没有时说明原因（docs/drivers.md §3.1）
            let has_helper = crate::login::helper().is_some();
            login_btn.set_sensitive(!webview || has_helper);
            let tip = tr("login.webview_missing");
            login_btn.set_tooltip_text(if webview && !has_helper { Some(tip.as_str()) } else { None });
            let done = if auth_session.borrow().is_empty() { String::new() } else { tr("storages.authorized") };
            auth_state.set_text(&done);
        })
    };
    let u = update_auth.clone();
    form_.set_on_change(move || u());
    update_auth();
    {
        let (driver, f, auth_session, auth_state, storage) = (driver.clone(), form_.clone(), auth_session.clone(), auth_state.clone(), storage.clone());
        login_btn.connect_clicked(move |_| {
            let cfg = form::auth_prefill(&driver.arr("fields"), &f.values());
            let (auth_session, auth_state, is_new) = (auth_session.clone(), auth_state.clone(), storage.is_none());
            crate::login::LoginDialog::open(storage.as_ref().map(|x| x.i("id")), if is_new { Some(driver.s("id")) } else { None }, if is_new { Some(cfg) } else { None }, move |session| {
                if is_new {
                    *auth_session.borrow_mut() = session;
                }
                auth_state.set_text(&tr("storages.authorized"));
            });
        });
    }
    let weak = Rc::downgrade(&s);
    let on_saved = Rc::new(on_saved);
    s.on_ok(move || {
        let weak = weak.clone();
        let (driver, storage, fields, on_saved) = (driver.clone(), storage.clone(), fields.clone(), on_saved.clone());
        let n = name.text().trim().to_string();
        let vals = form_.values();
        let session = auth_session.borrow().clone();
        let (ro, hai, dis) = (read_only.is_active(), hidden_ai.is_active(), disabled.is_active());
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
            if storage.is_none() && form::needs_interactive_auth(&driver, &vals) && session.is_empty() {
                s.show_error(&tr("storages.need_scan"));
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
