//! 打开分享链接（docs/spec.md §8.4「界面」）：别人分享的网盘链接 → 看里面有什么 → 勾选 → 转存到自己的存储。
//!
//! 入口：文件页工具栏按钮、窗格空白处右键菜单、Ctrl+Shift+O（打开时剪贴板里是分享链接就直接填入并打开）；
//! 在文件窗格里粘贴的文本是分享链接时也弹出（先调 /shares/parse，不联网）。
//! 对话框：链接与提取码（自动识别文本里的提取码）、多个链接时选第几个、网盘图标与名称、分享标题 / 分享者 / 时间，
//! 带勾选框的目录树（逐级展开按需加载、全选、所选数量与大小、分页「加载更多」），保存位置（默认同网盘第一个
//! 能直接转存的存储的上次转存目录，可选任意存储任意目录），目标不是同一网盘时显示中转提示与中转存储，同名策略；
//! 「转存」后关闭并进传输浮层 / 传输页。需要提取码、提取码错误、已失效、需要人工验证、不支持的网盘、
//! 没有可用的同网盘存储等状态都在对话框内显示，不弹二级对话框。
//! 接口：POST /shares/parse、/shares/inspect、/shares/save（任务 kind=share_save，进度走 /tasks 与事件流）。
//! 提取码只放在请求体里交给内核，不写日志、不存偏好。

use std::cell::{Cell, RefCell};
use std::rc::{Rc, Weak};

use gtk::prelude::*;
use gtk::{gdk, pango};
use lemuni_kit::http::Error;
use lemuni_kit::sharelink::{self, Check, Row, Tree};
use lemuni_kit::{fmt, paths, prefs, tr, tr_args, JsonExt};
use serde_json::{json, Value};

use crate::pages::icons;
use crate::state::{self, api};
use crate::ui::{self, Sheet};

/// 每次读取的条目数（内核默认 500、上限 5000；界面按需分页）。
const PAGE: i64 = 200;
const INDENT: i32 = 22;

#[derive(Default)]
struct Data {
    links: Vec<Value>,
    /// 当前链接在 links 里的序号（即请求里的 index）。
    index: usize,
    /// 根目录的 inspect 结果（provider、info、can_save_to、opened_via……）。
    result: Value,
    tree: Tree,
    target: Option<String>,
    /// 用户自己选过保存位置（之后不再按默认值覆盖）。
    target_user: bool,
}

pub struct ShareDialog {
    pub sheet: Rc<Sheet>,
    link: gtk::Entry,
    pwd: gtk::Entry,
    pwd_auto: Cell<bool>,
    links_row: gtk::Box,
    links_choice: ui::Choice,
    head: gtk::Box,
    stack: gtk::Stack,
    st_art: gtk::Box,
    st_icon: gtk::Image,
    st_title: gtk::Label,
    st_detail: gtk::Label,
    st_actions: gtk::Box,
    list: gtk::ListBox,
    all: gtk::CheckButton,
    sel_label: gtk::Label,
    target_box: gtk::Box,
    target_badge: gtk::Box,
    target_label: gtk::Label,
    conflict: ui::Choice,
    cross: gtk::Box,
    cross_label: gtk::Label,
    via_row: gtk::Box,
    via: ui::Choice,
    relay_add: gtk::Button,
    checks: RefCell<Vec<(String, gtk::CheckButton)>>,
    data: RefCell<Data>,
    origin: Option<String>,
    gen: Cell<u64>,
    guard: Cell<bool>,
    me: RefCell<Weak<ShareDialog>>,
}

/// 只解析文本里的分享链接（不联网）；接口不可用或没有链接时为空。
pub async fn parse_links(text: &str) -> Vec<Value> {
    if text.trim().is_empty() || text.len() > 64 * 1024 {
        return Vec::new();
    }
    match api::post_t("/shares/parse", json!({"text": text}), 20).await {
        Ok(v) => v.arr("links"),
        Err(_) => Vec::new(),
    }
}

/// 打开对话框。text 为 None 时看剪贴板：是分享链接就填入并打开。origin：从哪个窗格打开（当前目录）。
pub fn open_dialog(text: Option<String>, origin: Option<String>) {
    let d = ShareDialog::new(text.as_deref().unwrap_or(""), origin);
    d.sheet.present();
    if text.as_deref().is_some_and(|t| !t.trim().is_empty()) {
        d.open();
        return;
    }
    d.link.grab_focus();
    let Some(cb) = gdk::Display::default().map(|d| d.clipboard()) else { return };
    let w = Rc::downgrade(&d);
    ui::spawn(async move {
        let Ok(Some(t)) = cb.read_text_future().await else { return };
        let t = t.to_string();
        if parse_links(&t).await.is_empty() {
            return;
        }
        let Some(d) = w.upgrade() else { return };
        if d.link.text().trim().is_empty() {
            d.link.set_text(&one_line(&t));
            d.link.set_position(0);
            d.open();
        }
    });
}

fn one_line(t: &str) -> String {
    t.split(['\n', '\r']).map(str::trim).filter(|s| !s.is_empty()).collect::<Vec<_>>().join(" ")
}

fn storage_of(p: &str) -> String {
    paths::components(p).first().cloned().unwrap_or_default()
}

fn driver_of(storage: &str) -> String {
    state::root_entry(storage).map(|e| if e.s("kind") == "remote" { "lemuni".to_string() } else { e.s("driver") }).unwrap_or_default()
}

/// 外部数据（分享标题、文件名）去掉控制字符。
fn clean(s: &str) -> String {
    s.chars().filter(|c| !c.is_control()).collect()
}

