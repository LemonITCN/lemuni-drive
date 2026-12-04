//! 挂载（对照 Web MountsView）：方式（/mounts/backends，Linux 为内核的 FUSE）、挂载点（默认 ~/LemuniDrive/<名字>）、
//! 缓存模式、只读、释放缓存、失败重试。Linux 没有系统级占位（docs/desktop.md §9.4），虚拟盘 + 缓存上限 +「释放缓存」等效。

use std::rc::Rc;

use gtk::prelude::*;
use lemuni_kit::{daemon, fmt, paths, tr, tr_args, JsonExt};
use serde_json::{json, Value};

use super::{Page, PageBase};
use crate::state::{self, api};
use crate::ui::{self, Choice, Col, Sheet, Table};

pub struct MountsPage {
    base: PageBase,
    table: Rc<Table>,
}

fn home_short(p: &str) -> String {
    let h = daemon::home().display().to_string();
    if !h.is_empty() && h != "/" && p.starts_with(&h) {
        format!("~{}", &p[h.len()..])
    } else {
        p.to_string()
    }
}

fn backend_text(m: &Value) -> String {
    let b = if m.s("backend").is_empty() { m.s("kind") } else { m.s("backend") };
    format!("{} · {}", tr(&format!("mounts.backend.{b}")), tr(&format!("mounts.cache.{}", m.s("cache_mode"))))
}

impl MountsPage {
    pub fn new() -> Rc<MountsPage> {
        let table = Table::new(vec![
            Col::icon_text("name", &tr("mounts.col_name"), 150, |_| "media-removable-symbolic".into(), |m| m.s("name")).sort_str(|m| m.s("name")),
            Col::text("source", &tr("mounts.col_source"), 170, |m| m.s("source")).secondary(),
            Col::text("mountpoint", &tr("mounts.col_mountpoint"), 0, |m| home_short(&m.s("mountpoint"))).secondary().expand(),
            Col::text("backend", &tr("mounts.col_backend"), 160, backend_text).secondary(),
            Col::widget("state", &tr("transfers.col_state"), 120, |m| {
                let s = if m.s("state").is_empty() { m.s("status") } else { m.s("state") };
                let kind = match s.as_str() {
                    "mounted" => "ok",
                    "error" => "error",
                    _ => "muted",
                };
                let v = ui::status(&tr(&format!("mounts.state.{s}")), kind);
                if !m.s("error").is_empty() {
                    v.set_tooltip_text(Some(&m.s("error")));
                }
                v.upcast()
            }),
            Col::text("cache", &tr("mounts.col_cache"), 140, |m| {
                let mut t = fmt::bytes(m.i("cache_used"));
                if m.i("pending_uploads") > 0 {
                    t.push_str(" · ");
                    t.push_str(&tr_args("mounts.pending", &[("n", m.i("pending_uploads").to_string())]));
                }
                t
            })
            .secondary()
            .right()
            .tint(|m| (m.i("failed_uploads") > 0).then_some("error")),
        ]);
        let page = Rc::new(MountsPage { base: PageBase::new(&table.scroll), table });
        *page.table.on_activate.borrow_mut() = Some(Rc::new(|m| ui::open_path(std::path::Path::new(&m.s("mountpoint")))));
        let w = Rc::downgrade(&page);
        *page.table.on_menu.borrow_mut() = Some(Rc::new(move |sel| {
            let (Some(p), Some(m)) = (w.upgrade(), sel.first().cloned()) else { return Vec::new() };
            let mut items = Vec::new();
            let mp = m.s("mountpoint");
            items.push(ui::mi(&tr("mounts.open"), "folder-open-symbolic", move || ui::open_path(std::path::Path::new(&mp))));
            let (a, id) = (p.clone(), m.i("id"));
            items.push(ui::mi(&tr("mounts.free"), "edit-clear-symbolic", move || {
                let a = a.clone();
                super::run_op(async move { api::post(&format!("/mounts/{id}/free"), json!({})).await.map(|_| ()) }, move || a.clone().reload());
            }));
            let (a, id) = (p.clone(), m.i("id"));
            items.push(ui::mi(&tr("mounts.retry"), "view-refresh-symbolic", move || {
                let a = a.clone();
                super::run_op(async move { api::post(&format!("/mounts/{id}/retry"), json!({})).await.map(|_| ()) }, move || a.clone().reload());
            }));
            let wd = m.at("webdav").s("url");
            if !wd.is_empty() {
                items.push(ui::mi(&tr("mounts.copy_webdav"), "edit-copy-symbolic", move || ui::copy_text(&wd)));
            }
            items.push(ui::sep());
            let a = p.clone();
            items.push(ui::mi_danger(&tr("mounts.remove"), "media-eject-symbolic", move || a.remove(m.clone())));
            items
        }));
        page
    }

