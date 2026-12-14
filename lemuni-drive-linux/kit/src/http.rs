//! 本机控制通道客户端（docs/desktop.md §4.1）：`<数据目录>/daemon.sock` 上的 HTTP/1.1。
//!
//! 每个请求一条连接（`Connection: close`），全部是阻塞调用，由界面放到后台线程执行；
//! 守护进程按 `SO_PEERCRED` 核对对端用户，所以不带 Cookie、不需要登录与 CSRF。
//! 大文件上传下载流式进行（`PUT/GET /fs/content`、断点续传 `/uploads`），不整块进内存。
//! 凭据（Cookie、令牌、密码）只出现在请求体里，本模块不记录任何请求内容。

use std::fmt;
use std::fs::File;
use std::io::{self, BufRead, BufReader, Read, Seek, SeekFrom, Write};
use std::os::unix::net::UnixStream;
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};
use std::time::Duration;

use serde_json::{json, Value};

use crate::json::JsonExt;
use crate::strings::tr;

/// 接口错误（spec §15）：`{"error": {"code", "message", "detail"}}`，message 已是给人看的话。
#[derive(Debug, Clone)]
pub enum Error {
    Api { status: u16, code: String, message: String, detail: Value },
    /// 通道不通（守护进程没运行、socket 不存在、连接被重置）。
    Channel(String),
    Cancelled,
}

impl Error {
    pub fn status(&self) -> u16 {
        match self {
            Error::Api { status, .. } => *status,
            _ => 0,
        }
    }
    pub fn code(&self) -> &str {
        match self {
            Error::Api { code, .. } => code,
            Error::Channel(_) => "channel",
            Error::Cancelled => "cancelled",
        }
    }
    pub fn detail(&self) -> Value {
        match self {
            Error::Api { detail, .. } => detail.clone(),
            _ => Value::Null,
        }
    }
    pub fn is_channel(&self) -> bool {
        matches!(self, Error::Channel(_))
    }
    pub fn is_cancelled(&self) -> bool {
        matches!(self, Error::Cancelled)
    }
    /// 重名冲突（复制、移动、还原、上传）。
    pub fn is_conflict(&self) -> bool {
        self.status() == 409 || self.code() == "exists"
    }
    /// 给人看的文字。
    pub fn text(&self) -> String {
        match self {
            Error::Api { status, code, message, .. } => {
                if !message.is_empty() {
                    return message.clone();
                }
                match code.as_str() {
                    "reauth_required" => tr("err.reauth"),
                    "not_found" => tr("err.not_found"),
                    "forbidden" => tr("err.forbidden"),
                    "" => format!("HTTP {status}"),
                    c => c.to_string(),
                }
            }
            Error::Channel(m) => format!("{}（{m}）", tr("err.channel")),
            Error::Cancelled => tr("err.cancelled"),
        }
    }
}

impl fmt::Display for Error {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(&self.text())
    }
}

impl std::error::Error for Error {}

pub type Result<T> = std::result::Result<T, Error>;

