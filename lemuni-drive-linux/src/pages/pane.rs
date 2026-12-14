//! 浏览窗格（docs/design.md §2–§7）：一个标签页里有一个或两个（分屏）。
//!
//! 顶栏：后退 / 前进 / 上一级、面包屑（最后一段加粗带底色）、当前目录搜索框（胶囊）、视图切换（卡片 / 列表）、
//! 卡片大小滑块（卡片视图时）、分屏按钮。内容：卡片视图（GridView）与列表视图（ColumnView）共用同一个
//! 排序模型与选择，切换视图不丢选择。加载：缓存过的目录先显示上次内容并在顶栏下显示细进度条，没缓存过的显示骨架
//! 与「正在读取…」，超过 10 秒提示「网盘响应较慢」并可取消；失败在内容区显示原因与「重试」；空目录显示插图式空状态。
//! 每个「存储 + 目录」记住自己的视图、排序与卡片大小。复制粘贴见 clip.rs。

use std::cell::{Cell, RefCell};
use std::collections::{HashMap, VecDeque};
use std::path::PathBuf;
use std::rc::{Rc, Weak};
use std::time::Duration;

use gtk::prelude::*;
use gtk::{gdk, gio, glib};
use lemuni_kit::browse::{self, ViewState, CARD_MAX, CARD_MIN};
use lemuni_kit::{fmt, paths, prefs, tr, tr_args, JsonExt};
use serde_json::{json, Value};

use super::cards::{self, CardCtx};
use super::icons;
use crate::state::{self, api};
use crate::ui::{self, Col, MenuItem, Table};

/// 窗格告诉所在标签页的事。
pub enum PaneEvent {
    /// 获得焦点（点了、键盘进来了）
    Focus,
    /// 位置或标题变了
    Navigated,
    /// 点了分屏按钮
    ToggleSplit,
}

/// 列表视图可选的列（name 一直显示）。
pub const OPTIONAL_COLS: [&str; 8] = ["modified", "size", "kind", "location", "region", "storage_class", "created", "hash"];
const DEFAULT_COLS: [&str; 3] = ["modified", "size", "kind"];

thread_local! {
    /// 目录内容缓存（所有窗格共用）：统一路径 → （条目，是否截断）。最多 300 个目录。
    static CACHE: RefCell<HashMap<String, (Vec<Value>, bool)>> = RefCell::new(HashMap::new());
    static CACHE_ORDER: RefCell<VecDeque<String>> = const { RefCell::new(VecDeque::new()) };
    /// 文件选择器在回应之前不能被释放
    static KEEP: RefCell<Vec<glib::Object>> = const { RefCell::new(Vec::new()) };
}

fn cache_get(p: &str) -> Option<(Vec<Value>, bool)> {
    CACHE.with(|c| c.borrow().get(p).cloned())
}

fn cache_put(p: &str, items: Vec<Value>, truncated: bool) {
    CACHE.with(|c| c.borrow_mut().insert(p.to_string(), (items, truncated)));
    CACHE_ORDER.with(|o| {
        let mut o = o.borrow_mut();
        o.retain(|x| x != p);
        o.push_back(p.to_string());
        while o.len() > 300 {
            if let Some(old) = o.pop_front() {
                CACHE.with(|c| c.borrow_mut().remove(&old));
            }
        }
    });
}

/// 某个目录的缓存作废（复制、移动、删除之后）。
pub fn invalidate(p: &str) {
    CACHE.with(|c| c.borrow_mut().remove(p));
}

