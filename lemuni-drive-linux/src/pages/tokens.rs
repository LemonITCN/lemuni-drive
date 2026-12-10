//! 个人与 MCP 令牌（对照 Web views/me）：改密码、两步验证恢复码、登录设备；MCP 令牌新建（只显示一次）、
//! 授权范围编辑、吊销；AI 客户端接入配置（Claude Code、Cursor、Codex 等）一键复制（与 `lemuni-drive token` 同一份片段）。

use std::cell::RefCell;
use std::rc::Rc;

use gtk::prelude::*;
use lemuni_kit::{daemon, fmt, snippets, tr, tr_args, JsonExt};
use serde_json::{json, Value};

use super::users::{perm_name, GrantsEditor};
use super::{Page, PageBase};
use crate::state::{self, api};
use crate::ui::{self, Choice, Col, Sheet, Table};

pub struct TokensPage {
    base: PageBase,
    table: Rc<Table>,
    sessions: Rc<Table>,
    account: gtk::Box,
}

pub fn scope_text(s: &Value) -> String {
    let mut parts: Vec<String> = s.arr("storages").iter().map(|g| format!("{} {}", g.s("path"), tr(&format!("perm.{}", perm_name(g.at("perm")))))).collect();
    if s.b("manage") {
        parts.push(tr("tokens.scope_manage"));
    }
    if s.b("purge") {
        parts.push(tr("tokens.scope_purge"));
    }
    let hp = s.arr("host_paths").len();
    if hp > 0 {
        parts.push(tr_args("tokens.host_paths", &[("n", hp.to_string())]));
    }
    if parts.is_empty() {
        tr("tokens.no_access")
    } else {
        parts.join(", ")
    }
}

impl TokensPage {
    pub fn new() -> Rc<TokensPage> {
        let table = Table::new(vec![
            Col::icon_text("name", &tr("tokens.col_name"), 180, |_| "dialog-password-symbolic".into(), |t| t.s("name")).sort_str(|t| t.s("name")),
            Col::text("prefix", &tr("tokens.col_prefix"), 120, |t| if t.s("token_hint").is_empty() { t.s("prefix") } else { t.s("token_hint") }).secondary().mono(),
            Col::text("scope", &tr("tokens.col_scope"), 0, |t| scope_text(t.at("scope"))).secondary().expand(),
            Col::text("expires", &tr("tokens.col_expires"), 150, |t| {
                let e = if t.s("expires").is_empty() { t.s("expires_at") } else { t.s("expires") };
                if fmt::parse_time(&e).is_some() {
                    fmt::date(&e)
                } else {
                    tr("tokens.never")
                }
            })
            .secondary()
            .tint(|t| t.b("expired").then_some("error")),
            Col::text("used", &tr("tokens.col_used"), 170, |t| {
                if fmt::parse_time(&t.s("last_used")).is_none() {
                    return tr("tokens.unused");
                }
                let ip = t.s("last_used_ip");
                format!("{}{}", fmt::date(&t.s("last_used")), if ip.is_empty() { String::new() } else { format!(" · {ip}") })
            })
            .secondary(),
        ]);
        let sessions = Table::new(vec![
            Col::text("client", &tr("me.col_client"), 0, |s| {
                let c = if s.s("client").is_empty() { s.s("kind") } else { s.s("client") };
                if s.b("current") {
                    format!("{c} · {}", tr("me.current"))
                } else {
                    c
                }
            })
            .expand(),
            Col::text("ip", "IP", 140, |s| s.s("ip")).secondary().mono(),
            Col::text("seen", &tr("me.col_seen"), 160, |s| fmt::date(&if s.s("last_seen").is_empty() { s.s("created") } else { s.s("last_seen") })).secondary(),
        ]);
        sessions.scroll.set_min_content_height(130);
        sessions.scroll.set_vexpand(false);
        let header = super::header_row();
        header.append(&ui::heading(&tr("tokens.title")));
        header.append(&ui::info(&tr("tokens.info")));
        let account = ui::vbox(8);
        ui::margins(&account, 10, 14, 12, 14);
        let content = super::layout(Some(&header), &table.scroll, Some(account.upcast_ref()));
        let page = Rc::new(TokensPage { base: PageBase::new(&content), table, sessions, account });
        let w = Rc::downgrade(&page);
        *page.table.on_delete.borrow_mut() = Some(Rc::new(move |sel| {
            if let (Some(p), Some(t)) = (w.upgrade(), sel.first()) {
                p.revoke(t.clone());
            }
        }));
        let w = Rc::downgrade(&page);
        *page.table.on_menu.borrow_mut() = Some(Rc::new(move |sel| {
            let (Some(p), Some(t)) = (w.upgrade(), sel.first().cloned()) else { return Vec::new() };
            let (a, t1, t2, t3) = (p.clone(), t.clone(), t.clone(), t);
            let b = p.clone();
            vec![
                ui::mi(&tr("tokens.edit_scope"), "security-medium-symbolic", move || a.edit(Some(t1.clone()))),
                ui::mi(&tr("tokens.snippets"), "utilities-terminal-symbolic", move || {
                    token_created("", &t2);
                }),
                ui::sep(),
                ui::mi_danger(&tr("tokens.revoke"), "process-stop-symbolic", move || b.revoke(t3.clone())),
            ]
        }));
        let w = Rc::downgrade(&page);
        *page.sessions.on_menu.borrow_mut() = Some(Rc::new(move |sel| {
            let (Some(p), Some(s)) = (w.upgrade(), sel.first().cloned()) else { return Vec::new() };
            vec![ui::mi(&tr("me.revoke_session"), "process-stop-symbolic", move || {
                let (id, p) = (s.s("id"), p.clone());
                super::run_op(async move { api::delete(&format!("/me/sessions/{}", api::enc(&id)), vec![]).await.map(|_| ()) }, move || p.clone().reload());
            })]
        }));
        page
    }

