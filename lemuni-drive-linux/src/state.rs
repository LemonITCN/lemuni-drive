//! 全局状态：本机控制通道、握手结果、事件流、「管理服务器」模式、侧栏与托盘要用的汇总数据；
//! 以及把阻塞的通道调用放到后台线程执行的异步包装（`api`）。全部只在 GTK 主线程上使用。

use std::cell::RefCell;
use std::collections::BTreeMap;
use std::path::PathBuf;
use std::rc::Rc;
use std::time::Duration;

use gtk::glib;
use lemuni_kit::daemon::{self, Hello};
use lemuni_kit::http::{Client, Error};
use lemuni_kit::sse::EventStream;
use lemuni_kit::JsonExt;
use serde_json::Value;

pub struct State {
    pub data_dir: PathBuf,
    pub core: Option<PathBuf>,
    pub local: Client,
    /// 「管理服务器」模式下当前管理的远程服务器（spec §11）。
    pub managing: Option<Value>,
    pub hello: Option<Hello>,
    pub info: Value,
    pub connected: bool,
    /// 握手结果要求重启守护进程（版本不同但兼容）：横条提示。
    pub needs_restart: bool,
    /// 后台服务发现的客户端新版本（update.available 事件或 /client/update），主窗口顶部横条提示；点过「查看」后不再提示同一版本。
    pub update_version: Option<String>,
    update_seen: Option<String>,
    pub root_entries: Vec<Value>,
    pub running: BTreeMap<String, Value>,
    /// 刚结束的任务与结束时间（挡住 5 秒内晚到的进度事件；重试沿用同一 ID，所以只挡一小段时间）。
    pub finished: BTreeMap<String, std::time::Instant>,
    pub server: Value,
    pub mounts: Vec<Value>,
    pub drivers: Vec<Value>,
    pub selftest: bool,
    /// 侧栏存储卡片的容量（GET /quota）与账号型存储的桶数，按存储名；第二项是取得的时间
    pub quotas: std::collections::HashMap<String, (Value, i64)>,
    pub buckets: std::collections::HashMap<String, (usize, i64)>,
    stream: Option<EventStream>,
}

type Listener = Rc<dyn Fn(&str, &Value) -> bool>;
type Changed = Rc<dyn Fn() -> bool>;

thread_local! {
    static STATE: RefCell<Option<State>> = const { RefCell::new(None) };
    static EVENTS: RefCell<Vec<Listener>> = const { RefCell::new(Vec::new()) };
    static CHANGED: RefCell<Vec<Changed>> = const { RefCell::new(Vec::new()) };
}

pub fn user_agent() -> String {
    format!("LemuniDrive-Linux/{}", lemuni_kit::VERSION)
}

fn make_client(data: &std::path::Path) -> Client {
    Client::new(daemon::socket_path(data), &user_agent())
}

pub fn init(data_dir: PathBuf, selftest: bool) {
    // 后台预先探测内嵌登录页辅助程序（登录时才用到）
    crate::login::prewarm();
    let local = make_client(&data_dir);
    STATE.with(|s| {
        *s.borrow_mut() = Some(State {
            data_dir,
            core: daemon::core_path(),
            local,
            managing: None,
            hello: None,
            info: Value::Null,
            connected: false,
            needs_restart: false,
            update_version: None,
            update_seen: None,
            root_entries: Vec::new(),
            running: BTreeMap::new(),
            finished: BTreeMap::new(),
            server: Value::Null,
            mounts: Vec::new(),
            drivers: Vec::new(),
            selftest,
            quotas: Default::default(),
            buckets: Default::default(),
            stream: None,
        })
    });
}

/// 读状态（闭包里不要再调用会改状态的函数）。
pub fn with<R>(f: impl FnOnce(&State) -> R) -> R {
    STATE.with(|s| f(s.borrow().as_ref().expect("state initialised")))
}

pub fn with_mut<R>(f: impl FnOnce(&mut State) -> R) -> R {
    STATE.with(|s| f(s.borrow_mut().as_mut().expect("state initialised")))
}

