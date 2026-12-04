//! 账号与授权（对照 Web admin/UsersView）：新建、停用、重置密码 / 两步验证、解锁、按存储授权（read / write / delete / manage + 子目录）。

use std::cell::RefCell;
use std::rc::Rc;

use gtk::prelude::*;
use lemuni_kit::{fmt, tr, tr_args, JsonExt};
use serde_json::{json, Value};

use super::{Page, PageBase};
use crate::state::api;
use crate::ui::{self, Choice, Col, Sheet, Table};

pub struct UsersPage {
    base: PageBase,
    table: Rc<Table>,
}

impl UsersPage {
    pub fn new() -> Rc<UsersPage> {
        let table = Table::new(vec![
            Col::icon_text("username", &tr("users.col_username"), 170, |u| if u.b("is_admin") { "security-high-symbolic".into() } else { "avatar-default-symbolic".into() }, |u| u.s("username"))
                .sort_str(|u| u.s("username")),
            Col::text("display", &tr("users.col_display"), 150, |u| u.s("display_name")).secondary(),
            Col::text("role", &tr("users.col_role"), 100, |u| if u.b("is_admin") { tr("users.admin") } else { tr("users.member") }).secondary(),
            Col::text("totp", &tr("users.col_totp"), 100, |u| if u.b("totp_enabled") { tr("users.totp_on") } else { tr("users.totp_off") })
                .secondary()
                .tint(|u| (!u.b("totp_enabled")).then_some("warning")),
            Col::widget("state", &tr("transfers.col_state"), 110, |u| {
                let locked = u.b("locked") || fmt::parse_time(&u.s("locked_until")).is_some_and(|t| t > fmt::now());
                if u.b("disabled") {
                    ui::status(&tr("users.disabled"), "muted").upcast()
                } else if locked {
                    ui::status(&tr("users.locked"), "error").upcast()
                } else {
                    ui::status(&tr("users.active"), "ok").upcast()
                }
            }),
            Col::text("last", &tr("users.col_last"), 0, |u| fmt::date(&if u.s("last_login_at").is_empty() { u.s("last_login") } else { u.s("last_login_at") })).secondary().expand(),
        ]);
        let header = super::header_row();
        header.append(&ui::secondary(&tr("users.hint")));
        header.append(&ui::info(&tr("users.info")));
        let content = super::layout(Some(&header), &table.scroll, None);
        let page = Rc::new(UsersPage { base: PageBase::new(&content), table });
        *page.table.on_activate.borrow_mut() = Some(Rc::new(|u| {
            user_grants(&u);
        }));
        let w = Rc::downgrade(&page);
        *page.table.on_menu.borrow_mut() = Some(Rc::new(move |sel| {
            let (Some(p), Some(u)) = (w.upgrade(), sel.first().cloned()) else { return Vec::new() };
            let id = u.i("id");
            let refresh = {
                let p = p.clone();
                move || p.clone().reload()
            };
            let mut m = Vec::new();
            let u1 = u.clone();
            m.push(ui::mi(&tr("users.grants"), "security-medium-symbolic", move || {
                user_grants(&u1);
            }));
            let (r, dis) = (refresh.clone(), u.b("disabled"));
            m.push(ui::mi(&if dis { tr("users.enable") } else { tr("users.disable") }, "system-lock-screen-symbolic", move || {
                let r = r.clone();
                super::run_op(async move { api::patch(&format!("/admin/users/{id}"), json!({"disabled": !dis})).await.map(|_| ()) }, r);
            }));
            let r = refresh.clone();
            m.push(ui::mi(&tr("users.reset_password"), "dialog-password-symbolic", move || {
                let r = r.clone();
                ui::spawn(async move {
                    let Some(pw) = ui::prompt(&tr("users.reset_password"), &tr("users.password_rule"), "", &tr("common.save"), true).await else { return };
                    if pw.is_empty() {
                        return;
                    }
                    super::run_op(async move { api::post(&format!("/admin/users/{id}/reset-password"), json!({"password": pw})).await.map(|_| ()) }, r);
                });
            }));
            let r = refresh.clone();
            m.push(ui::mi(&tr("users.reset_totp"), "view-refresh-symbolic", move || {
                let r = r.clone();
                ui::spawn(async move {
                    if ui::confirm(&tr("users.reset_totp"), &tr("users.reset_totp_confirm"), &tr("common.ok"), false).await {
                        super::run_op(async move { api::post(&format!("/admin/users/{id}/reset-totp"), json!({})).await.map(|_| ()) }, r);
                    }
                });
            }));
            let r = refresh.clone();
            m.push(ui::mi(&tr("users.unlock"), "changes-allow-symbolic", move || {
                let r = r.clone();
                super::run_op(async move { api::post(&format!("/admin/users/{id}/unlock"), json!({})).await.map(|_| ()) }, r);
            }));
            m.push(ui::sep());
            let (r, name) = (refresh.clone(), u.s("username"));
            m.push(ui::mi_danger(&tr("common.delete"), "user-trash-symbolic", move || {
                let (r, name) = (r.clone(), name.clone());
                ui::spawn(async move {
                    if ui::confirm(&tr_args("users.delete_title", &[("name", name)]), "", &tr("common.delete"), true).await {
                        super::run_op(async move { api::delete(&format!("/admin/users/{id}"), vec![]).await.map(|_| ()) }, r);
                    }
                });
            }));
            m
        }));
        page
    }

