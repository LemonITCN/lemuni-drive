//! 定时任务（对照 Web JobsView）：copy / sync / backup / upload 四类，cron 或间隔，过滤条件，运行记录。

use std::rc::Rc;

use gtk::prelude::*;
use lemuni_kit::{fmt, tr, tr_args, JsonExt};
use serde_json::{json, Value};

use super::{Page, PageBase};
use crate::state::api;
use crate::ui::{self, Choice, Col, Form, Sheet, Table};

pub struct JobsPage {
    base: PageBase,
    table: Rc<Table>,
}

pub fn schedule(j: &Value) -> String {
    let c = j.s("cron");
    if !c.is_empty() {
        return format!("cron  {c}");
    }
    let s = j.i("interval");
    if s > 0 {
        return if s % 3600 == 0 { tr_args("jobs.every_hours", &[("n", (s / 3600).to_string())]) } else { tr_args("jobs.every_minutes", &[("n", (s / 60).max(1).to_string())]) };
    }
    j.s("schedule")
}

impl JobsPage {
    pub fn new() -> Rc<JobsPage> {
        let page = Rc::new_cyclic(|w: &std::rc::Weak<JobsPage>| {
            let w2 = w.clone();
            let table = Table::new(vec![
                Col::widget("enabled", "", 40, move |j| {
                    let c = gtk::CheckButton::new();
                    c.set_active(j.b("enabled"));
                    c.set_tooltip_text(Some(&tr("jobs.enabled")));
                    let (id, w) = (j.i("id"), w2.clone());
                    c.connect_toggled(move |c| {
                        let on = c.is_active();
                        let w = w.clone();
                        super::run_op(async move { api::patch(&format!("/jobs/{id}"), json!({"enabled": on})).await.map(|_| ()) }, move || {
                            if let Some(p) = w.upgrade() {
                                p.reload();
                            }
                        });
                    });
                    c.upcast()
                }),
                Col::icon_text("name", &tr("jobs.col_name"), 180, |_| "alarm-symbolic".into(), |j| j.s("name")).sort_str(|j| j.s("name")),
                Col::text("kind", &tr("jobs.col_kind"), 80, |j| tr(&format!("jobs.kind.{}", j.s("kind")))).secondary(),
                Col::text("route", &tr("jobs.col_route"), 0, |j| format!("{}  →  {}", j.s("src"), j.s("dst"))).secondary().expand(),
                Col::text("schedule", &tr("jobs.col_schedule"), 120, schedule).secondary(),
                Col::text("last", &tr("jobs.col_last"), 170, |j| {
                    if j.b("running") {
                        return tr("task.state.running");
                    }
                    let st = j.s("last_state");
                    let prefix = if st.is_empty() { String::new() } else { format!("{} · ", tr(&format!("task.state.{st}"))) };
                    format!("{prefix}{}", fmt::date(&j.s("last_run")))
                })
                .secondary()
                .tint(|j| (j.s("last_state") == "failed").then_some("error")),
                Col::text("next", &tr("jobs.col_next"), 150, |j| if j.b("enabled") { fmt::date(&j.s("next_run")) } else { "—".into() })
                    .secondary()
                    .sort_num(|j| fmt::parse_time(&j.s("next_run")).unwrap_or(0) as f64),
            ]);
            JobsPage { base: PageBase::new(&table.scroll), table }
        });
        let w = Rc::downgrade(&page);
        *page.table.on_activate.borrow_mut() = Some(Rc::new(move |j| {
            if let Some(p) = w.upgrade() {
                p.edit(Some(j));
            }
        }));
        let w = Rc::downgrade(&page);
        *page.table.on_delete.borrow_mut() = Some(Rc::new(move |sel| {
            if let (Some(p), Some(j)) = (w.upgrade(), sel.first()) {
                p.remove(j.clone());
            }
        }));
        let w = Rc::downgrade(&page);
        *page.table.on_menu.borrow_mut() = Some(Rc::new(move |sel| {
            let (Some(p), Some(j)) = (w.upgrade(), sel.first().cloned()) else { return Vec::new() };
            let (a, b, c, d) = (p.clone(), p.clone(), p.clone(), p);
            let (j1, j2, j3, j4) = (j.clone(), j.clone(), j.clone(), j);
            vec![
                ui::mi(&tr("jobs.run"), "media-playback-start-symbolic", move || a.run_now(&j1)),
                ui::mi(&tr("jobs.runs"), "document-open-recent-symbolic", move || {
                    let _ = &b;
                    runs_sheet(j2.clone());
                }),
                ui::mi(&tr("common.edit"), "document-edit-symbolic", move || c.edit(Some(j3.clone()))),
                ui::sep(),
                ui::mi_danger(&tr("common.delete"), "user-trash-symbolic", move || d.remove(j4.clone())),
            ]
        }));
        let w = Rc::downgrade(&page);
        crate::state::on_event(move |t, d| {
            let Some(p) = w.upgrade() else { return false };
            if t == "task.done" && d.i("job_id") > 0 {
                p.reload();
            }
            true
        });
        page
    }

