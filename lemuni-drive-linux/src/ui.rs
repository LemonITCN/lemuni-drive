//! 控件与对话框：标签、按钮、表单、「i」气泡、状态标记、表格（ColumnView）、右键菜单、对话框、二维码。
//! 界面专业克制：图标一律用符号图标主题（*-symbolic），说明进「i」气泡，不铺解释性小字。

use std::cell::{Cell, RefCell};
use std::cmp::Ordering;
use std::future::Future;
use std::rc::Rc;

use gtk::prelude::*;
use gtk::{gdk, gio, glib, pango};
use lemuni_kit::http::Error;
use lemuni_kit::tr;
use serde_json::Value;

// ---------- 基础控件 ----------

pub fn label(text: &str) -> gtk::Label {
    let l = gtk::Label::new(Some(text));
    l.set_xalign(0.0);
    l
}

pub fn secondary(text: &str) -> gtk::Label {
    let l = label(text);
    l.add_css_class("dim-label");
    l
}

pub fn small(text: &str) -> gtk::Label {
    let l = secondary(text);
    l.add_css_class("lmd-small");
    l
}

pub fn heading(text: &str) -> gtk::Label {
    let l = label(text);
    l.add_css_class("heading");
    l
}

pub fn title(text: &str) -> gtk::Label {
    let l = label(text);
    l.add_css_class("title-2");
    l
}

pub fn mono(text: &str) -> gtk::Label {
    let l = label(text);
    l.add_css_class("monospace");
    l.set_selectable(true);
    l.set_wrap(true);
    l.set_wrap_mode(pango::WrapMode::WordChar);
    l
}

pub fn wrap(text: &str) -> gtk::Label {
    let l = label(text);
    l.set_wrap(true);
    l.set_wrap_mode(pango::WrapMode::WordChar);
    l.set_max_width_chars(70);
    l
}

pub fn ellipsize(l: &gtk::Label) {
    l.set_ellipsize(pango::EllipsizeMode::End);
}

pub fn hbox(spacing: i32) -> gtk::Box {
    gtk::Box::new(gtk::Orientation::Horizontal, spacing)
}

pub fn vbox(spacing: i32) -> gtk::Box {
    gtk::Box::new(gtk::Orientation::Vertical, spacing)
}

pub fn spacer() -> gtk::Box {
    let b = hbox(0);
    b.set_hexpand(true);
    b
}

pub fn separator() -> gtk::Separator {
    gtk::Separator::new(gtk::Orientation::Horizontal)
}

pub fn margin(w: &impl IsA<gtk::Widget>, m: i32) {
    w.set_margin_top(m);
    w.set_margin_bottom(m);
    w.set_margin_start(m);
    w.set_margin_end(m);
}

pub fn margins(w: &impl IsA<gtk::Widget>, top: i32, end: i32, bottom: i32, start: i32) {
    w.set_margin_top(top);
    w.set_margin_end(end);
    w.set_margin_bottom(bottom);
    w.set_margin_start(start);
}

pub fn icon(name: &str, size: i32) -> gtk::Image {
    let i = gtk::Image::from_icon_name(name);
    i.set_pixel_size(size);
    i
}

pub fn button(text: &str, f: impl Fn() + 'static) -> gtk::Button {
    let b = gtk::Button::with_label(text);
    b.connect_clicked(move |_| f());
    b
}

pub fn primary(text: &str, f: impl Fn() + 'static) -> gtk::Button {
    let b = button(text, f);
    b.add_css_class("suggested-action");
    b
}

/// 带图标与文字的按钮。
pub fn button_icon(icon_name: &str, text: &str, f: impl Fn() + 'static) -> gtk::Button {
    let b = gtk::Button::new();
    let h = hbox(6);
    h.append(&icon(icon_name, 16));
    h.append(&gtk::Label::new(Some(text)));
    b.set_child(Some(&h));
    b.connect_clicked(move |_| f());
    b
}

/// 工具栏上的图标按钮（无边框，有提示文字与可访问名称）。
pub fn icon_button(icon_name: &str, tip: &str, f: impl Fn() + 'static) -> gtk::Button {
    let b = gtk::Button::from_icon_name(icon_name);
    b.set_tooltip_text(Some(tip));
    b.add_css_class("flat");
    b.connect_clicked(move |_| f());
    b
}

/// 「i」气泡：说明文字不铺在界面上，点开才显示。
pub fn info(text: &str) -> gtk::MenuButton {
    let mb = gtk::MenuButton::new();
    mb.set_icon_name("dialog-information-symbolic");
    mb.add_css_class("flat");
    // 「i」不要按钮边框，只是一个小图标
    mb.set_has_frame(false);
    mb.add_css_class("lmd-info");
    mb.set_tooltip_text(Some(&tr("common.more_info")));
    mb.set_valign(gtk::Align::Center);
    let pop = gtk::Popover::new();
    let l = wrap(text);
    // 换行标签在弹出框里要给最小宽度，否则可能被压成一条窄缝
    l.set_width_chars(28);
    l.set_max_width_chars(48);
    l.set_xalign(0.0);
    l.set_selectable(true);
    margin(&l, 8);
    // 可选择的标签一拿到焦点就全选，弹出时取消选中，免得整段文字高亮
    let l2 = l.clone();
    pop.connect_map(move |_| {
        let l = l2.clone();
        glib::idle_add_local_once(move || l.select_region(0, 0));
    });
    pop.set_child(Some(&l));
    mb.set_popover(Some(&pop));
    mb
}

/// 控件后面跟一个「i」气泡；没有说明文字时不显示「i」（docs/desktop.md §6.1.1）。
pub fn with_info(w: &impl IsA<gtk::Widget>, text: &str) -> gtk::Box {
    let h = hbox(4);
    h.append(w);
    if !text.trim().is_empty() {
        h.append(&info(text));
    }
    h
}

/// 对话框的父窗口：当前在前台的窗口（设置窗口、另一个对话框），没有时设置窗口（打开着的话），再没有用主窗口。
pub fn parent_window() -> Option<gtk::Window> {
    for o in gtk::Window::list_toplevels() {
        if let Ok(w) = o.downcast::<gtk::Window>() {
            if w.is_visible() && w.is_active() {
                return Some(w);
            }
        }
    }
    if let Some(s) = crate::settings_window::get() {
        if s.window.is_visible() {
            return Some(s.window.clone());
        }
    }
    crate::window::main_window()
}

