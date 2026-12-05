//! 「打开分享链接」对话框的纯逻辑（docs/spec.md §8.4「界面」）：文本里的提取码识别、错误码归类、
//! 默认转存位置、分享目录树（逐级展开、分页、勾选与全选、所选数量与大小、转存请求里的 paths / all）。
//!
//! 链接识别以内核 `/shares/parse` 为准；这里只在界面上预填提取码（规则与内核相同：地址参数优先，
//! 否则取地址后 60 个字符内「提取码 / 访问码 / 密码 / 提取 / code / pwd」后面的 4–8 位字母数字）。

use std::collections::{BTreeSet, HashMap};

use serde_json::Value;

use crate::json::JsonExt;
use crate::paths;

// ---------- 提取码 ----------

/// 文本里第一个 http(s) 地址（或没写协议的 `xxx.com/…`）在文本里的字节区间。
fn first_url(text: &str) -> Option<(usize, usize)> {
    let lower = text.to_ascii_lowercase();
    let start = match (lower.find("https://"), lower.find("http://")) {
        (Some(a), Some(b)) => Some(a.min(b)),
        (a, b) => a.or(b),
    };
    let start = start.or_else(|| {
        // 没写协议：找「域名/」形态的第一个词
        let mut off = 0;
        for w in text.split(|c: char| c.is_whitespace() || !c.is_ascii()) {
            let ok = w.contains('/') && w.split('/').next().is_some_and(|h| h.contains('.') && h.chars().all(|c| c.is_ascii_alphanumeric() || c == '.' || c == '-'));
            if ok {
                return Some(off + text[off..].find(w).unwrap_or(0));
            }
            off += w.len();
            // 跳过分隔符
            while off < text.len() && !text.is_char_boundary(off) {
                off += 1;
            }
        }
        None
    })?;
    let end = text[start..].find(|c: char| c.is_whitespace() || !c.is_ascii() || matches!(c, '"' | '\'' | '<' | '>' | ')' | ']' | '，')).map(|i| start + i).unwrap_or(text.len());
    Some((start, end))
}

fn is_code(s: &str) -> bool {
    (4..=8).contains(&s.len()) && s.chars().all(|c| c.is_ascii_alphanumeric())
}

/// 从文本里识别提取码（界面预填用）；没有时为空串。
pub fn detect_password(text: &str) -> String {
    let Some((s, e)) = first_url(text) else { return String::new() };
    let url = &text[s..e];
    // 1. 地址参数
    if let Some(q) = url.split_once('?').map(|(_, q)| q) {
        let q = q.split('#').next().unwrap_or("");
        for kv in q.split('&') {
            if let Some((k, v)) = kv.split_once('=') {
                if matches!(k.to_ascii_lowercase().as_str(), "pwd" | "password" | "passcode" | "pass" | "code" | "access_code") && is_code(v) {
                    return v.to_string();
                }
            }
        }
    }
    // 2. 地址后 60 个字符内的「提取码：xxxx」
    let tail: String = text[e..].chars().take(60).collect();
    let low = tail.to_ascii_lowercase();
    let mut best: Option<(usize, String)> = None;
    for kw in ["提取码", "访问码", "密码", "提取", "code", "pwd"] {
        let mut from = 0;
        while let Some(i) = low[from..].find(kw) {
            let at = from + i;
            from = at + kw.len();
            // 关键字后面跳过冒号、等号、空白
            let rest = &tail[from..];
            let rest = rest.trim_start_matches(|c: char| c.is_whitespace() || matches!(c, ':' | '：' | '=' | '-' | '是' | '为' | '「' | '【' | '['));
            let code: String = rest.chars().take_while(|c| c.is_ascii_alphanumeric()).collect();
            if is_code(&code) && best.as_ref().is_none_or(|(b, _)| at < *b) {
                best = Some((at, code));
            }
        }
    }
    best.map(|(_, c)| c).unwrap_or_default()
}

// ---------- 错误归类 ----------

