//! 回收站（对照 Web TrashView）：按存储筛选，还原（冲突策略）、永久删除、到期时间。

use std::rc::Rc;

use gtk::prelude::*;
use lemuni_kit::{fmt, paths, tr, tr_args, JsonExt};
use serde_json::{json, Value};

use super::{icons, Page, PageBase};
use crate::state::api;
use crate::ui::{self, Choice, Col, Table};

pub struct TrashPage {
    base: PageBase,
    table: Rc<Table>,
    storage: Choice,
}

impl TrashPage {
    pub fn new() -> Rc<TrashPage> {
        let table = Table::new(vec![
            Col::icon_text("name", &tr("files.col_name"), 0, |t| icons::file(&json!({"name": paths::base(&t.s("path")), "is_dir": t.b("is_dir")})), |t| paths::base(&t.s("path")))
                .expand()
                .sort_str(|t| paths::base(&t.s("path"))),
            Col::text("path", &tr("trash.col_origin"), 220, |t| paths::parent(&t.s("path"))).secondary().sort_str(|t| t.s("path")),
            Col::text("size", &tr("files.col_size"), 90, |t| if t.b("is_dir") { "—".into() } else { fmt::bytes(t.i("size")) }).secondary().right().sort_num(|t| t.f("size")),
            Col::text("deleted", &tr("trash.col_deleted"), 150, |t| fmt::date(&t.s("deleted_at"))).secondary().sort_num(|t| fmt::parse_time(&t.s("deleted_at")).unwrap_or(0) as f64),
            Col::text("by", &tr("trash.col_by"), 110, |t| {
                let (by, src) = (t.s("deleted_by"), t.s("source"));
                if src.is_empty() || src == by {
                    by
                } else {
                    format!("{by} · {src}")
                }
            })
            .secondary(),
            Col::text("expires", &tr("trash.col_expires"), 150, |t| fmt::date(&t.s("expires_at"))).secondary().sort_num(|t| fmt::parse_time(&t.s("expires_at")).unwrap_or(0) as f64),
        ]);
        table.sort_by("deleted", false);
        let storage = Choice::of(&[("", tr("trash.all_storages"))], "");
        let header = super::header_row();
        header.append(&ui::secondary(&tr("trash.storage")));
        header.append(&storage.widget);
        header.append(&ui::info(&tr("trash.info")));
        let content = super::layout(Some(&header), &table.scroll, None);
        let page = Rc::new(TrashPage { base: PageBase::new(&content), table, storage });
        let w = Rc::downgrade(&page);
        page.storage.on_change(move |_| {
            if let Some(p) = w.upgrade() {
                if !LOADING.with(|l| l.get()) {
                    p.reload();
                }
            }
        });
        let w = Rc::downgrade(&page);
        *page.table.on_delete.borrow_mut() = Some(Rc::new(move |sel| {
            if let Some(p) = w.upgrade() {
                p.purge(sel);
            }
        }));
        let w = Rc::downgrade(&page);
        *page.table.on_menu.borrow_mut() = Some(Rc::new(move |sel| {
            let Some(p) = w.upgrade() else { return Vec::new() };
            if sel.is_empty() {
                return Vec::new();
            }
            let (a, b, c, d) = (p.clone(), p.clone(), p.clone(), p.clone());
            let (s1, s2, s3, s4) = (sel.clone(), sel.clone(), sel.clone(), sel);
            vec![
                ui::mi(&tr("trash.restore"), "edit-undo-symbolic", move || a.restore(s1.clone(), "error")),
                ui::mi(&tr("trash.restore_as"), "edit-copy-symbolic", move || b.restore(s2.clone(), "rename")),
                ui::mi(&tr("trash.restore_overwrite"), "view-refresh-symbolic", move || c.restore(s3.clone(), "overwrite")),
                ui::sep(),
                ui::mi_danger(&tr("trash.purge"), "edit-delete-symbolic", move || d.purge(s4.clone())),
            ]
        }));
        page
    }

    fn restore(self: &Rc<Self>, sel: Vec<Value>, conflict: &'static str) {
        if sel.is_empty() {
            return;
        }
        let me = self.clone();
        ui::spawn(async move {
            for t in sel {
                let path = format!("/trash/{}/restore", api::enc(&t.s("id")));
                match api::post_t(&path, json!({"conflict": conflict}), 120).await {
                    Ok(_) => {}
                    Err(e) if conflict == "error" && e.is_conflict() => {
                        let i = ui::choose(&tr_args("files.exists_title", &[("name", paths::base(&t.s("path")))]), &tr("trash.exists_detail"), &[tr("files.keep_both"), tr("files.replace")], false).await;
                        if let Some(i) = i {
                            if let Err(e) = api::post_t(&path, json!({"conflict": if i == 0 { "rename" } else { "overwrite" }}), 120).await {
                                ui::error(&e).await;
                            }
                        }
                    }
                    Err(e) => {
                        ui::error(&e).await;
                        break;
                    }
                }
            }
            me.reload();
        });
    }

    fn purge(self: &Rc<Self>, sel: Vec<Value>) {
        if sel.is_empty() {
            return;
        }
        let me = self.clone();
        ui::spawn(async move {
            if !ui::confirm(&tr_args("trash.purge_title", &[("n", sel.len().to_string())]), &tr("trash.purge_detail"), &tr("trash.purge"), true).await {
                return;
            }
            let m2 = me.clone();
            super::run_op(
                async move {
                    for t in sel {
                        api::delete(&format!("/trash/{}", api::enc(&t.s("id"))), vec![]).await?;
                    }
                    Ok(())
                },
                move || m2.clone().reload(),
            );
        });
    }
}

thread_local! {
    static LOADING: std::cell::Cell<bool> = const { std::cell::Cell::new(false) };
}

impl Page for TrashPage {
    fn id(&self) -> &'static str {
        "trash"
    }
    fn base(&self) -> &PageBase {
        &self.base
    }
    fn actions(self: Rc<Self>) -> Vec<gtk::Widget> {
        let (a, b) = (self.clone(), self.clone());
        vec![
            super::refresh_button(&self),
            ui::icon_button("edit-delete-symbolic", &tr("trash.purge"), move || a.purge(a.table.selected())).upcast(),
            ui::icon_button("edit-undo-symbolic", &tr("trash.restore"), move || b.restore(b.table.selected(), "error")).upcast(),
        ]
    }
    fn reload(self: Rc<Self>) {
        let me = self.clone();
        self.base.load(super::retry(&self), async move {
            let current = me.storage.value();
            let st = api::get("/storages", vec![]).await.map(|r| r.items()).unwrap_or_default();
            let mut opts = vec![(String::new(), tr("trash.all_storages"))];
            for s in st {
                opts.push((s.s("name"), s.s("name")));
            }
            LOADING.with(|l| l.set(true));
            me.storage.set_options(&opts, &current);
            LOADING.with(|l| l.set(false));
            let r = api::get("/trash", vec![("storage", (!current.is_empty()).then_some(current)), ("limit", Some("1000".into()))]).await?;
            let rows = r.items();
            me.table.set_rows(rows.clone());
            me.base.show_empty(&rows, "user-trash-symbolic", &tr("trash.empty"), "", None);
            Ok(())
        });
    }
}
