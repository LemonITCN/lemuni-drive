//! 各功能页（docs/desktop.md §6.2，与 Web 的 views 逐项对应）。每页实现 `Page`：标题、标题栏上的操作按钮、
//! 加载（`reload`）、搜索（只有文件页）。加载失败就地显示错误与「重试」，不弹对话框（§6.3）。

pub mod about;
pub mod appearance;
pub mod audit;
pub mod cards;
pub mod delete;
pub mod files;
pub mod jobs;
pub mod mounts;
pub mod pane;
pub mod remotes;
pub mod settings;
pub mod shares;
pub mod storages;
pub mod tokens;
pub mod transfers;
pub mod trash;
pub mod users;

use std::cell::Cell;
use std::future::Future;
use std::rc::Rc;

use gtk::prelude::*;
use lemuni_kit::http::Error;
use lemuni_kit::tr;
use serde_json::Value;

use crate::ui::{self, StateView};

pub trait Page {
    fn id(&self) -> &'static str;
    fn base(&self) -> &PageBase;
    /// 放进窗口内容区的控件（默认是骨架本身）。
    fn root(&self) -> gtk::Widget {
        self.base().root()
    }
    fn title(&self) -> String {
        tr(&format!("nav.{}", self.id()))
    }
    fn subtitle(&self) -> String {
        String::new()
    }
    /// 标题栏右侧的操作按钮（每次切到这一页时重新取）。
    fn actions(self: Rc<Self>) -> Vec<gtk::Widget> {
        Vec::new()
    }
    fn reload(self: Rc<Self>);
    /// 加载完成（自测等它）。
    fn is_ready(&self) -> bool {
        self.base().ready()
    }
    /// 加载失败时的原因（自测记进报告）。
    fn error_text(&self) -> Option<String> {
        let st = self.base().state();
        st.is_error().then(|| st.error_text())
    }
    /// 文件页的导航（其他页忽略）。
    fn navigate(self: Rc<Self>, _path: String) {}
    fn as_files(self: Rc<Self>) -> Option<Rc<files::FilesPage>> {
        None
    }
}

struct BaseInner {
    root: gtk::Box,
    state: Rc<StateView>,
    ready: Cell<bool>,
    loaded: Cell<bool>,
    gen: Cell<u64>,
}

/// 页面骨架：内容 + 状态区（加载中 / 空 / 出错），记录是否加载完（自测等它）。
#[derive(Clone)]
pub struct PageBase(Rc<BaseInner>);

impl PageBase {
    pub fn new(content: &impl IsA<gtk::Widget>) -> PageBase {
        let state = StateView::new(content);
        let root = ui::vbox(0);
        root.append(&state.stack);
        root.set_vexpand(true);
        root.set_hexpand(true);
        PageBase(Rc::new(BaseInner { root, state, ready: Cell::new(false), loaded: Cell::new(false), gen: Cell::new(0) }))
    }

    pub fn root(&self) -> gtk::Widget {
        self.0.root.clone().upcast()
    }
    pub fn state(&self) -> &Rc<StateView> {
        &self.0.state
    }
    pub fn ready(&self) -> bool {
        self.0.ready.get()
    }
    pub fn loaded(&self) -> bool {
        self.0.loaded.get()
    }

    /// 跑一次加载：只认最后一次的结果；出错时就地显示错误与「重试」。
    pub fn load<F>(&self, retry: Rc<dyn Fn()>, fut: F)
    where
        F: Future<Output = Result<(), Error>> + 'static,
    {
        let me = self.clone();
        let g = me.0.gen.get() + 1;
        me.0.gen.set(g);
        me.0.ready.set(false);
        if !me.0.loaded.get() {
            me.0.state.loading();
        }
        ui::spawn(async move {
            let r = fut.await;
            if me.0.gen.get() != g {
                return;
            }
            me.0.loaded.set(true);
            if let Err(e) = r {
                me.0.state.error(&e.text(), retry);
            } else if me.0.state.is_error() || me.0.state.is_loading() {
                // 加载成功：页面没有自己显示空状态时回到内容
                me.0.state.hide();
            }
            me.0.ready.set(true);
        });
    }

    /// 列表为空时显示空状态，否则显示内容。
    pub fn show_empty(&self, rows: &[Value], icon: &str, title: &str, detail: &str, action: Option<(String, Rc<dyn Fn()>)>) {
        if rows.is_empty() {
            self.0.state.empty(icon, title, detail, action);
        } else {
            self.0.state.hide();
        }
    }

}

/// 执行一个操作：失败时弹出错误；成功后回调（一般是刷新）。
pub fn run_op<F>(fut: F, after: impl Fn() + 'static)
where
    F: Future<Output = Result<(), Error>> + 'static,
{
    ui::spawn(async move {
        match fut.await {
            Ok(()) => after(),
            Err(e) => {
                ui::error(&e).await;
                after();
            }
        }
    });
}

/// 「重试」回调：重新加载这一页。
pub fn retry<P: Page + 'static>(p: &Rc<P>) -> Rc<dyn Fn()> {
    let w = Rc::downgrade(p);
    Rc::new(move || {
        if let Some(p) = w.upgrade() {
            p.reload();
        }
    })
}

/// 标题栏上的「刷新」按钮。
pub fn refresh_button<P: Page + 'static>(p: &Rc<P>) -> gtk::Widget {
    let r = retry(p);
    ui::icon_button("view-refresh-symbolic", &tr("common.refresh"), move || r()).upcast()
}

/// 页面顶部的一行（筛选、按钮）。
pub fn header_row() -> gtk::Box {
    let h = ui::hbox(8);
    ui::margins(&h, 8, 12, 8, 12);
    h
}

