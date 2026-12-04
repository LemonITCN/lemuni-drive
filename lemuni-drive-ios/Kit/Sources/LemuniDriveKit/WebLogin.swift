import Foundation

// 内嵌官方登录页（docs/drivers.md §3.2，Kind=webview）的纯逻辑：解析步骤、判定成功、筛选 Cookie、生成提交内容。
// 界面（WKWebView，WKWebsiteDataStore.nonPersistent()）只负责显示页面、读 Cookie、执行只读的 success_js。
// 程序绝不自动填写、点击或破解页面里的任何东西。

public struct WebViewSpec: Sendable, Equatable {
    public struct CookieRule: Sendable, Equatable {
        public var domain: String
        public var name: String
    }

    public var url: String
    public var userAgent: String
    public var successCookies: [CookieRule]
    public var successJS: String
    public var afterURLs: [String]
    public var cookieDomains: [String]
    public var cookieURLs: [String]
    public var timeoutSec: Int

    public init?(_ j: JSON) {
        guard j.isObject, let u = j["url"].string, !u.isEmpty else { return nil }
        url = u
        userAgent = j["user_agent"].str
        successCookies = j["success_cookies"].array.map { CookieRule(domain: $0["domain"].str, name: $0["name"].str) }.filter { !$0.name.isEmpty }
        successJS = j["success_js"].str
        afterURLs = j["after_urls"].stringArray
        cookieDomains = j["cookie_domains"].stringArray
        cookieURLs = j["cookie_urls"].stringArray
        timeoutSec = j["timeout_sec"].int
    }

    /// 登录页必须是 https（防止被引到明文页面输入密码）。
    public var isSecure: Bool { URL(string: url)?.scheme?.lowercased() == "https" }
}

/// 从内嵌浏览器取出的一条 Cookie（与内核 vfs.WebCookie 的 JSON 一致）。
public struct WebCookie: Sendable, Equatable {
    public var name: String
    public var value: String
    public var domain: String
    public var path: String
    /// Unix 秒；0 为会话 Cookie。
    public var expires: Int64
    public var httpOnly: Bool
    public var secure: Bool

    public init(name: String, value: String, domain: String, path: String = "/", expires: Int64 = 0, httpOnly: Bool = false, secure: Bool = false) {
        self.name = name
        self.value = value
        self.domain = domain
        self.path = path
        self.expires = expires
        self.httpOnly = httpOnly
        self.secure = secure
    }

    public var json: JSON {
        var o: JSON = ["name": JSON(name), "value": JSON(value), "domain": JSON(domain), "path": JSON(path.isEmpty ? "/" : path)]
        if expires > 0 { o["expires"] = JSON(expires) }
        if httpOnly { o["httpOnly"] = true }
        if secure { o["secure"] = true }
        return o
    }
}

public enum WebLogin {
    /// Cookie 的 domain 是否在 rule 之下（含子域名）：baidu.com 匹配 .baidu.com、pan.baidu.com，不匹配 notbaidu.com。
    public static func domainMatch(_ cookieDomain: String, _ rule: String) -> Bool {
        let c = normalize(cookieDomain)
        let r = normalize(rule)
        if c.isEmpty || r.isEmpty { return false }
        return c == r || c.hasSuffix("." + r)
    }

    static func normalize(_ d: String) -> String {
        var s = d.trimmingCharacters(in: .whitespaces).lowercased()
        while s.hasPrefix(".") { s.removeFirst() }
        return s
    }

    /// success_cookies 是否全部出现且值非空。规则为空时返回 false（不用 Cookie 判定）。
    public static func cookiesSatisfied(_ spec: WebViewSpec, _ cookies: [WebCookie]) -> Bool {
        guard !spec.successCookies.isEmpty else { return false }
        return spec.successCookies.allSatisfy { rule in
            cookies.contains { $0.name == rule.name && !$0.value.isEmpty && domainMatch($0.domain, rule.domain) }
        }
    }

    /// success_js 的返回值是否表示成功（非空字符串）。
    public static func scriptSatisfied(_ result: Any?) -> String? {
        guard let s = result as? String else { return nil }
        let t = s.trimmingCharacters(in: .whitespacesAndNewlines)
        return t.isEmpty || t == "null" || t == "undefined" ? nil : s
    }

    /// 只保留 cookie_domains 下的 Cookie（含 HttpOnly）；名字或值含非法字符的丢弃；同名同域同路径去重（后出现的覆盖）。
    public static func collect(_ spec: WebViewSpec, _ cookies: [WebCookie]) -> [WebCookie] {
        guard !spec.cookieDomains.isEmpty else { return [] }
        var out: [WebCookie] = []
        var index: [String: Int] = [:]
        for c in cookies where spec.cookieDomains.contains(where: { domainMatch(c.domain, $0) }) {
            guard validToken(c.name), validValue(c.value) else { continue }
            let key = c.name + "\u{0}" + normalize(c.domain) + "\u{0}" + c.path
            if let i = index[key] { out[i] = c } else {
                index[key] = out.count
                out.append(c)
            }
            if out.count >= 2000 { break }
        }
        return out
    }

    /// 与内核 vfs.validCookiePart 相同的规则：不含控制字符、空格、; , " \\；名字另外不能含 = 与空格、不能为空；最长 8192 字节。
    static func validToken(_ s: String) -> Bool { validPart(s, name: true) }
    static func validValue(_ s: String) -> Bool { validPart(s, name: false) }

    static func validPart(_ s: String, name: Bool) -> Bool {
        if s.isEmpty { return !name }
        let bytes = Array(s.utf8)
        if bytes.count > 8192 { return false }
        for c in bytes {
            if c < 0x21 || c == 0x7F || c == UInt8(ascii: ";") || c == UInt8(ascii: ",") || c == UInt8(ascii: "\"") || c == UInt8(ascii: "\\") { return false }
            if name && c == UInt8(ascii: "=") { return false }
        }
        return true
    }

    /// POST …/login/poll 的请求体。
    public static func pollBody(session: String, cookies: [WebCookie], result: String?, url: String?) -> JSON {
        ["session": JSON(session),
         "inputs": ["webview_cookies": .array(cookies.map(\.json)),
                    "webview_result": JSON(result ?? ""),
                    "webview_url": JSON(url ?? "")]]
    }

    /// 地址栏显示：主机名与是否 https。
    public static func displayHost(_ url: URL?) -> (host: String, secure: Bool) {
        guard let url else { return ("", false) }
        return (url.host ?? url.absoluteString, url.scheme?.lowercased() == "https")
    }
}
