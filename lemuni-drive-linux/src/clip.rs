//! 复制、剪切、粘贴（docs/design.md §7）。
//!
//! - Ctrl+C / Ctrl+X：系统剪贴板放应用私有类型（统一路径，`browse::MIME_PATHS`）与纯文本（统一路径）。
//!   复制时另外在后台把条目下载到缓存目录（本机模式用 download 传输任务，进度在「传输」与浮层里），
//!   下载完成且剪贴板仍是这一次的内容时，补上 text/uri-list 与 x-special/gnome-copied-files，
//!   这样在文件管理器里就能粘贴成本机文件（Linux 没有延迟提供文件的通用机制，只能先下载再提供）。
//! - Ctrl+V：剪贴板里有统一路径时调 /fs/copy（剪切为 /fs/move，跨存储内核自动转传输任务）；
//!   否则读文件管理器放的 text/uri-list / x-special/gnome-copied-files / 纯文本路径，作为上传；
//!   纯文本里是网盘分享链接时打开「打开分享链接」对话框（shareopen.rs）。
//! - 同名冲突：替换 / 保留两者 / 跳过，可勾选「对其余项同样处理」。

use std::cell::Cell;
use std::path::PathBuf;
use std::rc::Rc;
use std::time::Duration;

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

thread_local! {
    /// 每次复制加一；后台准备好本机副本时只在仍是同一次复制时更新剪贴板
    static GEN: Cell<u64> = const { Cell::new(0) };
}

fn clipboard() -> Option<gdk::Clipboard> {
    gdk::Display::default().map(|d| d.clipboard())
}

fn provider(paths_text: &str, files: &[PathBuf]) -> gdk::ContentProvider {
    let mut ps = vec![gdk::ContentProvider::for_bytes(MIME_PATHS, &glib::Bytes::from(paths_text.as_bytes()))];
    if !files.is_empty() {
        ps.push(gdk::ContentProvider::for_bytes(GNOME_COPIED, &glib::Bytes::from(browse::gnome_copied_files(files).as_bytes())));
        ps.push(gdk::ContentProvider::for_bytes(URI_LIST, &glib::Bytes::from(browse::uri_list(files).as_bytes())));
    }
    // 纯文本：统一路径（贴到编辑器里是路径）
    let plain: Vec<&str> = paths_text.lines().skip(1).collect();
    ps.push(gdk::ContentProvider::for_value(&plain.join("\n").to_value()));
    gdk::ContentProvider::new_union(&ps)
}

/// 缓存目录：~/.cache/lemuni-drive/clipboard/<时间戳>/。启动后第一次复制时清掉一天前的旧目录。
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

/// 复制 / 剪切选中的条目。
pub fn copy(pane: &Rc<Pane>, list: Vec<Value>, cut: bool) {
    let Some(cb) = clipboard() else { return };
    let ps: Vec<String> = list.iter().map(|e| e.s("path")).collect();
    let text = browse::encode_paths(cut, &ps);
    let g = GEN.with(|x| {
        x.set(x.get() + 1);
        x.get()
    });
    let _ = cb.set_content(Some(&provider(&text, &[])));
    let n = ps.len();
    pane.flash(&tr_args(if cut { "browse.cut_done" } else { "browse.copied" }, &[("n", n.to_string())]));
    // 剪切只在应用内有效；复制再准备本机副本供文件管理器粘贴
    if cut || state::selftest() {
        return;
    }
    let pane = Rc::downgrade(pane);
    ui::spawn(async move {
        let _ = gio::spawn_blocking(sweep_old).await;
        let dir = cache_dir().join(format!("{}-{g}", lemuni_kit::fmt::now()));
        if std::fs::create_dir_all(&dir).is_err() {
            return;
        }
        let flash = |t: String| {
            if let Some(p) = pane.upgrade() {
                p.flash(&t);
            }
        };
        flash(tr_args("browse.preparing", &[("n", n.to_string())]));
        let mut files = Vec::new();
        if state::is_managing() || !state::is_local_owner() {
            // 管理服务器：界面里流式下载（只能下载文件）
            for e in &list {
                if e.b("is_dir") {
                    continue;
                }
                let dst = dir.join(e.s("name"));
                let (tx, rx) = async_channel::bounded::<Result<PathBuf, String>>(1);
                crate::transfers::download(&e.s("path"), e.i("size"), dst, move |r| {
                    let _ = tx.try_send(r);
                });
                match rx.recv().await {
                    Ok(Ok(p)) => files.push(p),
                    Ok(Err(err)) => {
                        flash(tr_args("browse.prepare_failed", &[("e", err)]));
                        return;
                    }
                    Err(_) => return,
                }
                if GEN.with(|x| x.get()) != g {
                    return;
                }
            }
        } else {
            // 本机：download 传输任务（文件夹也行），等它们完成
            let mut ids = Vec::new();
            for e in &list {
                let dst = dir.join(e.s("name"));
                match api::lpost("/tasks", json!({"kind": "download", "src": e.s("path"), "dst": dst.display().to_string(), "conflict": "rename"})).await {
                    Ok(t) => {
                        ids.push(t.s("id"));
                        files.push(dst);
                    }
                    Err(err) => {
                        flash(tr_args("browse.prepare_failed", &[("e", err.text())]));
                        return;
                    }
                }
            }
            for (i, id) in ids.iter().enumerate() {
                loop {
                    if GEN.with(|x| x.get()) != g {
                        return;
                    }
                    let r = api::call_with(state::local(), "GET", format!("/tasks/{}/wait", api::enc(id)), vec![("timeout", Some("20".into()))], None, 40).await;
                    match r {
                        Ok(t) => match t.s("state").as_str() {
                            "done" | "succeeded" | "completed" => break,
                            "failed" | "error" | "cancelled" | "canceled" => {
                                flash(tr_args("browse.prepare_failed", &[("e", t.s("error"))]));
                                return;
                            }
                            _ => {}
                        },
                        Err(err) => {
                            flash(tr_args("browse.prepare_failed", &[("e", err.text())]));
                            return;
                        }
                    }
                }
                if n > 1 {
                    flash(tr_args("browse.preparing_n", &[("i", (i + 1).to_string()), ("n", n.to_string())]));
                }
            }
        }
        // 剪贴板已被别人（或下一次复制）换掉时不再改
        if GEN.with(|x| x.get()) != g || !cb.is_local() || files.is_empty() {
            return;
        }
        let files: Vec<PathBuf> = files.into_iter().filter(|f| f.exists()).collect();
        let _ = cb.set_content(Some(&provider(&text, &files)));
        flash(tr("browse.prepared"));
    });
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
