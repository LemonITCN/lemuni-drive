//! 访问链接与「我的分享」（docs/spec.md §8.5）的纯逻辑：驱动的链接能力、有效期档位与校验、默认链接类型、
//! 记住的有效期、域名类别名、分享名称与复制文案。界面在 src/publink.rs 与 src/pages/shares.rs。

use serde_json::Value;

use crate::json::JsonExt;
use crate::{paths, tr, tr_args};

/// 有效期常用档位（秒，文案键）。默认 1 小时。
pub const PRESETS: &[(i64, &str)] = &[
    (600, "publink.exp_10m"),
    (1800, "publink.exp_30m"),
    (3600, "publink.exp_1h"),
    (7200, "publink.exp_2h"),
    (43200, "publink.exp_12h"),
    (86400, "publink.exp_1d"),
    (604800, "publink.exp_7d"),
    (2592000, "publink.exp_30d"),
    (31536000, "publink.exp_1y"),
];

pub const DEFAULT_EXPIRES: i64 = 3600;

/// 自定义有效期的单位（值，秒数，文案键）。
pub const UNITS: &[(&str, i64, &str)] = &[("m", 60, "publink.unit_minutes"), ("h", 3600, "publink.unit_hours"), ("d", 86400, "publink.unit_days")];

/// `max_expires_seconds > 0` 时去掉超过上限的档位。
pub fn presets(max: i64) -> Vec<(i64, &'static str)> {
    PRESETS.iter().copied().filter(|(s, _)| max <= 0 || *s <= max).collect()
}

pub fn unit_seconds(unit: &str) -> i64 {
    UNITS.iter().find(|(u, _, _)| *u == unit).map(|(_, s, _)| *s).unwrap_or(60)
}

/// 自定义有效期：正整数 × 单位；不是正整数或溢出时 None。
pub fn custom_seconds(num: &str, unit: &str) -> Option<i64> {
    let n: i64 = num.trim().parse().ok()?;
    if n <= 0 {
        return None;
    }
    n.checked_mul(unit_seconds(unit))
}

#[derive(Debug, PartialEq, Eq)]
pub enum ExpiryCheck {
    Ok,
    Invalid,
    TooLong,
}

pub fn check_expires(secs: Option<i64>, max: i64) -> ExpiryCheck {
    match secs {
        None => ExpiryCheck::Invalid,
        Some(s) if s <= 0 => ExpiryCheck::Invalid,
        Some(s) if max > 0 && s > max => ExpiryCheck::TooLong,
        Some(_) => ExpiryCheck::Ok,
    }
}

/// 秒数拆成「数字 + 单位」：能整除天就用天，其次小时，否则分钟（向上取整到分钟）。
pub fn split_custom(secs: i64) -> (i64, &'static str) {
    if secs > 0 && secs % 86400 == 0 {
        (secs / 86400, "d")
    } else if secs > 0 && secs % 3600 == 0 {
        (secs / 3600, "h")
    } else {
        (((secs.max(60)) + 59) / 60, "m")
    }
}

