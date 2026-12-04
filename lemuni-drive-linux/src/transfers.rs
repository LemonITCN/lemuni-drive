//! 界面里进行的上传下载（拖进窗口的文件与文件夹、「管理服务器」模式下的下载到本机）。
//! 本机模式的「下载到本机」走守护进程的 download 传输任务（界面关掉也会继续），不在这里。
//! 大文件（≥ 32 MB）走断点续传（/uploads），取消时删除服务端会话，正式路径上不留半个文件。
//! 每个任务一个后台线程，进度经通道回到主线程；传输页与侧栏徽标订阅变化。

use std::cell::RefCell;
use std::path::{Path, PathBuf};
use std::rc::Rc;
use std::time::Instant;

use lemuni_kit::fmt;
use lemuni_kit::http::{Cancel, Client, Error};
use lemuni_kit::paths;
use serde_json::{json, Value};

use crate::state;
use crate::ui;

const RESUMABLE_FROM: u64 = 32 << 20;

#[derive(Clone)]
pub struct Job {
    pub id: String,
    pub kind: &'static str,
    pub name: String,
    /// 上传：目标目录；下载：源路径。
    pub remote: String,
    pub local: PathBuf,
    pub total: i64,
    pub done: i64,
    pub files_total: i64,
    pub files_done: i64,
    pub state: &'static str,
    pub error: String,
    pub created: i64,
    pub finished: i64,
    pub speed: f64,
    cancel: Cancel,
    last: Option<(Instant, i64)>,
}

impl Job {
    /// 与 /tasks 的任务同一个形状，传输页一起显示。
    pub fn json(&self) -> Value {
        let (src, dst) = if self.kind == "upload" {
            (self.local.display().to_string(), paths::join(&self.remote, &self.name))
        } else {
            (self.remote.clone(), self.local.display().to_string())
        };
        json!({
            "id": self.id, "local": true, "state": self.state, "error": self.error,
            "bytes_done": self.done, "bytes_total": self.total, "files_done": self.files_done, "files_total": self.files_total,
            "speed": self.speed, "created": fmt::rfc3339(self.created),
            "finished": if self.finished > 0 { fmt::rfc3339(self.finished) } else { String::new() },
            "spec": {"kind": self.kind, "src": src, "dst": dst},
        })
    }
}

enum Msg {
    Progress { id: String, done: i64, total: i64, files_done: i64 },
    Done { id: String, result: Result<(), Error> },
}

type Listener = Rc<dyn Fn() -> bool>;

thread_local! {
    static JOBS: RefCell<Vec<Job>> = const { RefCell::new(Vec::new()) };
    static LISTENERS: RefCell<Vec<Listener>> = const { RefCell::new(Vec::new()) };
    static TX: RefCell<Option<async_channel::Sender<Msg>>> = const { RefCell::new(None) };
    static AFTER: RefCell<Vec<(String, Rc<dyn Fn()>)>> = const { RefCell::new(Vec::new()) };
}

pub fn jobs() -> Vec<Job> {
    JOBS.with(|j| j.borrow().clone())
}

pub fn active_count() -> usize {
    JOBS.with(|j| j.borrow().iter().filter(|x| x.state == "running").count())
}

pub fn on_change(f: impl Fn() -> bool + 'static) {
    LISTENERS.with(|l| l.borrow_mut().push(Rc::new(f)));
}

fn changed() {
    let list: Vec<Listener> = LISTENERS.with(|l| l.borrow().clone());
    let mut dead = Vec::new();
    for f in &list {
        if !f() {
            dead.push(f.clone());
        }
    }
    LISTENERS.with(|l| l.borrow_mut().retain(|x| !dead.iter().any(|d| Rc::ptr_eq(x, d))));
    state::emit_changed();
}