impl ShareDialog {
    pub fn new(text: &str, origin: Option<String>) -> Rc<ShareDialog> {
        let sheet = Sheet::new(&tr("shareopen.title"), &tr("shareopen.save"), 760);
        sheet.ok.set_sensitive(false);

        // 链接、提取码、打开
        let link = ui::entry(&one_line(text), &tr("shareopen.link_ph"));
        link.set_hexpand(true);
        link.set_width_chars(36);
        link.set_input_purpose(gtk::InputPurpose::Url);
        // 长文本从开头显示（链接在前面）：显示出来之后再移光标，之前设置会被聚焦时的全选覆盖
        link.connect_map(|e| {
            let e = e.clone();
            gtk::glib::idle_add_local_once(move || {
                e.select_region(0, 0);
                e.set_position(0);
            });
        });
        let pwd = ui::entry("", &tr("shareopen.pwd_ph"));
        pwd.set_width_chars(10);
        pwd.set_max_width_chars(10);
        let open_btn = gtk::Button::with_label(&tr("shareopen.open"));
        let top = ui::hbox(8);
        top.append(&link);
        top.append(&pwd);
        top.append(&open_btn);
        top.append(&ui::info(&tr("shareopen.link_info")));
        sheet.body.append(&top);

        // 一段文字里有多个链接时选第几个
        let links_row = ui::hbox(8);
        let links_choice = ui::Choice::new(&[], "");
        links_choice.widget.set_hexpand(true);
        links_row.append(&links_choice.widget);
        links_row.set_visible(false);
        sheet.body.append(&links_row);

        // 分享信息
        let head = ui::hbox(12);
        head.add_css_class("lmd-share-head");
        head.set_visible(false);
        sheet.body.append(&head);

        // 内容：空 / 加载中 / 目录树 / 状态（错误）
        let stack = gtk::Stack::new();
        stack.set_size_request(-1, 280);
        stack.set_vexpand(true);
        let idle = ui::vbox(10);
        idle.set_valign(gtk::Align::Center);
        idle.set_halign(gtk::Align::Center);
        let art = state_art("insert-link-symbolic", "");
        idle.append(&art);
        let it = gtk::Label::new(Some(&tr("shareopen.idle")));
        it.add_css_class("dim-label");
        idle.append(&it);
        stack.add_named(&idle, Some("idle"));
        let loading = ui::vbox(10);
        loading.set_valign(gtk::Align::Center);
        loading.set_halign(gtk::Align::Center);
        let sp = gtk::Spinner::new();
        sp.set_size_request(28, 28);
        sp.start();
        loading.append(&sp);
        let ll = gtk::Label::new(Some(&tr("shareopen.loading")));
        ll.add_css_class("dim-label");
        loading.append(&ll);
        stack.add_named(&loading, Some("loading"));

        let tree_box = ui::vbox(0);
        tree_box.add_css_class("lmd-share-tree");
        tree_box.set_overflow(gtk::Overflow::Hidden);
        let bar = ui::hbox(8);
        bar.add_css_class("lmd-share-bar");
        let all = gtk::CheckButton::with_label(&tr("shareopen.select_all"));
        bar.append(&all);
        bar.append(&ui::spacer());
        let sel_label = ui::label("");
        sel_label.add_css_class("dim-label");
        sel_label.add_css_class("lmd-num");
        bar.append(&sel_label);
        tree_box.append(&bar);
        let list = gtk::ListBox::new();
        list.set_selection_mode(gtk::SelectionMode::None);
        list.set_activate_on_single_click(false);
        let scroll = gtk::ScrolledWindow::builder().hscrollbar_policy(gtk::PolicyType::Never).child(&list).vexpand(true).min_content_height(240).build();
        tree_box.append(&scroll);
        stack.add_named(&tree_box, Some("tree"));

        let stv = ui::vbox(10);
        stv.set_valign(gtk::Align::Center);
        stv.set_halign(gtk::Align::Center);
        let st_art = state_art("dialog-warning-symbolic", "warn");
        let st_icon = st_art.first_child().and_downcast::<gtk::Image>().expect("art icon");
        stv.append(&st_art);
        let st_title = gtk::Label::new(None);
        st_title.add_css_class("lmd-state-title");
        st_title.set_wrap(true);
        st_title.set_justify(gtk::Justification::Center);
        stv.append(&st_title);
        let st_detail = gtk::Label::new(None);
        st_detail.add_css_class("dim-label");
        st_detail.set_wrap(true);
        st_detail.set_wrap_mode(pango::WrapMode::WordChar);
        st_detail.set_justify(gtk::Justification::Center);
        st_detail.set_max_width_chars(60);
        st_detail.set_selectable(true);
        stv.append(&st_detail);
        let st_actions = ui::hbox(8);
        st_actions.set_halign(gtk::Align::Center);
        st_actions.set_margin_top(4);
        stv.append(&st_actions);
        stack.add_named(&stv, Some("state"));
        stack.set_visible_child_name("idle");
        sheet.body.append(&stack);

        // 保存位置、同名策略、跨网盘中转
        let target_box = ui::vbox(10);
        target_box.set_visible(false);
        let form = ui::Form::new();
        let trow = ui::hbox(8);
        let target_badge = ui::hbox(0);
        trow.append(&target_badge);
        let target_label = ui::label("");
        target_label.set_ellipsize(pango::EllipsizeMode::Middle);
        target_label.set_hexpand(true);
        target_label.set_max_width_chars(48);
        trow.append(&target_label);
        let change = gtk::Button::with_label(&tr("shareopen.change"));
        trow.append(&change);
        trow.set_hexpand(true);
        form.add(&tr("shareopen.target"), &trow);
        let conflict = ui::Choice::of(
            &[
                ("rename", tr("shareopen.conflict_rename")),
                ("skip", tr("shareopen.conflict_skip")),
                ("overwrite", tr("shareopen.conflict_overwrite")),
                ("error", tr("shareopen.conflict_error")),
            ],
            "rename",
        );
        conflict.widget.set_halign(gtk::Align::Start);
        form.add(&tr("shareopen.conflict"), &conflict.widget);
        target_box.append(&form.grid);
        let cross = ui::vbox(8);
        cross.add_css_class("lmd-note");
        cross.add_css_class("warn");
        let ch = ui::hbox(8);
        let ci = ui::icon("dialog-information-symbolic", 16);
        ci.set_valign(gtk::Align::Start);
        ch.append(&ci);
        let cross_label = ui::wrap("");
        cross_label.set_hexpand(true);
        cross_label.set_max_width_chars(80);
        ch.append(&cross_label);
        cross.append(&ch);
        let via_row = ui::hbox(8);
        via_row.set_margin_start(24);
        via_row.append(&ui::label(&tr("shareopen.via")));
        let via = ui::Choice::new(&[], "");
        via_row.append(&via.widget);
        cross.append(&via_row);
        let relay_add = gtk::Button::with_label("");
        relay_add.set_halign(gtk::Align::Start);
        relay_add.set_margin_start(24);
        cross.append(&relay_add);
        cross.set_visible(false);
        target_box.append(&cross);
        sheet.body.append(&target_box);

        let d = Rc::new(ShareDialog {
            sheet,
            link,
            pwd,
            pwd_auto: Cell::new(true),
            links_row,
            links_choice,
            head,
            stack,
            st_art,
            st_icon,
            st_title,
            st_detail,
            st_actions,
            list,
            all,
            sel_label,
            target_box,
            target_badge,
            target_label,
            conflict,
            cross,
            cross_label,
            via_row,
            via,
            relay_add,
            checks: RefCell::new(Vec::new()),
            data: RefCell::new(Data { tree: Tree::new(), ..Default::default() }),
            origin: origin.filter(|o| o.len() > 1 && o.starts_with('/')),
            gen: Cell::new(0),
            guard: Cell::new(false),
            me: RefCell::new(Weak::new()),
        });
        *d.me.borrow_mut() = Rc::downgrade(&d);
        ui::keep_alive(&d.sheet.win, d.clone());
        d.detect_pwd();
        d.wire(&open_btn, &change);
        d
    }