/// 内容 + 顶部一行 + 底部（可选）。
pub fn layout(header: Option<&gtk::Box>, main: &impl IsA<gtk::Widget>, footer: Option<&gtk::Widget>) -> gtk::Box {
    let v = ui::vbox(0);
    if let Some(h) = header {
        v.append(h);
        v.append(&ui::separator());
    }
    v.append(main);
    if let Some(f) = footer {
        v.append(&ui::separator());
        v.append(f);
    }
    v
}

/// 任务（传输）的文字与图标（托盘、传输页共用）。
pub mod task_text {
    use lemuni_kit::paths;
    use lemuni_kit::{tr, tr_args, JsonExt};
    use serde_json::Value;

    pub fn title(t: &Value) -> String {
        let sp = t.at("spec");
        let src = paths::base(&sp.s("src"));
        let dst = sp.s("dst");
        let a = |k: &str| tr_args(k, &[("name", src.clone()), ("dst", dst.clone())]);
        match sp.s("kind").as_str() {
            "upload" => a("task.upload"),
            "download" => a("task.download"),
            "delete" => a("task.delete"),
            "move" => a("task.move"),
            "sync" => a("task.sync"),
            "fetch_url" => tr_args("task.fetch", &[("name", dst)]),
            "share_save" => {
                // 分享转存：标题用分享标题（或网盘名），目标是 target（内核也可能写在 dst）
                let name = ["title", "share_title", "provider_name", "url"].iter().map(|k| sp.s(k)).find(|s| !s.is_empty()).unwrap_or_default();
                let dst = if dst.is_empty() { sp.s("target") } else { dst };
                tr_args("task.share_save", &[("name", name), ("dst", dst)])
            }
            _ => a("task.copy"),
        }
    }

    /// 目标所在的存储与目录（下载是本机目录；删除没有目标）。
    pub fn destination(t: &Value) -> String {
        let sp = t.at("spec");
        let dst = sp.s("dst");
        let dir = match sp.s("kind").as_str() {
            "delete" => return String::new(),
            "download" => return paths::parent(&dst),
            "upload" if t.b("local") => dst, // 界面里的上传记的就是目录
            "sync" => dst,
            "share_save" if dst.is_empty() => sp.s("target"),
            "share_save" => dst,
            _ => paths::parent(&dst),
        };
        paths::components(&dir).join(" / ")
    }

    pub fn icon(t: &Value) -> String {
        match t.at("spec").s("kind").as_str() {
            "upload" => "go-up-symbolic",
            "download" => "go-down-symbolic",
            "delete" => "user-trash-symbolic",
            "move" => "go-next-symbolic",
            "sync" => "emblem-synchronizing-symbolic",
            "share_save" => "insert-link-symbolic",
            _ => "edit-copy-symbolic",
        }
        .into()
    }

    pub fn state(t: &Value) -> String {
        let s = t.s("state");
        tr(&format!("task.state.{}", if s.is_empty() { "queued" } else { &s }))
    }
}

/// 存储与文件的图标（符号图标主题，与 Web 同名图标语义一致）。
pub mod icons {
    use lemuni_kit::{paths, JsonExt};
    use serde_json::Value;

    pub fn driver(id: &str) -> &'static str {
        match id {
            "baidu" | "aliyundrive" | "onedrive" | "gdrive" | "dropbox" => "folder-remote-symbolic",
            "s3" | "oss" | "cos" | "azure" | "b2" => "drive-multidisk-symbolic",
            "webdav" | "sftp" | "ftp" | "smb" => "network-server-symbolic",
            "local" => "drive-harddisk-symbolic",
            "lemuni" => "network-workgroup-symbolic",
            _ => "drive-removable-media-symbolic",
        }
    }

    pub fn file(e: &Value) -> String {
        match e.s("kind").as_str() {
            "storage" => return driver(&e.s("driver")).into(),
            "remote" => return "network-workgroup-symbolic".into(),
            _ => {}
        }
        if e.b("is_dir") {
            return "folder-symbolic".into();
        }
        match paths::ext(&e.s("name")).as_str() {
            "png" | "jpg" | "jpeg" | "gif" | "webp" | "bmp" | "svg" | "heic" | "tif" | "tiff" | "ico" => "image-x-generic-symbolic",
            "mp4" | "mov" | "mkv" | "avi" | "webm" | "m4v" | "flv" | "wmv" => "video-x-generic-symbolic",
            "mp3" | "flac" | "wav" | "m4a" | "aac" | "ogg" | "opus" => "audio-x-generic-symbolic",
            "zip" | "rar" | "7z" | "tar" | "gz" | "xz" | "bz2" | "zst" | "dmg" | "iso" | "deb" | "rpm" | "appimage" => "package-x-generic-symbolic",
            "pdf" | "doc" | "docx" | "odt" | "rtf" | "pages" | "key" | "ppt" | "pptx" | "odp" | "xls" | "xlsx" | "ods" | "numbers" => "x-office-document-symbolic",
            "sh" | "py" | "go" | "rs" | "js" | "ts" | "c" | "h" | "cpp" | "java" | "kt" | "swift" | "rb" | "php" | "html" | "css" | "json" | "yaml" | "yml" | "toml" | "xml" => "text-x-script-symbolic",
            _ => "text-x-generic-symbolic",
        }
        .into()
    }

    /// 「种类」列。
    pub fn kind(e: &Value) -> String {
        use lemuni_kit::tr;
        match e.s("kind").as_str() {
            "storage" => return tr("files.kind_storage"),
            "remote" => return tr("files.kind_remote"),
            _ => {}
        }
        if e.b("is_dir") {
            return tr("files.kind_folder");
        }
        let ext = paths::ext(&e.s("name"));
        if ext.is_empty() {
            tr("files.kind_file")
        } else {
            ext.to_uppercase()
        }
    }
}
