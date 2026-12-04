//! 文件浏览（desktop.md §6.2「文件浏览」，对照 Web views/files）：路径栏、列表 / 图标视图、排序、多选、
//! 拖进上传（文件与文件夹，大文件断点续传）、下载到本机、新建文件夹、改名、复制 / 移动（跨存储自动转任务）、
//! 删除进回收站、搜索（/fs/find）、属性（哈希、直链）、分享、内置预览。
//! 根目录列出存储与远程服务器及其状态（需要重新登录的醒目标记）。

use std::cell::{Cell, RefCell};
use std::path::PathBuf;
use std::rc::Rc;

use gtk::prelude::*;
use gtk::{gdk, gio, glib};
use lemuni_kit::{fmt, paths, prefs, tr, tr_args, JsonExt};
use serde_json::{json, Value};

use super::{icons, Page, PageBase};
use crate::state::{self, api};
use crate::ui::{self, Col, MenuItem, Sheet, Table};

pub struct FilesPage {
    /// 只盖住列表的状态区（空目录、出错）；路径栏一直在。
    base: PageBase,
    outer: gtk::Box,
    path: RefCell<String>,
    back: RefCell<Vec<String>>,
    forward: RefCell<Vec<String>>,
    entries: RefCell<Vec<Value>>,
    query: RefCell<String>,
    truncated: Cell<bool>,
    quota: RefCell<Value>,
    table: Rc<Table>,
    grid: gtk::FlowBox,
    views: gtk::Stack,
    crumbs: gtk::Box,
    footer: gtk::Label,
    footer_right: gtk::Label,
    spinner: gtk::Spinner,
    flash_gen: Cell<u64>,
    me: RefCell<std::rc::Weak<FilesPage>>,
}

fn kind_text(e: &Value) -> String {
    if e.at("kind").is_null() {
        return icons::kind(e);
    }
    match e.s("status").as_str() {
        "auth_expired" | "needs_login" => tr("files.needs_login"),
        "error" => tr("files.status_error"),
        "disabled" => tr("files.status_disabled"),
        _ => {
            if e.s("kind") == "remote" {
                return tr("files.kind_remote");
            }
            state::driver(&e.s("driver")).map(|d| lemuni_kit::bi(&d, "name", "name_en")).unwrap_or_else(|| e.s("driver"))
        }
    }
}

fn status_tint(e: &Value) -> Option<&'static str> {
    match e.s("status").as_str() {
        "auth_expired" | "needs_login" => Some("warning"),
        "error" => Some("error"),
        _ => None,
    }
}

impl FilesPage {
    pub fn new() -> Rc<FilesPage> {
        let table = Table::new(vec![
            Col::icon_text("name", &tr("files.col_name"), 0, icons::file, |e| e.s("name")).expand().sort_str(|e| e.s("name")),
            Col::text("location", &tr("files.col_location"), 220, |e| paths::parent(&e.s("path"))).secondary().sort_str(|e| e.s("path")),
            Col::text("modified", &tr("files.col_modified"), 160, |e| if e.at("kind").is_null() { fmt::date(&e.s("mod_time")) } else { "—".into() })
                .secondary()
                .sort_num(|e| fmt::parse_time(&e.s("mod_time")).unwrap_or(0) as f64),
            Col::text("size", &tr("files.col_size"), 96, |e| if e.b("is_dir") { "—".into() } else { fmt::bytes(e.i("size")) })
                .secondary()
                .right()
                .sort_num(|e| if e.b("is_dir") { -1.0 } else { e.f("size") }),
            Col::text("kind", &tr("files.col_kind"), 150, kind_text).secondary().tint(status_tint).sort_str(icons::kind),
        ]);
        table.set_key(|e| e.s("path"));
        table.set_pin_first(|e| e.b("is_dir"));
        table.set_column_visible("location", false);

        let grid = gtk::FlowBox::new();
        grid.set_selection_mode(gtk::SelectionMode::Multiple);
        grid.set_activate_on_single_click(false);
        grid.set_homogeneous(true);
        grid.set_max_children_per_line(30);
        grid.set_row_spacing(6);
        grid.set_column_spacing(6);
        grid.set_valign(gtk::Align::Start);
        ui::margin(&grid, 12);
        let grid_scroll = gtk::ScrolledWindow::builder().child(&grid).vexpand(true).hexpand(true).build();
        let views = gtk::Stack::new();
        views.add_named(&table.scroll, Some("list"));
        views.add_named(&grid_scroll, Some("icons"));
        views.set_vexpand(true);

        let crumbs = ui::hbox(0);
        let crumb_scroll = gtk::ScrolledWindow::builder().vscrollbar_policy(gtk::PolicyType::Never).hscrollbar_policy(gtk::PolicyType::External).child(&crumbs).hexpand(true).build();
        let spinner = gtk::Spinner::new();
        let footer = ui::small("");
        let footer_right = ui::small("");
        let bottom = ui::hbox(10);
        bottom.add_css_class("lmd-footer");
        bottom.append(&crumb_scroll);
        bottom.append(&spinner);
        bottom.append(&footer);
        bottom.append(&footer_right);

        let base = PageBase::new(&views);
        let outer = ui::vbox(0);
        outer.append(&base.root());
        outer.append(&bottom);
        let page = Rc::new(FilesPage {
            base,
            outer,
            path: RefCell::new("/".into()),
            back: RefCell::new(Vec::new()),
            forward: RefCell::new(Vec::new()),
            entries: RefCell::new(Vec::new()),
            query: RefCell::new(String::new()),
            truncated: Cell::new(false),
            quota: RefCell::new(Value::Null),
            table,
            grid,
            views,
            crumbs,
            footer,
            footer_right,
            spinner,
            flash_gen: Cell::new(0),
            me: RefCell::new(std::rc::Weak::new()),
        });
        *page.me.borrow_mut() = Rc::downgrade(&page);
        page.wire();
        page.apply_view_mode();
        page
    }

    fn me(&self) -> Rc<FilesPage> {
        self.me.borrow().upgrade().expect("files page alive")
    }

