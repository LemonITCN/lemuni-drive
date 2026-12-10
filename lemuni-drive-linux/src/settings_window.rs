//! 设置窗口（docs/desktop.md §6.1，2026-12-04 用户拍板：管理功能收进设置）：主窗口只用来「用」存储，
//! 「管」存储的功能都在这里。左侧分类列表、右侧内容，标题栏放当前分类的操作按钮。分类依次：
//! 通用、外观、存储、挂载、远程服务器、Web 端、账号与授权、MCP 令牌、审计、高级、关于（按身份显示）。
//! 「管理服务器」模式下顶部显示服务器名与「返回本机」，各页数据改经远程代理取得。

use std::cell::{Cell, RefCell};
use std::collections::HashMap;
use std::rc::Rc;

use gtk::prelude::*;
use gtk::glib;
use lemuni_kit::{tr, tr_args, JsonExt};

use crate::pages::{self, Page};
use crate::state;
use crate::ui;

/// 全部分类（显示顺序）。
pub const IDS: [&str; 11] = ["general", "appearance", "storages", "mounts", "remotes", "server", "users", "tokens", "audit", "advanced", "about"];

thread_local! {
    static SW: RefCell<Option<Rc<SettingsWindow>>> = const { RefCell::new(None) };
}

pub fn get() -> Option<Rc<SettingsWindow>> {
    SW.with(|s| s.borrow().clone())
}

/// 这个页面 id 是否属于设置窗口（「settings」本身表示打开设置窗口）。
pub fn is_settings_id(id: &str) -> bool {
    id == "settings" || IDS.contains(&id)
}

fn visible(id: &str) -> bool {
    let admin = state::is_admin();
    match id {
        "mounts" => admin && state::has("mounts"),
        "remotes" => state::is_local_owner() || (!state::is_managing() && admin),
        "server" | "users" | "audit" | "advanced" => admin,
        _ => true,
    }
}

fn icon(id: &str) -> &'static str {
    match id {
        "general" => "preferences-system-symbolic",
        "appearance" => "preferences-desktop-appearance-symbolic",
        "storages" => "drive-harddisk-symbolic",
        "mounts" => "media-removable-symbolic",
        "remotes" => "network-workgroup-symbolic",
        "server" => "network-server-symbolic",
        "users" => "system-users-symbolic",
        "tokens" => "dialog-password-symbolic",
        "audit" => "view-list-symbolic",
        "advanced" => "emblem-system-symbolic",
        _ => "help-about-symbolic",
    }
}

pub fn title(id: &str) -> String {
    match id {
        "general" | "appearance" | "server" | "advanced" => tr(&format!("settings.tab.{id}")),
        _ => tr(&format!("nav.{id}")),
    }
}

pub struct SettingsWindow {
    pub window: gtk::Window,
    list: gtk::ListBox,
    ids: RefCell<Vec<&'static str>>,
    stack: gtk::Stack,
    title: gtk::Label,
    actions: gtk::Box,
    banner: gtk::Box,
    pages: RefCell<HashMap<&'static str, Rc<dyn Page>>>,
    current: RefCell<&'static str>,
    suppress: Cell<bool>,
}