    fn weak(&self) -> Weak<ShareDialog> {
        self.me.borrow().clone()
    }

    fn wire(self: &Rc<Self>, open_btn: &gtk::Button, change: &gtk::Button) {
        let w = self.weak();
        open_btn.connect_clicked(move |_| {
            if let Some(d) = w.upgrade() {
                d.open();
            }
        });
        let w = self.weak();
        self.link.connect_activate(move |_| {
            if let Some(d) = w.upgrade() {
                d.open();
            }
        });
        let w = self.weak();
        self.pwd.connect_activate(move |_| {
            if let Some(d) = w.upgrade() {
                d.open();
            }
        });
        let w = self.weak();
        self.link.connect_changed(move |_| {
            if let Some(d) = w.upgrade() {
                d.detect_pwd();
            }
        });
        let w = self.weak();
        self.pwd.connect_changed(move |e| {
            e.remove_css_class("error");
            if let Some(d) = w.upgrade() {
                if !d.guard.get() {
                    d.pwd_auto.set(e.text().is_empty());
                }
            }
        });
        let w = self.weak();
        self.links_choice.on_change(move |v| {
            let Some(d) = w.upgrade() else { return };
            if d.guard.get() {
                return;
            }
            let i: usize = v.parse().unwrap_or(0);
            d.data.borrow_mut().index = i;
            d.open_current();
        });
        let w = self.weak();
        self.all.connect_toggled(move |c| {
            let Some(d) = w.upgrade() else { return };
            if d.guard.get() {
                return;
            }
            d.data.borrow_mut().tree.select_all(c.is_active());
            d.update_selection();
        });
        let w = self.weak();
        self.list.connect_row_activated(move |_, row| {
            let Some(d) = w.upgrade() else { return };
            let p = row.widget_name().to_string();
            if d.data.borrow().tree.node(&p).is_some_and(|n| n.is_dir()) {
                d.toggle_expand(&p);
            }
        });
        let w = self.weak();
        change.connect_clicked(move |_| {
            let Some(d) = w.upgrade() else { return };
            let start = d.data.borrow().target.clone().unwrap_or_else(|| "/".into());
            ui::spawn(async move {
                if let Some(p) = crate::pages::files::pick_folder(&tr("shareopen.pick_target"), &start, &tr("common.choose"), false, false).await {
                    d.set_target(&p, true);
                }
            });
        });
        let w = self.weak();
        self.via.on_change(move |_| {
            if let Some(d) = w.upgrade() {
                if !d.guard.get() {
                    d.update_selection();
                }
            }
        });
        let w = self.weak();
        self.relay_add.connect_clicked(move |_| {
            if let Some(d) = w.upgrade() {
                d.add_storage();
            }
        });
        let w = self.weak();
        self.sheet.on_ok(move || {
            let d = w.upgrade();
            async move {
                match d {
                    Some(d) => d.save().await,
                    None => true,
                }
            }
        });
    }

    /// 链接文本里识别出的提取码预填到提取码框（用户自己输入过的不覆盖）。
    fn detect_pwd(&self) {
        if !self.pwd_auto.get() {
            return;
        }
        let code = sharelink::detect_password(&self.link.text());
        self.guard.set(true);
        self.pwd.set_text(&code);
        self.guard.set(false);
        self.pwd_auto.set(true);
    }

