//! 复制、剪切、粘贴（docs/design.md §7）。
//!
//! - Ctrl+C：系统剪贴板放自定义内容提供者 [`LazyFiles`]：应用私有类型（统一路径，`browse::MIME_PATHS`）、
//!   纯文本（统一路径），以及 text/uri-list 与 x-special/gnome-copied-files。后两种是延迟提供的：
//!   复制时什么都不下载，文件管理器真正粘贴、来要这两种数据时才把条目下载到缓存目录，下载完再把本机地址交过去
//!   （本机模式用 download 传输任务，进度在「传输」与浮层里）。同一次复制只下载一次，之后再粘贴直接给缓存里的副本。
//!   这两种类型不列入「可保存的类型」，剪贴板管理器保存剪贴板时不会因此触发下载；另带 x-kde-passwordManagerHint=secret，
//!   让 Klipper 等剪贴板历史不在复制时来读。
//! - Ctrl+X：只放私有类型与纯文本（剪切只在应用内有效，文件管理器那边只能复制，源不会被删除）。
//! - Ctrl+V：剪贴板里有统一路径时调 /fs/copy（剪切为 /fs/move，跨存储内核自动转传输任务）；
//!   否则读文件管理器放的 text/uri-list / x-special/gnome-copied-files / 纯文本路径，作为上传；
//!   纯文本里是网盘分享链接时打开「打开分享链接」对话框（shareopen.rs）。
//! - 同名冲突：替换 / 保留两者 / 跳过，可勾选「对其余项同样处理」。

use std::cell::{OnceCell, RefCell};
use std::future::Future;
use std::path::PathBuf;
use std::pin::Pin;
use std::rc::{Rc, Weak};
use std::time::Duration;

use gtk::gdk::subclass::prelude::*;
use gtk::prelude::*;
use gtk::{gdk, gio, glib};
use lemuni_kit::browse::{self, MIME_PATHS};
use lemuni_kit::{tr, tr_args, JsonExt};
use serde_json::{json, Value};

use crate::pages::pane::Pane;
use crate::state::{self, api};
use crate::ui;

const URI_LIST: &str = "text/uri-list";
const GNOME_COPIED: &str = "x-special/gnome-copied-files";
/// KDE 约定（Klipper 与多数剪贴板历史扩展遵守）：值为 secret 时不读取、不记录内容，
/// 否则它们一复制就来要 text/uri-list，下载在复制时就开始了。
const SECRET_HINT: &str = "x-kde-passwordManagerHint";

fn clipboard() -> Option<gdk::Clipboard> {
    gdk::Display::default().map(|d| d.clipboard())
}

/// 剪切用的内容：私有类型 + 纯文本，不给文件管理器文件。
fn cut_provider(paths_text: &str, plain: &str) -> gdk::ContentProvider {
    gdk::ContentProvider::new_union(&[
        gdk::ContentProvider::for_bytes(MIME_PATHS, &glib::Bytes::from(paths_text.as_bytes())),
        gdk::ContentProvider::for_value(&plain.to_value()),
    ])
}

/// 缓存目录：~/.cache/lemuni-drive/clipboard/<时间戳>/。每次准备前清掉一天前的旧目录。
fn cache_dir() -> PathBuf {
    let base = std::env::var("XDG_CACHE_HOME").ok().filter(|x| x.starts_with('/')).map(PathBuf::from).unwrap_or_else(|| lemuni_kit::daemon::home().join(".cache"));
    base.join("lemuni-drive").join("clipboard")
}

fn sweep_old() {
    let Ok(rd) = std::fs::read_dir(cache_dir()) else {
        return;
    };
    for e in rd.flatten() {
        let old = e.metadata().and_then(|m| m.modified()).ok().and_then(|t| t.elapsed().ok()).is_some_and(|d| d > Duration::from_secs(86400));
        if old {
            let _ = std::fs::remove_dir_all(e.path());
        }
    }
}

/// 一次复制的内容与「为文件管理器准备本机副本」的状态。
struct Copied {
    list: Vec<Value>,
    paths_text: String,
    plain: String,
    pane: Weak<Pane>,
    prep: RefCell<Prep>,
}