/// 状态标记：彩色圆点 + 文字。kind：ok / warn / error / muted。
pub fn status(text: &str, kind: &str) -> gtk::Box {
    let h = hbox(6);
    let dot = gtk::Label::new(Some("\u{25CF}"));
    dot.add_css_class(match kind {
        "ok" => "success",
        "warn" => "warning",
        "error" => "error",
        _ => "dim-label",
    });
    let l = label(text);
    ellipsize(&l);
    h.append(&dot);
    h.append(&l);
    h.set_tooltip_text(Some(text));
    h
}

pub fn entry(text: &str, placeholder: &str) -> gtk::Entry {
    let e = gtk::Entry::new();
    e.set_text(text);
    if !placeholder.is_empty() {
        e.set_placeholder_text(Some(placeholder));
    }
    e.set_width_chars(28);
    e
}

pub fn password(placeholder: &str) -> gtk::PasswordEntry {
    let e = gtk::PasswordEntry::new();
    e.set_show_peek_icon(true);
    if !placeholder.is_empty() {
        e.set_property("placeholder-text", placeholder);
    }
    e
}

pub fn check(text: &str, on: bool) -> gtk::CheckButton {
    let c = gtk::CheckButton::with_label(text);
    c.set_active(on);
    c
}

/// 多行文本框。
pub struct TextArea {
    pub scroll: gtk::ScrolledWindow,
    pub view: gtk::TextView,
}

impl TextArea {
    pub fn new(text: &str, height: i32, mono: bool) -> TextArea {
        let view = gtk::TextView::new();
        view.buffer().set_text(text);
        view.set_wrap_mode(gtk::WrapMode::WordChar);
        if mono {
            view.add_css_class("monospace");
        }
        margin(&view, 4);
        let scroll = gtk::ScrolledWindow::builder().hscrollbar_policy(gtk::PolicyType::Never).min_content_height(height).child(&view).build();
        scroll.add_css_class("frame");
        TextArea { scroll, view }
    }
    pub fn text(&self) -> String {
        let b = self.view.buffer();
        b.text(&b.start_iter(), &b.end_iter(), false).to_string()
    }
}

/// 下拉选择（值 + 显示文字）。
#[derive(Clone)]
pub struct Choice {
    pub widget: gtk::DropDown,
    values: Rc<RefCell<Vec<String>>>,
}

impl Choice {
    pub fn new(options: &[(String, String)], selected: &str) -> Choice {
        let labels: Vec<&str> = options.iter().map(|(_, l)| l.as_str()).collect();
        let widget = gtk::DropDown::from_strings(&labels);
        let c = Choice { widget, values: Rc::new(RefCell::new(options.iter().map(|(v, _)| v.clone()).collect())) };
        c.select(selected);
        c
    }
    pub fn of(options: &[(&str, String)], selected: &str) -> Choice {
        let o: Vec<(String, String)> = options.iter().map(|(v, l)| (v.to_string(), l.clone())).collect();
        Choice::new(&o, selected)
    }
    pub fn value(&self) -> String {
        let i = self.widget.selected() as usize;
        self.values.borrow().get(i).cloned().unwrap_or_default()
    }
    pub fn select(&self, v: &str) {
        if let Some(i) = self.values.borrow().iter().position(|x| x == v) {
            self.widget.set_selected(i as u32);
        }
    }
    pub fn set_options(&self, options: &[(String, String)], selected: &str) {
        let labels: Vec<&str> = options.iter().map(|(_, l)| l.as_str()).collect();
        self.widget.set_model(Some(&gtk::StringList::new(&labels)));
        *self.values.borrow_mut() = options.iter().map(|(v, _)| v.clone()).collect();
        self.select(selected);
    }
    pub fn on_change(&self, f: impl Fn(String) + 'static) {
        let me = self.clone();
        self.widget.connect_selected_notify(move |_| f(me.value()));
    }
}

/// 两列表单：右对齐的标签 + 控件。
pub struct Form {
    pub grid: gtk::Grid,
    row: Cell<i32>,
}

impl Form {
    pub fn new() -> Form {
        let grid = gtk::Grid::new();
        grid.set_row_spacing(10);
        grid.set_column_spacing(12);
        Form { grid, row: Cell::new(0) }
    }
    /// 加一行，返回（标签，控件）以便按条件隐藏整行。
    pub fn add(&self, text: &str, w: &impl IsA<gtk::Widget>) -> gtk::Label {
        let l = label(text);
        l.set_xalign(1.0);
        l.add_css_class("dim-label");
        l.set_valign(gtk::Align::Center);
        let r = self.row.get();
        self.grid.attach(&l, 0, r, 1, 1);
        self.grid.attach(w, 1, r, 1, 1);
        self.row.set(r + 1);
        l
    }
    pub fn add_full(&self, w: &impl IsA<gtk::Widget>) {
        let r = self.row.get();
        self.grid.attach(w, 1, r, 1, 1);
        self.row.set(r + 1);
    }
}

// ---------- 剪贴板与打开 ----------

/// 键盘当前按着的修饰键（点侧栏时判断 Ctrl、拖放时判断 Alt）。
pub fn modifiers() -> gdk::ModifierType {
    gdk::Display::default().and_then(|d| d.default_seat()).and_then(|s| s.keyboard()).map(|k| k.modifier_state()).unwrap_or_else(gdk::ModifierType::empty)
}

pub fn copy_text(s: &str) {
    if let Some(d) = gdk::Display::default() {
        d.clipboard().set_text(s);
    }
}

/// 用系统默认程序打开本机路径（目录在文件管理器中打开）。
pub fn open_path(p: &std::path::Path) {
    if crate::state::selftest() {
        return;
    }
    let f = gio::File::for_path(p);
    let _ = gio::AppInfo::launch_default_for_uri(&f.uri(), None::<&gio::AppLaunchContext>);
}

pub fn open_uri(uri: &str) {
    if crate::state::selftest() {
        return;
    }
    if uri.starts_with("https://") || uri.starts_with("http://") || uri.starts_with("file://") {
        let _ = gio::AppInfo::launch_default_for_uri(uri, None::<&gio::AppLaunchContext>);
    }
}