pub fn local() -> Client {
    with(|s| s.local.clone())
}

/// 当前页面数据的来源：本机，或经 /remotes/{id}/proxy 转发的服务器。
pub fn api() -> Client {
    with(|s| match &s.managing {
        Some(m) => s.local.proxied(m.i("id")),
        None => s.local.clone(),
    })
}

pub fn is_managing() -> bool {
    with(|s| s.managing.is_some())
}

pub fn selftest() -> bool {
    with(|s| s.selftest)
}

pub fn data_dir() -> PathBuf {
    with(|s| s.data_dir.clone())
}

pub fn core() -> Option<PathBuf> {
    with(|s| s.core.clone())
}

pub fn manage(remote: Option<Value>) {
    with_mut(|s| s.managing = remote);
    emit_changed();
}

pub fn has(feature: &str) -> bool {
    with(|s| match &s.hello {
        Some(h) => {
            let f = h.features();
            f.is_empty() || f.iter().any(|x| x == feature)
        }
        None => true,
    })
}

/// 当前身份是否管理员（本机所有者一律是）。
pub fn is_admin() -> bool {
    with(|s| s.info.at("user").b("is_admin") || s.info.b("local_owner"))
}

pub fn is_local_owner() -> bool {
    with(|s| s.managing.is_none() && s.info.b("local_owner"))
}

pub fn drivers() -> Vec<Value> {
    with(|s| s.drivers.clone())
}

pub fn driver(id: &str) -> Option<Value> {
    with(|s| s.drivers.iter().find(|d| d.s("id") == id).cloned())
}

/// 需要重新登录的存储数量（托盘状态行）。
pub fn auth_expired_count() -> usize {
    with(|s| s.root_entries.iter().filter(|e| matches!(e.s("status").as_str(), "auth_expired" | "needs_login")).count())
}

// ---------- 观察者 ----------

/// 订阅事件（类型, 数据）；回调返回 false 时取消订阅。
pub fn on_event(f: impl Fn(&str, &Value) -> bool + 'static) {
    EVENTS.with(|l| l.borrow_mut().push(Rc::new(f)));
}

/// 订阅汇总数据变化（连接状态、管理模式、存储列表、任务数）。
pub fn on_changed(f: impl Fn() -> bool + 'static) {
    CHANGED.with(|l| l.borrow_mut().push(Rc::new(f)));
}

pub fn emit_changed() {
    let list: Vec<Changed> = CHANGED.with(|l| l.borrow().clone());
    let mut dead = Vec::new();
    for f in &list {
        if !f() {
            dead.push(f.clone());
        }
    }
    if !dead.is_empty() {
        CHANGED.with(|l| l.borrow_mut().retain(|x| !dead.iter().any(|d| Rc::ptr_eq(x, d))));
    }
}

fn emit_event(t: &str, d: &Value) {
    let list: Vec<Listener> = EVENTS.with(|l| l.borrow().clone());
    let mut dead = Vec::new();
    for f in &list {
        if !f(t, d) {
            dead.push(f.clone());
        }
    }
    if !dead.is_empty() {
        EVENTS.with(|l| l.borrow_mut().retain(|x| !dead.iter().any(|d| Rc::ptr_eq(x, d))));
    }
}

// ---------- 事件流 ----------

enum Msg {
    Event(String, Value),
    State(bool),
}

pub fn start_events() {
    stop_events();
    let (tx, rx) = async_channel::unbounded::<Msg>();
    let tx2 = tx.clone();
    let stream = EventStream::start(
        local(),
        move |t, d| {
            let _ = tx.send_blocking(Msg::Event(t, d));
        },
        move |up| {
            let _ = tx2.send_blocking(Msg::State(up));
        },
    );
    with_mut(|s| s.stream = Some(stream));
    glib::spawn_future_local(async move {
        while let Ok(m) = rx.recv().await {
            match m {
                Msg::Event(t, d) => dispatch(&t, &d),
                Msg::State(up) => set_connected(up),
            }
        }
    });
}