    fn bump(&self) -> u64 {
        let g = self.gen.get() + 1;
        self.gen.set(g);
        g
    }

    fn text(&self) -> String {
        self.link.text().trim().to_string()
    }

    fn current_link(&self) -> Value {
        let d = self.data.borrow();
        d.links.get(d.index).cloned().unwrap_or(Value::Null)
    }

    fn provider(&self) -> (String, String) {
        let d = self.data.borrow();
        let l = d.links.get(d.index);
        let id = if d.result.s("provider").is_empty() { l.map(|l| l.s("provider")).unwrap_or_default() } else { d.result.s("provider") };
        let mut name = if d.result.s("provider_name").is_empty() { l.map(|l| l.s("provider_name")).unwrap_or_default() } else { d.result.s("provider_name") };
        if name.is_empty() {
            name = state::driver(&id).map(|x| lemuni_kit::bi(&x, "name", "name_en")).unwrap_or_else(|| tr("shareopen.this_service"));
        }
        (id, name)
    }

    // ---------- 打开 ----------

    /// 识别文本里的链接（/shares/parse）再打开选中的那个。
    pub fn open(self: &Rc<Self>) {
        let text = self.text();
        if text.is_empty() {
            self.show_idle();
            return;
        }
        let g = self.bump();
        self.show_loading();
        let me = self.clone();
        ui::spawn(async move {
            let r = api::post_t("/shares/parse", json!({"text": text}), 20).await;
            if me.gen.get() != g {
                return;
            }
            match r {
                Ok(v) => {
                    if me.apply_links(v.arr("links")) {
                        me.open_current();
                    }
                }
                Err(e) => me.apply_error(&e),
            }
        });
    }

    /// 放入识别结果；返回是否可以继续打开（有可支持的链接）。
    pub fn apply_links(&self, links: Vec<Value>) -> bool {
        let keep = self.data.borrow().index;
        let same = {
            let d = self.data.borrow();
            d.links.len() == links.len() && d.links.iter().zip(&links).all(|(a, b)| a.s("url") == b.s("url"))
        };
        let index = if same && keep < links.len() { keep } else { links.iter().position(|l| l.b("supported")).unwrap_or(0) };
        {
            let mut d = self.data.borrow_mut();
            d.links = links.clone();
            d.index = index;
            d.result = Value::Null;
        }
        self.guard.set(true);
        let opts: Vec<(String, String)> = links.iter().enumerate().map(|(i, l)| (i.to_string(), tr_args("shareopen.which_link", &[("i", (i + 1).to_string()), ("name", l.s("provider_name"))]) + &format!("  {}", l.s("url")))).collect();
        self.links_choice.set_options(&opts, &index.to_string());
        self.guard.set(false);
        self.links_row.set_visible(links.len() > 1);
        self.render_head();
        if links.is_empty() {
            self.show_state("insert-link-symbolic", "", &tr("shareopen.err_no_link_title"), &tr("shareopen.err_no_link"), Vec::new());
            return false;
        }
        let l = &links[index];
        if !l.b("supported") {
            let name = if l.s("provider_name").is_empty() { tr("shareopen.this_service") } else { l.s("provider_name") };
            self.show_state(
                "dialog-question-symbolic",
                "",
                &tr_args("shareopen.err_unsupported_title", &[("provider", name.clone())]),
                &tr_args("shareopen.err_unsupported", &[("provider", name)]),
                Vec::new(),
            );
            return false;
        }
        true
    }

    /// 打开当前链接的根目录（/shares/inspect）。
    fn open_current(self: &Rc<Self>) {
        let g = self.bump();
        self.show_loading();
        {
            let mut d = self.data.borrow_mut();
            d.result = Value::Null;
            d.tree = Tree::new();
        }
        self.render_head();
        let body = self.body("", "");
        let me = self.clone();
        ui::spawn(async move {
            let r = api::post_t("/shares/inspect", body, 120).await;
            if me.gen.get() != g {
                return;
            }
            match r {
                Ok(v) => me.apply_inspect(v),
                Err(e) => me.apply_error(&e),
            }
        });
    }

    fn body(&self, path: &str, cursor: &str) -> Value {
        let d = self.data.borrow();
        let mut b = json!({"text": self.text(), "index": d.index, "depth": 1, "max_entries": PAGE});
        if !path.is_empty() {
            b["path"] = json!(path);
        }
        if !cursor.is_empty() {
            b["cursor"] = json!(cursor);
        }
        let pwd = self.pwd.text().trim().to_string();
        if !pwd.is_empty() {
            b["password"] = json!(pwd);
        }
        b
    }

    /// 放入根目录的读取结果并显示目录树。
    pub fn apply_inspect(&self, v: Value) {
        let path = if v.s("path").is_empty() { "/".to_string() } else { v.s("path") };
        {
            let mut d = self.data.borrow_mut();
            let mut t = Tree::new();
            if path != "/" {
                t.set_sub_root(&path);
            }
            t.set_children(&path, &v.arr("entries"), &v.s("next_cursor"), false);
            d.tree = t;
            if !d.target_user {
                let last = prefs::get("share_last_dir").unwrap_or(Value::Null);
                d.target = sharelink::default_target(&v.strs("can_save_to"), &last, self.origin.as_deref());
            }
            d.result = v;
        }
        self.render_head();
        self.render_tree();
        self.stack.set_visible_child_name("tree");
        self.target_box.set_visible(true);
        self.update_target();
    }

    /// 放入某个目录的一页（展开或「加载更多」）。
    pub fn apply_children(&self, dir: &str, v: &Value, append: bool) {
        self.data.borrow_mut().tree.set_children(dir, &v.arr("entries"), &v.s("next_cursor"), append);
        self.render_tree();
    }