pub fn spawn<F: Future<Output = ()> + 'static>(f: F) {
    glib::spawn_future_local(f);
}

// ---------- 状态区（加载中 / 空 / 出错） ----------

pub struct StateView {
    pub stack: gtk::Stack,
    page: gtk::Box,
    icon: gtk::Image,
    title: gtk::Label,
    detail: gtk::Label,
    action: gtk::Button,
    spinner: gtk::Spinner,
    act: Rc<RefCell<Option<Rc<dyn Fn()>>>>,
}

impl StateView {
    pub fn new(content: &impl IsA<gtk::Widget>) -> Rc<StateView> {
        let stack = gtk::Stack::new();
        stack.set_vexpand(true);
        stack.set_hexpand(true);
        stack.add_named(content, Some("content"));
        let page = vbox(10);
        page.set_valign(gtk::Align::Center);
        page.set_halign(gtk::Align::Center);
        let spinner = gtk::Spinner::new();
        spinner.set_size_request(28, 28);
        let icon = icon("folder-symbolic", 48);
        icon.add_css_class("dim-label");
        let title = gtk::Label::new(None);
        title.add_css_class("title-3");
        let detail = gtk::Label::new(None);
        detail.add_css_class("dim-label");
        detail.set_wrap(true);
        detail.set_justify(gtk::Justification::Center);
        detail.set_max_width_chars(56);
        let action = gtk::Button::new();
        action.set_halign(gtk::Align::Center);
        action.add_css_class("pill");
        for w in [spinner.upcast_ref::<gtk::Widget>(), icon.upcast_ref(), title.upcast_ref(), detail.upcast_ref(), action.upcast_ref()] {
            page.append(w);
        }
        stack.add_named(&page, Some("state"));
        let act: Rc<RefCell<Option<Rc<dyn Fn()>>>> = Rc::new(RefCell::new(None));
        let a = act.clone();
        action.connect_clicked(move |_| {
            let f = a.borrow().clone();
            if let Some(f) = f {
                f();
            }
        });
        stack.set_visible_child_name("content");
        Rc::new(StateView { stack, page, icon, title, detail, action, spinner, act })
    }

    fn show(&self, loading: bool, icon_name: &str, title: &str, detail: &str, action: Option<(String, Rc<dyn Fn()>)>) {
        self.detail.remove_css_class("lmd-error-text");
        self.spinner.set_visible(loading);
        if loading {
            self.spinner.start();
        } else {
            self.spinner.stop();
        }
        self.icon.set_visible(!loading && !icon_name.is_empty());
        self.icon.set_icon_name(Some(icon_name));
        self.title.set_text(title);
        self.title.set_visible(!title.is_empty());
        self.detail.set_text(detail);
        self.detail.set_visible(!detail.is_empty());
        match action {
            Some((l, f)) => {
                self.action.set_label(&l);
                self.action.set_visible(true);
                *self.act.borrow_mut() = Some(f);
            }
            None => {
                self.action.set_visible(false);
                *self.act.borrow_mut() = None;
            }
        }
        self.page.set_visible(true);
        self.stack.set_visible_child_name("state");
    }

    pub fn loading(&self) {
        self.show(true, "", "", "", None);
    }
    pub fn empty(&self, icon_name: &str, title: &str, detail: &str, action: Option<(String, Rc<dyn Fn()>)>) {
        self.show(false, icon_name, title, detail, action);
    }
    /// 错误就地显示（列表区域内的空状态 + 重试），不弹对话框（§6.3）。
    pub fn error(&self, text: &str, retry: Rc<dyn Fn()>) {
        self.show(false, "dialog-warning-symbolic", &tr("common.load_failed"), text, Some((tr("common.retry"), retry)));
        self.detail.add_css_class("lmd-error-text");
    }
    pub fn hide(&self) {
        self.detail.remove_css_class("lmd-error-text");
        self.spinner.stop();
        self.stack.set_visible_child_name("content");
    }
    pub fn is_error(&self) -> bool {
        self.stack.visible_child_name().as_deref() == Some("state") && self.detail.has_css_class("lmd-error-text")
    }
    pub fn is_loading(&self) -> bool {
        self.stack.visible_child_name().as_deref() == Some("state") && self.spinner.is_visible()
    }
    pub fn error_text(&self) -> String {
        self.detail.text().to_string()
    }
}

// ---------- 右键菜单 ----------

pub struct MenuItem {
    pub label: String,
    pub icon: &'static str,
    pub enabled: bool,
    pub danger: bool,
    pub action: Option<Rc<dyn Fn()>>,
}

pub fn mi(label: &str, icon: &'static str, f: impl Fn() + 'static) -> MenuItem {
    MenuItem { label: label.into(), icon, enabled: true, danger: false, action: Some(Rc::new(f)) }
}

pub fn mi_danger(label: &str, icon: &'static str, f: impl Fn() + 'static) -> MenuItem {
    MenuItem { danger: true, ..mi(label, icon, f) }
}

/// 不可点的说明行（例如失败原因）。
pub fn mi_note(label: &str) -> MenuItem {
    MenuItem { label: label.into(), icon: "", enabled: false, danger: false, action: Some(Rc::new(|| {})) }
}

pub fn sep() -> MenuItem {
    MenuItem { label: String::new(), icon: "", enabled: false, danger: false, action: None }
}

/// 构建菜单内容（托盘预览与右键菜单共用）。
pub fn menu_box(items: &[MenuItem], on_pick: Rc<dyn Fn()>) -> gtk::Box {
    let b = vbox(0);
    for it in items {
        let Some(action) = it.action.clone() else {
            let s = separator();
            margins(&s, 4, 0, 4, 0);
            b.append(&s);
            continue;
        };
        let btn = gtk::Button::new();
        btn.add_css_class("flat");
        btn.add_css_class("lmd-menuitem");
        let h = hbox(8);
        let i = icon(if it.icon.is_empty() { "list-remove-symbolic" } else { it.icon }, 16);
        i.set_opacity(if it.icon.is_empty() { 0.0 } else { 1.0 });
        h.append(&i);
        let l = label(&it.label);
        ellipsize(&l);
        l.set_max_width_chars(60);
        if it.danger {
            l.add_css_class("error");
        }
        h.append(&l);
        btn.set_child(Some(&h));
        btn.set_sensitive(it.enabled);
        let pick = on_pick.clone();
        btn.connect_clicked(move |_| {
            pick();
            action();
        });
        b.append(&btn);
    }
    b
}