    fn wire(self: &Rc<Self>) {
        let w = Rc::downgrade(self);
        *self.table.on_activate.borrow_mut() = Some(Rc::new(move |e| {
            if let Some(p) = w.upgrade() {
                p.open(&e);
            }
        }));
        let w = Rc::downgrade(self);
        *self.table.on_menu.borrow_mut() = Some(Rc::new(move |sel| w.upgrade().map(|p| p.context_menu(sel)).unwrap_or_default()));
        let w = Rc::downgrade(self);
        *self.table.on_delete.borrow_mut() = Some(Rc::new(move |sel| {
            if let Some(p) = w.upgrade() {
                p.delete(sel);
            }
        }));
        let w = Rc::downgrade(self);
        *self.table.on_select.borrow_mut() = Some(Rc::new(move || {
            if let Some(p) = w.upgrade() {
                p.update_footer();
            }
        }));
        let w = Rc::downgrade(self);
        self.grid.connect_child_activated(move |_, child| {
            if let Some(p) = w.upgrade() {
                if let Some(e) = p.table.rows().get(child.index() as usize).cloned() {
                    p.open(&e);
                }
            }
        });
        let w = Rc::downgrade(self);
        self.grid.connect_selected_children_changed(move |_| {
            if let Some(p) = w.upgrade() {
                p.update_footer();
            }
        });
        // 图标视图右键
        let g = gtk::GestureClick::new();
        g.set_button(gdk::BUTTON_SECONDARY);
        let w = Rc::downgrade(self);
        g.connect_pressed(move |_, _, x, y| {
            let Some(p) = w.upgrade() else { return };
            if let Some(child) = p.grid.child_at_pos(x as i32, y as i32) {
                if !child.is_selected() {
                    p.grid.unselect_all();
                    p.grid.select_child(&child);
                }
            } else {
                p.grid.unselect_all();
            }
            let items = p.context_menu(p.selection());
            ui::popup_menu(&p.grid, x, y, items);
        });
        self.grid.add_controller(g);
        // 拖进上传（文件与文件夹）
        let drop = gtk::DropTarget::new(gdk::FileList::static_type(), gdk::DragAction::COPY);
        let w = Rc::downgrade(self);
        drop.connect_drop(move |_, value, _, _| {
            let Some(p) = w.upgrade() else { return false };
            let Ok(list) = value.get::<gdk::FileList>() else { return false };
            let files: Vec<PathBuf> = list.files().iter().filter_map(|f| f.path()).collect();
            if files.is_empty() || p.is_root() || !p.query.borrow().is_empty() {
                p.flash(&tr("files.pick_storage_first"));
                return false;
            }
            let dir = p.path();
            ui::spawn(async move { p.start_upload(files, dir).await });
            true
        });
        self.views.add_controller(drop);
        let w = Rc::downgrade(self);
        state::on_event(move |t, d| {
            let Some(p) = w.upgrade() else { return false };
            if t == "fs.changed" && p.query.borrow().is_empty() && crate::window::affects(&p.path(), d) {
                p.refresh_quietly();
            }
            if t == "storage.status" && p.is_root() {
                p.refresh_quietly();
            }
            true
        });
    }

    pub fn path(&self) -> String {
        self.path.borrow().clone()
    }

    fn is_root(&self) -> bool {
        self.path() == "/" && self.query.borrow().is_empty()
    }

    pub fn nav_buttons(self: &Rc<Self>) -> Vec<gtk::Widget> {
        let w = Rc::downgrade(self);
        let back = ui::icon_button("go-previous-symbolic", &tr("files.back"), move || {
            if let Some(p) = w.upgrade() {
                p.go_back();
            }
        });
        back.set_sensitive(!self.back.borrow().is_empty());
        let w = Rc::downgrade(self);
        let fwd = ui::icon_button("go-next-symbolic", &tr("files.forward"), move || {
            if let Some(p) = w.upgrade() {
                p.go_forward();
            }
        });
        fwd.set_sensitive(!self.forward.borrow().is_empty());
        let w = Rc::downgrade(self);
        let up = ui::icon_button("go-up-symbolic", &tr("files.up"), move || {
            if let Some(p) = w.upgrade() {
                p.go_up();
            }
        });
        up.set_sensitive(self.path() != "/");
        vec![back.upcast(), fwd.upcast(), up.upcast()]
    }

    // ---------- 视图 ----------

    fn view_mode(&self) -> String {
        prefs::get_str("file_view", "list")
    }

    pub fn set_view_mode(&self, m: &str) {
        if !state::selftest() {
            prefs::set("file_view", json!(m));
        }
        VIEW_OVERRIDE.with(|v| *v.borrow_mut() = Some(m.to_string()));
        self.apply_view_mode();
    }

    fn apply_view_mode(&self) {
        let m = VIEW_OVERRIDE.with(|v| v.borrow().clone()).unwrap_or_else(|| self.view_mode());
        if m == "icons" {
            self.fill_grid();
            self.views.set_visible_child_name("icons");
        } else {
            self.views.set_visible_child_name("list");
        }
    }

    fn icons_mode(&self) -> bool {
        self.views.visible_child_name().as_deref() == Some("icons")
    }

    fn fill_grid(&self) {
        while let Some(c) = self.grid.first_child() {
            self.grid.remove(&c);
        }
        for e in self.table.rows().iter().take(3000) {
            let v = ui::vbox(4);
            v.add_css_class("lmd-grid-item");
            v.set_size_request(104, -1);
            let i = ui::icon(&icons::file(e), 48);
            if !e.at("kind").is_null() {
                i.add_css_class("accent");
            }
            v.append(&i);
            let l = gtk::Label::new(Some(&e.s("name")));
            l.set_wrap(true);
            l.set_wrap_mode(gtk::pango::WrapMode::WordChar);
            l.set_lines(2);
            l.set_ellipsize(gtk::pango::EllipsizeMode::Middle);
            l.set_justify(gtk::Justification::Center);
            l.set_max_width_chars(14);
            if status_tint(e).is_some() {
                l.add_css_class("warning");
            }
            v.append(&l);
            v.set_tooltip_text(Some(&e.s("name")));
            self.grid.insert(&v, -1);
        }
    }