impl SettingsWindow {
    fn new() -> Rc<SettingsWindow> {
        let window = gtk::Window::builder().title(tr("nav.settings")).default_width(1000).default_height(680).icon_name(crate::app::APP_ID).build();
        window.add_css_class("lmd-main");
        window.set_size_request(820, 520);
        window.set_hide_on_close(true);
        if let Some(app) = crate::window::main().and_then(|w| w.window.application()) {
            window.set_application(Some(&app));
        }
        let header = gtk::HeaderBar::new();
        let title = gtk::Label::new(Some(&tr("nav.settings")));
        title.add_css_class("title");
        header.set_title_widget(Some(&title));
        let actions = ui::hbox(2);
        header.pack_end(&actions);
        window.set_titlebar(Some(&header));

        let list = gtk::ListBox::new();
        list.add_css_class("navigation-sidebar");
        list.set_selection_mode(gtk::SelectionMode::Single);
        let side = gtk::ScrolledWindow::builder().hscrollbar_policy(gtk::PolicyType::Never).child(&list).vexpand(true).build();
        side.set_size_request(200, -1);

        let banner = ui::vbox(0);
        let stack = gtk::Stack::new();
        stack.set_vexpand(true);
        stack.set_hexpand(true);
        stack.set_transition_type(gtk::StackTransitionType::None);
        let content = ui::vbox(0);
        content.append(&banner);
        content.append(&stack);

        let root = ui::hbox(0);
        root.append(&side);
        root.append(&gtk::Separator::new(gtk::Orientation::Vertical));
        root.append(&content);
        window.set_child(Some(&root));

        let w = Rc::new(SettingsWindow {
            window,
            list,
            ids: RefCell::new(Vec::new()),
            stack,
            title,
            actions,
            banner,
            pages: RefCell::new(HashMap::new()),
            current: RefCell::new("general"),
            suppress: Cell::new(false),
        });
        let weak = Rc::downgrade(&w);
        w.list.connect_row_selected(move |_, row| {
            let (Some(w), Some(row)) = (weak.upgrade(), row) else { return };
            if w.suppress.get() {
                return;
            }
            let id = w.ids.borrow().get(row.index() as usize).copied();
            if let Some(id) = id {
                w.show(id);
            }
        });
        let weak = Rc::downgrade(&w);
        state::on_changed(move || {
            let Some(w) = weak.upgrade() else { return false };
            if w.window.is_visible() {
                w.refresh_list();
                w.refresh_banner();
            }
            true
        });
        // Esc 关闭
        let k = gtk::EventControllerKey::new();
        let win = w.window.clone();
        k.connect_key_pressed(move |_, key, _, _| {
            if key == gtk::gdk::Key::Escape {
                win.close();
                return glib::Propagation::Stop;
            }
            glib::Propagation::Proceed
        });
        w.window.add_controller(k);
        w
    }

    /// 取（必要时新建）一页。
    pub fn page(&self, id: &str) -> Rc<dyn Page> {
        if let Some(p) = self.pages.borrow().get(id) {
            return p.clone();
        }
        let p: Rc<dyn Page> = match id {
            "appearance" => pages::appearance::AppearancePage::new(),
            "storages" => pages::storages::StoragesPage::new(),
            "mounts" => pages::mounts::MountsPage::new(),
            "remotes" => pages::remotes::RemotesPage::new(),
            "server" => pages::settings::SettingsPage::new("server"),
            "users" => pages::users::UsersPage::new(),
            "tokens" => pages::tokens::TokensPage::new(),
            "audit" => pages::audit::AuditPage::new(),
            "advanced" => pages::settings::SettingsPage::new("core"),
            "about" => pages::about::AboutPage::new(),
            _ => pages::settings::SettingsPage::new("general"),
        };
        let key: &'static str = p.id();
        self.stack.add_named(&p.root(), Some(key));
        self.pages.borrow_mut().insert(key, p.clone());
        p
    }

