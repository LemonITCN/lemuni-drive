//! 传输（对照 Web TransfersView）：进行中 / 已完成 / 失败分组，速度、剩余时间，取消、重试、打开所在位置。
//! 数据：/tasks（本机守护进程）+ 事件 task.progress、task.done；另有界面里进行的上传下载（拖放）。

use std::cell::RefCell;
use std::rc::Rc;

use gtk::prelude::*;
use lemuni_kit::{fmt, paths, tr, tr_args, JsonExt};
use serde_json::Value;

use super::{task_text, Page, PageBase};
use crate::state::api;
use crate::ui::{self, Col, Table};

pub struct TransfersPage {
    base: PageBase,
    table: Rc<Table>,
    filter: RefCell<String>,
    tasks: RefCell<Vec<Value>>,
    tabs: Vec<gtk::ToggleButton>,
}

fn state_text(t: &Value) -> String {
    let s = t.s("state");
    if s == "running" {
        let (total, done, sp) = (t.f("bytes_total"), t.f("bytes_done"), t.f("speed"));
        if total > 0.0 && sp > 0.0 {
            return tr_args("transfers.eta", &[("t", fmt::duration((total - done) / sp))]);
        }
    }
    if s == "failed" && !t.s("error").is_empty() {
        return t.s("error");
    }
    task_text::state(t)
}

fn progress_view(t: &Value) -> gtk::Widget {
    let (total, done) = (t.f("bytes_total"), t.f("bytes_done"));
    let st = t.s("state");
    let finished = matches!(st.as_str(), "done" | "failed" | "canceled");
    let bar = gtk::ProgressBar::new();
    if st == "done" {
        bar.set_fraction(1.0);
    } else if total > 0.0 {
        bar.set_fraction((done / total).clamp(0.0, 1.0));
    } else if !finished {
        bar.pulse();
    }
    let mut text = if total > 0.0 { format!("{} / {}", fmt::bytes(done as i64), fmt::bytes(total as i64)) } else { fmt::bytes(done as i64) };
    let files = t.i("files_total");
    if files > 1 {
        text.push_str(" · ");
        text.push_str(&tr_args("transfers.files", &[("d", t.i("files_done").to_string()), ("n", files.to_string())]));
    }
    let v = ui::vbox(2);
    v.set_valign(gtk::Align::Center);
    v.append(&bar);
    v.append(&ui::small(&text));
    v.upcast()
}

impl TransfersPage {
    pub fn new() -> Rc<TransfersPage> {
        let table = Table::new(vec![
            Col::icon_text("name", &tr("transfers.col_task"), 0, task_text::icon, task_text::title).expand().sort_str(task_text::title),
            Col::text("dest", &tr("transfers.col_dest"), 220, task_text::destination).secondary().sort_str(task_text::destination),
            Col::widget("progress", &tr("transfers.col_progress"), 220, progress_view),
            Col::text("speed", &tr("transfers.col_speed"), 110, |t| if t.s("state") == "running" { fmt::speed(t.f("speed")) } else { String::new() }).secondary().right(),
            Col::text("state", &tr("transfers.col_state"), 150, state_text).secondary().tint(|t| (t.s("state") == "failed").then_some("error")),
            Col::text("time", &tr("transfers.col_time"), 150, |t| fmt::date(&if t.s("finished").is_empty() { t.s("created") } else { t.s("finished") }))
                .secondary()
                .sort_num(|t| fmt::parse_time(&t.s("created")).unwrap_or(0) as f64),
        ]);
        let header = super::header_row();
        let seg = ui::hbox(0);
        seg.add_css_class("linked");
        let mut tabs = Vec::new();
        for (i, k) in ["transfers.active", "transfers.done", "transfers.failed"].iter().enumerate() {
            let b = gtk::ToggleButton::with_label(&tr(k));
            if i > 0 {
                b.set_group(tabs.first());
            }
            seg.append(&b);
            tabs.push(b);
        }
        tabs[0].set_active(true);
        header.append(&seg);
        header.append(&ui::spacer());
        let clear = gtk::Button::with_label(&tr("transfers.clear_local"));
        clear.add_css_class("flat");
        header.append(&clear);
        let content = super::layout(Some(&header), &table.scroll, None);
        let page = Rc::new(TransfersPage { base: PageBase::new(&content), table, filter: RefCell::new("active".into()), tasks: RefCell::new(Vec::new()), tabs });
        for (i, b) in page.tabs.iter().enumerate() {
            let w = Rc::downgrade(&page);
            let f = ["active", "done", "failed"][i];
            b.connect_toggled(move |b| {
                if b.is_active() {
                    if let Some(p) = w.upgrade() {
                        *p.filter.borrow_mut() = f.into();
                        p.show();
                    }
                }
            });
        }
        let w = Rc::downgrade(&page);
        clear.connect_clicked(move |_| {
            crate::transfers::clear_finished();
            if let Some(p) = w.upgrade() {
                p.show();
            }
        });
        page.table.sort_by("time", false);
        let w = Rc::downgrade(&page);
        *page.table.on_menu.borrow_mut() = Some(Rc::new(move |sel| w.upgrade().map(|p| p.menu(sel)).unwrap_or_default()));
        *page.table.on_activate.borrow_mut() = Some(Rc::new(|t| reveal(&t)));
        let w = Rc::downgrade(&page);
        crate::state::on_event(move |t, d| {
            let Some(p) = w.upgrade() else { return false };
            if !t.starts_with("task.") {
                return true;
            }
            let id = d.s("id");
            let mut found = None;
            {
                let mut tasks = p.tasks.borrow_mut();
                if let Some(x) = tasks.iter_mut().find(|x| x.s("id") == id) {
                    if let (Some(o), Some(n)) = (x.as_object_mut(), d.as_object()) {
                        for (k, v) in n {
                            o.insert(k.clone(), v.clone());
                        }
                    }
                    found = Some(x.clone());
                }
            }
            match (t, found) {
                ("task.progress", Some(x)) => {
                    if !p.table.update(&x) {
                        p.show();
                    }
                }
                _ => p.clone().reload(),
            }
            true
        });
        let w = Rc::downgrade(&page);
        crate::transfers::on_change(move || {
            let Some(p) = w.upgrade() else { return false };
            p.show();
            true
        });
        page
    }

