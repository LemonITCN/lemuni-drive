//! 驱动配置表单（vfs.DriverInfo.Fields）的纯逻辑：显示条件、初始值、校验、提交内容。
//! 与 Web 的 lib/driverForm.ts、macOS 的 DriverForm 同一套规则；界面不写死任何驱动的字段（spec §6）。
//!
//! 密钥字段只写不读（spec §12.3）：接口返回 {"set": true} 表示已设置；修改时留空表示保持原值；
//! 修改了标记 endpoint 的字段时，全部可见密钥字段必须重新输入。
//! 内嵌官方登录页（`webview_modes`，docs/drivers.md §3.1）的登录方式在 Linux 图形客户端里可用。

use std::collections::BTreeMap;

use serde_json::{Map, Value};

use crate::json::{as_bool, as_text, JsonExt};

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum FieldError {
    Required,
    Number,
    Reenter,
}

impl FieldError {
    pub fn key(self) -> &'static str {
        match self {
            FieldError::Required => "required",
            FieldError::Number => "number",
            FieldError::Reenter => "reenter",
        }
    }
}

pub type Values = BTreeMap<String, Value>;

pub fn is_secret_set(v: &Value) -> bool {
    v.b("set")
}

/// 字段默认值：bool 为 false，select 为第一项，其余为空串。
pub fn default_of(f: &Value) -> Value {
    if f.has("default") {
        return f.at("default").clone();
    }
    match f.s("type").as_str() {
        "bool" => Value::Bool(false),
        "select" => f.arr("options").first().map(|o| o.at("value").clone()).unwrap_or(Value::String(String::new())),
        _ => Value::String(String::new()),
    }
}

fn same(a: &Value, b: &Value) -> bool {
    as_text(a) == as_text(b)
}

/// 按 show_if 判断是否显示；条件值可以是数组（任一相等即可）。
pub fn visible(f: &Value, values: &Values, fields: &[Value]) -> bool {
    let Some(cond) = f.at("show_if").as_object() else { return true };
    for (k, want) in cond {
        let have = values.get(k).cloned().unwrap_or_else(|| fields.iter().find(|x| x.s("key") == *k).map(default_of).unwrap_or(Value::Null));
        match want {
            Value::Array(list) => {
                if !list.iter().any(|w| same(w, &have)) {
                    return false;
                }
            }
            w => {
                if !same(w, &have) {
                    return false;
                }
            }
        }
    }
    true
}

pub fn visible_fields<'a>(fields: &'a [Value], values: &Values) -> Vec<&'a Value> {
    fields.iter().filter(|f| visible(f, values, fields)).collect()
}

/// 初始值：编辑时取已有配置（密钥字段一律留空），否则取默认值。
pub fn initial_values(fields: &[Value], config: &Value) -> Values {
    let mut out = Values::new();
    for f in fields {
        let k = f.s("key");
        let has = config.get(&k).is_some();
        let v = if f.b("secret") {
            Value::String(String::new())
        } else if has && !is_secret_set(config.at(&k)) {
            config.at(&k).clone()
        } else {
            default_of(f)
        };
        out.insert(k, v);
    }
    out
}

fn is_empty(v: &Value) -> bool {
    match v {
        Value::Null => true,
        Value::String(s) => s.trim().is_empty(),
        _ => false,
    }
}

/// 按字段类型转换输入值；数字非法时第二项为 false。
fn coerce(f: &Value, v: &Value) -> (Option<Value>, bool) {
    let t = f.s("type");
    if t == "bool" {
        return (Some(Value::Bool(as_bool(v))), true);
    }
    if t == "number" {
        if is_empty(v) {
            return (None, true);
        }
        if v.is_number() {
            return (Some(v.clone()), true);
        }
        return match as_text(v).trim().parse::<f64>() {
            Ok(d) if d.is_finite() => {
                let n = if d.fract() == 0.0 && d.abs() < 9.0e15 { Value::from(d as i64) } else { Value::from(d) };
                (Some(n), true)
            }
            _ => (None, false),
        };
    }
    if f.b("secret") || t == "password" || t == "textarea" {
        return (Some(Value::String(as_text(v))), true);
    }
    match v {
        Value::String(s) => (Some(Value::String(s.trim().to_string())), true),
        other => (Some(other.clone()), true),
    }
}

