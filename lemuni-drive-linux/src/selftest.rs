//! 自测（docs/desktop.md §11）：`LemuniDrive --selftest <输出目录>`。
//!
//! 用临时数据目录拉起真实的内核守护进程（`daemon --detach --data <临时目录>`），经本机控制通道建示例数据
//! （local 驱动指向这里写出的固定示例文件树），依次打开每个页面与对话框，用 `gtk::WidgetPaintable` +
//! `GskRenderer::render_texture` 离屏渲染成 PNG：中文 / 英文各一套（`<页>.<语言>.png`），另出深色（`<页>.<语言>.dark.png`），
//! 写 `report.json`（每页是否成功、缺失与未登记的翻译键）。结束时停止临时守护进程并删除临时数据目录。
//! 只在 Xvfb（或 broadway）这类虚拟显示上跑：绝不截取真实屏幕、不碰真实数据目录与真实挂载。

use std::cell::{Cell, RefCell};
use std::path::{Path, PathBuf};
use std::rc::Rc;
use std::time::{Duration, Instant};

use gtk::prelude::*;
use gtk::{glib, graphene};
use lemuni_kit::http::Client;
use lemuni_kit::{daemon, fmt, strings, tr, tr_args, JsonExt, VERSION};
use serde_json::{json, Value};

use crate::boot::{self, BootResult};
use crate::pages::Page;
use crate::state;
use crate::ui::Sheet;
use crate::window::{self, MainWindow};

struct Report {
    out: PathBuf,
    pages: Vec<Value>,
    lang: String,
}

thread_local! {
    static REPORT: RefCell<Option<Report>> = const { RefCell::new(None) };
}

fn record(v: Value) {
    eprintln!("selftest: {} {}", v.s("name"), if v.b("ok") { "ok" } else { "FAIL" });
    REPORT.with(|r| {
        if let Some(r) = r.borrow_mut().as_mut() {
            r.pages.push(v);
        }
    });
}

fn out_dir() -> PathBuf {
    REPORT.with(|r| r.borrow().as_ref().map(|r| r.out.clone()).unwrap_or_default())
}

fn lang() -> String {
    REPORT.with(|r| r.borrow().as_ref().map(|r| r.lang.clone()).unwrap_or_default())
}

/// 等界面排版并画完：先等 ms 毫秒，再等控件画两帧（没映射的控件最多等 1 秒）。
pub async fn settle(w: &gtk::Widget, ms: u64) {
    if ms > 0 {
        glib::timeout_future(Duration::from_millis(ms)).await;
    }
    let (tx, rx) = async_channel::bounded::<()>(1);
    let n = Rc::new(Cell::new(0));
    let id = w.add_tick_callback(move |_, _| {
        n.set(n.get() + 1);
        if n.get() >= 2 {
            let _ = tx.try_send(());
            return glib::ControlFlow::Break;
        }
        glib::ControlFlow::Continue
    });
    if glib::future_with_timeout(Duration::from_millis(1000), rx.recv()).await.is_err() {
        id.remove();
    }
}

/// 轮询等待条件成立（最多 secs 秒）。
pub async fn wait_until(secs: u64, f: impl Fn() -> bool) -> bool {
    let end = Instant::now() + Duration::from_secs(secs);
    while Instant::now() < end {
        if f() {
            return true;
        }
        glib::timeout_future(Duration::from_millis(80)).await;
    }
    f()
}

/// 控件当前画面 → PNG。
fn capture(w: &gtk::Widget, path: &Path) -> Result<(i32, i32), String> {
    let (width, height) = (w.width(), w.height());
    if width <= 0 || height <= 0 {
        return Err("widget has no size (not mapped)".into());
    }
    let paintable = gtk::WidgetPaintable::new(Some(w));
    let snap = gtk::Snapshot::new();
    paintable.snapshot(&snap, width as f64, height as f64);
    let node = snap.to_node().ok_or("empty render node")?;
    let native = w.native().ok_or("widget has no native")?;
    let renderer = native.renderer().ok_or("no renderer")?;
    let tex = renderer.render_texture(&node, Some(&graphene::Rect::new(0.0, 0.0, width as f32, height as f32)));
    tex.save_to_png(path).map_err(|e| e.to_string())?;
    Ok((width, height))
}

