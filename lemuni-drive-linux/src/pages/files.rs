//! 文件浏览（docs/design.md §2、§4；desktop.md §6.2）：标签页 + 每个标签一个或两个浏览窗格（分屏）+ 右下角传输浮层。
//!
//! 标签用 GtkNotebook（GTK 4.6 自带，可拖动排序，不引入 libadwaita）：Ctrl+T 新标签（打开当前位置的副本）、
//! Ctrl+W 关闭、Ctrl+Shift+[ / ]（或 Ctrl+PageUp / PageDown）切换；标签标题「存储名 · 当前目录名」。
//! 每个标签有自己的位置、前进后退历史、选择与滚动位置；分屏（Ctrl+\）用 GtkPaned，每个窗格独立位置，
//! 有焦点的窗格顶部一条强调色线。关闭窗口或退出后重开恢复全部标签（偏好 session）。
//! 浏览、加载、视图与文件操作在 pane.rs，属性、分享、选择目录对话框在本文件后半部分。

use std::cell::{Cell, RefCell};
use std::rc::{Rc, Weak};
use std::time::Duration;

use gtk::prelude::*;
use gtk::glib;
use lemuni_kit::browse::{self, Session, TabState};
use lemuni_kit::{fmt, paths, prefs, tr, tr_args, JsonExt};
use serde_json::{json, Value};

use super::icons;
use super::pane::{Pane, PaneEvent};
use super::{Page, PageBase};
use crate::state::{self, api};
use crate::ui::{self, Sheet};

pub struct Tab {
    pub paned: gtk::Paned,
    pub panes: RefCell<Vec<Rc<Pane>>>,
    focus: Cell<usize>,
    label: gtk::Label,
    head: gtk::Box,
}

impl Tab {
    pub fn focused(&self) -> Rc<Pane> {
        let ps = self.panes.borrow();
        ps[self.focus.get().min(ps.len() - 1)].clone()
    }
    pub fn is_split(&self) -> bool {
        self.panes.borrow().len() > 1
    }
}

pub struct FilesPage {
    base: PageBase,
    outer: gtk::Overlay,
    notebook: gtk::Notebook,
    tabs: RefCell<Vec<Rc<Tab>>>,
    float: gtk::Box,
    float_label: gtk::Label,
    float_bar: gtk::ProgressBar,
    save_gen: Cell<u64>,
    me: RefCell<Weak<FilesPage>>,
}

thread_local! {
    static PAGE: RefCell<Weak<FilesPage>> = const { RefCell::new(Weak::new()) };
}

/// 在新标签打开某个位置（右键「在新标签页中打开」、Ctrl+点侧栏）。
pub fn open_in_new_tab(path: &str) {
    if let Some(p) = PAGE.with(|p| p.borrow().upgrade()) {
        p.add_tab(vec![path.to_string()], 0, 0.5, true);
    }
}

impl FilesPage {
    pub fn new() -> Rc<FilesPage> {
        let notebook = gtk::Notebook::new();
        notebook.add_css_class("lmd-tabs");
        notebook.set_scrollable(true);
        notebook.set_show_border(false);
        notebook.set_group_name(Some("lemuni-drive-tabs"));
        notebook.set_vexpand(true);
        notebook.set_hexpand(true);
        let add = ui::icon_button("list-add-symbolic", &format!("{} (Ctrl+T)", tr("browse.new_tab")), || {});
        add.set_valign(gtk::Align::Center);
        add.set_margin_end(4);
        notebook.set_action_widget(&add, gtk::PackType::End);

        // 传输浮层（右下角）
        let float = ui::vbox(6);
        float.add_css_class("lmd-float");
        float.set_halign(gtk::Align::End);
        float.set_valign(gtk::Align::End);
        float.set_size_request(260, -1);
        let row = ui::hbox(8);
        let ic = ui::icon("network-transmit-receive-symbolic", 16);
        ic.add_css_class("accent");
        row.append(&ic);
        let float_label = ui::label("");
        float_label.add_css_class("lmd-num");
        float_label.set_hexpand(true);
        ui::ellipsize(&float_label);
        row.append(&float_label);
        let open = gtk::Button::with_label(&tr("browse.view_transfers"));
        open.add_css_class("flat");
        open.connect_clicked(|_| crate::app::show_page("transfers", None));
        row.append(&open);
        float.append(&row);
        let float_bar = gtk::ProgressBar::new();
        float.append(&float_bar);
        float.set_visible(false);

        let outer = gtk::Overlay::new();
        outer.set_child(Some(&notebook));
        outer.add_overlay(&float);
        let base = PageBase::new(&gtk::Box::new(gtk::Orientation::Vertical, 0));
        let page = Rc::new(FilesPage {
            base,
            outer,
            notebook,
            tabs: RefCell::new(Vec::new()),
            float,
            float_label,
            float_bar,
            save_gen: Cell::new(0),
            me: RefCell::new(Weak::new()),
        });
        *page.me.borrow_mut() = Rc::downgrade(&page);
        PAGE.with(|p| *p.borrow_mut() = Rc::downgrade(&page));
        let w = Rc::downgrade(&page);
        add.connect_clicked(move |_| {
            if let Some(p) = w.upgrade() {
                p.new_tab();
            }
        });
        let w = Rc::downgrade(&page);
        page.notebook.connect_switch_page(move |_, _, _| {
            let Some(p) = w.upgrade() else { return };
            let p2 = p.clone();
            // switch-page 发出时当前页还没换：等它换完
            glib::idle_add_local_once(move || {
                p2.after_tab_change();
            });
        });
        let w = Rc::downgrade(&page);
        page.notebook.connect_page_reordered(move |_, _, _| {
            if let Some(p) = w.upgrade() {
                p.sync_order();
                p.save_session_soon();
            }
        });
        let w = Rc::downgrade(&page);
        state::on_changed(move || {
            let Some(p) = w.upgrade() else { return false };
            p.update_float();
            true
        });
        let w = Rc::downgrade(&page);
        crate::transfers::on_change(move || {
            let Some(p) = w.upgrade() else { return false };
            p.update_float();
            true
        });
        page
    }