pub fn endpoint_changed(fields: &[Value], values: &Values, original: &Value) -> bool {
    if !original.is_object() {
        return false;
    }
    fields.iter().any(|f| {
        if !f.b("endpoint") || !visible(f, values, fields) {
            return false;
        }
        let k = f.s("key");
        let (v, _) = coerce(f, values.get(&k).unwrap_or(&Value::Null));
        let before = original.get(&k).cloned().unwrap_or_else(|| default_of(f));
        !same(&v.unwrap_or(Value::Null), &before)
    })
}

/// 生成提交给接口的 config 与逐字段错误。新建提交全部可见字段；编辑只提交改过的非密钥字段与填写了的密钥字段。
pub fn build(fields: &[Value], values: &Values, edit: bool, original: &Value, authorized: bool) -> (Value, BTreeMap<String, FieldError>) {
    let mut config = Map::new();
    let mut errors = BTreeMap::new();
    let reenter = edit && endpoint_changed(fields, values, original);
    for f in visible_fields(fields, values) {
        let k = f.s("key");
        let raw = values.get(&k).cloned().unwrap_or(Value::Null);
        if f.b("from_auth") && is_empty(&raw) {
            continue;
        }
        if f.b("secret") {
            let typed = !is_empty(&raw);
            let was_set = is_secret_set(original.at(&k));
            if typed {
                if let (Some(v), _) = coerce(f, &raw) {
                    config.insert(k, v);
                }
            } else if edit && reenter && was_set {
                errors.insert(k, FieldError::Reenter);
            } else if f.b("required") && !(edit && was_set) && !(authorized && f.b("from_auth")) {
                errors.insert(k, FieldError::Required);
            }
            continue;
        }
        let (v, ok_num) = coerce(f, &raw);
        if !ok_num {
            errors.insert(k, FieldError::Number);
            continue;
        }
        if f.b("required") && f.s("type") != "bool" && is_empty(v.as_ref().unwrap_or(&Value::Null)) {
            errors.insert(k, FieldError::Required);
            continue;
        }
        if !edit {
            if let Some(v) = v {
                config.insert(k, v);
            }
        } else {
            let before = original.get(&k).cloned().unwrap_or_else(|| default_of(f));
            let nv = v.unwrap_or(Value::String(String::new()));
            if !same(&nv, &before) {
                config.insert(k, nv);
            }
        }
    }
    (Value::Object(config), errors)
}

/// 交互授权（扫码、内嵌登录页）前要提交的配置：只取可见的非密钥、非 from_auth 字段。
pub fn auth_prefill(fields: &[Value], values: &Values) -> Value {
    let mut out = Map::new();
    for f in visible_fields(fields, values) {
        if f.b("from_auth") {
            continue;
        }
        let k = f.s("key");
        if let (Some(v), _) = coerce(f, values.get(&k).unwrap_or(&Value::Null)) {
            if !is_empty(&v) {
                out.insert(k, v);
            }
        }
    }
    Value::Object(out)
}

/// 当前登录方式是否需要交互授权。
pub fn needs_interactive_auth(driver: &Value, values: &Values) -> bool {
    let auth = driver.at("auth");
    let modes = auth.strs("modes");
    if modes.is_empty() {
        return false;
    }
    let mf = auth.s("mode_field");
    if mf.is_empty() {
        return true;
    }
    let v = values.get(&mf).cloned().unwrap_or_else(|| driver.arr("fields").iter().find(|f| f.s("key") == mf).map(default_of).unwrap_or(Value::Null));
    modes.contains(&as_text(&v))
}

/// 当前登录方式是否是内嵌官方登录页（docs/drivers.md §3.1 的 webview_modes）。
pub fn is_webview_mode(driver: &Value, values: &Values) -> bool {
    let auth = driver.at("auth");
    let mf = auth.s("mode_field");
    if mf.is_empty() {
        return false;
    }
    let v = values.get(&mf).cloned().unwrap_or_else(|| driver.arr("fields").iter().find(|f| f.s("key") == mf).map(default_of).unwrap_or(Value::Null));
    auth.strs("webview_modes").contains(&as_text(&v))
}

/// 存储名（spec §7）：字母数字、汉字、_ . -，1～64 个字符。
pub fn valid_storage_name(name: &str) -> bool {
    let n = name.chars().count();
    if !(1..=64).contains(&n) || name == "." || name == ".." {
        return false;
    }
    name.chars().all(|c| {
        (c.is_ascii_alphanumeric() || "_.-".contains(c))
            || ('\u{4E00}'..='\u{9FFF}').contains(&c)
            || ('\u{3400}'..='\u{4DBF}').contains(&c)
            || ('\u{20000}'..='\u{2EBEF}').contains(&c)
    })
}