/// 内核错误码 → 对话框里的状态：password / unavailable / verification / no_storage / rate / auth / error。
pub fn error_kind(code: &str) -> &'static str {
    match code {
        "share_password_required" => "password",
        "share_unavailable" => "unavailable",
        "verification_required" => "verification",
        "not_supported" => "no_storage",
        "rate_limited" => "rate",
        "auth_expired" | "reauth_required" | "needs_login" => "auth",
        _ => "error",
    }
}

// ---------- 默认转存位置 ----------

/// 默认转存位置（统一路径）：从某个窗格打开且那个存储能直接转存时用窗格当前目录；
/// 否则第一个能直接转存的同网盘存储的上次转存目录（`last`：存储名 → 统一路径），没有记录时是存储根；
/// 都没有时用窗格目录（跨网盘，经中转），再没有为 None。
pub fn default_target(can_save_to: &[String], last: &Value, origin: Option<&str>) -> Option<String> {
    let storage_of = |p: &str| paths::components(p).first().cloned().unwrap_or_default();
    if let Some(o) = origin.filter(|o| o.len() > 1) {
        if can_save_to.iter().any(|s| *s == storage_of(o)) {
            return Some(o.to_string());
        }
    }
    if let Some(s) = can_save_to.first() {
        let root = format!("/{s}");
        let l = last.s(s);
        if l == root || l.starts_with(&format!("{root}/")) {
            return Some(l);
        }
        return Some(root);
    }
    origin.filter(|o| o.len() > 1).map(String::from)
}

// ---------- 目录树 ----------

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Check {
    On,
    Off,
    Mixed,
}

#[derive(Clone, Debug, Default)]
pub struct Node {
    pub entry: Value,
    /// None：还没加载过。
    pub children: Option<Vec<String>>,
    /// 下一页的游标（空 = 没有更多）。
    pub next: String,
    pub expanded: bool,
    pub loading: bool,
    pub error: String,
}

impl Node {
    pub fn is_dir(&self) -> bool {
        self.entry.b("is_dir")
    }
    pub fn size(&self) -> i64 {
        self.entry.i("size")
    }
    /// 子目录全部加载完（没有下一页）。
    pub fn complete(&self) -> bool {
        self.children.is_some() && self.next.is_empty()
    }
}

/// 树里可见的一行。
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Row {
    Entry { path: String, depth: usize },
    /// 「加载更多」（dir 的下一页）。
    More { dir: String, depth: usize },
    Loading { dir: String, depth: usize },
    Error { dir: String, depth: usize, message: String },
}

/// 所选内容的统计。
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Summary {
    /// 选中的顶层条目数（目录算一项）。
    pub items: usize,
    pub dirs: usize,
    pub bytes: i64,
    /// 大小是否准确（选中了大小未知的目录时为 false，显示「以上」）。
    pub exact: bool,
}

#[derive(Default)]
pub struct Tree {
    nodes: HashMap<String, Node>,
    sel: BTreeSet<String>,
    all: bool,
    /// 链接指向分享里的子目录时为 true：根下只有那个子目录，「全选」= 选中它，不发 all。
    sub_root: bool,
}

fn is_under(p: &str, dir: &str) -> bool {
    dir == "/" && p != "/" || p.starts_with(&format!("{}/", dir.trim_end_matches('/')))
}

impl Tree {
    pub fn new() -> Tree {
        let mut t = Tree::default();
        t.nodes.insert("/".into(), Node { entry: serde_json::json!({"path": "/", "name": "/", "is_dir": true, "size": -1}), ..Default::default() });
        t
    }

    /// 链接指向分享里的子目录 dir：根下只放这个目录并展开（之后 set_children(dir, …) 放它的内容）。
    pub fn set_sub_root(&mut self, dir: &str) {
        self.sub_root = true;
        self.set_children("/", &[serde_json::json!({"path": dir, "name": paths::base(dir), "is_dir": true, "size": -1})], "", false);
        if let Some(n) = self.nodes.get_mut(dir) {
            n.expanded = true;
        }
    }

    pub fn node(&self, path: &str) -> Option<&Node> {
        self.nodes.get(path)
    }