    pub fn selection(&self) -> Vec<Value> {
        if self.icons_mode() {
            let rows = self.table.rows();
            let mut idx: Vec<usize> = self.grid.selected_children().iter().map(|c| c.index() as usize).collect();
            idx.sort();
            return idx.into_iter().filter_map(|i| rows.get(i).cloned()).collect();
        }
        self.table.selected()
    }

    // ---------- 导航与加载 ----------

    pub fn navigate_to(self: &Rc<Self>, p: &str, record: bool) {
        let np = if p.is_empty() { "/".to_string() } else { p.to_string() };
        let cur = self.path();
        if record && np != cur {
            self.back.borrow_mut().push(cur);
            self.forward.borrow_mut().clear();
        }
        *self.path.borrow_mut() = np.clone();
        self.query.borrow_mut().clear();
        if let Some(w) = crate::window::main() {
            if !w.search.text().is_empty() {
                w.search.set_text("");
            }
            w.files_navigated(&np);
        }
        self.clone().reload();
    }

    pub fn go_back(self: &Rc<Self>) {
        let p = self.back.borrow_mut().pop();
        if let Some(p) = p {
            self.forward.borrow_mut().push(self.path());
            self.navigate_to(&p, false);
        }
    }

    pub fn go_forward(self: &Rc<Self>) {
        let p = self.forward.borrow_mut().pop();
        if let Some(p) = p {
            self.back.borrow_mut().push(self.path());
            self.navigate_to(&p, false);
        }
    }

    pub fn go_up(self: &Rc<Self>) {
        let p = self.path();
        if p != "/" {
            self.navigate_to(&paths::parent(&p), true);
        }
    }

    fn refresh_quietly(self: &Rc<Self>) {
        let p = self.path();
        let me = self.clone();
        ui::spawn(async move {
            let Ok(r) = api::get_t("/fs/list", vec![("path", Some(p.clone())), ("limit", Some("1000".into()))], 60).await else { return };
            if p == me.path() && me.query.borrow().is_empty() && r.s("next_cursor").is_empty() {
                *me.entries.borrow_mut() = r.items();
                me.show_entries();
            }
        });
    }

    fn show_entries(&self) {
        let q = self.query.borrow().clone();
        self.table.set_column_visible("location", !q.is_empty());
        let entries = self.entries.borrow().clone();
        self.table.set_rows(entries.clone());
        if self.icons_mode() {
            self.fill_grid();
        }
        let inner = self.base.clone();
        if entries.is_empty() {
            if !q.is_empty() {
                inner.show_empty(&[], "system-search-symbolic", &tr("files.no_results"), "", None);
            } else if self.path() == "/" {
                inner.show_empty(&[], "drive-harddisk-symbolic", &tr("files.no_storages"), &tr("files.no_storages_detail"), Some((tr("storages.add"), Rc::new(crate::pages::storages::add_storage_dialog))));
            } else {
                inner.show_empty(&[], "folder-symbolic", &tr("files.empty_folder"), &tr("files.drop_hint"), None);
            }
        } else {
            inner.hide_state();
        }
        self.rebuild_crumbs();
        self.update_footer();
    }

    fn rebuild_crumbs(&self) {
        while let Some(c) = self.crumbs.first_child() {
            self.crumbs.remove(&c);
        }
        let me = self.me();
        let add = |text: &str, icon: &str, target: String| {
            let b = gtk::Button::new();
            b.add_css_class("flat");
            let h = ui::hbox(4);
            if !icon.is_empty() {
                h.append(&ui::icon(icon, 14));
            }
            let l = gtk::Label::new(Some(text));
            l.add_css_class("lmd-small");
            h.append(&l);
            b.set_child(Some(&h));
            let w = Rc::downgrade(&me);
            b.connect_clicked(move |_| {
                if let Some(p) = w.upgrade() {
                    p.navigate_to(&target, true);
                }
            });
            self.crumbs.append(&b);
        };
        add(&tr("side.all_files"), "view-grid-symbolic", "/".into());
        let mut p = String::new();
        let roots = state::with(|s| s.root_entries.clone());
        for (i, c) in paths::components(&self.path()).iter().enumerate() {
            p = format!("{p}/{c}");
            let sep = ui::small("\u{203A}");
            self.crumbs.append(&sep);
            let icon = if i == 0 { roots.iter().find(|e| e.s("name") == *c).map(icons::file).unwrap_or_else(|| "folder-symbolic".into()) } else { "folder-symbolic".into() };
            add(c, &icon, p.clone());
        }
    }

    fn update_footer(&self) {
        let n = self.entries.borrow().len();
        let s = self.selection().len();
        let mut t = if s > 0 { tr_args("files.count_selected", &[("n", n.to_string()), ("s", s.to_string())]) } else { tr_args("files.count", &[("n", n.to_string())]) };
        if self.truncated.get() {
            t.push_str(" · ");
            t.push_str(&tr("files.truncated"));
        }
        self.footer.set_text(&t);
        let q = self.quota.borrow();
        if q.i("total") > 0 {
            self.footer_right.set_text(&tr_args("files.quota", &[("used", fmt::bytes(q.i("used"))), ("total", fmt::bytes(q.i("total")))]));
        } else {
            self.footer_right.set_text("");
        }
    }

    /// 文字提示（复制路径、转为传输任务等），几秒后恢复。
    pub fn flash(&self, text: &str) {
        self.footer.set_text(text);
        let g = self.flash_gen.get() + 1;
        self.flash_gen.set(g);
        let w = self.me.borrow().clone();
        glib::timeout_add_local_once(std::time::Duration::from_secs(3), move || {
            if let Some(p) = w.upgrade() {
                if p.flash_gen.get() == g {
                    p.update_footer();
                }
            }
        });
    }

    // ---------- 打开与操作 ----------

