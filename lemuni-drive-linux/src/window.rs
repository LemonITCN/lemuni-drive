//! 主窗口（docs/desktop.md §6.1）：只用来「用」存储。GTK 标题栏 HeaderBar（标题、页面操作、文件页的前进后退与搜索）、
//! 左侧边栏（位置：全部文件、每个存储与远程服务器、「添加存储…」；文件：传输、回收站、定时任务；
//! 底部是当前身份与齿轮按钮），横条（后台服务已停止、需要重启、正在管理服务器），右侧内容区按页切换。
//! 存储、挂载、远程服务器、账号、令牌、审计、设置、关于都在设置窗口（settings_window.rs）。窗口最小 900 × 560，记住大小。

use std::cell::RefCell;
use std::collections::HashMap;
use std::rc::Rc;

use gtk::prelude::*;
use gtk::{gio, glib};
use lemuni_kit::{paths, prefs, tr, tr_args, JsonExt};
use serde_json::Value;

use crate::pages::{self, Page};
use crate::state;
use crate::ui;

thread_local! {
    static MAIN: RefCell<Option<Rc<MainWindow>>> = const { RefCell::new(None) };
}

pub fn main() -> Option<Rc<MainWindow>> {
    MAIN.with(|m| m.borrow().clone())
}

pub fn main_window() -> Option<gtk::Window> {
    main().map(|m| m.window.clone().upcast())
}

/// 侧栏的一行：页面 id（文件页另带统一路径；storage 记下存储名供右键菜单用）。
#[derive(Clone)]
struct SideEntry {
    id: String,
    path: Option<String>,
    storage: Option<String>,
}

pub struct MainWindow {
    pub window: gtk::ApplicationWindow,
    title: gtk::Label,
    subtitle: gtk::Label,
    actions: gtk::Box,
    nav: gtk::Box,
    pub search: gtk::SearchEntry,
    sidebar: gtk::ListBox,
    side_entries: RefCell<Vec<Option<SideEntry>>>,
    side_footer: gtk::Box,
    banners: gtk::Box,
    stack: gtk::Stack,
    root: gtk::Stack,
    pages: RefCell<HashMap<&'static str, Rc<dyn Page>>>,
    current: RefCell<String>,
    suppress_side: std::cell::Cell<bool>,
    booted: std::cell::Cell<bool>,
}