/// 请求体。
pub enum Body {
    None,
    Json(Value),
    Bytes(Vec<u8>, &'static str),
    /// 文件的一段（`len` 为 None 表示到文件末尾）。
    File { path: PathBuf, offset: u64, len: Option<u64> },
}

/// 响应头。
#[derive(Debug, Clone, Default)]
pub struct Head {
    pub status: u16,
    pub headers: Vec<(String, String)>,
}

impl Head {
    pub fn header(&self, name: &str) -> Option<&str> {
        self.headers.iter().find(|(k, _)| k.eq_ignore_ascii_case(name)).map(|(_, v)| v.as_str())
    }
    pub fn ok(&self) -> bool {
        (200..300).contains(&self.status)
    }
}

/// 取消句柄：设置标志并关闭正在使用的连接（阻塞中的读写立即返回）。
#[derive(Clone, Default)]
pub struct Cancel(Arc<CancelInner>);

#[derive(Default)]
struct CancelInner {
    flag: AtomicBool,
    stream: Mutex<Option<UnixStream>>,
}

impl Cancel {
    pub fn new() -> Self {
        Self::default()
    }
    pub fn cancel(&self) {
        self.0.flag.store(true, Ordering::SeqCst);
        if let Ok(mut g) = self.0.stream.lock() {
            if let Some(s) = g.take() {
                let _ = s.shutdown(std::net::Shutdown::Both);
            }
        }
    }
    pub fn is_cancelled(&self) -> bool {
        self.0.flag.load(Ordering::SeqCst)
    }
    fn attach(&self, s: &UnixStream) {
        if let (Ok(mut g), Ok(c)) = (self.0.stream.lock(), s.try_clone()) {
            *g = Some(c);
        }
    }
    fn detach(&self) {
        if let Ok(mut g) = self.0.stream.lock() {
            *g = None;
        }
    }
}

/// 进度回调：(已完成字节, 总字节；未知为 -1)。
pub type Progress<'a> = &'a mut dyn FnMut(i64, i64);

/// 守护进程接口客户端。克隆代价很小，可以在线程之间传递。
#[derive(Clone, Debug)]
pub struct Client {
    pub socket: PathBuf,
    /// `/api/v1`，或「管理服务器」模式下的 `/api/v1/remotes/{id}/proxy`（spec §11）。
    pub prefix: String,
    pub user_agent: String,
    /// 客户端能力（`X-Lemuni-Client-Caps`，docs/drivers.md §3.1）：有内嵌浏览器时为 `webview`。
    pub caps: String,
}

/// 查询串编码：只保留非保留字符与「/」（路径参数读起来清楚），其余百分号编码。
pub fn encode(s: &str) -> String {
    let mut out = String::with_capacity(s.len());
    for b in s.bytes() {
        if b.is_ascii_alphanumeric() || b"-._~/".contains(&b) {
            out.push(b as char);
        } else {
            out.push_str(&format!("%{b:02X}"));
        }
    }
    out
}

const MAX_SMALL_RESPONSE: usize = 64 << 20;

impl Client {
    pub fn new(socket: impl Into<PathBuf>, user_agent: &str) -> Self {
        Client { socket: socket.into(), prefix: "/api/v1".into(), user_agent: user_agent.into(), caps: String::new() }
    }

    /// 经 `/remotes/{id}/proxy` 转发到远程服务器的客户端（spec §11）。
    pub fn proxied(&self, remote_id: i64) -> Client {
        Client { prefix: format!("/api/v1/remotes/{remote_id}/proxy"), ..self.clone() }
    }

    /// 请求目标：前缀 + 路径 + 查询串（值为 None 的参数省略，按键排序）。
    pub fn target(&self, path: &str, query: &[(&str, Option<String>)]) -> String {
        let mut t = format!("{}{}", self.prefix, path);
        let mut q: Vec<(&str, &String)> = query.iter().filter_map(|(k, v)| v.as_ref().map(|v| (*k, v))).collect();
        q.sort_by(|a, b| a.0.cmp(b.0));
        if !q.is_empty() {
            t.push('?');
            t.push_str(&q.iter().map(|(k, v)| format!("{}={}", encode(k), encode(v))).collect::<Vec<_>>().join("&"));
        }
        t
    }

    // ---------- JSON 调用 ----------

    /// 发请求并读完整个响应体；2xx 返回 JSON（空响应为 null），否则返回接口错误。
    pub fn call(&self, method: &str, path: &str, query: &[(&str, Option<String>)], body: Option<Value>, timeout: Duration) -> Result<Value> {
        let b = match body {
            Some(v) => Body::Json(v),
            None if method == "GET" || method == "DELETE" => Body::None,
            None => Body::Json(json!({})),
        };
        let (head, data) = self.raw(method, &self.target(path, query), &[], b, timeout, None)?;
        decode(&head, &data)
    }

    pub fn get(&self, path: &str, query: &[(&str, Option<String>)]) -> Result<Value> {
        self.call("GET", path, query, None, Duration::from_secs(30))
    }
    pub fn get_t(&self, path: &str, query: &[(&str, Option<String>)], secs: u64) -> Result<Value> {
        self.call("GET", path, query, None, Duration::from_secs(secs))
    }
    pub fn post(&self, path: &str, body: Value) -> Result<Value> {
        self.call("POST", path, &[], Some(body), Duration::from_secs(30))
    }
    pub fn post_t(&self, path: &str, body: Value, secs: u64) -> Result<Value> {
        self.call("POST", path, &[], Some(body), Duration::from_secs(secs))
    }
    pub fn patch(&self, path: &str, body: Value) -> Result<Value> {
        self.call("PATCH", path, &[], Some(body), Duration::from_secs(30))
    }
    pub fn put(&self, path: &str, body: Value) -> Result<Value> {
        self.call("PUT", path, &[], Some(body), Duration::from_secs(30))
    }
    pub fn delete(&self, path: &str, query: &[(&str, Option<String>)]) -> Result<Value> {
        self.call("DELETE", path, query, None, Duration::from_secs(30))
    }

