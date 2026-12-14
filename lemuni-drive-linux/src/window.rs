//! 主窗口（docs/design.md §2；desktop.md §6.1）：只用来「用」存储。
//!
//! 侧栏（宽 248）：「存储」分组——每个存储一张小卡片（品牌色方块与缩写、名称、容量条或「N 个存储桶」、
//! 需要重新登录的徽标），末尾「添加存储」虚线按钮；「活动」分组：传输（进行中数量）、回收站、定时任务；
//! 底部是当前身份与齿轮（设置）。没有「全部文件」。点存储：当前标签切到这个存储上次打开的目录；
//! Ctrl+点击在新标签打开。主区：横条（后台服务已停止、需要重启、正在管理服务器）+ 内容（文件页是标签页与窗格）。
//! 存储、挂载、远程服务器、账号、令牌、审计、设置、关于都在设置窗口（settings_window.rs）。窗口最小 900 × 560，记住大小。

use std::cell::RefCell;
use std::collections::HashMap;
use std::rc::Rc;

use gtk::prelude::*;
use gtk::{gio, glib};
use lemuni_kit::browse;
use lemuni_kit::design;
use lemuni_kit::{fmt, paths, prefs, tr, tr_args, JsonExt};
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

/// 侧栏的一行：页面 id（存储另带统一路径与名字，供右键菜单用）。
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
            .default_width(prefs::get_i64("window_width", 1240) as i32)
            .default_height(prefs::get_i64("window_height", 780) as i32)
            .icon_name(crate::app::APP_ID)
            .build();
        window.add_css_class("lmd-main");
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
        let actions = ui::hbox(2);
        header.pack_end(&actions);
        window.set_titlebar(Some(&header));

        let sidebar = gtk::ListBox::new();
        sidebar.set_selection_mode(gtk::SelectionMode::Single);
        let side_scroll = gtk::ScrolledWindow::builder().hscrollbar_policy(gtk::PolicyType::Never).child(&sidebar).vexpand(true).build();
        let side_footer = ui::hbox(8);
        side_footer.add_css_class("lmd-sidebar-footer");
        let side = ui::vbox(0);
        side.add_css_class("lmd-side");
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
        paned.set_position(prefs::get_i64("sidebar_width", 248) as i32);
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
        // 单击即激活（GtkListBox 默认单击激活）；只用激活信号，键盘上下移动选中项不跳转，回车才打开
        let weak = Rc::downgrade(self);
        self.sidebar.connect_row_activated(move |_, row| {
            let Some(w) = weak.upgrade() else { return };
            if w.suppress_side.get() {
                return;
            }
            let e = w.side_entries.borrow().get(row.index() as usize).cloned().flatten();
            if let Some(e) = e {
                w.activate_entry(&e);
            }
        });
        // 侧栏右键：存储的在新标签页中打开 / 重新登录 / 编辑 / 在设置中管理
        let gesture = gtk::GestureClick::new();
        gesture.set_button(3);
        let weak = Rc::downgrade(self);
        gesture.connect_pressed(move |g, _, x, y| {
            let Some(w) = weak.upgrade() else { return };
            let Some(row) = w.sidebar.row_at_y(y as i32) else {
                return;
            };
            let e = w.side_entries.borrow().get(row.index() as usize).cloned().flatten();
            let Some(e) = e else { return };
            let Some(name) = e.storage.clone() else {
                return;
            };
            g.set_state(gtk::EventSequenceState::Claimed);
            let (n1, n2, n3) = (name.clone(), name.clone(), name.clone());
            let mut items = vec![
                ui::mi(&tr("browse.open_tab"), "tab-new-symbolic", move || {
                    if let Some(w) = main() {
                        w.open_storage(&n3, true);
                    }
                }),
                ui::sep(),
            ];
            if e.id == "storage" {
                items.push(ui::mi(&tr("storages.relogin"), "dialog-password-symbolic", move || crate::pages::storages::relogin_by_name(n1.clone())));
                items.push(ui::mi(&tr("common.edit"), "document-edit-symbolic", move || crate::pages::storages::edit_by_name(n2.clone())));
                items.push(ui::sep());
            }
            items.push(ui::mi(&tr("side.manage_in_settings"), "emblem-system-symbolic", || {
                crate::settings_window::open(Some("storages"));
            }));
            ui::popup_menu(&w.sidebar, x, y, items);
        });
        self.sidebar.add_controller(gesture);
        // 记住窗口大小与标签
        let weak = Rc::downgrade(self);
        self.window.connect_close_request(move |win| {
            if !state::selftest() {
                let (dw, dh) = win.default_size();
                prefs::set("window_maximized", serde_json::json!(win.is_maximized()));
                if !win.is_maximized() && dw > 0 && dh > 0 {
                    prefs::set("window_width", serde_json::json!(dw));
                    prefs::set("window_height", serde_json::json!(dh));
                }
                if let Some(f) = weak.upgrade().and_then(|w| w.files()) {
                    f.save_session();
                }
            }
            glib::Propagation::Proceed
        });
        let weak = Rc::downgrade(self);
        state::on_changed(move || {
            let Some(w) = weak.upgrade() else {
                return false;
            };
            if w.booted.get() {
                w.refresh_sidebar();
                w.refresh_banners();
            }
            true
        });
        let weak = Rc::downgrade(self);
        crate::transfers::on_change(move || {
            let Some(w) = weak.upgrade() else {
                return false;
            };
            if w.booted.get() {
                w.refresh_activity_badge();
            }
            true
        });
        let weak = Rc::downgrade(self);
        crate::theme::on_change(move || {
            let Some(w) = weak.upgrade() else {
                return false;
            };
            if w.booted.get() {
                // 品牌色方块与密度随外观变化
                w.refresh_sidebar();
            }
            true
        });
        self.install_actions();
    }

    fn activate_entry(self: &Rc<Self>, e: &SideEntry) {
        if e.id == "add-storage" {
            // 不是页面：打开添加对话框，选中项回到当前页
            self.sync_sidebar();
            crate::pages::storages::add_storage_dialog();
            return;
        }
        if let Some(name) = &e.storage {
            let ctrl = ui::modifiers().contains(gtk::gdk::ModifierType::CONTROL_MASK);
            self.open_storage(name, ctrl);
            if ctrl {
                self.sync_sidebar();
            }
            return;
        }
        self.show(&e.id, e.path.clone());
    }

    /// 打开存储：当前标签切到它上次打开的目录（按存储记住）；new_tab 时在新标签打开。
    pub fn open_storage(self: &Rc<Self>, name: &str, new_tab: bool) {
        let target = state::last_dir(name);
        if new_tab {
            self.show("files", None);
            pages::files::open_in_new_tab(&target);
        } else {
            self.show("files", Some(target));
        }
    }

    pub fn files(&self) -> Option<Rc<pages::files::FilesPage>> {
        self.pages.borrow().get("files").cloned().and_then(|p| p.as_files())
    }

    fn focused_pane(&self) -> Option<Rc<pages::pane::Pane>> {
        if self.current.borrow().as_str() != "files" {
            return None;
        }
        self.files().and_then(|f| f.focused_pane())
    }

    /// 快捷键（§3、§4、§7；desktop.md §6.3）：Ctrl+T 新标签、Ctrl+W 关闭、Ctrl+Shift+[ / ] 与 Ctrl+PageUp / PageDown 切换、
    /// Ctrl+\ 分屏、Ctrl+1 卡片、Ctrl+2 列表、Ctrl+= / Ctrl+- / Ctrl+0 卡片大小、Ctrl+Shift+N 新建文件夹、F2 改名、
    /// F5 / Ctrl+R 刷新、Ctrl+F 搜索、Alt+↑ 上一级、Alt+← / Alt+→ 后退前进、Ctrl+Alt+C 复制路径、Ctrl+, 设置、
    /// Ctrl+Shift+O 打开分享链接（spec §8.4）。
    /// Ctrl+C / X / V 与 Delete 由窗格自己处理（输入框里的复制粘贴不受影响）。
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
        add(
            "settings",
            Rc::new(|_| {
                crate::settings_window::open(None);
            }),
        );
        let pane = |f: fn(&Rc<pages::pane::Pane>)| -> Rc<dyn Fn(&Rc<MainWindow>)> {
            Rc::new(move |w: &Rc<MainWindow>| {
                if let Some(p) = w.focused_pane() {
                    f(&p);
                }
            })
        };
        let files = |f: fn(&Rc<pages::files::FilesPage>)| -> Rc<dyn Fn(&Rc<MainWindow>)> {
            Rc::new(move |w: &Rc<MainWindow>| {
                if w.current.borrow().as_str() != "files" {
                    w.show("files", None);
                }
                if let Some(p) = w.files() {
                    f(&p);
                }
            })
        };
        add("find", pane(|p| p.focus_search()));
        add("new-folder", pane(|p| p.new_folder()));
        add("rename", pane(|p| p.rename_selection()));
        add("go-up", pane(|p| p.go_up()));
        add("go-back", pane(|p| p.go_back()));
        add("go-forward", pane(|p| p.go_forward()));
        add("copy-path", pane(|p| p.copy_path()));
        add("view-cards", pane(|p| p.set_view("cards")));
        add("view-list", pane(|p| p.set_view("list")));
        add("zoom-in", pane(|p| p.zoom(16)));
        add("zoom-out", pane(|p| p.zoom(-16)));
        add("zoom-reset", pane(|p| p.zoom(0)));
        add("new-tab", files(|f| f.new_tab()));
        add("close-tab", files(|f| f.close_current_tab()));
        add("next-tab", files(|f| f.cycle_tab(1)));
        add("prev-tab", files(|f| f.cycle_tab(-1)));
        add("split", files(|f| f.toggle_split()));
        // 打开分享链接（spec §8.4）：从文件页打开时以焦点窗格的目录作为默认保存位置的参考
        add(
            "open-share",
            Rc::new(|w| {
                let origin = w.focused_pane().map(|p| p.path());
                crate::shareopen::open_dialog(None, origin);
            }),
        );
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
                ("win.view-cards", &["<Control>1"][..]),
                ("win.view-list", &["<Control>2"][..]),
                ("win.zoom-in", &["<Control>equal", "<Control>plus", "<Control>KP_Add"][..]),
                ("win.zoom-out", &["<Control>minus", "<Control>KP_Subtract"][..]),
                ("win.zoom-reset", &["<Control>0", "<Control>KP_0"][..]),
                ("win.new-tab", &["<Control>t"][..]),
                ("win.close-tab", &["<Control>w"][..]),
                ("win.next-tab", &["<Control><Shift>bracketright", "<Control>Page_Down", "<Control>Tab"][..]),
                ("win.prev-tab", &["<Control><Shift>bracketleft", "<Control>Page_Up", "<Control><Shift>Tab"][..]),
                ("win.split", &["<Control>backslash"][..]),
                ("win.open-share", &["<Control><Shift>o"][..]),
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
            self.show("files", None);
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
    }

    /// 取（必要时新建）一页。
    pub fn page(self: &Rc<Self>, id: &str) -> Rc<dyn Page> {
        if let Some(p) = self.pages.borrow().get(id) {
            return p.clone();
        }
        let p: Rc<dyn Page> = match id {
            "transfers" => pages::transfers::TransfersPage::new(),
            "trash" => pages::trash::TrashPage::new(),
            "jobs" => pages::jobs::JobsPage::new(),
            "shares" => pages::shares::SharesPage::new(),
            _ => pages::files::FilesPage::new(),
        };
        let key: &'static str = p.id();
        self.stack.add_named(&p.root(), Some(key));
        self.pages.borrow_mut().insert(key, p.clone());
        p
    }

    /// 换了数据来源（管理服务器 / 返回本机）：丢掉文件页（标签里的位置属于原来的命名空间），下次进入重新开。
    pub fn reset_files(self: &Rc<Self>) {
        let old = self.pages.borrow_mut().remove("files");
        if let Some(p) = old {
            self.stack.remove(&p.root());
        }
        if self.current.borrow().as_str() == "files" {
            self.current.borrow_mut().clear();
        }
    }

    pub fn current_page(&self) -> Option<Rc<dyn Page>> {
        let cur = self.current.borrow().clone();
        self.pages.borrow().get(cur.as_str()).cloned()
    }

    /// 切到某一页（文件页可带路径：在当前标签的焦点窗格打开）。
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
        if p.id() == "files" {
            match path {
                Some(path) => p.clone().navigate(path),
                None => {
                    if let Some(f) = p.clone().as_files() {
                        f.ensure_tabs(None);
                    }
                }
            }
        } else if changed || !p.base().loaded() {
            p.clone().reload();
        }
        self.refresh_header();
        self.sync_sidebar();
    }

    pub fn reload_current(self: &Rc<Self>) {
        if let Some(p) = self.current_page() {
            p.reload();
        }
    }

    /// 标题、副标题、操作按钮按当前页刷新。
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
    }

    /// 文件页的焦点窗格换了位置（或换了标签）：同步标题与侧栏。
    pub fn files_navigated(self: &Rc<Self>, _path: &str) {
        if self.current.borrow().as_str() == "files" {
            self.sync_sidebar();
            let Some(p) = self.current_page() else { return };
            self.title.set_text(&p.title());
            let sub = p.subtitle();
            self.subtitle.set_text(&sub);
            self.subtitle.set_visible(!sub.is_empty());
        }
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
            row.set_can_focus(false);
            let l = ui::label(title);
            l.add_css_class("lmd-side-group");
            row.set_child(Some(&l));
            self.sidebar.append(&row);
            entries.push(None);
        };
        add_group(&mut entries, &tr("side.storage"));
        let roots = state::with(|s| s.root_entries.clone());
        for e in roots {
            let row = gtk::ListBoxRow::new();
            row.set_child(Some(&storage_card(&e)));
            row.set_tooltip_text(Some(&e.s("name")));
            self.sidebar.append(&row);
            let remote = e.s("kind") == "remote";
            entries.push(Some(SideEntry { id: if remote { "remote".into() } else { "storage".into() }, path: Some(e.s("path")), storage: Some(e.s("name")) }));
        }
        // 末尾「添加存储」：虚线按钮，直接打开添加对话框
        {
            let row = gtk::ListBoxRow::new();
            row.set_selectable(true);
            let h = ui::hbox(8);
            h.add_css_class("lmd-add-storage");
            h.set_halign(gtk::Align::Fill);
            let i = ui::icon("list-add-symbolic", 16);
            h.append(&i);
            let l = ui::label(&tr("side.add_storage"));
            ui::ellipsize(&l);
            h.append(&l);
            row.set_child(Some(&h));
            self.sidebar.append(&row);
            entries.push(Some(SideEntry { id: "add-storage".into(), path: None, storage: None }));
        }
        add_group(&mut entries, &tr("side.activity"));
        let page = |id: &str| SideEntry { id: id.into(), path: None, storage: None };
        let n = state::with(|s| s.running.len()) + crate::transfers::active_count();
        let mut acts = vec![
            ("transfers", tr("nav.transfers"), "network-transmit-receive-symbolic", if n > 0 { n.to_string() } else { String::new() }),
            ("trash", tr("nav.trash"), "user-trash-symbolic", String::new()),
        ];
        if state::has("jobs") {
            acts.push(("jobs", tr("nav.jobs"), "alarm-symbolic", String::new()));
        }
        // 我的分享：只有存在声明了原生分享的存储时才显示（spec §8.5）
        if crate::publink::has_share_storage() {
            acts.push(("shares", tr("nav.shares"), "emblem-shared-symbolic", String::new()));
        }
        for (id, title, icon, badge) in acts {
            let row = gtk::ListBoxRow::new();
            let h = ui::hbox(10);
            h.add_css_class("lmd-activity");
            h.append(&ui::icon(icon, 16));
            let l = ui::label(&title);
            ui::ellipsize(&l);
            l.set_hexpand(true);
            h.append(&l);
            let b = gtk::Label::new(Some(&badge));
            b.add_css_class("lmd-badge");
            b.add_css_class("lmd-num");
            b.set_visible(!badge.is_empty());
            b.set_widget_name("badge");
            h.append(&b);
            row.set_child(Some(&h));
            row.set_widget_name(id);
            self.sidebar.append(&row);
            entries.push(Some(page(id)));
        }
        *self.side_entries.borrow_mut() = entries;
        self.suppress_side.set(false);
        self.sync_sidebar();
        self.refresh_footer();
    }

    /// 只更新「传输」的数量徽标（界面里的上传下载进度变化很频繁，不必重建整个侧栏）。
    fn refresh_activity_badge(&self) {
        let n = state::with(|s| s.running.len()) + crate::transfers::active_count();
        let mut c = self.sidebar.first_child();
        while let Some(w) = c {
            if w.widget_name() == "transfers" {
                if let Some(b) = w.first_child().and_then(|h| h.last_child()).and_downcast::<gtk::Label>() {
                    b.set_text(&n.to_string());
                    b.set_visible(n > 0);
                }
            }
            c = w.next_sibling();
        }
    }

    /// 侧栏选中项跟着当前页（文件页：焦点窗格所在的存储）。
    fn sync_sidebar(&self) {
        let cur = self.current.borrow().clone();
        let entries = self.side_entries.borrow().clone();
        let idx = if cur == "files" {
            let path = self.files().and_then(|f| f.focused_pane()).map(|p| p.path()).unwrap_or_default();
            let top = browse::storage_of(&path);
            entries.iter().position(|e| e.as_ref().is_some_and(|e| e.storage.as_deref() == Some(top.as_str()) && !top.is_empty()))
        } else {
            entries.iter().position(|e| e.as_ref().is_some_and(|e| e.id == cur))
        };
        self.suppress_side.set(true);
        match idx.and_then(|i| self.sidebar.row_at_index(i as i32)) {
            Some(r) => self.sidebar.select_row(Some(&r)),
            None => self.sidebar.unselect_all(),
        }
        self.suppress_side.set(false);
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
            let who = state::with(|s| if s.info.b("local_owner") { tr("side.local_owner") } else { s.info.at("user").s("username") });
            let av = gtk::Label::new(Some(&browse::abbrev(&who)));
            av.add_css_class("lmd-avatar");
            av.set_valign(gtk::Align::Center);
            self.side_footer.append(&av);
            let l = ui::label(&who);
            ui::ellipsize(&l);
            l.set_hexpand(true);
            self.side_footer.append(&l);
        }
        let gear = ui::icon_button("emblem-system-symbolic", &format!("{} (Ctrl+,)", tr("nav.settings")), || {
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
        let (connected, restart, managing, update) = state::with(|s| (s.connected, s.needs_restart, s.managing.clone(), s.update_version.clone()));
        if !connected && self.booted.get() && !state::selftest() {
            self.banners.append(&banner("error", "dialog-warning-symbolic", &tr("banner.stopped"), Some((tr("banner.start"), Rc::new(crate::app::start_daemon_from_banner)))));
        }
        if restart {
            self.banners.append(&banner("warn", "view-refresh-symbolic", &tr("banner.restart"), Some((tr("banner.update_view"), Rc::new(|| { crate::settings_window::open(Some("about")); })))));
        }
        if let Some(m) = managing {
            self.banners.append(&banner(
                "info",
                "network-workgroup-symbolic",
                &tr_args("banner.managing", &[("name", m.s("name"))]),
                Some((tr("banner.back_local"), Rc::new(crate::app::stop_managing))),
            ));
        }
        if let Some(v) = update {
            if !restart && !state::selftest() {
                self.banners.append(&banner(
                    "info",
                    "software-update-available-symbolic",
                    &tr_args("banner.update", &[("v", v)]),
                    Some((
                        tr("banner.update_view"),
                        Rc::new(|| {
                            state::dismiss_update();
                            crate::settings_window::open(Some("about"));
                        }),
                    )),
                ));
            }
        }
    }
}