impl MainWindow {
    pub fn new(app: &gtk::Application) -> Rc<MainWindow> {
        let window = gtk::ApplicationWindow::builder()
            .application(app)
            .title("LemuniDrive")
            .default_width(prefs::get_i64("window_width", 1180) as i32)
            .default_height(prefs::get_i64("window_height", 740) as i32)
            .icon_name(crate::app::APP_ID)
            .build();
        window.set_size_request(900, 560);
        if prefs::get_bool("window_maximized", false) && !state::selftest() {
            window.maximize();
        }
        let header = gtk::HeaderBar::new();
        let tbox = ui::vbox(0);
        tbox.set_valign(gtk::Align::Center);
        let title = gtk::Label::new(Some("LemuniDrive"));
        title.add_css_class("title");
        let subtitle = gtk::Label::new(None);
        subtitle.add_css_class("subtitle");
        subtitle.add_css_class("dim-label");
        subtitle.set_visible(false);
        ui::ellipsize(&title);
        subtitle.set_ellipsize(gtk::pango::EllipsizeMode::Middle);
        subtitle.set_max_width_chars(60);
        tbox.append(&title);
        tbox.append(&subtitle);
        header.set_title_widget(Some(&tbox));
        let nav = ui::hbox(0);
        nav.add_css_class("linked");
        header.pack_start(&nav);
        let actions = ui::hbox(2);
        let search = gtk::SearchEntry::new();
        search.set_placeholder_text(Some(&tr("files.search_placeholder")));
        search.set_width_chars(22);
        search.set_visible(false);
        header.pack_end(&search);
        header.pack_end(&actions);
        window.set_titlebar(Some(&header));

        let sidebar = gtk::ListBox::new();
        sidebar.add_css_class("navigation-sidebar");
        sidebar.set_selection_mode(gtk::SelectionMode::Single);
        let side_scroll = gtk::ScrolledWindow::builder().hscrollbar_policy(gtk::PolicyType::Never).child(&sidebar).vexpand(true).build();
        let side_footer = ui::hbox(6);
        side_footer.add_css_class("lmd-sidebar-footer");
        let side = ui::vbox(0);
        side.append(&side_scroll);
        side.append(&side_footer);
        side.set_size_request(200, -1);

        let banners = ui::vbox(0);
        let stack = gtk::Stack::new();
        stack.set_vexpand(true);
        stack.set_hexpand(true);
        stack.set_transition_type(gtk::StackTransitionType::None);
        let content = ui::vbox(0);
        content.append(&banners);
        content.append(&stack);

        let paned = gtk::Paned::new(gtk::Orientation::Horizontal);
        paned.set_start_child(Some(&side));
        paned.set_end_child(Some(&content));
        paned.set_resize_start_child(false);
        paned.set_shrink_start_child(false);
        paned.set_position(prefs::get_i64("sidebar_width", 220) as i32);
        paned.connect_position_notify(|p| {
            if !state::selftest() && p.position() > 120 {
                prefs::set("sidebar_width", serde_json::json!(p.position()));
            }
        });

        let root = gtk::Stack::new();
        let loading = ui::vbox(0);
        let sp = gtk::Spinner::new();
        sp.set_size_request(32, 32);
        sp.start();
        sp.set_valign(gtk::Align::Center);
        sp.set_vexpand(true);
        loading.append(&sp);
        root.add_named(&loading, Some("loading"));
        root.add_named(&paned, Some("main"));
        root.set_visible_child_name("loading");
        window.set_child(Some(&root));

        let w = Rc::new(MainWindow {
            window,
            title,
            subtitle,
            actions,
            nav,
            search,
            sidebar,
            side_entries: RefCell::new(Vec::new()),
            side_footer,
            banners,
            stack,
            root,
            pages: RefCell::new(HashMap::new()),
            current: RefCell::new(String::new()),
            suppress_side: std::cell::Cell::new(false),
            booted: std::cell::Cell::new(false),
        });
        MAIN.with(|m| *m.borrow_mut() = Some(w.clone()));
        w.wire();
        w
    }

    fn wire(self: &Rc<Self>) {
        let weak = Rc::downgrade(self);
        self.sidebar.connect_row_selected(move |_, row| {
            let (Some(w), Some(row)) = (weak.upgrade(), row) else { return };
            if w.suppress_side.get() {
                return;
            }
            let e = w.side_entries.borrow().get(row.index() as usize).cloned().flatten();
            if let Some(e) = e {
                if e.id == "add-storage" {
                    // 不是页面：打开添加对话框，选中项回到当前页
                    let cur = w.current.borrow().clone();
                    w.select_sidebar(&cur, &w.files_path());
                    crate::pages::storages::add_storage_dialog();
                    return;
                }
                w.show(&e.id, e.path.clone());
            }
        });
        // 侧栏右键：存储的重新登录 / 编辑 / 在设置中管理
        let gesture = gtk::GestureClick::new();
        gesture.set_button(3);
        let weak = Rc::downgrade(self);
        gesture.connect_pressed(move |g, _, x, y| {
            let Some(w) = weak.upgrade() else { return };
            let Some(row) = w.sidebar.row_at_y(y as i32) else { return };
            let e = w.side_entries.borrow().get(row.index() as usize).cloned().flatten();
            let Some(name) = e.and_then(|e| e.storage) else { return };
            g.set_state(gtk::EventSequenceState::Claimed);
            let (n1, n2) = (name.clone(), name);
            let items = vec![
                ui::mi(&tr("storages.relogin"), "dialog-password-symbolic", move || crate::pages::storages::relogin_by_name(n1.clone())),
                ui::mi(&tr("common.edit"), "document-edit-symbolic", move || crate::pages::storages::edit_by_name(n2.clone())),
                ui::sep(),
                ui::mi(&tr("side.manage_in_settings"), "emblem-system-symbolic", || {
                    crate::settings_window::open(Some("storages"));
                }),
            ];
            ui::popup_menu(&w.sidebar, x, y, items);
        });
        self.sidebar.add_controller(gesture);
        let weak = Rc::downgrade(self);
        self.search.connect_search_changed(move |s| {
            let Some(w) = weak.upgrade() else { return };
            if let Some(p) = w.current_page() {
                if p.searchable() {
                    p.search(s.text().to_string());
                }
            }
        });
        // 记住窗口大小
        self.window.connect_close_request(|w| {
            if !state::selftest() {
                let (dw, dh) = w.default_size();
                prefs::set("window_maximized", serde_json::json!(w.is_maximized()));
                if !w.is_maximized() && dw > 0 && dh > 0 {
                    prefs::set("window_width", serde_json::json!(dw));
                    prefs::set("window_height", serde_json::json!(dh));
                }
            }
            glib::Propagation::Proceed
        });
        let weak = Rc::downgrade(self);
        state::on_changed(move || {
            let Some(w) = weak.upgrade() else { return false };
            if w.booted.get() {
                w.refresh_sidebar();
                w.refresh_banners();
            }
            true
        });
        self.install_actions();
    }