/// 用户在设置里定的默认视图与卡片大小。
pub fn default_view() -> ViewState {
    ViewState::defaults(&prefs::get_str("default_view", "cards"), browse::clamp_card(prefs::get_i64("default_card", browse::CARD_DEFAULT as i64)))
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

fn hash_text(e: &Value) -> String {
    let Some(h) = e.at("hashes").as_object() else {
        return String::new();
    };
    for k in ["sha256", "sha1", "md5"] {
        if let Some(v) = h.get(k) {
            return format!("{}: {}", k.to_uppercase(), lemuni_kit::json::as_text(v));
        }
    }
    h.iter().next().map(|(k, v)| format!("{}: {}", k.to_uppercase(), lemuni_kit::json::as_text(v))).unwrap_or_default()
}

pub struct Pane {
    pub root: gtk::Box,
    me: RefCell<Weak<Pane>>,
    back_btn: gtk::Button,
    fwd_btn: gtk::Button,
    up_btn: gtk::Button,
    crumbs: gtk::Box,
    crumb_scroll: gtk::ScrolledWindow,
    pub search: gtk::SearchEntry,
    seg_cards: gtk::ToggleButton,
    seg_list: gtk::ToggleButton,
    size_box: gtk::Box,
    size: gtk::Scale,
    split_btn: gtk::ToggleButton,
    progress: gtk::ProgressBar,
    content: gtk::Stack,
    skel_title: gtk::Label,
    skel_host: gtk::Box,
    slow: gtk::Box,
    st_art: gtk::Box,
    st_icon: gtk::Image,
    st_title: gtk::Label,
    st_detail: gtk::Label,
    st_buttons: gtk::Box,
    status: gtk::Label,
    status_right: gtk::Label,
    pub table: Rc<Table>,
    grid: gtk::GridView,
    cards: Rc<CardCtx>,
    path: RefCell<String>,
    back: RefCell<Vec<String>>,
    forward: RefCell<Vec<String>>,
    query: RefCell<String>,
    raw: RefCell<Vec<Value>>,
    truncated: Cell<bool>,
    quota: RefCell<Value>,
    view: RefCell<ViewState>,
    gen: Cell<u64>,
    loading: Cell<bool>,
    ready: Cell<bool>,
    error: RefCell<Option<String>>,
    guard: Cell<bool>,
    flash_gen: Cell<u64>,
    size_gen: Cell<u64>,
    hook: RefCell<Option<Rc<dyn Fn(PaneEvent)>>>,
    /// 所在标签已分屏：顶栏收起卡片大小滑块（仍可 Ctrl+滚轮 / Ctrl+= 调），两个窗格放得下
    split: Cell<bool>,
}

impl Pane {
    pub fn new(path: &str) -> Rc<Pane> {
        let def = default_view();
        let cols = vec![
            Col::icon_text("name", &tr("files.col_name"), 0, icons::file, |e| browse::display_name(&e.s("name"), e.b("is_dir"), prefs::get_bool("show_ext", true))).expand().sort_str(|e| e.s("name")),
            Col::text("modified", &tr("files.col_modified"), 160, |e| if e.at("kind").is_null() && !e.s("mod_time").is_empty() { fmt::date(&e.s("mod_time")) } else { "—".into() })
                .secondary()
                .sort_num(|e| fmt::parse_time(&e.s("mod_time")).unwrap_or(0) as f64),
            Col::text("size", &tr("files.col_size"), 96, |e| if e.b("is_dir") { "—".into() } else { fmt::bytes(e.i("size")) }).secondary().right().sort_num(|e| {
                if e.b("is_dir") {
                    -1.0
                } else {
                    e.f("size")
                }
            }),
            Col::text("kind", &tr("files.col_kind"), 140, kind_text).secondary().tint(status_tint).sort_str(icons::kind),
            Col::text("location", &tr("files.col_location"), 220, |e| paths::parent(&e.s("path"))).secondary().sort_str(|e| e.s("path")),
            Col::text("region", &tr("browse.col_region"), 130, |e| e.at("extra").s("region")).secondary().sort_str(|e| e.at("extra").s("region")),
            Col::text("storage_class", &tr("browse.col_class"), 130, |e| e.at("extra").s("storage_class")).secondary().sort_str(|e| e.at("extra").s("storage_class")),
            Col::text("created", &tr("browse.col_created"), 160, |e| {
                let c = e.at("extra").s("created");
                if c.is_empty() {
                    "—".into()
                } else {
                    fmt::date(&c)
                }
            })
            .secondary()
            .sort_num(|e| fmt::parse_time(&e.at("extra").s("created")).unwrap_or(0) as f64),
            Col::text("hash", &tr("browse.col_hash"), 220, hash_text).secondary().mono(),
        ];
        let table = Table::new(cols);
        table.view.add_css_class("lmd-list");
        table.view.remove_css_class("lmd-table");
        table.set_key(|e| e.s("path"));
        table.set_pin_first(|e| e.b("is_dir"));
        // 记住的列宽
        if let Some(w) = prefs::get("col_widths").and_then(|v| v.as_object().cloned()) {
            for (id, v) in w {
                if let (Some(c), Some(n)) = (table.column(&id), v.as_i64()) {
                    if n >= 48 {
                        c.set_fixed_width(n as i32);
                    }
                }
            }
        }

        let cards = CardCtx::new(def.card);
        cards.show_ext.set(prefs::get_bool("show_ext", true));
        let grid = gtk::GridView::new(Some(table.sel.clone()), Some(cards::factory(cards.clone())));
        grid.add_css_class("lmd-cards");
        grid.set_max_columns(64);
        grid.set_min_columns(1);
        grid.set_enable_rubberband(true);
        let grid_scroll = gtk::ScrolledWindow::builder().child(&grid).vexpand(true).hexpand(true).hscrollbar_policy(gtk::PolicyType::Never).build();

        // ---- 顶栏 ----
        let bar = ui::hbox(4);
        bar.add_css_class("lmd-pane-bar");
        let back_btn = ui::icon_button("go-previous-symbolic", &tr("files.back"), || {});
        let fwd_btn = ui::icon_button("go-next-symbolic", &tr("files.forward"), || {});
        let up_btn = ui::icon_button("go-up-symbolic", &tr("files.up"), || {});
        let nav = ui::hbox(0);
        nav.append(&back_btn);
        nav.append(&fwd_btn);
        nav.append(&up_btn);
        bar.append(&nav);
        let crumbs = ui::hbox(2);
        crumbs.set_valign(gtk::Align::Center);
        let crumb_scroll = gtk::ScrolledWindow::builder().vscrollbar_policy(gtk::PolicyType::Never).hscrollbar_policy(gtk::PolicyType::External).child(&crumbs).hexpand(true).build();
        bar.append(&crumb_scroll);
        let search = gtk::SearchEntry::new();
        search.add_css_class("lmd-pane-search");
        search.set_placeholder_text(Some(&tr("browse.search_ph")));
        search.set_width_chars(10);
        search.set_valign(gtk::Align::Center);
        bar.append(&search);
        let seg = ui::hbox(0);
        seg.add_css_class("lmd-seg");
        seg.set_valign(gtk::Align::Center);
        let seg_cards = gtk::ToggleButton::new();
        seg_cards.set_icon_name("view-grid-symbolic");
        seg_cards.set_tooltip_text(Some(&format!("{} (Ctrl+1)", tr("browse.cards"))));
        let seg_list = gtk::ToggleButton::new();
        seg_list.set_icon_name("view-list-symbolic");
        seg_list.set_tooltip_text(Some(&format!("{} (Ctrl+2)", tr("browse.list"))));
        seg_list.set_group(Some(&seg_cards));
        seg.append(&seg_cards);
        seg.append(&seg_list);
        bar.append(&seg);
        let size_box = ui::hbox(2);
        size_box.add_css_class("lmd-size");
        let small = ui::icon("view-grid-symbolic", 12);
        small.add_css_class("lmd-faint");
        let size = gtk::Scale::with_range(gtk::Orientation::Horizontal, CARD_MIN as f64, CARD_MAX as f64, 4.0);
        size.set_draw_value(false);
        size.set_size_request(72, -1);
        size.set_valign(gtk::Align::Center);
        size.set_tooltip_text(Some(&format!("{} (Ctrl+= / Ctrl+-)", tr("browse.card_size"))));
        let big = ui::icon("view-grid-symbolic", 16);
        big.add_css_class("lmd-faint");
        size_box.append(&small);
        size_box.append(&size);
        size_box.append(&big);
        bar.append(&size_box);
        let split_btn = gtk::ToggleButton::new();
        split_btn.set_icon_name("view-dual-symbolic");
        split_btn.add_css_class("flat");
        split_btn.set_tooltip_text(Some(&format!("{} (Ctrl+\\)", tr("browse.split"))));
        split_btn.set_valign(gtk::Align::Center);
        bar.append(&split_btn);
        let progress = gtk::ProgressBar::new();
        progress.add_css_class("lmd-thin");
        progress.set_pulse_step(0.08);
        progress.set_opacity(0.0);

        // ---- 骨架 ----
        let skel = ui::vbox(0);
        let skel_title = ui::secondary("");
        ui::margins(&skel_title, 16, 20, 0, 20);
        skel.append(&skel_title);
        let slow = ui::hbox(10);
        ui::margins(&slow, 10, 20, 0, 20);
        let slow_l = ui::label(&tr("browse.slow"));
        slow_l.add_css_class("warning");
        slow.append(&slow_l);
        let cancel = gtk::Button::with_label(&tr("common.cancel"));
        cancel.add_css_class("flat");
        slow.append(&cancel);
        slow.set_visible(false);
        skel.append(&slow);
        let skel_host = ui::vbox(0);
        skel.append(&skel_host);
        // 骨架行宽度固定，用 External 让它不撑大窗格的最小宽度（分屏时两个窗格都要放得下）
        let skel_scroll = gtk::ScrolledWindow::builder().child(&skel).vexpand(true).hscrollbar_policy(gtk::PolicyType::External).build();

        // ---- 状态（空、失败、取消） ----
        let st = ui::vbox(10);
        st.set_valign(gtk::Align::Center);
        st.set_halign(gtk::Align::Center);
        let st_art = ui::vbox(0);
        st_art.add_css_class("lmd-state-art");
        st_art.set_halign(gtk::Align::Center);
        let st_icon = ui::icon("folder-open-symbolic", 32);
        st_icon.set_vexpand(true);
        st_icon.set_valign(gtk::Align::Center);
        st_art.append(&st_icon);
        st.append(&st_art);
        let st_title = gtk::Label::new(None);
        st_title.add_css_class("lmd-state-title");
        st.append(&st_title);
        let st_detail = gtk::Label::new(None);
        st_detail.add_css_class("lmd-dim");
        st_detail.set_wrap(true);
        st_detail.set_justify(gtk::Justification::Center);
        st_detail.set_max_width_chars(56);
        st_detail.set_selectable(true);
        st.append(&st_detail);
        let st_buttons = ui::hbox(8);
        st_buttons.set_halign(gtk::Align::Center);
        st_buttons.set_margin_top(4);
        st.append(&st_buttons);

        let content = gtk::Stack::new();
        // 各页大小不互相影响（默认 homogeneous 时最宽的一页会撑大最小宽度）
        content.set_hhomogeneous(false);
        content.set_vhomogeneous(false);
        content.set_vexpand(true);
        content.set_hexpand(true);
        content.add_named(&grid_scroll, Some("cards"));
        content.add_named(&table.scroll, Some("list"));
        content.add_named(&skel_scroll, Some("loading"));
        content.add_named(&st, Some("state"));

        let status_bar = ui::hbox(10);
        status_bar.add_css_class("lmd-status");
        let status = ui::label("");
        status.add_css_class("lmd-num");
        ui::ellipsize(&status);
        status.set_hexpand(true);
        let status_right = ui::label("");
        status_right.add_css_class("lmd-num");
        ui::ellipsize(&status_right);
        status_bar.append(&status);
        status_bar.append(&status_right);

        let root = ui::vbox(0);
        root.add_css_class("lmd-pane");
        root.append(&bar);
        root.append(&progress);
        root.append(&content);
        root.append(&status_bar);
        root.set_hexpand(true);
        root.set_vexpand(true);
        root.set_size_request(280, -1);

        let p = Rc::new(Pane {
            root,
            me: RefCell::new(Weak::new()),
            back_btn,
            fwd_btn,
            up_btn,
            crumbs,
            crumb_scroll,
            search,
            seg_cards,
            seg_list,
            size_box,
            size,
            split_btn,
            progress,
            content,
            skel_title,
            skel_host,
            slow,
            st_art,
            st_icon,
            st_title,
            st_detail,
            st_buttons,
            status,
            status_right,
            table,
            grid,
            cards,
            path: RefCell::new(String::new()),
            back: RefCell::new(Vec::new()),
            forward: RefCell::new(Vec::new()),
            query: RefCell::new(String::new()),
            raw: RefCell::new(Vec::new()),
            truncated: Cell::new(false),
            quota: RefCell::new(Value::Null),
            view: RefCell::new(def),
            gen: Cell::new(0),
            loading: Cell::new(false),
            ready: Cell::new(false),
            error: RefCell::new(None),
            guard: Cell::new(false),
            flash_gen: Cell::new(0),
            size_gen: Cell::new(0),
            hook: RefCell::new(None),
            split: Cell::new(false),
        });
        *p.me.borrow_mut() = Rc::downgrade(&p);
        p.wire(&cancel, &grid_scroll);
        p.navigate_to(path, false);
        p
    }

    fn weak(&self) -> Weak<Pane> {
        self.me.borrow().clone()
    }

    pub fn set_hook(&self, f: impl Fn(PaneEvent) + 'static) {
        *self.hook.borrow_mut() = Some(Rc::new(f));
    }

    fn emit(&self, e: PaneEvent) {
        let f = self.hook.borrow().clone();
        if let Some(f) = f {
            f(e);
        }
    }

    fn wire(self: &Rc<Self>, cancel: &gtk::Button, grid_scroll: &gtk::ScrolledWindow) {
        let w = self.weak();
        self.back_btn.connect_clicked(move |_| {
            if let Some(p) = w.upgrade() {
                p.go_back();
            }
        });
        let w = self.weak();
        self.fwd_btn.connect_clicked(move |_| {
            if let Some(p) = w.upgrade() {
                p.go_forward();
            }
        });
        let w = self.weak();
        self.up_btn.connect_clicked(move |_| {
            if let Some(p) = w.upgrade() {
                p.go_up();
            }
        });
        let w = self.weak();
        cancel.connect_clicked(move |_| {
            if let Some(p) = w.upgrade() {
                p.cancel_load();
            }
        });
        let w = self.weak();
        self.search.connect_search_changed(move |s| {
            if let Some(p) = w.upgrade() {
                p.set_query(s.text().trim().to_string());
            }
        });
        let w = self.weak();
        self.seg_cards.connect_toggled(move |b| {
            let Some(p) = w.upgrade() else { return };
            if !p.guard.get() {
                p.set_view(if b.is_active() { "cards" } else { "list" });
            }
        });
        let w = self.weak();
        self.size.connect_value_changed(move |s| {
            let Some(p) = w.upgrade() else { return };
            if !p.guard.get() {
                p.set_card_size(s.value() as i32);
            }
        });
        let w = self.weak();
        self.split_btn.connect_toggled(move |_| {
            let Some(p) = w.upgrade() else { return };
            if !p.guard.get() {
                p.emit(PaneEvent::ToggleSplit);
            }
        });
        // 打开、右键、删除、选择
        let w = self.weak();
        *self.table.on_activate.borrow_mut() = Some(Rc::new(move |e| {
            if let Some(p) = w.upgrade() {
                p.open(&e);
            }
        }));
        let w = self.weak();
        *self.table.on_menu.borrow_mut() = Some(Rc::new(move |sel| w.upgrade().map(|p| p.context_menu(sel)).unwrap_or_default()));
        let w = self.weak();
        *self.table.on_delete.borrow_mut() = Some(Rc::new(move |sel| {
            if let Some(p) = w.upgrade() {
                p.delete(sel, ui::modifiers().contains(gdk::ModifierType::SHIFT_MASK));
            }
        }));
        let w = self.weak();
        *self.table.on_select.borrow_mut() = Some(Rc::new(move || {
            if let Some(p) = w.upgrade() {
                p.update_status();
            }
        }));
        let w = self.weak();
        *self.table.on_drag.borrow_mut() = Some(Rc::new(move |pos| w.upgrade().and_then(|p| p.drag_content(pos))));
        let w = self.weak();
        self.grid.connect_activate(move |g, pos| {
            let Some(p) = w.upgrade() else { return };
            if let Some(o) = g.model().and_then(|m| m.item(pos)) {
                p.open(&ui::value_of(&o));
            }
        });
        let w = self.weak();
        *self.cards.menu.borrow_mut() = Some(Rc::new(move |pos, widget, x, y| {
            let Some(p) = w.upgrade() else { return };
            if pos != gtk::INVALID_LIST_POSITION && !p.table.sel.is_selected(pos) {
                p.table.sel.select_item(pos, true);
            }
            let items = p.context_menu(p.selection());
            ui::popup_menu(widget, x, y, items);
        }));
        let w = self.weak();
        *self.cards.download.borrow_mut() = Some(Rc::new(move |e| {
            if let Some(p) = w.upgrade() {
                p.download(vec![e]);
            }
        }));
        // 卡片视图空白处右键
        let g = gtk::GestureClick::new();
        g.set_button(gdk::BUTTON_SECONDARY);
        let w = self.weak();
        g.connect_pressed(move |_, _, x, y| {
            let Some(p) = w.upgrade() else { return };
            p.table.sel.unselect_all();
            let items = p.context_menu(Vec::new());
            ui::popup_menu(&p.grid, x, y, items);
        });
        self.grid.add_controller(g);
        // 卡片拖动：在卡片上按下开始拖（GridView 的框选在空白处）
        let ds = gtk::DragSource::new();
        ds.set_actions(gdk::DragAction::COPY | gdk::DragAction::MOVE);
        let w = self.weak();
        ds.connect_prepare(move |_, x, y| {
            let p = w.upgrade()?;
            let picked = p.grid.pick(x, y, gtk::PickFlags::DEFAULT)?;
            // 只在卡片上起拖；找到卡片所在的位置
            let mut cur = Some(picked);
            while let Some(wd) = cur.clone() {
                if wd.has_css_class("lmd-card") {
                    break;
                }
                cur = wd.parent();
            }
            cur?;
            let sel = p.selection();
            if sel.is_empty() {
                return None;
            }
            Some(paths_provider(&sel, false))
        });
        self.grid.add_controller(ds);
        // 拖进来：本机文件 = 上传；另一个窗格的条目 = 复制（按住 Alt = 移动）
        let drop = gtk::DropTarget::new(glib::Type::INVALID, gdk::DragAction::COPY | gdk::DragAction::MOVE);
        drop.set_types(&[gdk::FileList::static_type(), glib::Type::STRING]);
        let w = self.weak();
        drop.connect_drop(move |_, value, _, _| {
            let Some(p) = w.upgrade() else { return false };
            if let Ok(list) = value.get::<gdk::FileList>() {
                let files: Vec<PathBuf> = list.files().iter().filter_map(|f| f.path()).collect();
                if files.is_empty() {
                    return false;
                }
                p.upload_local(files);
                return true;
            }
            if let Ok(text) = value.get::<String>() {
                if let Some(body) = text.strip_prefix(DRAG_PREFIX) {
                    if let Some((_, srcs)) = browse::decode_paths(body) {
                        let mv = ui::modifiers().contains(gdk::ModifierType::ALT_MASK);
                        p.paste_paths(srcs, mv);
                        return true;
                    }
                }
                let files = browse::parse_file_list(&text);
                if !files.is_empty() {
                    p.upload_local(files);
                    return true;
                }
            }
            false
        });
        self.content.add_controller(drop);
        // Ctrl + 滚轮调卡片大小
        let sc = gtk::EventControllerScroll::new(gtk::EventControllerScrollFlags::VERTICAL);
        sc.set_propagation_phase(gtk::PropagationPhase::Capture);
        let w = self.weak();
        sc.connect_scroll(move |c, _, dy| {
            let Some(p) = w.upgrade() else {
                return glib::Propagation::Proceed;
            };
            if c.current_event_state().contains(gdk::ModifierType::CONTROL_MASK) {
                let cur = p.view.borrow().card;
                p.set_card_size(cur - (dy * 12.0) as i32);
                return glib::Propagation::Stop;
            }
            glib::Propagation::Proceed
        });
        grid_scroll.add_controller(sc);
        // 焦点：点击窗格任意处或键盘进入
        let g = gtk::GestureClick::new();
        g.set_button(0);
        g.set_propagation_phase(gtk::PropagationPhase::Capture);
        let w = self.weak();
        g.connect_pressed(move |_, _, _, _| {
            if let Some(p) = w.upgrade() {
                p.emit(PaneEvent::Focus);
            }
        });
        self.root.add_controller(g);
        let fc = gtk::EventControllerFocus::new();
        let w = self.weak();
        fc.connect_enter(move |_| {
            if let Some(p) = w.upgrade() {
                p.emit(PaneEvent::Focus);
            }
        });
        self.root.add_controller(fc);
        // 窗格里的快捷键（冒泡阶段：输入框自己处理了的复制粘贴不会到这里）
        let k = gtk::EventControllerKey::new();
        let w = self.weak();
        k.connect_key_pressed(move |_, key, _, m| {
            let Some(p) = w.upgrade() else {
                return glib::Propagation::Proceed;
            };
            let ctrl = m.contains(gdk::ModifierType::CONTROL_MASK);
            let shift = m.contains(gdk::ModifierType::SHIFT_MASK);
            let alt = m.contains(gdk::ModifierType::ALT_MASK);
            match key {
                gdk::Key::c | gdk::Key::C if ctrl && !alt && !shift => p.copy_selection(false),
                gdk::Key::x | gdk::Key::X if ctrl && !alt && !shift => p.copy_selection(true),
                gdk::Key::v | gdk::Key::V if ctrl && !alt && !shift => crate::clip::paste(&p),
                gdk::Key::Delete | gdk::Key::KP_Delete if !ctrl && !alt => p.delete_selection(shift),
                gdk::Key::BackSpace if !ctrl && !alt => p.go_up(),
                gdk::Key::Return | gdk::Key::KP_Enter if !ctrl => {
                    let sel = p.selection();
                    if sel.len() == 1 {
                        p.open(&sel[0]);
                    } else {
                        return glib::Propagation::Proceed;
                    }
                }
                _ => return glib::Propagation::Proceed,
            }
            glib::Propagation::Stop
        });
        self.root.add_controller(k);
        // 表头排序变了：记到这个目录
        if let Some(sorter) = self.table.view.sorter() {
            let w = self.weak();
            sorter.connect_changed(move |_, _| {
                let Some(p) = w.upgrade() else { return };
                if p.guard.get() {
                    return;
                }
                let (col, desc) = p.table.sort_state().map(|(c, d)| (c.to_string(), d)).unwrap_or_default();
                {
                    let mut v = p.view.borrow_mut();
                    v.sort = col;
                    v.desc = desc;
                }
                p.save_view();
            });
        }
        // 记住列宽
        for id in self.table.column_ids() {
            if let Some(c) = self.table.column(id) {
                c.connect_fixed_width_notify(move |c| {
                    let wd = c.fixed_width();
                    if wd < 48 || state::selftest() {
                        return;
                    }
                    let mut m = prefs::get("col_widths").and_then(|v| v.as_object().cloned()).unwrap_or_default();
                    m.insert(id.to_string(), json!(wd));
                    prefs::set("col_widths", serde_json::Value::Object(m));
                });
                // 右键表头：选择显示哪些列
                c.set_header_menu(Some(&columns_menu()));
            }
        }
        self.root.insert_action_group("pane", Some(&self.column_actions()));
        // 目录变化：刷新
        let w = self.weak();
        state::on_event(move |t, d| {
            let Some(p) = w.upgrade() else { return false };
            if t == "fs.changed" && p.query.borrow().is_empty() && crate::window::affects(&p.path(), d) {
                invalidate(&p.path());
                p.refresh_quietly();
            }
            if t == "storage.status" && p.path().matches('/').count() <= 1 {
                p.refresh_quietly();
            }
            true
        });
        // 在根目录（还没有存储）时添加了存储：转到它
        let w = self.weak();
        state::on_changed(move || {
            let Some(p) = w.upgrade() else { return false };
            if p.path() == "/" && !p.loading.get() && !state::root_names().is_empty() {
                p.load();
            }
            true
        });
        let w = self.weak();
        crate::theme::on_change(move || {
            let Some(p) = w.upgrade() else { return false };
            // 文件夹图形用强调色画：换一个工厂让可见卡片重画；隐藏文件、扩展名偏好也可能变了
            p.cards.show_ext.set(prefs::get_bool("show_ext", true));
            p.grid.set_factory(Some(&cards::factory(p.cards.clone())));
            if !p.loading.get() && matches!(p.content.visible_child_name().as_deref(), Some("cards") | Some("list") | Some("state")) && p.path() != "/" && p.error.borrow().is_none() {
                p.show_entries();
            }
            true
        });
    }

    /// 「显示的列」的开关动作（pane.col-<id>）。
    fn column_actions(self: &Rc<Self>) -> gio::SimpleActionGroup {
        let g = gio::SimpleActionGroup::new();
        let cols = visible_cols();
        for id in OPTIONAL_COLS {
            let a = gio::SimpleAction::new_stateful(&format!("col-{id}"), None, &cols.contains(&id.to_string()).to_variant());
            a.connect_activate(move |a, _| {
                let on = !a.state().and_then(|s| s.get::<bool>()).unwrap_or(false);
                a.set_state(&on.to_variant());
                let mut cols = visible_cols();
                cols.retain(|c| c != id);
                if on {
                    cols.push(id.to_string());
                }
                prefs::set("list_columns", json!(cols));
                COLS_CHANGED.with(|l| {
                    let list: Vec<Weak<Pane>> = l.borrow().clone();
                    for p in list.iter().filter_map(|w| w.upgrade()) {
                        p.apply_columns();
                    }
                });
            });
            g.add_action(&a);
        }
        COLS_CHANGED.with(|l| {
            let mut l = l.borrow_mut();
            l.retain(|w| w.strong_count() > 0);
            l.push(self.weak());
        });
        g
    }

    // ---------- 状态读取 ----------

    pub fn path(&self) -> String {
        self.path.borrow().clone()
    }

    pub fn query(&self) -> String {
        self.query.borrow().clone()
    }

    pub fn ready(&self) -> bool {
        self.ready.get()
    }

    pub fn error_text(&self) -> Option<String> {
        self.error.borrow().clone()
    }

    pub fn view_mode(&self) -> String {
        self.view.borrow().view.clone()
    }

    pub fn card_size(&self) -> i32 {
        self.view.borrow().card
    }

    /// 标签标题（§4）。
    pub fn title(&self) -> String {
        let q = self.query.borrow();
        if !q.is_empty() {
            return tr_args("files.search_title", &[("q", q.clone())]);
        }
        let t = browse::tab_title(&self.path());
        if t.is_empty() {
            "LemuniDrive".into()
        } else {
            t
        }
    }

    pub fn set_focused(&self, on: bool) {
        if on {
            self.root.add_css_class("lmd-focused");
        } else {
            self.root.remove_css_class("lmd-focused");
        }
    }

    pub fn set_split_active(&self, on: bool) {
        self.guard.set(true);
        self.split.set(on);
        self.size_box.set_visible(self.view.borrow().view == "cards" && !on);
        // 分屏时搜索框收窄，两个窗格的顶栏都放得下
        self.search.set_width_chars(if on { 5 } else { 10 });
        self.split_btn.set_active(on);
        self.split_btn.set_tooltip_text(Some(&format!("{} (Ctrl+\\)", if on { tr("browse.unsplit") } else { tr("browse.split") })));
        self.guard.set(false);
    }

    pub fn focus_content(&self) {
        if self.view_mode() == "cards" {
            self.grid.grab_focus();
        } else {
            self.table.view.grab_focus();
        }
    }

    pub fn focus_search(&self) {
        self.search.grab_focus();
    }

    fn is_buckets(&self) -> bool {
        let c = paths::components(&self.path());
        c.len() == 1 && self.query.borrow().is_empty() && state::is_account_storage(&c[0])
    }

    pub fn selection(&self) -> Vec<Value> {
        self.table.selected()
    }

    // ---------- 视图 ----------

    /// 把当前目录的视图设置用到界面上（不保存）。
    fn apply_view(&self) {
        let st = self.view.borrow().clone();
        self.guard.set(true);
        self.seg_cards.set_active(st.view == "cards");
        self.seg_list.set_active(st.view == "list");
        self.size.set_value(st.card as f64);
        self.size_box.set_visible(st.view == "cards" && !self.split.get());
        if self.cards.size.get() != st.card {
            self.cards.size.set(st.card);
            self.grid.set_factory(Some(&cards::factory(self.cards.clone())));
        }
        let cur = self.table.sort_state().map(|(c, d)| (c.to_string(), d));
        let want = if st.sort.is_empty() { None } else { Some((st.sort.clone(), st.desc)) };
        if cur != want {
            match &want {
                Some((c, d)) => self.table.sort_by(c, !d),
                None => self.table.view.sort_by_column(None, gtk::SortType::Ascending),
            }
        }
        self.guard.set(false);
        if matches!(self.content.visible_child_name().as_deref(), Some("cards") | Some("list")) {
            self.content.set_visible_child_name(&st.view);
        }
    }

    fn save_view(&self) {
        let p = self.path();
        if p == "/" || !self.query.borrow().is_empty() {
            return;
        }
        let t = prefs::get("dir_views").unwrap_or(Value::Null);
        prefs::set("dir_views", browse::remember_view(&t, &p, &self.view.borrow(), 400));
    }

    pub fn set_view(&self, v: &str) {
        if self.view.borrow().view == v {
            self.apply_view();
            return;
        }
        self.view.borrow_mut().view = v.into();
        self.apply_view();
        self.save_view();
        if self.content.visible_child_name().as_deref() == Some("loading") {
            self.show_skeleton();
        }
        self.focus_content();
    }

    pub fn set_card_size(&self, v: i32) {
        let v = v.clamp(CARD_MIN, CARD_MAX);
        if self.view.borrow().card == v {
            return;
        }
        self.view.borrow_mut().card = v;
        self.guard.set(true);
        self.size.set_value(v as f64);
        self.guard.set(false);
        // 拖滑块时合并成一次重建与一次保存
        let g = self.size_gen.get() + 1;
        self.size_gen.set(g);
        let w = self.weak();
        glib::timeout_add_local_once(Duration::from_millis(40), move || {
            let Some(p) = w.upgrade() else { return };
            if p.size_gen.get() != g {
                return;
            }
            p.cards.size.set(p.view.borrow().card);
            p.grid.set_factory(Some(&cards::factory(p.cards.clone())));
            p.save_view();
        });
    }

    pub fn zoom(&self, delta: i32) {
        if self.view_mode() != "cards" {
            self.set_view("cards");
        }
        if delta == 0 {
            self.set_card_size(default_view().card);
        } else {
            let c = self.view.borrow().card;
            self.set_card_size(c + delta);
        }
    }

    /// 列表视图要显示的列：用户选的 + 场景需要的（搜索结果显示位置；桶列表显示地域、存储类别、创建时间）。
    fn apply_columns(&self) {
        let mut cols = visible_cols();
        if !self.query.borrow().is_empty() {
            cols.push("location".into());
        }
        if self.is_buckets() {
            cols.retain(|c| c != "size" && c != "kind" && c != "modified");
            for c in ["region", "storage_class", "created"] {
                cols.push(c.into());
            }
        }
        for id in OPTIONAL_COLS {
            self.table.set_column_visible(id, cols.iter().any(|c| c == id));
        }
    }

    // ---------- 导航与加载 ----------

    pub fn navigate_to(self: &Rc<Self>, p: &str, record: bool) {
        let np = if p.is_empty() { "/".to_string() } else { p.to_string() };
        let cur = self.path();
        if record && np != cur && !cur.is_empty() {
            self.back.borrow_mut().push(cur);
            self.forward.borrow_mut().clear();
        }
        *self.path.borrow_mut() = np.clone();
        self.query.borrow_mut().clear();
        if !self.search.text().is_empty() {
            self.guard.set(true);
            self.search.set_text("");
            self.guard.set(false);
        }
        let t = prefs::get("dir_views").unwrap_or(Value::Null);
        *self.view.borrow_mut() = browse::view_for(&t, &np, &default_view());
        self.table.sel.unselect_all();
        self.apply_view();
        if np != "/" && !state::selftest() {
            state::set_last_dir(&np);
        }
        self.update_nav();
        self.rebuild_crumbs();
        self.load();
        self.emit(PaneEvent::Navigated);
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
        if paths::components(&p).len() > 1 {
            self.navigate_to(&paths::parent(&p), true);
        }
    }

    fn update_nav(&self) {
        self.back_btn.set_sensitive(!self.back.borrow().is_empty());
        self.fwd_btn.set_sensitive(!self.forward.borrow().is_empty());
        self.up_btn.set_sensitive(paths::components(&self.path()).len() > 1);
    }

    fn set_query(self: &Rc<Self>, q: String) {
        if self.guard.get() || *self.query.borrow() == q {
            return;
        }
        *self.query.borrow_mut() = q;
        self.load();
        self.emit(PaneEvent::Navigated);
    }

    pub fn reload(self: &Rc<Self>) {
        invalidate(&self.path());
        self.load();
    }

    /// 读目录（或搜索）。缓存过的先显示，后台刷新后替换。
    fn load(self: &Rc<Self>) {
        let g = self.gen.get() + 1;
        self.gen.set(g);
        self.ready.set(false);
        *self.error.borrow_mut() = None;
        let p = self.path();
        let q = self.query();
        self.apply_columns();
        if p == "/" {
            self.loading.set(false);
            self.stop_progress();
            self.show_root();
            return;
        }
        // 远程服务器下的目录：预先取服务器根目录（右键菜单按远程存储的驱动决定访问链接 / 分享入口）
        crate::publink::prefetch_remote(&p);
        let cached = if q.is_empty() { cache_get(&p) } else { None };
        let had_cache = cached.is_some();
        if let Some((items, trunc)) = cached {
            *self.raw.borrow_mut() = items;
            self.truncated.set(trunc);
            self.show_entries();
        } else {
            self.raw.borrow_mut().clear();
            self.table.set_rows(Vec::new());
            self.show_skeleton();
        }
        self.loading.set(true);
        self.start_progress(g);
        // 超过 10 秒：提示网盘响应较慢，可取消
        let w = self.weak();
        glib::timeout_add_local_once(Duration::from_secs(10), move || {
            let Some(me) = w.upgrade() else { return };
            if me.gen.get() == g && me.loading.get() {
                me.slow.set_visible(true);
                if me.content.visible_child_name().as_deref() != Some("loading") {
                    me.status.set_text(&tr("browse.slow"));
                }
            }
        });
        let me = self.clone();
        ui::spawn(async move {
            let res: Result<(Vec<Value>, bool), lemuni_kit::http::Error> = async {
                let mut all = Vec::new();
                if q.is_empty() {
                    let mut cursor: Option<String> = None;
                    loop {
                        let r = api::get_t("/fs/list", vec![("path", Some(p.clone())), ("cursor", cursor.clone()), ("limit", Some("1000".into()))], 120).await?;
                        all.extend(r.items());
                        let next = r.s("next_cursor");
                        if next.is_empty() || all.len() >= 5000 {
                            return Ok((all, !next.is_empty()));
                        }
                        if me.gen.get() != g {
                            return Ok((all, true));
                        }
                        cursor = Some(next);
                    }
                } else {
                    let pat = if q.contains('*') || q.contains('?') { q.clone() } else { format!("*{q}*") };
                    let r = api::get_t("/fs/find", vec![("path", Some(p.clone())), ("name", Some(pat)), ("limit", Some("1000".into()))], 120).await?;
                    Ok((r.items(), !r.s("next_cursor").is_empty()))
                }
            }
            .await;
            if me.gen.get() != g {
                return;
            }
            me.loading.set(false);
            me.slow.set_visible(false);
            me.stop_progress();
            match res {
                Ok((items, trunc)) => {
                    if q.is_empty() {
                        cache_put(&p, items.clone(), trunc);
                    }
                    *me.raw.borrow_mut() = items;
                    me.truncated.set(trunc);
                    me.show_entries();
                    me.ready.set(true);
                    if q.is_empty() && !paths::components(&p).is_empty() {
                        *me.quota.borrow_mut() = state::quota_of(&browse::storage_of(&p)).unwrap_or(Value::Null);
                        me.update_status();
                    }
                }
                Err(e) => {
                    let _ = had_cache;
                    let t = e.text();
                    *me.error.borrow_mut() = Some(t.clone());
                    me.status.set_text("");
                    me.status_right.set_text("");
                    let w = me.weak();
                    me.show_state(
                        "dialog-warning-symbolic",
                        "danger",
                        &tr_args("browse.load_failed", &[("dir", me.dir_name())]),
                        &t,
                        vec![(
                            tr("common.retry"),
                            true,
                            Rc::new(move || {
                                if let Some(p) = w.upgrade() {
                                    p.reload();
                                }
                            }),
                        )],
                    );
                    me.ready.set(true);
                }
            }
        });
    }

    fn dir_name(&self) -> String {
        let p = self.path();
        if p == "/" {
            "/".into()
        } else {
            paths::base(&p)
        }
    }

    /// 后台安静刷新（目录变化事件、操作之后）：不显示骨架。
    pub fn refresh_quietly(self: &Rc<Self>) {
        if self.loading.get() || !self.query.borrow().is_empty() || self.path() == "/" {
            return;
        }
        let p = self.path();
        let g = self.gen.get();
        let me = self.clone();
        ui::spawn(async move {
            let Ok(r) = api::get_t("/fs/list", vec![("path", Some(p.clone())), ("limit", Some("1000".into()))], 60).await else {
                return;
            };
            if p == me.path() && me.gen.get() == g && me.query.borrow().is_empty() && r.s("next_cursor").is_empty() {
                let items = r.items();
                cache_put(&p, items.clone(), false);
                *me.raw.borrow_mut() = items;
                me.truncated.set(false);
                me.show_entries();
            }
        });
    }

    fn cancel_load(self: &Rc<Self>) {
        self.gen.set(self.gen.get() + 1);
        self.loading.set(false);
        self.slow.set_visible(false);
        self.stop_progress();
        let w = self.weak();
        self.show_state(
            "process-stop-symbolic",
            "",
            &tr("browse.cancelled"),
            &self.path(),
            vec![(
                tr("common.retry"),
                true,
                Rc::new(move || {
                    if let Some(p) = w.upgrade() {
                        p.reload();
                    }
                }),
            )],
        );
        self.ready.set(true);
    }

    fn start_progress(&self, g: u64) {
        self.progress.set_opacity(1.0);
        let w = self.weak();
        glib::timeout_add_local(Duration::from_millis(120), move || {
            let Some(p) = w.upgrade() else {
                return glib::ControlFlow::Break;
            };
            if p.gen.get() != g || !p.loading.get() {
                return glib::ControlFlow::Break;
            }
            p.progress.pulse();
            glib::ControlFlow::Continue
        });
    }

    fn stop_progress(&self) {
        self.progress.set_opacity(0.0);
    }

    /// 根目录：没有「全部文件」，有存储时转到第一个存储上次打开的目录，没有时提示添加。
    fn show_root(self: &Rc<Self>) {
        let names = state::root_names();
        if let Some(first) = names.first() {
            let target = state::last_dir(first);
            let me = self.clone();
            glib::idle_add_local_once(move || {
                if me.path() == "/" {
                    *me.path.borrow_mut() = target.clone();
                    let t = prefs::get("dir_views").unwrap_or(Value::Null);
                    *me.view.borrow_mut() = browse::view_for(&t, &target, &default_view());
                    me.apply_view();
                    me.update_nav();
                    me.rebuild_crumbs();
                    me.load();
                    me.emit(PaneEvent::Navigated);
                }
            });
            return;
        }
        self.show_state(
            "drive-harddisk-symbolic",
            "",
            &tr("files.no_storages"),
            &tr("files.no_storages_detail"),
            vec![(tr("storages.add"), true, Rc::new(crate::pages::storages::add_storage_dialog))],
        );
        self.rebuild_crumbs();
        self.update_status();
        self.ready.set(true);
    }

    fn show_skeleton(&self) {
        while let Some(c) = self.skel_host.first_child() {
            self.skel_host.remove(&c);
        }
        if self.view_mode() == "cards" {
            self.skel_host.append(&cards::skeleton_cards(self.card_size(), 12));
        } else {
            self.skel_host.append(&cards::skeleton_rows(10));
        }
        let what = if self.query.borrow().is_empty() { tr_args("browse.loading", &[("dir", self.dir_name())]) } else { tr("browse.searching") };
        self.skel_title.set_text(&what);
        self.slow.set_visible(false);
        self.content.set_visible_child_name("loading");
        self.status.set_text(&what);
        self.status_right.set_text("");
    }

    /// 空、失败、取消：插图 + 标题 + 说明 + 按钮（第一个为主按钮）。
    #[allow(clippy::type_complexity)]
    fn show_state(&self, icon: &str, tone: &str, title: &str, detail: &str, buttons: Vec<(String, bool, Rc<dyn Fn()>)>) {
        self.st_icon.set_icon_name(Some(icon));
        for c in ["warn", "danger"] {
            self.st_art.remove_css_class(c);
        }
        if !tone.is_empty() {
            self.st_art.add_css_class(tone);
        }
        self.st_title.set_text(title);
        self.st_detail.set_text(detail);
        self.st_detail.set_visible(!detail.is_empty());
        while let Some(c) = self.st_buttons.first_child() {
            self.st_buttons.remove(&c);
        }
        for (label, primary, f) in buttons {
            let b = gtk::Button::with_label(&label);
            if primary {
                b.add_css_class("suggested-action");
            }
            b.add_css_class("pill");
            b.connect_clicked(move |_| f());
            self.st_buttons.append(&b);
        }
        self.content.set_visible_child_name("state");
    }

    fn show_entries(self: &Rc<Self>) {
        let q = self.query();
        let show_hidden = prefs::get_bool("show_hidden", false);
        let entries = browse::filter_hidden(self.raw.borrow().clone(), show_hidden);
        self.cards.buckets.set(self.is_buckets());
        self.cards.show_ext.set(prefs::get_bool("show_ext", true));
        self.apply_columns();
        self.table.set_rows(entries.clone());
        if entries.is_empty() {
            if !q.is_empty() {
                self.show_state("system-search-symbolic", "", &tr("files.no_results"), &q, Vec::new());
            } else {
                let w = self.weak();
                self.show_state(
                    "folder-open-symbolic",
                    "",
                    &tr("files.empty_folder"),
                    &tr("browse.empty_detail"),
                    vec![(
                        tr("files.upload_files"),
                        false,
                        Rc::new(move || {
                            if let Some(p) = w.upgrade() {
                                p.choose_upload(false);
                            }
                        }),
                    )],
                );
            }
        } else {
            self.content.set_visible_child_name(&self.view_mode());
        }
        self.update_status();
    }

    fn rebuild_crumbs(&self) {
        while let Some(c) = self.crumbs.first_child() {
            self.crumbs.remove(&c);
        }
        let comps = paths::components(&self.path());
        let n = comps.len();
        let mut p = String::new();
        for (i, c) in comps.iter().enumerate() {
            p = format!("{p}/{c}");
            if i > 0 {
                let sep = gtk::Label::new(Some("\u{203A}"));
                sep.add_css_class("lmd-crumb-sep");
                self.crumbs.append(&sep);
            }
            let b = gtk::Button::new();
            b.add_css_class("flat");
            b.add_css_class("lmd-crumb");
            if i + 1 == n {
                b.add_css_class("lmd-last");
            }
            let h = ui::hbox(6);
            if i == 0 {
                let icon = state::root_entry(c).map(|e| icons::file(&e)).unwrap_or_else(|| "drive-harddisk-symbolic".into());
                h.append(&ui::icon(&icon, 14));
            }
            let l = gtk::Label::new(Some(c));
            l.set_ellipsize(gtk::pango::EllipsizeMode::Middle);
            l.set_max_width_chars(if i + 1 == n { 32 } else { 16 });
            h.append(&l);
            b.set_child(Some(&h));
            b.set_tooltip_text(Some(&p));
            let target = p.clone();
            let w = self.weak();
            b.connect_clicked(move |_| {
                if let Some(pn) = w.upgrade() {
                    if pn.path() != target || !pn.query.borrow().is_empty() {
                        pn.navigate_to(&target, true);
                    }
                }
            });
            self.crumbs.append(&b);
        }
        // 面包屑太长时滚到最右（当前目录）
        let sc = self.crumb_scroll.clone();
        glib::idle_add_local_once(move || {
            let adj = sc.hadjustment();
            adj.set_value(adj.upper());
        });
    }

    pub fn update_status(&self) {
        let n = self.table.store.n_items() as usize;
        let s = self.table.sel.selection().size() as usize;
        let mut t = if s > 0 { tr_args("files.count_selected", &[("n", n.to_string()), ("s", s.to_string())]) } else { tr_args("files.count", &[("n", n.to_string())]) };
        if self.truncated.get() {
            t.push_str(" · ");
            t.push_str(&tr("files.truncated"));
        }
        if self.path() == "/" {
            t.clear();
        }
        self.status.set_text(&t);
        let q = self.quota.borrow();
        if q.i("total") > 0 {
            self.status_right.set_text(&tr_args("files.quota", &[("used", fmt::bytes(q.i("used"))), ("total", fmt::bytes(q.i("total")))]));
        } else if self.is_buckets() {
            self.status_right.set_text(&tr_args("browse.buckets", &[("n", n.to_string())]));
        } else {
            self.status_right.set_text("");
        }
    }

    /// 状态栏里的短提示（几秒后恢复）。
    pub fn flash(&self, text: &str) {
        self.status.set_text(text);
        let g = self.flash_gen.get() + 1;
        self.flash_gen.set(g);
        let w = self.weak();
        glib::timeout_add_local_once(Duration::from_secs(4), move || {
            if let Some(p) = w.upgrade() {
                if p.flash_gen.get() == g {
                    p.update_status();
                }
            }
        });
    }

    // ---------- 打开与操作 ----------

    pub fn open(self: &Rc<Self>, e: &Value) {
        if e.b("is_dir") {
            if matches!(e.s("status").as_str(), "auth_expired" | "needs_login") {
                if e.s("kind") == "storage" {
                    crate::pages::storages::relogin_by_name(e.s("name"));
                } else {
                    crate::app::show_page("remotes", None);
                }
                return;
            }
            self.navigate_to(&e.s("path"), true);
        } else if lemuni_kit::play::is_media(&e.s("name")) {
            self.play(e);
        } else {
            crate::preview::open(e.clone());
        }
    }

    /// 在线播放（spec §15.6）：音视频不先下载，打开播放窗口；不能在线播放时窗口里的「下载」走本窗格的下载流程。
    pub fn play(self: &Rc<Self>, e: &Value) {
        let w = self.weak();
        crate::player::open(
            e.clone(),
            Some(Rc::new(move |e| {
                if let Some(p) = w.upgrade() {
                    p.download(vec![e]);
                }
            })),
        );
    }

    fn can_write_here(&self) -> bool {
        self.path() != "/" && self.query.borrow().is_empty()
    }

    pub fn new_folder(self: &Rc<Self>) {
        if !self.can_write_here() {
            return;
        }
        let me = self.clone();
        ui::spawn(async move {
            let Some(name) = ui::prompt(&tr("files.new_folder"), "", &tr("files.untitled_folder"), &tr("common.create"), false).await else {
                return;
            };
            let name = name.trim().to_string();
            if name.is_empty() {
                return;
            }
            let p = paths::join(&me.path(), &name);
            let m2 = me.clone();
            super::run_op(async move { api::post("/fs/mkdir", json!({"path": p})).await.map(|_| ()) }, move || m2.reload_quiet_now());
        });
    }

    fn reload_quiet_now(self: &Rc<Self>) {
        invalidate(&self.path());
        self.refresh_quietly();
    }

    pub fn rename_selection(self: &Rc<Self>) {
        let sel = self.selection();
        let Some(e) = sel.first().cloned() else {
            return;
        };
        if sel.len() != 1 || !e.at("kind").is_null() {
            return;
        }
        let me = self.clone();
        ui::spawn(async move {
            let Some(name) = ui::prompt(&tr("files.rename"), "", &e.s("name"), &tr("files.rename"), false).await else {
                return;
            };
            if name.is_empty() || name == e.s("name") {
                return;
            }
            let m2 = me.clone();
            super::run_op(async move { api::post("/fs/rename", json!({"path": e.s("path"), "new_name": name})).await.map(|_| ()) }, move || m2.reload_quiet_now());
        });
    }

    /// purge：Shift+Delete 进来，确认框的默认按钮是「彻底删除」。
    pub fn delete_selection(self: &Rc<Self>, purge: bool) {
        self.delete(self.selection(), purge);
    }

    /// 删除（spec §8.3「删除确认」）：确认框里选「移到回收站」或「彻底删除」。
    fn delete(self: &Rc<Self>, items: Vec<Value>, purge: bool) {
        let list: Vec<Value> = items.into_iter().filter(|e| e.at("kind").is_null()).collect();
        let me = self.clone();
        super::delete::delete_entries(list, purge, move || me.reload_quiet_now());
    }

    pub fn copy_path(self: &Rc<Self>) {
        let ps: Vec<String> = self.selection().iter().map(|e| e.s("path")).collect();
        ui::copy_text(&if ps.is_empty() { self.path() } else { ps.join("\n") });
        self.flash(&tr("files.path_copied"));
    }

    /// Ctrl+C / Ctrl+X：放进剪贴板（clip.rs）。
    pub fn copy_selection(self: &Rc<Self>, cut: bool) {
        let list: Vec<Value> = self.selection().into_iter().filter(|e| e.at("kind").is_null()).collect();
        if list.is_empty() {
            return;
        }
        crate::clip::copy(self, list, cut);
    }

    /// 把统一路径的条目复制 / 移动到当前目录（剪贴板粘贴、窗格间拖放）。跨存储或大文件由内核转传输任务。
    pub fn paste_paths(self: &Rc<Self>, srcs: Vec<String>, mv: bool) {
        if !self.can_write_here() {
            self.flash(&tr("files.pick_storage_first"));
            return;
        }
        let dir = self.path();
        let srcs: Vec<String> = srcs.into_iter().filter(|s| !(mv && paths::parent(s) == dir)).filter(|s| *s != dir && !dir.starts_with(&format!("{s}/"))).collect();
        if srcs.is_empty() {
            return;
        }
        let me = self.clone();
        ui::spawn(async move {
            let ep = if mv { "/fs/move" } else { "/fs/copy" };
            let n = srcs.len();
            me.flash(&tr_args(if mv { "browse.move_started" } else { "browse.paste_started" }, &[("n", n.to_string())]));
            let mut tasks = 0;
            let mut all: Option<&'static str> = None;
            let mut touched: Vec<String> = Vec::new();
            for src in &srcs {
                let name = paths::base(src);
                // 同一目录里复制：直接保留两者
                let first = if !mv && paths::parent(src) == me.path() { "rename" } else { all.unwrap_or("error") };
                let dst = paths::join(&me.path(), &name);
                let mut r = api::post_t(ep, json!({"src": src, "dst": dst, "conflict": first}), 120).await;
                if let Err(e) = &r {
                    if e.is_conflict() {
                        let Some((choice, rest)) = crate::clip::ask_conflict(&name, srcs.len() > 1).await else {
                            break;
                        };
                        if rest {
                            all = Some(choice);
                        }
                        if choice == "skip" {
                            continue;
                        }
                        r = api::post_t(ep, json!({"src": src, "dst": dst, "conflict": choice}), 120).await;
                    }
                }
                match r {
                    Ok(v) => {
                        if v.has("task") {
                            tasks += 1;
                        }
                        touched.push(paths::parent(src));
                    }
                    Err(e) => {
                        ui::error(&e).await;
                        break;
                    }
                }
            }
            if tasks > 0 {
                me.flash(&tr_args("files.became_task", &[("n", tasks.to_string())]));
            }
            for t in touched {
                invalidate(&t);
            }
            me.reload_quiet_now();
        });
    }

    /// 本机文件 → 当前目录（拖入、从文件管理器粘贴）：本机模式用 upload 传输任务（界面关掉也会继续），
    /// 管理服务器时改为界面里流式上传。先检查当前目录里的重名。
    pub fn upload_local(self: &Rc<Self>, files: Vec<PathBuf>) {
        if !self.can_write_here() {
            self.flash(&tr("files.pick_storage_first"));
            return;
        }
        let dir = self.path();
        let me = self.clone();
        ui::spawn(async move {
            let names: Vec<String> = me.raw.borrow().iter().map(|e| e.s("name")).collect();
            let dup: Vec<String> = files.iter().filter_map(|f| f.file_name().map(|n| n.to_string_lossy().to_string())).filter(|n| names.contains(n)).collect();
            let mut conflict = "error";
            if !dup.is_empty() {
                let Some((c, _)) = crate::clip::ask_conflict(&dup[0], false).await else {
                    return;
                };
                conflict = c;
            }
            let n = files.len();
            if state::is_managing() || !state::is_local_owner() {
                let w = Rc::downgrade(&me);
                let files: Vec<PathBuf> =
                    if conflict == "skip" { files.into_iter().filter(|f| !f.file_name().is_some_and(|n| dup.contains(&n.to_string_lossy().to_string()))).collect() } else { files };
                let conflict = if conflict == "skip" { "error" } else { conflict };
                crate::transfers::upload(files, &dir, conflict, move || {
                    if let Some(p) = w.upgrade() {
                        p.reload_quiet_now();
                    }
                });
            } else {
                for f in files {
                    let name = f.file_name().map(|n| n.to_string_lossy().to_string()).unwrap_or_default();
                    if name.is_empty() || (conflict == "skip" && dup.contains(&name)) {
                        continue;
                    }
                    let c = if conflict == "skip" { "error" } else { conflict };
                    let body = json!({"kind": "upload", "src": f.display().to_string(), "dst": paths::join(&dir, &name), "conflict": c});
                    if let Err(e) = api::lpost("/tasks", body).await {
                        ui::error(&e).await;
                        return;
                    }
                }
            }
            me.flash(&tr_args("files.upload_started", &[("n", n.to_string())]));
        });
    }

    pub fn choose_upload(self: &Rc<Self>, folders: bool) {
        if !self.can_write_here() {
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
            me.upload_local(paths);
        });
        dialog.show();
        KEEP.with(|k| k.borrow_mut().push(dialog.upcast()));
    }

    /// 下载到本机（选目录）：本机模式用 download 传输任务；管理服务器时改为界面里流式下载。
    pub fn download(self: &Rc<Self>, list: Vec<Value>) {
        let list: Vec<Value> = list.into_iter().filter(|e| e.at("kind").is_null()).collect();
        if list.is_empty() || state::selftest() {
            return;
        }
        let me = self.clone();
        let dialog = gtk::FileChooserNative::new(
            Some(&tr("files.download")),
            crate::window::main_window().as_ref(),
            gtk::FileChooserAction::SelectFolder,
            Some(&tr("files.download_here")),
            Some(&tr("common.cancel")),
        );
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

    /// 复制 / 移动到另一个目录（选目录对话框）。
    fn transfer_to(self: &Rc<Self>, items: Vec<Value>, mv: bool) {
        let list: Vec<String> = items.into_iter().filter(|e| e.at("kind").is_null()).map(|e| e.s("path")).collect();
        if list.is_empty() {
            return;
        }
        let me = self.clone();
        ui::spawn(async move {
            let title = if mv { tr("files.move_to") } else { tr("files.copy_to") };
            let ok = if mv { tr("files.move") } else { tr("files.copy") };
            let Some(dir) = super::files::pick_folder(&title, &me.path(), &ok, false, false).await else {
                return;
            };
            // 借用一个临时窗格语义：直接按目标目录逐个调接口
            let ep = if mv { "/fs/move" } else { "/fs/copy" };
            let mut tasks = 0;
            let mut all: Option<&'static str> = None;
            for src in &list {
                let name = paths::base(src);
                let dst = paths::join(&dir, &name);
                let mut r = api::post_t(ep, json!({"src": src, "dst": dst, "conflict": all.unwrap_or("error")}), 120).await;
                if let Err(e) = &r {
                    if e.is_conflict() {
                        let Some((choice, rest)) = crate::clip::ask_conflict(&name, list.len() > 1).await else {
                            break;
                        };
                        if rest {
                            all = Some(choice);
                        }
                        if choice == "skip" {
                            continue;
                        }
                        r = api::post_t(ep, json!({"src": src, "dst": dst, "conflict": choice}), 120).await;
                    }
                }
                match r {
                    Ok(v) if v.has("task") => tasks += 1,
                    Ok(_) => {}
                    Err(e) => {
                        ui::error(&e).await;
                        break;
                    }
                }
            }
            if tasks > 0 {
                me.flash(&tr_args("files.became_task", &[("n", tasks.to_string())]));
            }
            invalidate(&dir);
            me.reload_quiet_now();
        });
    }

    /// 拖动列表里第 pos 行（没选中时只拖它）。
    fn drag_content(&self, pos: u32) -> Option<gdk::ContentProvider> {
        if !self.table.sel.is_selected(pos) {
            self.table.sel.select_item(pos, true);
        }
        let sel = self.selection();
        if sel.is_empty() {
            return None;
        }
        Some(paths_provider(&sel, false))
    }

    pub fn context_menu(self: &Rc<Self>, sel: Vec<Value>) -> Vec<MenuItem> {
        let mut m = Vec::new();
        let files: Vec<Value> = sel.iter().filter(|e| e.at("kind").is_null()).cloned().collect();
        let writable = self.can_write_here();
        let w = self.weak();
        let me = move || w.upgrade();
        if sel.is_empty() {
            if writable {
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
                let a = me.clone();
                m.push(ui::mi(&format!("{}\tCtrl+V", tr("browse.paste")), "edit-paste-symbolic", move || {
                    if let Some(p) = a() {
                        crate::clip::paste(&p);
                    }
                }));
                let a = me.clone();
                m.push(ui::mi(&format!("{}\tCtrl+Shift+O", tr("shareopen.menu")), "insert-link-symbolic", move || {
                    crate::shareopen::open_dialog(None, a().map(|p| p.path()));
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
            if !dir && e.at("kind").is_null() && lemuni_kit::play::is_media(&e.s("name")) {
                let (a, e2) = (me.clone(), e.clone());
                m.push(ui::mi(&tr("player.play_online"), "media-playback-start-symbolic", move || {
                    if let Some(p) = a() {
                        p.play(&e2);
                    }
                }));
            }
            if dir && e.at("kind").is_null() {
                let e2 = e.clone();
                m.push(ui::mi(&tr("browse.open_tab"), "tab-new-symbolic", move || {
                    crate::pages::files::open_in_new_tab(&e2.s("path"));
                }));
            }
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
            let (a, list) = (me.clone(), sel.clone());
            m.push(ui::mi(&tr("files.quicklook"), "view-reveal-symbolic", move || {
                let Some(p) = a() else { return };
                for e in list.iter().take(5) {
                    p.open(e);
                }
            }));
        }
        if files.is_empty() {
            return m;
        }
        m.push(ui::sep());
        let a = me.clone();
        m.push(ui::mi(&format!("{}\tCtrl+C", tr("browse.copy")), "edit-copy-symbolic", move || {
            if let Some(p) = a() {
                p.copy_selection(false);
            }
        }));
        let a = me.clone();
        m.push(ui::mi(&format!("{}\tCtrl+X", tr("browse.cut")), "edit-cut-symbolic", move || {
            if let Some(p) = a() {
                p.copy_selection(true);
            }
        }));
        let (a, f) = (me.clone(), files.clone());
        m.push(ui::mi(&format!("{}…", tr("files.download")), "folder-download-symbolic", move || {
            if let Some(p) = a() {
                p.download(f.clone());
            }
        }));
        let (a, f) = (me.clone(), files.clone());
        m.push(ui::mi(&tr("files.copy_to"), "edit-copy-symbolic", move || {
            if let Some(p) = a() {
                p.transfer_to(f.clone(), false);
            }
        }));
        let (a, f) = (me.clone(), files.clone());
        m.push(ui::mi(&tr("files.move_to"), "go-next-symbolic", move || {
            if let Some(p) = a() {
                p.transfer_to(f.clone(), true);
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
        let e = files[0].clone();
        m.push(ui::mi(&tr("files.get_info"), "document-properties-symbolic", move || {
            super::files::info_sheet(e.clone());
        }));
        // 访问链接与分享按驱动声明的链接能力出现（spec §8.5）：查不到驱动时保持原来「分享…」总显示
        let caps: Vec<Option<lemuni_kit::publink::Caps>> = files.iter().map(|e| crate::publink::caps_for(&e.s("path"))).collect();
        if let [Some(c)] = caps.as_slice() {
            if c.public_link {
                let e = files[0].clone();
                let dir = e.b("is_dir");
                m.push(ui::mi(&tr(if dir { "publink.menu_export" } else { "publink.menu_create" }), "insert-link-symbolic", move || {
                    crate::publink::LinkDialog::open(&e.s("path"), dir);
                }));
            }
        }
        if caps.iter().all(|c| c.is_none_or(|c| c.share)) {
            let ps: Vec<String> = files.iter().map(|e| e.s("path")).collect();
            m.push(ui::mi(&tr("files.share"), "emblem-shared-symbolic", move || {
                super::files::share_sheet(ps.clone());
            }));
        }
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
                p.delete(f.clone(), false);
            }
        }));
        m
    }

    // ---------- 自测 ----------

    /// 自测：直接显示给定的条目（账号型存储的桶列表等内核里没有示例的场景）。
    pub fn show_fixture(self: &Rc<Self>, path: &str, items: Vec<Value>, buckets: bool) {
        self.gen.set(self.gen.get() + 1);
        self.loading.set(false);
        self.stop_progress();
        *self.path.borrow_mut() = path.to_string();
        self.query.borrow_mut().clear();
        *self.raw.borrow_mut() = items;
        self.truncated.set(false);
        *self.quota.borrow_mut() = Value::Null;
        self.rebuild_crumbs();
        self.update_nav();
        self.cards.buckets.set(buckets);
        self.show_entries();
        if buckets {
            for c in ["region", "storage_class", "created"] {
                self.table.set_column_visible(c, true);
            }
            for c in ["size", "kind", "modified"] {
                self.table.set_column_visible(c, false);
            }
            self.cards.buckets.set(true);
            self.grid.set_factory(Some(&cards::factory(self.cards.clone())));
            self.status_right.set_text(&tr_args("browse.buckets", &[("n", self.table.store.n_items().to_string())]));
        }
        self.ready.set(true);
        self.emit(PaneEvent::Navigated);
    }

    /// 自测：停在加载骨架上（不发请求）。
    pub fn show_loading_fixture(&self, slow: bool) {
        self.gen.set(self.gen.get() + 1);
        self.raw.borrow_mut().clear();
        self.table.set_rows(Vec::new());
        self.show_skeleton();
        self.slow.set_visible(slow);
        self.progress.set_opacity(1.0);
        self.progress.set_fraction(0.35);
    }
}

thread_local! {
    static COLS_CHANGED: RefCell<Vec<Weak<Pane>>> = const { RefCell::new(Vec::new()) };
}

fn visible_cols() -> Vec<String> {
    match prefs::get("list_columns").and_then(|v| v.as_array().cloned()) {
        Some(a) => a.iter().filter_map(|x| x.as_str().map(String::from)).filter(|c| OPTIONAL_COLS.contains(&c.as_str())).collect(),
        None => DEFAULT_COLS.iter().map(|s| s.to_string()).collect(),
    }
}

/// 表头右键菜单：显示哪些列。
fn columns_menu() -> gio::Menu {
    let m = gio::Menu::new();
    let sec = gio::Menu::new();
    for id in OPTIONAL_COLS {
        let label = match id {
            "modified" => tr("files.col_modified"),
            "size" => tr("files.col_size"),
            "kind" => tr("files.col_kind"),
            "location" => tr("files.col_location"),
            "region" => tr("browse.col_region"),
            "storage_class" => tr("browse.col_class"),
            "created" => tr("browse.col_created"),
            _ => tr("browse.col_hash"),
        };
        sec.append(Some(&label), Some(&format!("pane.col-{id}")));
    }
    m.append_section(Some(&tr("browse.columns")), &sec);
    m
}

/// 窗格之间拖动的内容：以 DRAG_PREFIX 开头的文本（复制 / 剪切 + 统一路径）。
pub const DRAG_PREFIX: &str = "lemuni-drive-drag\n";

fn paths_provider(sel: &[Value], cut: bool) -> gdk::ContentProvider {
    let ps: Vec<String> = sel.iter().filter(|e| e.at("kind").is_null()).map(|e| e.s("path")).collect();
    let text = format!("{DRAG_PREFIX}{}", browse::encode_paths(cut, &ps));
    gdk::ContentProvider::for_value(&text.to_value())
}
