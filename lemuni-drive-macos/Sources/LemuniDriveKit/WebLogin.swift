import Foundation

/// 内嵌官方登录页（AuthStep kind=webview，docs/drivers.md §3.2）的纯逻辑：解析步骤、判定成功、筛选 Cookie、生成 /login/poll 的 inputs。
/// 浏览器部分（WKWebView）在界面程序里；这里只依赖 Foundation，便于单元测试。
///
/// 凭据（Cookie 值）只在内存里交给守护进程，不写日志、不落盘。
public enum WebLogin {
    /// 本客户端声明的能力（请求头 X-Lemuni-Client-Caps，docs/drivers.md §3.1）：能内嵌官方登录页。
    public static let clientCapsHeader = "X-Lemuni-Client-Caps"
    public static let clientCaps = "webview"

    /// 「某域名下出现某 Cookie」的判定条件。
    public struct CookieRule: Sendable, Equatable {
        public var domain: String
        public var name: String
        public init(domain: String, name: String) { self.domain = domain; self.name = name }
    }

    /// 步骤里的 webview（vfs.WebViewSpec）。
    public struct Spec: Sendable, Equatable {
        public var url: URL?
        public var userAgent: String
        public var successCookies: [CookieRule]
        public var successJS: String
        public var afterURLs: [URL]
        public var cookieDomains: [String]
        public var timeoutSec: Int
        public var expiresAt: Date?

        /// 从 AuthStep JSON 解析（step["webview"] 与 step["expires_at"]）。只接受 http / https 地址。
        public init(step: JSON) {
            let w = step["webview"]
            url = Self.webURL(w["url"].str)
            userAgent = w["user_agent"].str.trimmingCharacters(in: .whitespacesAndNewlines)
            successCookies = w["success_cookies"].array.compactMap { r in
                let d = r["domain"].str, n = r["name"].str
                return d.isEmpty || n.isEmpty ? nil : CookieRule(domain: d, name: n)
            }
            successJS = w["success_js"].str.trimmingCharacters(in: .whitespacesAndNewlines)
            afterURLs = w["after_urls"].stringArray.compactMap(Self.webURL)
            cookieDomains = w["cookie_domains"].stringArray.filter { !$0.isEmpty }
            timeoutSec = max(0, w["timeout_sec"].int)
            expiresAt = step["expires_at"].date
        }

        static func webURL(_ s: String) -> URL? {
            guard let u = URL(string: s.trimmingCharacters(in: .whitespacesAndNewlines)), let sc = u.scheme?.lowercased(),
                  sc == "https" || sc == "http", u.host != nil else { return nil }
            return u
        }

        /// 步骤是否可用：有地址，且至少有一种成功判定方式。
        public var isValid: Bool { url != nil && (!successCookies.isEmpty || !successJS.isEmpty) }

        /// 登录页最晚什么时候关闭：timeout_sec 与 expires_at 取较早者；都没有时 15 分钟。
        public func deadline(from start: Date) -> Date {
            var d = start.addingTimeInterval(timeoutSec > 0 ? TimeInterval(timeoutSec) : 15 * 60)
            if let e = expiresAt, e < d { d = e }
            return d
        }
    }

    /// 从内嵌浏览器取出的一条 Cookie（与 vfs.WebCookie 同形）。
    public struct Cookie: Sendable, Equatable {
        public var name: String
        public var value: String
        public var domain: String
        public var path: String
        /// Unix 秒；nil 为会话 Cookie。
        public var expires: Int64?
        public var httpOnly: Bool
        public var secure: Bool

        public init(name: String, value: String, domain: String, path: String = "/", expires: Int64? = nil, httpOnly: Bool = false, secure: Bool = false) {
            self.name = name; self.value = value; self.domain = domain; self.path = path
            self.expires = expires; self.httpOnly = httpOnly; self.secure = secure
        }

        /// 从 Foundation 的 HTTPCookie 转换（WKHTTPCookieStore.getAllCookies 的结果，含 HttpOnly）。
        public init(_ c: HTTPCookie) {
            self.init(name: c.name, value: c.value, domain: c.domain, path: c.path.isEmpty ? "/" : c.path,
                      expires: c.expiresDate.map { Int64($0.timeIntervalSince1970) }, httpOnly: c.isHTTPOnly, secure: c.isSecure)
        }

        public var json: JSON {
            var o: [String: JSON] = ["name": JSON(name), "value": JSON(value), "domain": JSON(domain), "path": JSON(path),
                                     "httpOnly": JSON(httpOnly), "secure": JSON(secure)]
            if let e = expires, e > 0 { o["expires"] = JSON(e) }
            return .object(o)
        }
    }

    /// Cookie 的 domain（可能带前导点）是否属于 want 或其子域名（同内核 vfs.CookieDomainMatch）。
    public static func domainMatches(_ cookieDomain: String, _ want: String) -> Bool {
        func norm(_ s: String) -> String {
            var t = s.trimmingCharacters(in: .whitespaces).lowercased()
            while t.hasPrefix(".") { t.removeFirst() }
            return t
        }
        let d = norm(cookieDomain), w = norm(want)
        if d.isEmpty || w.isEmpty { return false }
        return d == w || d.hasSuffix("." + w)
    }

    /// success_cookies 是否全部出现且值非空。没有 Cookie 判定条件时为 false。
    public static func cookiesSatisfied(_ rules: [CookieRule], _ cookies: [Cookie]) -> Bool {
        if rules.isEmpty { return false }
        return rules.allSatisfy { r in
            cookies.contains { $0.name == r.name && !$0.value.isEmpty && domainMatches($0.domain, r.domain) }
        }
    }

    /// 只保留 cookie_domains 内的 Cookie（含 HttpOnly）；同名同域同路径的只留最后一条。cookie_domains 为空时不提交 Cookie。
    public static func collect(_ cookies: [Cookie], domains: [String]) -> [Cookie] {
        if domains.isEmpty { return [] }
        var out: [Cookie] = []
        var index: [String: Int] = [:]
        for c in cookies where !c.name.isEmpty && domains.contains(where: { domainMatches(c.domain, $0) }) {
            let key = c.name + "\u{0}" + c.domain.lowercased() + "\u{0}" + c.path
            if let i = index[key] { out[i] = c } else { index[key] = out.count; out.append(c) }
        }
        return out
    }

    /// success_js 的返回值：只认非空字符串（WKWebView 的 evaluateJavaScript 直接给 String，不需要再 JSON 解码）。
    public static func scriptResult(_ value: Any?) -> String? {
        guard let s = value as? String else { return nil }
        let t = s.trimmingCharacters(in: .whitespacesAndNewlines)
        return t.isEmpty ? nil : t
    }

    /// POST …/login/poll 的 inputs：webview_cookies 直接放数组（接口层转成 JSON 文本）。
    public static func pollInputs(cookies: [Cookie], result: String, url: String) -> JSON {
        ["webview_cookies": .array(cookies.map(\.json)), "webview_result": JSON(result), "webview_url": JSON(url)]
    }

    /// 地址栏显示的主机名。
    public static func displayHost(_ url: URL?) -> String {
        guard let u = url else { return "" }
        return u.host ?? u.absoluteString
    }

    /// /login/poll 出错时能否保留会话重新提交（网络或限流，docs/drivers.md §3.2「结果」）。
    public static func isRetryable(_ error: Error) -> Bool {
        if let e = error as? APIError { return ["unavailable", "rate_limited"].contains(e.code) || e.status == 502 || e.status == 503 || e.status == 504 }
        return error is ChannelError
    }
}