    pub fn add(self: &Rc<Self>) {
        self.edit(None);
    }

    fn edit(self: &Rc<Self>, t: Option<Value>) {
        let w = Rc::downgrade(self);
        token_editor(t, move || {
            if let Some(p) = w.upgrade() {
                p.reload();
            }
        });
    }

    fn revoke(self: &Rc<Self>, t: Value) {
        let me = self.clone();
        ui::spawn(async move {
            if !ui::confirm(&tr_args("tokens.revoke_title", &[("name", t.s("name"))]), &tr("tokens.revoke_detail"), &tr("tokens.revoke"), true).await {
                return;
            }
            let id = t.i("id");
            let m2 = me.clone();
            super::run_op(async move { api::delete(&format!("/me/tokens/{id}"), vec![]).await.map(|_| ()) }, move || m2.clone().reload());
        });
    }

    async fn fill_account(self: &Rc<Self>, me: Value) {
        while let Some(c) = self.account.first_child() {
            self.account.remove(&c);
        }
        self.account.append(&ui::heading(&tr("me.title")));
        if me.b("local_owner") {
            self.account.append(&ui::with_info(&ui::secondary(&tr("me.local_owner")), &tr("me.local_owner_info")));
            return;
        }
        let name = if me.s("display_name").is_empty() { me.s("username") } else { me.s("display_name") };
        let row = ui::hbox(10);
        row.append(&ui::label(&format!("{name}  ({})", me.s("username"))));
        row.append(&ui::secondary(&if me.b("totp_enabled") { tr_args("me.totp_on", &[("n", me.i("recovery_left").to_string())]) } else { tr("users.totp_off") }));
        row.append(&ui::spacer());
        row.append(&ui::button(&tr("me.change_password"), || {
            password_sheet();
        }));
        row.append(&ui::button(&tr("me.recovery_codes"), || {
            ui::spawn(async {
                if !ui::confirm(&tr("me.recovery_codes"), &tr("me.recovery_confirm"), &tr("me.regenerate"), false).await {
                    return;
                }
                match api::post("/me/recovery-codes", json!({})).await {
                    Ok(r) => {
                        recovery_sheet(&r.strs("recovery_codes"));
                    }
                    Err(e) => ui::error(&e).await,
                }
            });
        }));
        self.account.append(&row);
        self.account.append(&ui::secondary(&tr("me.sessions")));
        if self.sessions.scroll.parent().is_some() {
            self.sessions.scroll.unparent();
        }
        self.account.append(&self.sessions.scroll);
        let rows = api::get("/me/sessions", vec![]).await.map(|r| r.items()).unwrap_or_default();
        self.sessions.set_rows(rows);
    }
}