/// 品牌色方块：圆角色块 + 白色缩写（两字以内）。
pub fn brand_badge(name: &str, driver: &str) -> gtk::Overlay {
    let o = gtk::Overlay::new();
    let c = design::brand_color(driver);
    let da = gtk::DrawingArea::new();
    da.set_content_width(30);
    da.set_content_height(30);
    da.set_draw_func(move |_, cr, w, h| {
        let (r, g, b) = c.floats();
        cr.set_source_rgb(r, g, b);
        let (w, h, rad) = (w as f64, h as f64, 8.0);
        cr.new_sub_path();
        cr.arc(w - rad, rad, rad, -std::f64::consts::FRAC_PI_2, 0.0);
        cr.arc(w - rad, h - rad, rad, 0.0, std::f64::consts::FRAC_PI_2);
        cr.arc(rad, h - rad, rad, std::f64::consts::FRAC_PI_2, std::f64::consts::PI);
        cr.arc(rad, rad, rad, std::f64::consts::PI, 1.5 * std::f64::consts::PI);
        cr.close_path();
        let _ = cr.fill();
    });
    o.set_child(Some(&da));
    let l = gtk::Label::new(Some(&browse::abbrev(name)));
    l.add_css_class("lmd-brand");
    o.add_overlay(&l);
    o.set_valign(gtk::Align::Center);
    o
}