/// 浅色、深色各取一张。
async fn shot(name: &str, w: &impl IsA<gtk::Widget>, err: Option<String>) {
    let w = w.as_ref().clone();
    for dark in [false, true] {
        crate::theme::force(dark);
        settle(&w, 220).await;
        let t = Instant::now();
        let file = format!("{name}.{}{}.png", lang(), if dark { ".dark" } else { "" });
        let mut page = json!({"name": name, "file": file, "dark": dark, "lang": lang()});
        match capture(&w, &out_dir().join(&file)) {
            Ok((pw, ph)) => {
                page["w"] = json!(pw);
                page["h"] = json!(ph);
                page["ok"] = json!(err.is_none());
                if let Some(e) = &err {
                    page["error"] = json!(e);
                }
            }
            Err(e) => {
                page["file"] = Value::Null;
                page["ok"] = json!(false);
                page["error"] = json!(format!("capture: {e}"));
            }
        }
        page["ms"] = json!(t.elapsed().as_millis() as u64);
        record(page);
    }
    crate::theme::force(false);
}

fn fail(name: &str, e: &str) {
    record(json!({"name": name, "lang": lang(), "file": Value::Null, "ok": false, "error": e}));
}

pub fn start(app: &gtk::Application, out: PathBuf) {
    let _ = std::fs::create_dir_all(&out);
    REPORT.with(|r| *r.borrow_mut() = Some(Report { out: out.clone(), pages: Vec::new(), lang: "zh-CN".into() }));
    // Unix socket 路径有长度上限：临时数据目录放在短路径下
    let data = PathBuf::from(format!("/tmp/lmdst.{}", std::process::id()));
    let _ = std::fs::remove_dir_all(&data);
    let _ = std::fs::create_dir_all(&data);
    state::init(data.clone(), true);
    crate::theme::force(false);
    let app = app.clone();
    let hold = app.hold();
    glib::spawn_future_local(async move {
        let started = Instant::now();
        let fatal = run(&app, &data).await;
        // 停止临时守护进程并删除临时目录
        let _ = state::api::lpost("/daemon/stop", json!({})).await;
        let sock = daemon::socket_path(&data);
        let _ = gtk::gio::spawn_blocking(move || daemon::wait_gone(&sock, Duration::from_secs(15))).await;
        let _ = std::fs::remove_dir_all(&data);
        let ok = write_report(&out, started, fatal.as_deref());
        drop(hold);
        std::process::exit(if ok { 0 } else { 1 });
    });
}

fn write_report(out: &Path, started: Instant, fatal: Option<&str>) -> bool {
    let pages = REPORT.with(|r| r.borrow().as_ref().map(|r| r.pages.clone()).unwrap_or_default());
    let missing = strings::missing();
    let unknown = strings::unknown();
    let failed: Vec<String> = pages.iter().filter(|p| !p.b("ok")).map(|p| format!("{}.{}", p.s("name"), p.s("lang"))).collect();
    let ok = fatal.is_none() && failed.is_empty() && missing.at("zh-CN").as_array().is_some_and(|a| a.is_empty()) && missing.at("en").as_array().is_some_and(|a| a.is_empty()) && unknown.is_empty();
    let rep = json!({
        "app": "LemuniDrive", "platform": "linux", "version": VERSION, "ok": ok,
        "gtk": format!("{}.{}.{}", gtk::major_version(), gtk::minor_version(), gtk::micro_version()),
        "renderer": std::env::var("GSK_RENDERER").unwrap_or_default(),
        "webview_helper": crate::login::helper().map(|p| p.display().to_string()),
        "duration_ms": started.elapsed().as_millis() as u64,
        "fatal": fatal.unwrap_or(""),
        "failed": failed,
        "pages": pages,
        "missing_keys": missing,
        "unknown_keys": unknown,
        // 只作提示（不影响 ok）：存储表单里显示、却没有 help / help_en 的驱动字段（docs/drivers.md §3.3 要求都有）
        "form_audit": form_audit(),
    });
    let _ = std::fs::write(out.join("report.json"), serde_json::to_vec_pretty(&rep).unwrap_or_default());
    println!("selftest: {} 张图，输出 {}{}", rep.at("pages").as_array().map(|a| a.len()).unwrap_or(0), out.display(), fatal.map(|f| format!("，失败：{f}")).unwrap_or_default());
    ok
}