/// 在 parent 的 (x, y) 处弹出菜单。
pub fn popup_menu(parent: &impl IsA<gtk::Widget>, x: f64, y: f64, items: Vec<MenuItem>) {
    if items.is_empty() {
        return;
    }
    let pop = gtk::Popover::new();
    pop.set_has_arrow(false);
    pop.set_position(gtk::PositionType::Bottom);
    pop.set_halign(gtk::Align::Start);
    pop.add_css_class("menu");
    pop.set_parent(parent);
    pop.set_pointing_to(Some(&gdk::Rectangle::new(x as i32, y as i32, 1, 1)));
    let p2 = pop.clone();
    // 先关菜单再执行（执行时可能弹出对话框）
    let b = menu_box(&items, Rc::new(move || p2.popdown()));
    margin(&b, 4);
    pop.set_child(Some(&b));
    pop.connect_closed(|p| {
        let p = p.clone();
        glib::idle_add_local_once(move || p.unparent());
    });
    pop.popup();
}

// ---------- 表格（ColumnView） ----------

pub type TextFn = Rc<dyn Fn(&Value) -> String>;

pub enum ColKind {
    Text(TextFn),
    /// 图标名 + 文字
    Icon(TextFn, TextFn),
    Widget(Rc<dyn Fn(&Value) -> gtk::Widget>),
}

pub enum SortKey {
    Str(TextFn),
    Num(Rc<dyn Fn(&Value) -> f64>),
}

pub struct Col {
    pub id: &'static str,
    pub title: String,
    pub width: i32,
    pub expand: bool,
    pub kind: ColKind,
    pub secondary: bool,
    pub mono: bool,
    pub right: bool,
    pub tint: Option<Rc<dyn Fn(&Value) -> Option<&'static str>>>,
    pub sort: Option<SortKey>,
}

impl Col {
    pub fn text(id: &'static str, title: &str, width: i32, f: impl Fn(&Value) -> String + 'static) -> Col {
        Col { id, title: title.into(), width, expand: false, kind: ColKind::Text(Rc::new(f)), secondary: false, mono: false, right: false, tint: None, sort: None }
    }
    pub fn icon_text(id: &'static str, title: &str, width: i32, icon: impl Fn(&Value) -> String + 'static, f: impl Fn(&Value) -> String + 'static) -> Col {
        Col { kind: ColKind::Icon(Rc::new(icon), Rc::new(f)), ..Col::text(id, title, width, |_| String::new()) }
    }
    pub fn widget(id: &'static str, title: &str, width: i32, f: impl Fn(&Value) -> gtk::Widget + 'static) -> Col {
        Col { kind: ColKind::Widget(Rc::new(f)), ..Col::text(id, title, width, |_| String::new()) }
    }
    pub fn secondary(mut self) -> Col {
        self.secondary = true;
        self
    }
    pub fn mono(mut self) -> Col {
        self.mono = true;
        self
    }
    pub fn right(mut self) -> Col {
        self.right = true;
        self
    }
    pub fn expand(mut self) -> Col {
        self.expand = true;
        self
    }
    pub fn tint(mut self, f: impl Fn(&Value) -> Option<&'static str> + 'static) -> Col {
        self.tint = Some(Rc::new(f));
        self
    }
    pub fn sort_str(mut self, f: impl Fn(&Value) -> String + 'static) -> Col {
        self.sort = Some(SortKey::Str(Rc::new(f)));
        self
    }
    pub fn sort_num(mut self, f: impl Fn(&Value) -> f64 + 'static) -> Col {
        self.sort = Some(SortKey::Num(Rc::new(f)));
        self
    }
}

const PROBE_KEY: &str = "__lmd_sort_probe";

pub fn value_of(o: &glib::Object) -> Value {
    o.downcast_ref::<glib::BoxedAnyObject>().map(|b| b.borrow::<Value>().clone()).unwrap_or(Value::Null)
}