    pub fn open(self: &Rc<Self>, e: &Value) {
        if e.b("is_dir") {
            if matches!(e.s("status").as_str(), "auth_expired" | "needs_login") {
                // 需要重新登录的存储：直接打开它的登录对话框
                if e.s("kind") == "storage" {
                    crate::pages::storages::relogin_by_name(e.s("name"));
                } else {
                    crate::app::show_page("remotes", None);
                }
                return;
            }
            self.navigate_to(&e.s("path"), true);
        } else {
            crate::preview::open(e.clone());
        }
    }

    pub fn new_folder(self: &Rc<Self>) {
        if self.is_root() {
            crate::pages::storages::add_storage_dialog();
            return;
        }
        let me = self.clone();
        ui::spawn(async move {
            let Some(name) = ui::prompt(&tr("files.new_folder"), "", &tr("files.untitled_folder"), &tr("common.create"), false).await else { return };
            let name = name.trim().to_string();
            if name.is_empty() {
                return;
            }
            let p = paths::join(&me.path(), &name);
            let m2 = me.clone();
            super::run_op(async move { api::post("/fs/mkdir", json!({"path": p})).await.map(|_| ()) }, move || m2.refresh_quietly());
        });
    }

    pub fn rename_selection(self: &Rc<Self>) {
        let sel = self.selection();
        let Some(e) = sel.first().cloned() else { return };
        if sel.len() != 1 || !e.at("kind").is_null() {
            return;
        }
        let me = self.clone();
        ui::spawn(async move {
            let Some(name) = ui::prompt(&tr("files.rename"), "", &e.s("name"), &tr("files.rename"), false).await else { return };
            if name.is_empty() || name == e.s("name") {
                return;
            }
            let m2 = me.clone();
            super::run_op(async move { api::post("/fs/rename", json!({"path": e.s("path"), "new_name": name})).await.map(|_| ()) }, move || m2.refresh_quietly());
        });
    }

    pub fn delete_selection(self: &Rc<Self>) {
        self.delete(self.selection());
    }

    fn delete(self: &Rc<Self>, items: Vec<Value>) {
        let list: Vec<Value> = items.into_iter().filter(|e| e.at("kind").is_null()).collect();
        if list.is_empty() {
            return;
        }
        let me = self.clone();
        ui::spawn(async move {
            let msg = if list.len() == 1 { tr_args("files.delete_one", &[("name", list[0].s("name"))]) } else { tr_args("files.delete_many", &[("n", list.len().to_string())]) };
            if !ui::confirm(&msg, &tr("files.delete_detail"), &tr("files.delete"), false).await {
                return;
            }
            let m2 = me.clone();
            super::run_op(
                async move {
                    for e in list {
                        api::post("/fs/delete", json!({"path": e.s("path")})).await?;
                    }
                    Ok(())
                },
                move || m2.refresh_quietly(),
            );
        });
    }

    pub fn copy_path(self: &Rc<Self>) {
        let ps: Vec<String> = self.selection().iter().map(|e| e.s("path")).collect();
        ui::copy_text(&if ps.is_empty() { self.path() } else { ps.join("\n") });
        self.flash(&tr("files.path_copied"));
    }

    /// 复制 / 移动到另一个目录（跨存储时内核自动转为传输任务）。
    fn transfer(self: &Rc<Self>, items: Vec<Value>, mv: bool) {
        let list: Vec<Value> = items.into_iter().filter(|e| e.at("kind").is_null()).collect();
        if list.is_empty() {
            return;
        }
        let me = self.clone();
        ui::spawn(async move {
            let title = if mv { tr("files.move_to") } else { tr("files.copy_to") };
            let ok = if mv { tr("files.move") } else { tr("files.copy") };
            let Some(dir) = pick_folder(&title, &me.path(), &ok, false, false).await else { return };
            let ep = if mv { "/fs/move" } else { "/fs/copy" };
            let mut tasks = 0;
            for e in &list {
                let dst = paths::join(&dir, &e.s("name"));
                let body = json!({"src": e.s("path"), "dst": dst, "conflict": "error"});
                match api::post_t(ep, body, 120).await {
                    Ok(r) => {
                        if r.has("task") {
                            tasks += 1;
                        }
                    }
                    Err(err) if err.is_conflict() => {
                        let i = ui::choose(&tr_args("files.exists_title", &[("name", e.s("name"))]), &tr("files.exists_detail"), &[tr("files.keep_both"), tr("files.replace")], false).await;
                        if let Some(i) = i {
                            let b2 = json!({"src": e.s("path"), "dst": dst, "conflict": if i == 0 { "rename" } else { "overwrite" }});
                            match api::post_t(ep, b2, 120).await {
                                Ok(r) if r.has("task") => tasks += 1,
                                Ok(_) => {}
                                Err(err) => ui::error(&err).await,
                            }
                        }
                    }
                    Err(err) => {
                        ui::error(&err).await;
                        break;
                    }
                }
            }
            if tasks > 0 {
                me.flash(&tr_args("files.became_task", &[("n", tasks.to_string())]));
            }
            me.clone().reload();
        });
    }

    /// 下载到本机：本机模式用 download 传输任务（界面关掉也会继续）；管理服务器时任务会在服务器上运行，改为界面里流式下载。
    fn download_selection(self: &Rc<Self>) {
        let list: Vec<Value> = self.selection().into_iter().filter(|e| e.at("kind").is_null()).collect();
        if list.is_empty() || state::selftest() {
            return;
        }
        let me = self.clone();
        let dialog = gtk::FileChooserNative::new(Some(&tr("files.download")), crate::window::main_window().as_ref(), gtk::FileChooserAction::SelectFolder, Some(&tr("files.download_here")), Some(&tr("common.cancel")));
        let dl = lemuni_kit::daemon::home().join("Downloads");
        if dl.is_dir() {
            let _ = dialog.set_current_folder(Some(&gio::File::for_path(&dl)));
        }
        dialog.connect_response(move |d, resp| {
            if resp != gtk::ResponseType::Accept {
                return;
            }
            let Some(dir) = d.file().and_then(|f| f.path()) else { return };
            let list = list.clone();
            let me = me.clone();
            ui::spawn(async move {
                for e in &list {
                    let dst = dir.join(e.s("name"));
                    if state::is_managing() {
                        if e.b("is_dir") {
                            continue;
                        }
                        crate::transfers::download(&e.s("path"), e.i("size"), dst, |_| {});
                    } else if let Err(err) = api::lpost("/tasks", json!({"kind": "download", "src": e.s("path"), "dst": dst.display().to_string(), "conflict": "rename"})).await {
                        ui::error(&err).await;
                        return;
                    }
                }
                me.flash(&tr_args("files.download_started", &[("n", list.len().to_string())]));
            });
        });
        dialog.show();
        KEEP.with(|k| k.borrow_mut().push(dialog.upcast()));
    }