    pub fn add(self: &Rc<Self>) {
        let w = Rc::downgrade(self);
        mount_editor(move || {
            if let Some(p) = w.upgrade() {
                p.reload();
            }
        });
    }

    fn remove(self: &Rc<Self>, m: Value) {
        let me = self.clone();
        ui::spawn(async move {
            let mut detail = tr("mounts.remove_detail");
            let pending = m.i("pending_uploads");
            if pending > 0 {
                detail.push('\n');
                detail.push_str(&tr_args("mounts.remove_pending", &[("n", pending.to_string())]));
            }
            if !ui::confirm(&tr_args("mounts.remove_title", &[("name", m.s("name"))]), &detail, &tr("mounts.remove"), pending > 0).await {
                return;
            }
            let id = m.i("id");
            let m2 = me.clone();
            super::run_op(async move { api::delete(&format!("/mounts/{id}"), vec![]).await.map(|_| ()) }, move || m2.clone().reload());
        });
    }
}

impl Page for MountsPage {
    fn id(&self) -> &'static str {
        "mounts"
    }
    fn base(&self) -> &PageBase {
        &self.base
    }
    fn actions(self: Rc<Self>) -> Vec<gtk::Widget> {
        let a = self.clone();
        vec![super::refresh_button(&self), ui::icon_button("list-add-symbolic", &tr("mounts.add"), move || a.add()).upcast()]
    }
    fn reload(self: Rc<Self>) {
        let me = self.clone();
        self.base.load(super::retry(&self), async move {
            let r = if state::is_managing() { api::get("/mounts", vec![]).await? } else { api::lget("/mounts", vec![]).await? };
            let rows = r.items();
            if !state::is_managing() {
                state::with_mut(|s| s.mounts = rows.clone());
            }
            me.table.set_rows(rows.clone());
            let w = Rc::downgrade(&me);
            me.base.show_empty(
                &rows,
                "media-removable-symbolic",
                &tr("mounts.empty"),
                &tr("mounts.empty_detail"),
                Some((
                    tr("mounts.add"),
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

/// 新建挂载。
pub fn mount_editor(on_saved: impl Fn() + 'static) -> Rc<Sheet> {
    let s = Sheet::new(&tr("mounts.add"), &tr("mounts.mount"), 580);
    let source = ui::entry("/", "");
    source.set_hexpand(true);
    let name = ui::entry("", &tr("mounts.name_ph"));
    let mountpoint = ui::entry("", "");
    mountpoint.set_hexpand(true);
    let backend = Choice::new(&[], "");
    let cache = Choice::of(&[("full", tr("mounts.cache.full")), ("writes", tr("mounts.cache.writes")), ("off", tr("mounts.cache.off"))], "full");
    let read_only = ui::check(&tr("storages.read_only"), false);
    let suggest = {
        let (source, name, mountpoint) = (source.clone(), name.clone(), mountpoint.clone());
        Rc::new(move |keep_name: bool| {
            if !keep_name {
                let b = paths::base(&source.text());
                name.set_text(if b == "/" { "LemuniDrive" } else { &b });
            }
            let n = name.text().to_string();
            mountpoint.set_text(&daemon::home().join("LemuniDrive").join(if n.is_empty() { "LemuniDrive" } else { &n }).display().to_string());
        })
    };
    let pick_src = gtk::Button::from_icon_name("folder-open-symbolic");
    {
        let (source, sg) = (source.clone(), suggest.clone());
        pick_src.connect_clicked(move |_| {
            let (source, sg) = (source.clone(), sg.clone());
            ui::spawn(async move {
                if let Some(p) = super::files::pick_folder(&tr("mounts.col_source"), &source.text(), &tr("common.choose"), true, false).await {
                    source.set_text(&p);
                    sg(false);
                }
            });
        });
    }
    let pick_mp = gtk::Button::from_icon_name("folder-open-symbolic");
    {
        let mp = mountpoint.clone();
        pick_mp.connect_clicked(move |_| {
            if state::selftest() {
                return;
            }
            let d = gtk::FileChooserNative::new(Some(&tr("mounts.col_mountpoint")), crate::window::main_window().as_ref(), gtk::FileChooserAction::SelectFolder, Some(&tr("common.choose")), Some(&tr("common.cancel")));
            let mp = mp.clone();
            d.connect_response(move |d, r| {
                if r == gtk::ResponseType::Accept {
                    if let Some(p) = d.file().and_then(|f| f.path()) {
                        mp.set_text(&p.display().to_string());
                    }
                }
            });
            d.show();
            KEEP.with(|k| k.borrow_mut().push(d));
        });
    }
    {
        let sg = suggest.clone();
        name.connect_changed(move |_| sg(true));
    }
    let r1 = ui::hbox(6);
    r1.append(&source);
    r1.append(&pick_src);
    let r2 = ui::hbox(6);
    r2.append(&mountpoint);
    r2.append(&pick_mp);
    let f = ui::Form::new();
    f.add(&tr("mounts.col_source"), &r1);
    f.add(&tr("mounts.col_name"), &name);
    f.add(&tr("mounts.col_mountpoint"), &r2);
    f.add(&tr("mounts.col_backend"), &ui::with_info(&backend.widget, &tr("mounts.backend_info")));
    f.add(&tr("mounts.col_cache_mode"), &ui::with_info(&cache.widget, &tr("mounts.cache_info")));
    f.add_full(&read_only);
    s.body.append(&f.grid);
    suggest(false);
    {
        let backend = backend.clone();
        ui::spawn(async move {
            let r = api::get("/mounts/backends", vec![]).await.map(|r| r.items()).unwrap_or_default();
            let mut opts = Vec::new();
            let mut def = String::new();
            for b in &r {
                let mut label = tr(&format!("mounts.backend.{}", b.s("kind")));
                if !b.b("available") {
                    label = format!("{label} — {}", tr("mounts.unavailable"));
                }
                opts.push((b.s("kind"), label));
                if b.b("default") || (def.is_empty() && b.b("available")) {
                    def = b.s("kind");
                }
            }
            backend.set_options(&opts, &def);
            let reasons: Vec<String> = r.iter().filter(|b| !b.b("available") && !b.s("reason").is_empty()).map(|b| format!("{}: {}", b.s("kind"), b.s("reason"))).collect();
            if !reasons.is_empty() {
                backend.widget.set_tooltip_text(Some(&reasons.join("\n")));
            }
        });
    }
    let weak = Rc::downgrade(&s);
    let on_saved = Rc::new(on_saved);
    s.on_ok(move || {
        let weak = weak.clone();
        let on_saved = on_saved.clone();
        let b = json!({"source": source.text().to_string(), "name": name.text().to_string(), "mountpoint": mountpoint.text().to_string(),
                       "backend": backend.value(), "cache_mode": cache.value(), "read_only": read_only.is_active()});
        async move {
            match api::post_t("/mounts", b, 60).await {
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

thread_local! {
    static KEEP: std::cell::RefCell<Vec<gtk::FileChooserNative>> = const { std::cell::RefCell::new(Vec::new()) };
}