    pub fn toggle_expand(self: &Rc<Self>, path: &str) {
        let need = {
            let mut d = self.data.borrow_mut();
            let Some(n) = d.tree.node_mut(path) else { return };
            n.expanded = !n.expanded;
            let need = n.expanded && n.children.is_none() && !n.loading;
            if need {
                n.loading = true;
                n.error.clear();
            }
            need
        };
        self.render_tree();
        if need {
            self.load_dir(path, "");
        }
    }

    fn load_more(self: &Rc<Self>, dir: &str) {
        let cursor = {
            let mut d = self.data.borrow_mut();
            let Some(n) = d.tree.node_mut(dir) else { return };
            if n.loading || n.next.is_empty() {
                return;
            }
            n.loading = true;
            n.error.clear();
            n.next.clone()
        };
        self.render_tree();
        self.load_dir(dir, &cursor);
    }

    fn load_dir(self: &Rc<Self>, dir: &str, cursor: &str) {
        let g = self.gen.get();
        let body = self.body(dir, cursor);
        let (me, dir, append) = (self.clone(), dir.to_string(), !cursor.is_empty());
        ui::spawn(async move {
            let r = api::post_t("/shares/inspect", body, 120).await;
            if me.gen.get() != g {
                return;
            }
            match r {
                Ok(v) => me.apply_children(&dir, &v, append),
                Err(e) => {
                    // 分享本身的问题（提取码、失效、验证）整页显示；其他错误就地显示在这一级
                    if matches!(sharelink::error_kind(e.code()), "password" | "unavailable" | "verification") {
                        me.apply_error(&e);
                        return;
                    }
                    if let Some(n) = me.data.borrow_mut().tree.node_mut(&dir) {
                        n.loading = false;
                        n.error = e.text();
                    }
                    me.render_tree();
                }
            }
        });
    }

    // ---------- 状态 ----------

    pub fn show_idle(&self) {
        self.stack.set_visible_child_name("idle");
        self.target_box.set_visible(false);
        self.head.set_visible(false);
        self.sheet.ok.set_sensitive(false);
    }

    pub fn show_loading(&self) {
        self.stack.set_visible_child_name("loading");
        self.target_box.set_visible(false);
        self.sheet.ok.set_sensitive(false);
        self.sheet.clear_error();
    }

    fn show_state(&self, icon: &str, kind: &str, title: &str, detail: &str, actions: Vec<gtk::Button>) {
        self.pwd.remove_css_class("error");
        self.st_icon.set_icon_name(Some(icon));
        self.st_art.remove_css_class("warn");
        self.st_art.remove_css_class("danger");
        if !kind.is_empty() {
            self.st_art.add_css_class(kind);
        }
        self.st_title.set_text(title);
        self.st_detail.set_text(detail);
        self.st_detail.set_visible(!detail.is_empty());
        while let Some(c) = self.st_actions.first_child() {
            self.st_actions.remove(&c);
        }
        for (i, b) in actions.iter().enumerate() {
            if i == 0 {
                b.add_css_class("suggested-action");
            }
            self.st_actions.append(b);
        }
        self.st_actions.set_visible(!actions.is_empty());
        self.stack.set_visible_child_name("state");
        self.target_box.set_visible(false);
        self.sheet.ok.set_sensitive(false);
    }

    /// 打开失败：按错误码显示对应状态（都在对话框内）。
    pub fn apply_error(&self, e: &Error) {
        let (_, name) = self.provider();
        let msg = match e {
            Error::Api { message, .. } => message.clone(),
            _ => e.text(),
        };
        let retry = || {
            let w = self.weak();
            ui::button(&tr("common.retry"), move || {
                if let Some(d) = w.upgrade() {
                    d.open();
                }
            })
        };
        match sharelink::error_kind(e.code()) {
            "password" => {
                let wrong = !self.pwd.text().trim().is_empty();
                let title = tr(if wrong { "shareopen.err_password_wrong_title" } else { "shareopen.err_password_title" });
                self.show_state("dialog-password-symbolic", "warn", &title, &tr("shareopen.err_password"), Vec::new());
                self.pwd.add_css_class("error");
                self.pwd.grab_focus();
            }
            "unavailable" => {
                let detail = if msg.is_empty() { tr("shareopen.err_unavailable") } else { msg };
                self.show_state("dialog-error-symbolic", "danger", &tr("shareopen.err_unavailable_title"), &detail, Vec::new());
            }
            "verification" => {
                let url = self.current_link().s("url");
                let open = ui::button(&tr("shareopen.open_browser"), move || ui::open_uri(&url));
                self.show_state("dialog-warning-symbolic", "warn", &tr("shareopen.err_verify_title"), &tr("shareopen.err_verify"), vec![open, retry()]);
            }
            "no_storage" => {
                let w = self.weak();
                let add = ui::button(&tr_args("shareopen.add_storage", &[("provider", name.clone())]), move || {
                    if let Some(d) = w.upgrade() {
                        d.add_storage();
                    }
                });
                let detail = if msg.is_empty() { tr_args("shareopen.err_no_storage", &[("provider", name.clone())]) } else { msg };
                self.show_state("folder-remote-symbolic", "", &tr_args("shareopen.err_no_storage_title", &[("provider", name)]), &detail, vec![add]);
            }
            "rate" => self.show_state("dialog-warning-symbolic", "warn", &tr("shareopen.err_rate_title"), &msg, vec![retry()]),
            "auth" => self.show_state("dialog-password-symbolic", "warn", &tr("shareopen.err_auth_title"), &msg, vec![retry()]),
            _ => self.show_state("dialog-warning-symbolic", "danger", &tr("shareopen.err_failed_title"), &e.text(), vec![retry()]),
        }
    }

