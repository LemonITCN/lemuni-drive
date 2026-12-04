//! 文件浏览的纯逻辑（docs/design.md §3、§4、§5、§7、§8）：文件类型归类、显示名（隐藏文件与扩展名）、
//! 每个「存储 + 目录」记住的视图 / 排序 / 卡片大小、标签页会话的保存与恢复、标签标题、存储缩写、
//! 系统剪贴板的 text/uri-list 与 x-special/gnome-copied-files 编解码、账号型存储判断。不依赖 GTK。

use std::path::PathBuf;

use serde_json::{json, Map, Value};

use crate::json::JsonExt;
use crate::paths;

/// 卡片宽度范围（§3：96–240 像素连续可调）。
pub const CARD_MIN: i32 = 96;
pub const CARD_MAX: i32 = 240;
pub const CARD_DEFAULT: i32 = 148;

pub fn clamp_card(v: i64) -> i32 {
    (v as i32).clamp(CARD_MIN, CARD_MAX)
}

/// 文件类型归类：决定卡片上的文件标签颜色（design::kind_color）。
pub fn category(name: &str, is_dir: bool) -> &'static str {
    if is_dir {
        return "folder";
    }
    match paths::ext(name).as_str() {
        "pdf" => "pdf",
        "doc" | "docx" | "odt" | "rtf" | "pages" | "wps" => "doc",
        "xls" | "xlsx" | "ods" | "numbers" | "csv" | "tsv" | "et" => "sheet",
        "ppt" | "pptx" | "odp" | "key" | "dps" => "slide",
        "zip" | "rar" | "7z" | "tar" | "gz" | "tgz" | "xz" | "bz2" | "zst" | "dmg" | "iso" | "deb" | "rpm" | "appimage" | "apk" | "jar" => "archive",
        "sh" | "py" | "go" | "rs" | "js" | "ts" | "tsx" | "jsx" | "c" | "h" | "cc" | "cpp" | "hpp" | "java" | "kt" | "swift" | "rb" | "php" | "html" | "css" | "scss" | "vue" | "json" | "yaml"
        | "yml" | "toml" | "xml" | "sql" | "lua" | "cs" | "dart" | "ets" => "code",
        "png" | "jpg" | "jpeg" | "gif" | "webp" | "bmp" | "svg" | "heic" | "heif" | "tif" | "tiff" | "ico" | "avif" => "image",
        "mp4" | "mov" | "mkv" | "avi" | "webm" | "m4v" | "flv" | "wmv" => "video",
        "mp3" | "flac" | "wav" | "m4a" | "aac" | "ogg" | "opus" => "audio",
        "txt" | "md" | "markdown" | "log" | "ini" | "conf" | "cfg" => "text",
        _ => "other",
    }
}

/// 卡片上文件标签的文字：扩展名大写（最多 4 个字符），没有扩展名时为空。
pub fn tag_text(name: &str) -> String {
    let e = paths::ext(name).to_uppercase();
    e.chars().take(4).collect()
}

/// 能在卡片上直接显示缩略图的图片（GdkPixbuf 能解码的常见格式，且不太大）。
pub fn thumbable(name: &str, size: i64) -> bool {
    matches!(paths::ext(name).as_str(), "png" | "jpg" | "jpeg" | "gif" | "webp" | "bmp" | "tif" | "tiff" | "ico") && size > 0 && size <= 8_000_000
}

/// 以点开头的名字是隐藏文件。
pub fn is_hidden(name: &str) -> bool {
    name.starts_with('.') && name != "." && name != ".."
}

/// 显示名：不显示扩展名时去掉文件的扩展名（文件夹与以点开头且没有其他点的名字不动）。
pub fn display_name(name: &str, is_dir: bool, show_ext: bool) -> String {
    if show_ext || is_dir {
        return name.to_string();
    }
    match name.rfind('.') {
        Some(i) if i > 0 => name[..i].to_string(),
        _ => name.to_string(),
    }
}

