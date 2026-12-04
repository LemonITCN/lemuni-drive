//! serde_json::Value 的取值简写：字段缺失或类型不对时给零值，界面代码不必层层判断。

use serde_json::Value;

static NULL: Value = Value::Null;

pub trait JsonExt {
    /// 子字段（不存在时为 null）。
    fn at(&self, key: &str) -> &Value;
    /// 字符串字段（数字、布尔也转成字符串；缺失为空串）。
    fn s(&self, key: &str) -> String;
    fn i(&self, key: &str) -> i64;
    fn f(&self, key: &str) -> f64;
    fn b(&self, key: &str) -> bool;
    fn arr(&self, key: &str) -> Vec<Value>;
    fn strs(&self, key: &str) -> Vec<String>;
    /// 列表接口的 items。
    fn items(&self) -> Vec<Value>;
    /// 自身作为字符串。
    fn text(&self) -> String;
    fn has(&self, key: &str) -> bool;
}

pub fn as_text(v: &Value) -> String {
    match v {
        Value::String(s) => s.clone(),
        Value::Number(n) => n.to_string(),
        Value::Bool(b) => b.to_string(),
        _ => String::new(),
    }
}

pub fn as_i64(v: &Value) -> i64 {
    match v {
        Value::Number(n) => n.as_i64().or_else(|| n.as_f64().map(|f| f as i64)).unwrap_or(0),
        Value::String(s) => s.trim().parse().unwrap_or(0),
        Value::Bool(b) => *b as i64,
        _ => 0,
    }
}

pub fn as_f64(v: &Value) -> f64 {
    match v {
        Value::Number(n) => n.as_f64().unwrap_or(0.0),
        Value::String(s) => s.trim().parse().unwrap_or(0.0),
        _ => 0.0,
    }
}

pub fn as_bool(v: &Value) -> bool {
    match v {
        Value::Bool(b) => *b,
        Value::Number(n) => n.as_f64().unwrap_or(0.0) != 0.0,
        Value::String(s) => s == "true" || s == "1",
        _ => false,
    }
}

impl JsonExt for Value {
    fn at(&self, key: &str) -> &Value {
        self.get(key).unwrap_or(&NULL)
    }
    fn s(&self, key: &str) -> String {
        as_text(self.at(key))
    }
    fn i(&self, key: &str) -> i64 {
        as_i64(self.at(key))
    }
    fn f(&self, key: &str) -> f64 {
        as_f64(self.at(key))
    }
    fn b(&self, key: &str) -> bool {
        as_bool(self.at(key))
    }
    fn arr(&self, key: &str) -> Vec<Value> {
        self.at(key).as_array().cloned().unwrap_or_default()
    }
    fn strs(&self, key: &str) -> Vec<String> {
        self.at(key).as_array().map(|a| a.iter().map(as_text).collect()).unwrap_or_default()
    }
    fn items(&self) -> Vec<Value> {
        self.arr("items")
    }
    fn text(&self) -> String {
        as_text(self)
    }
    fn has(&self, key: &str) -> bool {
        !self.at(key).is_null()
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    #[test]
    fn getters() {
        let v = json!({"a": "x", "n": 3, "f": 1.5, "b": true, "l": ["p", 2], "items": [{"k": 1}]});
        assert_eq!(v.s("a"), "x");
        assert_eq!(v.s("n"), "3");
        assert_eq!(v.i("n"), 3);
        assert_eq!(v.i("f"), 1);
        assert_eq!(v.f("f"), 1.5);
        assert!(v.b("b"));
        assert!(!v.b("missing"));
        assert_eq!(v.strs("l"), vec!["p", "2"]);
        assert_eq!(v.items().len(), 1);
        assert_eq!(v.at("x").at("y").s("z"), "");
    }
}