    /// 一次请求，读完整个响应体（只用于小响应，上限 64 MiB）。
    pub fn raw(&self, method: &str, target: &str, headers: &[(&str, String)], body: Body, timeout: Duration, cancel: Option<&Cancel>) -> Result<(Head, Vec<u8>)> {
        let mut out = Vec::new();
        let head = self.stream(method, target, headers, body, timeout, cancel, None, &mut |_, chunk| {
            out.extend_from_slice(chunk);
            if out.len() > MAX_SMALL_RESPONSE {
                return Err(io::Error::other("response too large"));
            }
            Ok(true)
        })?;
        Ok((head, out))
    }

    /// 底层：一次请求，响应体按块交给 sink（sink 返回 false 时停止读取）。错误响应的正文同样交给 sink。
    #[allow(clippy::too_many_arguments)]
    pub fn stream(
        &self,
        method: &str,
        target: &str,
        headers: &[(&str, String)],
        body: Body,
        timeout: Duration,
        cancel: Option<&Cancel>,
        mut sent: Option<&mut dyn FnMut(u64)>,
        sink: &mut dyn FnMut(&Head, &[u8]) -> io::Result<bool>,
    ) -> Result<Head> {
        if cancel.is_some_and(|c| c.is_cancelled()) {
            return Err(Error::Cancelled);
        }
        let conn = connect(&self.socket, timeout)?;
        if let Some(c) = cancel {
            c.attach(&conn);
        }
        let res = self.exchange(&conn, method, target, headers, body, &mut sent, sink);
        if let Some(c) = cancel {
            c.detach();
        }
        let _ = conn.shutdown(std::net::Shutdown::Both);
        match res {
            Ok(h) => Ok(h),
            Err(e) if cancel.is_some_and(|c| c.is_cancelled()) => {
                let _ = e;
                Err(Error::Cancelled)
            }
            Err(e) => Err(e),
        }
    }