    pub fn choose_upload(self: &Rc<Self>, folders: bool) {
        if self.is_root() {
            self.flash(&tr("files.pick_storage_first"));
            return;
        }
        if state::selftest() {
            return;
        }
        let action = if folders { gtk::FileChooserAction::SelectFolder } else { gtk::FileChooserAction::Open };
        let dialog = gtk::FileChooserNative::new(Some(&tr("files.upload")), crate::window::main_window().as_ref(), action, Some(&tr("files.upload")), Some(&tr("common.cancel")));
        dialog.set_select_multiple(true);
        let me = self.clone();
        dialog.connect_response(move |d, resp| {
            if resp != gtk::ResponseType::Accept {
                return;
            }
            let files = d.files();
            let paths: Vec<PathBuf> = (0..files.n_items()).filter_map(|i| files.item(i).and_downcast::<gio::File>()).filter_map(|f| f.path()).collect();
            let me = me.clone();
            let dir = me.path();
            ui::spawn(async move { me.start_upload(paths, dir).await });
        });
        dialog.show();
        KEEP.with(|k| k.borrow_mut().push(dialog.upcast()));
    }

    /// 上传前检查重名（只看当前目录已有的条目）：替换 / 保留两者 / 取消。
    async fn start_upload(self: Rc<Self>, files: Vec<PathBuf>, dir: String) {
        let mut conflict = "error";
        if dir == self.path() {
            let names: Vec<String> = self.entries.borrow().iter().map(|e| e.s("name")).collect();
            let dup: Vec<String> = files.iter().filter_map(|f| f.file_name().map(|n| n.to_string_lossy().to_string())).filter(|n| names.contains(n)).collect();
            if !dup.is_empty() {
                let detail = if dup.len() > 1 { tr_args("files.exists_many", &[("n", dup.len().to_string())]) } else { tr("files.exists_detail") };
                match ui::choose(&tr_args("files.exists_title", &[("name", dup[0].clone())]), &detail, &[tr("files.keep_both"), tr("files.replace")], false).await {
                    Some(0) => conflict = "rename",
                    Some(1) => conflict = "overwrite",
                    _ => return,
                }
            }
        }
        let n = files.len();
        let w = Rc::downgrade(&self);
        crate::transfers::upload(files, &dir, conflict, move || {
            if let Some(p) = w.upgrade() {
                p.refresh_quietly();
            }
        });
        self.flash(&tr_args("files.upload_started", &[("n", n.to_string())]));
    }

    fn show_info(&self, e: Value) {
        info_sheet(e);
    }

    fn context_menu(self: &Rc<Self>, sel: Vec<Value>) -> Vec<MenuItem> {
        let mut m = Vec::new();
        let files: Vec<Value> = sel.iter().filter(|e| e.at("kind").is_null()).cloned().collect();
        let root = self.is_root();
        let w = Rc::downgrade(self);
        let me = move || w.upgrade();
        if sel.is_empty() {
            if !root {
                let a = me.clone();
                m.push(ui::mi(&tr("files.new_folder"), "folder-new-symbolic", move || {
                    if let Some(p) = a() {
                        p.new_folder();
                    }
                }));
                let a = me.clone();
                m.push(ui::mi(&tr("files.upload_files"), "document-send-symbolic", move || {
                    if let Some(p) = a() {
                        p.choose_upload(false);
                    }
                }));
                let a = me.clone();
                m.push(ui::mi(&tr("files.upload_folder"), "folder-symbolic", move || {
                    if let Some(p) = a() {
                        p.choose_upload(true);
                    }
                }));
                m.push(ui::sep());
            }
            let a = me.clone();
            m.push(ui::mi(&tr("common.refresh"), "view-refresh-symbolic", move || {
                if let Some(p) = a() {
                    p.reload();
                }
            }));
            return m;
        }
        if sel.len() == 1 {
            let e = sel[0].clone();
            let dir = e.b("is_dir");
            let (a, e2) = (me.clone(), e.clone());
            m.push(ui::mi(&if dir { tr("files.open") } else { tr("files.quicklook") }, if dir { "folder-open-symbolic" } else { "view-reveal-symbolic" }, move || {
                if let Some(p) = a() {
                    p.open(&e2);
                }
            }));
            if !self.query.borrow().is_empty() {
                let (a, e2) = (me.clone(), e.clone());
                m.push(ui::mi(&tr("files.show_in_folder"), "go-jump-symbolic", move || {
                    if let Some(p) = a() {
                        p.navigate_to(&paths::parent(&e2.s("path")), true);
                    }
                }));
            }
            if !e.at("kind").is_null() {
                m.push(ui::sep());
                if e.s("kind") == "storage" {
                    m.push(ui::mi(&tr("files.manage_storage"), "drive-harddisk-symbolic", || crate::app::show_page("storages", None)));
                } else {
                    m.push(ui::mi(&tr("nav.remotes"), "network-workgroup-symbolic", || crate::app::show_page("remotes", None)));
                }
                let p = e.s("path");
                m.push(ui::mi(&tr("files.copy_path"), "edit-copy-symbolic", move || ui::copy_text(&p)));
                return m;
            }
        } else if files.iter().all(|e| !e.b("is_dir")) {
            let list = sel.clone();
            m.push(ui::mi(&tr("files.quicklook"), "view-reveal-symbolic", move || {
                for e in list.iter().take(5) {
                    crate::preview::open(e.clone());
                }
            }));
        }
        if files.is_empty() {
            return m;
        }
        m.push(ui::sep());
        let a = me.clone();
        m.push(ui::mi(&format!("{}…", tr("files.download")), "folder-download-symbolic", move || {
            if let Some(p) = a() {
                p.download_selection();
            }
        }));
        let (a, f) = (me.clone(), files.clone());
        m.push(ui::mi(&tr("files.copy_to"), "edit-copy-symbolic", move || {
            if let Some(p) = a() {
                p.transfer(f.clone(), false);
            }
        }));
        let (a, f) = (me.clone(), files.clone());
        m.push(ui::mi(&tr("files.move_to"), "go-next-symbolic", move || {
            if let Some(p) = a() {
                p.transfer(f.clone(), true);
            }
        }));
        if files.len() == 1 {
            let a = me.clone();
            m.push(ui::mi(&tr("files.rename"), "document-edit-symbolic", move || {
                if let Some(p) = a() {
                    p.rename_selection();
                }
            }));
        }
        m.push(ui::sep());
        let (a, e) = (me.clone(), files[0].clone());
        m.push(ui::mi(&tr("files.get_info"), "document-properties-symbolic", move || {
            if let Some(p) = a() {
                p.show_info(e.clone());
            }
        }));
        let ps: Vec<String> = files.iter().map(|e| e.s("path")).collect();
        m.push(ui::mi(&tr("files.share"), "emblem-shared-symbolic", move || {
            share_sheet(ps.clone());
        }));
        let a = me.clone();
        m.push(ui::mi(&tr("files.copy_path"), "edit-copy-symbolic", move || {
            if let Some(p) = a() {
                p.copy_path();
            }
        }));
        m.push(ui::sep());
        let (a, f) = (me.clone(), files.clone());
        m.push(ui::mi_danger(&tr("files.delete"), "user-trash-symbolic", move || {
            if let Some(p) = a() {
                p.delete(f.clone());
            }
        }));
        m
    }
}

