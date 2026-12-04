//! 内嵌官方登录页（docs/drivers.md §3.2，`Kind=webview`）的纯逻辑：主程序与登录页辅助程序共用。
//!
//! 登录页在独立的辅助程序里显示（`lemuni-drive-webview`：WebKitGTK 6.0；`lemuni-drive-webview41`：
//! WebKitGTK 4.1，GTK 3）：主程序把步骤里的 `webview` 描述经标准输入交给它，它判定登录成功后把
//! Cookie / 脚本结果以一行 JSON 写到标准输出，然后退出。凭据只经过这条管道与本机控制通道，不写日志、不落盘。
//! 程序绝不自动填写、点击或破解页面上的验证码，也不注入会改变页面的脚本（`success_js` 只读）。

use serde::{Deserialize, Serialize};
use serde_json::{json, Value};

/// 步骤里的 `webview`（vfs.WebViewSpec）。
#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct Spec {
    #[serde(default)]
    pub url: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub user_agent: String,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub success_cookies: Vec<CookieRule>,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub success_js: String,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub after_urls: Vec<String>,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub cookie_domains: Vec<String>,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub cookie_urls: Vec<String>,
    #[serde(default)]
    pub timeout_sec: i64,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize, PartialEq, Eq)]
pub struct CookieRule {
    #[serde(default)]
    pub domain: String,
    #[serde(default)]
    pub name: String,
}

/// 一条 Cookie（提交格式见 drivers.md §3.2）。
#[derive(Debug, Clone, Default, Serialize, Deserialize, PartialEq, Eq)]
pub struct Cookie {
    pub name: String,
    pub value: String,
    #[serde(default)]
    pub domain: String,
    #[serde(default)]
    pub path: String,
    /// Unix 秒，会话 Cookie 为 0。
    #[serde(default)]
    pub expires: i64,
    #[serde(default, rename = "httpOnly")]
    pub http_only: bool,
    #[serde(default)]
    pub secure: bool,
}

/// 辅助程序的输出（一行 JSON）。
#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct Outcome {
    pub ok: bool,
    /// 失败原因：canceled / timeout / load_failed / bad_spec / unavailable。
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub reason: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub message: String,
    #[serde(default)]
    pub cookies: Vec<Cookie>,
    #[serde(default)]
    pub result: String,
    #[serde(default)]
    pub url: String,
}

impl Spec {
    /// 只接受 https 的登录页（drivers.md §3.2）。
    pub fn validate(&self) -> Result<(), String> {
        if !self.url.starts_with("https://") {
            return Err("login page must be https".into());
        }
        if self.success_cookies.is_empty() && self.success_js.trim().is_empty() {
            return Err("no success condition".into());
        }
        for u in self.after_urls.iter().chain(self.cookie_urls.iter()) {
            if !u.starts_with("https://") {
                return Err("after_urls / cookie_urls must be https".into());
            }
        }
        Ok(())
    }

    /// 超时秒数：没给时 10 分钟，最长 1 小时。
    pub fn timeout(&self) -> u64 {
        if self.timeout_sec <= 0 {
            600
        } else {
            self.timeout_sec.min(3600) as u64
        }
    }
}

/// Cookie 的域名是否属于 want（含子域名；`baidu.com` 匹配 `.baidu.com`、`pan.baidu.com`）。
pub fn domain_match(cookie_domain: &str, want: &str) -> bool {
    let c = cookie_domain.trim().trim_start_matches('.').to_ascii_lowercase();
    let w = want.trim().trim_start_matches('.').to_ascii_lowercase();
    !w.is_empty() && (c == w || c.ends_with(&format!(".{w}")))
}

/// success_cookies 是否全部出现且值非空（为空时不用 Cookie 判定，返回 false）。
pub fn cookies_satisfy(spec: &Spec, cookies: &[Cookie]) -> bool {
    !spec.success_cookies.is_empty()
        && spec.success_cookies.iter().all(|r| cookies.iter().any(|c| c.name == r.name && !c.value.is_empty() && domain_match(&c.domain, &r.domain)))
}

/// 名字或值是否可以放进 Cookie 头（含分号、空白、控制字符的丢弃，驱动侧同样会丢）。
fn valid_cookie(c: &Cookie) -> bool {
    let bad = |s: &str| s.chars().any(|ch| ch == ';' || ch == ',' || ch.is_whitespace() || ch.is_control());
    !c.name.is_empty() && !bad(&c.name) && !bad(&c.value)
}

/// 只留 cookie_domains 里的 Cookie（含 HttpOnly），同名同域同路径的只留最后一条。
pub fn select_cookies(spec: &Spec, cookies: &[Cookie]) -> Vec<Cookie> {
    if spec.cookie_domains.is_empty() {
        return Vec::new();
    }
    let mut out: Vec<Cookie> = Vec::new();
    for c in cookies {
        if !valid_cookie(c) || !spec.cookie_domains.iter().any(|d| domain_match(&c.domain, d)) {
            continue;
        }
        out.retain(|x| !(x.name == c.name && x.domain.trim_start_matches('.') == c.domain.trim_start_matches('.') && x.path == c.path));
        out.push(c.clone());
    }
    // 上限与内核一致：最多 2000 条
    out.truncate(2000);
    out
}

