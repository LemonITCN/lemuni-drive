//! 系统托盘（docs/desktop.md §7）：StatusNotifierItem + com.canonical.dbusmenu，经 zbus 注册到 org.kde.StatusNotifierWatcher。
//! 会话总线上没有 StatusNotifierWatcher（例如没装托盘扩展的 GNOME）时托盘不可用：关窗选项「最小化到系统托盘」不可选。
//!
//! 菜单：状态行（已是最新 / 正在传输 n 项 / n 个存储需要重新登录 / 后台服务已停止）、最近传输（最多 5 项）、
//! 挂载点（点击在文件管理器中打开）、对外服务开关与复制访问地址、打开 LemuniDrive、设置…、退出、退出并停止后台服务。
//! 数据来自事件流（state 的汇总数据变化时刷新）。zbus 跑在自己的线程里，菜单点击经通道交回 GTK 主线程。

use std::collections::HashMap;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};

use gtk::glib;
use gtk::prelude::*;
use lemuni_kit::{fmt, prefs, tr, tr_args, JsonExt};
use serde_json::json;
use zbus::object_server::SignalEmitter;
use zbus::zvariant::{OwnedObjectPath, OwnedValue, StructureBuilder, Type, Value};

use crate::pages::task_text;
use crate::state;
use crate::ui;

static AVAILABLE: AtomicBool = AtomicBool::new(false);

/// 桌面是否支持托盘（检测完成前为 false）。
pub fn available() -> bool {
    AVAILABLE.load(Ordering::SeqCst)
}

#[derive(Clone, Debug)]
pub enum Cmd {
    Show,
    Page(String, Option<String>),
    OpenPath(String),
    ToggleServer,
    CopyUrl,
    Quit,
    QuitStop,
}

#[derive(Clone, Debug)]
pub enum Kind {
    Normal,
    Separator,
    Check(bool),
}

#[derive(Clone, Debug)]
pub struct TItem {
    pub label: String,
    pub icon: &'static str,
    pub enabled: bool,
    pub kind: Kind,
    pub cmd: Option<Cmd>,
}

fn item(label: String, icon: &'static str, cmd: Cmd) -> TItem {
    TItem { label, icon, enabled: true, kind: Kind::Normal, cmd: Some(cmd) }
}

fn header(label: String) -> TItem {
    TItem { label, icon: "", enabled: false, kind: Kind::Normal, cmd: None }
}

fn separator() -> TItem {
    TItem { label: String::new(), icon: "", enabled: false, kind: Kind::Separator, cmd: None }
}

/// 状态行文字与是否需要处理。
pub fn status_line() -> (String, bool) {
    let (connected, running, server) = state::with(|s| (s.connected, s.running.clone(), s.server.clone()));
    let _ = server;
    if !connected {
        return (tr("tray.stopped"), true);
    }
    let expired = state::auth_expired_count();
    if expired > 0 {
        return (tr_args("tray.needs_login", &[("n", expired.to_string())]), true);
    }
    let local = crate::transfers::jobs();
    let n = running.len() + local.iter().filter(|j| j.state == "running").count();
    if n > 0 {
        let speed: f64 = running.values().map(|t| t.f("speed")).sum::<f64>() + local.iter().map(|j| j.speed).sum::<f64>();
        return (tr_args("tray.transferring", &[("n", n.to_string()), ("speed", fmt::speed(speed))]).trim_end_matches(['，', ',', ' ']).to_string(), false);
    }
    (tr("tray.idle"), false)
}