pub fn stop_events() {
    let s = with_mut(|s| s.stream.take());
    if let Some(s) = s {
        s.stop();
    }
}

fn set_connected(up: bool) {
    let was = with(|s| s.connected);
    with_mut(|s| s.connected = up);
    if up && !was {
        // 重连成功后全量刷新（desktop.md §3「断线」）
        glib::spawn_future_local(refresh_summary());
        if let Some(w) = crate::window::main() {
            w.reload_current();
        }
    }
    if up != was {
        emit_changed();
    }
}

fn dispatch(t: &str, d: &Value) {
    match t {
        "task.progress" => {
            let id = d.s("id");
            // 刚结束的任务：旧版守护进程的最后一条进度可能晚于 task.done 到达，忽略，否则浮层留下一条不动的条目
            let late = with(|s| s.finished.get(&id).is_some_and(|at| at.elapsed() < Duration::from_secs(5)));
            if !late {
                let has_spec = with_mut(|s| {
                    let e = s.running.entry(id.clone()).or_insert_with(|| serde_json::json!({"id": id}));
                    if let (Some(o), Some(n)) = (e.as_object_mut(), d.as_object()) {
                        for (k, v) in n {
                            o.insert(k.clone(), v.clone());
                        }
                    }
                    e.get("spec").is_some_and(|v| !v.is_null())
                });
                // 旧版守护进程的进度事件不带 spec：取完整任务，标题才显示得出来
                if !has_spec {
                    glib::spawn_future_local(async {
                        refresh_running().await;
                        emit_changed();
                    });
                }
            }
        }
        "task.done" => {
            let id = d.s("id");
            with_mut(|s| {
                s.running.remove(&id);
                if s.finished.len() > 500 {
                    s.finished.clear();
                }
                s.finished.insert(id, std::time::Instant::now());
            });
            glib::spawn_future_local(async {
                refresh_running().await;
                emit_changed();
            });
        }
        "storage.status" => {
            glib::spawn_future_local(refresh_root());
        }
        "fs.changed" if lemuni_kit::paths::components(&d.s("path")).len() <= 1 => {
            glib::spawn_future_local(refresh_root());
        }
        "mount.status" => {
            glib::spawn_future_local(refresh_mounts());
        }
        "server.status" => {
            glib::spawn_future_local(refresh_server());
        }
        "update.available" => {
            let v = d.s("latest");
            let show = d.b("available") && !v.is_empty() && with(|s| s.update_seen.as_deref() != Some(v.as_str()) && s.managing.is_none());
            if show {
                with_mut(|s| s.update_version = Some(v));
                emit_changed();
            }
        }
        _ => {}
    }
    emit_event(t, d);
    if t.starts_with("task.") || matches!(t, "storage.status" | "mount.status" | "server.status") {
        emit_changed();
    }
}

// ---------- 客户端更新 ----------

/// 记下 /client/update 的结果（有可以安装的新版本时横条提示）。
pub fn note_update(u: &Value) {
    let v = if u.b("available") && u.b("can_install") { u.s("latest") } else { String::new() };
    let next = with(|s| if v.is_empty() || s.update_seen.as_deref() == Some(v.as_str()) || s.managing.is_some() { None } else { Some(v.clone()) });
    if with(|s| s.update_version != next) {
        with_mut(|s| s.update_version = next);
        emit_changed();
    }
}

/// 用户已经看过这个版本的提示。
pub fn dismiss_update() {
    with_mut(|s| s.update_seen = s.update_version.take());
    emit_changed();
}

pub async fn refresh_update() {
    let q: api::Q = match std::env::var("APPIMAGE") {
        Ok(a) if !a.is_empty() => vec![("appimage", Some(a))],
        _ => vec![],
    };
    if let Ok(u) = api::lget("/client/update", q).await {
        note_update(&u);
    }
}

// ---------- 汇总数据 ----------