    /// 快捷键（§6.3）：Ctrl+Shift+N 新建文件夹、F2 改名、Delete 删除、F5 / Ctrl+R 刷新、Ctrl+F 搜索、
    /// Alt+↑ 上一级、Alt+← / Alt+→ 后退前进、Ctrl+Alt+C 复制路径、Ctrl+, 设置。
    fn install_actions(self: &Rc<Self>) {
        let add = |name: &str, f: Rc<dyn Fn(&Rc<MainWindow>)>| {
            let a = gio::SimpleAction::new(name, None);
            let weak = Rc::downgrade(self);
            a.connect_activate(move |_, _| {
                if let Some(w) = weak.upgrade() {
                    f(&w);
                }
            });
            self.window.add_action(&a);
        };
        add("refresh", Rc::new(|w| w.reload_current()));
        add("find", Rc::new(|w| {
            if w.search.is_visible() {
                w.search.grab_focus();
            }
        }));
        add("settings", Rc::new(|_| {
            crate::settings_window::open(None);
        }));
        let files = |f: fn(&Rc<pages::files::FilesPage>)| -> Rc<dyn Fn(&Rc<MainWindow>)> {
            Rc::new(move |w: &Rc<MainWindow>| {
                if w.current.borrow().as_str() == "files" {
                    if let Some(p) = w.page("files").as_files() {
                        f(&p);
                    }
                }
            })
        };
        add("new-folder", files(|p| p.new_folder()));
        add("rename", files(|p| p.rename_selection()));
        add("delete", files(|p| p.delete_selection()));
        add("go-up", files(|p| p.go_up()));
        add("go-back", files(|p| p.go_back()));
        add("go-forward", files(|p| p.go_forward()));
        add("copy-path", files(|p| p.copy_path()));
        if let Some(app) = self.window.application() {
            for (a, keys) in [
                ("win.refresh", &["F5", "<Control>r"][..]),
                ("win.find", &["<Control>f"][..]),
                ("win.settings", &["<Control>comma"][..]),
                ("win.new-folder", &["<Control><Shift>n"][..]),
                ("win.rename", &["F2"][..]),
                ("win.go-up", &["<Alt>Up"][..]),
                ("win.go-back", &["<Alt>Left"][..]),
                ("win.go-forward", &["<Alt>Right"][..]),
                ("win.copy-path", &["<Control><Alt>c"][..]),
            ] {
                app.set_accels_for_action(a, keys);
            }
        }
    }

    /// 握手成功：进入主界面。
    pub fn enter_main(self: &Rc<Self>) {
        self.booted.set(true);
        self.root.set_visible_child_name("main");
        self.refresh_sidebar();
        self.refresh_banners();
        let cur = self.current.borrow().clone();
        if cur.is_empty() {
            self.show("files", Some("/".into()));
        } else {
            self.reload_current();
        }
    }

