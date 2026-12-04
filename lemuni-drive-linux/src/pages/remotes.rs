//! 远程服务器与管理代理（对照 Web RemotesView）：添加（地址、账号、密码、两步验证码；明文 http 二次确认）、
//! 重新登录、删除、进入「管理服务器」模式（spec §11）。远程服务器只在本机守护进程上管理。

use std::rc::Rc;

use gtk::prelude::*;
use lemuni_kit::{tr, tr_args, JsonExt};
use serde_json::{json, Value};

use super::{Page, PageBase};
use crate::state::{self, api};
use crate::ui::{self, Col, Sheet, Table};

pub struct RemotesPage {
    base: PageBase,
    table: Rc<Table>,
}

fn manage(r: &Value) {
    if r.b("is_admin") {
        crate::app::start_managing(r.clone());
    } else {
        ui::spawn(async { ui::alert(&tr("remotes.manage"), &tr("remotes.not_admin")).await });
    }
}

impl RemotesPage {
    pub fn new() -> Rc<RemotesPage> {
        let table = Table::new(vec![
            Col::icon_text("name", &tr("remotes.col_name"), 170, |_| "network-workgroup-symbolic".into(), |r| r.s("name")).sort_str(|r| r.s("name")),
            Col::text("url", &tr("remotes.col_url"), 0, |r| r.s("url")).secondary().expand(),
            Col::text("user", &tr("remotes.col_user"), 150, |r| if r.b("is_admin") { format!("{} · {}", r.s("username"), tr("users.admin")) } else { r.s("username") }).secondary(),
            Col::widget("status", &tr("storages.col_status"), 170, |r| {
                let ok = r.s("status") == "ok";
                let text = if ok {
                    tr("storages.status_ok")
                } else if r.s("status") == "auth_expired" {
                    tr("files.needs_login")
                } else if !r.s("status_message").is_empty() {
                    r.s("status_message")
                } else {
                    r.s("status")
                };
                ui::status(&text, if ok { "ok" } else { "warn" }).upcast()
            }),
            Col::text("version", &tr("remotes.col_version"), 100, |r| r.s("server_version")).secondary(),
        ]);
        let header = super::header_row();
        header.append(&ui::secondary(&tr("remotes.hint")));
        header.append(&ui::info(&tr("remotes.info")));
        header.append(&ui::spacer());
        let t2 = table.clone();
        header.append(&ui::button_icon("emblem-system-symbolic", &tr("remotes.manage"), move || {
            if let Some(r) = t2.selected().first() {
                manage(r);
            }
        }));
        let content = super::layout(Some(&header), &table.scroll, None);
        let page = Rc::new(RemotesPage { base: PageBase::new(&content), table });
        *page.table.on_activate.borrow_mut() = Some(Rc::new(|r| crate::app::show_page("files", Some(format!("/{}", r.s("name"))))));
        let w = Rc::downgrade(&page);
        *page.table.on_menu.borrow_mut() = Some(Rc::new(move |sel| {
            let (Some(p), Some(r)) = (w.upgrade(), sel.first().cloned()) else { return Vec::new() };
            let path = format!("/{}", r.s("name"));
            let r1 = r.clone();
            let mut m = vec![ui::mi(&tr("storages.browse"), "folder-open-symbolic", move || crate::app::show_page("files", Some(path.clone())))];
            let mut man = ui::mi(&tr("remotes.manage"), "emblem-system-symbolic", move || manage(&r1));
            man.enabled = r.b("is_admin");
            m.push(man);
            let (a, r2) = (p.clone(), r.clone());
            m.push(ui::mi(&tr("remotes.relogin"), "dialog-password-symbolic", move || a.relogin(&r2)));
            m.push(ui::sep());
            let (a, r3) = (p.clone(), r);
            m.push(ui::mi_danger(&tr("common.delete"), "user-trash-symbolic", move || a.remove(r3.clone())));
            m
        }));
        page
    }

    pub fn add(self: &Rc<Self>) {
        let w = Rc::downgrade(self);
        remote_editor(None, move || {
            if let Some(p) = w.upgrade() {
                p.reload();
            }
            ui::spawn(state::refresh_root());
        });
    }

