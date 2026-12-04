//! 界面自己的偏好（docs/desktop.md §4.2）：`$XDG_CONFIG_HOME/lemuni-drive/ui.json`，不进守护进程。
//! 语言、关窗行为、列表视图、窗口大小等。自测时用 LEMUNI_UI_PREFS 指向临时文件，不碰真实偏好。

use std::path::PathBuf;
use std::sync::Mutex;

use serde_json::{Map, Value};

static CACHE: Mutex<Option<Map<String, Value>>> = Mutex::new(None);

pub fn path() -> PathBuf {
    if let Ok(p) = std::env::var("LEMUNI_UI_PREFS") {
        if !p.is_empty() {
            return PathBuf::from(p);
        }
    }
    let base = std::env::var("XDG_CONFIG_HOME").ok().filter(|x| x.starts_with('/')).map(PathBuf::from).unwrap_or_else(|| crate::daemon::home().join(".config"));
    base.join("lemuni-drive").join("ui.json")
}

fn with<R>(f: impl FnOnce(&mut Map<String, Value>) -> R) -> R {
    let mut g = CACHE.lock().unwrap_or_else(|e| e.into_inner());
    if g.is_none() {
        let m = std::fs::read(path()).ok().and_then(|b| serde_json::from_slice::<Value>(&b).ok()).and_then(|v| v.as_object().cloned()).unwrap_or_default();
        *g = Some(m);
    }
    f(g.as_mut().expect("prefs loaded"))
}

pub fn get(key: &str) -> Option<Value> {
    with(|m| m.get(key).cloned())
}

pub fn get_str(key: &str, def: &str) -> String {
    get(key).and_then(|v| v.as_str().map(String::from)).unwrap_or_else(|| def.to_string())
}

pub fn get_bool(key: &str, def: bool) -> bool {
    get(key).and_then(|v| v.as_bool()).unwrap_or(def)
}

pub fn get_i64(key: &str, def: i64) -> i64 {
    get(key).and_then(|v| v.as_i64()).unwrap_or(def)
}

pub fn set(key: &str, v: Value) {
    let data = with(|m| {
        m.insert(key.to_string(), v);
        serde_json::to_vec_pretty(&Value::Object(m.clone())).unwrap_or_default()
    });
    let p = path();
    if let Some(dir) = p.parent() {
        let _ = std::fs::create_dir_all(dir);
    }
    // 先写临时文件再改名，避免写到一半时崩溃留下损坏的文件
    let tmp = p.with_extension("json.tmp");
    if std::fs::write(&tmp, data).is_ok() {
        let _ = std::fs::rename(&tmp, &p);
    }
}
