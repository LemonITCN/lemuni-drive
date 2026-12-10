//! 与真实守护进程的端到端测试：设置 LEMUNI_CORE 指向内核程序时运行（CI 的 client-linux 作业会设置），否则跳过。
//! 在临时数据目录里 `daemon --detach` 拉起内核，验证握手、local 存储、列目录、流式上传下载、断点续传、事件流、停止。

use std::path::PathBuf;
use std::sync::mpsc;
use std::time::Duration;

use lemuni_kit::daemon::{self, Hello};
use lemuni_kit::http::Client;
use lemuni_kit::sse::EventStream;
use lemuni_kit::JsonExt;
use serde_json::json;

fn core() -> Option<PathBuf> {
    std::env::var("LEMUNI_CORE").ok().filter(|s| !s.is_empty()).map(PathBuf::from)
}

#[test]
fn real_daemon_roundtrip() {
    let Some(core) = core() else {
        eprintln!("没有设置 LEMUNI_CORE，跳过");
        return;
    };
    // Unix socket 路径有长度上限：放在 /tmp 下
    let data = PathBuf::from(format!("/tmp/lmdkt.{}", std::process::id()));
    let _ = std::fs::remove_dir_all(&data);
    std::fs::create_dir_all(&data).unwrap();
    daemon::start(&core, &data, Duration::from_secs(40)).expect("daemon start");
    let c = Client::new(daemon::socket_path(&data), "LemuniDrive-Linux/test");
    let result = std::panic::catch_unwind(std::panic::AssertUnwindSafe(|| {
        let h = Hello::perform(&c, "0.0.0-test", Some(&core)).expect("hello");
        assert!(h.compatible(), "{:?}", h.raw);
        assert!(h.raw.i("protocol") >= 1);
        let info = c.get("/info", &[]).unwrap();
        assert!(info.b("local_owner"), "{info}");

        let (tx, rx) = mpsc::channel();
        let ev = EventStream::start(c.clone(), move |t, d| {
            let _ = tx.send((t, d));
        }, |_| {});

        let root = data.join("sample");
        std::fs::create_dir_all(root.join("docs")).unwrap();
        std::fs::write(root.join("docs/a.txt"), b"hello lemuni").unwrap();
        c.patch("/settings", json!({"local_allowed_roots": [root.display().to_string()]})).unwrap();
        c.post("/storages", json!({"name": "Work", "driver": "local", "config": {"root": root.display().to_string()}})).unwrap();
        let drivers = c.get("/drivers", &[]).unwrap();
        assert!(drivers.items().iter().any(|d| d.s("id") == "local"));

        let top = c.get("/fs/list", &[("path", Some("/".into()))]).unwrap();
        assert!(top.items().iter().any(|e| e.s("name") == "Work" && e.s("kind") == "storage"), "{top}");
        let docs = c.get("/fs/list", &[("path", Some("/Work/docs".into()))]).unwrap();
        assert_eq!(docs.items().len(), 1);
        assert_eq!(docs.items()[0].i("size"), 12);

        // 流式上传与下载（含中文与空格的路径）
        let local = data.join("up 文件.bin");
        std::fs::write(&local, vec![9u8; 200_000]).unwrap();
        let r = c.upload(&local, "/Work/docs/上传 1.bin", "error", None, None, &mut |_, _| {}).unwrap();
        assert_eq!(r.i("size"), 200_000, "{r}");
        let back = data.join("back.bin");
        c.download("/Work/docs/上传 1.bin", &back, None, &mut |_, _| {}).unwrap();
        assert_eq!(std::fs::read(&back).unwrap().len(), 200_000);
        // 同名且 conflict=error 时是冲突
        let e = c.upload(&local, "/Work/docs/上传 1.bin", "error", None, None, &mut |_, _| {}).unwrap_err();
        assert!(e.is_conflict(), "{e:?}");

        // 断点续传（分段）
        let big = data.join("big.bin");
        std::fs::write(&big, (0..3_000_000u32).map(|i| (i % 251) as u8).collect::<Vec<_>>()).unwrap();
        let r = c.resumable_upload(&big, "/Work/big.bin", "overwrite", None, None, &mut |_, _| {}).unwrap();
        assert_eq!(c.get("/fs/stat", &[("path", Some("/Work/big.bin".into()))]).unwrap().i("size"), 3_000_000, "{r}");

        // 前 16 字节
        let head = c.read_prefix("/Work/docs/a.txt", 5).unwrap();
        assert_eq!(head, b"hello");

        // 事件流收到 fs.changed
        c.post("/fs/mkdir", json!({"path": "/Work/new"})).unwrap();
        let mut got = false;
        for _ in 0..50 {
            if let Ok((t, _)) = rx.recv_timeout(Duration::from_millis(200)) {
                if t == "fs.changed" {
                    got = true;
                    break;
                }
            }
        }
        ev.stop();
        assert!(got, "没有收到 fs.changed 事件");

        // 删除进回收站、回收站能列出
        c.post("/fs/delete", json!({"path": "/Work/new"})).unwrap();
        let t = c.get("/trash", &[]).unwrap();
        assert!(t.items().iter().any(|x| x.s("path") == "/Work/new"), "{t}");

        // 自测示例数据用到的接口：传输任务、定时任务、账号与授权、MCP 令牌、挂载方式、Web 端、升级状态
        let task = c.post("/tasks", json!({"kind": "copy", "src": "/Work/docs", "dst": "/Work/copy", "conflict": "overwrite"})).unwrap();
        let w = c.get_t(&format!("/tasks/{}/wait", lemuni_kit::http::encode(&task.s("id"))), &[("timeout", Some("10".into()))], 20).unwrap();
        assert_eq!(w.s("state"), "done", "{w}");
        assert!(c.get("/tasks", &[("limit", Some("10".into()))]).unwrap().items().iter().any(|t| t.s("id") == task.s("id")));
        c.post("/jobs", json!({"name": "Nightly", "kind": "backup", "src": "/Work/docs", "dst": "/Work/bak", "interval": 86400, "keep_count": 7, "enabled": true})).unwrap();
        c.post("/jobs", json!({"name": "Sync", "kind": "sync", "src": "/Work/docs", "dst": "/Work/mirror", "cron": "0 2 * * *", "mirror": true, "enabled": true})).unwrap();
        let jobs = c.get("/jobs", &[]).unwrap().items();
        assert_eq!(jobs.len(), 2);
        assert!(c.get(&format!("/jobs/{}/runs", jobs[0].i("id")), &[]).is_ok());
        let pw = ["Kit", "Test", "Strong", "Pass", "9"].join("-");
        let u = c.post("/admin/users", json!({"username": "carol", "display_name": "Carol", "password": pw})).unwrap();
        c.put(&format!("/admin/users/{}/grants", u.i("id")), json!({"items": [{"path": "/Work", "perm": "write"}]})).unwrap();
        let g = c.get(&format!("/admin/users/{}/grants", u.i("id")), &[]).unwrap();
        assert_eq!(g.items().len(), 1, "{g}");
        let tok = c.post("/me/tokens", json!({"name": "Kit", "scope": {"storages": [{"path": "/", "perm": "read"}], "host_paths": [], "manage": false, "purge": false}})).unwrap();
        assert!(!tok.s("token").is_empty());
        assert_eq!(c.get("/me/tokens", &[]).unwrap().items().len(), 1);
        let _ = c.get("/mounts/backends", &[]).unwrap();
        let srv = c.get("/server", &[]).unwrap();
        assert!(srv.has("enabled"), "{srv}");
        let _ = c.get("/update", &[]).unwrap();
        let _ = c.get("/admin/audit", &[("limit", Some("5".into()))]).unwrap();
        let _ = c.get("/settings", &[]).unwrap();
        // 登录：local 驱动不需要交互授权，开始登录应当报错而不是崩
        let e = c.post("/storages/login/start", json!({"driver": "local", "config": {}})).unwrap_err();
        assert!(e.status() >= 400, "{e:?}");
        // 内嵌官方登录页：不声明能力时 501，声明 webview 后给出 webview 步骤，描述能通过客户端的校验
        let start = json!({"driver": "baidu", "config": {"login_mode": "web_login"}});
        let e = c.post("/storages/login/start", start.clone()).unwrap_err();
        assert_eq!(e.status(), 501, "{e:?}");
        let mut cw = c.clone();
        cw.caps = "webview".into();
        let r = cw.post("/storages/login/start", start).unwrap();
        let step = r.at("step");
        assert_eq!(step.s("kind"), "webview", "{r}");
        let spec: lemuni_kit::webview::Spec = serde_json::from_value(step.at("webview").clone()).unwrap();
        spec.validate().unwrap();
        // 没有 webview_* 输入的 poll 原样返回当前步骤
        let p = cw.post("/storages/login/poll", json!({"session": r.s("session"), "inputs": {}})).unwrap();
        let p = if p.has("step") { p.at("step").clone() } else { p };
        assert_eq!(p.s("kind"), "webview", "{p}");
        // 提交缺少凭据的结果：失败而不是崩（不访问网络）
        let o = lemuni_kit::webview::Outcome { ok: true, url: "https://pan.baidu.com/".into(), ..Default::default() };
        let p = cw.post("/storages/login/poll", json!({"session": r.s("session"), "inputs": lemuni_kit::webview::poll_inputs(&o)}));
        match p {
            Ok(v) => {
                let v = if v.has("step") { v.at("step").clone() } else { v };
                assert_ne!(v.s("kind"), "done", "{v}");
            }
            Err(e) => assert!(e.status() >= 400, "{e:?}"),
        }
    }));
    let _ = c.post("/daemon/stop", json!({}));
    daemon::wait_gone(&daemon::socket_path(&data), Duration::from_secs(15));
    let _ = std::fs::remove_dir_all(&data);
    if let Err(p) = result {
        std::panic::resume_unwind(p);
    }
}