    /// 「添加 <网盘> 存储」：直接打开该驱动的添加表单，保存后重新打开分享。
    fn add_storage(&self) {
        let (id, _) = self.provider();
        let w = self.weak();
        ui::spawn(async move {
            if state::drivers().is_empty() {
                state::load_drivers().await;
            }
            let after = move || {
                let w = w.clone();
                ui::spawn(async move {
                    state::refresh_root().await;
                    crate::settings_window::reload_page("storages");
                    if let Some(d) = w.upgrade() {
                        d.open();
                    }
                });
            };
            match state::driver(&id) {
                Some(drv) => {
                    crate::pages::storages::storage_editor(drv, None, after);
                }
                None => crate::pages::storages::add_storage_dialog(),
            }
        });
    }

    // ---------- 分享信息 ----------

    fn render_head(&self) {
        while let Some(c) = self.head.first_child() {
            self.head.remove(&c);
        }
        let link = self.current_link();
        if link.is_null() {
            self.head.set_visible(false);
            return;
        }
        let (id, name) = self.provider();
        let badge = crate::window::brand_badge(&name, &id);
        badge.set_valign(gtk::Align::Start);
        self.head.append(&badge);
        let v = ui::vbox(3);
        v.set_hexpand(true);
        let (info, via) = {
            let d = self.data.borrow();
            (d.result.at("info").clone(), d.result.s("opened_via"))
        };
        let title = clean(&info.s("title"));
        let t = ui::label(if title.is_empty() { &name } else { &title });
        t.add_css_class("heading");
        t.set_ellipsize(pango::EllipsizeMode::End);
        v.append(&t);
        // 还没有分享标题时标题行就是网盘名，信息行不再重复
        let mut meta = if title.is_empty() { Vec::new() } else { vec![name.clone()] };
        if !info.s("owner").is_empty() {
            meta.push(tr_args("shareopen.owner", &[("name", clean(&info.s("owner")))]));
        }
        if !info.s("created").is_empty() {
            meta.push(tr_args("shareopen.created", &[("t", fmt::date(&info.s("created")))]));
        }
        if !info.s("expires").is_empty() {
            meta.push(tr_args("shareopen.expires", &[("t", fmt::date(&info.s("expires")))]));
        }
        if info.has("file_count") && info.i("file_count") >= 0 {
            meta.push(tr_args("shareopen.files", &[("n", info.i("file_count").to_string())]));
        }
        if info.has("total_size") && info.i("total_size") >= 0 {
            meta.push(fmt::bytes(info.i("total_size")));
        }
        if !meta.is_empty() {
            let m = ui::label(&meta.join(" · "));
            m.add_css_class("dim-label");
            m.add_css_class("lmd-small");
            m.add_css_class("lmd-num");
            m.set_wrap(true);
            m.set_wrap_mode(pango::WrapMode::WordChar);
            v.append(&m);
        }
        let mut sub = link.s("url");
        if !via.is_empty() {
            sub.push_str("  ·  ");
            sub.push_str(&if via == "anonymous" { tr("shareopen.via_anon") } else { tr_args("shareopen.via_storage", &[("name", via)]) });
        }
        let u = ui::label(&sub);
        u.add_css_class("dim-label");
        u.add_css_class("lmd-small");
        u.set_ellipsize(pango::EllipsizeMode::Middle);
        u.set_selectable(true);
        v.append(&u);
        self.head.append(&v);
        self.head.set_visible(true);
    }

    // ---------- 目录树 ----------

    fn render_tree(&self) {
        while let Some(c) = self.list.first_child() {
            self.list.remove(&c);
        }
        self.checks.borrow_mut().clear();
        let rows = self.data.borrow().tree.rows();
        if rows.is_empty() {
            let l = gtk::Label::new(Some(&tr("shareopen.empty")));
            l.add_css_class("dim-label");
            ui::margin(&l, 24);
            let r = gtk::ListBoxRow::new();
            r.set_child(Some(&l));
            r.set_activatable(false);
            self.list.append(&r);
        }
        for row in rows {
            let w = match &row {
                Row::Entry { path, depth } => self.entry_row(path, *depth),
                Row::More { dir, depth } => {
                    let b = gtk::Button::with_label(&tr("shareopen.load_more"));
                    b.add_css_class("flat");
                    b.add_css_class("lmd-share-more");
                    b.set_halign(gtk::Align::Start);
                    b.set_margin_start(*depth as i32 * INDENT + 28);
                    let (w, dir) = (self.weak(), dir.clone());
                    b.connect_clicked(move |_| {
                        if let Some(d) = w.upgrade() {
                            d.load_more(&dir);
                        }
                    });
                    b.upcast()
                }
                Row::Loading { depth, .. } => {
                    let h = ui::hbox(8);
                    let sp = gtk::Spinner::new();
                    sp.start();
                    h.append(&sp);
                    let l = ui::label(&tr("shareopen.loading_dir"));
                    l.add_css_class("dim-label");
                    h.append(&l);
                    ui::margins(&h, 4, 0, 4, *depth as i32 * INDENT + 32);
                    h.upcast()
                }
                Row::Error { dir, depth, message } => {
                    let h = ui::hbox(8);
                    ui::margins(&h, 2, 0, 2, *depth as i32 * INDENT + 32);
                    let l = ui::label(message);
                    l.add_css_class("error");
                    l.set_ellipsize(pango::EllipsizeMode::End);
                    l.set_hexpand(true);
                    l.set_tooltip_text(Some(message));
                    h.append(&l);
                    let (w, dir) = (self.weak(), dir.clone());
                    let b = ui::button(&tr("common.retry"), move || {
                        let Some(d) = w.upgrade() else { return };
                        let cursor = {
                            let mut dd = d.data.borrow_mut();
                            let Some(n) = dd.tree.node_mut(&dir) else { return };
                            n.error.clear();
                            n.loading = true;
                            n.next.clone()
                        };
                        d.render_tree();
                        d.load_dir(&dir, &cursor);
                    });
                    b.add_css_class("flat");
                    h.append(&b);
                    h.upcast()
                }
            };
            let r = gtk::ListBoxRow::new();
            r.set_child(Some(&w));
            if let Row::Entry { path, .. } = &row {
                r.set_widget_name(path);
            } else {
                r.set_activatable(false);
            }
            self.list.append(&r);
        }
        self.update_selection();
    }