enum Prep {
    Idle,
    /// 正在下载；同时来要数据的请求在这里排队，下载完一起拿结果
    Running(Vec<async_channel::Sender<Result<Vec<PathBuf>, String>>>),
    Done(Vec<PathBuf>),
}

impl Copied {
    fn flash(&self, t: &str) {
        if let Some(p) = self.pane.upgrade() {
            p.flash(t);
        }
    }

    /// 本机副本：第一次被要时下载，之后直接返回；失败后下一次粘贴会重试。
    async fn files(self: Rc<Self>) -> Result<Vec<PathBuf>, String> {
        let wait = {
            let mut p = self.prep.borrow_mut();
            match &mut *p {
                Prep::Done(f) => return Ok(f.clone()),
                Prep::Running(w) => {
                    let (tx, rx) = async_channel::bounded(1);
                    w.push(tx);
                    Some(rx)
                }
                Prep::Idle => {
                    *p = Prep::Running(Vec::new());
                    None
                }
            }
        };
        if let Some(rx) = wait {
            return rx.recv().await.unwrap_or_else(|_| Err(tr("browse.prepare_cancelled")));
        }
        let r = self.download().await;
        let next = match &r {
            Ok(f) => Prep::Done(f.clone()),
            Err(_) => Prep::Idle,
        };
        if let Prep::Running(w) = std::mem::replace(&mut *self.prep.borrow_mut(), next) {
            for tx in w {
                let _ = tx.try_send(r.clone());
            }
        }
        match &r {
            Ok(_) => self.flash(&tr("browse.prepared")),
            Err(e) => self.flash(&tr_args("browse.prepare_failed", &[("e", e.clone())])),
        }
        r
    }

    /// 把复制的条目下载到新的缓存目录。
    async fn download(&self) -> Result<Vec<PathBuf>, String> {
        let _ = gio::spawn_blocking(sweep_old).await;
        let n = self.list.len();
        let dir = cache_dir().join(format!("{}-{}", lemuni_kit::fmt::now(), std::process::id()));
        let dir = (0..)
            .map(|i| if i == 0 { dir.clone() } else { PathBuf::from(format!("{}-{i}", dir.display())) })
            .find(|d| !d.exists())
            .unwrap_or(dir);
        std::fs::create_dir_all(&dir).map_err(|e| e.to_string())?;
        self.flash(&tr_args("browse.preparing", &[("n", n.to_string())]));
        let mut files = Vec::new();
        if state::is_managing() || !state::is_local_owner() {
            // 管理服务器：界面里流式下载（只能下载文件）
            for e in &self.list {
                if e.b("is_dir") {
                    continue;
                }
                let dst = dir.join(e.s("name"));
                let (tx, rx) = async_channel::bounded::<Result<PathBuf, String>>(1);
                crate::transfers::download(&e.s("path"), e.i("size"), dst, move |r| {
                    let _ = tx.try_send(r);
                });
                files.push(rx.recv().await.map_err(|_| tr("browse.prepare_cancelled"))??);
            }
            if files.is_empty() {
                return Err(tr("browse.prepare_dirs"));
            }
            return Ok(files);
        }
        // 本机：download 传输任务（文件夹也行），等它们完成
        let mut ids = Vec::new();
        for e in &self.list {
            let dst = dir.join(e.s("name"));
            let t = api::lpost("/tasks", json!({"kind": "download", "src": e.s("path"), "dst": dst.display().to_string(), "conflict": "rename"})).await.map_err(|e| e.text())?;
            ids.push(t.s("id"));
            files.push(dst);
        }
        for (i, id) in ids.iter().enumerate() {
            loop {
                let t = api::call_with(state::local(), "GET", format!("/tasks/{}/wait", api::enc(id)), vec![("timeout", Some("20".into()))], None, 40).await.map_err(|e| e.text())?;
                match t.s("state").as_str() {
                    "done" | "succeeded" | "completed" => break,
                    "failed" | "error" | "cancelled" | "canceled" => return Err(t.s("error")),
                    _ => {}
                }
            }
            if n > 1 {
                self.flash(&tr_args("browse.preparing_n", &[("i", (i + 1).to_string()), ("n", n.to_string())]));
            }
        }
        Ok(files.into_iter().filter(|f| f.exists()).collect())
    }
}