    pub fn edit(self: &Rc<Self>, j: Option<Value>) {
        let w = Rc::downgrade(self);
        job_editor(j, move || {
            if let Some(p) = w.upgrade() {
                p.reload();
            }
        });
    }

    fn run_now(self: &Rc<Self>, j: &Value) {
        let (id, me) = (j.i("id"), self.clone());
        super::run_op(async move { api::post(&format!("/jobs/{id}/run"), json!({})).await.map(|_| ()) }, move || me.clone().reload());
    }

    fn remove(self: &Rc<Self>, j: Value) {
        let me = self.clone();
        ui::spawn(async move {
            if !ui::confirm(&tr_args("jobs.delete_title", &[("name", j.s("name"))]), "", &tr("common.delete"), true).await {
                return;
            }
            let id = j.i("id");
            let m2 = me.clone();
            super::run_op(async move { api::delete(&format!("/jobs/{id}"), vec![]).await.map(|_| ()) }, move || m2.clone().reload());
        });
    }
}

impl Page for JobsPage {
    fn id(&self) -> &'static str {
        "jobs"
    }
    fn base(&self) -> &PageBase {
        &self.base
    }
    fn actions(self: Rc<Self>) -> Vec<gtk::Widget> {
        let (a, b) = (self.clone(), self.clone());
        vec![
            super::refresh_button(&self),
            ui::icon_button("media-playback-start-symbolic", &tr("jobs.run"), move || {
                if let Some(j) = a.table.selected().first() {
                    a.run_now(j);
                }
            })
            .upcast(),
            ui::icon_button("list-add-symbolic", &tr("jobs.add"), move || b.edit(None)).upcast(),
        ]
    }
    fn reload(self: Rc<Self>) {
        let me = self.clone();
        self.base.load(super::retry(&self), async move {
            let r = api::get("/jobs", vec![]).await?;
            let rows = r.items();
            me.table.set_rows(rows.clone());
            let w = Rc::downgrade(&me);
            me.base.show_empty(
                &rows,
                "alarm-symbolic",
                &tr("jobs.empty"),
                &tr("jobs.empty_detail"),
                Some((
                    tr("jobs.add"),
                    Rc::new(move || {
                        if let Some(p) = w.upgrade() {
                            p.edit(None);
                        }
                    }),
                )),
            );
            Ok(())
        });
    }
}

fn list(s: &str) -> Vec<String> {
    s.split(',').map(|x| x.trim().to_string()).filter(|x| !x.is_empty()).collect()
}