pub struct Table {
    pub view: gtk::ColumnView,
    pub scroll: gtk::ScrolledWindow,
    pub store: gio::ListStore,
    pub sorted: gtk::SortListModel,
    pub sel: gtk::MultiSelection,
    columns: RefCell<Vec<(&'static str, gtk::ColumnViewColumn)>>,
    /// 探测当前主排序列（GTK 4.6 没有 primary_sort_column，见 sort_state）
    probe: Rc<Cell<Option<&'static str>>>,
    pub key: RefCell<Rc<dyn Fn(&Value) -> String>>,
    pin_first: Rc<RefCell<Option<Rc<dyn Fn(&Value) -> bool>>>>,
    pub on_activate: RefCell<Option<Rc<dyn Fn(Value)>>>,
    pub on_menu: RefCell<Option<Rc<dyn Fn(Vec<Value>) -> Vec<MenuItem>>>>,
    pub on_delete: RefCell<Option<Rc<dyn Fn(Vec<Value>)>>>,
    pub on_select: RefCell<Option<Rc<dyn Fn()>>>,
    /// 从某一行开始拖动：返回拖出去的内容（None 表示不拖）
    pub on_drag: RefCell<Option<Rc<dyn Fn(u32) -> Option<gdk::ContentProvider>>>>,
}

impl Table {
    pub fn new(cols: Vec<Col>) -> Rc<Table> {
        let store = gio::ListStore::new::<glib::BoxedAnyObject>();
        let sorted = gtk::SortListModel::new(Some(store.clone()), None::<gtk::Sorter>);
        let sel = gtk::MultiSelection::new(Some(sorted.clone()));
        let view = gtk::ColumnView::new(Some(sel.clone()));
        view.set_show_row_separators(false);
        view.set_reorderable(false);
        view.add_css_class("lmd-table");
        let scroll = gtk::ScrolledWindow::builder().child(&view).vexpand(true).hexpand(true).build();
        let pin_first: Rc<RefCell<Option<Rc<dyn Fn(&Value) -> bool>>>> = Rc::new(RefCell::new(None));
        let t = Rc::new(Table {
            view,
            scroll,
            store,
            sorted,
            sel,
            columns: RefCell::new(Vec::new()),
            key: RefCell::new(Rc::new(|v: &Value| lemuni_kit::JsonExt::s(v, "id"))),
            pin_first: pin_first.clone(),
            probe: Rc::new(Cell::new(None)),
            on_activate: RefCell::new(None),
            on_menu: RefCell::new(None),
            on_delete: RefCell::new(None),
            on_select: RefCell::new(None),
            on_drag: RefCell::new(None),
        });
        let weak = Rc::downgrade(&t);
        for c in cols {
            let factory = gtk::SignalListItemFactory::new();
            let w2 = weak.clone();
            let is_widget = matches!(c.kind, ColKind::Widget(_));
            let has_icon = matches!(c.kind, ColKind::Icon(_, _));
            let (secondary, mono, right) = (c.secondary, c.mono, c.right);
            factory.connect_setup(move |_, obj| {
                let Some(li) = obj.downcast_ref::<gtk::ListItem>() else { return };
                let cell = hbox(6);
                cell.set_margin_top(3);
                cell.set_margin_bottom(3);
                if !is_widget {
                    if has_icon {
                        cell.append(&icon("text-x-generic-symbolic", 16));
                    }
                    let l = label("");
                    ellipsize(&l);
                    l.set_hexpand(true);
                    if right {
                        l.set_xalign(1.0);
                    }
                    if secondary {
                        l.add_css_class("dim-label");
                    }
                    if mono {
                        l.add_css_class("monospace");
                    }
                    cell.append(&l);
                }
                // 右键：以这一行为对象（没选中时先选中它）
                let g = gtk::GestureClick::new();
                g.set_button(gdk::BUTTON_SECONDARY);
                let li_w = li.downgrade();
                let tw = w2.clone();
                let cell_w = cell.downgrade();
                g.connect_pressed(move |g, _, x, y| {
                    let (Some(li), Some(t), Some(cell)) = (li_w.upgrade(), tw.upgrade(), cell_w.upgrade()) else { return };
                    g.set_state(gtk::EventSequenceState::Claimed);
                    let pos = li.position();
                    if pos != gtk::INVALID_LIST_POSITION && !t.sel.is_selected(pos) {
                        t.sel.select_item(pos, true);
                    }
                    let (vx, vy) = cell.translate_coordinates(&t.view, x, y).unwrap_or((x, y));
                    t.show_menu(vx, vy);
                });
                cell.add_controller(g);
                // 拖动这一行（文件浏览：拖到另一个窗格 = 复制，按住 Alt = 移动）
                let ds = gtk::DragSource::new();
                ds.set_actions(gdk::DragAction::COPY | gdk::DragAction::MOVE);
                let li_w = li.downgrade();
                let tw = w2.clone();
                ds.connect_prepare(move |_, _, _| {
                    let (li, t) = (li_w.upgrade()?, tw.upgrade()?);
                    let f = t.on_drag.borrow().clone()?;
                    f(li.position())
                });
                cell.add_controller(ds);
                li.set_child(Some(&cell));
            });
            let kind = Rc::new(c.kind);
            let tint = c.tint.clone();
            factory.connect_bind(move |_, obj| {
                let Some(li) = obj.downcast_ref::<gtk::ListItem>() else { return };
                let (Some(item), Some(cell)) = (li.item(), li.child().and_downcast::<gtk::Box>()) else { return };
                let v = value_of(&item);
                match kind.as_ref() {
                    ColKind::Widget(f) => {
                        while let Some(ch) = cell.first_child() {
                            cell.remove(&ch);
                        }
                        let w = f(&v);
                        w.set_hexpand(true);
                        cell.append(&w);
                    }
                    ColKind::Text(f) | ColKind::Icon(_, f) => {
                        let mut child = cell.first_child();
                        if let ColKind::Icon(ic, _) = kind.as_ref() {
                            if let Some(img) = child.clone().and_downcast::<gtk::Image>() {
                                img.set_icon_name(Some(&ic(&v)));
                            }
                            child = child.and_then(|c| c.next_sibling());
                        }
                        if let Some(l) = child.and_downcast::<gtk::Label>() {
                            let text = f(&v);
                            l.set_text(&text);
                            l.set_tooltip_text(if text.chars().count() > 24 { Some(&text) } else { None });
                            for cls in ["error", "warning", "success", "accent"] {
                                l.remove_css_class(cls);
                            }
                            if let Some(t) = tint.as_ref().and_then(|t| t(&v)) {
                                l.add_css_class(t);
                            }
                        }
                    }
                }
            });
            let col = gtk::ColumnViewColumn::new(Some(&c.title), Some(factory));
            col.set_resizable(true);
            if c.expand {
                col.set_expand(true);
            }
            if c.width > 0 {
                col.set_fixed_width(c.width);
            }
            if let Some(sk) = c.sort {
                let pin = pin_first.clone();
                let probe = t.probe.clone();
                let cid = c.id;
                let sorter = gtk::CustomSorter::new(move |a, b| {
                    let (va, vb) = (value_of(a), value_of(b));
                    // 探测对象：记下第一个被问到的列（即主排序列），固定答「大于」，升降序由外层排序器翻转
                    if va.get(PROBE_KEY).is_some() {
                        if probe.get().is_none() {
                            probe.set(Some(cid));
                        }
                        return gtk::Ordering::Larger;
                    }
                    if let Some(p) = pin.borrow().as_ref() {
                        match (p(&va), p(&vb)) {
                            (true, false) => return gtk::Ordering::Smaller,
                            (false, true) => return gtk::Ordering::Larger,
                            _ => {}
                        }
                    }
                    let o = match &sk {
                        SortKey::Str(f) => natural_cmp(&f(&va), &f(&vb)),
                        SortKey::Num(f) => f(&va).partial_cmp(&f(&vb)).unwrap_or(Ordering::Equal),
                    };
                    o.into()
                });
                col.set_sorter(Some(&sorter));
            }
            t.view.append_column(&col);
            t.columns.borrow_mut().push((c.id, col));
        }
        t.sorted.set_sorter(t.view.sorter().as_ref());
        let w = weak.clone();
        t.view.connect_activate(move |_, pos| {
            let Some(t) = w.upgrade() else { return };
            if let Some(o) = t.sel.item(pos) {
                let v = value_of(&o);
                let f = t.on_activate.borrow().clone();
                if let Some(f) = f {
                    f(v);
                }
            }
        });
        // 空白处右键：没有对象的菜单
        let g = gtk::GestureClick::new();
        g.set_button(gdk::BUTTON_SECONDARY);
        let w = weak.clone();
        g.connect_pressed(move |_, _, x, y| {
            if let Some(t) = w.upgrade() {
                t.sel.unselect_all();
                t.show_menu(x, y);
            }
        });
        t.view.add_controller(g);
        let k = gtk::EventControllerKey::new();
        let w = weak.clone();
        k.connect_key_pressed(move |_, key, _, _| {
            let Some(t) = w.upgrade() else { return glib::Propagation::Proceed };
            if key == gdk::Key::Delete || key == gdk::Key::KP_Delete {
                let sel = t.selected();
                let f = t.on_delete.borrow().clone();
                if let (Some(f), false) = (f, sel.is_empty()) {
                    f(sel);
                    return glib::Propagation::Stop;
                }
            }
            if key == gdk::Key::Menu {
                t.show_menu(40.0, 40.0);
                return glib::Propagation::Stop;
            }
            glib::Propagation::Proceed
        });
        t.view.add_controller(k);
        let w = weak.clone();
        t.sel.connect_selection_changed(move |_, _, _| {
            if let Some(t) = w.upgrade() {
                let f = t.on_select.borrow().clone();
                if let Some(f) = f {
                    f();
                }
            }
        });
        t
    }