fn sender() -> async_channel::Sender<Msg> {
    if let Some(tx) = TX.with(|t| t.borrow().clone()) {
        return tx;
    }
    let (tx, rx) = async_channel::unbounded::<Msg>();
    TX.with(|t| *t.borrow_mut() = Some(tx.clone()));
    ui::spawn(async move {
        while let Ok(m) = rx.recv().await {
            match m {
                Msg::Progress { id, done, total, files_done } => {
                    JOBS.with(|j| {
                        if let Some(x) = j.borrow_mut().iter_mut().find(|x| x.id == id) {
                            let now = Instant::now();
                            if let Some((t, d)) = x.last {
                                let dt = now.duration_since(t).as_secs_f64();
                                if dt >= 0.5 {
                                    let inst = (done - d) as f64 / dt;
                                    x.speed = if x.speed > 0.0 { x.speed * 0.6 + inst * 0.4 } else { inst };
                                    x.last = Some((now, done));
                                }
                            } else {
                                x.last = Some((now, done));
                            }
                            x.done = done;
                            if total >= 0 {
                                x.total = total;
                            }
                            x.files_done = files_done;
                        }
                    });
                    changed();
                }
                Msg::Done { id, result } => {
                    JOBS.with(|j| {
                        if let Some(x) = j.borrow_mut().iter_mut().find(|x| x.id == id) {
                            x.finished = fmt::now();
                            x.speed = 0.0;
                            match &result {
                                Ok(()) => {
                                    x.state = "done";
                                    x.done = x.total.max(x.done);
                                    x.files_done = x.files_total;
                                }
                                Err(e) if e.is_cancelled() => x.state = "canceled",
                                Err(e) => {
                                    x.state = "failed";
                                    x.error = e.text();
                                }
                            }
                        }
                    });
                    let after: Vec<Rc<dyn Fn()>> = AFTER.with(|a| {
                        let mut a = a.borrow_mut();
                        let (hit, rest): (Vec<_>, Vec<_>) = a.drain(..).partition(|(i, _)| *i == id);
                        *a = rest;
                        hit.into_iter().map(|(_, f)| f).collect()
                    });
                    for f in after {
                        f();
                    }
                    changed();
                }
            }
        }
    });
    tx
}

fn new_id() -> String {
    use std::sync::atomic::{AtomicU64, Ordering};
    static N: AtomicU64 = AtomicU64::new(1);
    format!("local-{}-{}", std::process::id(), N.fetch_add(1, Ordering::SeqCst))
}

fn add(job: Job, after: Option<Rc<dyn Fn()>>) {
    if let Some(f) = after {
        AFTER.with(|a| a.borrow_mut().push((job.id.clone(), f)));
    }
    JOBS.with(|j| j.borrow_mut().insert(0, job));
    changed();
}

/// 本机文件或文件夹上传到统一路径的目录 dir。conflict：error / overwrite / rename。
pub fn upload(files: Vec<PathBuf>, dir: &str, conflict: &str, after: impl Fn() + 'static) {
    let after: Rc<dyn Fn()> = Rc::new(after);
    for f in files {
        let name = f.file_name().map(|n| n.to_string_lossy().to_string()).unwrap_or_default();
        if name.is_empty() {
            continue;
        }
        let (total, count) = measure(&f);
        let job = Job {
            id: new_id(),
            kind: "upload",
            name: name.clone(),
            remote: dir.to_string(),
            local: f.clone(),
            total,
            done: 0,
            files_total: count,
            files_done: 0,
            state: "running",
            error: String::new(),
            created: fmt::now(),
            finished: 0,
            speed: 0.0,
            cancel: Cancel::new(),
            last: None,
        };
        let (id, cancel, client, tx) = (job.id.clone(), job.cancel.clone(), state::api(), sender());
        let (dir, conflict) = (dir.to_string(), conflict.to_string());
        add(job, Some(after.clone()));
        std::thread::spawn(move || {
            let mut files_done = 0i64;
            let mut base = 0i64;
            let result = upload_entry(&client, &f, &dir, &name, &conflict, &cancel, &mut |done, files| {
                let _ = tx.send_blocking(Msg::Progress { id: id.clone(), done, total: -1, files_done: files });
            }, &mut files_done, &mut base);
            let _ = tx.send_blocking(Msg::Done { id, result });
        });
    }
}

/// 大小与文件数（文件夹递归；符号链接不跟随）。
fn measure(p: &Path) -> (i64, i64) {
    let Ok(m) = std::fs::symlink_metadata(p) else { return (0, 0) };
    if m.is_file() {
        return (m.len() as i64, 1);
    }
    if !m.is_dir() {
        return (0, 0);
    }
    let (mut size, mut n) = (0, 0);
    if let Ok(rd) = std::fs::read_dir(p) {
        for e in rd.flatten() {
            let (s, c) = measure(&e.path());
            size += s;
            n += c;
        }
    }
    (size, n)
}

fn mod_time(p: &Path) -> Option<String> {
    let t = std::fs::metadata(p).ok()?.modified().ok()?;
    let secs = t.duration_since(std::time::UNIX_EPOCH).ok()?.as_secs() as i64;
    Some(fmt::rfc3339(secs))
}