mod imp {
    use super::*;

    #[derive(Default)]
    pub struct LazyFiles {
        pub(super) data: OnceCell<Rc<Copied>>,
    }

    #[glib::object_subclass]
    impl ObjectSubclass for LazyFiles {
        const NAME: &'static str = "LemuniLazyFiles";
        type Type = super::LazyFiles;
        type ParentType = gdk::ContentProvider;
    }

    impl ObjectImpl for LazyFiles {}

    impl ContentProviderImpl for LazyFiles {
        fn formats(&self) -> gdk::ContentFormats {
            gdk::ContentFormatsBuilder::new()
                .add_mime_type(MIME_PATHS)
                .add_mime_type(GNOME_COPIED)
                .add_mime_type(URI_LIST)
                .add_mime_type(SECRET_HINT)
                .add_type(String::static_type())
                .build()
        }

        // 剪贴板管理器 / 程序退出时保存剪贴板只保存这两种，不会因此把文件下载下来
        fn storable_formats(&self) -> gdk::ContentFormats {
            gdk::ContentFormatsBuilder::new().add_mime_type(MIME_PATHS).add_type(String::static_type()).build()
        }

        fn value(&self, type_: glib::Type) -> Result<glib::Value, glib::Error> {
            match self.data.get() {
                Some(d) if type_ == String::static_type() => Ok(d.plain.to_value()),
                _ => self.parent_value(type_),
            }
        }

        fn write_mime_type_future(&self, mime_type: &str, stream: &gio::OutputStream, io_priority: glib::Priority) -> Pin<Box<dyn Future<Output = Result<(), glib::Error>> + 'static>> {
            let Some(d) = self.data.get().cloned() else {
                return self.parent_write_mime_type_future(mime_type, stream, io_priority);
            };
            let mime = mime_type.to_string();
            let stream = stream.clone();
            Box::pin(async move {
                let bytes = if mime == MIME_PATHS {
                    d.paths_text.clone().into_bytes()
                } else if mime == SECRET_HINT {
                    b"secret".to_vec()
                } else if mime == GNOME_COPIED || mime == URI_LIST {
                    // 文件管理器真正来要文件时才下载
                    let files = d.files().await.map_err(|e| glib::Error::new(gio::IOErrorEnum::Failed, &e))?;
                    let text = if mime == GNOME_COPIED { browse::gnome_copied_files(&files) } else { browse::uri_list(&files) };
                    text.into_bytes()
                } else {
                    return Err(glib::Error::new(gio::IOErrorEnum::NotSupported, "unsupported mime type"));
                };
                stream.write_all_future(bytes, io_priority).await.map(|_| ()).map_err(|(_, e)| e)
            })
        }
    }
}

glib::wrapper! {
    /// 复制到系统剪贴板的内容：文件管理器来要文件时才下载（见模块说明）。
    pub struct LazyFiles(ObjectSubclass<imp::LazyFiles>) @extends gdk::ContentProvider;
}

impl LazyFiles {
    fn new(data: Copied) -> Self {
        let o: Self = glib::Object::new();
        let _ = o.imp().data.set(Rc::new(data));
        o
    }
}

/// 复制 / 剪切选中的条目。
pub fn copy(pane: &Rc<Pane>, list: Vec<Value>, cut: bool) {
    let Some(cb) = clipboard() else { return };
    let ps: Vec<String> = list.iter().map(|e| e.s("path")).collect();
    let text = browse::encode_paths(cut, &ps);
    // 纯文本：统一路径（贴到编辑器里是路径）
    let plain = text.lines().skip(1).collect::<Vec<_>>().join("\n");
    let n = ps.len();
    let content: gdk::ContentProvider = if cut {
        cut_provider(&text, &plain)
    } else {
        LazyFiles::new(Copied { list, paths_text: text, plain, pane: Rc::downgrade(pane), prep: RefCell::new(Prep::Idle) }).upcast()
    };
    let _ = cb.set_content(Some(&content));
    pane.flash(&tr_args(if cut { "browse.cut_done" } else { "browse.copied" }, &[("n", n.to_string())]));
}