    fn show_menu(&self, x: f64, y: f64) {
        let f = self.on_menu.borrow().clone();
        if let Some(f) = f {
            popup_menu(&self.view, x, y, f(self.selected()));
        }
    }

    pub fn set_key(&self, f: impl Fn(&Value) -> String + 'static) {
        *self.key.borrow_mut() = Rc::new(f);
    }

    pub fn set_pin_first(&self, f: impl Fn(&Value) -> bool + 'static) {
        *self.pin_first.borrow_mut() = Some(Rc::new(f));
    }

    /// 按某一列排序（初始排序）。
    pub fn sort_by(&self, id: &str, ascending: bool) {
        if let Some((_, c)) = self.columns.borrow().iter().find(|(i, _)| *i == id) {
            self.view.sort_by_column(Some(c), if ascending { gtk::SortType::Ascending } else { gtk::SortType::Descending });
        }
    }

    /// 当前排序：（列 id，是否降序）；没有按任何列排序时为 None。
    /// 做法：拿两个探测对象问一次表头排序器，主排序列的排序器最先被调用并记下自己；
    /// 它固定返回「大于」，表头排序器在降序时会把结果翻成「小于」。
    pub fn sort_state(&self) -> Option<(&'static str, bool)> {
        let sorter = self.view.sorter()?;
        self.probe.set(None);
        let a = glib::BoxedAnyObject::new(serde_json::json!({PROBE_KEY: 1}));
        let b = glib::BoxedAnyObject::new(serde_json::json!({PROBE_KEY: 2}));
        let o = sorter.compare(&a, &b);
        let col = self.probe.take()?;
        Some((col, o == gtk::Ordering::Smaller))
    }

    pub fn column(&self, id: &str) -> Option<gtk::ColumnViewColumn> {
        self.columns.borrow().iter().find(|(i, _)| *i == id).map(|(_, c)| c.clone())
    }

    pub fn column_ids(&self) -> Vec<&'static str> {
        self.columns.borrow().iter().map(|(i, _)| *i).collect()
    }

    pub fn set_column_visible(&self, id: &str, visible: bool) {
        if let Some((_, c)) = self.columns.borrow().iter().find(|(i, _)| *i == id) {
            c.set_visible(visible);
        }
    }

    /// 换掉全部行（保留按 key 相同的选择）。
    pub fn set_rows(&self, rows: Vec<Value>) {
        let key = self.key.borrow().clone();
        let selected: Vec<String> = self.selected().iter().map(|v| key(v)).collect();
        let objs: Vec<glib::Object> = rows.into_iter().map(|v| glib::BoxedAnyObject::new(v).upcast()).collect();
        self.store.splice(0, self.store.n_items(), &objs);
        if !selected.is_empty() {
            for i in 0..self.sorted.n_items() {
                if let Some(o) = self.sorted.item(i) {
                    if selected.contains(&key(&value_of(&o))) {
                        self.sel.select_item(i, false);
                    }
                }
            }
        }
    }

    /// 更新一行（按 key 找；找不到返回 false）。
    pub fn update(&self, v: &Value) -> bool {
        let key = self.key.borrow().clone();
        let k = key(v);
        for i in 0..self.store.n_items() {
            if let Some(o) = self.store.item(i) {
                if key(&value_of(&o)) == k {
                    let n: glib::Object = glib::BoxedAnyObject::new(v.clone()).upcast();
                    self.store.splice(i, 1, &[n]);
                    return true;
                }
            }
        }
        false
    }


    pub fn selected(&self) -> Vec<Value> {
        (0..self.sorted.n_items()).filter(|i| self.sel.is_selected(*i)).filter_map(|i| self.sorted.item(i)).map(|o| value_of(&o)).collect()
    }
}

/// 自然排序（文件名里的数字按数值比较，不区分大小写）。
pub fn natural_cmp(a: &str, b: &str) -> Ordering {
    let (mut ai, mut bi) = (a.chars().peekable(), b.chars().peekable());
    loop {
        match (ai.peek().copied(), bi.peek().copied()) {
            (None, None) => return Ordering::Equal,
            (None, _) => return Ordering::Less,
            (_, None) => return Ordering::Greater,
            (Some(x), Some(y)) if x.is_ascii_digit() && y.is_ascii_digit() => {
                let mut na = String::new();
                while let Some(c) = ai.peek().copied().filter(|c| c.is_ascii_digit()) {
                    na.push(c);
                    ai.next();
                }
                let mut nb = String::new();
                while let Some(c) = bi.peek().copied().filter(|c| c.is_ascii_digit()) {
                    nb.push(c);
                    bi.next();
                }
                let (ta, tb) = (na.trim_start_matches('0'), nb.trim_start_matches('0'));
                let o = ta.len().cmp(&tb.len()).then_with(|| ta.cmp(tb));
                if o != Ordering::Equal {
                    return o;
                }
            }
            (Some(x), Some(y)) => {
                let o = x.to_lowercase().cmp(y.to_lowercase());
                if o != Ordering::Equal {
                    return o;
                }
                ai.next();
                bi.next();
            }
        }
    }
}