/// 按「隐藏文件」偏好过滤条目。
pub fn filter_hidden(entries: Vec<Value>, show_hidden: bool) -> Vec<Value> {
    if show_hidden {
        return entries;
    }
    entries.into_iter().filter(|e| !is_hidden(&e.s("name"))).collect()
}

/// 账号型存储（spec §6：一个账号下的全部存储桶）：驱动 id 以 _account 结尾。
pub fn is_account_driver(driver: &str) -> bool {
    driver.ends_with("_account")
}

/// 存储缩写（侧栏品牌色方块，两字以内）：中日韩文字取第一个字；拉丁字母取前两个单词的首字母或前两个字母。
pub fn abbrev(name: &str) -> String {
    let first = name.chars().find(|c| !c.is_whitespace());
    let Some(first) = first else {
        return "?".into();
    };
    if !first.is_ascii() {
        return first.to_string();
    }
    let words: Vec<&str> = name.split(|c: char| c.is_whitespace() || c == '-' || c == '_' || c == '.').filter(|w| !w.is_empty()).collect();
    let s: String = if words.len() >= 2 { words.iter().take(2).filter_map(|w| w.chars().next()).collect() } else { name.chars().filter(|c| c.is_alphanumeric()).take(2).collect() };
    let s = s.to_uppercase();
    if s.is_empty() {
        "?".into()
    } else {
        s
    }
}

/// 统一路径的第一段（存储名或远程服务器名），根为空串。
pub fn storage_of(path: &str) -> String {
    paths::components(path).into_iter().next().unwrap_or_default()
}

/// 标签标题（§4）：「存储名 · 当前目录名」；在存储根目录时只有存储名；根目录为空串。
pub fn tab_title(path: &str) -> String {
    let c = paths::components(path);
    match c.len() {
        0 => String::new(),
        1 => c[0].clone(),
        _ => format!("{} · {}", c[0], c[c.len() - 1]),
    }
}

// ---------- 每个目录的视图设置（§3 末条） ----------

/// 一个目录的视图设置。
#[derive(Clone, Debug, PartialEq)]
pub struct ViewState {
    /// cards / list
    pub view: String,
    /// 排序列（name / modified / size / kind / …），空串表示不排序（文件夹在前、按名称）
    pub sort: String,
    pub desc: bool,
    pub card: i32,
}

impl ViewState {
    pub fn defaults(view: &str, card: i32) -> ViewState {
        ViewState { view: if view == "list" { "list".into() } else { "cards".into() }, sort: "name".into(), desc: false, card: card.clamp(CARD_MIN, CARD_MAX) }
    }

    pub fn from_json(v: &Value, def: &ViewState) -> ViewState {
        let mut s = def.clone();
        if let Some(x) = v.get("view").and_then(|x| x.as_str()) {
            s.view = if x == "list" { "list".into() } else { "cards".into() };
        }
        if let Some(x) = v.get("sort").and_then(|x| x.as_str()) {
            s.sort = x.to_string();
        }
        if let Some(x) = v.get("desc").and_then(|x| x.as_bool()) {
            s.desc = x;
        }
        if let Some(x) = v.get("card").and_then(|x| x.as_i64()) {
            s.card = clamp_card(x);
        }
        s
    }

    pub fn to_json(&self) -> Value {
        json!({"view": self.view, "sort": self.sort, "desc": self.desc, "card": self.card})
    }
}

/// 按「存储 + 目录」保存的视图设置表：最多保留 limit 个目录，最近改过的放在最后，超出时丢最早的。
pub fn remember_view(table: &Value, path: &str, st: &ViewState, limit: usize) -> Value {
    let mut m: Map<String, Value> = table.as_object().cloned().unwrap_or_default();
    m.remove(path);
    m.insert(path.to_string(), st.to_json());
    while m.len() > limit {
        let Some(first) = m.keys().next().cloned() else {
            break;
        };
        m.remove(&first);
    }
    Value::Object(m)
}