fn form_audit() -> Value {
    let mut out = Vec::new();
    for d in state::drivers() {
        if d.b("hidden") {
            continue;
        }
        let missing: Vec<String> = lemuni_kit::form::editor_fields(&d, true, "")
            .iter()
            .filter(|f| f.s("help").trim().is_empty() || f.s("help_en").trim().is_empty())
            .map(|f| f.s("key"))
            .collect();
        if !missing.is_empty() {
            out.push(json!({"driver": d.s("id"), "fields_without_help": missing}));
        }
    }
    Value::Array(out)
}

async fn run(app: &gtk::Application, data: &Path) -> Option<String> {
    if state::core().is_none() {
        return Some("找不到内核：请设置 LEMUNI_CORE，或在打包好的目录里运行".into());
    }
    match boot::connect(true).await {
        BootResult::Ready => {}
        BootResult::Blocked { message, detail, .. } => return Some(format!("{message} {detail}")),
    }
    state::with_mut(|s| s.connected = true);
    let client = state::local();
    let d2 = data.to_path_buf();
    if let Err(e) = gtk::gio::spawn_blocking(move || seed(&client, &d2)).await.unwrap_or_else(|_| Err("seed panicked".into())) {
        return Some(format!("示例数据：{e}"));
    }
    for l in ["zh-CN", "en"] {
        strings::set_lang(l);
        REPORT.with(|r| {
            if let Some(r) = r.borrow_mut().as_mut() {
                r.lang = l.into();
            }
        });
        state::with_mut(|s| s.drivers.clear());
        state::refresh_summary().await;
        pages(app).await;
    }
    None
}

fn write(dir: &Path, rel: &str, content: &[u8]) -> Result<(), String> {
    let p = dir.join(rel);
    if let Some(d) = p.parent() {
        std::fs::create_dir_all(d).map_err(|e| e.to_string())?;
    }
    std::fs::write(&p, content).map_err(|e| e.to_string())
}

/// 固定内容的示例图片（PNG：纯色块，不依赖外部文件）。
fn png(r: u8, g: u8, b: u8) -> Vec<u8> {
    let (w, h) = (32u32, 24u32);
    let mut raw = Vec::new();
    for _ in 0..h {
        raw.extend_from_slice(&[0u8]);
        for _ in 0..w {
            raw.extend_from_slice(&[r, g, b]);
        }
    }
    // 不压缩的 zlib（stored block）
    let mut z = vec![0x78, 0x01];
    let len = raw.len() as u16;
    z.push(1);
    z.extend_from_slice(&len.to_le_bytes());
    z.extend_from_slice(&(!len).to_le_bytes());
    z.extend_from_slice(&raw);
    let (mut a, mut bb) = (1u32, 0u32);
    for x in &raw {
        a = (a + *x as u32) % 65521;
        bb = (bb + a) % 65521;
    }
    z.extend_from_slice(&((bb << 16) | a).to_be_bytes());
    let mut out = vec![0x89, b'P', b'N', b'G', 0x0D, 0x0A, 0x1A, 0x0A];
    let chunk = |out: &mut Vec<u8>, t: &[u8], d: &[u8]| {
        out.extend_from_slice(&(d.len() as u32).to_be_bytes());
        let mut c = t.to_vec();
        c.extend_from_slice(d);
        out.extend_from_slice(&c);
        out.extend_from_slice(&crc32(&c).to_be_bytes());
    };
    let mut ihdr = Vec::new();
    ihdr.extend_from_slice(&w.to_be_bytes());
    ihdr.extend_from_slice(&h.to_be_bytes());
    ihdr.extend_from_slice(&[8, 2, 0, 0, 0]);
    chunk(&mut out, b"IHDR", &ihdr);
    chunk(&mut out, b"IDAT", &z);
    chunk(&mut out, b"IEND", &[]);
    out
}