// ---------- 对话框 ----------

thread_local! {
    static LIVE: RefCell<Vec<(u64, Rc<dyn std::any::Any>)>> = const { RefCell::new(Vec::new()) };
    static LIVE_ID: Cell<u64> = const { Cell::new(0) };
}

/// 让对象活到窗口关闭为止（对话框的回调只持有弱引用，调用方不必自己保存它）。
pub fn keep_alive(win: &gtk::Window, obj: Rc<dyn std::any::Any>) {
    let id = LIVE_ID.with(|c| {
        c.set(c.get() + 1);
        c.get()
    });
    LIVE.with(|l| l.borrow_mut().push((id, obj)));
    win.connect_destroy(move |_| {
        // 在空闲时释放，避免在对象自己的回调里析构自己
        glib::idle_add_local_once(move || {
            let dead = LIVE.with(|l| {
                let mut l = l.borrow_mut();
                let pos = l.iter().position(|(i, _)| *i == id);
                pos.map(|p| l.remove(p))
            });
            drop(dead);
        });
    });
}

/// 模态对话框：标题、正文、错误行、底部按钮（取消 / 确定）。
pub struct Sheet {
    pub win: gtk::Window,
    pub body: gtk::Box,
    pub ok: gtk::Button,
    pub cancel: gtk::Button,
    pub footer: gtk::Box,
    err: gtk::Label,
    on_close: RefCell<Vec<Rc<dyn Fn()>>>,
}

impl Sheet {
    pub fn new(title: &str, ok_label: &str, width: i32) -> Rc<Sheet> {
        let win = gtk::Window::builder().title(title).modal(true).resizable(true).default_width(width).build();
        if let Some(p) = parent_window() {
            win.set_transient_for(Some(&p));
        }
        win.set_destroy_with_parent(true);
        let outer = vbox(0);
        let body = vbox(12);
        margins(&body, 18, 22, 8, 22);
        let scroll = gtk::ScrolledWindow::builder().hscrollbar_policy(gtk::PolicyType::Never).propagate_natural_height(true).max_content_height(640).child(&body).vexpand(true).build();
        outer.append(&scroll);
        let err = wrap("");
        err.add_css_class("error");
        err.set_visible(false);
        margins(&err, 0, 22, 4, 22);
        outer.append(&err);
        let footer = hbox(8);
        margins(&footer, 8, 18, 16, 18);
        let cancel = gtk::Button::with_label(&tr("common.cancel"));
        let ok = gtk::Button::with_label(ok_label);
        ok.add_css_class("suggested-action");
        footer.append(&spacer());
        footer.append(&cancel);
        footer.append(&ok);
        outer.append(&footer);
        win.set_child(Some(&outer));
        win.set_default_widget(Some(&ok));
        let s = Rc::new(Sheet { win, body, ok, cancel, footer, err, on_close: RefCell::new(Vec::new()) });
        keep_alive(&s.win, s.clone());
        let w = s.win.clone();
        s.cancel.connect_clicked(move |_| w.close());
        let weak = Rc::downgrade(&s);
        s.win.connect_close_request(move |_| {
            if let Some(s) = weak.upgrade() {
                let fs: Vec<Rc<dyn Fn()>> = s.on_close.borrow().clone();
                for f in fs {
                    f();
                }
            }
            glib::Propagation::Proceed
        });
        // Esc 关闭
        let k = gtk::EventControllerKey::new();
        let w = s.win.clone();
        k.connect_key_pressed(move |_, key, _, _| {
            if key == gdk::Key::Escape {
                w.close();
                return glib::Propagation::Stop;
            }
            glib::Propagation::Proceed
        });
        s.win.add_controller(k);
        s
    }

    /// 确定按钮：f 返回 true 时关闭对话框。执行期间按钮不可点。
    pub fn on_ok<F, Fut>(self: &Rc<Self>, f: F)
    where
        F: Fn() -> Fut + 'static,
        Fut: Future<Output = bool> + 'static,
    {
        let weak = Rc::downgrade(self);
        let f = Rc::new(f);
        self.ok.connect_clicked(move |_| {
            let Some(s) = weak.upgrade() else { return };
            s.clear_error();
            let fut = f();
            s.ok.set_sensitive(false);
            spawn(async move {
                let done = fut.await;
                s.ok.set_sensitive(true);
                if done {
                    s.win.close();
                }
            });
        });
    }

    pub fn on_close(&self, f: impl Fn() + 'static) {
        self.on_close.borrow_mut().push(Rc::new(f));
    }

    pub fn show_error(&self, text: &str) {
        self.err.set_text(text);
        self.err.set_visible(!text.is_empty());
    }

    pub fn clear_error(&self) {
        self.show_error("");
    }

    /// 只有一个「完成」按钮。
    pub fn done_only(&self) {
        self.cancel.set_visible(false);
        self.ok.set_label(&tr("common.done"));
        let w = self.win.clone();
        self.ok.connect_clicked(move |_| w.close());
    }

    pub fn present(&self) {
        self.win.present();
    }

    pub fn close(&self) {
        self.win.close();
    }
}

/// 简单的消息框；selftest 时不显示。
pub async fn alert(title: &str, detail: &str) {
    if crate::state::selftest() {
        return;
    }
    let s = Sheet::new(title, &tr("common.ok"), 420);
    s.body.append(&heading(title));
    if !detail.is_empty() {
        let d = wrap(detail);
        d.set_selectable(true);
        s.body.append(&d);
    }
    s.cancel.set_visible(false);
    let (tx, rx) = async_channel::bounded::<()>(1);
    let t2 = tx.clone();
    s.ok.connect_clicked(move |_| {
        let _ = t2.try_send(());
    });
    s.on_close(move || {
        let _ = tx.try_send(());
    });
    s.present();
    let _ = rx.recv().await;
    s.close();
}

