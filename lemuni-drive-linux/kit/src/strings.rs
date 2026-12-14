//! 界面文案（中英文，docs/desktop.md §1）。键在两种语言里都必须有，--selftest 的 report.json
//! 列出缺失与运行时用到却没登记的键；单元测试另外扫描源码里的 tr("…") 字面量。

use std::collections::{BTreeSet, HashMap};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Mutex, OnceLock};

use serde_json::Value;

use crate::json::JsonExt;
use crate::strings_linux;
use crate::strings_table::{EN, ZH};

static ENGLISH: AtomicBool = AtomicBool::new(false);
static UNKNOWN: Mutex<BTreeSet<String>> = Mutex::new(BTreeSet::new());

type Table = HashMap<&'static str, &'static str>;

fn tables() -> &'static (Table, Table) {
    static T: OnceLock<(Table, Table)> = OnceLock::new();
    // 基础表（与 macOS 同一套键）之后叠加 Linux 的表：同名键以 Linux 的说法为准
    T.get_or_init(|| (ZH.iter().chain(strings_linux::ZH).copied().collect(), EN.iter().chain(strings_linux::EN).copied().collect()))
}

/// 偏好里的语言（system / zh-CN / en）换算成实际语言：system 看 LANGUAGE、LC_ALL、LC_MESSAGES、LANG。
pub fn resolve(pref: &str) -> &'static str {
    match pref {
        "zh-CN" => "zh-CN",
        "en" => "en",
        _ => {
            for k in ["LANGUAGE", "LC_ALL", "LC_MESSAGES", "LANG"] {
                if let Ok(v) = std::env::var(k) {
                    let v = v.trim();
                    if v.is_empty() || v == "C" || v == "POSIX" {
                        continue;
                    }
                    return if v.to_ascii_lowercase().starts_with("zh") { "zh-CN" } else { "en" };
                }
            }
            "en"
        }
    }
}

pub fn set_lang(lang: &str) {
    ENGLISH.store(lang != "zh-CN", Ordering::SeqCst);
}

pub fn lang() -> &'static str {
    if is_zh() {
        "zh-CN"
    } else {
        "en"
    }
}

pub fn is_zh() -> bool {
    !ENGLISH.load(Ordering::SeqCst)
}

/// 取文案（表里没有的键记下来，自测报告里列出，界面上先显示中文或键本身）。
pub fn tr(key: &str) -> String {
    let (zh, en) = tables();
    let t = if is_zh() { zh } else { en };
    match t.get(key) {
        Some(v) => v.to_string(),
        None => {
            if let Ok(mut u) = UNKNOWN.lock() {
                u.insert(key.to_string());
            }
            zh.get(key).map(|s| s.to_string()).unwrap_or_else(|| key.to_string())
        }
    }
}

/// 取文案并替换 {name} 占位。
pub fn tr_args(key: &str, args: &[(&str, String)]) -> String {
    let mut s = tr(key);
    for (k, v) in args {
        s = s.replace(&format!("{{{k}}}"), v);
    }
    s
}

/// 服务端字段的双语标签（label / label_en、name / name_en）。
pub fn bi(j: &Value, zh: &str, en: &str) -> String {
    if is_zh() {
        let v = j.s(zh);
        if v.is_empty() {
            j.s(en)
        } else {
            v
        }
    } else {
        let v = j.s(en);
        if v.is_empty() {
            j.s(zh)
        } else {
            v
        }
    }
}

/// 两种语言的键差异（自测报告用）：{"zh-CN": [英文表有而中文表没有的键], "en": [...]}。
pub fn missing() -> Value {
    let (zh, en) = tables();
    let mut a: Vec<&str> = en.keys().filter(|k| !zh.contains_key(*k)).copied().collect();
    let mut b: Vec<&str> = zh.keys().filter(|k| !en.contains_key(*k)).copied().collect();
    a.sort();
    b.sort();
    serde_json::json!({"zh-CN": a, "en": b})
}

/// 单元测试里切换语言的测试要串行（语言是进程全局的）。
#[cfg(test)]
pub(crate) static TEST_LANG: Mutex<()> = Mutex::new(());

/// 运行时用到但表里没有的键。
pub fn unknown() -> Vec<String> {
    UNKNOWN.lock().map(|u| u.iter().cloned().collect()).unwrap_or_default()
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::path::Path;

    #[test]
    fn tables_have_same_keys_and_no_dupes() {
        assert_eq!(missing(), serde_json::json!({"zh-CN": [], "en": []}));
        for t in [ZH, EN, strings_linux::ZH, strings_linux::EN] {
            let mut seen = BTreeSet::new();
            for (k, _) in t {
                assert!(seen.insert(*k), "文案表里重复的键：{k}");
            }
        }
    }

    #[test]
    fn args_replace() {
        let _g = TEST_LANG.lock().unwrap_or_else(|e| e.into_inner());
        set_lang("zh-CN");
        assert_eq!(tr_args("files.count", &[("n", "3".into())]), "3 项");
        set_lang("en");
        assert_eq!(tr_args("files.count", &[("n", "3".into())]), "3 items");
        set_lang("zh-CN");
    }

    /// 扫描各工程源码里的 tr("…") / tr_args("…") 字面量，键必须在两张表里都有。
    #[test]
    fn every_literal_key_exists() {
        let root = Path::new(env!("CARGO_MANIFEST_DIR")).join("..");
        let mut files = Vec::new();
        for dir in ["src", "webview/src", "webview41/src", "kit/src"] {
            collect(&root.join(dir), &mut files);
        }
        let (zh, en) = tables();
        let mut bad = Vec::new();
        for f in files {
            let text = std::fs::read_to_string(&f).unwrap_or_default();
            for pat in ["tr(\"", "tr_args(\""] {
                let mut rest = text.as_str();
                while let Some(i) = rest.find(pat) {
                    // 排除 xtr(" 之类的其他函数
                    let prev = rest[..i].chars().last();
                    rest = &rest[i + pat.len()..];
                    if prev.is_some_and(|c| c.is_alphanumeric() || c == '_') {
                        continue;
                    }
                    let Some(end) = rest.find('"') else { break };
                    let key = &rest[..end];
                    let is_key = !key.is_empty() && key.contains('.') && key.chars().all(|c| c.is_ascii_lowercase() || c.is_ascii_digit() || c == '_' || c == '.');
                    if !is_key || key.ends_with('.') {
                        continue;
                    }
                    if !zh.contains_key(key) || !en.contains_key(key) {
                        bad.push(format!("{}: {key}", f.display()));
                    }
                }
            }
        }
        bad.sort();
        bad.dedup();
        assert!(bad.is_empty(), "文案表缺少这些键：\n{}", bad.join("\n"));
    }

    fn collect(dir: &Path, out: &mut Vec<std::path::PathBuf>) {
        let Ok(rd) = std::fs::read_dir(dir) else { return };
        for e in rd.flatten() {
            let p = e.path();
            if p.is_dir() {
                collect(&p, out);
            } else if p.extension().is_some_and(|x| x == "rs") && !p.ends_with("strings_table.rs") {
                out.push(p);
            }
        }
    }
}
