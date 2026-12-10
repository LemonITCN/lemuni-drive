//! 在线播放的纯逻辑（docs/spec.md §15.6）：从 POST /fs/play 的返回里列出可选清晰度、按本平台解码能力选默认档、
//! 算出播放器要打开的地址（本机守护进程用 url；管理远程服务器时用 path 拼服务器对外地址）。

use serde_json::Value;

use crate::json::JsonExt;
use crate::paths;

/// 「原画」（原文件）在清晰度列表里的 ID。
pub const ORIGINAL: &str = "original";

/// GStreamer（装有 good / bad / libav 插件的常见桌面发行版）能直接播放的原文件格式。
/// 不在这里的（avi、flv、wmv、rmvb 等）默认改用网盘转码流，用户仍可手动选「原画」。
const NATIVE_EXT: &[&str] = &["mp4", "m4v", "mov", "mkv", "webm", "ogv", "mp3", "m4a", "aac", "flac", "wav", "ogg", "oga", "opus"];

/// 能在线播放（打开播放窗口而不是下载）的音视频扩展名。
const MEDIA_EXT: &[&str] = &[
    "mp4", "m4v", "mov", "mkv", "webm", "ogv", "avi", "flv", "wmv", "ts", "m2ts", "mts", "3gp", "rm", "rmvb", "mpg", "mpeg", "mp3", "m4a", "aac", "flac", "wav", "ogg", "oga", "opus", "wma", "ape",
];

/// 是不是音视频文件（双击打开播放窗口、右键菜单有「在线播放」）。
pub fn is_media(name: &str) -> bool {
    MEDIA_EXT.contains(&paths::ext(name).as_str())
}

/// 原文件格式本平台播放器能不能直接播。
pub fn native(name: &str) -> bool {
    NATIVE_EXT.contains(&paths::ext(name).as_str())
}

/// 一档清晰度：id 为 `original` 或网盘转码流的 ID；label 为空时界面显示「原画」。
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Source {
    pub id: String,
    pub label: String,
    pub url: String,
    pub path: String,
}

/// 列出可选清晰度：原画在前（有地址时），网盘转码流按返回顺序（从高到低）。
pub fn sources(resp: &Value) -> Vec<Source> {
    let mut out = Vec::new();
    let o = resp.at("original");
    if !o.s("url").is_empty() || !o.s("path").is_empty() {
        out.push(Source { id: ORIGINAL.into(), label: String::new(), url: o.s("url"), path: o.s("path") });
    }
    if let Some(list) = resp.at("streams").as_array() {
        for s in list {
            if s.s("url").is_empty() && s.s("path").is_empty() {
                continue;
            }
            let id = s.s("id");
            let label = if s.s("label").is_empty() { id.clone() } else { s.s("label") };
            out.push(Source { id, label, url: s.s("url"), path: s.s("path") });
        }
    }
    out
}

/// 默认档：原文件能直接播时用原画，否则用 streams 的 default（没有 default 时取第一档转码流）；都没有返回 None。
pub fn pick_default(resp: &Value, name: &str, list: &[Source]) -> Option<String> {
    let has_original = list.iter().any(|s| s.id == ORIGINAL);
    if has_original && native(name) {
        return Some(ORIGINAL.into());
    }
    let def = resp.s("default");
    if !def.is_empty() && list.iter().any(|s| s.id == def) {
        return Some(def);
    }
    list.iter().find(|s| s.id != ORIGINAL).map(|s| s.id.clone())
}

/// 播放器要打开的地址：base 为远程服务器的对外地址（管理远程服务器时），此时用 path 拼接；否则用守护进程给的 url。
pub fn resolve(src: &Source, base: Option<&str>) -> Option<String> {
    match base {
        Some(b) if !src.path.is_empty() => {
            let b = b.trim_end_matches('/');
            if b.is_empty() {
                return None;
            }
            let p = if src.path.starts_with('/') { src.path.clone() } else { format!("/{}", src.path) };
            Some(format!("{b}{p}"))
        }
        Some(_) => None,
        None if !src.url.is_empty() => Some(src.url.clone()),
        None => None,
    }
}

/// 播放时间（微秒）显示为 m:ss 或 h:mm:ss。
pub fn clock(us: i64) -> String {
    let s = (us.max(0) / 1_000_000) as u64;
    let (h, m, s) = (s / 3600, (s / 60) % 60, s % 60);
    if h > 0 {
        format!("{h}:{m:02}:{s:02}")
    } else {
        format!("{m}:{s:02}")
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    fn resp() -> Value {
        json!({
            "name": "a.mkv",
            "original": {"url": "http://127.0.0.1:5321/play/t0/a.mkv", "path": "/play/t0/a.mkv"},
            "streams": [
                {"id": "1080", "label": "1080P", "url": "http://127.0.0.1:5321/play/t1/index.m3u8", "path": "/play/t1/index.m3u8"},
                {"id": "480", "label": "480P", "url": "http://127.0.0.1:5321/play/t2/index.m3u8", "path": "/play/t2/index.m3u8"}
            ],
            "default": "480",
            "transcoding": false
        })
    }

    #[test]
    fn lists_original_first() {
        let l = sources(&resp());
        assert_eq!(l.iter().map(|s| s.id.as_str()).collect::<Vec<_>>(), vec!["original", "1080", "480"]);
        assert_eq!(l[1].label, "1080P");
    }

    #[test]
    fn default_prefers_native_original() {
        let r = resp();
        let l = sources(&r);
        assert_eq!(pick_default(&r, "a.mkv", &l).as_deref(), Some("original"));
        assert_eq!(pick_default(&r, "a.rmvb", &l).as_deref(), Some("480"));
        let mut r2 = r.clone();
        r2["default"] = json!("");
        assert_eq!(pick_default(&r2, "a.avi", &sources(&r2)).as_deref(), Some("1080"));
        // 只有原文件、格式不认识：仍然用原画试
        let only = json!({"original": {"url": "http://x/a.avi", "path": "/play/t/a.avi"}, "streams": []});
        assert_eq!(pick_default(&only, "a.avi", &sources(&only)).as_deref(), None);
        assert!(pick_default(&json!({"streams": []}), "a.mp4", &[]).is_none());
    }

    #[test]
    fn resolves_url_or_path() {
        let l = sources(&resp());
        assert_eq!(resolve(&l[0], None).as_deref(), Some("http://127.0.0.1:5321/play/t0/a.mkv"));
        assert_eq!(resolve(&l[2], Some("https://nas.example.com/")).as_deref(), Some("https://nas.example.com/play/t2/index.m3u8"));
        let no_url = Source { id: "original".into(), label: String::new(), url: String::new(), path: "/play/t/a.mp4".into() };
        assert_eq!(resolve(&no_url, None), None);
    }

    #[test]
    fn media_and_clock() {
        assert!(is_media("x.MP4") && is_media("b.flac") && !is_media("a.txt"));
        assert!(native("a.webm") && !native("a.avi"));
        assert_eq!(clock(65_000_000), "1:05");
        assert_eq!(clock(3_725_000_000), "1:02:05");
    }
}
