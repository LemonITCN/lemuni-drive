//! 数据目录、内核位置、拉起守护进程、`daemon.lock`、握手（docs/desktop.md §3、§4.2、§4.3、§5）。

use std::io::Read;
use std::os::unix::fs::MetadataExt;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::time::{Duration, Instant};

use serde_json::{json, Value};

use crate::http::{Client, Error};
use crate::json::JsonExt;
use crate::strings::tr;

/// 本机控制通道协议版本（内核常量 api.ClientProtocol）。
pub const PROTOCOL: i64 = 1;

/// 数据目录：环境变量 LEMUNI_DATA_DIR（开发与自测），否则与内核 datadir.Default 相同：
/// root 为 /var/lib/lemuni-drive，普通用户为 $XDG_DATA_HOME/lemuni-drive 或 ~/.local/share/lemuni-drive。
pub fn data_dir() -> PathBuf {
    if let Ok(d) = std::env::var("LEMUNI_DATA_DIR") {
        if !d.is_empty() {
            return expand_tilde(&d);
        }
    }
    // SAFETY: geteuid 没有副作用
    if unsafe { libc::geteuid() } == 0 {
        return PathBuf::from("/var/lib/lemuni-drive");
    }
    if let Ok(x) = std::env::var("XDG_DATA_HOME") {
        if Path::new(&x).is_absolute() {
            return Path::new(&x).join("lemuni-drive");
        }
    }
    home().join(".local/share/lemuni-drive")
}

pub fn home() -> PathBuf {
    std::env::var_os("HOME").map(PathBuf::from).unwrap_or_else(|| PathBuf::from("/"))
}

pub fn expand_tilde(p: &str) -> PathBuf {
    if p == "~" {
        return home();
    }
    if let Some(rest) = p.strip_prefix("~/") {
        return home().join(rest);
    }
    PathBuf::from(p)
}

pub fn socket_path(data: &Path) -> PathBuf {
    data.join("daemon.sock")
}
pub fn logs_dir(data: &Path) -> PathBuf {
    data.join("logs")
}
pub fn console_log(data: &Path) -> PathBuf {
    data.join("logs").join("daemon-console.log")
}

/// 内核：环境变量 LEMUNI_CORE，否则界面程序同目录的 lemuni-drive-core（deb / rpm 的 /opt/lemuni-drive/、AppImage 内）。
pub fn core_path() -> Option<PathBuf> {
    if let Ok(c) = std::env::var("LEMUNI_CORE") {
        if !c.is_empty() {
            return Some(expand_tilde(&c));
        }
    }
    let exe = std::env::current_exe().ok()?;
    let p = exe.parent()?.join("lemuni-drive-core");
    is_executable(&p).then_some(p)
}

pub fn is_executable(p: &Path) -> bool {
    std::fs::metadata(p).map(|m| m.is_file() && m.mode() & 0o111 != 0).unwrap_or(false)
}

#[derive(Debug, Clone)]
pub struct StartError {
    pub message: String,
    pub stderr: String,
}

impl std::fmt::Display for StartError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        if self.stderr.is_empty() {
            f.write_str(&self.message)
        } else {
            write!(f, "{}\n\n{}", self.message, self.stderr)
        }
    }
}

/// `lemuni-drive-core daemon --detach --data <目录>`：就绪后才返回（最多 30 秒，§3）。
pub fn start(core: &Path, data: &Path, timeout: Duration) -> Result<(), StartError> {
    let mut cmd = Command::new(core);
    cmd.args(["daemon", "--detach", "--data"]).arg(data).env("LEMUNI_DATA_DIR", data).stdin(Stdio::null()).stdout(Stdio::null()).stderr(Stdio::piped());
    let mut child = cmd.spawn().map_err(|e| StartError { message: format!("{}{}", tr("boot.cannot_run"), core.display()), stderr: e.to_string() })?;
    // 读管道要在等待前开始，避免缓冲区写满卡住
    let mut err = child.stderr.take();
    let reader = std::thread::spawn(move || {
        let mut s = String::new();
        if let Some(e) = err.as_mut() {
            let _ = e.take(64 * 1024).read_to_string(&mut s);
        }
        s
    });
    let end = Instant::now() + timeout;
    loop {
        match child.try_wait() {
            Ok(Some(status)) => {
                let text = reader.join().unwrap_or_default().trim().to_string();
                if status.success() {
                    return Ok(());
                }
                return Err(StartError { message: tr("boot.start_failed"), stderr: text });
            }
            Ok(None) if Instant::now() < end => std::thread::sleep(Duration::from_millis(100)),
            _ => {
                let _ = child.kill();
                let _ = child.wait();
                return Err(StartError { message: tr("boot.start_timeout"), stderr: String::new() });
            }
        }
    }
}

/// 运行内核的一个子命令（例如 service install），返回 (退出码, 合并后的输出)。
pub fn run(core: &Path, args: &[&str], data: Option<&Path>) -> (i32, String) {
    let mut cmd = Command::new(core);
    cmd.args(args).stdin(Stdio::null());
    if let Some(d) = data {
        cmd.env("LEMUNI_DATA_DIR", d);
    }
    match cmd.output() {
        Ok(o) => {
            let mut s = String::from_utf8_lossy(&o.stdout).to_string();
            s.push_str(&String::from_utf8_lossy(&o.stderr));
            (o.status.code().unwrap_or(-1), s)
        }
        Err(e) => (-1, e.to_string()),
    }
}