async fn read_mime(cb: &gdk::Clipboard, mime: &str) -> Option<String> {
    let (stream, _) = cb.read_future(&[mime], glib::Priority::DEFAULT).await.ok()?;
    let mut out = Vec::new();
    loop {
        let b = stream.read_bytes_future(65536, glib::Priority::DEFAULT).await.ok()?;
        if b.is_empty() {
            break;
        }
        out.extend_from_slice(&b);
        if out.len() > 16 * 1024 * 1024 {
            break;
        }
    }
    Some(String::from_utf8_lossy(&out).into_owned())
}

/// 粘贴到窗格的当前目录。
pub fn paste(pane: &Rc<Pane>) {
    let Some(cb) = clipboard() else { return };
    let pane = pane.clone();
    ui::spawn(async move {
        let formats = cb.formats();
        if formats.contain_mime_type(MIME_PATHS) {
            if let Some((cut, srcs)) = read_mime(&cb, MIME_PATHS).await.and_then(|t| browse::decode_paths(&t)) {
                pane.paste_paths(srcs, cut);
                if cut {
                    // 剪切的内容粘贴一次后清空（与文件管理器一致）
                    let _ = cb.set_content(None::<&gdk::ContentProvider>);
                }
                return;
            }
        }
        let mut text = String::new();
        for mime in [GNOME_COPIED, URI_LIST, "text/plain;charset=utf-8", "text/plain"] {
            if !formats.contain_mime_type(mime) {
                continue;
            }
            if let Some(t) = read_mime(&cb, mime).await {
                let files = browse::parse_file_list(&t);
                if !files.is_empty() {
                    pane.upload_local(files);
                    return;
                }
                if text.trim().is_empty() && mime.starts_with("text/plain") {
                    text = t;
                }
            }
        }
        // 粘贴的是文字：里面有网盘分享链接时打开「打开分享链接」（spec §8.4；/shares/parse 只解析不联网）
        if !text.trim().is_empty() && !crate::shareopen::parse_links(&text).await.is_empty() {
            crate::shareopen::open_dialog(Some(text), Some(pane.path()));
            return;
        }
        pane.flash(&tr("browse.nothing_to_paste"));
    });
}

/// 同名冲突：返回（overwrite / rename / skip，是否对其余项同样处理）；关掉对话框为 None。
pub async fn ask_conflict(name: &str, many: bool) -> Option<(&'static str, bool)> {
    if state::selftest() {
        return None;
    }
    let s = ui::Sheet::new(&tr_args("files.exists_title", &[("name", name.to_string())]), "", 460);
    s.body.append(&ui::heading(&tr_args("files.exists_title", &[("name", name.to_string())])));
    s.body.append(&ui::wrap(&tr("files.exists_detail")));
    let all = ui::check(&tr("browse.apply_all"), false);
    all.set_visible(many);
    s.body.append(&all);
    s.ok.set_visible(false);
    let (tx, rx) = async_channel::bounded::<Option<&'static str>>(1);
    for (label, v, cls) in [(tr("browse.skip"), "skip", ""), (tr("files.keep_both"), "rename", ""), (tr("files.replace"), "overwrite", "suggested-action")] {
        let b = gtk::Button::with_label(&label);
        if !cls.is_empty() {
            b.add_css_class(cls);
        }
        let t = tx.clone();
        b.connect_clicked(move |_| {
            let _ = t.try_send(Some(v));
        });
        s.footer.append(&b);
    }
    s.cancel.set_visible(false);
    s.on_close(move || {
        let _ = tx.try_send(None);
    });
    s.present();
    let r = rx.recv().await.unwrap_or(None);
    let rest = all.is_active();
    s.close();
    r.map(|c| (c, rest))
}
