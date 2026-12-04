//! 内置预览（desktop.md §6.2：GTK 用内置查看器）：图片、视频 / 音频（GtkVideo，系统装了 GStreamer 时可播放）、
//! 文本 / Markdown / 代码（只读文本，最多前 2 MB）；PDF 与其他类型下载到预览缓存后「用默认程序打开」。
//! 预览缓存：$XDG_CACHE_HOME/lemuni-drive/preview/（按路径 + 大小 + 修改时间区分，启动时清理一天前的文件）。

use std::path::PathBuf;

use gtk::prelude::*;
use gtk::gio;
use lemuni_kit::{fmt, paths, tr, JsonExt};
use serde_json::Value;

use crate::state::{self, api};
use crate::ui;

const TEXT_EXT: &[&str] = &[
    "txt", "md", "markdown", "csv", "tsv", "log", "json", "yaml", "yml", "toml", "xml", "ini", "conf", "cfg", "sh", "bash", "zsh", "py", "go", "rs", "js", "ts", "tsx", "jsx", "c", "h", "cc",
    "cpp", "hpp", "java", "kt", "swift", "rb", "php", "html", "htm", "css", "scss", "sql", "vue", "lua", "pl", "r", "env", "gitignore", "dockerfile", "makefile",
];
const IMAGE_EXT: &[&str] = &["png", "jpg", "jpeg", "gif", "webp", "bmp", "svg", "ico", "tif", "tiff"];
const MEDIA_EXT: &[&str] = &["mp4", "mov", "mkv", "webm", "m4v", "avi", "mp3", "flac", "wav", "m4a", "aac", "ogg", "opus"];

pub fn cache_dir() -> PathBuf {
    let base = std::env::var("XDG_CACHE_HOME").ok().filter(|x| x.starts_with('/')).map(PathBuf::from).unwrap_or_else(|| lemuni_kit::daemon::home().join(".cache"));
    base.join("lemuni-drive").join("preview")
}

/// 启动时清理一天前的预览缓存。
pub fn purge_old() {
    let Ok(rd) = std::fs::read_dir(cache_dir()) else { return };
    for e in rd.flatten() {
        let old = e.metadata().and_then(|m| m.modified()).ok().and_then(|t| t.elapsed().ok()).is_some_and(|d| d.as_secs() > 86400);
        if old {
            let _ = std::fs::remove_dir_all(e.path());
        }
    }
}

fn cache_key(e: &Value) -> String {
    // FNV-1a，只用于区分缓存目录
    let mut h: u64 = 0xcbf29ce484222325;
    for b in format!("{}|{}|{}", e.s("path"), e.s("mod_time"), e.s("size")).bytes() {
        h ^= b as u64;
        h = h.wrapping_mul(0x100000001b3);
    }
    format!("{h:016x}")
}