    pub fn current_id(&self) -> &'static str {
        *self.current.borrow()
    }

    /// 切到某一类（没有权限看的分类退回「通用」）。
    pub fn show(self: &Rc<Self>, id: &str) {
        let id = IDS.iter().copied().find(|x| *x == id && visible(x)).unwrap_or("general");
        let p = self.page(id);
        let changed = self.current_id() != p.id();
        *self.current.borrow_mut() = p.id();
        self.stack.set_visible_child_name(p.id());
        if changed || !p.base().loaded() {
            p.clone().reload();
        }
        self.refresh_header();
        self.select(id);
    }

    pub fn refresh_header(&self) {
        while let Some(c) = self.actions.first_child() {
            self.actions.remove(&c);
        }
        let id = self.current_id();
        self.title.set_text(&title(id));
        self.window.set_title(Some(&format!("{} · {}", tr("nav.settings"), title(id))));
        if let Some(p) = self.pages.borrow().get(id).cloned() {
            for a in p.actions() {
                self.actions.append(&a);
            }
        }
    }

    fn select(&self, id: &str) {
        let idx = self.ids.borrow().iter().position(|x| *x == id);
        self.suppress.set(true);
        match idx.and_then(|i| self.list.row_at_index(i as i32)) {
            Some(r) => self.list.select_row(Some(&r)),
            None => self.list.unselect_all(),
        }
        self.suppress.set(false);
    }

    pub fn refresh_list(&self) {
        self.suppress.set(true);
        while let Some(c) = self.list.first_child() {
            self.list.remove(&c);
        }
        let mut ids = Vec::new();
        for id in IDS {
            if !visible(id) {
                continue;
            }
            let row = gtk::ListBoxRow::new();
            let h = ui::hbox(10);
            ui::margins(&h, 2, 4, 2, 4);
            h.append(&ui::icon(icon(id), 16));
            let l = ui::label(&title(id));
            ui::ellipsize(&l);
            h.append(&l);
            row.set_child(Some(&h));
            self.list.append(&row);
            ids.push(id);
        }
        *self.ids.borrow_mut() = ids;
        self.suppress.set(false);
        self.select(self.current_id());
    }

    fn refresh_banner(&self) {
        while let Some(c) = self.banner.first_child() {
            self.banner.remove(&c);
        }
        if let Some(m) = state::with(|s| s.managing.clone()) {
            let h = ui::hbox(10);
            h.add_css_class("lmd-banner");
            h.add_css_class("info");
            h.append(&ui::icon("network-workgroup-symbolic", 16));
            let l = ui::label(&tr_args("banner.managing", &[("name", m.s("name"))]));
            l.set_wrap(true);
            l.set_hexpand(true);
            h.append(&l);
            let b = ui::button(&tr("banner.back_local"), crate::app::stop_managing);
            b.set_valign(gtk::Align::Center);
            h.append(&b);
            self.banner.append(&h);
        }
    }

    /// 切换「管理服务器」后：丢掉已加载的页面，按新身份重新加载当前分类。
    pub fn reset(self: &Rc<Self>) {
        let old: Vec<Rc<dyn Page>> = self.pages.borrow_mut().drain().map(|(_, p)| p).collect();
        for p in old {
            self.stack.remove(&p.root());
        }
        self.refresh_list();
        self.refresh_banner();
        let cur = self.current_id();
        *self.current.borrow_mut() = "";
        self.show(cur);
    }
}

/// 打开设置窗口（可指定分类）。
pub fn open(id: Option<&str>) -> Rc<SettingsWindow> {
    let w = match get() {
        Some(w) => w,
        None => {
            let w = SettingsWindow::new();
            SW.with(|s| *s.borrow_mut() = Some(w.clone()));
            w
        }
    };
    if let Some(m) = crate::window::main_window() {
        w.window.set_transient_for(Some(&m));
    }
    w.refresh_list();
    w.refresh_banner();
    let id = id.filter(|x| *x != "settings").map(|x| x.to_string()).unwrap_or_else(|| w.current_id().to_string());
    w.show(&id);
    w.window.present();
    w
}

/// 某一类已加载过时重新加载（别处改了存储等数据后调用）。
pub fn reload_page(id: &str) {
    if let Some(w) = get() {
        let p = w.pages.borrow().get(id).cloned();
        if let Some(p) = p {
            if p.base().loaded() {
                p.reload();
            }
        }
    }
}

/// 当前显示的是这一类时刷新标题栏按钮。
pub fn refresh_header_of(id: &str) {
    if let Some(w) = get() {
        if w.current_id() == id {
            w.refresh_header();
        }
    }
}

/// 切换「管理服务器」模式后调用。
pub fn reset() {
    if let Some(w) = get() {
        w.reset();
    }
}

/// 丢掉设置窗口（自测换语言时重建；文案在建控件时取）。
pub fn discard() {
    if let Some(w) = SW.with(|s| s.borrow_mut().take()) {
        w.window.destroy();
    }
}