/// 上传一项（文件或文件夹）到 dir/name。进度回调：(全部已完成字节, 已完成文件数)。
fn upload_entry(
    c: &Client,
    local: &Path,
    dir: &str,
    name: &str,
    conflict: &str,
    cancel: &Cancel,
    progress: &mut dyn FnMut(i64, i64),
    files_done: &mut i64,
    base: &mut i64,
) -> Result<(), Error> {
    if cancel.is_cancelled() {
        return Err(Error::Cancelled);
    }
    let meta = std::fs::symlink_metadata(local).map_err(|e| Error::Channel(e.to_string()))?;
    if meta.is_dir() {
        // 目录：先建目标目录（同名时按冲突策略），再逐个上传子项
        let mut target = paths::join(dir, name);
        match c.post("/fs/mkdir", json!({"path": target})) {
            Ok(_) => {}
            Err(e) if e.is_conflict() && conflict == "overwrite" => {}
            Err(e) if e.is_conflict() && conflict == "rename" => {
                let mut ok = false;
                for i in 2..100 {
                    target = paths::join(dir, &format!("{name} ({i})"));
                    match c.post("/fs/mkdir", json!({"path": target})) {
                        Ok(_) => {
                            ok = true;
                            break;
                        }
                        Err(e) if e.is_conflict() => continue,
                        Err(e) => return Err(e),
                    }
                }
                if !ok {
                    return Err(e);
                }
            }
            Err(e) => return Err(e),
        }
        let mut kids: Vec<PathBuf> = std::fs::read_dir(local).map_err(|e| Error::Channel(e.to_string()))?.flatten().map(|e| e.path()).collect();
        kids.sort();
        for k in kids {
            let n = k.file_name().map(|n| n.to_string_lossy().to_string()).unwrap_or_default();
            upload_entry(c, &k, &target, &n, "overwrite", cancel, progress, files_done, base)?;
        }
        return Ok(());
    }
    if !meta.is_file() {
        return Ok(());
    }
    let dest = paths::join(dir, name);
    let start = *base;
    let fd = *files_done;
    let mut p = |d: i64, _t: i64| progress(start + d, fd);
    let size = meta.len();
    if size >= RESUMABLE_FROM {
        c.resumable_upload(local, &dest, conflict, mod_time(local), Some(cancel), &mut p)?;
    } else {
        c.upload(local, &dest, conflict, mod_time(local), Some(cancel), &mut p)?;
    }
    *base += size as i64;
    *files_done += 1;
    progress(*base, *files_done);
    Ok(())
}

/// 不经守护进程任务的下载（「管理服务器」模式下的「下载到本机」、预览）。
pub fn download(remote: &str, size: i64, to: PathBuf, after: impl Fn(Result<PathBuf, String>) + 'static) {
    let name = paths::base(remote);
    let job = Job {
        id: new_id(),
        kind: "download",
        name,
        remote: remote.to_string(),
        local: to.clone(),
        total: size,
        done: 0,
        files_total: 1,
        files_done: 0,
        state: "running",
        error: String::new(),
        created: fmt::now(),
        finished: 0,
        speed: 0.0,
        cancel: Cancel::new(),
        last: None,
    };
    let (id, cancel, client, tx) = (job.id.clone(), job.cancel.clone(), state::api(), sender());
    let id2 = id.clone();
    let to2 = to.clone();
    add(
        job,
        Some(Rc::new(move || {
            let r = JOBS.with(|j| j.borrow().iter().find(|x| x.id == id2).map(|x| (x.state, x.error.clone())));
            match r {
                Some(("done", _)) => after(Ok(to2.clone())),
                Some((_, e)) => after(Err(e)),
                None => after(Err(String::new())),
            }
        })),
    );
    let remote = remote.to_string();
    std::thread::spawn(move || {
        let id3 = id.clone();
        let result = client.download(&remote, &to, Some(&cancel), &mut |d, t| {
            let _ = tx.send_blocking(Msg::Progress { id: id3.clone(), done: d, total: t, files_done: 0 });
        });
        let _ = tx.send_blocking(Msg::Done { id, result });
    });
}

pub fn cancel(id: &str) {
    JOBS.with(|j| {
        if let Some(x) = j.borrow().iter().find(|x| x.id == id) {
            x.cancel.cancel();
        }
    });
}

pub fn clear_finished() {
    JOBS.with(|j| j.borrow_mut().retain(|x| x.state == "running"));
    changed();
}

/// 自测：放进一项不真正传输的界面传输（只用于画进度）。
pub fn inject_demo(name: &str, remote: &str, local: &str, total: i64, done: i64) {
    add(
        Job {
            id: new_id(),
            kind: "upload",
            name: name.into(),
            remote: remote.into(),
            local: PathBuf::from(local),
            total,
            done,
            files_total: 1,
            files_done: 0,
            state: "running",
            error: String::new(),
            created: fmt::now(),
            finished: 0,
            speed: 12_400_000.0,
            cancel: Cancel::new(),
            last: None,
        },
        None,
    );
}