    pub fn node_mut(&mut self, path: &str) -> Option<&mut Node> {
        self.nodes.get_mut(path)
    }

    pub fn root_loaded(&self) -> bool {
        self.nodes.get("/").is_some_and(|n| n.children.is_some())
    }

    /// 放入一页目录内容（`/shares/inspect` 的 entries）；append 为 false 时替换已有子项。
    /// entries 里比 dir 更深的条目（depth > 1 时）挂到各自的父目录下。
    pub fn set_children(&mut self, dir: &str, entries: &[Value], next: &str, append: bool) {
        let dir = if dir.is_empty() { "/" } else { dir };
        if !self.nodes.contains_key(dir) {
            self.nodes.insert(dir.into(), Node { entry: serde_json::json!({"path": dir, "name": paths::base(dir), "is_dir": true, "size": -1}), ..Default::default() });
        }
        if !append {
            if let Some(n) = self.nodes.get_mut(dir) {
                n.children = Some(Vec::new());
            }
        }
        for e in entries {
            let p = e.s("path");
            if p.is_empty() || p == "/" {
                continue;
            }
            // 父目录不在树里时（子目录链接的入口）挂到 dir 下
            let parent = Some(paths::parent(&p)).filter(|x| self.nodes.contains_key(x)).unwrap_or_else(|| dir.to_string());
            let kids = self.nodes.get_mut(&parent).map(|n| n.children.get_or_insert_with(Vec::new));
            let Some(kids) = kids else { continue };
            if !kids.contains(&p) {
                kids.push(p.clone());
            }
            match self.nodes.get_mut(&p) {
                Some(n) => n.entry = e.clone(),
                None => {
                    self.nodes.insert(p.clone(), Node { entry: e.clone(), ..Default::default() });
                }
            }
        }
        if let Some(n) = self.nodes.get_mut(dir) {
            n.children.get_or_insert_with(Vec::new);
            n.next = next.to_string();
            n.loading = false;
            n.error.clear();
        }
    }

    pub fn children(&self, dir: &str) -> Vec<String> {
        self.nodes.get(dir).and_then(|n| n.children.clone()).unwrap_or_default()
    }

    /// 当前可见的行（展开的目录逐级展开）。
    pub fn rows(&self) -> Vec<Row> {
        let mut out = Vec::new();
        self.walk("/", 0, &mut out);
        out
    }

    fn walk(&self, dir: &str, depth: usize, out: &mut Vec<Row>) {
        let Some(n) = self.nodes.get(dir) else { return };
        for c in n.children.iter().flatten() {
            out.push(Row::Entry { path: c.clone(), depth });
            if let Some(cn) = self.nodes.get(c) {
                if cn.is_dir() && cn.expanded {
                    if cn.loading && cn.children.is_none() {
                        out.push(Row::Loading { dir: c.clone(), depth: depth + 1 });
                    } else if !cn.error.is_empty() && cn.children.is_none() {
                        out.push(Row::Error { dir: c.clone(), depth: depth + 1, message: cn.error.clone() });
                    } else {
                        self.walk(c, depth + 1, out);
                    }
                }
            }
        }
        if n.loading && n.children.is_some() {
            out.push(Row::Loading { dir: dir.into(), depth });
        } else if !n.error.is_empty() && n.children.is_some() {
            out.push(Row::Error { dir: dir.into(), depth, message: n.error.clone() });
        } else if !n.next.is_empty() {
            out.push(Row::More { dir: dir.into(), depth });
        }
    }

    /// 自己或某个上级被选中（或全选）。
    fn covered(&self, path: &str) -> bool {
        if self.all || self.sel.contains(path) {
            return true;
        }
        let mut p = path.to_string();
        while p != "/" {
            p = paths::parent(&p);
            if p != "/" && self.sel.contains(&p) {
                return true;
            }
        }
        false
    }

    pub fn check(&self, path: &str) -> Check {
        if self.covered(path) {
            return Check::On;
        }
        if self.sel.iter().any(|s| is_under(s, path)) {
            return Check::Mixed;
        }
        Check::Off
    }