/// 有效期的初始选择：记住的秒数是档位（且不超上限）时选档位，否则选「自定义」并拆成数字 + 单位；
/// 记住的值超上限或没有时用默认 1 小时（1 小时也超上限时用最大的档位）。
pub enum Initial {
    Preset(i64),
    Custom(i64, &'static str),
}

pub fn initial(saved: Option<i64>, max: i64) -> Initial {
    let list = presets(max);
    if let Some(s) = saved.filter(|s| *s > 0 && (max <= 0 || *s <= max)) {
        if list.iter().any(|(p, _)| *p == s) {
            return Initial::Preset(s);
        }
        let (n, u) = split_custom(s);
        return Initial::Custom(n, u);
    }
    if list.iter().any(|(p, _)| *p == DEFAULT_EXPIRES) {
        return Initial::Preset(DEFAULT_EXPIRES);
    }
    match list.last() {
        Some((p, _)) => Initial::Preset(*p),
        None => {
            let (n, u) = split_custom(max.max(60));
            Initial::Custom(n, u)
        }
    }
}

/// 上限的文字（「7 天」「12 小时」「90 分钟」）。
pub fn duration_text(secs: i64) -> String {
    let (n, u) = split_custom(secs);
    let key = match u {
        "d" => "publink.n_days",
        "h" => "publink.n_hours",
        _ => "publink.n_minutes",
    };
    tr_args(key, &[("n", n.to_string())])
}

/// info.public：true 公共读、false 私有读、null 判断不了。
pub fn public_of(v: &Value) -> Option<bool> {
    v.at("public").as_bool()
}

/// 默认链接类型：公共读 → 不带签名；私有读或未知 → 带签名。
pub fn default_signed(public: Option<bool>) -> bool {
    public != Some(true)
}

/// 域名类别名（按 kind 本地化；不认识的类别原样显示）。
pub fn kind_label(kind: &str) -> String {
    match kind {
        "default" | "accelerate" | "custom_origin" | "website" | "cdn" | "manual" => tr(&format!("publink.kind_{kind}")),
        _ => kind.to_string(),
    }
}

/// 域名下拉每一项：「类别名 · 主机」。
pub fn domain_label(d: &Value) -> String {
    format!("{} · {}", kind_label(&d.s("kind")), d.s("host"))
}

/// 默认选中的域名（default 标记的那个，没有时第一个）。
pub fn default_domain(domains: &[Value]) -> String {
    domains.iter().find(|d| d.b("default")).or_else(|| domains.first()).map(|d| d.s("host")).unwrap_or_default()
}

/// 驱动的链接能力（DriverInfo.links）。
#[derive(Debug, Clone, Copy, PartialEq, Eq, Default)]
pub struct Caps {
    pub share: bool,
    pub public_link: bool,
}

/// 驱动表里有没有任何一项带 links 字段：没有时是不认识这个字段的旧版服务端。
pub fn table_knows_links(drivers: &[Value]) -> bool {
    drivers.iter().any(|d| d.get("links").is_some())
}

/// 按驱动 ID 查能力。旧版服务端（驱动表里没有 links）保持原来的行为：「分享…」总显示、没有访问链接。
pub fn caps(drivers: &[Value], driver: &str) -> Caps {
    if !table_knows_links(drivers) {
        return Caps { share: true, public_link: false };
    }
    let Some(d) = drivers.iter().find(|d| d.s("id") == driver) else { return Caps::default() };
    let has = |c: &str| d.arr("links").iter().any(|x| x.as_str() == Some(c));
    Caps { share: has("share"), public_link: has("public_link") }
}

/// 「我的分享」的名称：第一个路径的文件名，多项时「等 N 项」。
pub fn share_name(s: &Value) -> String {
    let ps: Vec<String> = s.arr("paths").iter().filter_map(|p| p.as_str().map(String::from)).collect();
    let first = ps.first().map(|p| paths::base(p)).filter(|b| !b.is_empty()).unwrap_or_else(|| s.s("id"));
    if ps.len() > 1 {
        tr_args("myshares.name_more", &[("name", first), ("n", ps.len().to_string())])
    } else {
        first
    }
}

/// 复制分享链接的文案：有提取码时「链接：… 提取码：…」，否则只有地址。
pub fn share_copy_text(url: &str, password: &str) -> String {
    if password.is_empty() {
        url.to_string()
    } else {
        tr_args("myshares.copy_text", &[("url", url.to_string()), ("code", password.to_string())])
    }
}

/// 导出的默认文件名（与内核 Content-Disposition 一致）：「<目录名>-links.txt / .csv」。
pub fn export_filename(dir: &str, format: &str) -> String {
    let mut name = paths::base(dir);
    if name.is_empty() || name == "/" {
        name = "links".into();
    }
    format!("{name}-links.{format}")
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::strings::{set_lang, TEST_LANG};
    use serde_json::json;

    #[test]
    fn presets_filter_by_max() {
        assert_eq!(presets(0).len(), 9);
        let p = presets(7 * 86400);
        assert_eq!(p.last().unwrap().0, 604800);
        assert_eq!(p.len(), 7);
        assert!(presets(300).is_empty());
    }

    #[test]
    fn custom_and_check() {
        assert_eq!(custom_seconds("40", "m"), Some(2400));
        assert_eq!(custom_seconds(" 3 ", "d"), Some(259200));
        assert_eq!(custom_seconds("0", "h"), None);
        assert_eq!(custom_seconds("-2", "h"), None);
        assert_eq!(custom_seconds("abc", "h"), None);
        assert_eq!(custom_seconds("99999999999999999", "d"), None);
        assert_eq!(check_expires(Some(2400), 0), ExpiryCheck::Ok);
        assert_eq!(check_expires(Some(8 * 86400), 7 * 86400), ExpiryCheck::TooLong);
        assert_eq!(check_expires(Some(7 * 86400), 7 * 86400), ExpiryCheck::Ok);
        assert_eq!(check_expires(None, 0), ExpiryCheck::Invalid);
    }

    #[test]
    fn split_and_initial() {
        assert_eq!(split_custom(2400), (40, "m"));
        assert_eq!(split_custom(7200 * 3), (6, "h"));
        assert_eq!(split_custom(3 * 86400), (3, "d"));
        assert!(matches!(initial(None, 0), Initial::Preset(3600)));
        assert!(matches!(initial(Some(86400), 0), Initial::Preset(86400)));
        assert!(matches!(initial(Some(2400), 0), Initial::Custom(40, "m")));
        // 记住的值超过这个存储的上限：回到默认
        assert!(matches!(initial(Some(31536000), 7 * 86400), Initial::Preset(3600)));
        // 上限比 1 小时还短：取能用的最大档位
        assert!(matches!(initial(None, 1800), Initial::Preset(1800)));
        assert!(matches!(initial(None, 300), Initial::Custom(5, "m")));
    }

    #[test]
    fn defaults_and_domains() {
        assert!(!default_signed(Some(true)));
        assert!(default_signed(Some(false)));
        assert!(default_signed(None));
        let info = json!({"public": null, "domains": [{"host": "a.example.com", "kind": "cdn"}, {"host": "b.cos.ap-shanghai.myqcloud.com", "kind": "default", "default": true}]});
        assert_eq!(public_of(&info), None);
        assert_eq!(default_domain(&info.arr("domains")), "b.cos.ap-shanghai.myqcloud.com");
        let _g = TEST_LANG.lock().unwrap_or_else(|e| e.into_inner());
        set_lang("zh-CN");
        assert_eq!(domain_label(&info.arr("domains")[0]), "CDN 加速域名 · a.example.com");
        assert_eq!(kind_label("future_kind"), "future_kind");
        set_lang("en");
        assert_eq!(duration_text(7 * 86400), "7 days");
        set_lang("zh-CN");
        assert_eq!(duration_text(7 * 86400), "7 天");
    }

    #[test]
    fn caps_from_driver_table() {
        let old = vec![json!({"id": "cos"}), json!({"id": "baidu"})];
        assert_eq!(caps(&old, "local"), Caps { share: true, public_link: false });
        let new = vec![json!({"id": "cos", "links": ["public_link"]}), json!({"id": "baidu", "links": ["share"]}), json!({"id": "local"})];
        assert_eq!(caps(&new, "cos"), Caps { share: false, public_link: true });
        assert_eq!(caps(&new, "baidu"), Caps { share: true, public_link: false });
        assert_eq!(caps(&new, "local"), Caps::default());
        assert_eq!(caps(&new, "unknown"), Caps::default());
    }

    #[test]
    fn share_texts() {
        let _g = TEST_LANG.lock().unwrap_or_else(|e| e.into_inner());
        set_lang("zh-CN");
        assert_eq!(share_name(&json!({"paths": ["/我的百度/资料/a.pdf"]})), "a.pdf");
        assert_eq!(share_name(&json!({"paths": ["/b/a.pdf", "/b/c.pdf", "/b/d"]})), "a.pdf 等 3 项");
        assert_eq!(share_name(&json!({"id": "s1", "paths": []})), "s1");
        assert_eq!(share_copy_text("https://pan.baidu.com/s/1x", "8k2d"), "链接：https://pan.baidu.com/s/1x 提取码：8k2d");
        assert_eq!(share_copy_text("https://pan.baidu.com/s/1x", ""), "https://pan.baidu.com/s/1x");
        assert_eq!(export_filename("/COS/photos/2026", "csv"), "2026-links.csv");
        assert_eq!(export_filename("/", "txt"), "links-links.txt");
    }
}