/// 新建 / 编辑定时任务。
pub fn job_editor(job: Option<Value>, on_saved: impl Fn() + 'static) -> Rc<Sheet> {
    let s = Sheet::new(&if job.is_none() { tr("jobs.add") } else { tr("jobs.edit") }, &tr("common.save"), 600);
    let name = ui::entry("", "");
    let kind = Choice::of(&[("copy", tr("jobs.kind.copy")), ("sync", tr("jobs.kind.sync")), ("backup", tr("jobs.kind.backup")), ("upload", tr("jobs.kind.upload"))], "copy");
    let src = ui::entry("", "/storage/path");
    src.set_hexpand(true);
    let dst = ui::entry("", "/storage/path");
    dst.set_hexpand(true);
    let mode = Choice::of(&[("interval", tr("jobs.mode_interval")), ("cron", tr("jobs.mode_cron"))], "interval");
    let interval = ui::entry("24", "");
    interval.set_width_chars(6);
    let unit = Choice::of(&[("60", tr("jobs.unit_minutes")), ("3600", tr("jobs.unit_hours")), ("86400", tr("jobs.unit_days"))], "3600");
    let cron = ui::entry("0 2 * * *", "");
    cron.set_width_chars(16);
    let include = ui::entry("", "*.log, *.txt");
    let exclude = ui::entry("", "*.tmp");
    let conflict = Choice::of(&[("skip", tr("conflict.skip")), ("overwrite", tr("conflict.overwrite")), ("rename", tr("conflict.rename")), ("error", tr("conflict.error"))], "skip");
    let mirror = ui::check(&tr("jobs.mirror"), false);
    let keep_count = ui::entry("", "");
    keep_count.set_width_chars(5);
    let keep_days = ui::entry("", "");
    keep_days.set_width_chars(5);
    let delete_source = ui::check(&tr("jobs.delete_source"), false);
    let enabled = ui::check(&tr("jobs.enabled"), true);

    let pick = |e: &gtk::Entry| {
        let e = e.clone();
        let b = gtk::Button::from_icon_name("folder-open-symbolic");
        b.set_tooltip_text(Some(&tr("picker.choose_folder")));
        b.connect_clicked(move |_| {
            let e = e.clone();
            ui::spawn(async move {
                let start = e.text().to_string();
                if let Some(p) = super::files::pick_folder(&tr("picker.choose_folder"), if start.starts_with('/') { &start } else { "/" }, &tr("common.choose"), true, false).await {
                    e.set_text(&p);
                }
            });
        });
        b
    };
    let src_pick = pick(&src);
    let src_row = ui::hbox(6);
    src_row.append(&src);
    src_row.append(&src_pick);
    let dst_row = ui::hbox(6);
    dst_row.append(&dst);
    dst_row.append(&pick(&dst));
    let interval_row = ui::hbox(6);
    interval_row.append(&interval);
    interval_row.append(&unit.widget);
    let sched = ui::hbox(6);
    sched.append(&mode.widget);
    sched.append(&interval_row);
    sched.append(&cron);
    sched.append(&ui::info(&tr("jobs.cron_info")));
    let keep_row = ui::hbox(6);
    keep_row.append(&ui::label(&tr("jobs.keep_count")));
    keep_row.append(&keep_count);
    keep_row.append(&ui::label(&tr("jobs.keep_days")));
    keep_row.append(&keep_days);

    let f = Form::new();
    f.add(&tr("jobs.col_name"), &name);
    f.add(&tr("jobs.col_kind"), &ui::with_info(&kind.widget, &tr("jobs.kind_info")));
    f.add(&tr("jobs.src"), &src_row);
    f.add(&tr("jobs.dst"), &dst_row);
    f.add(&tr("jobs.col_schedule"), &sched);
    f.add(&tr("jobs.include"), &include);
    f.add(&tr("jobs.exclude"), &exclude);
    f.add(&tr("jobs.conflict"), &conflict.widget);
    f.add_full(&mirror);
    let keep_label = f.add(&tr("jobs.keep"), &keep_row);
    f.add_full(&delete_source);
    f.add_full(&enabled);
    s.body.append(&f.grid);

    let update = {
        let (kind, mode, mirror, keep_row, keep_label, delete_source, src_pick, src, interval_row, cron) =
            (kind.clone(), mode.clone(), mirror.clone(), keep_row.clone(), keep_label.clone(), delete_source.clone(), src_pick.clone(), src.clone(), interval_row.clone(), cron.clone());
        Rc::new(move || {
            let k = kind.value();
            mirror.set_visible(k == "sync");
            keep_row.set_visible(k == "backup");
            keep_label.set_visible(k == "backup");
            delete_source.set_visible(k == "upload");
            src_pick.set_visible(k != "upload");
            src.set_placeholder_text(Some(&if k == "upload" { tr("jobs.src_local_ph") } else { "/storage/path".into() }));
            let c = mode.value() == "cron";
            interval_row.set_visible(!c);
            cron.set_visible(c);
        })
    };
    let u = update.clone();
    kind.on_change(move |_| u());
    let u = update.clone();
    mode.on_change(move |_| u());
    if let Some(j) = &job {
        name.set_text(&j.s("name"));
        kind.select(&j.s("kind"));
        kind.widget.set_sensitive(false);
        src.set_text(&j.s("src"));
        dst.set_text(&j.s("dst"));
        if !j.s("cron").is_empty() {
            mode.select("cron");
            cron.set_text(&j.s("cron"));
        } else {
            let sec = j.i("interval");
            if sec > 0 && sec % 86400 == 0 {
                unit.select("86400");
                interval.set_text(&(sec / 86400).to_string());
            } else if sec > 0 && sec % 3600 == 0 {
                unit.select("3600");
                interval.set_text(&(sec / 3600).to_string());
            } else {
                unit.select("60");
                interval.set_text(&(sec / 60).max(1).to_string());
            }
        }
        include.set_text(&j.strs("include").join(", "));
        exclude.set_text(&j.strs("exclude").join(", "));
        conflict.select(&if j.s("conflict").is_empty() { "skip".into() } else { j.s("conflict") });
        mirror.set_active(j.b("mirror"));
        if j.i("keep_count") > 0 {
            keep_count.set_text(&j.i("keep_count").to_string());
        }
        if j.i("keep_days") > 0 {
            keep_days.set_text(&j.i("keep_days").to_string());
        }
        delete_source.set_active(j.b("delete_source"));
        enabled.set_active(j.b("enabled"));
    }
    update();
    let weak = Rc::downgrade(&s);
    let on_saved = Rc::new(on_saved);
    s.on_ok(move || {
        let weak = weak.clone();
        let on_saved = on_saved.clone();
        let (name, kind, src, dst) = (name.text().trim().to_string(), kind.value(), src.text().trim().to_string(), dst.text().trim().to_string());
        let (mode, interval, unit, cron) = (mode.value(), interval.text().to_string(), unit.value(), cron.text().trim().to_string());
        let (include, exclude, conflict) = (list(&include.text()), list(&exclude.text()), conflict.value());
        let (mirror, keep_count, keep_days, delete_source, enabled) = (mirror.is_active(), keep_count.text().parse::<i64>().unwrap_or(0), keep_days.text().parse::<i64>().unwrap_or(0), delete_source.is_active(), enabled.is_active());
        let job = job.clone();
        async move {
            let Some(s) = weak.upgrade() else { return true };
            if name.is_empty() || src.is_empty() || dst.is_empty() {
                s.show_error(&tr("jobs.required"));
                return false;
            }
            let mut b = json!({"name": name, "kind": kind, "src": src, "dst": dst, "include": include, "exclude": exclude, "conflict": conflict, "enabled": enabled});
            if mode == "cron" {
                b["cron"] = json!(cron);
            } else {
                let n = interval.trim().parse::<i64>().unwrap_or(0);
                if n <= 0 {
                    s.show_error(&tr("jobs.bad_interval"));
                    return false;
                }
                b["interval"] = json!(n * unit.parse::<i64>().unwrap_or(60));
                b["cron"] = json!("");
            }
            match kind.as_str() {
                "sync" => b["mirror"] = json!(mirror),
                "backup" => {
                    b["keep_count"] = json!(keep_count);
                    b["keep_days"] = json!(keep_days);
                }
                "upload" => b["delete_source"] = json!(delete_source),
                _ => {}
            }
            let r = match &job {
                Some(j) => api::patch(&format!("/jobs/{}", j.i("id")), b).await,
                None => api::post("/jobs", b).await,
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

/// 运行记录。
pub fn runs_sheet(job: Value) -> Rc<Sheet> {
    let s = Sheet::new(&tr_args("jobs.runs_title", &[("name", job.s("name"))]), &tr("common.done"), 720);
    s.done_only();
    let t = Table::new(vec![
        Col::text("started", &tr("jobs.run_started"), 160, |r| fmt::date(&r.s("started"))),
        Col::text("state", &tr("transfers.col_state"), 100, |r| tr(&format!("task.state.{}", r.s("state")))).tint(|r| (r.s("state") == "failed").then_some("error")),
        Col::text("files", &tr("jobs.run_files"), 80, |r| r.i("files").to_string()).right(),
        Col::text("bytes", &tr("files.col_size"), 100, |r| fmt::bytes(r.i("bytes"))).right(),
        Col::text("error", &tr("jobs.run_error"), 0, |r| r.s("error")).secondary().expand(),
    ]);
    t.scroll.set_min_content_height(280);
    s.body.append(&t.scroll);
    let (t2, s2) = (t.clone(), Rc::downgrade(&s));
    let id = job.i("id");
    ui::spawn(async move {
        match api::get(&format!("/jobs/{id}/runs"), vec![("limit", Some("50".into()))]).await {
            Ok(r) => t2.set_rows(r.items()),
            Err(e) => {
                if let Some(s) = s2.upgrade() {
                    s.show_error(&e.text());
                }
            }
        }
    });
    s.present();
    s
}