    /// 全选框的状态。
    pub fn all_check(&self) -> Check {
        if self.sub_root {
            return self.children("/").first().map(|p| self.check(p)).unwrap_or(Check::Off);
        }
        if self.all {
            Check::On
        } else if self.sel.is_empty() {
            Check::Off
        } else {
            Check::Mixed
        }
    }

    pub fn select_all(&mut self, on: bool) {
        self.sel.clear();
        self.all = on && !self.sub_root;
        if on && self.sub_root {
            self.sel.extend(self.children("/"));
        }
    }

    pub fn toggle(&mut self, path: &str, on: bool) {
        if path == "/" {
            self.select_all(on);
            return;
        }
        if on {
            if self.covered(path) {
                return;
            }
            self.sel.retain(|s| !is_under(s, path));
            self.sel.insert(path.to_string());
            self.collapse_up(path);
            return;
        }
        // 取消：先去掉自己与下级
        self.sel.retain(|s| s != path && !is_under(s, path));
        if !self.covered(path) {
            return;
        }
        // 被上级（或全选）覆盖：把覆盖它的那一级拆成「已加载的其他子项」，逐级往下直到它自己
        let mut chain = vec![path.to_string()];
        let mut p = path.to_string();
        let mut top = None;
        while p != "/" {
            p = paths::parent(&p);
            chain.push(p.clone());
            if (p == "/" && self.all) || (p != "/" && self.sel.contains(&p)) {
                top = Some(chain.len() - 1);
                break;
            }
        }
        let Some(top) = top else { return };
        chain.truncate(top + 1);
        chain.reverse(); // 从覆盖它的那一级往下
        if chain[0] == "/" {
            self.all = false;
        } else {
            self.sel.remove(&chain[0]);
        }
        for w in chain.windows(2) {
            let (dir, keep_out) = (&w[0], &w[1]);
            for c in self.children(dir) {
                if c != *keep_out {
                    self.sel.insert(c);
                }
            }
        }
    }

    /// 某个目录下已加载的子项全部选中且没有更多页时，换成选中这个目录本身（逐级向上；到根即全选）。
    fn collapse_up(&mut self, path: &str) {
        let mut p = path.to_string();
        loop {
            let dir = paths::parent(&p);
            let Some(n) = self.nodes.get(&dir) else { return };
            if !n.complete() {
                return;
            }
            let kids = n.children.clone().unwrap_or_default();
            if kids.is_empty() || !kids.iter().all(|k| self.sel.contains(k)) {
                return;
            }
            for k in &kids {
                self.sel.remove(k);
            }
            if dir == "/" {
                if self.sub_root {
                    // 子目录链接：不并成「全部」，保持选中各项
                    for k in kids {
                        self.sel.insert(k);
                    }
                    return;
                }
                self.all = true;
                return;
            }
            self.sel.insert(dir.clone());
            p = dir;
        }
    }

    /// 转存请求：None = 什么都没选；Some((true, [])) = 全部；Some((false, 分享内路径)) = 这些条目。
    pub fn request(&self) -> Option<(bool, Vec<String>)> {
        if self.all {
            return Some((true, Vec::new()));
        }
        if self.sel.is_empty() {
            return None;
        }
        Some((false, self.sel.iter().cloned().collect()))
    }