    /// 握手失败：整窗说明。
    pub fn show_blocked(self: &Rc<Self>, kind: &str, message: &str, detail: &str) {
        if let Some(old) = self.root.child_by_name("blocked") {
            self.root.remove(&old);
        }
        let weak = Rc::downgrade(self);
        let view = crate::boot::blocked_view(kind, message, detail, move |r| {
            if let Some(w) = weak.upgrade() {
                crate::app::after_boot(&w, r);
            }
        });
        self.root.add_named(&view, Some("blocked"));
        self.root.set_visible_child_name("blocked");
        self.title.set_text("LemuniDrive");
        self.subtitle.set_visible(false);
        self.clear_header();
    }

    pub fn show_loading(&self) {
        self.root.set_visible_child_name("loading");
    }

    fn clear_header(&self) {
        while let Some(c) = self.actions.first_child() {
            self.actions.remove(&c);
        }
        while let Some(c) = self.nav.first_child() {
            self.nav.remove(&c);
        }
        self.search.set_visible(false);
    }

    /// 取（必要时新建）一页。
    pub fn page(self: &Rc<Self>, id: &str) -> Rc<dyn Page> {
        if let Some(p) = self.pages.borrow().get(id) {
            return p.clone();
        }
        let p: Rc<dyn Page> = match id {
            "files" => pages::files::FilesPage::new(),
            "transfers" => pages::transfers::TransfersPage::new(),
            "trash" => pages::trash::TrashPage::new(),
            "jobs" => pages::jobs::JobsPage::new(),
            _ => pages::files::FilesPage::new(),
        };
        let key: &'static str = p.id();
        self.stack.add_named(&p.root(), Some(key));
        self.pages.borrow_mut().insert(key, p.clone());
        p
    }

    pub fn current_page(&self) -> Option<Rc<dyn Page>> {
        let cur = self.current.borrow().clone();
        self.pages.borrow().get(cur.as_str()).cloned()
    }

    /// 切到某一页（文件页可带路径）。
    pub fn show(self: &Rc<Self>, id: &str, path: Option<String>) {
        // 管理类页面在设置窗口里
        if crate::settings_window::is_settings_id(id) {
            crate::settings_window::open(Some(id));
            return;
        }
        let p = self.page(id);
        let changed = self.current.borrow().as_str() != p.id();
        *self.current.borrow_mut() = p.id().to_string();
        self.stack.set_visible_child_name(p.id());
        if id == "files" {
            p.clone().navigate(path.unwrap_or_else(|| "/".into()));
        } else if changed || !p.base().loaded() {
            p.clone().reload();
        }
        self.refresh_header();
        self.select_sidebar(id, &self.files_path());
    }

    fn files_path(&self) -> String {
        self.pages.borrow().get("files").and_then(|p| p.clone().as_files()).map(|f| f.path()).unwrap_or_else(|| "/".into())
    }

    pub fn reload_current(self: &Rc<Self>) {
        if let Some(p) = self.current_page() {
            p.reload();
        }
    }

    /// 标题、副标题、操作按钮、搜索框按当前页刷新。
    pub fn refresh_header(self: &Rc<Self>) {
        self.clear_header();
        let Some(p) = self.current_page() else { return };
        self.title.set_text(&p.title());
        let sub = p.subtitle();
        self.subtitle.set_text(&sub);
        self.subtitle.set_visible(!sub.is_empty());
        for a in p.clone().actions() {
            self.actions.append(&a);
        }
        if p.id() == "files" {
            if let Some(f) = p.clone().as_files() {
                for b in f.nav_buttons() {
                    self.nav.append(&b);
                }
            }
        }
        self.search.set_visible(p.searchable());
    }

    // ---------- 侧栏 ----------