    fn relogin(self: &Rc<Self>, r: &Value) {
        let w = Rc::downgrade(self);
        remote_editor(Some(r.clone()), move || {
            if let Some(p) = w.upgrade() {
                p.reload();
            }
            ui::spawn(state::refresh_root());
        });
    }

    fn remove(self: &Rc<Self>, r: Value) {
        let me = self.clone();
        ui::spawn(async move {
            if !ui::confirm(&tr_args("remotes.delete_title", &[("name", r.s("name"))]), &tr("remotes.delete_detail"), &tr("common.delete"), true).await {
                return;
            }
            let id = r.i("id");
            let m2 = me.clone();
            super::run_op(
                async move {
                    api::ldelete(&format!("/remotes/{id}"), vec![]).await?;
                    state::refresh_root().await;
                    Ok(())
                },
                move || m2.clone().reload(),
            );
        });
    }
}

impl Page for RemotesPage {
    fn id(&self) -> &'static str {
        "remotes"
    }
    fn base(&self) -> &PageBase {
        &self.base
    }
    fn actions(self: Rc<Self>) -> Vec<gtk::Widget> {
        let a = self.clone();
        vec![super::refresh_button(&self), ui::icon_button("list-add-symbolic", &tr("remotes.add"), move || a.add()).upcast()]
    }
    fn reload(self: Rc<Self>) {
        let me = self.clone();
        self.base.load(super::retry(&self), async move {
            let r = api::lget("/remotes", vec![]).await?;
            let rows = r.items();
            me.table.set_rows(rows.clone());
            let w = Rc::downgrade(&me);
            me.base.show_empty(
                &rows,
                "network-workgroup-symbolic",
                &tr("remotes.empty"),
                &tr("remotes.empty_detail"),
                Some((
                    tr("remotes.add"),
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

/// 添加远程服务器 / 重新登录（含两步验证码）。
pub fn remote_editor(remote: Option<Value>, on_saved: impl Fn() + 'static) -> Rc<Sheet> {
    let title = match &remote {
        None => tr("remotes.add"),
        Some(r) => tr_args("remotes.relogin_title", &[("name", r.s("name"))]),
    };
    let s = Sheet::new(&title, &if remote.is_none() { tr("remotes.add_ok") } else { tr("remotes.login") }, 520);
    let name = ui::entry("", &tr("remotes.name_ph"));
    let url = ui::entry("", "https://");
    let user = ui::entry("", "");
    let password = ui::password("");
    let code = ui::entry("", "123456");
    code.set_width_chars(10);
    let f = ui::Form::new();
    match &remote {
        None => {
            f.add(&tr("remotes.col_name"), &ui::with_info(&name, &tr("remotes.name_info")));
            f.add(&tr("remotes.col_url"), &url);
            f.add(&tr("remotes.col_user"), &user);
        }
        Some(r) => {
            f.add(&tr("remotes.col_url"), &ui::label(&r.s("url")));
            f.add(&tr("remotes.col_user"), &ui::label(&r.s("username")));
        }
    }
    f.add(&tr("remotes.password"), &password);
    f.add(&tr("remotes.code"), &ui::with_info(&code, &tr("remotes.code_info")));
    s.body.append(&f.grid);
    let weak = Rc::downgrade(&s);
    let on_saved = Rc::new(on_saved);
    s.on_ok(move || {
        let (weak, on_saved, remote) = (weak.clone(), on_saved.clone(), remote.clone());
        let (n, u, us, pw, cd) = (name.text().trim().to_string(), url.text().trim().to_string(), user.text().to_string(), password.text().to_string(), code.text().trim().to_string());
        async move {
            let Some(s) = weak.upgrade() else { return true };
            let r = match &remote {
                Some(r) => api::lpost_t(&format!("/remotes/{}/login", r.i("id")), json!({"password": pw, "code": cd}), 60).await,
                None => {
                    let mut b = json!({"name": n, "url": u, "username": us, "password": pw, "code": cd});
                    if u.to_lowercase().starts_with("http://") {
                        // 明文 http 只允许回环与私有网段，并需二次确认（spec §11）
                        if !ui::confirm(&tr("remotes.plain_title"), &tr("remotes.plain_detail"), &tr("remotes.plain_ok"), true).await {
                            return false;
                        }
                        b["confirm_plain_http"] = json!(true);
                    }
                    api::lpost_t("/remotes", b, 60).await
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