thread_local! {
    static VIEW_OVERRIDE: RefCell<Option<String>> = const { RefCell::new(None) };
    /// 文件选择器在回应之前不能被释放
    static KEEP: RefCell<Vec<glib::Object>> = const { RefCell::new(Vec::new()) };
}

impl Page for FilesPage {
    fn id(&self) -> &'static str {
        "files"
    }
    fn base(&self) -> &PageBase {
        &self.base
    }
    fn root(&self) -> gtk::Widget {
        self.outer.clone().upcast()
    }
    fn title(&self) -> String {
        let q = self.query.borrow();
        if !q.is_empty() {
            return tr_args("files.search_title", &[("q", q.clone())]);
        }
        let p = self.path();
        if p == "/" {
            tr("side.all_files")
        } else {
            paths::base(&p)
        }
    }
    fn subtitle(&self) -> String {
        let p = self.path();
        if p == "/" {
            String::new()
        } else {
            p
        }
    }
    fn actions(self: Rc<Self>) -> Vec<gtk::Widget> {
        let w = Rc::downgrade(&self);
        let newf = ui::icon_button("folder-new-symbolic", &tr("files.new_folder"), move || {
            if let Some(p) = w.upgrade() {
                p.new_folder();
            }
        });
        let up = gtk::MenuButton::new();
        up.set_icon_name("document-send-symbolic");
        up.add_css_class("flat");
        up.set_tooltip_text(Some(&tr("files.upload")));
        let pop = gtk::Popover::new();
        let w1 = Rc::downgrade(&self);
        let w2 = Rc::downgrade(&self);
        let pop2 = pop.clone();
        let b = ui::menu_box(
            &[
                ui::mi(&tr("files.upload_files"), "text-x-generic-symbolic", move || {
                    if let Some(p) = w1.upgrade() {
                        p.choose_upload(false);
                    }
                }),
                ui::mi(&tr("files.upload_folder"), "folder-symbolic", move || {
                    if let Some(p) = w2.upgrade() {
                        p.choose_upload(true);
                    }
                }),
            ],
            Rc::new(move || pop2.popdown()),
        );
        pop.set_child(Some(&b));
        up.set_popover(Some(&pop));
        let list = gtk::ToggleButton::new();
        list.set_icon_name("view-list-symbolic");
        list.set_tooltip_text(Some(&tr("files.as_list")));
        let grid = gtk::ToggleButton::new();
        grid.set_icon_name("view-grid-symbolic");
        grid.set_tooltip_text(Some(&tr("files.as_icons")));
        grid.set_group(Some(&list));
        if self.icons_mode() {
            grid.set_active(true);
        } else {
            list.set_active(true);
        }
        let w = Rc::downgrade(&self);
        grid.connect_toggled(move |b| {
            if let Some(p) = w.upgrade() {
                p.set_view_mode(if b.is_active() { "icons" } else { "list" });
            }
        });
        let seg = ui::hbox(0);
        seg.add_css_class("linked");
        seg.append(&list);
        seg.append(&grid);
        vec![seg.upcast(), up.upcast(), newf.upcast()]
    }
    fn reload(self: Rc<Self>) {
        let p = self.path();
        let q = self.query.borrow().clone();
        self.spinner.start();
        let me = self.clone();
        let retry: Rc<dyn Fn()> = {
            let w = Rc::downgrade(&self);
            Rc::new(move || {
                if let Some(p) = w.upgrade() {
                    p.reload();
                }
            })
        };
        self.base.load(retry, async move {
            let res: Result<(), lemuni_kit::http::Error> = async {
                let mut all = Vec::new();
                let more;
                if q.is_empty() {
                    let mut cursor: Option<String> = None;
                    loop {
                        let r = api::get_t("/fs/list", vec![("path", Some(p.clone())), ("cursor", cursor.clone()), ("limit", Some("1000".into()))], 60).await?;
                        all.extend(r.items());
                        let next = r.s("next_cursor");
                        if next.is_empty() || all.len() >= 5000 {
                            more = !next.is_empty();
                            break;
                        }
                        cursor = Some(next);
                    }
                } else {
                    let pat = if q.contains('*') || q.contains('?') { q.clone() } else { format!("*{q}*") };
                    let r = api::get_t("/fs/find", vec![("path", Some(p.clone())), ("name", Some(pat)), ("limit", Some("1000".into()))], 120).await?;
                    all = r.items();
                    more = !r.s("next_cursor").is_empty();
                }
                if me.path() != p || *me.query.borrow() != q {
                    return Ok(());
                }
                *me.entries.borrow_mut() = all;
                me.truncated.set(more);
                me.show_entries();
                if p != "/" && q.is_empty() {
                    *me.quota.borrow_mut() = api::get("/quota", vec![("path", Some(p.clone()))]).await.unwrap_or(Value::Null);
                } else {
                    *me.quota.borrow_mut() = Value::Null;
                }
                me.update_footer();
                Ok(())
            }
            .await;
            me.spinner.stop();
            res
        });
        self.rebuild_crumbs();
    }
    fn searchable(&self) -> bool {
        true
    }
    fn search(self: Rc<Self>, q: String) {
        let q = q.trim().to_string();
        if *self.query.borrow() == q {
            return;
        }
        *self.query.borrow_mut() = q;
        self.clone().reload();
        if let Some(w) = crate::window::main() {
            w.refresh_header();
        }
    }
    fn navigate(self: Rc<Self>, path: String) {
        let record = path != self.path();
        self.navigate_to(&path, record);
    }
    fn as_files(self: Rc<Self>) -> Option<Rc<FilesPage>> {
        Some(self)
    }
}

