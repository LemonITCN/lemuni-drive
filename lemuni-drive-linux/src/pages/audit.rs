//! 审计（对照 Web admin/AuditView）：检索、筛选、加载更多、导出 CSV。

use std::cell::RefCell;
use std::rc::Rc;
use std::time::Duration;

use gtk::prelude::*;
use lemuni_kit::{fmt, tr, JsonExt};
use serde_json::Value;

use super::{Page, PageBase};
use crate::state::{self, api};
use crate::ui::{self, Choice, Col, Table};

pub struct AuditPage {
    base: PageBase,
    table: Rc<Table>,
    text: gtk::SearchEntry,
    source: Choice,
    result: Choice,
    cursor: RefCell<Option<String>>,
    rows: RefCell<Vec<Value>>,
    more: gtk::Button,
}

/// 动作列：有本地化名称的动作显示名称（访问链接，spec §8.5），其余显示动作 ID。
fn action_text(a: &Value) -> String {
    let act = a.s("action");
    match act.as_str() {
        "link.public" => tr("audit.act_link_public"),
        "link.public_export" => tr("audit.act_link_public_export"),
        _ => act,
    }
}

fn ok_of(a: &Value) -> bool {
    a.b("ok") || a.s("result") == "ok"
}

impl AuditPage {
    pub fn new() -> Rc<AuditPage> {
        let table = Table::new(vec![
            Col::text("time", &tr("audit.col_time"), 150, |a| fmt::date(&if a.s("time").is_empty() { a.s("at") } else { a.s("time") })).secondary(),
            Col::text("user", &tr("audit.col_user"), 110, |a| if a.s("user").is_empty() { a.s("username") } else { a.s("user") }),
            Col::text("source", &tr("audit.col_source"), 80, |a| a.s("source")).secondary(),
            Col::text("action", &tr("audit.col_action"), 140, action_text).mono(),
            Col::text("path", &tr("audit.col_path"), 0, |a| if a.s("path2").is_empty() { a.s("path") } else { format!("{}  →  {}", a.s("path"), a.s("path2")) }).secondary().expand(),
            Col::text("result", &tr("audit.col_result"), 80, |a| if ok_of(a) { tr("audit.ok") } else { tr("audit.failed") }).tint(|a| (!ok_of(a)).then_some("error")),
            Col::text("ip", "IP", 120, |a| a.s("ip")).secondary().mono(),
        ]);
        let text = gtk::SearchEntry::new();
        text.set_placeholder_text(Some(&tr("audit.search_ph")));
        text.set_width_chars(26);
        let source = Choice::of(&[("", tr("audit.all_sources")), ("local", "local".into()), ("web", "web".into()), ("client", "client".into()), ("mcp", "mcp".into()), ("job", "job".into())], "");
        let result = Choice::of(&[("", tr("audit.all_results")), ("ok", tr("audit.ok")), ("failed", tr("audit.failed"))], "");
        let more = gtk::Button::with_label(&tr("audit.more"));
        more.set_visible(false);
        let header = super::header_row();
        header.append(&text);
        header.append(&source.widget);
        header.append(&result.widget);
        header.append(&ui::spacer());
        header.append(&more);
        let content = super::layout(Some(&header), &table.scroll, None);
        let page = Rc::new(AuditPage { base: PageBase::new(&content), table, text, source, result, cursor: RefCell::new(None), rows: RefCell::new(Vec::new()), more });
        let r = super::retry(&page);
        page.text.connect_activate(move |_| r());
        let r = super::retry(&page);
        page.source.on_change(move |_| r());
        let r = super::retry(&page);
        page.result.on_change(move |_| r());
        let w = Rc::downgrade(&page);
        page.more.connect_clicked(move |_| {
            if let Some(p) = w.upgrade() {
                p.load_more();
            }
        });
        *page.table.on_menu.borrow_mut() = Some(Rc::new(|sel| {
            let Some(a) = sel.first().cloned() else { return Vec::new() };
            let mut m = Vec::new();
            let e = a.s("error");
            m.push(ui::mi(&tr("audit.copy_detail"), "edit-copy-symbolic", move || ui::copy_text(&serde_json::to_string_pretty(&a).unwrap_or_default())));
            if !e.is_empty() {
                m.push(ui::mi_note(&e));
            }
            m
        }));
        page
    }