    pub fn refresh_sidebar(self: &Rc<Self>) {
        self.suppress_side.set(true);
        while let Some(c) = self.sidebar.first_child() {
            self.sidebar.remove(&c);
        }
        let mut entries: Vec<Option<SideEntry>> = Vec::new();
        let add_group = |entries: &mut Vec<Option<SideEntry>>, title: &str| {
            let row = gtk::ListBoxRow::new();
            row.set_selectable(false);
            row.set_activatable(false);
            let l = ui::label(title);
            l.add_css_class("lmd-sidebar-group");
            row.set_child(Some(&l));
            self.sidebar.append(&row);
            entries.push(None);
        };
        let add_item = |entries: &mut Vec<Option<SideEntry>>, e: SideEntry, title: &str, icon: &str, tint: Option<&str>, attention: bool, badge: String| {
            let row = gtk::ListBoxRow::new();
            let h = ui::hbox(8);
            let i = ui::icon(icon, 16);
            if let Some(t) = tint {
                i.add_css_class(t);
            }
            h.append(&i);
            let l = ui::label(title);
            ui::ellipsize(&l);
            l.set_hexpand(true);
            if let Some(t) = tint {
                l.add_css_class(t);
            }
            h.append(&l);
            if attention {
                let w = ui::icon("dialog-warning-symbolic", 14);
                if let Some(t) = tint {
                    w.add_css_class(t);
                }
                w.set_tooltip_text(Some(&tr("files.needs_login")));
                h.append(&w);
            }
            if !badge.is_empty() {
                let b = gtk::Label::new(Some(&badge));
                b.add_css_class("lmd-badge");
                h.append(&b);
            }
            row.set_child(Some(&h));
            row.set_tooltip_text(Some(title));
            self.sidebar.append(&row);
            entries.push(Some(e));
        };
        let page = |id: &str| SideEntry { id: id.into(), path: None, storage: None };
        add_group(&mut entries, &tr("side.locations"));
        add_item(&mut entries, SideEntry { id: "files".into(), path: Some("/".into()), storage: None }, &tr("side.all_files"), "view-grid-symbolic", None, false, String::new());
        let roots = state::with(|s| s.root_entries.clone());
        for e in roots {
            let remote = e.s("kind") == "remote";
            let status = e.s("status");
            let (tint, attention) = match status.as_str() {
                "auth_expired" | "needs_login" => (Some("warning"), true),
                "error" => (Some("error"), true),
                "disabled" => (Some("dim-label"), false),
                _ => (None, false),
            };
            let storage = if remote { None } else { Some(e.s("name")) };
            add_item(&mut entries, SideEntry { id: "files".into(), path: Some(e.s("path")), storage }, &e.s("name"), if remote { "network-workgroup-symbolic" } else { pages::icons::driver(&e.s("driver")) }, tint, attention, String::new());
        }
        // 末尾「添加存储…」：直接打开添加对话框
        {
            let row = gtk::ListBoxRow::new();
            let h = ui::hbox(8);
            let i = ui::icon("list-add-symbolic", 16);
            i.add_css_class("dim-label");
            h.append(&i);
            let l = ui::label(&tr("side.add_storage"));
            l.add_css_class("dim-label");
            ui::ellipsize(&l);
            h.append(&l);
            row.set_child(Some(&h));
            self.sidebar.append(&row);
            entries.push(Some(page("add-storage")));
        }
        add_group(&mut entries, &tr("side.files"));
        let n = state::with(|s| s.running.len()) + crate::transfers::active_count();
        add_item(&mut entries, page("transfers"), &tr("nav.transfers"), "network-transmit-receive-symbolic", None, false, if n > 0 { n.to_string() } else { String::new() });
        add_item(&mut entries, page("trash"), &tr("nav.trash"), "user-trash-symbolic", None, false, String::new());
        if state::has("jobs") {
            add_item(&mut entries, page("jobs"), &tr("nav.jobs"), "alarm-symbolic", None, false, String::new());
        }
        *self.side_entries.borrow_mut() = entries;
        self.suppress_side.set(false);
        let cur = self.current.borrow().clone();
        self.select_sidebar(&cur, &self.files_path());
        self.refresh_footer();
    }