pub async fn error(e: &Error) {
    alert(&tr("common.failed"), &e.text()).await;
}

pub async fn error_titled(title: &str, e: &Error) {
    alert(title, &e.text()).await;
}

/// 确认框；selftest 时返回 false。
pub async fn confirm(title: &str, detail: &str, ok: &str, danger: bool) -> bool {
    choose(title, detail, &[ok.to_string()], danger).await == Some(0)
}

/// 多个按钮的选择框（最后一个是取消）；返回按钮序号，取消为 None。
pub async fn choose(title: &str, detail: &str, buttons: &[String], danger: bool) -> Option<usize> {
    if crate::state::selftest() {
        return None;
    }
    let s = Sheet::new(title, "", 440);
    s.body.append(&heading(title));
    if !detail.is_empty() {
        s.body.append(&wrap(detail));
    }
    s.ok.set_visible(false);
    let (tx, rx) = async_channel::bounded::<Option<usize>>(1);
    for (i, b) in buttons.iter().enumerate() {
        let btn = gtk::Button::with_label(b);
        if i == 0 {
            btn.add_css_class(if danger { "destructive-action" } else { "suggested-action" });
        }
        let t = tx.clone();
        btn.connect_clicked(move |_| {
            let _ = t.try_send(Some(i));
        });
        s.footer.append(&btn);
    }
    s.on_close(move || {
        let _ = tx.try_send(None);
    });
    s.present();
    let r = rx.recv().await.unwrap_or(None);
    s.close();
    r
}

/// 输入框；selftest 时返回 None。
pub async fn prompt(title: &str, hint: &str, value: &str, ok: &str, secret: bool) -> Option<String> {
    if crate::state::selftest() {
        return None;
    }
    let s = Sheet::new(title, ok, 420);
    s.body.append(&heading(title));
    if !hint.is_empty() {
        s.body.append(&secondary(hint));
    }
    let (tx, rx) = async_channel::bounded::<Option<String>>(1);
    let get: Rc<dyn Fn() -> String> = if secret {
        let e = password("");
        e.set_activates_default(true);
        s.body.append(&e);
        Rc::new(move || e.text().to_string())
    } else {
        let e = entry(value, "");
        e.set_activates_default(true);
        s.body.append(&e);
        // 文件名：默认选中扩展名之前的部分
        let stem = value.rfind('.').filter(|&i| i > 0).unwrap_or(value.chars().count());
        let e2 = e.clone();
        glib::idle_add_local_once(move || {
            e2.grab_focus();
            e2.select_region(0, stem as i32);
        });
        Rc::new(move || e.text().to_string())
    };
    let t = tx.clone();
    s.ok.connect_clicked(move |_| {
        let _ = t.try_send(Some(get()));
    });
    s.on_close(move || {
        let _ = tx.try_send(None);
    });
    s.present();
    let r = rx.recv().await.unwrap_or(None);
    s.close();
    r
}

// ---------- 代码块 ----------

/// 等宽、可选择、带复制按钮的文本块（令牌、配置片段、恢复码）。
pub fn code_block(text: &str, height: i32) -> (gtk::Box, gtk::TextView) {
    let ta = TextArea::new(text, height, true);
    ta.view.set_editable(false);
    ta.view.set_wrap_mode(gtk::WrapMode::Char);
    let b = vbox(4);
    let copy = gtk::Button::from_icon_name("edit-copy-symbolic");
    copy.add_css_class("flat");
    copy.set_tooltip_text(Some(&tr("common.copy")));
    copy.set_halign(gtk::Align::End);
    let v = ta.view.clone();
    copy.connect_clicked(move |_| {
        let b = v.buffer();
        copy_text(&b.text(&b.start_iter(), &b.end_iter(), false));
    });
    let ov = gtk::Overlay::new();
    ov.set_child(Some(&ta.scroll));
    copy.set_valign(gtk::Align::Start);
    copy.set_margin_top(2);
    copy.set_margin_end(2);
    ov.add_overlay(&copy);
    b.append(&ov);
    (b, ta.view)
}

// ---------- 二维码 ----------

/// 二维码：qr_content 用内置编码画（白底黑码，深色外观下也能扫）；驱动只给图片时用 qr_image（data: URL）。
pub fn qr_widget(content: &str, image: &str, size: i32) -> gtk::Widget {
    if content.is_empty() && image.starts_with("data:") {
        if let Some((_, b64)) = image.split_once(',') {
            let bytes = glib::base64_decode(b64);
            if let Ok(t) = gdk::Texture::from_bytes(&glib::Bytes::from_owned(bytes)) {
                let p = gtk::Picture::for_paintable(&t);
                p.set_size_request(size, size);
                p.set_can_shrink(true);
                return p.upcast();
            }
        }
    }
    let m = Rc::new(lemuni_kit::qr::encode(content));
    let da = gtk::DrawingArea::new();
    da.set_content_width(size);
    da.set_content_height(size);
    da.set_halign(gtk::Align::Center);
    da.set_draw_func(move |_, cr, w, h| {
        let side = w.min(h) as f64;
        cr.set_source_rgb(1.0, 1.0, 1.0);
        cr.rectangle(0.0, 0.0, side, side);
        let _ = cr.fill();
        let Some(m) = m.as_ref() else { return };
        let quiet = 2.0;
        let cell = (side / (m.size as f64 + quiet * 2.0)).floor().max(1.0);
        let off = (side - cell * m.size as f64) / 2.0;
        cr.set_source_rgb(0.0, 0.0, 0.0);
        for y in 0..m.size {
            for x in 0..m.size {
                if m.get(x, y) {
                    cr.rectangle(off + x as f64 * cell, off + y as f64 * cell, cell, cell);
                }
            }
        }
        let _ = cr.fill();
    });
    da.upcast()
}

#[cfg(test)]
mod tests {
    use super::natural_cmp;
    use std::cmp::Ordering;

    #[test]
    fn natural() {
        assert_eq!(natural_cmp("file2", "file10"), Ordering::Less);
        assert_eq!(natural_cmp("A", "a"), Ordering::Equal);
        assert_eq!(natural_cmp("b", "a10"), Ordering::Greater);
    }
}