    pub fn add(self: &Rc<Self>) {
        let w = Rc::downgrade(self);
        user_editor(move || {
            if let Some(p) = w.upgrade() {
                p.reload();
            }
        });
    }
}

impl Page for UsersPage {
    fn id(&self) -> &'static str {
        "users"
    }
    fn base(&self) -> &PageBase {
        &self.base
    }
    fn actions(self: Rc<Self>) -> Vec<gtk::Widget> {
        let a = self.clone();
        vec![super::refresh_button(&self), ui::icon_button("list-add-symbolic", &tr("users.add"), move || a.add()).upcast()]
    }
    fn reload(self: Rc<Self>) {
        let me = self.clone();
        self.base.load(super::retry(&self), async move {
            let r = api::get("/admin/users", vec![]).await?;
            let rows = r.items();
            me.table.set_rows(rows.clone());
            let w = Rc::downgrade(&me);
            me.base.show_empty(
                &rows,
                "system-users-symbolic",
                &tr("users.empty"),
                &tr("users.empty_detail"),
                Some((
                    tr("users.add"),
                    Rc::new(move || {
                        if let Some(p) = w.upgrade() {
                            p.add();
                        }
                    }),
                )),
            );
            Ok(())
        });
    }
}

pub fn user_editor(on_saved: impl Fn() + 'static) -> Rc<Sheet> {
    let s = Sheet::new(&tr("users.add"), &tr("common.create"), 480);
    let username = ui::entry("", "");
    let display = ui::entry("", "");
    let password = ui::password("");
    let admin = ui::check(&tr("users.make_admin"), false);
    let can_add = ui::check(&tr("users.can_add_storage"), true);
    let f = ui::Form::new();
    f.add(&tr("users.col_username"), &username);
    f.add(&tr("users.col_display"), &display);
    f.add(&tr("remotes.password"), &ui::with_info(&password, &tr("users.password_rule")));
    f.add_full(&admin);
    f.add_full(&can_add);
    s.body.append(&f.grid);
    let weak = Rc::downgrade(&s);
    let on_saved = Rc::new(on_saved);
    s.on_ok(move || {
        let (weak, on_saved) = (weak.clone(), on_saved.clone());
        let b = json!({"username": username.text().to_string(), "display_name": display.text().to_string(), "password": password.text().to_string(),
                       "is_admin": admin.is_active(), "can_add_storage": can_add.is_active()});
        async move {
            match api::post("/admin/users", b).await {
                Ok(_) => {
                    on_saved();
                    true
                }
                Err(e) => {
                    if let Some(s) = weak.upgrade() {
                        s.show_error(&e.text());
                    }
                    false
                }
            }
        }
    });
    s.present();
    s
}

fn user_grants(u: &Value) -> Rc<Sheet> {
    let id = u.i("id");
    grants_sheet(
        &tr_args("users.grants_title", &[("name", u.s("username"))]),
        Box::new(move || Box::pin(async move { api::get(&format!("/admin/users/{id}/grants"), vec![]).await.map(|r| r.items()) })),
        Rc::new(move |items| Box::pin(async move { api::put(&format!("/admin/users/{id}/grants"), json!({"items": items})).await.map(|_| ()) })),
    )
}

pub fn perm_name(v: &Value) -> String {
    if let Some(n) = v.as_i64() {
        return ["none", "read", "write", "delete", "manage"][n.clamp(0, 4) as usize].into();
    }
    lemuni_kit::json::as_text(v)
}