    fn show(&self) {
        let mut all: Vec<Value> = crate::transfers::jobs().iter().map(|j| j.json()).collect();
        all.extend(self.tasks.borrow().iter().cloned());
        let f = self.filter.borrow().clone();
        let rows: Vec<Value> = all
            .into_iter()
            .filter(|t| {
                let s = t.s("state");
                match f.as_str() {
                    "done" => s == "done" || s == "canceled",
                    "failed" => s == "failed",
                    _ => s == "running" || s == "queued" || s.is_empty(),
                }
            })
            .collect();
        self.table.set_rows(rows.clone());
        let text = tr(&format!("transfers.empty_{f}"));
        self.base.show_empty(&rows, "network-transmit-receive-symbolic", &text, "", None);
    }

    fn menu(self: &Rc<Self>, sel: Vec<Value>) -> Vec<ui::MenuItem> {
        let Some(t) = sel.first().cloned() else { return Vec::new() };
        let mut m = Vec::new();
        let s = t.s("state");
        if s == "running" || s == "queued" {
            let (w, sel2) = (Rc::downgrade(self), sel.clone());
            m.push(ui::mi(&tr("transfers.cancel"), "process-stop-symbolic", move || {
                for t in &sel2 {
                    if t.b("local") {
                        crate::transfers::cancel(&t.s("id"));
                        continue;
                    }
                    let (id, w) = (t.s("id"), w.clone());
                    super::run_op(async move { api::lpost(&format!("/tasks/{}/cancel", api::enc(&id)), serde_json::json!({})).await.map(|_| ()) }, move || {
                        if let Some(p) = w.upgrade() {
                            p.reload();
                        }
                    });
                }
            }));
        }
        if s == "failed" && !t.b("local") {
            let (w, sel2) = (Rc::downgrade(self), sel.clone());
            m.push(ui::mi(&tr("transfers.retry"), "view-refresh-symbolic", move || {
                for t in &sel2 {
                    let (id, w) = (t.s("id"), w.clone());
                    super::run_op(async move { api::lpost(&format!("/tasks/{}/retry", api::enc(&id)), serde_json::json!({})).await.map(|_| ()) }, move || {
                        if let Some(p) = w.upgrade() {
                            p.reload();
                        }
                    });
                }
            }));
        }
        let t2 = t.clone();
        m.push(ui::mi(&tr("transfers.reveal"), "folder-open-symbolic", move || reveal(&t2)));
        if let Some(f) = t.arr("failures").first() {
            m.push(ui::sep());
            m.push(ui::mi_note(&format!("{}: {}", f.s("path"), f.s("error"))));
        }
        m
    }
}

/// 打开所在位置：目标是统一路径时在文件页打开其所在目录，本机路径在文件管理器中打开所在目录。
fn reveal(t: &Value) {
    let sp = t.at("spec");
    let kind = sp.s("kind");
    let dst = if sp.s("dst").is_empty() && kind == "share_save" { sp.s("target") } else { sp.s("dst") };
    if kind == "download" && dst.starts_with('/') {
        let p = std::path::Path::new(&dst);
        ui::open_path(p.parent().unwrap_or(p));
    } else if !dst.is_empty() {
        crate::app::show_page("files", Some(paths::parent(&dst)));
    }
}

impl Page for TransfersPage {
    fn id(&self) -> &'static str {
        "transfers"
    }
    fn base(&self) -> &PageBase {
        &self.base
    }
    fn actions(self: Rc<Self>) -> Vec<gtk::Widget> {
        let w = Rc::downgrade(&self);
        vec![ui::icon_button("view-refresh-symbolic", &tr("common.refresh"), move || {
            if let Some(p) = w.upgrade() {
                p.reload();
            }
        })
        .upcast()]
    }
    fn reload(self: Rc<Self>) {
        let me = self.clone();
        let w = Rc::downgrade(&self);
        self.base.load(
            Rc::new(move || {
                if let Some(p) = w.upgrade() {
                    p.reload();
                }
            }),
            async move {
                let r = api::lget("/tasks", vec![("limit", Some("300".into()))]).await?;
                *me.tasks.borrow_mut() = r.items();
                me.show();
                Ok(())
            },
        );
    }
}