    fn query(&self, with_limit: bool) -> api::Q {
        let t = self.text.text().to_string();
        let mut q: api::Q = vec![
            ("q", (!t.is_empty()).then_some(t)),
            ("source", Some(self.source.value()).filter(|s| !s.is_empty())),
            ("result", Some(self.result.value()).filter(|s| !s.is_empty())),
        ];
        if with_limit {
            q.push(("limit", Some("200".into())));
        }
        q
    }

    fn load_more(self: &Rc<Self>) {
        let Some(c) = self.cursor.borrow().clone() else { return };
        let mut q = self.query(true);
        q.push(("cursor", Some(c)));
        let me = self.clone();
        ui::spawn(async move {
            match api::get("/admin/audit", q).await {
                Ok(r) => {
                    me.rows.borrow_mut().extend(r.items());
                    let next = r.s("next_cursor");
                    *me.cursor.borrow_mut() = (!next.is_empty()).then_some(next);
                    me.more.set_visible(me.cursor.borrow().is_some());
                    me.table.set_rows(me.rows.borrow().clone());
                }
                Err(e) => ui::error(&e).await,
            }
        });
    }

    fn export(self: &Rc<Self>) {
        if state::selftest() {
            return;
        }
        let d = gtk::FileChooserNative::new(Some(&tr("audit.export")), crate::ui::parent_window().as_ref(), gtk::FileChooserAction::Save, Some(&tr("common.save")), Some(&tr("common.cancel")));
        d.set_current_name("lemuni-drive-audit.csv");
        let target = state::api().target("/admin/audit/export.csv", &self.query(false));
        d.connect_response(move |d, r| {
            if r != gtk::ResponseType::Accept {
                return;
            }
            let Some(path) = d.file().and_then(|f| f.path()) else { return };
            let target = target.clone();
            ui::spawn(async move {
                let p2 = path.clone();
                match api::run(state::api(), move |c| c.save_to(&target, "text/csv", &p2, Duration::from_secs(300))).await {
                    Ok(()) => ui::open_path(path.parent().unwrap_or(&path)),
                    Err(e) => ui::error(&e).await,
                }
            });
        });
        d.show();
        KEEP.with(|k| k.borrow_mut().push(d));
    }
}

thread_local! {
    static KEEP: RefCell<Vec<gtk::FileChooserNative>> = const { RefCell::new(Vec::new()) };
}

impl Page for AuditPage {
    fn id(&self) -> &'static str {
        "audit"
    }
    fn base(&self) -> &PageBase {
        &self.base
    }
    fn actions(self: Rc<Self>) -> Vec<gtk::Widget> {
        let a = self.clone();
        vec![super::refresh_button(&self), ui::icon_button("document-save-symbolic", &tr("audit.export"), move || a.export()).upcast()]
    }
    fn reload(self: Rc<Self>) {
        let me = self.clone();
        let q = self.query(true);
        self.base.load(super::retry(&self), async move {
            let r = api::get("/admin/audit", q).await?;
            let rows = r.items();
            *me.rows.borrow_mut() = rows.clone();
            let next = r.s("next_cursor");
            *me.cursor.borrow_mut() = (!next.is_empty()).then_some(next);
            me.more.set_visible(me.cursor.borrow().is_some());
            me.table.set_rows(rows.clone());
            me.base.show_empty(&rows, "view-list-symbolic", &tr("audit.empty"), "", None);
            Ok(())
        });
    }
}