/// 取某个目录的视图设置：没记过的目录沿用所在存储根目录记的视图与卡片大小（排序回到默认），再没有就用默认值。
pub fn view_for(table: &Value, path: &str, def: &ViewState) -> ViewState {
    if let Some(v) = table.get(path) {
        return ViewState::from_json(v, def);
    }
    let top = storage_of(path);
    if !top.is_empty() {
        if let Some(v) = table.get(format!("/{top}").as_str()) {
            let mut s = ViewState::from_json(v, def);
            s.sort = def.sort.clone();
            s.desc = def.desc;
            return s;
        }
    }
    def.clone()
}

// ---------- 标签页会话（§4：关闭窗口或退出后重开恢复全部标签） ----------

#[derive(Clone, Debug, PartialEq)]
pub struct TabState {
    /// 每个窗格的当前位置（1 或 2 个）
    pub panes: Vec<String>,
    pub focus: usize,
    /// 分屏时左窗格宽度占比（0.2–0.8）
    pub ratio: f64,
}

#[derive(Clone, Debug, PartialEq)]
pub struct Session {
    pub tabs: Vec<TabState>,
    pub active: usize,
}

impl Session {
    pub fn from_json(v: &Value) -> Option<Session> {
        let tabs: Vec<TabState> = v
            .arr("tabs")
            .iter()
            .filter_map(|t| {
                let panes: Vec<String> = t.arr("panes").iter().filter_map(|p| p.as_str()).filter(|p| p.starts_with('/')).take(2).map(String::from).collect();
                if panes.is_empty() {
                    return None;
                }
                let focus = (t.i("focus").max(0) as usize).min(panes.len() - 1);
                let ratio = t.get("ratio").and_then(|r| r.as_f64()).unwrap_or(0.5).clamp(0.2, 0.8);
                Some(TabState { panes, focus, ratio })
            })
            .take(30)
            .collect();
        if tabs.is_empty() {
            return None;
        }
        let active = (v.i("active").max(0) as usize).min(tabs.len() - 1);
        Some(Session { tabs, active })
    }

    pub fn to_json(&self) -> Value {
        json!({
            "tabs": self.tabs.iter().map(|t| json!({"panes": t.panes, "focus": t.focus, "ratio": (t.ratio * 1000.0).round() / 1000.0})).collect::<Vec<_>>(),
            "active": self.active,
        })
    }
}

/// 恢复会话时把已经不存在的存储换成可用的位置：存储还在就原样，否则换成 fallback（没有可用存储时为 None）。
pub fn sanitize_path(path: &str, storages: &[String], fallback: Option<&str>) -> Option<String> {
    let top = storage_of(path);
    if !top.is_empty() && storages.contains(&top) {
        return Some(path.to_string());
    }
    fallback.map(String::from)
}

// ---------- 系统剪贴板（§7） ----------

/// 应用内剪贴板的私有类型：统一路径列表（每行一个），第一行是 copy / cut。
pub const MIME_PATHS: &str = "application/x-lemuni-drive-paths";

pub fn encode_paths(cut: bool, paths: &[String]) -> String {
    let mut s = String::from(if cut { "cut" } else { "copy" });
    for p in paths {
        s.push('\n');
        s.push_str(p);
    }
    s
}

pub fn decode_paths(text: &str) -> Option<(bool, Vec<String>)> {
    let mut lines = text.lines();
    let cut = match lines.next()?.trim() {
        "cut" => true,
        "copy" => false,
        _ => return None,
    };
    let ps: Vec<String> = lines.map(|l| l.trim().to_string()).filter(|l| l.starts_with('/')).collect();
    if ps.is_empty() {
        None
    } else {
        Some((cut, ps))
    }
}

const URI_KEEP: &[u8] = b"-._~/!$&'()*+,;=:@";