    // ---------- 标签 ----------

    /// 第一次进入：恢复上次的标签（已经不存在的存储换成第一个存储），没有时开一个标签。
    pub fn ensure_tabs(self: &Rc<Self>, first: Option<String>) {
        if !self.tabs.borrow().is_empty() {
            return;
        }
        let names = state::root_names();
        let fallback = names.first().map(|n| state::last_dir(n));
        let restored = if state::selftest() { None } else { prefs::get("session").and_then(|v| Session::from_json(&v)) };
        if let (Some(s), None) = (restored, first.as_ref()) {
            for t in &s.tabs {
                let ps: Vec<String> = t.panes.iter().filter_map(|p| browse::sanitize_path(p, &names, fallback.as_deref())).collect();
                if ps.is_empty() {
                    continue;
                }
                self.add_tab(ps, t.focus, t.ratio, false);
            }
            if !self.tabs.borrow().is_empty() {
                let i = s.active.min(self.tabs.borrow().len() - 1);
                self.notebook.set_current_page(Some(i as u32));
                self.after_tab_change();
                return;
            }
        }
        let start = first.or(fallback).unwrap_or_else(|| "/".into());
        self.add_tab(vec![start], 0, 0.5, true);
    }

    pub fn add_tab(self: &Rc<Self>, paths_: Vec<String>, focus: usize, ratio: f64, select: bool) -> Rc<Tab> {
        let paned = gtk::Paned::new(gtk::Orientation::Horizontal);
        paned.set_wide_handle(false);
        paned.set_shrink_start_child(false);
        paned.set_shrink_end_child(false);
        paned.set_resize_start_child(true);
        paned.set_resize_end_child(true);
        let head = ui::hbox(6);
        let label = gtk::Label::new(None);
        label.set_single_line_mode(true);
        head.append(&label);
        let close = gtk::Button::from_icon_name("window-close-symbolic");
        close.add_css_class("flat");
        close.add_css_class("lmd-tab-close");
        close.set_tooltip_text(Some(&format!("{} (Ctrl+W)", tr("browse.close_tab"))));
        head.append(&close);
        let tab = Rc::new(Tab { paned, panes: RefCell::new(Vec::new()), focus: Cell::new(0), label, head });
        for p in paths_.iter().take(2) {
            let pane = Pane::new(p);
            self.hook_pane(&tab, &pane);
            tab.panes.borrow_mut().push(pane);
        }
        tab.focus.set(focus.min(tab.panes.borrow().len().saturating_sub(1)));
        self.layout_tab(&tab, ratio);
        let w = Rc::downgrade(self);
        let tw = Rc::downgrade(&tab);
        close.connect_clicked(move |_| {
            if let (Some(p), Some(t)) = (w.upgrade(), tw.upgrade()) {
                p.close_tab(&t);
            }
        });
        // 中键关闭标签
        let g = gtk::GestureClick::new();
        g.set_button(2);
        let w = Rc::downgrade(self);
        let tw = Rc::downgrade(&tab);
        g.connect_pressed(move |_, _, _, _| {
            if let (Some(p), Some(t)) = (w.upgrade(), tw.upgrade()) {
                p.close_tab(&t);
            }
        });
        tab.head.add_controller(g);
        let idx = self.notebook.current_page().map(|i| i + 1);
        let n = self.notebook.insert_page(&tab.paned, Some(&tab.head), idx);
        self.notebook.set_tab_reorderable(&tab.paned, true);
        self.tabs.borrow_mut().insert(n as usize, tab.clone());
        self.update_tab_label(&tab);
        self.update_close_buttons();
        if select {
            self.notebook.set_current_page(Some(n));
            let t = tab.clone();
            glib::idle_add_local_once(move || t.focused().focus_content());
        }
        self.save_session_soon();
        tab
    }