pub async fn refresh_summary() {
    refresh_root().await;
    refresh_running().await;
    refresh_server().await;
    refresh_mounts().await;
    if let Ok(i) = api::get("/info", vec![]).await {
        with_mut(|s| s.info = i);
    }
    if with(|s| s.drivers.is_empty()) {
        load_drivers().await;
    }
    emit_changed();
}

pub async fn load_drivers() {
    if let Ok(r) = api::get("/drivers", vec![]).await {
        with_mut(|s| s.drivers = r.items());
    }
}

pub async fn refresh_root() {
    if let Ok(r) = api::get("/fs/list", vec![("path", Some("/".into()))]).await {
        with_mut(|s| s.root_entries = r.items());
        emit_changed();
        glib::spawn_future_local(refresh_extras(false));
    }
}

/// 根目录里的一项（存储或远程服务器）。
pub fn root_entry(name: &str) -> Option<Value> {
    with(|s| s.root_entries.iter().find(|e| e.s("name") == name).cloned())
}

/// 根目录下全部名字（存储与远程服务器），按根目录顺序。
pub fn root_names() -> Vec<String> {
    with(|s| s.root_entries.iter().map(|e| e.s("name")).collect())
}

/// 这个统一路径所在的存储是否账号型（第一层是存储桶）。
pub fn is_account_storage(name: &str) -> bool {
    root_entry(name).is_some_and(|e| lemuni_kit::browse::is_account_driver(&e.s("driver")))
}

pub fn quota_of(name: &str) -> Option<Value> {
    with(|s| s.quotas.get(name).map(|(v, _)| v.clone()))
}

pub fn bucket_count(name: &str) -> Option<usize> {
    with(|s| s.buckets.get(name).map(|(n, _)| *n))
}

/// 侧栏卡片要的额外信息：每个可用存储的容量、账号型存储的桶数（一分钟内取过的不重取；force 时全部重取）。
pub async fn refresh_extras(force: bool) {
    let now = lemuni_kit::fmt::now();
    let list: Vec<Value> = with(|s| s.root_entries.clone());
    let mut changed = false;
    for e in list {
        if e.s("kind") != "storage" || matches!(e.s("status").as_str(), "auth_expired" | "needs_login" | "error" | "disabled") {
            continue;
        }
        let name = e.s("name");
        if lemuni_kit::browse::is_account_driver(&e.s("driver")) {
            let fresh = with(|s| s.buckets.get(&name).is_some_and(|(_, t)| now - t < 60));
            if fresh && !force {
                continue;
            }
            if let Ok(r) = api::get("/fs/list", vec![("path", Some(format!("/{name}"))), ("limit", Some("1000".into()))]).await {
                let n = r.items().len();
                with_mut(|s| s.buckets.insert(name.clone(), (n, now)));
                changed = true;
            }
            continue;
        }
        let fresh = with(|s| s.quotas.get(&name).is_some_and(|(_, t)| now - t < 60));
        if fresh && !force {
            continue;
        }
        let q = api::get("/quota", vec![("path", Some(format!("/{name}")))]).await.unwrap_or(Value::Null);
        with_mut(|s| s.quotas.insert(name.clone(), (q, now)));
        changed = true;
    }
    if changed {
        emit_changed();
    }
}

/// 每个存储上次打开的目录（docs/design.md §4：点侧栏的存储回到这里，不是根目录）。
pub fn last_dir(storage: &str) -> String {
    let root = format!("/{storage}");
    lemuni_kit::prefs::get("last_dir")
        .and_then(|v| v.get(storage).and_then(|p| p.as_str()).map(String::from))
        .filter(|p| *p == root || p.starts_with(&format!("{root}/")))
        .unwrap_or(root)
}

pub fn set_last_dir(path: &str) {
    let top = lemuni_kit::browse::storage_of(path);
    if top.is_empty() {
        return;
    }
    let mut m = lemuni_kit::prefs::get("last_dir").and_then(|v| v.as_object().cloned()).unwrap_or_default();
    if m.get(&top).and_then(|v| v.as_str()) == Some(path) {
        return;
    }
    m.insert(top, Value::String(path.to_string()));
    lemuni_kit::prefs::set("last_dir", Value::Object(m));
}