/// 本机路径 → file:// URI（按 RFC 3986 转义，UTF-8 字节逐个转义）。
pub fn file_uri(p: &std::path::Path) -> String {
    let s = p.to_string_lossy();
    let mut out = String::from("file://");
    for b in s.as_bytes() {
        if b.is_ascii_alphanumeric() || URI_KEEP.contains(b) {
            out.push(*b as char);
        } else {
            out.push_str(&format!("%{b:02X}"));
        }
    }
    out
}

/// text/uri-list（RFC 2483：CRLF 分行）。
pub fn uri_list(files: &[PathBuf]) -> String {
    let mut s = String::new();
    for f in files {
        s.push_str(&file_uri(f));
        s.push_str("\r\n");
    }
    s
}

/// x-special/gnome-copied-files（Nautilus、Nemo、Caja 等用它区分复制与剪切）。
pub fn gnome_copied_files(files: &[PathBuf]) -> String {
    let mut s = String::from("copy");
    for f in files {
        s.push('\n');
        s.push_str(&file_uri(f));
    }
    s
}

fn percent_decode(s: &str) -> Vec<u8> {
    let b = s.as_bytes();
    let mut out = Vec::with_capacity(b.len());
    let mut i = 0;
    while i < b.len() {
        if b[i] == b'%' && i + 2 < b.len() {
            let hex = |c: u8| (c as char).to_digit(16);
            if let (Some(h), Some(l)) = (hex(b[i + 1]), hex(b[i + 2])) {
                out.push((h * 16 + l) as u8);
                i += 3;
                continue;
            }
        }
        out.push(b[i]);
        i += 1;
    }
    out
}