/// 菜单内容（D-Bus 菜单与自测预览共用）。
pub fn model() -> Vec<TItem> {
    let mut m = Vec::new();
    let (line, attention) = status_line();
    let target = if attention && state::auth_expired_count() > 0 { Cmd::Page("storages".into(), None) } else { Cmd::Page("transfers".into(), None) };
    m.push(item(line, if attention { "dialog-warning-symbolic" } else { "emblem-ok-symbolic" }, target));
    let mut recent: Vec<serde_json::Value> = crate::transfers::jobs().iter().map(|j| j.json()).collect();
    recent.extend(state::with(|s| s.running.values().cloned().collect::<Vec<_>>()));
    if !recent.is_empty() {
        m.push(separator());
        m.push(header(tr("tray.recent")));
        for t in recent.iter().take(5) {
            let (total, done) = (t.f("bytes_total"), t.f("bytes_done"));
            let pct = if total > 0.0 { format!("  {:.0}%", (done / total * 100.0).clamp(0.0, 100.0)) } else { String::new() };
            m.push(item(format!("{}{pct}", task_text::title(t)), "network-transmit-receive-symbolic", Cmd::Page("transfers".into(), None)));
        }
    }
    let mounts = state::with(|s| s.mounts.clone());
    if !mounts.is_empty() {
        m.push(separator());
        m.push(header(tr("tray.locations")));
        for mt in mounts {
            m.push(item(mt.s("name"), "media-removable-symbolic", Cmd::OpenPath(mt.s("mountpoint"))));
        }
    }
    let server = state::with(|s| s.server.clone());
    if state::has("server") && !server.is_null() {
        m.push(separator());
        let mut t = item(tr("tray.server"), "", Cmd::ToggleServer);
        t.kind = Kind::Check(server.b("enabled"));
        t.enabled = server.b("can_toggle") || server.b("enabled");
        m.push(t);
        let mut c = item(tr("tray.copy_url"), "edit-copy-symbolic", Cmd::CopyUrl);
        c.enabled = server.b("running");
        m.push(c);
    }
    m.push(separator());
    m.push(item(tr("tray.open"), "", Cmd::Show));
    m.push(item(tr("menu.settings"), "", Cmd::Page("settings".into(), None)));
    m.push(separator());
    m.push(item(tr("menu.quit"), "", Cmd::Quit));
    m.push(item(tr("menu.quit_stop"), "", Cmd::QuitStop));
    m
}

/// 自测：把同一份菜单画成控件。
pub fn preview() -> gtk::Box {
    let items: Vec<ui::MenuItem> = model()
        .into_iter()
        .map(|t| match t.kind {
            Kind::Separator => ui::sep(),
            Kind::Check(on) => ui::MenuItem { label: t.label, icon: if on { "object-select-symbolic" } else { "" }, enabled: t.enabled, danger: false, action: Some(std::rc::Rc::new(|| {})) },
            Kind::Normal => ui::MenuItem { label: t.label, icon: t.icon, enabled: t.enabled && t.cmd.is_some(), danger: false, action: Some(std::rc::Rc::new(|| {})) },
        })
        .collect();
    ui::menu_box(&items, std::rc::Rc::new(|| {}))
}

#[derive(Clone, Default)]
struct TrayState {
    items: Vec<TItem>,
    title: String,
    tooltip: String,
    attention: bool,
    pixmaps: Vec<(i32, i32, Vec<u8>)>,
    revision: u32,
}

enum Update {
    Changed,
    Stop,
}

thread_local! {
    static SHARED: std::cell::RefCell<Option<(Arc<Mutex<TrayState>>, std::sync::mpsc::Sender<Update>)>> = const { std::cell::RefCell::new(None) };
}

// ---------- D-Bus 接口 ----------

struct Item {
    state: Arc<Mutex<TrayState>>,
    tx: async_channel::Sender<Cmd>,
}

#[zbus::interface(name = "org.kde.StatusNotifierItem")]
impl Item {
    #[zbus(property)]
    fn category(&self) -> String {
        "ApplicationStatus".into()
    }
    #[zbus(property)]
    fn id(&self) -> String {
        "lemuni-drive".into()
    }
    #[zbus(property)]
    fn title(&self) -> String {
        self.state.lock().map(|s| s.title.clone()).unwrap_or_default()
    }
    #[zbus(property)]
    fn status(&self) -> String {
        if self.state.lock().map(|s| s.attention).unwrap_or(false) {
            "NeedsAttention".into()
        } else {
            "Active".into()
        }
    }
    #[zbus(property)]
    fn window_id(&self) -> i32 {
        0
    }
    #[zbus(property)]
    fn icon_name(&self) -> String {
        // 装了 deb / rpm 时托盘直接用主题里的程序图标；同时给出位图，AppImage 也有图标
        crate::app::APP_ID.to_string()
    }
    #[zbus(property)]
    fn icon_pixmap(&self) -> Vec<(i32, i32, Vec<u8>)> {
        self.state.lock().map(|s| s.pixmaps.clone()).unwrap_or_default()
    }
    #[zbus(property)]
    fn overlay_icon_name(&self) -> String {
        String::new()
    }
    #[zbus(property)]
    fn attention_icon_name(&self) -> String {
        "dialog-warning".into()
    }
    #[zbus(property)]
    fn tool_tip(&self) -> (String, Vec<(i32, i32, Vec<u8>)>, String, String) {
        let s = self.state.lock().map(|s| s.clone()).unwrap_or_default();
        (String::new(), Vec::new(), s.title, s.tooltip)
    }
    #[zbus(property)]
    fn item_is_menu(&self) -> bool {
        false
    }
    #[zbus(property)]
    fn menu(&self) -> OwnedObjectPath {
        OwnedObjectPath::try_from("/MenuBar").expect("path")
    }