    #[allow(clippy::too_many_arguments)]
    fn exchange(
        &self,
        conn: &UnixStream,
        method: &str,
        target: &str,
        headers: &[(&str, String)],
        body: Body,
        sent: &mut Option<&mut dyn FnMut(u64)>,
        sink: &mut dyn FnMut(&Head, &[u8]) -> io::Result<bool>,
    ) -> Result<Head> {
        let ch = |e: io::Error| Error::Channel(e.to_string());
        let (len, ctype): (Option<u64>, Option<&str>) = match &body {
            Body::None => (None, None),
            Body::Json(v) => (Some(serde_json::to_vec(v).map(|b| b.len() as u64).unwrap_or(0)), Some("application/json")),
            Body::Bytes(b, t) => (Some(b.len() as u64), Some(*t)),
            Body::File { path, offset, len } => {
                let size = std::fs::metadata(path).map_err(|e| Error::Channel(e.to_string()))?.len();
                let n = len.unwrap_or(size.saturating_sub(*offset)).min(size.saturating_sub(*offset));
                (Some(n), Some("application/octet-stream"))
            }
        };
        let mut req = format!("{method} {target} HTTP/1.1\r\nHost: lemuni-drive\r\nUser-Agent: {}\r\nConnection: close\r\n", self.user_agent);
        if !headers.iter().any(|(k, _)| k.eq_ignore_ascii_case("accept")) {
            req.push_str("Accept: application/json\r\n");
        }
        if !self.caps.is_empty() {
            req.push_str(&format!("X-Lemuni-Client-Caps: {}\r\n", self.caps));
        }
        for (k, v) in headers {
            // 头里不允许换行（防止注入）
            if v.contains(['\r', '\n']) || k.contains(['\r', '\n', ':']) {
                continue;
            }
            req.push_str(&format!("{k}: {v}\r\n"));
        }
        if let Some(t) = ctype {
            req.push_str(&format!("Content-Type: {t}\r\n"));
        }
        if let Some(n) = len {
            req.push_str(&format!("Content-Length: {n}\r\n"));
        }
        req.push_str("\r\n");
        // 发送请求；服务端可能不读完请求体就回错误（例如 409 冲突）并关闭连接，这时写会失败（EPIPE），
        // 但错误响应已经在接收缓冲里：先照常去读响应，读不到才按通道错误处理。
        let send = |w: &mut &UnixStream, sent: &mut Option<&mut dyn FnMut(u64)>| -> Result<()> {
            w.write_all(req.as_bytes()).map_err(ch)?;
            match body {
                Body::None => {}
                Body::Json(v) => {
                    w.write_all(&serde_json::to_vec(&v).unwrap_or_default()).map_err(ch)?;
                }
                Body::Bytes(b, _) => w.write_all(&b).map_err(ch)?,
                Body::File { path, offset, .. } => {
                    let mut f = File::open(&path).map_err(|e| Error::Channel(e.to_string()))?;
                    f.seek(SeekFrom::Start(offset)).map_err(ch)?;
                    let mut left = len.unwrap_or(0);
                    let mut buf = vec![0u8; 256 * 1024];
                    let mut done = 0u64;
                    while left > 0 {
                        let want = (buf.len() as u64).min(left) as usize;
                        let n = f.read(&mut buf[..want]).map_err(ch)?;
                        if n == 0 {
                            return Err(Error::Channel("file shrank while uploading".into()));
                        }
                        w.write_all(&buf[..n]).map_err(ch)?;
                        left -= n as u64;
                        done += n as u64;
                        if let Some(s) = sent.as_mut() {
                            s(done);
                        }
                    }
                }
            }
            w.flush().map_err(ch)
        };
        let mut w = conn;
        let sent_result = send(&mut w, sent);

        let mut r = BufReader::with_capacity(64 * 1024, conn);
        let head = match read_head(&mut r) {
            Ok(h) => h,
            Err(e) => return Err(sent_result.err().unwrap_or_else(|| ch(e))),
        };
        if sent_result.is_err() && head.ok() {
            // 请求没发完却回了成功：不可信
            return Err(sent_result.err().unwrap_or(Error::Channel("request not fully sent".into())));
        }
        let no_body = method == "HEAD" || head.status == 204 || head.status == 304 || (100..200).contains(&head.status);
        if no_body {
            return Ok(head);
        }
        let chunked = head.header("transfer-encoding").is_some_and(|v| v.to_ascii_lowercase().contains("chunked"));
        let length = head.header("content-length").and_then(|v| v.trim().parse::<u64>().ok());
        let mut buf = vec![0u8; 64 * 1024];
        if chunked {
            loop {
                let mut line = String::new();
                if r.read_line(&mut line).map_err(ch)? == 0 {
                    return Err(Error::Channel("unexpected end of chunked body".into()));
                }
                let size = u64::from_str_radix(line.trim().split(';').next().unwrap_or("").trim(), 16)
                    .map_err(|_| Error::Channel("bad chunk size".into()))?;
                if size == 0 {
                    // 跳过尾部字段
                    loop {
                        let mut t = String::new();
                        if r.read_line(&mut t).map_err(ch)? == 0 || t.trim().is_empty() {
                            break;
                        }
                    }
                    break;
                }
                let mut left = size;
                while left > 0 {
                    let want = (buf.len() as u64).min(left) as usize;
                    let n = r.read(&mut buf[..want]).map_err(ch)?;
                    if n == 0 {
                        return Err(Error::Channel("unexpected end of chunk".into()));
                    }
                    left -= n as u64;
                    if !sink(&head, &buf[..n]).map_err(ch)? {
                        return Ok(head);
                    }
                }
                let mut crlf = [0u8; 2];
                r.read_exact(&mut crlf).map_err(ch)?;
            }
        } else if let Some(mut left) = length {
            while left > 0 {
                let want = (buf.len() as u64).min(left) as usize;
                let n = r.read(&mut buf[..want]).map_err(ch)?;
                if n == 0 {
                    return Err(Error::Channel("unexpected end of body".into()));
                }
                left -= n as u64;
                if !sink(&head, &buf[..n]).map_err(ch)? {
                    return Ok(head);
                }
            }
        } else {
            loop {
                let n = r.read(&mut buf).map_err(ch)?;
                if n == 0 {
                    break;
                }
                if !sink(&head, &buf[..n]).map_err(ch)? {
                    break;
                }
            }
        }
        Ok(head)
    }

    // ---------- 文件内容 ----------

    /// 上传本机文件到统一路径（`PUT /fs/content`，流式发送）。conflict：error / overwrite / skip / rename。
    pub fn upload(&self, file: &Path, path: &str, conflict: &str, mod_time: Option<String>, cancel: Option<&Cancel>, progress: Progress) -> Result<Value> {
        let size = std::fs::metadata(file).map(|m| m.len() as i64).unwrap_or(-1);
        let t = self.target("/fs/content", &[("path", Some(path.into())), ("conflict", Some(conflict.into())), ("mod_time", mod_time)]);
        let mut out = Vec::new();
        let mut sent = |n: u64| progress(n as i64, size);
        let head = self.stream("PUT", &t, &[], Body::File { path: file.into(), offset: 0, len: None }, Duration::from_secs(300), cancel, Some(&mut sent), &mut |_, c| {
            out.extend_from_slice(c);
            Ok(out.len() < MAX_SMALL_RESPONSE)
        })?;
        decode(&head, &out)
    }