    fn layout_tab(&self, tab: &Rc<Tab>, ratio: f64) {
        let ps = tab.panes.borrow();
        let want_start: Option<gtk::Widget> = ps.first().map(|p| p.root.clone().upcast());
        let want_end: Option<gtk::Widget> = ps.get(1).map(|p| p.root.clone().upcast());
        // 取消分屏时留下的可能是右边那个窗格：先把两边都摘下来再放，避免同一个控件有两个父控件
        if tab.paned.start_child() != want_start || tab.paned.end_child() != want_end {
            tab.paned.set_start_child(None::<&gtk::Widget>);
            tab.paned.set_end_child(None::<&gtk::Widget>);
            tab.paned.set_start_child(want_start.as_ref());
            tab.paned.set_end_child(want_end.as_ref());
        }
        let split = ps.len() > 1;
        for (i, p) in ps.iter().enumerate() {
            p.set_split_active(split);
            p.set_focused(split && i == tab.focus.get());
        }
        if split {
            let paned = tab.paned.clone();
            let r = ratio.clamp(0.2, 0.8);
            // 等新窗格排好版（宽度有了）再按比例放分隔条，最多等 1 秒
            let tries = Cell::new(0);
            glib::timeout_add_local(Duration::from_millis(50), move || {
                let w = paned.width();
                tries.set(tries.get() + 1);
                if w > 0 && paned.end_child().is_some_and(|c| c.width() > 0) {
                    paned.set_position((w as f64 * r) as i32);
                    return glib::ControlFlow::Break;
                }
                if tries.get() > 20 {
                    return glib::ControlFlow::Break;
                }
                glib::ControlFlow::Continue
            });
        }
    }

    fn hook_pane(self: &Rc<Self>, tab: &Rc<Tab>, pane: &Rc<Pane>) {
        let w = Rc::downgrade(self);
        let tw = Rc::downgrade(tab);
        let pw = Rc::downgrade(pane);
        pane.set_hook(move |e| {
            let (Some(p), Some(t), Some(pane)) = (w.upgrade(), tw.upgrade(), pw.upgrade()) else { return };
            match e {
                PaneEvent::Focus => {
                    let i = t.panes.borrow().iter().position(|x| Rc::ptr_eq(x, &pane)).unwrap_or(0);
                    if t.focus.get() != i {
                        t.focus.set(i);
                        for (j, x) in t.panes.borrow().iter().enumerate() {
                            x.set_focused(t.is_split() && j == i);
                        }
                        p.update_tab_label(&t);
                        p.notify_window();
                        p.save_session_soon();
                    }
                }
                PaneEvent::Navigated => {
                    p.update_tab_label(&t);
                    if p.current_tab().is_some_and(|c| Rc::ptr_eq(&c, &t)) && Rc::ptr_eq(&t.focused(), &pane) {
                        p.notify_window();
                    }
                    p.save_session_soon();
                }
                PaneEvent::ToggleSplit => {
                    let i = t.panes.borrow().iter().position(|x| Rc::ptr_eq(x, &pane)).unwrap_or(0);
                    t.focus.set(i);
                    p.toggle_split_of(&t);
                }
            }
        });
    }

    fn update_tab_label(&self, tab: &Rc<Tab>) {
        let titles: Vec<String> = tab.panes.borrow().iter().map(|p| p.title()).collect();
        let text = if titles.len() > 1 { format!("{} | {}", titles[0], titles[1]) } else { titles.first().cloned().unwrap_or_default() };
        // 标签宽度按文字走，过长时截断（不用省略号省略方式：GtkNotebook 会把可省略的标签压到最小宽度）
        let short: String = if text.chars().count() > 28 { text.chars().take(27).chain(std::iter::once('…')).collect() } else { text };
        tab.label.set_text(&short);
        tab.head.set_tooltip_text(Some(&tab.panes.borrow().iter().map(|p| p.path()).collect::<Vec<_>>().join("\n")));
    }