fn crc32(d: &[u8]) -> u32 {
    let mut c = 0xFFFF_FFFFu32;
    for b in d {
        c ^= *b as u32;
        for _ in 0..8 {
            c = if c & 1 != 0 { 0xEDB8_8320 ^ (c >> 1) } else { c >> 1 };
        }
    }
    !c
}

fn seed(c: &Client, data: &Path) -> Result<(), String> {
    let e = |e: lemuni_kit::http::Error| e.text();
    let ws = data.join("sample/workspace");
    let ar = data.join("sample/archive");
    write(&ws, "README.md", b"# LemuniDrive\n\nSelf-test sample workspace.\n")?;
    write(&ws, "Documents/Q4 Report.md", b"# Q4 Report\n\n| Item | Value |\n|---|---|\n| Revenue | 1,280,000 |\n")?;
    write(&ws, "Documents/Meeting Notes.txt", b"2026-12-01 weekly sync\n- storage migration\n- MCP tokens\n")?;
    write(&ws, "Documents/Budget 2027.csv", b"month,amount\n2027-01,12000\n2027-02,13500\n")?;
    write(&ws, "Documents/old-notes.txt", b"old notes\n")?;
    write(&ws, "Photos/Harbor.png", &png(70, 130, 200))?;
    write(&ws, "Photos/Sunset.png", &png(230, 120, 60))?;
    write(&ws, "Photos/Forest.png", &png(60, 150, 90))?;
    write(&ws, "Photos/draft.png", &png(180, 90, 200))?;
    write(&ws, "Code/main.go", b"package main\n\nfunc main() {}\n")?;
    write(&ws, "Code/build.sh", b"#!/bin/sh\necho build\n")?;
    write(&ws, "Installer.zip", &vec![0x5A; 2_400_000])?;
    write(&ws, "Presentation.odp", &vec![0x11; 860_000])?;
    write(&ar, "2025/summary.pdf", &vec![0x25; 120_000])?;
    c.patch("/settings", json!({"local_allowed_roots": [data.join("sample").display().to_string()]})).map_err(e)?;
    c.post("/storages", json!({"name": "Workspace", "driver": "local", "config": {"root": ws.display().to_string()}})).map_err(e)?;
    c.post("/storages", json!({"name": "Archive", "driver": "local", "config": {"root": ar.display().to_string()}})).map_err(e)?;
    c.post("/fs/delete", json!({"path": "/Workspace/Documents/old-notes.txt"})).map_err(e)?;
    c.post("/fs/delete", json!({"path": "/Workspace/Photos/draft.png"})).map_err(e)?;
    let t = c.post("/tasks", json!({"kind": "copy", "src": "/Workspace/Documents", "dst": "/Archive/Documents", "conflict": "overwrite"})).map_err(e)?;
    let _ = c.get_t(&format!("/tasks/{}/wait", lemuni_kit::http::encode(&t.s("id"))), &[("timeout", Some("10".into()))], 20);
    let _ = c.post("/tasks", json!({"kind": "copy", "src": "/Workspace/Missing", "dst": "/Archive/Missing"}));
    c.post("/jobs", json!({"name": "Nightly backup", "kind": "backup", "src": "/Workspace/Documents", "dst": "/Archive/Backups", "interval": 86400, "keep_count": 7, "enabled": true})).map_err(e)?;
    c.post("/jobs", json!({"name": "Photo sync", "kind": "sync", "src": "/Workspace/Photos", "dst": "/Archive/Photos", "cron": "0 2 * * *", "mirror": true, "enabled": true})).map_err(e)?;
    // 示例账号的口令在运行时拼出（只用于临时数据目录里的自测账号）
    let pw = |n: u8| ["Selftest", "Strong", "Pass", &n.to_string()].join("-");
    c.post("/admin/users", json!({"username": "alice", "display_name": "Alice", "password": pw(1)})).map_err(e)?;
    let bob = c.post("/admin/users", json!({"username": "bob", "display_name": "Bob", "password": pw(2)})).map_err(e)?;
    let _ = c.put(&format!("/admin/users/{}/grants", bob.i("id")), json!({"items": [{"path": "/Workspace", "perm": "write"}, {"path": "/Archive/2025", "perm": "read"}]}));
    c.post("/me/tokens", json!({"name": "Claude Code", "scope": {"storages": [{"path": "/", "perm": "write"}], "host_paths": [], "manage": false, "purge": false}})).map_err(e)?;
    c.post("/me/tokens", json!({"name": "Cursor", "scope": {"storages": [{"path": "/Workspace", "perm": "read"}], "host_paths": [], "manage": true, "purge": false}})).map_err(e)?;
    Ok(())
}