/// 侧栏的存储卡片（§2）。
fn storage_card(e: &Value) -> gtk::Box {
    let name = e.s("name");
    let remote = e.s("kind") == "remote";
    let driver = if remote { "lemuni".to_string() } else { e.s("driver") };
    let h = ui::hbox(10);
    h.add_css_class("lmd-scard");
    h.append(&brand_badge(&name, &driver));
    let v = ui::vbox(3);
    v.set_hexpand(true);
    v.set_valign(gtk::Align::Center);
    let top = ui::hbox(6);
    let n = ui::label(&name);
    n.add_css_class("lmd-scard-name");
    ui::ellipsize(&n);
    n.set_hexpand(true);
    top.append(&n);
    let status = e.s("status");
    match status.as_str() {
        "auth_expired" | "needs_login" => {
            let b = gtk::Label::new(Some(&tr("side.relogin")));
            b.add_css_class("lmd-badge");
            b.add_css_class("warn");
            b.set_tooltip_text(Some(&tr("files.needs_login")));
            top.append(&b);
        }
        "error" => {
            let b = gtk::Label::new(Some(&tr("files.status_error")));
            b.add_css_class("lmd-badge");
            b.add_css_class("danger");
            top.append(&b);
        }
        _ => {}
    }
    v.append(&top);
    let compact = crate::theme::compact();
    let sub = |t: &str| {
        let l = ui::label(t);
        l.add_css_class("lmd-scard-sub");
        l.add_css_class("lmd-num");
        ui::ellipsize(&l);
        l
    };
    if status == "disabled" {
        v.append(&sub(&tr("files.status_disabled")));
    } else if remote {
        if !compact {
            v.append(&sub(&tr("files.kind_remote")));
        }
    } else if browse::is_account_driver(&driver) {
        let t = match state::bucket_count(&name) {
            Some(n) => tr_args("browse.buckets", &[("n", n.to_string())]),
            None => state::driver(&driver).map(|d| lemuni_kit::bi(&d, "name", "name_en")).unwrap_or_default(),
        };
        v.append(&sub(&t));
    } else if let Some(q) = state::quota_of(&name).filter(|q| q.i("total") > 0) {
        let (used, total) = (q.i("used").max(0), q.i("total"));
        let frac = (used as f64 / total as f64).clamp(0.0, 1.0);
        if !compact {
            v.append(&sub(&format!("{} / {}", fmt::bytes(used), fmt::bytes(total))));
        }
        let bar = gtk::LevelBar::for_interval(0.0, 1.0);
        bar.set_value(frac);
        // 去掉 GTK 默认的 low / high / full 分档颜色，统一用强调色（满 90% 用警告色）
        for off in ["low", "high", "full"] {
            bar.remove_offset_value(Some(off));
        }
        if frac >= 0.9 {
            bar.add_css_class("lmd-full");
        }
        bar.set_tooltip_text(Some(&tr_args("files.quota", &[("used", fmt::bytes(used)), ("total", fmt::bytes(total))])));
        v.append(&bar);
    } else if !compact {
        let d = state::driver(&driver).map(|d| lemuni_kit::bi(&d, "name", "name_en")).unwrap_or(driver.clone());
        v.append(&sub(&d));
    }
    h.append(&v);
    h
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