/// 轮询间隔（秒）：poll_after 可能是 Go Duration 纳秒、毫秒或秒（同 Web lib/format.ts pollDelayMs）。
pub fn poll_delay(v: &Value) -> f64 {
    let n = crate::json::as_f64(v);
    if n <= 0.0 {
        return 2.0;
    }
    let s = if n >= 1_000_000.0 {
        n / 1e9
    } else if n >= 100.0 {
        n / 1000.0
    } else {
        n
    };
    s.clamp(1.0, 10.0)
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    fn fields() -> Vec<Value> {
        json!([
            {"key": "login_mode", "type": "select", "options": [{"value": "qrcode"}, {"value": "cookie"}, {"value": "web_login"}]},
            {"key": "cookie", "type": "textarea", "secret": true, "required": true, "from_auth": true, "show_if": {"login_mode": ["cookie", "web_login"]}},
            {"key": "endpoint", "type": "text", "endpoint": true, "required": true},
            {"key": "secret", "type": "password", "secret": true, "required": true},
            {"key": "port", "type": "number"},
            {"key": "tls", "type": "bool"}
        ])
        .as_array()
        .unwrap()
        .clone()
    }

    #[test]
    fn visibility_and_defaults() {
        let fs = fields();
        let mut v = initial_values(&fs, &Value::Null);
        assert_eq!(v["login_mode"], "qrcode");
        assert_eq!(v["tls"], false);
        assert!(!visible(&fs[1], &v, &fs));
        v.insert("login_mode".into(), json!("web_login"));
        assert!(visible(&fs[1], &v, &fs));
    }

    #[test]
    fn build_create_and_errors() {
        let fs = fields();
        let mut v = initial_values(&fs, &Value::Null);
        v.insert("port".into(), json!("abc"));
        let (_, e) = build(&fs, &v, false, &Value::Null, false);
        assert_eq!(e.get("endpoint"), Some(&FieldError::Required));
        assert_eq!(e.get("secret"), Some(&FieldError::Required));
        assert_eq!(e.get("port"), Some(&FieldError::Number));
        v.insert("endpoint".into(), json!(" https://x "));
        v.insert("secret".into(), json!("s3cr3t"));
        v.insert("port".into(), json!("8080"));
        let (c, e) = build(&fs, &v, false, &Value::Null, false);
        assert!(e.is_empty(), "{e:?}");
        assert_eq!(c["endpoint"], "https://x");
        assert_eq!(c["port"], 8080);
        assert_eq!(c["secret"], "s3cr3t");
    }

    #[test]
    fn edit_keeps_secret_and_requires_reenter_on_endpoint_change() {
        let fs = fields();
        let orig = json!({"login_mode": "qrcode", "endpoint": "https://a", "secret": {"set": true}, "port": 1, "tls": false});
        let mut v = initial_values(&fs, &orig);
        assert_eq!(v["secret"], "");
        let (c, e) = build(&fs, &v, true, &orig, true);
        assert!(e.is_empty());
        assert_eq!(c, json!({}));
        v.insert("endpoint".into(), json!("https://b"));
        let (_, e) = build(&fs, &v, true, &orig, true);
        assert_eq!(e.get("secret"), Some(&FieldError::Reenter));
    }

    #[test]
    fn auth_modes() {
        let d = json!({"auth": {"modes": ["qrcode", "web_login"], "webview_modes": ["web_login"], "mode_field": "login_mode"}, "fields": fields()});
        let mut v = initial_values(&fields(), &Value::Null);
        assert!(needs_interactive_auth(&d, &v));
        assert!(!is_webview_mode(&d, &v));
        v.insert("login_mode".into(), json!("web_login"));
        assert!(is_webview_mode(&d, &v));
        v.insert("login_mode".into(), json!("cookie"));
        assert!(!needs_interactive_auth(&d, &v));
        let p = auth_prefill(&fields(), &v);
        assert_eq!(p["login_mode"], "cookie");
        assert!(p.get("cookie").is_none());
    }

    #[test]
    fn names_and_poll() {
        assert!(valid_storage_name("百度网盘"));
        assert!(valid_storage_name("s3-backup_1.x"));
        assert!(!valid_storage_name("a/b"));
        assert!(!valid_storage_name(".."));
        assert!(!valid_storage_name(""));
        assert_eq!(poll_delay(&json!(2_000_000_000i64)), 2.0);
        assert_eq!(poll_delay(&json!(1500)), 1.5);
        assert_eq!(poll_delay(&json!(0)), 2.0);
        assert_eq!(poll_delay(&json!(30)), 10.0);
    }
}
