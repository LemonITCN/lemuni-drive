//! 我的分享（docs/spec.md §8.5 第 4 条）：列出所有声明了原生分享的存储里的分享（GET /shares → {items, errors}），
//! 复制链接（含提取码文案）、取消分享（确认框，DELETE /shares/{id}?storage=）。某个存储列出失败时在列表顶部提示。

use std::rc::Rc;

use gtk::prelude::*;
use lemuni_kit::publink;
use lemuni_kit::{fmt, tr, tr_args, JsonExt};
use serde_json::Value;

use super::{Page, PageBase};
use crate::state::api;
use crate::ui::{self, Col, Table};

pub struct SharesPage {
    base: PageBase,
    table: Rc<Table>,
    errors: gtk::Box,
    errors_text: gtk::Label,
}

fn expires_text(s: &Value) -> String {
    let e = s.s("expires");
    if fmt::parse_time(&e).is_none_or(|t| t <= 0) {
        tr("myshares.permanent")
    } else {
        fmt::date(&e)
    }
}

/// 创建时间（零值显示「—」）。
fn created_text(s: &Value) -> String {
    match fmt::parse_time(&s.s("created")) {
        Some(t) if t > 0 => fmt::local(t),
        _ => "—".into(),
    }
}

thread_local! {
    static LAST: std::cell::RefCell<std::rc::Weak<SharesPage>> = const { std::cell::RefCell::new(std::rc::Weak::new()) };
}

/// 最近建的这一页（自测填固定数据用）。
pub fn current() -> Option<Rc<SharesPage>> {
    LAST.with(|l| l.borrow().upgrade())
}

impl SharesPage {
    pub fn new() -> Rc<SharesPage> {
        let table = Table::new(vec![
            Col::icon_text("name", &tr("myshares.col_name"), 0, |_| "emblem-shared-symbolic".into(), publink::share_name).expand().sort_str(publink::share_name),
            Col::text("storage", &tr("myshares.col_storage"), 140, |s| s.s("storage")).secondary().sort_str(|s| s.s("storage")),
            Col::text("created", &tr("myshares.col_created"), 150, created_text).secondary().sort_num(|s| fmt::parse_time(&s.s("created")).unwrap_or(0) as f64),
            Col::text("expires", &tr("myshares.col_expires"), 150, expires_text).secondary().sort_num(|s| fmt::parse_time(&s.s("expires")).filter(|t| *t > 0).unwrap_or(i64::MAX) as f64),
            Col::text("code", &tr("myshares.col_code"), 90, |s| if s.s("password").is_empty() { "—".into() } else { s.s("password") }).mono(),
        ]);
        table.sort_by("created", false);
        let errors = ui::hbox(8);
        errors.add_css_class("lmd-banner");
        errors.add_css_class("warn");
        errors.append(&ui::icon("dialog-warning-symbolic", 16));
        let errors_text = ui::wrap("");
        errors_text.set_hexpand(true);
        errors.append(&errors_text);
        errors.set_visible(false);
        let content = ui::vbox(0);
        content.append(&errors);
        content.append(&table.scroll);
        let page = Rc::new(SharesPage { base: PageBase::new(&content), table, errors, errors_text });
        LAST.with(|l| *l.borrow_mut() = Rc::downgrade(&page));
        let w = Rc::downgrade(&page);
        *page.table.on_delete.borrow_mut() = Some(Rc::new(move |sel| {
            if let Some(p) = w.upgrade() {
                p.cancel_share(sel);
            }
        }));
        let w = Rc::downgrade(&page);
        *page.table.on_menu.borrow_mut() = Some(Rc::new(move |sel| {
            let Some(p) = w.upgrade() else { return Vec::new() };
            let Some(s) = sel.first().cloned() else { return Vec::new() };
            vec![
                ui::mi(&tr("myshares.copy"), "edit-copy-symbolic", move || copy_link(&s)),
                ui::sep(),
                ui::mi_danger(&tr("myshares.cancel"), "edit-delete-symbolic", move || p.cancel_share(sel.clone())),
            ]
        }));
        page
    }

    /// 取消分享（确认后逐个取消）。
    fn cancel_share(self: &Rc<Self>, sel: Vec<Value>) {
        let Some(first) = sel.first().cloned() else { return };
        let me = self.clone();
        ui::spawn(async move {
            let name = if sel.len() == 1 { publink::share_name(&first) } else { tr_args("files.count", &[("n", sel.len().to_string())]) };
            if !ui::confirm(&tr_args("myshares.cancel_title", &[("name", name)]), &tr("myshares.cancel_detail"), &tr("myshares.cancel"), true).await {
                return;
            }
            let m2 = me.clone();
            super::run_op(
                async move {
                    for s in sel {
                        api::delete(&format!("/shares/{}", api::enc(&s.s("id"))), vec![("storage", Some(s.s("storage")))]).await?;
                    }
                    Ok(())
                },
                move || m2.clone().reload(),
            );
        });
    }

    /// 显示列表与各存储的错误（加载完成与自测共用）。
    pub fn show(&self, items: Vec<Value>, errors: &[Value]) {
        let list: Vec<String> = errors
            .iter()
            .map(|e| {
                let m = e.s("message");
                if m.is_empty() {
                    e.s("storage")
                } else {
                    format!("{} ({m})", e.s("storage"))
                }
            })
            .collect();
        self.errors_text.set_text(&tr_args("myshares.errors", &[("list", list.join(if lemuni_kit::strings::is_zh() { "；" } else { "; " }))]));
        self.errors.set_visible(!list.is_empty());
        self.table.set_rows(items.clone());
        // 有错误时不盖住顶部的提示：空列表只在没有错误时显示空状态
        if errors.is_empty() {
            self.base.show_empty(&items, "emblem-shared-symbolic", &tr("myshares.empty"), "", None);
        } else {
            self.base.state().hide();
        }
    }
}

fn copy_link(s: &Value) {
    ui::copy_text(&publink::share_copy_text(&s.s("url"), &s.s("password")));
}

impl Page for SharesPage {
    fn id(&self) -> &'static str {
        "shares"
    }
    fn base(&self) -> &PageBase {
        &self.base
    }
    fn actions(self: Rc<Self>) -> Vec<gtk::Widget> {
        let (a, b) = (self.clone(), self.clone());
        vec![
            super::refresh_button(&self),
            ui::icon_button("edit-delete-symbolic", &tr("myshares.cancel"), move || a.cancel_share(a.table.selected())).upcast(),
            ui::icon_button("edit-copy-symbolic", &tr("myshares.copy"), move || {
                if let Some(s) = b.table.selected().first() {
                    copy_link(s);
                }
            })
            .upcast(),
        ]
    }
    fn reload(self: Rc<Self>) {
        let me = self.clone();
        self.base.load(super::retry(&self), async move {
            // 每个存储最多 20 秒（内核并发遍历），整体给足时间
            let r = api::get_t("/shares", vec![], 90).await?;
            me.show(r.items(), &r.arr("errors"));
            Ok(())
        });
    }
}