    fn entry_row(&self, path: &str, depth: usize) -> gtk::Widget {
        let (e, dir, expanded) = {
            let d = self.data.borrow();
            let n = d.tree.node(path).cloned().unwrap_or_default();
            (n.entry.clone(), n.is_dir(), n.expanded)
        };
        let h = ui::hbox(6);
        h.set_margin_start(depth as i32 * INDENT);
        if dir {
            let b = gtk::Button::from_icon_name(if expanded { "pan-down-symbolic" } else { "pan-end-symbolic" });
            b.add_css_class("flat");
            b.add_css_class("lmd-expander");
            b.set_valign(gtk::Align::Center);
            b.set_size_request(24, 20);
            let (w, p) = (self.weak(), path.to_string());
            b.connect_clicked(move |_| {
                if let Some(d) = w.upgrade() {
                    d.toggle_expand(&p);
                }
            });
            h.append(&b);
        } else {
            let sp = ui::hbox(0);
            sp.set_size_request(24, -1);
            h.append(&sp);
        }
        let c = gtk::CheckButton::new();
        c.set_valign(gtk::Align::Center);
        let (w, p) = (self.weak(), path.to_string());
        c.connect_toggled(move |c| {
            let Some(d) = w.upgrade() else { return };
            if d.guard.get() {
                return;
            }
            d.data.borrow_mut().tree.toggle(&p, c.is_active());
            d.update_selection();
        });
        h.append(&c);
        self.checks.borrow_mut().push((path.to_string(), c));
        let mut ie = e.clone();
        if let Some(o) = ie.as_object_mut() {
            o.remove("kind");
        }
        h.append(&ui::icon(&icons::file(&ie), 16));
        let name = clean(&e.s("name"));
        let n = ui::label(&name);
        n.set_ellipsize(pango::EllipsizeMode::Middle);
        n.set_hexpand(true);
        n.set_tooltip_text(Some(&name));
        h.append(&n);
        let size = ui::label(&if !dir && e.i("size") >= 0 { fmt::bytes(e.i("size")) } else { String::new() });
        size.add_css_class("dim-label");
        size.add_css_class("lmd-num");
        size.set_xalign(1.0);
        size.set_width_chars(9);
        h.append(&size);
        let t = e.s("mod_time");
        let date = ui::label(&if t.is_empty() || t.starts_with("0001") { String::new() } else { fmt::date(&t) });
        date.add_css_class("dim-label");
        date.add_css_class("lmd-num");
        date.set_xalign(1.0);
        date.set_width_chars(16);
        date.set_margin_end(4);
        h.append(&date);
        h.upcast()
    }

    /// 勾选状态、全选框、所选数量与大小、中转提示里的流量、「转存」按钮是否可点。
    fn update_selection(&self) {
        self.guard.set(true);
        {
            let d = self.data.borrow();
            for (p, c) in self.checks.borrow().iter() {
                let st = d.tree.check(p);
                c.set_inconsistent(st == Check::Mixed);
                c.set_active(st == Check::On);
            }
            let a = d.tree.all_check();
            self.all.set_inconsistent(a == Check::Mixed);
            self.all.set_active(a == Check::On);
        }
        self.guard.set(false);
        let text = match self.selection_size() {
            Some((items, size)) => tr_args("shareopen.selected", &[("n", items.to_string()), ("size", size)]),
            None => tr("shareopen.selected_none"),
        };
        self.sel_label.set_text(&text);
        self.update_target();
    }

    /// 所选（项数，显示用的大小）；没选为 None。
    fn selection_size(&self) -> Option<(usize, String)> {
        let d = self.data.borrow();
        d.tree.request()?;
        let info = d.result.at("info");
        let files = if info.has("file_count") { info.i("file_count") } else { -1 };
        let size = if info.has("total_size") { info.i("total_size") } else { -1 };
        let s = d.tree.summary(files, size);
        let b = fmt::bytes(s.bytes);
        Some((s.items, if s.exact { b } else { tr_args("shareopen.size_more", &[("size", b)]) }))
    }

    // ---------- 保存位置 ----------

    pub fn set_target(&self, path: &str, by_user: bool) {
        {
            let mut d = self.data.borrow_mut();
            d.target = Some(path.to_string());
            d.target_user |= by_user;
        }
        self.update_target();
    }

    fn can_save_to(&self) -> Vec<String> {
        self.data.borrow().result.strs("can_save_to")
    }

    /// 目标存储与分享不是同一网盘（需要经中转）。
    fn is_cross(&self) -> bool {
        let (id, _) = self.provider();
        let t = self.data.borrow().target.clone().unwrap_or_default();
        let st = storage_of(&t);
        !st.is_empty() && driver_of(&st) != id
    }