    fn select_sidebar(&self, id: &str, path: &str) {
        let want_path = if id == "files" {
            let top = paths::components(path).first().map(|c| format!("/{c}")).unwrap_or_else(|| "/".into());
            Some(top)
        } else {
            None
        };
        let entries = self.side_entries.borrow().clone();
        let mut idx = entries.iter().position(|e| e.as_ref().is_some_and(|e| e.id == id && (want_path.is_none() || e.path == want_path)));
        if idx.is_none() && id == "files" {
            idx = entries.iter().position(|e| e.as_ref().is_some_and(|e| e.id == "files" && e.path.as_deref() == Some("/")));
        }
        self.suppress_side.set(true);
        match idx.and_then(|i| self.sidebar.row_at_index(i as i32)) {
            Some(r) => self.sidebar.select_row(Some(&r)),
            None => self.sidebar.unselect_all(),
        }
        self.suppress_side.set(false);
    }

    /// 文件页换了目录后同步侧栏选中项。
    pub fn files_navigated(self: &Rc<Self>, path: &str) {
        if self.current.borrow().as_str() == "files" {
            self.select_sidebar("files", path);
            self.refresh_header();
        }
    }

    fn refresh_footer(&self) {
        while let Some(c) = self.side_footer.first_child() {
            self.side_footer.remove(&c);
        }
        if let Some(m) = state::with(|s| s.managing.clone()) {
            self.side_footer.append(&ui::icon("network-workgroup-symbolic", 16));
            let l = ui::label(&m.s("name"));
            l.add_css_class("heading");
            ui::ellipsize(&l);
            l.set_hexpand(true);
            self.side_footer.append(&l);
            let b = ui::button(&tr("banner.back_local"), crate::app::stop_managing);
            b.add_css_class("flat");
            self.side_footer.append(&b);
        } else {
            let i = ui::icon("avatar-default-symbolic", 16);
            i.add_css_class("dim-label");
            self.side_footer.append(&i);
            let who = state::with(|s| if s.info.b("local_owner") { tr("side.local_owner") } else { s.info.at("user").s("username") });
            let l = ui::secondary(&who);
            ui::ellipsize(&l);
            l.set_hexpand(true);
            self.side_footer.append(&l);
        }
        let gear = ui::icon_button("emblem-system-symbolic", &tr("nav.settings"), || {
            crate::settings_window::open(None);
        });
        gear.set_valign(gtk::Align::Center);
        self.side_footer.append(&gear);
    }

    // ---------- 横条 ----------

    pub fn refresh_banners(self: &Rc<Self>) {
        while let Some(c) = self.banners.first_child() {
            self.banners.remove(&c);
        }
        let (connected, restart, managing) = state::with(|s| (s.connected, s.needs_restart, s.managing.clone()));
        if !connected && self.booted.get() && !state::selftest() {
            self.banners.append(&banner("error", "dialog-warning-symbolic", &tr("banner.stopped"), Some((tr("banner.start"), Rc::new(crate::app::start_daemon_from_banner)))));
        }
        if restart {
            self.banners.append(&banner("warn", "view-refresh-symbolic", &tr("banner.restart"), Some((tr("banner.restart_now"), Rc::new(crate::app::restart_daemon_ui)))));
        }
        if let Some(m) = managing {
            self.banners.append(&banner("info", "network-workgroup-symbolic", &tr_args("banner.managing", &[("name", m.s("name"))]), Some((tr("banner.back_local"), Rc::new(crate::app::stop_managing)))));
        }
    }
}

fn banner(kind: &str, icon: &str, text: &str, action: Option<(String, Rc<dyn Fn()>)>) -> gtk::Box {
    let h = ui::hbox(10);
    h.add_css_class("lmd-banner");
    h.add_css_class(kind);
    h.append(&ui::icon(icon, 16));
    let l = ui::label(text);
    l.set_wrap(true);
    l.set_hexpand(true);
    h.append(&l);
    if let Some((t, f)) = action {
        let b = ui::button(&t, move || f());
        b.set_valign(gtk::Align::Center);
        h.append(&b);
    }
    h
}

/// 收到 fs.changed 的路径是否落在 dir 里（自己或直接子项）。
pub fn affects(dir: &str, changed: &Value) -> bool {
    let p = changed.s("path");
    p == dir || paths::parent(&p) == dir
}