impl Page for TokensPage {
    fn id(&self) -> &'static str {
        "tokens"
    }
    fn base(&self) -> &PageBase {
        &self.base
    }
    fn actions(self: Rc<Self>) -> Vec<gtk::Widget> {
        let a = self.clone();
        vec![super::refresh_button(&self), ui::icon_button("list-add-symbolic", &tr("tokens.add"), move || a.add()).upcast()]
    }
    fn reload(self: Rc<Self>) {
        let me = self.clone();
        self.base.load(super::retry(&self), async move {
            let r = api::get("/me/tokens", vec![]).await?;
            let rows = r.items();
            me.table.set_rows(rows.clone());
            let w = Rc::downgrade(&me);
            me.base.show_empty(
                &rows,
                "dialog-password-symbolic",
                &tr("tokens.empty"),
                &tr("tokens.empty_detail"),
                Some((
                    tr("tokens.add"),
                    Rc::new(move || {
                        if let Some(p) = w.upgrade() {
                            p.add();
                        }
                    }),
                )),
            );
            let info = api::get("/me", vec![]).await.unwrap_or(Value::Null);
            me.fill_account(info).await;
            Ok(())
        });
    }
}

pub fn token_editor(token: Option<Value>, on_saved: impl Fn() + 'static) -> Rc<Sheet> {
    let s = Sheet::new(&if token.is_none() { tr("tokens.add") } else { tr("tokens.edit_scope") }, &if token.is_none() { tr("common.create") } else { tr("common.save") }, 600);
    let name = ui::entry(&token.as_ref().map(|t| t.s("name")).unwrap_or_else(|| "Claude Code".into()), "");
    let note = ui::entry(&token.as_ref().map(|t| t.s("note")).unwrap_or_default(), "");
    let expiry = Choice::of(&[("30", tr("tokens.exp_30")), ("90", tr("tokens.exp_90")), ("365", tr("tokens.exp_365")), ("never", tr("tokens.never"))], "90");
    let scope = token.as_ref().map(|t| t.at("scope").clone()).unwrap_or_else(|| json!({"storages": [{"path": "/", "perm": "write"}]}));
    let manage = ui::check(&tr("tokens.manage"), scope.b("manage"));
    let purge = ui::check(&tr("tokens.purge"), scope.b("purge"));
    let f = ui::Form::new();
    f.add(&tr("tokens.col_name"), &name);
    f.add(&tr("tokens.note"), &note);
    if token.is_none() {
        f.add(&tr("tokens.col_expires"), &expiry.widget);
    }
    f.add_full(&ui::with_info(&manage, &tr("tokens.manage_info")));
    f.add_full(&ui::with_info(&purge, &tr("tokens.purge_info")));
    s.body.append(&f.grid);
    s.body.append(&ui::heading(&tr("tokens.storages")));
    let g = GrantsEditor::new();
    g.set(&scope.arr("storages"));
    s.body.append(&g.widget);
    let weak = Rc::downgrade(&s);
    let on_saved = Rc::new(on_saved);
    s.on_ok(move || {
        let (weak, on_saved, token) = (weak.clone(), on_saved.clone(), token.clone());
        let host_paths = token.as_ref().map(|t| t.at("scope").at("host_paths").clone()).filter(|v| !v.is_null()).unwrap_or(json!([]));
        let scope = json!({"storages": g.items(), "host_paths": host_paths, "manage": manage.is_active(), "purge": purge.is_active()});
        let (name, note, exp) = (name.text().to_string(), note.text().to_string(), expiry.value());
        async move {
            let Some(s) = weak.upgrade() else { return true };
            if let Some(t) = &token {
                return match api::patch(&format!("/me/tokens/{}", t.i("id")), json!({"name": name, "note": note, "scope": scope})).await {
                    Ok(_) => {
                        on_saved();
                        true
                    }
                    Err(e) => {
                        s.show_error(&e.text());
                        false
                    }
                };
            }
            let mut b = json!({"name": name, "note": note, "scope": scope});
            if exp == "never" {
                b["never_expire"] = json!(true);
            } else {
                b["expires_at"] = json!(fmt::rfc3339(fmt::now() + exp.parse::<i64>().unwrap_or(90) * 86400));
            }
            match api::post("/me/tokens", b).await {
                Ok(r) => {
                    on_saved();
                    let (tok, item) = (r.s("token"), r.at("item").clone());
                    gtk::glib::idle_add_local_once(move || {
                        token_created(&tok, &item);
                    });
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

/// 令牌已创建（只显示一次）/ 接入配置：本机 stdio 或远程 HTTP，各 AI 客户端的片段。
pub fn token_created(token: &str, _item: &Value) -> Rc<Sheet> {
    let s = Sheet::new(&if token.is_empty() { tr("tokens.snippets") } else { tr("tokens.created_title") }, &tr("common.done"), 680);
    s.done_only();
    if !token.is_empty() {
        let warn = ui::hbox(6);
        let i = ui::icon("dialog-warning-symbolic", 16);
        i.add_css_class("warning");
        warn.append(&i);
        warn.append(&ui::heading(&tr("tokens.once")));
        s.body.append(&warn);
        let (b, _) = ui::code_block(token, 36);
        s.body.append(&b);
    }
    let server = state::with(|s| s.server.clone());
    let url = server_url(&server);
    let mode = Choice::of(&[("local", tr("tokens.mode_local")), ("remote", tr("tokens.mode_remote"))], "local");
    if !server.b("running") && server.s("public_url").is_empty() {
        mode.widget.set_sensitive(false);
    }
    let row = ui::hbox(8);
    row.append(&ui::heading(&tr("tokens.connect")));
    row.append(&mode.widget);
    row.append(&ui::info(&tr("tokens.connect_info")));
    s.body.append(&row);
    let clients = ui::hbox(0);
    clients.add_css_class("linked");
    s.body.append(&clients);
    let place = ui::small("");
    s.body.append(&place);
    let (code_box, code) = ui::code_block("", 170);
    s.body.append(&code_box);
    let snips: Rc<RefCell<Vec<snippets::Snippet>>> = Rc::new(RefCell::new(Vec::new()));
    let tok = if token.is_empty() { format!("<{}>", tr("tokens.placeholder")) } else { token.to_string() };
    let regen = {
        let (mode, clients, place, code, snips) = (mode.clone(), clients.clone(), place.clone(), code.clone(), snips.clone());
        Rc::new(move || {
            let list = if mode.value() == "remote" {
                snippets::make("", None, &tok, Some(&format!("{}/mcp", url.trim_end_matches('/'))))
            } else {
                let exe = cli_installed().or_else(|| state::core().map(|p| p.display().to_string())).unwrap_or_else(|| "lemuni-drive".into());
                let data = state::data_dir();
                let d = if data == data_dir_default() { None } else { Some(data.display().to_string()) };
                snippets::make(&exe, d.as_deref(), &tok, None)
            };
            while let Some(c) = clients.first_child() {
                clients.remove(&c);
            }
            let mut first: Option<gtk::ToggleButton> = None;
            for (i, sn) in list.iter().enumerate() {
                let b = gtk::ToggleButton::with_label(&sn.client);
                if let Some(f) = &first {
                    b.set_group(Some(f));
                }
                let (place, code, sn2) = (place.clone(), code.clone(), sn.clone());
                b.connect_toggled(move |b| {
                    if b.is_active() {
                        place.set_text(sn2.place());
                        code.buffer().set_text(&sn2.text);
                    }
                });
                clients.append(&b);
                if i == 0 {
                    first = Some(b.clone());
                }
            }
            if let (Some(f), Some(sn)) = (&first, list.first()) {
                f.set_active(true);
                place.set_text(sn.place());
                code.buffer().set_text(&sn.text);
            }
            *snips.borrow_mut() = list;
        })
    };
    let r = regen.clone();
    mode.on_change(move |_| r());
    regen();
    s.present();
    s
}

/// 内核的默认数据目录（不带 LEMUNI_DATA_DIR 时）：接入片段只在非默认目录时带 --data。
fn data_dir_default() -> std::path::PathBuf {
    if unsafe { libc::geteuid() } == 0 {
        return "/var/lib/lemuni-drive".into();
    }
    match std::env::var("XDG_DATA_HOME") {
        Ok(x) if x.starts_with('/') => std::path::Path::new(&x).join("lemuni-drive"),
        _ => daemon::home().join(".local/share/lemuni-drive"),
    }
}

/// 已安装的命令行工具（deb / rpm 的 /usr/bin/lemuni-drive，或用户自己建在 ~/.local/bin 的软链）。
pub fn cli_installed() -> Option<String> {
    ["/usr/bin/lemuni-drive", "/usr/local/bin/lemuni-drive"]
        .iter()
        .map(|s| s.to_string())
        .chain(std::iter::once(daemon::home().join(".local/bin/lemuni-drive").display().to_string()))
        .find(|p| std::path::Path::new(p).exists())
}

/// Web 端的访问地址：对外地址优先，否则监听地址。
pub fn server_url(s: &Value) -> String {
    let p = s.s("public_url");
    if !p.is_empty() {
        return p;
    }
    if let Some(u) = s.strs("urls").first() {
        return u.clone();
    }
    let l = s.s("listen");
    if l.is_empty() {
        String::new()
    } else {
        format!("http://{l}")
    }
}

pub fn password_sheet() -> Rc<Sheet> {
    let s = Sheet::new(&tr("me.change_password"), &tr("common.save"), 460);
    let cur = ui::password("");
    let n1 = ui::password("");
    let n2 = ui::password("");
    let f = ui::Form::new();
    f.add(&tr("me.current_password"), &cur);
    f.add(&tr("me.new_password"), &ui::with_info(&n1, &tr("users.password_rule")));
    f.add(&tr("me.repeat_password"), &n2);
    s.body.append(&f.grid);
    let weak = Rc::downgrade(&s);
    s.on_ok(move || {
        let weak = weak.clone();
        let (c, a, b) = (cur.text().to_string(), n1.text().to_string(), n2.text().to_string());
        async move {
            let Some(s) = weak.upgrade() else { return true };
            if a != b {
                s.show_error(&tr("me.password_mismatch"));
                return false;
            }
            match api::patch("/me", json!({"current_password": c, "new_password": a})).await {
                Ok(_) => true,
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

pub fn recovery_sheet(codes: &[String]) -> Rc<Sheet> {
    let s = Sheet::new(&tr("me.recovery_codes"), &tr("common.done"), 460);
    s.done_only();
    s.body.append(&ui::wrap(&tr("setup.codes_hint")));
    let (b, _) = ui::code_block(&codes.join("\n"), 150);
    s.body.append(&b);
    s.present();
    s
}