    /// 断点续传上传（`POST /uploads` → `PUT /uploads/{id}?offset=` 分段 → `complete`），大文件用。
    /// 取消时删除服务端的上传会话，正式路径上不会留下半个文件。
    pub fn resumable_upload(&self, file: &Path, path: &str, conflict: &str, mod_time: Option<String>, cancel: Option<&Cancel>, progress: Progress) -> Result<Value> {
        let size = std::fs::metadata(file).map_err(|e| Error::Channel(e.to_string()))?.len() as i64;
        let mut body = json!({"path": path, "size": size, "conflict": conflict});
        if let Some(m) = &mod_time {
            body["mod_time"] = json!(m);
        }
        let s = self.post("/uploads", body)?;
        let id = s.s("id");
        let mut offset = s.i("offset");
        let part = if s.i("part_size") > 0 { s.i("part_size") } else { 16 << 20 };
        let mut run = || -> Result<Value> {
            while offset < size {
                if cancel.is_some_and(|c| c.is_cancelled()) {
                    return Err(Error::Cancelled);
                }
                let len = part.min(size - offset);
                let base = offset;
                let t = self.target(&format!("/uploads/{}", encode(&id)), &[("offset", Some(offset.to_string()))]);
                let mut out = Vec::new();
                let mut sent = |n: u64| progress(base + n as i64, size);
                let head = self.stream("PUT", &t, &[], Body::File { path: file.into(), offset: offset as u64, len: Some(len as u64) }, Duration::from_secs(600), cancel, Some(&mut sent), &mut |_, c| {
                    out.extend_from_slice(c);
                    Ok(out.len() < MAX_SMALL_RESPONSE)
                })?;
                if !head.ok() {
                    // 偏移不符时按服务端已接收的字节数继续（spec §15.1 /uploads/{id}，detail.offset）
                    let e = serde_json::from_slice::<Value>(&out).unwrap_or(Value::Null);
                    let d = e.at("error").at("detail");
                    if d.has("offset") && d.i("offset") != base {
                        offset = d.i("offset");
                        continue;
                    }
                    decode(&head, &out)?;
                }
                let r = serde_json::from_slice::<Value>(&out).unwrap_or(Value::Null);
                offset = if r.has("offset") { r.i("offset") } else { offset + len };
            }
            self.post_t(&format!("/uploads/{}/complete", encode(&id)), json!({}), 600)
        };
        let res = run();
        if let Err(e) = &res {
            if e.is_cancelled() {
                let _ = self.delete(&format!("/uploads/{}", encode(&id)), &[]);
            }
        }
        res
    }

    /// 下载统一路径的文件到本机：先写 `<名字>.lemuni-part`，完成后改名，失败或取消时删除半截文件。
    pub fn download(&self, path: &str, to: &Path, cancel: Option<&Cancel>, progress: Progress) -> Result<()> {
        let part = to.with_file_name(format!("{}.lemuni-part", to.file_name().map(|n| n.to_string_lossy().to_string()).unwrap_or_default()));
        let mut f = File::create(&part).map_err(|e| Error::Channel(e.to_string()))?;
        let mut total = -1i64;
        let mut done = 0i64;
        let mut err_body = Vec::new();
        let t = self.target("/fs/content", &[("path", Some(path.into()))]);
        let res = self.stream("GET", &t, &[("Accept", "*/*".into())], Body::None, Duration::from_secs(120), cancel, None, &mut |h, chunk| {
            if !h.ok() {
                err_body.extend_from_slice(chunk);
                return Ok(err_body.len() < (1 << 20));
            }
            if total < 0 {
                total = h.header("content-length").and_then(|v| v.parse().ok()).unwrap_or(-1);
            }
            f.write_all(chunk)?;
            done += chunk.len() as i64;
            progress(done, total);
            Ok(true)
        });
        drop(f);
        let fail = |e: Error| {
            let _ = std::fs::remove_file(&part);
            Err(e)
        };
        let head = match res {
            Ok(h) => h,
            Err(e) => return fail(e),
        };
        if !head.ok() {
            return fail(decode(&head, &err_body).err().unwrap_or(Error::Channel(format!("HTTP {}", head.status))));
        }
        if total >= 0 && done != total {
            return fail(Error::Channel("download incomplete".into()));
        }
        std::fs::rename(&part, to).map_err(|e| Error::Channel(e.to_string()))
    }