/// 设置窗口的一类 → 截图（等这一类加载完）。
async fn settings_shot(id: &str, name: &str) -> Option<Rc<dyn Page>> {
    let sw = crate::settings_window::open(Some(id));
    sw.window.set_default_size(1000, 680);
    let p = sw.page(id);
    let p2 = p.clone();
    if !wait_until(20, move || p2.base().ready()).await {
        fail(name, "timeout");
        return None;
    }
    let err = p.base().state().is_error().then(|| p.base().state().error_text());
    shot(name, &sw.window, err).await;
    Some(p)
}

async fn page_shot(w: &Rc<MainWindow>, id: &str, path: Option<&str>, name: &str) -> Option<Rc<dyn Page>> {
    w.show(id, path.map(String::from));
    let p = w.page(id);
    let p2 = p.clone();
    if !wait_until(20, move || p2.base().ready()).await {
        fail(name, "timeout");
        return None;
    }
    let err = p.base().state().is_error().then(|| p.base().state().error_text());
    shot(name, &w.window, err).await;
    Some(p)
}

async fn sheet_shot(s: &Rc<Sheet>, name: &str, ms: u64) {
    s.win.set_default_size(-1, -1);
    s.present();
    settle(s.win.upcast_ref(), ms).await;
    shot(name, &s.win, None).await;
}

fn close(s: &Rc<Sheet>) {
    s.win.destroy();
}

