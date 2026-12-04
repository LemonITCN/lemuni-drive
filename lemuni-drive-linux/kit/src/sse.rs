//! 事件流 `GET /api/v1/events`（spec §15.3，`text/event-stream`）：增量解析与断线重连。
//! 断开后每 2 秒重连（docs/desktop.md §3「断线」），重连成功由界面全量刷新当前页。

use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::Arc;
use std::thread;
use std::time::Duration;

use serde_json::Value;

use crate::http::{Body, Cancel, Client};

/// SSE 增量解析：按空行分帧，`event:` 类型，`data:` 可多行，`:` 开头的是注释（保活）。
/// 按字节找换行（多字节 UTF-8 字符可能被拆在两块里，不能先转字符串）。
#[derive(Default)]
pub struct Parser {
    pending: Vec<u8>,
    event: String,
    data: Vec<String>,
}

impl Parser {
    pub fn feed(&mut self, chunk: &[u8]) -> Vec<(String, String)> {
        self.pending.extend_from_slice(chunk);
        let mut out = Vec::new();
        while let Some(nl) = self.pending.iter().position(|&b| b == b'\n') {
            let mut line: Vec<u8> = self.pending.drain(..=nl).collect();
            line.pop();
            if line.last() == Some(&b'\r') {
                line.pop();
            }
            let line = String::from_utf8_lossy(&line).to_string();
            if line.is_empty() {
                if !self.data.is_empty() || !self.event.is_empty() {
                    let ev = if self.event.is_empty() { "message".to_string() } else { std::mem::take(&mut self.event) };
                    out.push((ev, self.data.join("\n")));
                }
                self.event.clear();
                self.data.clear();
                continue;
            }
            if line.starts_with(':') {
                continue;
            }
            let (field, value) = match line.find(':') {
                Some(i) => {
                    let v = &line[i + 1..];
                    (line[..i].to_string(), v.strip_prefix(' ').unwrap_or(v).to_string())
                }
                None => (line.clone(), String::new()),
            };
            match field.as_str() {
                "event" => self.event = value,
                "data" => self.data.push(value),
                _ => {}
            }
        }
        // 防御：一直没有换行的超长数据丢掉
        if self.pending.len() > 8 << 20 {
            self.pending.clear();
        }
        out
    }
}

/// 事件流长连接（后台线程）。回调在后台线程里调用，界面自己转回主线程。
pub struct EventStream {
    running: Arc<AtomicBool>,
    cancel: Arc<std::sync::Mutex<Cancel>>,
}

impl EventStream {
    pub fn start(client: Client, on_event: impl Fn(String, Value) + Send + 'static, on_state: impl Fn(bool) + Send + 'static) -> Self {
        let running = Arc::new(AtomicBool::new(true));
        let cancel = Arc::new(std::sync::Mutex::new(Cancel::new()));
        let (r, c) = (running.clone(), cancel.clone());
        let _ = thread::Builder::new().name("lemuni-events".into()).spawn(move || {
            while r.load(Ordering::SeqCst) {
                let k = Cancel::new();
                if let Ok(mut g) = c.lock() {
                    *g = k.clone();
                }
                let mut connected = false;
                let mut parser = Parser::default();
                let target = client.target("/events", &[]);
                let res = client.stream("GET", &target, &[("Accept", "text/event-stream".into())], Body::None, Duration::from_secs(90), Some(&k), None, &mut |h, chunk| {
                    if !h.ok() {
                        return Ok(false);
                    }
                    if !connected {
                        connected = true;
                        on_state(true);
                    }
                    for (t, d) in parser.feed(chunk) {
                        let v = serde_json::from_str::<Value>(&d).unwrap_or(Value::Null);
                        on_event(t, v);
                    }
                    Ok(r.load(Ordering::SeqCst))
                });
                let _ = res;
                if connected || r.load(Ordering::SeqCst) {
                    on_state(false);
                }
                for _ in 0..10 {
                    if !r.load(Ordering::SeqCst) {
                        break;
                    }
                    thread::sleep(Duration::from_millis(200));
                }
            }
        });
        EventStream { running, cancel }
    }

    pub fn stop(&self) {
        self.running.store(false, Ordering::SeqCst);
        if let Ok(g) = self.cancel.lock() {
            g.cancel();
        }
    }
}

impl Drop for EventStream {
    fn drop(&mut self) {
        self.stop();
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn parse_frames_split_anywhere() {
        let raw = "event: task.progress\ndata: {\"id\":\"t1\",\"name\":\"中文\"}\n\n: keepalive\n\ndata: a\ndata: b\n\nevent: x\r\ndata: 1\r\n\r\n";
        let bytes = raw.as_bytes();
        // 逐字节喂入，验证多字节字符被拆开也没问题
        let mut p = Parser::default();
        let mut out = Vec::new();
        for b in bytes {
            out.extend(p.feed(std::slice::from_ref(b)));
        }
        assert_eq!(out.len(), 3);
        assert_eq!(out[0].0, "task.progress");
        assert!(out[0].1.contains("中文"));
        assert_eq!(out[1], ("message".to_string(), "a\nb".to_string()));
        assert_eq!(out[2], ("x".to_string(), "1".to_string()));
    }

    #[test]
    fn stream_reconnects_and_delivers() {
        let body = "event: fs.changed\ndata: {\"path\":\"/a\"}\n\n";
        let resp = format!("HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nTransfer-Encoding: chunked\r\n\r\n{:x}\r\n{}\r\n0\r\n\r\n", body.len(), body);
        let (sock, _h) = crate::http::tests::fake_server(vec![resp.into_bytes()]);
        let (tx, rx) = std::sync::mpsc::channel();
        let (stx, srx) = std::sync::mpsc::channel();
        let s = EventStream::start(Client::new(&sock, "t"), move |t, v| { let _ = tx.send((t, v)); }, move |up| { let _ = stx.send(up); });
        let (t, v) = rx.recv_timeout(Duration::from_secs(5)).unwrap();
        assert_eq!(t, "fs.changed");
        assert_eq!(v["path"], "/a");
        assert!(srx.recv_timeout(Duration::from_secs(5)).unwrap());
        assert!(!srx.recv_timeout(Duration::from_secs(5)).unwrap());
        s.stop();
    }
}