    /// 读文件开头（文本预览）。
    pub fn read_prefix(&self, path: &str, max: usize) -> Result<Vec<u8>> {
        let t = self.target("/fs/content", &[("path", Some(path.into()))]);
        let mut out = Vec::new();
        let head = self.stream("GET", &t, &[("Range", format!("bytes=0-{}", max.saturating_sub(1))), ("Accept", "*/*".into())], Body::None, Duration::from_secs(60), None, None, &mut |_, c| {
            out.extend_from_slice(c);
            Ok(out.len() <= max)
        })?;
        if !head.ok() {
            decode(&head, &out)?;
        }
        out.truncate(max);
        Ok(out)
    }

    /// 把响应流式写进本机文件（导出 CSV 等）。
    pub fn save_to(&self, target: &str, accept: &str, to: &Path, timeout: Duration) -> Result<()> {
        let mut f = File::create(to).map_err(|e| Error::Channel(e.to_string()))?;
        let mut err_body = Vec::new();
        let head = self.stream("GET", target, &[("Accept", accept.into())], Body::None, timeout, None, None, &mut |h, c| {
            if h.ok() {
                f.write_all(c)?;
            } else {
                err_body.extend_from_slice(c);
            }
            Ok(true)
        });
        match head {
            Ok(h) if h.ok() => Ok(()),
            Ok(h) => {
                let _ = std::fs::remove_file(to);
                decode(&h, &err_body).map(|_| ())
            }
            Err(e) => {
                let _ = std::fs::remove_file(to);
                Err(e)
            }
        }
    }
}

impl Client {
    /// POST JSON，把成功的响应体流式写进本机文件（导出访问链接）：先写 `<名字>.lemuni-part`，完成后改名；
    /// 失败时删除半截文件并返回接口错误。返回响应头（调用方读 X-Lemuni-Truncated 等）。
    pub fn post_to_file(&self, path: &str, body: Value, to: &Path, timeout: Duration, cancel: Option<&Cancel>) -> Result<Head> {
        let part = to.with_file_name(format!("{}.lemuni-part", to.file_name().map(|n| n.to_string_lossy().to_string()).unwrap_or_default()));
        let mut f = File::create(&part).map_err(|e| Error::Channel(e.to_string()))?;
        let mut err_body = Vec::new();
        let t = self.target(path, &[]);
        let res = self.stream("POST", &t, &[("Accept", "*/*".into())], Body::Json(body), timeout, cancel, None, &mut |h, c| {
            if h.ok() {
                f.write_all(c)?;
            } else {
                err_body.extend_from_slice(c);
            }
            Ok(true)
        });
        drop(f);
        match res {
            Ok(h) if h.ok() => {
                std::fs::rename(&part, to).map_err(|e| Error::Channel(e.to_string()))?;
                Ok(h)
            }
            Ok(h) => {
                let _ = std::fs::remove_file(&part);
                decode(&h, &err_body).map(|_| h)
            }
            Err(e) => {
                let _ = std::fs::remove_file(&part);
                Err(e)
            }
        }
    }
}

/// 2xx 返回 JSON，否则返回接口错误。
pub fn decode(head: &Head, data: &[u8]) -> Result<Value> {
    let j = if data.is_empty() { Value::Null } else { serde_json::from_slice::<Value>(data).unwrap_or(Value::Null) };
    if head.ok() {
        return Ok(j);
    }
    let e = j.at("error");
    let message = if e.is_null() {
        String::from_utf8_lossy(&data[..data.len().min(300)]).trim().to_string()
    } else {
        e.s("message")
    };
    Err(Error::Api { status: head.status, code: e.s("code"), message, detail: e.at("detail").clone() })
}

fn connect(socket: &Path, timeout: Duration) -> Result<UnixStream> {
    // Linux 的 sun_path 上限 108 字节（含结尾 0）
    if socket.as_os_str().len() >= 108 {
        return Err(Error::Channel(format!("socket path too long: {}", socket.display())));
    }
    let s = UnixStream::connect(socket).map_err(|e| Error::Channel(e.to_string()))?;
    s.set_read_timeout(Some(timeout)).map_err(|e| Error::Channel(e.to_string()))?;
    s.set_write_timeout(Some(timeout)).map_err(|e| Error::Channel(e.to_string()))?;
    Ok(s)
}

fn read_head(r: &mut impl BufRead) -> io::Result<Head> {
    let mut line = String::new();
    if r.read_line(&mut line)? == 0 {
        return Err(io::Error::new(io::ErrorKind::UnexpectedEof, "connection closed"));
    }
    let mut parts = line.split_whitespace();
    let proto = parts.next().unwrap_or("");
    if !proto.starts_with("HTTP/") {
        return Err(io::Error::new(io::ErrorKind::InvalidData, "bad status line"));
    }
    let status = parts.next().and_then(|s| s.parse::<u16>().ok()).ok_or_else(|| io::Error::new(io::ErrorKind::InvalidData, "bad status"))?;
    let mut headers = Vec::new();
    loop {
        let mut h = String::new();
        if r.read_line(&mut h)? == 0 {
            break;
        }
        let h = h.trim_end_matches(['\r', '\n']);
        if h.is_empty() {
            break;
        }
        if let Some((k, v)) = h.split_once(':') {
            headers.push((k.trim().to_string(), v.trim().to_string()));
        }
        if headers.len() > 200 {
            return Err(io::Error::new(io::ErrorKind::InvalidData, "too many headers"));
        }
    }
    Ok(Head { status, headers })
}

#[cfg(test)]
pub(crate) mod tests {
    use super::*;
    use std::os::unix::net::UnixListener;
    use std::thread;