// ---------- 选择目录（存储里的目录） ----------

/// 选择统一路径里的一个目录：路径框 + 子目录列表。allow_root：允许选 /（全部）；local_only：只列本机（不经管理代理）。
pub async fn pick_folder(title: &str, start: &str, ok: &str, allow_root: bool, local_only: bool) -> Option<String> {
    if state::selftest() {
        return None;
    }
    let s = folder_picker(title, start, ok, allow_root, local_only);
    let (tx, rx) = async_channel::bounded::<Option<String>>(1);
    let t = tx.clone();
    let entry = s.1.clone();
    let sheet = s.0.clone();
    s.0.ok.connect_clicked(move |_| {
        let v = entry.text().trim().to_string();
        if !v.starts_with('/') || (!allow_root && v == "/") {
            sheet.show_error(&tr("picker.invalid"));
            return;
        }
        let _ = t.try_send(Some(v));
    });
    s.0.on_close(move || {
        let _ = tx.try_send(None);
    });
    s.0.present();
    let r = rx.recv().await.unwrap_or(None);
    s.0.close();
    r
}

/// 选择目录对话框（自测也直接取图）。
pub fn folder_picker(title: &str, start: &str, ok: &str, allow_root: bool, local_only: bool) -> (Rc<Sheet>, gtk::Entry) {
    let s = Sheet::new(title, ok, 520);
    let entry = ui::entry(start, "/");
    entry.set_hexpand(true);
    let up = gtk::Button::from_icon_name("go-up-symbolic");
    up.set_tooltip_text(Some(&tr("files.up")));
    let row = ui::hbox(6);
    row.append(&ui::secondary(&tr("picker.path")));
    row.append(&entry);
    row.append(&up);
    s.body.append(&row);
    let list = gtk::ListBox::new();
    list.add_css_class("navigation-sidebar");
    let scroll = gtk::ScrolledWindow::builder().child(&list).min_content_height(280).hscrollbar_policy(gtk::PolicyType::Never).build();
    scroll.add_css_class("frame");
    s.body.append(&scroll);
    let _ = allow_root;
    let current = Rc::new(RefCell::new(String::new()));
    let load: Rc<dyn Fn(String)> = {
        let (list, entry, current) = (list.clone(), entry.clone(), current.clone());
        Rc::new(move |dir: String| {
            *current.borrow_mut() = dir.clone();
            entry.set_text(&dir);
            let list = list.clone();
            let current = current.clone();
            ui::spawn(async move {
                let c = if local_only { state::local() } else { state::api() };
                let d2 = dir.clone();
                let r = api::run(c, move |c| c.get_t("/fs/list", &[("path", Some(d2)), ("limit", Some("1000".into()))], 60)).await;
                if *current.borrow() != dir {
                    return;
                }
                while let Some(ch) = list.first_child() {
                    list.remove(&ch);
                }
                match r {
                    Ok(v) => {
                        let mut dirs: Vec<Value> = v.items().into_iter().filter(|e| e.b("is_dir")).collect();
                        dirs.sort_by(|a, b| ui::natural_cmp(&a.s("name"), &b.s("name")));
                        for e in dirs {
                            let row = gtk::ListBoxRow::new();
                            let h = ui::hbox(8);
                            h.append(&ui::icon(&icons::file(&e), 16));
                            h.append(&ui::label(&e.s("name")));
                            row.set_child(Some(&h));
                            row.set_widget_name(&e.s("path"));
                            list.append(&row);
                        }
                    }
                    Err(e) => {
                        let row = gtk::ListBoxRow::new();
                        let l = ui::wrap(&e.text());
                        l.add_css_class("error");
                        row.set_child(Some(&l));
                        row.set_selectable(false);
                        list.append(&row);
                    }
                }
            });
        })
    };
    let l2 = load.clone();
    list.connect_row_activated(move |_, row| {
        let p = row.widget_name().to_string();
        if p.starts_with('/') {
            l2(p);
        }
    });
    let l2 = load.clone();
    let cur = current.clone();
    up.connect_clicked(move |_| {
        let p = cur.borrow().clone();
        l2(paths::parent(&p));
    });
    let l2 = load.clone();
    entry.connect_activate(move |e| {
        let t = e.text().trim().to_string();
        if t.starts_with('/') {
            l2(t);
        }
    });
    load(if start.starts_with('/') { start.to_string() } else { "/".into() });
    (s, entry)
}

// ---------- 属性与分享 ----------