    fn update_target(&self) {
        let target = self.data.borrow().target.clone();
        while let Some(c) = self.target_badge.first_child() {
            self.target_badge.remove(&c);
        }
        match &target {
            Some(t) => {
                let st = storage_of(t);
                let b = crate::window::brand_badge(&st, &driver_of(&st));
                self.target_badge.append(&b);
                let rest = paths::components(t).into_iter().skip(1).collect::<Vec<_>>().join(" / ");
                self.target_label.set_text(&if rest.is_empty() { st } else { format!("{st} / {rest}") });
                self.target_label.set_tooltip_text(Some(t));
            }
            None => {
                self.target_label.set_text(&tr("shareopen.need_target"));
                self.target_label.set_tooltip_text(None);
            }
        }
        let cross = target.is_some() && self.is_cross();
        let can = self.can_save_to();
        let (_, name) = self.provider();
        self.cross.set_visible(cross);
        if cross {
            let size = self.selection_size().map(|(_, s)| s).unwrap_or_else(|| fmt::bytes(0));
            if can.is_empty() {
                self.cross_label.set_text(&tr_args("shareopen.no_relay", &[("provider", name.clone())]));
                self.via_row.set_visible(false);
                self.relay_add.set_label(&tr_args("shareopen.add_storage", &[("provider", name)]));
                self.relay_add.set_visible(true);
            } else {
                let st = storage_of(target.as_deref().unwrap_or_default());
                self.cross_label.set_text(&tr_args("shareopen.cross", &[("target", st), ("provider", name), ("size", size)]));
                let cur = self.via.value();
                let opts: Vec<(String, String)> = can.iter().map(|s| (s.clone(), s.clone())).collect();
                self.guard.set(true);
                self.via.set_options(&opts, if can.contains(&cur) { &cur } else { &can[0] });
                self.guard.set(false);
                self.via_row.set_visible(true);
                self.relay_add.set_visible(false);
            }
        }
        let tree_shown = self.stack.visible_child_name().as_deref() == Some("tree");
        let ok = tree_shown && self.data.borrow().tree.request().is_some() && target.is_some() && (!cross || !can.is_empty());
        self.sheet.ok.set_sensitive(ok);
    }

    // ---------- 转存 ----------

    async fn save(self: Rc<Self>) -> bool {
        let Some((all, paths_)) = self.data.borrow().tree.request() else {
            self.sheet.show_error(&tr("shareopen.need_selection"));
            return false;
        };
        let Some(target) = self.data.borrow().target.clone() else {
            self.sheet.show_error(&tr("shareopen.need_target"));
            return false;
        };
        let mut b = self.body("", "");
        if let Some(o) = b.as_object_mut() {
            o.remove("depth");
            o.remove("max_entries");
        }
        b["target"] = json!(target);
        b["conflict"] = json!(self.conflict.value());
        if all {
            b["all"] = json!(true);
        } else {
            b["paths"] = json!(paths_);
        }
        if self.is_cross() {
            let v = self.via.value();
            if v.is_empty() {
                return false;
            }
            b["via_storage"] = json!(v);
        }
        let g = self.gen.get();
        match api::post_t("/shares/save", b, 120).await {
            Ok(v) => {
                remember_target(&target);
                let t = v.at("task").clone();
                if !t.s("id").is_empty() {
                    state::with_mut(|s| {
                        s.running.insert(t.s("id"), t.clone());
                    });
                    state::emit_changed();
                }
                // 进传输浮层（文件页右下角）；不在文件页时打开传输页
                if let Some(w) = crate::window::main() {
                    if w.current_page().map(|p| p.id()) != Some("files") {
                        w.show("transfers", None);
                    }
                }
                true
            }
            Err(e) => {
                if self.gen.get() == g && matches!(sharelink::error_kind(e.code()), "password" | "unavailable" | "verification") {
                    self.apply_error(&e);
                } else {
                    self.sheet.show_error(&e.text());
                }
                false
            }
        }
    }

    // ---------- 自测 ----------

    /// 自测用：展开某个目录（不联网，内容由 apply_children 放入）。
    pub fn fixture_expand(&self, path: &str) {
        if let Some(n) = self.data.borrow_mut().tree.node_mut(path) {
            n.expanded = true;
        }
        self.render_tree();
    }

    /// 自测用：勾选。
    pub fn fixture_toggle(&self, path: &str, on: bool) {
        self.data.borrow_mut().tree.toggle(path, on);
        self.update_selection();
    }

    /// 自测用：某个目录正在加载。
    pub fn fixture_loading_dir(&self, path: &str) {
        if let Some(n) = self.data.borrow_mut().tree.node_mut(path) {
            n.expanded = true;
            n.loading = true;
        }
        self.render_tree();
    }

    pub fn set_password(&self, pwd: &str) {
        self.pwd_auto.set(false);
        self.pwd.set_text(pwd);
    }
}

/// 记住每个存储的上次转存目录（默认保存位置用）。
fn remember_target(target: &str) {
    let st = storage_of(target);
    if st.is_empty() || state::selftest() {
        return;
    }
    let mut m = prefs::get("share_last_dir").and_then(|v| v.as_object().cloned()).unwrap_or_default();
    m.insert(st, Value::String(target.to_string()));
    prefs::set("share_last_dir", Value::Object(m));
}

/// 状态插图：圆形底色 + 图标（kind：""、warn、danger）。
fn state_art(icon: &str, kind: &str) -> gtk::Box {
    let b = ui::hbox(0);
    b.add_css_class("lmd-state-art");
    if !kind.is_empty() {
        b.add_css_class(kind);
    }
    b.set_halign(gtk::Align::Center);
    let i = ui::icon(icon, 32);
    i.set_hexpand(true);
    i.set_vexpand(true);
    i.set_halign(gtk::Align::Center);
    i.set_valign(gtk::Align::Center);
    b.append(&i);
    b
}