    /// 一次性的假守护进程：接受一个连接，读完请求，按 respond 写回原始响应。返回 (socket 路径, 收到的请求)。
    pub fn fake_server(responses: Vec<Vec<u8>>) -> (PathBuf, thread::JoinHandle<Vec<String>>) {
        let dir = std::env::temp_dir().join(format!("lmk{}{}", std::process::id(), rand_suffix()));
        std::fs::create_dir_all(&dir).unwrap();
        let sock = dir.join("d.sock");
        let l = UnixListener::bind(&sock).unwrap();
        let h = thread::spawn(move || {
            let mut reqs = Vec::new();
            for resp in responses {
                let (mut c, _) = l.accept().unwrap();
                let mut r = BufReader::new(c.try_clone().unwrap());
                let mut req = String::new();
                let mut len = 0usize;
                loop {
                    let mut line = String::new();
                    if r.read_line(&mut line).unwrap() == 0 {
                        break;
                    }
                    if line.to_ascii_lowercase().starts_with("content-length:") {
                        len = line[15..].trim().parse().unwrap();
                    }
                    req.push_str(&line);
                    if line == "\r\n" {
                        break;
                    }
                }
                let mut body = vec![0u8; len];
                r.read_exact(&mut body).unwrap();
                req.push_str(&String::from_utf8_lossy(&body));
                reqs.push(req);
                c.write_all(&resp).unwrap();
            }
            reqs
        });
        (sock, h)
    }

    fn resp(status: &str, body: &str) -> Vec<u8> {
        format!("HTTP/1.1 {status}\r\nContent-Length: {}\r\n\r\n{body}", body.len()).into_bytes()
    }

    fn rand_suffix() -> u64 {
        use std::time::{SystemTime, UNIX_EPOCH};
        SystemTime::now().duration_since(UNIX_EPOCH).unwrap().subsec_nanos() as u64
    }

    #[test]
    fn encode_query() {
        assert_eq!(encode("/百度 网盘/a&b"), "/%E7%99%BE%E5%BA%A6%20%E7%BD%91%E7%9B%98/a%26b");
        let c = Client::new("/tmp/x.sock", "t");
        assert_eq!(c.target("/fs/list", &[("path", Some("/a b".into())), ("cursor", None), ("limit", Some("10".into()))]), "/api/v1/fs/list?limit=10&path=/a%20b");
        assert_eq!(c.proxied(7).target("/info", &[]), "/api/v1/remotes/7/proxy/info");
    }