async fn pages(app: &gtk::Application) {
    // 每种语言重新建窗口（文案在建控件时取）
    if let Some(old) = window::main() {
        old.window.destroy();
    }
    crate::settings_window::discard();
    crate::transfers::clear_finished();
    crate::transfers::inject_demo("Holiday Video.mov", "/Workspace/Videos", "/home/user/Videos/Holiday Video.mov", 734_003_200, 281_018_368);
    let w = MainWindow::new(app);
    w.window.set_default_size(1180, 740);
    w.window.present();
    w.enter_main();
    settle(w.window.upcast_ref(), 400).await;

    page_shot(&w, "files", Some("/"), "01-files-root").await;
    if let Some(p) = page_shot(&w, "files", Some("/Workspace"), "02-files-list").await {
        if let Some(f) = p.clone().as_files() {
            f.set_view_mode("icons");
            settle(w.window.upcast_ref(), 300).await;
            shot("03-files-icons", &w.window, None).await;
            f.set_view_mode("list");
            f.navigate_to("/Workspace/Photos", true);
            let f2 = f.clone();
            wait_until(15, move || f2.base().ready()).await;
            w.search.set_text("o");
            let f2 = f.clone();
            glib::timeout_future(Duration::from_millis(400)).await;
            wait_until(15, move || f2.base().ready()).await;
            shot("04-files-search", &w.window, None).await;
            w.search.set_text("");
            f.navigate_to("/Workspace", true);
            let f2 = f.clone();
            wait_until(15, move || f2.base().ready()).await;
        }
    }
    match state::api::lget("/fs/stat", vec![("path", Some("/Workspace/Documents/Q4 Report.md".into()))]).await {
        Ok(e) => {
            let s = crate::pages::files::info_sheet(e);
            sheet_shot(&s, "05-file-info", 600).await;
            close(&s);
        }
        Err(e) => fail("05-file-info", &e.text()),
    }
    let s = crate::pages::files::share_sheet(vec!["/Workspace/Documents/Q4 Report.md".into()]);
    sheet_shot(&s, "05b-share", 300).await;
    close(&s);
    let (s, _) = crate::pages::files::folder_picker(&tr("files.copy_to"), "/Archive", &tr("files.copy"), false, false);
    sheet_shot(&s, "05c-folder-picker", 900).await;
    close(&s);

    page_shot(&w, "transfers", None, "06-transfers").await;
    page_shot(&w, "trash", None, "07-trash").await;
    page_shot(&w, "jobs", None, "08-jobs").await;
    if let Some(j) = state::api::lget("/jobs", vec![]).await.ok().and_then(|r| r.items().into_iter().next()) {
        let s = crate::pages::jobs::job_editor(Some(j.clone()), || {});
        sheet_shot(&s, "08b-job-editor", 300).await;
        close(&s);
        let s = crate::pages::jobs::runs_sheet(j);
        sheet_shot(&s, "08c-job-runs", 700).await;
        close(&s);
    }
    // 「添加存储…」先选类型
    {
        let s = Sheet::new(&tr("storages.add"), "", 380);
        s.ok.set_visible(false);
        s.body.append(&crate::pages::storages::driver_picker(Rc::new(|_: Value| {}), Rc::new(|| {})));
        sheet_shot(&s, "08d-add-storage-picker", 300).await;
        close(&s);
    }

    // 设置窗口（docs/desktop.md §6.1）：管理功能都在这里
    settings_shot("general", "15-settings-general").await;
    settings_shot("storages", "09-storages").await;
    match state::driver("s3") {
        Some(d) => {
            let s = crate::pages::storages::storage_editor(d, None, || {});
            sheet_shot(&s, "09b-storage-s3", 300).await;
            close(&s);
        }
        None => fail("09b-storage-s3", "no s3 driver"),
    }
    // 每个需要登录的驱动各画一张表单（登录按钮紧跟登录方式、不画 from_auth 字段）
    let mut auth_drivers: Vec<Value> = state::drivers().into_iter().filter(|d| !d.b("hidden") && !d.at("auth").arr("modes").is_empty()).collect();
    auth_drivers.sort_by_key(|d| d.s("id"));
    for d in auth_drivers {
        let name = format!("09c-storage-{}", d.s("id"));
        let s = crate::pages::storages::storage_editor(d, None, || {});
        sheet_shot(&s, &name, 300).await;
        close(&s);
    }
    let exp = fmt::rfc3339(fmt::now() + 118);
    let d = crate::login::LoginDialog::fixed(json!({"kind": "qrcode", "qr_content": "https://lemuni-drive.invalid/selftest-login", "status": "waiting", "expires_at": exp}));
    sheet_shot(&d.sheet, "09d-login-qrcode", 300).await;
    close(&d.sheet);
    let d = crate::login::LoginDialog::fixed(json!({"kind": "url", "url": "https://openapi.baidu.com/device", "user_code": "K7Q2-M9XD", "message": tr("storages.open_url_hint"), "expires_at": fmt::rfc3339(fmt::now() + 540)}));
    sheet_shot(&d.sheet, "09e-login-device-code", 300).await;
    close(&d.sheet);
    let d = crate::login::LoginDialog::fixed(json!({"kind": "webview", "message": tr("login.webview_hint"), "expires_at": fmt::rfc3339(fmt::now() + 600),
        "webview": {"url": "https://passport.baidu.com/v2/?login", "success_cookies": [{"domain": "baidu.com", "name": "BDUSS"}], "cookie_domains": ["baidu.com"], "timeout_sec": 600}}));
    sheet_shot(&d.sheet, "09f-login-webview", 300).await;
    close(&d.sheet);
    // 粘贴类方式：粘贴框在登录步骤里，带 url 时有「打开授权页」
    let d = crate::login::LoginDialog::fixed(json!({"kind": "input", "url": "https://pan.baidu.com/", "message": "Paste the cookie copied from pan.baidu.com",
        "fields": [{"key": "cookie", "label": "登录 Cookie", "label_en": "Cookie", "type": "textarea", "secret": true, "required": true,
            "help": "在浏览器登录 pan.baidu.com 后复制 Cookie（至少包含 BDUSS）。", "help_en": "Copy the cookie from pan.baidu.com after signing in (must include BDUSS)."}]}));
    sheet_shot(&d.sheet, "09g-login-paste", 300).await;
    close(&d.sheet);
    let d = crate::login::LoginDialog::fixed(json!({"kind": "done", "account": "lemon_user"}));
    sheet_shot(&d.sheet, "09h-login-done", 300).await;
    close(&d.sheet);
    if state::has("mounts") {
        settings_shot("mounts", "10-mounts").await;
        let s = crate::pages::mounts::mount_editor(|| {});
        sheet_shot(&s, "10b-mount-editor", 700).await;
        close(&s);
    }
    settings_shot("remotes", "11-remotes").await;
    let s = crate::pages::remotes::remote_editor(None, || {});
    sheet_shot(&s, "11b-remote-add", 300).await;
    close(&s);
    settings_shot("server", "15c-settings-server").await;
    settings_shot("users", "12-users").await;
    if let Some(bob) = state::api::lget("/admin/users", vec![]).await.ok().and_then(|r| r.items().into_iter().find(|u| u.s("username") == "bob")) {
        let id = bob.i("id");
        let s = crate::pages::users::grants_sheet(
            &tr_args("users.grants_title", &[("name", "bob".into())]),
            Box::new(move || Box::pin(async move { state::api::lget(&format!("/admin/users/{id}/grants"), vec![]).await.map(|r| r.items()) })),
            Rc::new(|_| Box::pin(async { Ok(()) })),
        );
        sheet_shot(&s, "12b-grants", 700).await;
        close(&s);
    }
    settings_shot("tokens", "13-tokens").await;
    let s = crate::pages::tokens::token_editor(None, || {});
    sheet_shot(&s, "13b-token-new", 400).await;
    close(&s);
    if let Some(t) = state::api::lget("/me/tokens", vec![]).await.ok().and_then(|r| r.items().into_iter().next()) {
        let s = crate::pages::tokens::token_created("lmd_SELFTESTxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx", &t);
        sheet_shot(&s, "13c-token-created", 300).await;
        close(&s);
    }
    settings_shot("audit", "14-audit").await;
    settings_shot("advanced", "15b-settings-advanced").await;
    let wiz = crate::pages::settings::setup_wizard(|| {});
    sheet_shot(&wiz.sheet, "15d-setup-account", 300).await;
    wiz.show_step("totp", "JBSWY3DPEHPK3PXPJBSWY3DP", "otpauth://totp/LemuniDrive:admin?secret=JBSWY3DPEHPK3PXPJBSWY3DP&issuer=LemuniDrive", Vec::new());
    sheet_shot(&wiz.sheet, "15e-setup-totp", 300).await;
    wiz.show_step("codes", "", "", (1..=10).map(|i| format!("selft-{:05}", i * 7919 % 100000)).collect());
    sheet_shot(&wiz.sheet, "15f-setup-codes", 300).await;
    close(&wiz.sheet);
    settings_shot("about", "16-about").await;
    if let Some(sw) = crate::settings_window::get() {
        sw.window.set_visible(false);
    }

    // 托盘菜单：D-Bus 菜单不能离屏绘制，按同一份内容画成列表
    let tw = gtk::Window::builder().title("tray").default_width(360).build();
    let b = crate::tray::preview();
    crate::ui::margin(&b, 8);
    tw.set_child(Some(&b));
    tw.present();
    settle(tw.upcast_ref(), 300).await;
    shot("17-tray-menu", &tw, None).await;
    tw.destroy();

    // 握手失败的整窗说明
    let bw = gtk::Window::builder().title("LemuniDrive").default_width(720).default_height(460).build();
    bw.set_child(Some(&boot::blocked_view("upgrade_daemon", &tr_args("boot.upgrade_daemon", &[("version", "0.1.0".into())]), "/usr/local/bin/lemuni-drive", |_| {})));
    bw.present();
    settle(bw.upcast_ref(), 300).await;
    shot("18-handshake-blocked", &bw, None).await;
    bw.destroy();

    // 管理服务器模式的横条（不真正连接服务器：只画外观）
    state::with_mut(|s| s.managing = Some(json!({"id": 999, "name": "nas-home", "url": "https://nas.example.com"})));
    w.refresh_banners();
    w.refresh_sidebar();
    settle(w.window.upcast_ref(), 300).await;
    shot("19-managing-banner", &w.window, None).await;
    state::with_mut(|s| s.managing = None);
    w.refresh_banners();
    w.refresh_sidebar();
}