    fn update_close_buttons(&self) {
        let one = self.tabs.borrow().len() <= 1;
        for t in self.tabs.borrow().iter() {
            if let Some(b) = t.head.last_child() {
                b.set_visible(!one);
            }
        }
        self.notebook.set_show_tabs(true);
    }

    /// 拖动排序后，按 GtkNotebook 的顺序重排。
    fn sync_order(&self) {
        let mut tabs = self.tabs.borrow_mut();
        let mut ordered = Vec::new();
        for i in 0..self.notebook.n_pages() {
            if let Some(w) = self.notebook.nth_page(Some(i)) {
                if let Some(t) = tabs.iter().find(|t| t.paned.upcast_ref::<gtk::Widget>() == &w) {
                    ordered.push(t.clone());
                }
            }
        }
        if ordered.len() == tabs.len() {
            *tabs = ordered;
        }
    }

    pub fn current_tab(&self) -> Option<Rc<Tab>> {
        let i = self.notebook.current_page()? as usize;
        self.tabs.borrow().get(i).cloned()
    }

    pub fn focused_pane(&self) -> Option<Rc<Pane>> {
        self.current_tab().map(|t| t.focused())
    }

    pub fn tab_count(&self) -> usize {
        self.tabs.borrow().len()
    }

    /// Ctrl+T：新标签，打开当前位置的副本。
    pub fn new_tab(self: &Rc<Self>) {
        let path = self.focused_pane().map(|p| p.path()).unwrap_or_else(|| "/".into());
        self.add_tab(vec![path], 0, 0.5, true);
    }

    pub fn close_current_tab(self: &Rc<Self>) {
        if let Some(t) = self.current_tab() {
            self.close_tab(&t);
        }
    }

    fn close_tab(self: &Rc<Self>, tab: &Rc<Tab>) {
        if self.tabs.borrow().len() <= 1 {
            return;
        }
        if let Some(i) = self.notebook.page_num(&tab.paned) {
            self.notebook.remove_page(Some(i));
        }
        self.tabs.borrow_mut().retain(|t| !Rc::ptr_eq(t, tab));
        self.update_close_buttons();
        self.after_tab_change();
        self.save_session_soon();
    }

    pub fn cycle_tab(&self, delta: i32) {
        let n = self.notebook.n_pages() as i32;
        if n <= 1 {
            return;
        }
        let cur = self.notebook.current_page().unwrap_or(0) as i32;
        self.notebook.set_current_page(Some(((cur + delta).rem_euclid(n)) as u32));
    }

    /// Ctrl+\：当前标签分屏 / 取消分屏。
    pub fn toggle_split(self: &Rc<Self>) {
        if let Some(t) = self.current_tab() {
            self.toggle_split_of(&t);
        }
    }

    fn toggle_split_of(self: &Rc<Self>, tab: &Rc<Tab>) {
        if tab.is_split() {
            // 关掉没有焦点的那个窗格
            let keep = tab.focused();
            tab.panes.borrow_mut().retain(|p| Rc::ptr_eq(p, &keep));
            tab.focus.set(0);
            self.layout_tab(tab, 0.5);
            keep.focus_content();
        } else {
            let cur = tab.focused();
            let pane = Pane::new(&cur.path());
            self.hook_pane(tab, &pane);
            tab.panes.borrow_mut().push(pane.clone());
            tab.focus.set(1);
            self.layout_tab(tab, 0.5);
            glib::idle_add_local_once(move || pane.focus_content());
        }
        self.update_tab_label(tab);
        self.notify_window();
        self.save_session_soon();
    }

    fn after_tab_change(self: &Rc<Self>) {
        if let Some(t) = self.current_tab() {
            self.update_tab_label(&t);
        }
        self.notify_window();
        self.save_session_soon();
    }

    /// 标题栏、侧栏选中项跟着当前标签的焦点窗格走。
    fn notify_window(&self) {
        if let Some(w) = crate::window::main() {
            let p = self.focused_pane().map(|p| p.path()).unwrap_or_default();
            w.files_navigated(&p);
        }
    }

    // ---------- 会话 ----------