/// 从 text/uri-list、x-special/gnome-copied-files 或纯文本（每行一个绝对路径或 file:// URI）里取出本机文件。
/// 注释行（#）、copy / cut 首行与非本机 URI 都忽略。
pub fn parse_file_list(text: &str) -> Vec<PathBuf> {
    use std::os::unix::ffi::OsStringExt;
    let mut out = Vec::new();
    for line in text.lines() {
        let l = line.trim();
        if l.is_empty() || l.starts_with('#') || l == "copy" || l == "cut" {
            continue;
        }
        let raw = if let Some(rest) = l.strip_prefix("file://") {
            // file://host/path：只接受本机（空主机或 localhost）
            let rest = if let Some(r) = rest.strip_prefix("localhost") { r } else { rest };
            if !rest.starts_with('/') {
                continue;
            }
            percent_decode(rest)
        } else if l.starts_with('/') {
            l.as_bytes().to_vec()
        } else {
            continue;
        };
        out.push(PathBuf::from(std::ffi::OsString::from_vec(raw)));
    }
    out
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn categories() {
        assert_eq!(category("a.PDF", false), "pdf");
        assert_eq!(category("a.docx", false), "doc");
        assert_eq!(category("a.xlsx", false), "sheet");
        assert_eq!(category("a.tar.gz", false), "archive");
        assert_eq!(category("main.rs", false), "code");
        assert_eq!(category("x", true), "folder");
        assert_eq!(category("noext", false), "other");
        assert_eq!(tag_text("archive.appimage"), "APPI");
        assert_eq!(tag_text("x"), "");
    }

    #[test]
    fn names() {
        assert_eq!(display_name("Report.pdf", false, false), "Report");
        assert_eq!(display_name("Report.pdf", false, true), "Report.pdf");
        assert_eq!(display_name("dir.d", true, false), "dir.d");
        assert_eq!(display_name(".bashrc", false, false), ".bashrc");
        assert!(is_hidden(".git"));
        assert!(!is_hidden("a.git"));
        let v = filter_hidden(vec![json!({"name": ".x"}), json!({"name": "y"})], false);
        assert_eq!(v.len(), 1);
        assert_eq!(abbrev("Workspace"), "WO");
        assert_eq!(abbrev("my drive"), "MD");
        assert_eq!(abbrev("百度网盘"), "百");
        assert_eq!(abbrev(""), "?");
        assert_eq!(tab_title("/Workspace"), "Workspace");
        assert_eq!(tab_title("/Workspace/Docs/2026"), "Workspace · 2026");
        assert_eq!(tab_title("/"), "");
        assert!(is_account_driver("cos_account"));
        assert!(!is_account_driver("cos"));
    }

    #[test]
    fn views() {
        let def = ViewState::defaults("cards", 148);
        let mut t = Value::Null;
        let a = ViewState { view: "list".into(), sort: "size".into(), desc: true, card: 300 };
        t = remember_view(&t, "/A/x", &a, 3);
        assert_eq!(view_for(&t, "/A/x", &def).card, CARD_MAX);
        assert_eq!(view_for(&t, "/A/x", &def).sort, "size");
        // 没记过的目录：先看所在存储根目录
        t = remember_view(&t, "/A", &ViewState { view: "list".into(), sort: "kind".into(), desc: true, card: 120 }, 3);
        let y = view_for(&t, "/A/y", &def);
        assert_eq!((y.view.as_str(), y.card, y.sort.as_str(), y.desc), ("list", 120, "name", false));
        assert_eq!(view_for(&t, "/B", &def), def);
        t = remember_view(&t, "/B", &def, 3);
        t = remember_view(&t, "/C", &def, 3);
        assert!(t.get("/A/x").is_none(), "超出上限时丢最早的");
        assert_eq!(t.as_object().map(|m| m.len()), Some(3));
    }

    #[test]
    fn sessions() {
        let s = Session { tabs: vec![TabState { panes: vec!["/A".into(), "/B/c".into()], focus: 1, ratio: 0.4 }, TabState { panes: vec!["/C".into()], focus: 0, ratio: 0.5 }], active: 1 };
        assert_eq!(Session::from_json(&s.to_json()), Some(s));
        assert_eq!(Session::from_json(&json!({"tabs": [{"panes": ["bad"]}]})), None);
        let r = Session::from_json(&json!({"tabs": [{"panes": ["/A"], "focus": 5, "ratio": 9}], "active": 7})).unwrap();
        assert_eq!((r.active, r.tabs[0].focus, r.tabs[0].ratio), (0, 0, 0.8));
        let st = vec!["A".to_string()];
        assert_eq!(sanitize_path("/A/x", &st, None).as_deref(), Some("/A/x"));
        assert_eq!(sanitize_path("/Gone/x", &st, Some("/A")).as_deref(), Some("/A"));
        assert_eq!(sanitize_path("/Gone/x", &st, None), None);
    }

    #[test]
    fn clipboard_formats() {
        let ps = vec!["/A/x.txt".to_string(), "/B/空 格".to_string()];
        let enc = encode_paths(true, &ps);
        assert_eq!(decode_paths(&enc), Some((true, ps.clone())));
        assert_eq!(decode_paths("hello\n/x"), None);
        let files = vec![PathBuf::from("/home/u/报告 1.pdf"), PathBuf::from("/tmp/a#b")];
        let ul = uri_list(&files);
        assert_eq!(ul, "file:///home/u/%E6%8A%A5%E5%91%8A%201.pdf\r\nfile:///tmp/a%23b\r\n");
        assert_eq!(parse_file_list(&ul), files);
        let g = gnome_copied_files(&files);
        assert!(g.starts_with("copy\nfile:///home/u/"));
        assert_eq!(parse_file_list(&g), files);
        assert_eq!(parse_file_list("# comment\r\nhttp://x/y\r\nfile://otherhost/z\r\nfile://localhost/etc/hosts\r\n/abs/p\r\nrel/p"), vec![PathBuf::from("/etc/hosts"), PathBuf::from("/abs/p")]);
        assert_eq!(parse_file_list("file:///a%2"), vec![PathBuf::from("/a%2")]);
    }
}