/// 属性（desktop.md §6.2：哈希、直链）：GET /fs/stat，按需 /fs/hash、/fs/link。
pub fn info_sheet(entry: Value) -> Rc<Sheet> {
    let s = Sheet::new(&entry.s("name"), &tr("common.done"), 540);
    s.done_only();
    let head = ui::hbox(12);
    head.append(&ui::icon(&icons::file(&entry), 40));
    let hv = ui::vbox(2);
    hv.append(&ui::heading(&entry.s("name")));
    let mut sub = icons::kind(&entry);
    if !entry.b("is_dir") {
        sub.push_str(" · ");
        sub.push_str(&fmt::bytes(entry.i("size")));
    }
    hv.append(&ui::secondary(&sub));
    head.append(&hv);
    s.body.append(&head);
    s.body.append(&ui::separator());
    let grid_holder = ui::vbox(0);
    s.body.append(&grid_holder);
    let fill = {
        let holder = grid_holder.clone();
        move |e: &Value| {
            while let Some(c) = holder.first_child() {
                holder.remove(&c);
            }
            let f = ui::Form::new();
            let mut rows: Vec<(String, String)> = vec![(tr("info.path"), e.s("path")), (tr("files.col_modified"), fmt::date(&e.s("mod_time")))];
            if !e.b("is_dir") {
                let n = e.i("size");
                rows.push((tr("files.col_size"), if n < 1000 { fmt::bytes(n) } else { format!("{} ({n} B)", fmt::bytes(n)) }));
            }
            if !e.s("mime").is_empty() {
                rows.push(("MIME".into(), e.s("mime")));
            }
            if !e.s("storage").is_empty() {
                rows.push((tr("info.storage"), e.s("storage")));
            }
            if !e.s("id").is_empty() {
                rows.push((tr("info.driver_id"), e.s("id")));
            }
            if let Some(h) = e.at("hashes").as_object() {
                let mut ks: Vec<&String> = h.keys().collect();
                ks.sort();
                for k in ks {
                    rows.push((k.to_uppercase(), lemuni_kit::json::as_text(&h[k])));
                }
            }
            for (k, v) in rows {
                let l = ui::mono(&v);
                l.set_max_width_chars(48);
                f.add(&k, &l);
            }
            holder.append(&f.grid);
        }
    };
    fill(&entry);
    if !entry.b("is_dir") {
        let algo = ui::Choice::of(&[("md5", "MD5".into()), ("sha1", "SHA-1".into()), ("sha256", "SHA-256".into())], "md5");
        let out = ui::mono("");
        out.set_visible(false);
        let link_out = ui::mono("");
        link_out.set_visible(false);
        let (o, p, a) = (out.clone(), entry.s("path"), algo.clone());
        let hash = ui::button(&tr("info.compute_hash"), move || {
            o.set_visible(true);
            o.set_text(&tr("info.computing"));
            let (o, p, al) = (o.clone(), p.clone(), a.value());
            ui::spawn(async move {
                match api::get_t("/fs/hash", vec![("path", Some(p)), ("algo", Some(al.clone()))], 600).await {
                    Ok(r) => o.set_text(&format!("{}: {}", al.to_uppercase(), r.s("hash"))),
                    Err(e) => o.set_text(&e.text()),
                }
            });
        });
        let (o, p) = (link_out.clone(), entry.s("path"));
        let link = ui::button(&tr("info.get_link"), move || {
            o.set_visible(true);
            o.set_text(&tr("info.computing"));
            let (o, p) = (o.clone(), p.clone());
            ui::spawn(async move {
                match api::post("/fs/link", json!({"path": p, "expires_seconds": 900, "download": true})).await {
                    Ok(r) => {
                        ui::copy_text(&r.s("url"));
                        o.set_text(&format!("{}\n{}", r.s("url"), tr_args("info.link_expires", &[("t", fmt::date(&r.s("expires")))])));
                    }
                    Err(e) => o.set_text(&e.text()),
                }
            });
        });
        s.body.append(&ui::separator());
        let row = ui::hbox(8);
        row.append(&algo.widget);
        row.append(&hash);
        row.append(&ui::spacer());
        row.append(&link);
        s.body.append(&row);
        s.body.append(&out);
        s.body.append(&link_out);
    }
    let p = entry.s("path");
    ui::spawn(async move {
        if let Ok(e) = api::get("/fs/stat", vec![("path", Some(p))]).await {
            fill(&e);
        }
    });
    s.present();
    s
}

/// 分享（驱动原生分享链接，POST /shares）。
pub fn share_sheet(paths_: Vec<String>) -> Rc<Sheet> {
    let s = Sheet::new(&tr("files.share"), &tr("share.create"), 480);
    let what = if paths_.len() == 1 { paths_[0].clone() } else { tr_args("files.count", &[("n", paths_.len().to_string())]) };
    s.body.append(&ui::secondary(&what));
    let expiry = ui::Choice::of(&[("86400", tr("share.1d")), ("604800", tr("share.7d")), ("2592000", tr("share.30d")), ("0", tr("share.never"))], "604800");
    let pw = ui::entry("", &tr("share.password_ph"));
    let f = ui::Form::new();
    f.add(&tr("share.expiry"), &expiry.widget);
    f.add(&tr("share.password"), &ui::with_info(&pw, &tr("share.password_info")));
    s.body.append(&f.grid);
    let result = ui::mono("");
    result.set_visible(false);
    s.body.append(&result);
    let weak = Rc::downgrade(&s);
    s.on_ok(move || {
        let (weak, paths_, expiry, pw, result) = (weak.clone(), paths_.clone(), expiry.value(), pw.text().to_string(), result.clone());
        async move {
            let Some(s) = weak.upgrade() else { return true };
            if result.is_visible() {
                return true;
            }
            let mut b = json!({"paths": paths_, "expires_seconds": expiry.parse::<i64>().unwrap_or(0)});
            if !pw.is_empty() {
                b["password"] = json!(pw);
            }
            match api::post("/shares", b).await {
                Ok(r) => {
                    let mut text = r.s("url");
                    if !r.s("password").is_empty() {
                        text.push_str(&format!("\n{}: {}", tr("share.password"), r.s("password")));
                    }
                    ui::copy_text(&text);
                    result.set_text(&text);
                    result.set_visible(true);
                    s.ok.set_label(&tr("common.done"));
                    s.cancel.set_visible(false);
                    false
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