pub fn open(e: Value) {
    if e.b("is_dir") {
        return;
    }
    let ext = paths::ext(&e.s("name"));
    let win = gtk::Window::builder().title(e.s("name")).default_width(860).default_height(620).build();
    if let Some(p) = crate::window::main_window() {
        win.set_transient_for(Some(&p));
    }
    let content = ui::vbox(0);
    let stack = gtk::Stack::new();
    stack.set_vexpand(true);
    let sp = gtk::Spinner::new();
    sp.set_size_request(32, 32);
    sp.set_halign(gtk::Align::Center);
    sp.set_valign(gtk::Align::Center);
    sp.start();
    stack.add_named(&sp, Some("loading"));
    content.append(&stack);
    let bar = ui::hbox(8);
    bar.add_css_class("lmd-footer");
    let info = ui::small(&format!("{} · {}", fmt::bytes(e.i("size")), fmt::date(&e.s("mod_time"))));
    bar.append(&info);
    bar.append(&ui::spacer());
    let open_btn = gtk::Button::with_label(&tr("preview.open_default"));
    open_btn.set_sensitive(false);
    bar.append(&open_btn);
    content.append(&bar);
    win.set_child(Some(&content));
    win.present();

    if TEXT_EXT.contains(&ext.as_str()) || e.s("mime").starts_with("text/") {
        let p = e.s("path");
        let stack = stack.clone();
        ui::spawn(async move {
            let r = api::run(state::api(), move |c| c.read_prefix(&p, 2 << 20)).await;
            match r {
                Ok(bytes) => {
                    let ta = ui::TextArea::new(&String::from_utf8_lossy(&bytes), 200, true);
                    ta.view.set_editable(false);
                    ta.view.set_monospace(true);
                    ta.scroll.set_vexpand(true);
                    stack.add_named(&ta.scroll, Some("view"));
                    stack.set_visible_child_name("view");
                }
                Err(err) => show_error(&stack, &err.text()),
            }
        });
        return;
    }
    // 其他类型：下载到预览缓存再显示
    let big = e.i("size") > 512 << 20;
    let dir = cache_dir().join(cache_key(&e));
    let file = dir.join(e.s("name"));
    let show = {
        let (stack, open_btn, ext) = (stack.clone(), open_btn.clone(), ext.clone());
        move |f: PathBuf| {
            let gf = gio::File::for_path(&f);
            let uri = gf.uri().to_string();
            open_btn.set_sensitive(true);
            open_btn.connect_clicked(move |_| ui::open_uri(&uri));
            let w: gtk::Widget = if IMAGE_EXT.contains(&ext.as_str()) {
                let p = gtk::Picture::for_file(&gf);
                p.set_can_shrink(true);
                p.upcast()
            } else if MEDIA_EXT.contains(&ext.as_str()) {
                let v = gtk::Video::for_file(Some(&gf));
                v.set_autoplay(false);
                v.upcast()
            } else {
                let b = ui::vbox(10);
                b.set_valign(gtk::Align::Center);
                b.set_halign(gtk::Align::Center);
                b.append(&ui::icon("x-office-document-symbolic", 64));
                b.append(&ui::secondary(&tr("preview.no_builtin")));
                b.upcast()
            };
            w.set_vexpand(true);
            stack.add_named(&w, Some("view"));
            stack.set_visible_child_name("view");
        }
    };
    if file.exists() {
        show(file);
        return;
    }
    if big {
        let stack2 = stack.clone();
        let b = ui::vbox(10);
        b.set_valign(gtk::Align::Center);
        b.set_halign(gtk::Align::Center);
        b.append(&ui::label(&tr("files.preview_big")));
        let (e2, file2, dir2) = (e.clone(), file.clone(), dir.clone());
        let show2 = show.clone();
        b.append(&ui::primary(&tr("preview.download_anyway"), move || {
            stack2.set_visible_child_name("loading");
            fetch(&e2, &dir2, &file2, show2.clone(), stack2.clone());
        }));
        stack.add_named(&b, Some("ask"));
        stack.set_visible_child_name("ask");
        return;
    }
    fetch(&e, &dir, &file, show, stack);
}

fn fetch(e: &Value, dir: &std::path::Path, file: &std::path::Path, show: impl Fn(PathBuf) + 'static, stack: gtk::Stack) {
    if std::fs::create_dir_all(dir).is_err() {
        show_error(&stack, &tr("preview.cache_failed"));
        return;
    }
    crate::transfers::download(&e.s("path"), e.i("size"), file.to_path_buf(), move |r| match r {
        Ok(f) => show(f),
        Err(err) => show_error(&stack, &err),
    });
}

fn show_error(stack: &gtk::Stack, text: &str) {
    let b = ui::vbox(8);
    b.set_valign(gtk::Align::Center);
    b.set_halign(gtk::Align::Center);
    b.append(&ui::icon("dialog-warning-symbolic", 40));
    let l = ui::wrap(text);
    l.add_css_class("error");
    b.append(&l);
    stack.add_named(&b, Some("error"));
    stack.set_visible_child_name("error");
}