    #[test]
    fn call_json_and_errors() {
        let ok = b"HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 11\r\n\r\n{\"a\":\"\xe4\xb8\xad\"}".to_vec();
        let chunked = b"HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n4\r\n{\"b\"\r\n4\r\n:1}\n\r\n0\r\n\r\n".to_vec();
        let err = resp("409 Conflict", r#"{"error":{"code":"exists","message":"already","detail":{"offset":5}}}"#);
        let (sock, h) = fake_server(vec![ok, chunked, err]);
        let mut c = Client::new(&sock, "LemuniDrive-Linux/test");
        c.caps = "webview".into();
        let v = c.get("/info", &[]).unwrap();
        assert_eq!(v.s("a"), "中");
        let v = c.post("/x", json!({"k": "v"})).unwrap();
        assert_eq!(v.i("b"), 1);
        let e = c.post("/y", json!({})).unwrap_err();
        assert!(e.is_conflict());
        assert_eq!(e.text(), "already");
        assert_eq!(e.detail().i("offset"), 5);
        let reqs = h.join().unwrap();
        assert!(reqs[0].starts_with("GET /api/v1/info HTTP/1.1\r\n"));
        assert!(reqs[0].contains("X-Lemuni-Client-Caps: webview"));
        assert!(reqs[1].contains("Content-Type: application/json"));
        assert!(reqs[1].ends_with("{\"k\":\"v\"}"));
    }

    #[test]
    fn channel_error_when_no_daemon() {
        let c = Client::new("/nonexistent/lemuni/daemon.sock", "t");
        assert!(c.get("/info", &[]).unwrap_err().is_channel());
    }

    #[test]
    fn upload_and_download_stream() {
        let dir = std::env::temp_dir().join(format!("lmkf{}", rand_suffix()));
        std::fs::create_dir_all(&dir).unwrap();
        let src = dir.join("a.bin");
        std::fs::write(&src, vec![7u8; 300_000]).unwrap();
        let up = resp("200 OK", r#"{"path":"/s/a.bin"}"#);
        let mut dl = b"HTTP/1.1 200 OK\r\nContent-Length: 5\r\n\r\n".to_vec();
        dl.extend_from_slice(b"hello");
        let dl_err = resp("404 Not Found", r#"{"error":{"code":"not_found","message":"gone"}}"#);
        let (sock, h) = fake_server(vec![up, dl, dl_err]);
        let c = Client::new(&sock, "t");
        let mut last = (0, 0);
        let r = c.upload(&src, "/s/a.bin", "error", None, None, &mut |d, t| last = (d, t)).unwrap();
        assert_eq!(r.s("path"), "/s/a.bin");
        assert_eq!(last, (300_000, 300_000));
        let out = dir.join("b.txt");
        c.download("/s/b.txt", &out, None, &mut |_, _| {}).unwrap();
        assert_eq!(std::fs::read(&out).unwrap(), b"hello");
        let out2 = dir.join("c.txt");
        let e = c.download("/s/c.txt", &out2, None, &mut |_, _| {}).unwrap_err();
        assert_eq!(e.text(), "gone");
        assert!(!out2.exists());
        assert!(!dir.join("c.txt.lemuni-part").exists());
        let reqs = h.join().unwrap();
        assert!(reqs[0].starts_with("PUT /api/v1/fs/content?conflict=error&path=/s/a.bin HTTP/1.1"));
        assert!(reqs[0].contains("Content-Length: 300000"));
    }

    #[test]
    fn post_to_file_export() {
        let dir = std::env::temp_dir().join(format!("lmkx{}", rand_suffix()));
        std::fs::create_dir_all(&dir).unwrap();
        let ok = b"HTTP/1.1 200 OK\r\nContent-Type: text/plain; charset=utf-8\r\nX-Lemuni-Count: 2\r\nX-Lemuni-Truncated: true\r\nTransfer-Encoding: chunked\r\n\r\n6\r\nhttp:a\r\n7\r\n\nhttp:b\r\n0\r\n\r\n".to_vec();
        let bad = resp("400 Bad Request", r#"{"error":{"code":"bad_request","message":"too long"}}"#);
        let (sock, h) = fake_server(vec![ok, bad]);
        let c = Client::new(&sock, "t");
        let out = dir.join("photos-links.txt");
        let head = c.post_to_file("/fs/public-link/export", json!({"path": "/COS/photos", "format": "txt"}), &out, Duration::from_secs(5), None).unwrap();
        assert_eq!(head.header("x-lemuni-count"), Some("2"));
        assert_eq!(head.header("X-Lemuni-Truncated"), Some("true"));
        assert_eq!(std::fs::read_to_string(&out).unwrap(), "http:a\nhttp:b");
        let out2 = dir.join("x.csv");
        let e = c.post_to_file("/fs/public-link/export", json!({}), &out2, Duration::from_secs(5), None).unwrap_err();
        assert_eq!(e.text(), "too long");
        assert!(!out2.exists());
        assert!(!dir.join("x.csv.lemuni-part").exists());
        let reqs = h.join().unwrap();
        assert!(reqs[0].starts_with("POST /api/v1/fs/public-link/export HTTP/1.1"));
        assert!(reqs[0].ends_with(r#"{"format":"txt","path":"/COS/photos"}"#) || reqs[0].ends_with(r#"{"path":"/COS/photos","format":"txt"}"#));
    }

    #[test]
    fn cancel_before_start() {
        let c = Client::new("/nonexistent.sock", "t");
        let k = Cancel::new();
        k.cancel();
        let e = c.stream("GET", "/", &[], Body::None, Duration::from_secs(1), Some(&k), None, &mut |_, _| Ok(true)).unwrap_err();
        assert!(e.is_cancelled());
    }
}