    fn activate(&self, _x: i32, _y: i32) {
        let _ = self.tx.send_blocking(Cmd::Show);
    }
    fn secondary_activate(&self, _x: i32, _y: i32) {
        let _ = self.tx.send_blocking(Cmd::Show);
    }
    fn context_menu(&self, _x: i32, _y: i32) {}
    fn scroll(&self, _delta: i32, _orientation: String) {}

    #[zbus(signal)]
    async fn new_tool_tip(emitter: &SignalEmitter<'_>) -> zbus::Result<()>;
    #[zbus(signal)]
    async fn new_title(emitter: &SignalEmitter<'_>) -> zbus::Result<()>;
    #[zbus(signal)]
    async fn new_status(emitter: &SignalEmitter<'_>, status: String) -> zbus::Result<()>;
}

type Props = HashMap<String, OwnedValue>;

#[derive(Type, serde::Serialize)]
struct Layout(i32, Props, Vec<OwnedValue>);

struct Menu {
    state: Arc<Mutex<TrayState>>,
    tx: async_channel::Sender<Cmd>,
}

fn ov<'a>(v: impl Into<Value<'a>>) -> OwnedValue {
    OwnedValue::try_from(v.into()).unwrap_or_else(|_| OwnedValue::from(0i32))
}

fn item_props(s: &TrayState, id: i32) -> Props {
    let mut p = Props::new();
    let Some(it) = s.items.get((id - 1).max(0) as usize).filter(|_| id >= 1) else { return p };
    match it.kind {
        Kind::Separator => {
            p.insert("type".into(), ov("separator"));
        }
        Kind::Check(on) => {
            p.insert("label".into(), ov(it.label.as_str()));
            p.insert("toggle-type".into(), ov("checkmark"));
            p.insert("toggle-state".into(), ov(if on { 1i32 } else { 0i32 }));
            p.insert("enabled".into(), ov(it.enabled));
        }
        Kind::Normal => {
            p.insert("label".into(), ov(it.label.replace('_', "__").as_str()));
            p.insert("enabled".into(), ov(it.enabled && it.cmd.is_some()));
            if !it.icon.is_empty() {
                p.insert("icon-name".into(), ov(it.icon));
            }
        }
    }
    p
}

fn child(id: i32, props: Props) -> OwnedValue {
    let built = StructureBuilder::new().add_field(id).append_field(Value::from(props)).append_field(Value::from(Vec::<Value>::new())).build();
    match built {
        Ok(s) => ov(Value::Structure(s)),
        Err(_) => ov(0i32),
    }
}

#[zbus::interface(name = "com.canonical.dbusmenu")]
impl Menu {
    #[zbus(property)]
    fn version(&self) -> u32 {
        3
    }
    #[zbus(property)]
    fn text_direction(&self) -> String {
        "ltr".into()
    }
    #[zbus(property)]
    fn status(&self) -> String {
        "normal".into()
    }
    #[zbus(property)]
    fn icon_theme_path(&self) -> Vec<String> {
        Vec::new()
    }

    fn get_layout(&self, parent_id: i32, _depth: i32, _names: Vec<String>) -> (u32, Layout) {
        let s = self.state.lock().map(|s| s.clone()).unwrap_or_default();
        if parent_id != 0 {
            return (s.revision, Layout(parent_id, item_props(&s, parent_id), Vec::new()));
        }
        let mut root = Props::new();
        root.insert("children-display".into(), ov("submenu"));
        let kids: Vec<OwnedValue> = (1..=s.items.len() as i32).map(|i| child(i, item_props(&s, i))).collect();
        (s.revision, Layout(0, root, kids))
    }

    fn get_group_properties(&self, ids: Vec<i32>, _names: Vec<String>) -> Vec<(i32, Props)> {
        let s = self.state.lock().map(|s| s.clone()).unwrap_or_default();
        let ids = if ids.is_empty() { (1..=s.items.len() as i32).collect() } else { ids };
        ids.into_iter().map(|i| (i, item_props(&s, i))).collect()
    }

    fn get_property(&self, id: i32, name: String) -> OwnedValue {
        let s = self.state.lock().map(|s| s.clone()).unwrap_or_default();
        item_props(&s, id).remove(&name).unwrap_or_else(|| ov(""))
    }

    fn event(&self, id: i32, event_id: String, _data: OwnedValue, _timestamp: u32) {
        if event_id != "clicked" {
            return;
        }
        let cmd = self.state.lock().ok().and_then(|s| s.items.get((id - 1).max(0) as usize).and_then(|i| i.cmd.clone()));
        if let Some(c) = cmd {
            let _ = self.tx.send_blocking(c);
        }
    }

    fn event_group(&self, events: Vec<(i32, String, OwnedValue, u32)>) -> Vec<i32> {
        for (id, ev, data, ts) in events {
            self.event(id, ev, data, ts);
        }
        Vec::new()
    }

    fn about_to_show(&self, _id: i32) -> bool {
        false
    }

    fn about_to_show_group(&self, _ids: Vec<i32>) -> (Vec<i32>, Vec<i32>) {
        (Vec::new(), Vec::new())
    }

    #[zbus(signal)]
    async fn layout_updated(emitter: &SignalEmitter<'_>, revision: u32, parent: i32) -> zbus::Result<()>;
}

// ---------- 托盘图标位图 ----------

/// 程序内画的托盘位图（ARGB32，网络字节序）：与品牌标同色的深色圆角方块 + 两道黄色横线，不依赖图标主题。
fn pixmap(size: i32) -> Vec<u8> {
    let mut out = Vec::with_capacity((size * size * 4) as usize);
    let s = size as f32;
    let r = s * 0.22;
    for y in 0..size {
        for x in 0..size {
            let (fx, fy) = (x as f32 + 0.5, y as f32 + 0.5);
            let pad = s * 0.08;
            let (l, t, rr, b) = (pad, pad, s - pad, s - pad);
            let cx = fx.clamp(l + r, rr - r);
            let cy = fy.clamp(t + r, b - r);
            let d = ((fx - cx).powi(2) + (fy - cy).powi(2)).sqrt();
            let inside = fx >= l && fx <= rr && fy >= t && fy <= b && d <= r;
            if !inside {
                out.extend_from_slice(&[0, 0, 0, 0]);
                continue;
            }
            let bar = |pos: f32| (fy - s * pos).abs() <= (s * 0.05).max(0.75) && fx > s * 0.26 && fx < s * 0.74;
            if bar(0.42) || bar(0.62) {
                out.extend_from_slice(&[255, 0xF2, 0xD5, 0x4A]);
            } else {
                out.extend_from_slice(&[255, 0x1D, 0x24, 0x30]);
            }
        }
    }
    out
}

// ---------- 主线程这边 ----------

fn snapshot(rev: u32) -> TrayState {
    let (line, attention) = status_line();
    TrayState {
        items: model(),
        title: "LemuniDrive".into(),
        tooltip: line,
        attention,
        pixmaps: [16, 22, 24, 32, 48].iter().map(|&s| (s, s, pixmap(s))).collect(),
        revision: rev,
    }
}

/// 启动托盘线程：检测 StatusNotifierWatcher，有就注册。设置里关掉了托盘图标时不启动。
pub fn init() {
    if !prefs::get_bool("tray_icon", true) || SHARED.with(|s| s.borrow().is_some()) {
        return;
    }
    let state_ = Arc::new(Mutex::new(snapshot(1)));
    let (cmd_tx, cmd_rx) = async_channel::unbounded::<Cmd>();
    let (up_tx, up_rx) = std::sync::mpsc::channel::<Update>();
    SHARED.with(|s| *s.borrow_mut() = Some((state_.clone(), up_tx)));
    let st = state_.clone();
    let spawned = std::thread::Builder::new().name("lemuni-tray".into()).spawn(move || {
        if serve(st, cmd_tx, up_rx).is_err() {
            AVAILABLE.store(false, Ordering::SeqCst);
        }
    });
    if spawned.is_err() {
        return;
    }
    // 汇总数据变了就刷新菜单
    state::on_changed(|| {
        refresh();
        SHARED.with(|s| s.borrow().is_some())
    });
    crate::transfers::on_change(|| {
        refresh();
        SHARED.with(|s| s.borrow().is_some())
    });
    glib::spawn_future_local(async move {
        while let Ok(cmd) = cmd_rx.recv().await {
            handle(cmd);
        }
    });
}

fn handle(cmd: Cmd) {
    match cmd {
        Cmd::Show => {
            if let Some(w) = crate::window::main() {
                w.window.set_visible(true);
                w.window.present();
            }
        }
        Cmd::Page(id, p) => crate::app::show_page(&id, p),
        Cmd::OpenPath(p) => ui::open_path(std::path::Path::new(&p)),
        Cmd::ToggleServer => {
            let on = state::with(|s| s.server.b("enabled"));
            if !on && state::with(|s| s.server.b("needs_setup")) {
                crate::app::show_page("settings", None);
                if let Some(s) = crate::window::main().and_then(|w| w.page("settings").as_settings()) {
                    s.select_tab("server");
                }
                return;
            }
            ui::spawn(async move {
                match state::api::lpatch("/server", json!({"enabled": !on})).await {
                    Ok(v) => {
                        state::with_mut(|s| s.server = v);
                        state::emit_changed();
                    }
                    Err(e) => ui::error(&e).await,
                }
            });
        }
        Cmd::CopyUrl => ui::copy_text(&crate::pages::tokens::server_url(&state::with(|s| s.server.clone()))),
        Cmd::Quit => crate::app::quit_ui(crate::window::main().and_then(|w| w.window.application()).as_ref()),
        Cmd::QuitStop => crate::app::quit_and_stop(),
    }
}

fn serve(state_: Arc<Mutex<TrayState>>, tx: async_channel::Sender<Cmd>, updates: std::sync::mpsc::Receiver<Update>) -> zbus::Result<()> {
    let conn = zbus::blocking::Connection::session()?;
    // 没有 StatusNotifierWatcher（GNOME 默认不带托盘）时不注册
    let has: bool = conn
        .call_method(Some("org.freedesktop.DBus"), "/org/freedesktop/DBus", Some("org.freedesktop.DBus"), "NameHasOwner", &("org.kde.StatusNotifierWatcher",))?
        .body()
        .deserialize()?;
    if !has {
        return Err(zbus::Error::Failure("no StatusNotifierWatcher".into()));
    }
    let name = format!("org.kde.StatusNotifierItem-{}-1", std::process::id());
    let conn = zbus::blocking::connection::Builder::session()?
        .name(name.as_str())?
        .serve_at("/StatusNotifierItem", Item { state: state_.clone(), tx: tx.clone() })?
        .serve_at("/MenuBar", Menu { state: state_.clone(), tx })?
        .build()?;
    conn.call_method(Some("org.kde.StatusNotifierWatcher"), "/StatusNotifierWatcher", Some("org.kde.StatusNotifierWatcher"), "RegisterStatusNotifierItem", &(name.as_str(),))?;
    AVAILABLE.store(true, Ordering::SeqCst);
    while let Ok(u) = updates.recv() {
        match u {
            Update::Stop => break,
            Update::Changed => {
                let (rev, status) = state_.lock().map(|s| (s.revision, if s.attention { "NeedsAttention" } else { "Active" })).unwrap_or((1, "Active"));
                if let Ok(iface) = conn.object_server().interface::<_, Menu>("/MenuBar") {
                    let _ = zbus::block_on(Menu::layout_updated(iface.signal_emitter(), rev, 0));
                }
                if let Ok(iface) = conn.object_server().interface::<_, Item>("/StatusNotifierItem") {
                    let _ = zbus::block_on(Item::new_tool_tip(iface.signal_emitter()));
                    let _ = zbus::block_on(Item::new_title(iface.signal_emitter()));
                    let _ = zbus::block_on(Item::new_status(iface.signal_emitter(), status.into()));
                }
            }
        }
    }
    AVAILABLE.store(false, Ordering::SeqCst);
    Ok(())
}

/// 状态变了（任务、对外服务、挂载）：更新菜单与提示。
pub fn refresh() {
    let shared = SHARED.with(|s| s.borrow().clone());
    let Some((st, tx)) = shared else { return };
    let rev = st.lock().map(|s| s.revision + 1).unwrap_or(1);
    let snap = snapshot(rev);
    if let Ok(mut s) = st.lock() {
        *s = snap;
    }
    let _ = tx.send(Update::Changed);
}

pub fn shutdown() {
    let shared = SHARED.with(|s| s.borrow_mut().take());
    if let Some((_, tx)) = shared {
        let _ = tx.send(Update::Stop);
    }
}