/// `daemon.lock` 是否被别的进程锁住（守护进程在运行）。通道连不上而锁被占 = 守护进程卡死。
pub fn lock_held(data: &Path) -> bool {
    use std::os::unix::io::AsRawFd;
    let Ok(f) = std::fs::OpenOptions::new().read(true).write(true).open(data.join("daemon.lock")) else { return false };
    // SAFETY: fd 在 f 的生命周期内有效
    unsafe {
        if libc::flock(f.as_raw_fd(), libc::LOCK_EX | libc::LOCK_NB) == 0 {
            libc::flock(f.as_raw_fd(), libc::LOCK_UN);
            return false;
        }
    }
    std::io::Error::last_os_error().raw_os_error() == Some(libc::EWOULDBLOCK)
}

/// 占着 `daemon.lock` 的进程号：按锁文件的 inode 在 /proc/locks 里找（「强制重新启动」用）。
pub fn lock_holders(data: &Path) -> Vec<i32> {
    let Ok(meta) = std::fs::metadata(data.join("daemon.lock")) else { return Vec::new() };
    let Ok(text) = std::fs::read_to_string("/proc/locks") else { return Vec::new() };
    parse_proc_locks(&text, meta.ino()).into_iter().filter(|&p| p != std::process::id() as i32).collect()
}

/// /proc/locks 每行：`1: FLOCK  ADVISORY  WRITE 1234 08:01:5678 0 EOF`（第 5 列进程号，第 6 列 主:次:inode）。
pub fn parse_proc_locks(text: &str, ino: u64) -> Vec<i32> {
    let mut out = Vec::new();
    for line in text.lines() {
        let cols: Vec<&str> = line.split_whitespace().collect();
        // 被阻塞的等待者行以 "->" 开头，列整体右移一位
        let cols: Vec<&str> = if cols.get(1) == Some(&"->") { cols[1..].to_vec() } else { cols };
        if cols.len() < 6 {
            continue;
        }
        let Ok(pid) = cols[4].parse::<i32>() else { continue };
        if cols[5].rsplit(':').next().and_then(|s| s.parse::<u64>().ok()) == Some(ino) && !out.contains(&pid) {
            out.push(pid);
        }
    }
    out
}

/// 等 socket 消失（停止守护进程后）。
pub fn wait_gone(socket: &Path, timeout: Duration) -> bool {
    let end = Instant::now() + timeout;
    while Instant::now() < end {
        if !socket.exists() {
            return true;
        }
        std::thread::sleep(Duration::from_millis(200));
    }
    !socket.exists()
}

/// 握手结果（POST /client/hello，§4.3）。
#[derive(Debug, Clone, Default)]
pub struct Hello {
    pub raw: Value,
}

impl Hello {
    pub fn action(&self) -> String {
        let a = self.raw.s("action");
        if a.is_empty() {
            "none".into()
        } else {
            a
        }
    }
    pub fn compatible(&self) -> bool {
        if self.raw.at("compatible").is_null() {
            true
        } else {
            self.raw.b("compatible")
        }
    }
    pub fn version(&self) -> String {
        self.raw.s("version")
    }
    pub fn features(&self) -> Vec<String> {
        self.raw.strs("features")
    }
    pub fn bundled_core(&self) -> bool {
        self.raw.b("bundled_core")
    }
    pub fn message(&self) -> String {
        self.raw.s("message")
    }

    pub fn perform(client: &Client, version: &str, core: Option<&Path>) -> Result<Hello, Error> {
        let body = json!({"name": "LemuniDrive", "platform": "linux", "version": version, "protocol": PROTOCOL,
                          "core_path": core.map(|p| p.display().to_string()).unwrap_or_default()});
        match client.post_t("/client/hello", body, 10) {
            Ok(v) => Ok(Hello { raw: v }),
            // 很旧的守护进程没有握手接口：按协议不兼容处理
            Err(e) if e.status() == 404 => Ok(Hello { raw: json!({"action": "upgrade_daemon", "compatible": false, "message": e.text()}) }),
            Err(e) => Err(e),
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn proc_locks() {
        let t = "1: FLOCK  ADVISORY  WRITE 4242 08:01:131 0 EOF\n2: POSIX  ADVISORY  WRITE 99 00:1a:777 0 EOF\n2: -> FLOCK  ADVISORY  WRITE 5151 08:01:131 0 EOF\n";
        assert_eq!(parse_proc_locks(t, 131), vec![4242, 5151]);
        assert_eq!(parse_proc_locks(t, 777), vec![99]);
        assert!(parse_proc_locks(t, 5).is_empty());
    }

    #[test]
    fn hello_defaults() {
        let h = Hello { raw: json!({"version": "1.0"}) };
        assert_eq!(h.action(), "none");
        assert!(h.compatible());
        let h = Hello { raw: json!({"action": "restart_daemon", "compatible": false}) };
        assert!(!h.compatible());
    }

    #[test]
    fn lock_free_when_missing() {
        assert!(!lock_held(Path::new("/nonexistent-lemuni")));
        let d = std::env::temp_dir().join(format!("lmlock{}", std::process::id()));
        std::fs::create_dir_all(&d).unwrap();
        std::fs::write(d.join("daemon.lock"), b"").unwrap();
        assert!(!lock_held(&d));
    }

    #[test]
    fn tilde() {
        assert_eq!(expand_tilde("~/x"), home().join("x"));
        assert_eq!(expand_tilde("/a"), PathBuf::from("/a"));
    }
}