    /// 所选数量与大小。全选时用分享信息里的总数 / 总大小（网盘给出时，-1 为未知）。
    pub fn summary(&self, info_files: i64, info_size: i64) -> Summary {
        let list: Vec<String> = if self.all { self.children("/") } else { self.sel.iter().cloned().collect() };
        let mut s = Summary { exact: true, ..Default::default() };
        for p in &list {
            let Some(n) = self.nodes.get(p) else {
                s.items += 1;
                s.exact = false;
                continue;
            };
            s.items += 1;
            if n.is_dir() {
                s.dirs += 1;
            }
            if n.size() >= 0 {
                s.bytes += n.size();
            } else {
                s.exact = false;
            }
        }
        if self.all {
            let more = self.nodes.get("/").is_some_and(|n| !n.next.is_empty());
            if more {
                s.exact = false;
            }
            if info_size >= 0 {
                s.bytes = info_size;
                s.exact = true;
            }
            if info_files >= 0 && more {
                s.items = s.items.max(info_files as usize);
            }
        }
        s
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    #[test]
    fn password_detection() {
        assert_eq!(detect_password("链接: https://pan.baidu.com/s/1AbCdEf 提取码: x7k2 复制这段内容后打开"), "x7k2");
        assert_eq!(detect_password("https://pan.baidu.com/s/1AbCdEf?pwd=ab12 提取码: zzzz"), "ab12");
        assert_eq!(detect_password("「电影」https://www.alipan.com/s/AbCdEfGh123 提取码：9QwE\n点击链接保存"), "9QwE");
        assert_eq!(detect_password("https://pan.quark.cn/s/0123456789ab"), "");
        assert_eq!(detect_password("pan.baidu.com/s/1xyz 密码 abcd"), "abcd");
        assert_eq!(detect_password("https://cloud.189.cn/t/AbC123（访问码：k9m3）"), "k9m3");
        // 太短、太长都不算
        assert_eq!(detect_password("https://pan.baidu.com/s/1xyz 提取码 abc"), "");
        assert_eq!(detect_password("https://pan.baidu.com/s/1xyz code: abcdefghij"), "");
        // 离地址超过 60 个字符的不算
        let far = format!("https://pan.baidu.com/s/1xyz {} 提取码 abcd", "很".repeat(70));
        assert_eq!(detect_password(&far), "");
        assert_eq!(detect_password("没有链接 提取码 abcd"), "");
    }

    #[test]
    fn error_kinds() {
        assert_eq!(error_kind("share_password_required"), "password");
        assert_eq!(error_kind("share_unavailable"), "unavailable");
        assert_eq!(error_kind("verification_required"), "verification");
        assert_eq!(error_kind("not_supported"), "no_storage");
        assert_eq!(error_kind("boom"), "error");
    }

    #[test]
    fn default_targets() {
        let can = vec!["百度".to_string(), "百度2".to_string()];
        let last = json!({"百度": "/百度/资料/转存", "百度2": "/别处"});
        assert_eq!(default_target(&can, &last, None).as_deref(), Some("/百度/资料/转存"));
        assert_eq!(default_target(&can, &json!({}), None).as_deref(), Some("/百度"));
        assert_eq!(default_target(&can, &last, Some("/百度2/下载")).as_deref(), Some("/百度2/下载"));
        // 窗格在别的存储：仍按同网盘默认
        assert_eq!(default_target(&can, &last, Some("/Workspace/a")).as_deref(), Some("/百度/资料/转存"));
        // 记录不在该存储下：用存储根
        assert_eq!(default_target(&["百度2".to_string()], &last, None).as_deref(), Some("/百度2"));
        assert_eq!(default_target(&[], &last, Some("/Workspace/a")).as_deref(), Some("/Workspace/a"));
        assert_eq!(default_target(&[], &last, Some("/")), None);
    }

    fn e(p: &str, dir: bool, size: i64) -> Value {
        json!({"path": p, "name": paths::base(p), "is_dir": dir, "size": size})
    }

    fn sample() -> Tree {
        let mut t = Tree::new();
        t.set_children("/", &[e("/电影", true, -1), e("/说明.txt", false, 100), e("/图集.zip", false, 900)], "", false);
        t.set_children("/电影", &[e("/电影/a.mkv", false, 1000), e("/电影/b.mkv", false, 2000)], "c2", false);
        t
    }

    #[test]
    fn rows_and_paging() {
        let mut t = sample();
        assert_eq!(t.rows().len(), 3);
        t.node_mut("/电影").unwrap().expanded = true;
        let r = t.rows();
        assert_eq!(r[1], Row::Entry { path: "/电影/a.mkv".into(), depth: 1 });
        assert_eq!(r[3], Row::More { dir: "/电影".into(), depth: 1 });
        t.set_children("/电影", &[e("/电影/c.mkv", false, 10)], "", true);
        let r = t.rows();
        assert_eq!(r.len(), 6);
        assert!(!r.iter().any(|x| matches!(x, Row::More { .. })));
        // 未加载的目录展开时显示加载中
        t.set_children("/", &[e("/空", true, -1)], "", true);
        let n = t.node_mut("/空").unwrap();
        n.expanded = true;
        n.loading = true;
        assert!(t.rows().contains(&Row::Loading { dir: "/空".into(), depth: 1 }));
        // 重复的条目不会出现两次
        t.set_children("/", &[e("/说明.txt", false, 100)], "", true);
        assert_eq!(t.children("/").iter().filter(|p| *p == "/说明.txt").count(), 1);
    }

    #[test]
    fn selecting() {
        let mut t = sample();
        assert_eq!(t.request(), None);
        t.toggle("/电影/a.mkv", true);
        assert_eq!(t.check("/电影"), Check::Mixed);
        assert_eq!(t.all_check(), Check::Mixed);
        // 「电影」还有下一页：两个都选也不并成目录
        t.toggle("/电影/b.mkv", true);
        assert_eq!(t.request(), Some((false, vec!["/电影/a.mkv".into(), "/电影/b.mkv".into()])));
        t.toggle("/电影", true);
        assert_eq!(t.request(), Some((false, vec!["/电影".into()])));
        assert_eq!(t.check("/电影/a.mkv"), Check::On);
        // 取消被目录覆盖的一项：目录拆成其余已加载子项
        t.toggle("/电影/a.mkv", false);
        assert_eq!(t.request(), Some((false, vec!["/电影/b.mkv".into()])));
        // 根下全选上 → 全选
        t.toggle("/电影", true);
        t.toggle("/说明.txt", true);
        t.toggle("/图集.zip", true);
        assert_eq!(t.request(), Some((true, vec![])));
        assert_eq!(t.all_check(), Check::On);
        // 全选后取消一项
        t.toggle("/电影/b.mkv", false);
        let (all, ps) = t.request().unwrap();
        assert!(!all);
        assert_eq!(ps, vec!["/图集.zip".to_string(), "/电影/a.mkv".into(), "/说明.txt".into()]);
        t.select_all(false);
        assert_eq!(t.request(), None);
    }

    #[test]
    fn sub_root_never_sends_all() {
        let mut t = Tree::new();
        t.set_sub_root("/剧集/第一季");
        t.set_children("/剧集/第一季", &[e("/剧集/第一季/01.mkv", false, 5), e("/剧集/第一季/02.mkv", false, 6)], "", false);
        assert_eq!(t.rows().len(), 3);
        t.select_all(true);
        assert_eq!(t.request(), Some((false, vec!["/剧集/第一季".into()])));
        assert_eq!(t.all_check(), Check::On);
        t.select_all(false);
        t.toggle("/剧集/第一季/01.mkv", true);
        t.toggle("/剧集/第一季/02.mkv", true);
        assert_eq!(t.request(), Some((false, vec!["/剧集/第一季".into()])));
        assert_eq!(t.summary(-1, -1).bytes, 0);
    }

    #[test]
    fn summaries() {
        let mut t = sample();
        t.toggle("/说明.txt", true);
        t.toggle("/图集.zip", true);
        assert_eq!(t.summary(-1, -1), Summary { items: 2, dirs: 0, bytes: 1000, exact: true });
        t.toggle("/电影", true);
        let s = t.summary(-1, -1);
        assert_eq!((s.items, s.dirs, s.exact), (3, 1, false));
        t.select_all(true);
        assert_eq!(t.summary(12, 5000), Summary { items: 3, dirs: 1, bytes: 5000, exact: true });
        // 根还有下一页时按网盘给的总数
        t.node_mut("/").unwrap().next = "p2".into();
        assert_eq!(t.summary(12, -1).items, 12);
        assert!(!t.summary(12, -1).exact);
    }
}