    pub fn session(&self) -> Session {
        let tabs: Vec<TabState> = self
            .tabs
            .borrow()
            .iter()
            .map(|t| {
                let w = t.paned.width();
                let ratio = if t.is_split() && w > 0 { t.paned.position() as f64 / w as f64 } else { 0.5 };
                TabState { panes: t.panes.borrow().iter().map(|p| p.path()).collect(), focus: t.focus.get(), ratio }
            })
            .collect();
        Session { tabs, active: self.notebook.current_page().unwrap_or(0) as usize }
    }

    pub fn save_session(&self) {
        if state::selftest() || self.tabs.borrow().is_empty() {
            return;
        }
        prefs::set("session", self.session().to_json());
    }

    fn save_session_soon(&self) {
        let g = self.save_gen.get() + 1;
        self.save_gen.set(g);
        let w = self.me.borrow().clone();
        glib::timeout_add_local_once(Duration::from_millis(600), move || {
            if let Some(p) = w.upgrade() {
                if p.save_gen.get() == g {
                    p.save_session();
                }
            }
        });
    }

    // ---------- 传输浮层 ----------

    fn update_float(&self) {
        let (running, mut done, mut total) = state::with(|s| {
            let mut d = 0i64;
            let mut t = 0i64;
            for v in s.running.values() {
                d += v.i("bytes_done").max(0);
                t += v.i("bytes_total").max(0);
            }
            (s.running.len(), d, t)
        });
        let mut n = running;
        for j in crate::transfers::jobs() {
            if j.state == "running" {
                n += 1;
                done += j.done.max(0);
                total += j.total.max(0);
            }
        }
        self.float.set_visible(n > 0);
        if n == 0 {
            return;
        }
        let mut text = tr_args("browse.transfers_active", &[("n", n.to_string())]);
        if total > 0 {
            text.push_str(&format!(" · {} / {}", fmt::bytes(done), fmt::bytes(total)));
            self.float_bar.set_fraction((done as f64 / total as f64).clamp(0.0, 1.0));
        } else {
            self.float_bar.pulse();
        }
        self.float_label.set_text(&text);
    }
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
    fn is_ready(&self) -> bool {
        self.focused_pane().is_some_and(|p| p.ready())
    }
    fn error_text(&self) -> Option<String> {
        self.focused_pane().and_then(|p| p.error_text())
    }
    fn title(&self) -> String {
        self.focused_pane().map(|p| p.title()).unwrap_or_else(|| "LemuniDrive".into())
    }
    fn subtitle(&self) -> String {
        let Some(p) = self.focused_pane() else { return String::new() };
        let path = p.path();
        if paths::components(&path).len() <= 1 {
            String::new()
        } else {
            path
        }
    }
    fn actions(self: Rc<Self>) -> Vec<gtk::Widget> {
        let w = Rc::downgrade(&self);
        let newf = ui::icon_button("folder-new-symbolic", &format!("{} (Ctrl+Shift+N)", tr("files.new_folder")), move || {
            if let Some(p) = w.upgrade().and_then(|p| p.focused_pane()) {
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
                    if let Some(p) = w1.upgrade().and_then(|p| p.focused_pane()) {
                        p.choose_upload(false);
                    }
                }),
                ui::mi(&tr("files.upload_folder"), "folder-symbolic", move || {
                    if let Some(p) = w2.upgrade().and_then(|p| p.focused_pane()) {
                        p.choose_upload(true);
                    }
                }),
            ],
            Rc::new(move || pop2.popdown()),
        );
        pop.set_child(Some(&b));
        up.set_popover(Some(&pop));
        let w = Rc::downgrade(&self);
        let share = ui::icon_button("insert-link-symbolic", &format!("{} (Ctrl+Shift+O)", tr("shareopen.title")), move || {
            let origin = w.upgrade().and_then(|p| p.focused_pane()).map(|p| p.path());
            crate::shareopen::open_dialog(None, origin);
        });
        vec![share.upcast(), up.upcast(), newf.upcast()]
    }
    fn reload(self: Rc<Self>) {
        if self.tabs.borrow().is_empty() {
            self.ensure_tabs(None);
            return;
        }
        if let Some(p) = self.focused_pane() {
            p.reload();
        }
    }
    fn navigate(self: Rc<Self>, path: String) {
        if self.tabs.borrow().is_empty() {
            self.ensure_tabs(Some(path));
            return;
        }
        if let Some(p) = self.focused_pane() {
            if p.path() != path || !p.query().is_empty() {
                p.navigate_to(&path, true);
            }
        }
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