/// 授权编辑器：每行一个路径与权限（存储授权、令牌授权、本机默认 AI 权限共用）。
pub struct GrantsEditor {
    pub widget: gtk::Box,
    rows_box: gtk::Box,
    rows: RefCell<Vec<(gtk::Entry, Choice, gtk::Box)>>,
}

impl GrantsEditor {
    pub fn new() -> Rc<GrantsEditor> {
        let widget = ui::vbox(8);
        widget.append(&ui::with_info(&ui::secondary(&tr("grants.hint")), &tr("grants.info")));
        let rows_box = ui::vbox(6);
        widget.append(&rows_box);
        let g = Rc::new(GrantsEditor { widget, rows_box, rows: RefCell::new(Vec::new()) });
        let w = Rc::downgrade(&g);
        let add = ui::button_icon("list-add-symbolic", &tr("grants.add"), move || {
            if let Some(g) = w.upgrade() {
                g.add_row("/", "read");
            }
        });
        add.add_css_class("flat");
        add.set_halign(gtk::Align::Start);
        g.widget.append(&add);
        g
    }

    pub fn add_row(self: &Rc<Self>, path: &str, perm: &str) {
        let e = ui::entry(path, "/");
        e.set_hexpand(true);
        let p = Choice::of(&[("read", tr("perm.read")), ("write", tr("perm.write")), ("delete", tr("perm.delete")), ("manage", tr("perm.manage"))], perm);
        let row = ui::hbox(6);
        let pick = gtk::Button::from_icon_name("folder-open-symbolic");
        pick.add_css_class("flat");
        pick.set_tooltip_text(Some(&tr("picker.choose_folder")));
        let e2 = e.clone();
        pick.connect_clicked(move |_| {
            let e = e2.clone();
            ui::spawn(async move {
                if let Some(p) = super::files::pick_folder(&tr("picker.choose_folder"), &e.text(), &tr("common.choose"), true, false).await {
                    e.set_text(&p);
                }
            });
        });
        let del = gtk::Button::from_icon_name("list-remove-symbolic");
        del.add_css_class("flat");
        let (w, r2) = (Rc::downgrade(self), row.clone());
        del.connect_clicked(move |_| {
            if let Some(g) = w.upgrade() {
                g.rows_box.remove(&r2);
                g.rows.borrow_mut().retain(|(_, _, b)| b != &r2);
            }
        });
        row.append(&e);
        row.append(&pick);
        row.append(&p.widget);
        row.append(&del);
        self.rows_box.append(&row);
        self.rows.borrow_mut().push((e, p, row));
    }

    pub fn set(self: &Rc<Self>, items: &[Value]) {
        for g in items {
            self.add_row(&g.s("path"), &perm_name(g.at("perm")));
        }
    }

    pub fn items(&self) -> Vec<Value> {
        self.rows.borrow().iter().map(|(e, p, _)| json!({"path": e.text().trim(), "perm": p.value()})).filter(|v| v.s("path").starts_with('/')).collect()
    }
}

type LoadFn = Box<dyn Fn() -> std::pin::Pin<Box<dyn std::future::Future<Output = Result<Vec<Value>, lemuni_kit::http::Error>>>>>;
type SaveFn = Rc<dyn Fn(Vec<Value>) -> std::pin::Pin<Box<dyn std::future::Future<Output = Result<(), lemuni_kit::http::Error>>>>>;

pub fn grants_sheet(title: &str, load: LoadFn, save: SaveFn) -> Rc<Sheet> {
    let s = Sheet::new(title, &tr("common.save"), 560);
    let g = GrantsEditor::new();
    s.body.append(&g.widget);
    let (g2, s2) = (g.clone(), Rc::downgrade(&s));
    let fut = load();
    ui::spawn(async move {
        match fut.await {
            Ok(items) => g2.set(&items),
            Err(e) => {
                if let Some(s) = s2.upgrade() {
                    s.show_error(&e.text());
                }
            }
        }
    });
    let weak = Rc::downgrade(&s);
    s.on_ok(move || {
        let (weak, save, items) = (weak.clone(), save.clone(), g.items());
        async move {
            match save(items).await {
                Ok(()) => true,
                Err(e) => {
                    if let Some(s) = weak.upgrade() {
                        s.show_error(&e.text());
                    }
                    false
                }
            }
        }
    });
    s.present();
    s
}