/// 主机名（cookie_urls 方式读到的 Cookie 没有 domain，填该地址的主机名）。
pub fn host_of(url: &str) -> String {
    let rest = url.split_once("://").map(|(_, r)| r).unwrap_or(url);
    let host = rest.split(['/', '?', '#']).next().unwrap_or("");
    let host = host.rsplit_once('@').map(|(_, h)| h).unwrap_or(host);
    host.split(':').next().unwrap_or("").to_ascii_lowercase()
}

/// 解析 `name=value; name2=value2`（按地址读到的 Cookie 串）。
pub fn parse_cookie_header(s: &str, host: &str) -> Vec<Cookie> {
    s.split(';')
        .filter_map(|p| {
            let (n, v) = p.trim().split_once('=')?;
            Some(Cookie { name: n.trim().into(), value: v.trim().into(), domain: host.into(), path: "/".into(), ..Default::default() })
        })
        .filter(|c| !c.name.is_empty())
        .collect()
}

/// 成功后提交给 `POST …/login/poll` 的 inputs。
pub fn poll_inputs(o: &Outcome) -> Value {
    json!({
        "webview_cookies": o.cookies,
        "webview_result": o.result,
        "webview_url": o.url,
    })
}

/// 地址栏显示：只显示协议与主机，https 时带锁的状态由界面画。
pub fn display_origin(url: &str) -> (bool, String) {
    let secure = url.starts_with("https://");
    (secure, host_of(url))
}

#[cfg(test)]
mod tests {
    use super::*;

    fn ck(name: &str, value: &str, domain: &str) -> Cookie {
        Cookie { name: name.into(), value: value.into(), domain: domain.into(), path: "/".into(), ..Default::default() }
    }

    #[test]
    fn domains() {
        assert!(domain_match(".baidu.com", "baidu.com"));
        assert!(domain_match("pan.baidu.com", "baidu.com"));
        assert!(domain_match("BAIDU.com", ".baidu.com"));
        assert!(!domain_match("notbaidu.com", "baidu.com"));
        assert!(!domain_match("baidu.com.evil.cn", "baidu.com"));
        assert!(!domain_match("x.com", ""));
    }

    #[test]
    fn success_and_select() {
        let spec: Spec = serde_json::from_value(json!({
            "url": "https://passport.baidu.com/v2/?login",
            "success_cookies": [{"domain": "baidu.com", "name": "BDUSS"}],
            "after_urls": ["https://pan.baidu.com/"],
            "cookie_domains": ["baidu.com"],
            "timeout_sec": 900
        }))
        .unwrap();
        spec.validate().unwrap();
        assert_eq!(spec.timeout(), 900);
        let mut cs = vec![ck("BDUSS", "", ".baidu.com"), ck("other", "1", ".qq.com")];
        assert!(!cookies_satisfy(&spec, &cs));
        cs.push(ck("BDUSS", "abc", ".baidu.com"));
        cs.push(ck("STOKEN", "s", "pan.baidu.com"));
        cs.push(ck("bad", "a;b", ".baidu.com"));
        assert!(cookies_satisfy(&spec, &cs));
        let sel = select_cookies(&spec, &cs);
        assert_eq!(sel.iter().map(|c| c.name.as_str()).collect::<Vec<_>>(), vec!["BDUSS", "STOKEN"]);
        assert_eq!(sel[0].value, "abc");
        let o = Outcome { ok: true, cookies: sel, result: String::new(), url: "https://pan.baidu.com/disk/main".into(), ..Default::default() };
        let inputs = poll_inputs(&o);
        assert_eq!(inputs["webview_cookies"][0]["httpOnly"], false);
        assert_eq!(inputs["webview_url"], "https://pan.baidu.com/disk/main");
    }

    #[test]
    fn validate_rejects_http() {
        let s = Spec { url: "http://x.com".into(), success_js: "1".into(), ..Default::default() };
        assert!(s.validate().is_err());
        let s = Spec { url: "https://x.com".into(), ..Default::default() };
        assert!(s.validate().is_err());
        let s = Spec { url: "https://x.com".into(), success_js: "x".into(), cookie_urls: vec!["http://a".into()], ..Default::default() };
        assert!(s.validate().is_err());
    }

    #[test]
    fn hosts_and_headers() {
        assert_eq!(host_of("https://User@Pan.Baidu.com:443/disk?x=1"), "pan.baidu.com");
        let cs = parse_cookie_header("A=1; B = 2;  ; C=", "pan.baidu.com");
        assert_eq!(cs.len(), 3);
        assert_eq!(cs[1].name, "B");
        assert_eq!(cs[1].domain, "pan.baidu.com");
        assert_eq!(display_origin("https://www.aliyundrive.com/sign/in"), (true, "www.aliyundrive.com".into()));
    }
}
