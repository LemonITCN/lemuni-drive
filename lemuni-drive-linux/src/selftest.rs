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
    write(&ws, "Contract.pdf", &vec![0x25; 340_000])?;
    write(&ws, "Proposal.docx", &vec![0x50; 96_000])?;
    write(&ws, ".hidden-settings", b"hidden\n")?;
    std::fs::create_dir_all(ws.join("Empty")).map_err(|e| e.to_string())?;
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
    if !wait_until(20, move || p2.is_ready()).await {
        fail(name, "timeout");
        return None;
    }
    let err = p.error_text();
    shot(name, &sw.window, err).await;
    Some(p)
}

async fn page_shot(w: &Rc<MainWindow>, id: &str, path: Option<&str>, name: &str) -> Option<Rc<dyn Page>> {
    w.show(id, path.map(String::from));
    let p = w.page(id);
    let p2 = p.clone();
    if !wait_until(20, move || p2.is_ready()).await {
        fail(name, "timeout");
        return None;
    }
    let err = p.error_text();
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

    files_shots(&w).await;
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
    share_shots().await;
    publink_shots(&w).await;
    delete_shots().await;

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
    settings_shot("appearance", "15g-settings-appearance").await;
    // 换一种强调色与紧凑密度再画一次外观页（检查强调色、密度确实生效）
    crate::theme::set_pref("accent", json!("indigo"));
    crate::theme::set_pref("density", json!("compact"));
    if let Some(sw) = crate::settings_window::get() {
        sw.page("appearance").reload();
    }
    settings_shot("appearance", "15h-settings-appearance-indigo").await;
    crate::theme::set_pref("accent", json!("lemon"));
    crate::theme::set_pref("density", json!("comfortable"));
    if let Some(sw) = crate::settings_window::get() {
        sw.page("appearance").reload();
    }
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

/// 等文件页焦点窗格加载完（最多 secs 秒）。
async fn pane_ready(w: &Rc<MainWindow>, secs: u64) -> Option<Rc<crate::pages::pane::Pane>> {
    let f = w.files()?;
    let f2 = f.clone();
    glib::timeout_future(Duration::from_millis(60)).await;
    wait_until(secs, move || f2.focused_pane().is_some_and(|p| p.ready())).await;
    f.focused_pane()
}

/// 文件页（docs/design.md §2–§8）：卡片视图、列表视图、大卡片与缩略图、搜索、分屏、多标签、加载骨架、
/// 空目录、读取失败、账号型存储的桶列表、换强调色后的卡片。
async fn files_shots(w: &Rc<MainWindow>) {
    let lang = lang();
    let _ = lang;
    w.show("files", Some("/Workspace".into()));
    let Some(p) = pane_ready(w, 20).await else {
        fail("01-files-cards", "no pane");
        return;
    };
    p.set_view("cards");
    p.set_card_size(148);
    settle(w.window.upcast_ref(), 300).await;
    shot("01-files-cards", &w.window, p.error_text()).await;
    p.set_view("list");
    settle(w.window.upcast_ref(), 300).await;
    shot("02-files-list", &w.window, p.error_text()).await;
    // 大卡片 + 图片缩略图
    p.navigate_to("/Workspace/Photos", true);
    let p = pane_ready(w, 15).await.unwrap_or(p);
    p.set_view("cards");
    p.set_card_size(224);
    glib::timeout_future(Duration::from_millis(900)).await;
    shot("03-files-cards-large", &w.window, p.error_text()).await;
    p.set_card_size(100);
    settle(w.window.upcast_ref(), 300).await;
    shot("03b-files-cards-small", &w.window, p.error_text()).await;
    p.set_card_size(148);
    // 搜索（列表视图显示位置列）
    p.navigate_to("/Workspace", true);
    let p = pane_ready(w, 15).await.unwrap_or(p);
    p.set_view("list");
    p.search.set_text("o");
    glib::timeout_future(Duration::from_millis(500)).await;
    let p = pane_ready(w, 15).await.unwrap_or(p);
    shot("04-files-search", &w.window, p.error_text()).await;
    p.search.set_text("");
    glib::timeout_future(Duration::from_millis(400)).await;
    let p = pane_ready(w, 15).await.unwrap_or(p);
    p.set_view("cards");
    // 分屏：右边是 Archive 的列表视图
    if let Some(f) = w.files() {
        f.toggle_split();
        glib::timeout_future(Duration::from_millis(200)).await;
        if let Some(right) = f.focused_pane() {
            right.navigate_to("/Archive", true);
            let r2 = right.clone();
            wait_until(15, move || r2.ready()).await;
            right.set_view("list");
        }
        settle(w.window.upcast_ref(), 400).await;
        shot("05a-files-split", &w.window, None).await;
        f.toggle_split();
        // 多个标签
        f.add_tab(vec!["/Archive/2025".into()], 0, 0.5, false);
        f.add_tab(vec!["/Workspace/Documents".into()], 0, 0.5, true);
        let _ = pane_ready(w, 15).await;
        settle(w.window.upcast_ref(), 400).await;
        shot("05b-files-tabs", &w.window, None).await;
        // 加载骨架（卡片 / 列表，后者带「网盘响应较慢」）
        if let Some(cur) = f.focused_pane() {
            cur.set_view("cards");
            cur.show_loading_fixture(false);
            settle(w.window.upcast_ref(), 300).await;
            shot("05c-files-loading-cards", &w.window, None).await;
            cur.set_view("list");
            cur.show_loading_fixture(true);
            settle(w.window.upcast_ref(), 300).await;
            shot("05d-files-loading-list-slow", &w.window, None).await;
            // 空目录
            cur.navigate_to("/Workspace/Empty", true);
            let c2 = cur.clone();
            wait_until(15, move || c2.ready()).await;
            settle(w.window.upcast_ref(), 300).await;
            shot("05e-files-empty", &w.window, None).await;
            // 读取失败（不存在的目录）：内容区内显示原因与「重试」
            cur.navigate_to("/Workspace/Missing Folder", true);
            let c2 = cur.clone();
            wait_until(15, move || c2.ready()).await;
            settle(w.window.upcast_ref(), 300).await;
            let ok = cur.error_text().is_some();
            shot("05f-files-error", &w.window, if ok { None } else { Some("expected an error state".into()) }).await;
            // 账号型存储：第一层是存储桶（内核示例里没有云账号，用固定数据画）
            let acct = if lemuni_kit::strings::is_zh() { "腾讯云账号" } else { "Tencent Cloud" };
            state::with_mut(|s| {
                s.root_entries.push(json!({"name": acct, "path": format!("/{acct}"), "kind": "storage", "driver": "cos_account", "status": "ok", "is_dir": true}));
                s.buckets.insert(acct.to_string(), (3, lemuni_kit::fmt::now()));
            });
            w.refresh_sidebar();
            let buckets: Vec<Value> = [("photos-2026", "ap-shanghai", "STANDARD", "2026-03-02T08:00:00Z"), ("backup-archive", "ap-guangzhou", "ARCHIVE", "2025-11-18T08:00:00Z"), ("web-assets", "ap-beijing", "STANDARD_IA", "2024-06-30T08:00:00Z")]
                .iter()
                .map(|(n, r, c, t)| json!({"name": n, "path": format!("/{acct}/{n}"), "is_dir": true, "size": 0, "mod_time": t, "extra": {"region": r, "storage_class": c, "created": t}}))
                .collect();
            cur.show_fixture(&format!("/{acct}"), buckets.clone(), true);
            cur.set_view("cards");
            settle(w.window.upcast_ref(), 400).await;
            shot("06a-buckets-cards", &w.window, None).await;
            cur.set_view("list");
            cur.show_fixture(&format!("/{acct}"), buckets, true);
            settle(w.window.upcast_ref(), 400).await;
            shot("06b-buckets-list", &w.window, None).await;
            state::with_mut(|s| s.root_entries.retain(|e| e.s("name") != acct));
            w.refresh_sidebar();
            // 换强调色（珊瑚橙）+ 紧凑密度后的卡片视图
            crate::theme::set_pref("accent", json!("coral"));
            crate::theme::set_pref("density", json!("compact"));
            cur.navigate_to("/Workspace", true);
            let c2 = cur.clone();
            wait_until(15, move || c2.ready()).await;
            cur.set_view("cards");
            settle(w.window.upcast_ref(), 400).await;
            shot("06c-files-coral-compact", &w.window, None).await;
            crate::theme::set_pref("accent", json!("lemon"));
            crate::theme::set_pref("density", json!("comfortable"));
        }
        // 只留一个标签，回到 Workspace 的卡片视图
        while f.tab_count() > 1 {
            f.close_current_tab();
        }
        if let Some(cur) = f.focused_pane() {
            cur.navigate_to("/Workspace", true);
            let c2 = cur.clone();
            wait_until(15, move || c2.ready()).await;
            cur.set_view("cards");
        }
    }
}

/// 删除确认框（spec §8.3「删除确认」）：自带回收站、LemuniDrive 模拟的回收站（含「i」说明展开）、
/// 多个存储混合、回收站已关闭。模拟回收站一张用内核真实返回的 /fs/delete-info（示例存储是 local 驱动）。
async fn delete_shots() {
    use crate::pages::delete;
    let zh = strings::is_zh();
    let n = |zh_: &str, en: &str| if zh { zh_.to_string() } else { en.to_string() };
    let one = vec!["Q4 Report.md".to_string()];
    // 自带回收站（百度网盘这类）：没有「i」
    let native = json!({"mode": "native", "days": 30, "can_purge": true, "items": [{"path": n("/我的百度/资料/Q4 Report.md", "/My Baidu/Docs/Q4 Report.md"), "mode": "native", "days": 30, "can_purge": true}]});
    let d = delete::build(&one, Some(&native), false);
    sheet_shot(&d.sheet, "21a-delete-native", 300).await;
    let bad = d.info.is_some();
    close(&d.sheet);
    if bad {
        fail("21a-delete-native", "native mode must not show the info button");
    }
    // 模拟回收站：内核真实返回
    match state::api::post("/fs/delete-info", json!({"paths": ["/Workspace/Documents/Q4 Report.md"]})).await {
        Ok(info) => {
            let d = delete::build(&one, Some(&info), false);
            sheet_shot(&d.sheet, "21b-delete-emulated", 300).await;
            match (&d.info, info.s("mode").as_str()) {
                (Some(i), "emulated") => {
                    // 说明展开：弹出框是独立的表面，单独截图
                    i.popup();
                    match i.popover() {
                        Some(pop) => {
                            settle(pop.upcast_ref(), 300).await;
                            shot("21c-delete-emulated-info", &pop, None).await;
                            pop.popdown();
                        }
                        None => fail("21c-delete-emulated-info", "no popover"),
                    }
                }
                (_, m) => fail("21c-delete-emulated-info", &format!("expected emulated with info button, got mode {m:?}")),
            }
            close(&d.sheet);
        }
        Err(e) => fail("21b-delete-emulated", &e.text()),
    }
    // 多个存储混合（Shift+Delete 进来：默认焦点在「彻底删除」）
    let many: Vec<String> = ["Q4 Report.md", "Budget.xlsx", "IMG_2041.jpg", "notes.txt", "draft.png"].iter().map(|s| s.to_string()).collect();
    let item = |p: &str, m: &str, d: i64| json!({"path": p, "mode": m, "days": d, "can_purge": true});
    let mixed = json!({"mode": "mixed", "days": 30, "can_purge": true, "items": [
        item("/Workspace/Documents/Q4 Report.md", "emulated", 30), item("/Archive/Budget.xlsx", "emulated", 30),
        item(&n("/我的百度/照片/IMG_2041.jpg", "/My Baidu/Photos/IMG_2041.jpg"), "native", 30),
        item("/NAS/notes.txt", "emulated", 30), item("/Scratch/draft.png", "off", 0), item("/Media/x.bin", "emulated", 30)]});
    let d = delete::build(&many, Some(&mixed), true);
    sheet_shot(&d.sheet, "21d-delete-mixed", 300).await;
    if let Some(pop) = d.info.as_ref().and_then(|i| {
        i.popup();
        i.popover()
    }) {
        settle(pop.upcast_ref(), 300).await;
        shot("21e-delete-mixed-info", &pop, None).await;
        pop.popdown();
    } else {
        fail("21e-delete-mixed-info", "no info button");
    }
    close(&d.sheet);
    // 回收站已关闭：只有「彻底删除」与「取消」
    let off = json!({"mode": "off", "days": 0, "can_purge": true, "items": [item("/Workspace/Documents/Q4 Report.md", "off", 0)]});
    let d = delete::build(&one, Some(&off), false);
    sheet_shot(&d.sheet, "21f-delete-off", 300).await;
    close(&d.sheet);
    // 没有 purge 权限、delete-info 取不到
    let no_purge = json!({"mode": "native", "days": 15, "can_purge": false, "items": []});
    let d = delete::build(&one, Some(&no_purge), false);
    sheet_shot(&d.sheet, "21g-delete-no-purge", 300).await;
    close(&d.sheet);
    let d = delete::build(&many, None, false);
    sheet_shot(&d.sheet, "21h-delete-no-info", 300).await;
    close(&d.sheet);
}

fn api_err(code: &str, message: &str) -> lemuni_kit::http::Error {
    lemuni_kit::http::Error::Api { status: 400, code: code.into(), message: message.into(), detail: Value::Null }
}

/// 打开分享链接（spec §8.4「界面」）：内核的 /shares/* 用固定数据代替（不联网），画加载、目录树、已选、
/// 跨网盘中转提示、需要提取码、已失效、不支持的网盘、需要人工验证、没有可用的同网盘存储。
async fn share_shots() {
    use crate::shareopen::ShareDialog;
    let zh = strings::is_zh();
    let baidu = if zh { "百度网盘" } else { "Baidu Netdisk" };
    // 侧栏里加一个百度网盘存储（只画外观，不连接）
    let my_baidu = if zh { "我的百度" } else { "My Baidu" };
    state::with_mut(|s| s.root_entries.push(json!({"name": my_baidu, "path": format!("/{my_baidu}"), "kind": "storage", "driver": "baidu", "status": "ok", "is_dir": true})));
    let text = if zh { "链接: https://pan.baidu.com/s/1LmSelfTestShare 提取码: 8k2d 复制这段内容后打开百度网盘手机App，操作更方便哦" } else { "Link: https://pan.baidu.com/s/1LmSelfTestShare code: 8k2d" };
    let link = json!({"provider": "baidu", "provider_name": baidu, "supported": true, "url": "https://pan.baidu.com/s/1LmSelfTestShare", "id": "1LmSelfTestShare", "has_password": true, "sub_path": ""});
    let n = |zh_: &str, en: &str| if zh { zh_.to_string() } else { en.to_string() };
    let (videos, notes) = (n("课程视频", "Lectures"), n("讲义", "Handouts"));
    let entry = |p: String, dir: bool, size: i64, t: &str| json!({"path": p, "name": lemuni_kit::paths::base(&p), "is_dir": dir, "size": size, "mod_time": t, "id": "x"});
    let root = json!({
        "provider": "baidu", "provider_name": baidu, "link": "https://pan.baidu.com/s/1LmSelfTestShare",
        "info": {"title": n("2026 秋季课程资料", "Autumn 2026 course materials"), "owner": "lemon_teacher", "created": "2026-11-28T10:00:00Z", "expires": "2026-12-28T10:00:00Z", "file_count": 23, "total_size": 4_831_838_208i64},
        "path": "/",
        "entries": [
            entry(format!("/{videos}"), true, -1, "2026-11-27T09:00:00Z"),
            entry(format!("/{notes}"), true, -1, "2026-11-26T09:00:00Z"),
            entry(n("/课程大纲.pdf", "/Syllabus.pdf"), false, 2_202_009, "2026-11-20T09:00:00Z"),
            entry(n("/习题答案.zip", "/Answers.zip"), false, 90_177_536, "2026-11-25T21:30:00Z"),
            entry("/README.txt".into(), false, 1_204, "2026-11-20T09:00:00Z"),
        ],
        "next_cursor": "p2", "truncated": true, "stats": {"files": 3, "dirs": 2, "size": 92_380_749i64},
        "opened_via": my_baidu, "can_save_to": [my_baidu],
    });
    let vids = json!({"path": format!("/{videos}"), "entries": (1..=4).map(|i| entry(format!("/{videos}/{:02}-{}.mp4", i, n("第", "Week ") + &i.to_string() + &n("讲", "")), false, 600_000_000 + i * 37_000_000, "2026-11-27T09:00:00Z")).collect::<Vec<_>>(), "next_cursor": "c2"});

    // 加载中
    let d = ShareDialog::new(text, Some("/Workspace".into()));
    d.apply_links(vec![link.clone()]);
    d.show_loading();
    sheet_shot(&d.sheet, "20a-share-loading", 300).await;
    // 目录树（默认保存到同网盘存储）
    d.apply_inspect(root.clone());
    d.set_target(&format!("/{my_baidu}/{}", n("我的资源/课程", "Saved/Courses")), false);
    sheet_shot(&d.sheet, "20b-share-tree", 300).await;
    // 展开、勾选、正在读取的子目录
    d.fixture_expand(&format!("/{videos}"));
    d.apply_children(&format!("/{videos}"), &vids, false);
    d.fixture_loading_dir(&format!("/{notes}"));
    d.fixture_toggle(&format!("/{videos}"), true);
    d.fixture_toggle(&vids["entries"][1].s("path"), false);
    d.fixture_toggle(&n("/课程大纲.pdf", "/Syllabus.pdf"), true);
    sheet_shot(&d.sheet, "20c-share-selected", 300).await;
    // 目标不是百度网盘：经中转
    d.set_target("/Workspace/Documents", true);
    sheet_shot(&d.sheet, "20d-share-cross", 300).await;
    close(&d.sheet);

    // 需要提取码（填了但不对）
    let d = ShareDialog::new("https://pan.baidu.com/s/1LmSelfTestShare", None);
    d.apply_links(vec![link.clone()]);
    d.set_password("abcd");
    d.apply_error(&api_err("share_password_required", ""));
    sheet_shot(&d.sheet, "20e-share-password", 300).await;
    // 已失效
    d.apply_error(&api_err("share_unavailable", ""));
    sheet_shot(&d.sheet, "20f-share-unavailable", 300).await;
    // 需要人工验证
    d.apply_error(&api_err("verification_required", ""));
    sheet_shot(&d.sheet, "20h-share-verification", 300).await;
    close(&d.sheet);
    // 不支持的网盘
    let d = ShareDialog::new("https://pan.xunlei.com/s/VNselftest", None);
    d.apply_links(vec![json!({"provider": "xunlei", "provider_name": n("迅雷云盘", "Thunder Cloud"), "supported": false, "url": "https://pan.xunlei.com/s/VNselftest", "id": "VNselftest", "has_password": false})]);
    sheet_shot(&d.sheet, "20g-share-unsupported", 300).await;
    close(&d.sheet);
    // 没有可用的同网盘登录存储（这个网盘不能匿名查看）
    let d = ShareDialog::new("https://pan.quark.cn/s/0a1b2c3d4e5f", None);
    d.apply_links(vec![json!({"provider": "quark", "provider_name": n("夸克网盘", "Quark Drive"), "supported": true, "url": "https://pan.quark.cn/s/0a1b2c3d4e5f", "id": "0a1b2c3d4e5f", "has_password": false})]);
    d.apply_error(&api_err("not_supported", ""));
    sheet_shot(&d.sheet, "20i-share-no-storage", 300).await;
    close(&d.sheet);
    state::with_mut(|s| s.root_entries.retain(|e| e.s("name") != my_baidu));
}

/// 访问链接与我的分享（spec §8.5 第 4 条）：内核的 /fs/public-link* 与 /shares 用固定数据代替（不联网）。
/// 画文件菜单（对象存储文件 / 目录、网盘文件）、生成访问链接（私有读带签名、生成结果、CDN 域名不可签名、
/// S3 自定义有效期超上限、权限未知）、导出访问链接（截断提示）、我的分享（含某个存储列出失败）。
async fn publink_shots(w: &Rc<MainWindow>) {
    use crate::publink::LinkDialog;
    let zh = strings::is_zh();
    let n = |zh_: &str, en: &str| if zh { zh_.to_string() } else { en.to_string() };
    let (cos, baidu) = (n("腾讯云图片", "COS Photos"), n("我的百度", "My Baidu"));
    let has_links = lemuni_kit::publink::table_knows_links(&state::drivers());
    if !has_links {
        fail("22-publink", "GET /drivers has no links field (kernel too old)");
    }
    state::with_mut(|s| {
        s.root_entries.push(json!({"name": cos, "path": format!("/{cos}"), "kind": "storage", "driver": "cos", "status": "ok", "is_dir": true}));
        s.root_entries.push(json!({"name": baidu, "path": format!("/{baidu}"), "kind": "storage", "driver": "baidu", "status": "ok", "is_dir": true}));
    });
    w.refresh_sidebar();

    // 文件菜单：按驱动的 links 出现入口
    let file = json!({"name": "Harbor.jpg", "path": format!("/{cos}/photos-2026/Harbor.jpg"), "is_dir": false, "size": 2_480_000, "mod_time": "2026-12-01T08:00:00Z"});
    let dir = json!({"name": "2026", "path": format!("/{cos}/photos-2026/2026"), "is_dir": true, "size": 0, "mod_time": "2026-12-01T08:00:00Z"});
    let pan = json!({"name": "Q4 Report.pdf", "path": format!("/{baidu}/Docs/Q4 Report.pdf"), "is_dir": false, "size": 340_000, "mod_time": "2026-12-01T08:00:00Z"});
    if let Some(p) = w.files().and_then(|f| f.focused_pane()) {
        // （名字，条目，应有：生成访问链接、导出访问链接、分享…）
        for (name, e, want) in [("22a-menu-object-file", &file, [true, false, false]), ("22b-menu-object-dir", &dir, [false, true, false]), ("22c-menu-netdisk-file", &pan, [false, false, true])] {
            let items = p.context_menu(vec![e.clone()]);
            let labels: Vec<String> = items.iter().map(|i| i.label.clone()).collect();
            let has = |k: &str| labels.iter().any(|l| *l == tr(k));
            let got = [has("publink.menu_create"), has("publink.menu_export"), has("files.share")];
            let ok = !has_links || got == want;
            let win = gtk::Window::builder().title("menu").default_width(300).build();
            let b = crate::ui::menu_box(&items, Rc::new(|| {}));
            crate::ui::margin(&b, 6);
            win.set_child(Some(&b));
            win.present();
            settle(win.upcast_ref(), 300).await;
            shot(name, &win, if ok { None } else { Some(format!("unexpected menu: {labels:?}")) }).await;
            win.destroy();
        }
    } else {
        fail("22a-menu-object-file", "no pane");
    }

    let dom = |host: &str, kind: &str, signable: bool, default: bool, note: &str, note_en: &str| json!({"host": host, "scheme": "https", "kind": kind, "signable": signable, "default": default, "note": note, "note_en": note_en});
    let cdn_note = "只能生成公开地址；私有读的存储桶经 CDN 访问需要在 CDN 控制台开启回源鉴权。";
    let cdn_note_en = "Only unsigned public URLs. Private buckets behind a CDN need origin authentication enabled in the CDN console.";
    let cos_info = json!({
        "public": false, "public_source": "bucket_acl", "max_expires_seconds": 0,
        "domains": [
            dom("photos-2026-1250000000.cos.ap-shanghai.myqcloud.com", "default", true, true, "", ""),
            dom("photos-2026-1250000000.cos.accelerate.myqcloud.com", "accelerate", true, false, "", ""),
            dom("img.example.com", "custom_origin", true, false, "", ""),
            dom("cdn.example.com", "cdn", false, false, cdn_note, cdn_note_en),
        ],
        "warnings": ["经 CDN / 自定义域名访问时以存储桶权限为准，对象 ACL 只对默认域名有效。"],
        "warnings_en": ["Through a CDN or custom domain the bucket permission applies; object ACLs only affect the default domain."],
    });
    let path = file.s("path");
    // 私有读：默认带签名、1 小时
    let d = LinkDialog::new(&path, false);
    d.apply_info(cos_info.clone());
    sheet_shot(&d.sheet, "22d-publink-private", 300).await;
    // 生成结果：地址、过期时间、二维码
    let exp = fmt::rfc3339(fmt::now() + 3600);
    d.apply_result(&json!({"url": "https://photos-2026-1250000000.cos.ap-shanghai.myqcloud.com/Harbor.jpg?q-sign-algorithm=sha1&q-ak=AKIDselftest&q-sign-time=1765700000%3B1765703600&q-key-time=1765700000%3B1765703600&q-header-list=&q-url-param-list=&q-signature=0f6c3d2a9b", "domain": "photos-2026-1250000000.cos.ap-shanghai.myqcloud.com", "signed": true, "expires": exp, "public": false}));
    sheet_shot(&d.sheet, "22e-publink-result", 300).await;
    // CDN 域名：不能签名，自动切到不带签名；私有读时警告
    d.select_domain("cdn.example.com");
    d.apply_result(&json!({"url": "https://cdn.example.com/Harbor.jpg", "domain": "cdn.example.com", "signed": false, "public": false}));
    sheet_shot(&d.sheet, "22f-publink-cdn-unsigned", 300).await;
    close(&d.sheet);
    // S3：最长 7 天，自定义超上限；权限未知
    let s3_info = json!({"public": null, "max_expires_seconds": 604800, "domains": [dom("backup.s3.us-east-1.amazonaws.com", "default", true, true, "", ""), dom("files.example.org", "manual", false, false, "S3 签名绑定主机，手填域名只能生成不带签名的地址。", "S3 signatures are bound to the host; manual domains only get unsigned URLs.")]});
    let d = LinkDialog::new(&path, false);
    d.apply_info(s3_info);
    d.set_custom("10", "d");
    sheet_shot(&d.sheet, "22g-publink-s3-custom", 300).await;
    close(&d.sheet);
    // 导出访问链接：公共读默认不带签名；截断提示
    let mut pub_info = cos_info.clone();
    pub_info["public"] = json!(true);
    pub_info["warnings"] = json!([]);
    pub_info["warnings_en"] = json!([]);
    let d = LinkDialog::new(&dir.s("path"), true);
    d.apply_info(pub_info);
    sheet_shot(&d.sheet, "22h-publink-export", 300).await;
    d.set_signed(true);
    d.apply_exported(100000, true, std::path::Path::new("/home/user/Downloads/2026-links.csv"));
    sheet_shot(&d.sheet, "22i-publink-export-truncated", 300).await;
    close(&d.sheet);

    // 我的分享：侧栏「活动」里有入口；列表与某个存储列出失败
    w.show("shares", None);
    let p = w.page("shares");
    let p2 = p.clone();
    wait_until(20, move || p2.is_ready()).await;
    match crate::pages::shares::current() {
        Some(sp) => {
            let t = |d: i64| fmt::rfc3339(fmt::now() - d * 86400);
            let items = vec![
                json!({"id": "s1", "url": "https://pan.baidu.com/s/1LmSelfTestA", "password": "8k2d", "paths": [n("/资料/2026 秋季课程资料", "/Docs/Autumn 2026 course")], "created": t(2), "expires": fmt::rfc3339(fmt::now() + 5 * 86400), "storage": baidu}),
                json!({"id": "s2", "url": "https://pan.baidu.com/s/1LmSelfTestB", "password": "x7p3", "paths": [n("/照片/Harbor.jpg", "/Photos/Harbor.jpg"), n("/照片/Sunset.jpg", "/Photos/Sunset.jpg"), n("/照片/Forest.jpg", "/Photos/Forest.jpg")], "created": t(9), "expires": "0001-01-01T00:00:00Z", "storage": baidu}),
                json!({"id": "s3", "url": "https://1drv.ms/f/s!SelfTest", "paths": ["/Shared/Budget 2027.xlsx"], "created": t(20), "expires": "0001-01-01T00:00:00Z", "storage": "OneDrive"}),
            ];
            let errors = vec![json!({"storage": n("夸克网盘", "Quark"), "code": "auth_expired", "message": n("登录已过期，需要重新登录", "Sign-in expired")})];
            sp.show(items, &errors);
            settle(w.window.upcast_ref(), 300).await;
            shot("22j-my-shares", &w.window, None).await;
        }
        None => fail("22j-my-shares", "page not created"),
    }
    if !crate::publink::has_share_storage() && has_links {
        fail("22j-my-shares", "sidebar entry missing");
    }
    state::with_mut(|s| s.root_entries.retain(|e| e.s("name") != cos && e.s("name") != baidu));
    w.refresh_sidebar();
    w.show("files", Some("/Workspace".into()));
}