pub async fn refresh_running() {
    if let Ok(r) = api::lget("/tasks", vec![("limit", Some("200".into()))]).await {
        let mut m = BTreeMap::new();
        for t in r.items() {
            if matches!(t.s("state").as_str(), "running" | "queued") {
                m.insert(t.s("id"), t);
            }
        }
        with_mut(|s| s.running = m);
    }
}

pub async fn refresh_server() {
    if let Ok(v) = api::lget("/server", vec![]).await {
        with_mut(|s| s.server = v);
        emit_changed();
    }
}

pub async fn refresh_mounts() {
    if !has("mounts") {
        return;
    }
    if let Ok(m) = api::lget("/mounts", vec![]).await {
        with_mut(|s| s.mounts = m.items());
        emit_changed();
    }
}

/// 后台线程执行的通道调用。
pub mod api {
    use super::*;
    use lemuni_kit::http::Result;

    pub type Q = Vec<(&'static str, Option<String>)>;

    /// 把阻塞调用放到线程池执行，结果回到主线程。
    pub async fn run<T: Send + 'static>(c: Client, f: impl FnOnce(&Client) -> Result<T> + Send + 'static) -> Result<T> {
        match gtk::gio::spawn_blocking(move || f(&c)).await {
            Ok(r) => r,
            Err(_) => Err(Error::Channel("worker panicked".into())),
        }
    }

    pub async fn call_with(c: Client, method: &'static str, path: String, q: Q, body: Option<Value>, secs: u64) -> Result<Value> {
        run(c, move |c| c.call(method, &path, &q, body, Duration::from_secs(secs))).await
    }

    pub async fn get(path: &str, q: Q) -> Result<Value> {
        call_with(api(), "GET", path.into(), q, None, 60).await
    }
    pub async fn get_t(path: &str, q: Q, secs: u64) -> Result<Value> {
        call_with(api(), "GET", path.into(), q, None, secs).await
    }
    pub async fn post(path: &str, body: Value) -> Result<Value> {
        call_with(api(), "POST", path.into(), vec![], Some(body), 60).await
    }
    pub async fn post_t(path: &str, body: Value, secs: u64) -> Result<Value> {
        call_with(api(), "POST", path.into(), vec![], Some(body), secs).await
    }
    pub async fn patch(path: &str, body: Value) -> Result<Value> {
        call_with(api(), "PATCH", path.into(), vec![], Some(body), 60).await
    }
    pub async fn put(path: &str, body: Value) -> Result<Value> {
        call_with(api(), "PUT", path.into(), vec![], Some(body), 60).await
    }
    pub async fn delete(path: &str, q: Q) -> Result<Value> {
        call_with(api(), "DELETE", path.into(), q, None, 60).await
    }

    // 本机（不经管理代理）：传输任务、挂载、Web 端、远程服务器、升级、守护进程。
    pub async fn lget(path: &str, q: Q) -> Result<Value> {
        call_with(local(), "GET", path.into(), q, None, 60).await
    }
    pub async fn lpost(path: &str, body: Value) -> Result<Value> {
        call_with(local(), "POST", path.into(), vec![], Some(body), 60).await
    }
    pub async fn lpost_t(path: &str, body: Value, secs: u64) -> Result<Value> {
        call_with(local(), "POST", path.into(), vec![], Some(body), secs).await
    }
    pub async fn lpatch(path: &str, body: Value) -> Result<Value> {
        call_with(local(), "PATCH", path.into(), vec![], Some(body), 60).await
    }
    pub async fn ldelete(path: &str, q: Q) -> Result<Value> {
        call_with(local(), "DELETE", path.into(), q, None, 60).await
    }

    pub fn enc(s: &str) -> String {
        lemuni_kit::http::encode(s)
    }
}
