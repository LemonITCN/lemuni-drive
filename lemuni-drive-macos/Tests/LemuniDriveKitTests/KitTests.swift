import XCTest
@testable import LemuniDriveKit

/// 纯逻辑单元测试：chunked 解码、SSE 分帧、JSON、驱动表单规则、MCP 片段。
final class KitTests: XCTestCase {
    func testChunkedDecoderAcrossBoundaries() throws {
        let raw = Data("4\r\nWiki\r\n6\r\npedia \r\nE\r\nin \r\n\r\nchunks.\r\n0\r\n\r\n".utf8)
        // 逐字节喂入，模拟任意切分
        var dec = ChunkedDecoder()
        var out = Data()
        var done = false
        for b in raw {
            let (p, d) = try dec.feed(Data([b]))
            out.append(p)
            done = d
        }
        XCTAssertTrue(done)
        XCTAssertEqual(String(decoding: out, as: UTF8.self), "Wikipedia in \r\n\r\nchunks.")
    }

    func testChunkedDecoderRejectsGarbage() {
        var dec = ChunkedDecoder()
        XCTAssertThrowsError(try dec.feed(Data("zz\r\n".utf8)))
    }

    func testSSEParserSplitsUTF8AndFrames() {
        var p = SSEParser()
        let text = "retry: 3000\n: ok\n\nevent: task.progress\ndata: {\"name\":\"中文\"}\n\nevent: fs.changed\r\ndata: {\"path\":\"/a\"}\r\n\r\n"
        let bytes = Array(text.utf8)
        var events: [(String, String)] = []
        // 每 3 字节一块：中文的 UTF-8 会被拆开
        var i = 0
        while i < bytes.count {
            events += p.feed(Data(bytes[i..<min(i + 3, bytes.count)]))
            i += 3
        }
        XCTAssertEqual(events.count, 2)
        XCTAssertEqual(events[0].0, "task.progress")
        XCTAssertEqual(JSON.parse(events[0].1)["name"].str, "中文")
        XCTAssertEqual(events[1].0, "fs.changed")
    }

    func testJSONAccessAndDates() {
        let j = JSON.parse(#"{"a":1,"b":true,"c":"x","d":[1,2],"t":"2026-12-04T12:48:33.240532862+08:00","z":"0001-01-01T00:00:00Z"}"#)
        XCTAssertEqual(j["a"].int, 1)
        XCTAssertTrue(j["b"].bool)
        XCTAssertEqual(j["c"].str, "x")
        XCTAssertEqual(j["d"].array.count, 2)
        XCTAssertNotNil(j["t"].date)
        XCTAssertNil(j["z"].date)
        XCTAssertTrue(j["missing"]["deeper"].isNull)
        XCTAssertEqual(JSON.parse(j.text())["a"].int, 1)
    }

    func testQueryEncoding() {
        let c = LemuniClient(socketPath: "/tmp/x.sock")
        XCTAssertEqual(c.target("/fs/list", ["path": "/百度 网盘/a&b", "cursor": nil]), "/api/v1/fs/list?path=/%E7%99%BE%E5%BA%A6%20%E7%BD%91%E7%9B%98/a%26b")
        XCTAssertEqual(c.proxied(remote: 3).target("/storages"), "/api/v1/remotes/3/proxy/storages")
    }

    private let fields: [JSON] = JSON.parse(#"""
    [{"key":"login_mode","type":"select","required":true,"default":"web_qrcode","options":[{"value":"web_qrcode"},{"value":"openapi"}],"endpoint":true},
     {"key":"client_id","type":"text","show_if":{"login_mode":"openapi"},"required":true,"endpoint":true},
     {"key":"client_secret","type":"password","secret":true,"show_if":{"login_mode":"openapi"},"required":true},
     {"key":"refresh_token","type":"password","secret":true,"from_auth":true,"required":true},
     {"key":"port","type":"number"},
     {"key":"fast","type":"bool"}]
    """#).array

    func testDriverFormVisibilityAndCreate() {
        var v = DriverForm.initialValues(fields)
        XCTAssertEqual(v["login_mode"]?.str, "web_qrcode")
        XCTAssertEqual(DriverForm.visibleFields(fields, v).map { $0["key"].str }, ["login_mode", "refresh_token", "port", "fast"])
        let driver: JSON = ["auth": ["modes": ["web_qrcode"], "mode_field": "login_mode"], "fields": .array(fields)]
        XCTAssertTrue(DriverForm.needsInteractiveAuth(driver, v))
        // 扫码授权过后 from_auth 的密钥不要求手填
        let (cfg, errs) = DriverForm.build(fields, v, edit: false, authorized: true)
        XCTAssertTrue(errs.isEmpty, "\(errs)")
        XCTAssertEqual(cfg["login_mode"].str, "web_qrcode")
        XCTAssertEqual(cfg["fast"], .bool(false))
        v["login_mode"] = "openapi"
        v["port"] = "abc"
        let (_, e2) = DriverForm.build(fields, v, edit: false)
        XCTAssertEqual(e2["client_id"], .required)
        XCTAssertEqual(e2["client_secret"], .required)
        XCTAssertEqual(e2["port"], .number)
        XCTAssertFalse(DriverForm.needsInteractiveAuth(driver, v))
    }

    func testDriverFormEditSecretsAndEndpoint() {
        let original: JSON = ["login_mode": "openapi", "client_id": "a", "client_secret": ["set": true]]
        var v = DriverForm.initialValues(fields, config: original)
        XCTAssertEqual(v["client_secret"]?.str, "")
        // 只改非端点字段：密钥留空保持原值，不提交
        v["port"] = "22"
        var (cfg, errs) = DriverForm.build(fields, v, edit: true, original: original)
        XCTAssertTrue(errs.isEmpty)
        XCTAssertEqual(cfg["port"].int, 22)
        XCTAssertTrue(cfg["client_secret"].isNull)
        // 改了端点：已设置的密钥必须重新输入
        v["client_id"] = "b"
        (cfg, errs) = DriverForm.build(fields, v, edit: true, original: original)
        XCTAssertEqual(errs["client_secret"], .reenter)
    }

    func testStorageNameAndPollDelay() {
        XCTAssertTrue(DriverForm.validStorageName("百度网盘"))
        XCTAssertTrue(DriverForm.validStorageName("oss-prod_1.x"))
        XCTAssertFalse(DriverForm.validStorageName("a/b"))
        XCTAssertFalse(DriverForm.validStorageName(".."))
        XCTAssertFalse(DriverForm.validStorageName(""))
        XCTAssertEqual(DriverForm.pollDelay(.number(3_000_000_000)), 3)
        XCTAssertEqual(DriverForm.pollDelay(.number(1500)), 1.5)
        XCTAssertEqual(DriverForm.pollDelay(.number(2)), 2)
        XCTAssertEqual(DriverForm.pollDelay(.null), 2)
    }

    /// 片段与内核 internal/cliclient/snippets.go 的输出一致（取其测试里的几处关键写法）。
    func testMCPSnippets() {
        let s = MCPSnippets.make(exe: "/Applications/LemuniDrive.app/Contents/Helpers/lemuni-drive-core", token: "lmd_abc")
        XCTAssertEqual(s.map(\.client), ["Claude Code", "Cursor", "Codex", "Claude Desktop", "VS Code"])
        XCTAssertEqual(s[0].text, "claude mcp add lemuni-drive -e LEMUNI_MCP_TOKEN=lmd_abc -- /Applications/LemuniDrive.app/Contents/Helpers/lemuni-drive-core mcp")
        XCTAssertTrue(s[1].text.contains("\"command\": \"/Applications/LemuniDrive.app/Contents/Helpers/lemuni-drive-core\""))
        XCTAssertTrue(s[2].text.contains("env = { LEMUNI_MCP_TOKEN = \"lmd_abc\" }"))
        let r = MCPSnippets.make(exe: "", token: "lmd_x", url: "https://d.example.com/mcp")
        XCTAssertEqual(r[0].text, "claude mcp add --transport http lemuni-drive https://d.example.com/mcp --header 'Authorization: Bearer lmd_x'")
        XCTAssertEqual(MCPSnippets.shellQuote("it's"), "'it'\\''s'")
    }
}

final class FmtTests: XCTestCase {
    func testBytes() {
        XCTAssertEqual(Fmt.bytes(10), "10 B")
        XCTAssertEqual(Fmt.bytes(2_400_000), "2.40 MB")
        XCTAssertEqual(Fmt.bytes(734_003_200), "734 MB")
        XCTAssertEqual(Fmt.bytes(-1), "—")
    }

    // MARK: 内嵌官方登录页（docs/drivers.md §3.2）

    func testWebLoginSpecParse() {
        let step: JSON = ["kind": "webview", "expires_at": "2030-01-01T00:00:00Z", "webview": [
            "url": "https://passport.baidu.com/v2/?login", "user_agent": " ", "success_cookies": [["domain": "baidu.com", "name": "BDUSS"], ["domain": "", "name": "x"]],
            "success_js": " ", "after_urls": ["https://pan.baidu.com/", "javascript:alert(1)", "ftp://x/"], "cookie_domains": ["baidu.com", ""], "timeout_sec": 600]]
        let s = WebLogin.Spec(step: step)
        XCTAssertEqual(s.url?.host, "passport.baidu.com")
        XCTAssertEqual(s.userAgent, "")
        XCTAssertEqual(s.successCookies, [WebLogin.CookieRule(domain: "baidu.com", name: "BDUSS")])
        XCTAssertEqual(s.successJS, "")
        XCTAssertEqual(s.afterURLs.map(\.absoluteString), ["https://pan.baidu.com/"], "只接受 http / https 的 after_urls")
        XCTAssertEqual(s.cookieDomains, ["baidu.com"])
        XCTAssertTrue(s.isValid)
        let start = Date(timeIntervalSince1970: 1_800_000_000)
        XCTAssertEqual(s.deadline(from: start), start.addingTimeInterval(600))
        XCTAssertEqual(s.deadline(from: Date(timeIntervalSince1970: 1_893_455_900)), s.expiresAt, "expires_at 更早时以它为准")
        XCTAssertFalse(WebLogin.Spec(step: ["webview": ["url": "javascript:void(0)", "success_js": "1"]]).isValid)
        XCTAssertFalse(WebLogin.Spec(step: ["webview": ["url": "https://a.example/"]]).isValid, "没有任何成功判定方式")
    }

    func testWebLoginCookies() {
        XCTAssertTrue(WebLogin.domainMatches(".baidu.com", "baidu.com"))
        XCTAssertTrue(WebLogin.domainMatches("pan.baidu.com", ".baidu.com"))
        XCTAssertTrue(WebLogin.domainMatches("Baidu.COM", "baidu.com"))
        XCTAssertFalse(WebLogin.domainMatches("evilbaidu.com", "baidu.com"))
        XCTAssertFalse(WebLogin.domainMatches("", "baidu.com"))
        let rules = [WebLogin.CookieRule(domain: "baidu.com", name: "BDUSS"), WebLogin.CookieRule(domain: "baidu.com", name: "STOKEN")]
        var cs = [WebLogin.Cookie(name: "BDUSS", value: "v1", domain: ".baidu.com", expires: 1_900_000_000, httpOnly: true, secure: true),
                  WebLogin.Cookie(name: "STOKEN", value: "", domain: "pan.baidu.com"),
                  WebLogin.Cookie(name: "other", value: "x", domain: ".qq.com")]
        XCTAssertFalse(WebLogin.cookiesSatisfied(rules, cs), "值为空不算")
        cs[1].value = "s"
        XCTAssertTrue(WebLogin.cookiesSatisfied(rules, cs))
        XCTAssertFalse(WebLogin.cookiesSatisfied([], cs), "没有判定条件时不算成功")
        // 只提交 cookie_domains 内的（含 HttpOnly），同名同域同路径只留最后一条
        let dup = cs + [WebLogin.Cookie(name: "BDUSS", value: "v2", domain: ".BAIDU.com", expires: 1_900_000_000, httpOnly: true, secure: true)]
        let got = WebLogin.collect(dup, domains: ["baidu.com"])
        XCTAssertEqual(got.map(\.name), ["BDUSS", "STOKEN"])
        XCTAssertEqual(got[0].value, "v2")
        XCTAssertTrue(WebLogin.collect(cs, domains: []).isEmpty)
        let inputs = WebLogin.pollInputs(cookies: got, result: "", url: "https://pan.baidu.com/disk/main")
        let first = inputs["webview_cookies"][0]
        XCTAssertEqual(first["name"].str, "BDUSS")
        XCTAssertEqual(first["expires"].int64, 1_900_000_000)
        XCTAssertTrue(first["httpOnly"].bool)
        XCTAssertTrue(first["secure"].bool)
        XCTAssertEqual(first["path"].str, "/")
        XCTAssertTrue(inputs["webview_cookies"][1]["expires"].isNull, "会话 Cookie 省略 expires")
        XCTAssertEqual(inputs["webview_result"].string, "")
        XCTAssertEqual(inputs["webview_url"].str, "https://pan.baidu.com/disk/main")
        // HTTPCookie（WKHTTPCookieStore 的结果）转换保留 HttpOnly 与过期时间
        let hc = HTTPCookie(properties: [.name: "BDUSS", .value: "z", .domain: ".baidu.com", .path: "/", .secure: "TRUE",
                                         .expires: Date(timeIntervalSince1970: 1_900_000_000), HTTPCookiePropertyKey("HttpOnly"): "TRUE"])!
        let c = WebLogin.Cookie(hc)
        // 系统会把过远的过期时间截到 400 天内：只核对换算成了 Unix 秒
        XCTAssertEqual(c.expires, hc.expiresDate.map { Int64($0.timeIntervalSince1970) })
        XCTAssertGreaterThan(c.expires ?? 0, 1_700_000_000)
        XCTAssertTrue(c.secure)
        XCTAssertEqual(c.httpOnly, hc.isHTTPOnly)
        XCTAssertEqual(WebLogin.scriptResult("  ok "), "ok")
        XCTAssertNil(WebLogin.scriptResult(""))
        XCTAssertNil(WebLogin.scriptResult(1))
        XCTAssertNil(WebLogin.scriptResult(nil))
        XCTAssertTrue(WebLogin.isRetryable(APIError(status: 503, code: "unavailable", message: "")))
        XCTAssertTrue(WebLogin.isRetryable(APIError(status: 429, code: "rate_limited", message: "")))
        XCTAssertFalse(WebLogin.isRetryable(APIError(status: 400, code: "invalid_config", message: "")))
    }

    func testWebViewModeAndClientCaps() {
        let driver: JSON = ["auth": ["modes": ["web_qrcode", "web_login", "paste_cookie"], "mode_field": "login_mode", "webview_modes": ["web_login"]],
                            "fields": [["key": "login_mode", "type": "select", "options": [["value": "web_qrcode"], ["value": "web_login"], ["value": "paste_cookie"]]]]]
        XCTAssertFalse(DriverForm.isWebViewMode(driver, [:]), "默认第一项是扫码")
        XCTAssertTrue(DriverForm.isWebViewMode(driver, ["login_mode": "web_login"]))
        XCTAssertTrue(DriverForm.needsInteractiveAuth(driver, ["login_mode": "web_login"]))
        // 桌面客户端的登录方式下拉不隐藏 webview_modes：表单逻辑不过滤选项
        XCTAssertTrue(DriverForm.visibleFields(driver["fields"].array, [:]).first?["options"].array.contains { $0["value"].str == "web_login" } ?? false)
        // 每个请求都声明客户端能力（含经 /remotes/{id}/proxy 的远程服务器存储）
        let hs = LemuniClient.requestHeaders([("Accept", "text/plain")], userAgent: "UA")
        XCTAssertTrue(hs.contains { $0.0 == "X-Lemuni-Client-Caps" && $0.1 == "webview" })
        XCTAssertEqual(hs.filter { $0.0.lowercased() == "accept" }.count, 1)
        XCTAssertEqual(LemuniClient.requestHeaders([("X-Lemuni-Client-Caps", "webview,x")], userAgent: "UA").filter { $0.0 == "X-Lemuni-Client-Caps" }.count, 1)
    }

    func testLoginKindAccountAndFormFields() {
        let driver: JSON = ["account_field": "username",
                            "auth": ["modes": ["web_qrcode", "web_login", "paste_cookie", "paste_token", "openapi_device", "auth_code"],
                                     "mode_field": "login_mode", "webview_modes": ["web_login", "oauth_web"]],
                            "fields": [["key": "login_mode", "type": "select", "options": [["value": "web_qrcode"], ["value": "web_login"]]],
                                       ["key": "cookie", "type": "textarea", "secret": true, "from_auth": true, "help": "c"],
                                       ["key": "username", "type": "text", "from_auth": true],
                                       ["key": "root_path", "type": "path", "help": "根目录", "help_en": "Root"]]]
        let kind = { (m: String) in DriverForm.loginKind(driver, mode: m) }
        XCTAssertEqual(kind("web_qrcode"), .qrcode)
        XCTAssertEqual(kind("open_qrcode"), .qrcode)
        XCTAssertEqual(kind("web_login"), .webview)
        XCTAssertEqual(kind("oauth_web"), .webview, "webview_modes 优先于名字")
        XCTAssertEqual(kind("paste_cookie"), .cookie)
        XCTAssertEqual(kind("paste_token"), .token)
        XCTAssertEqual(kind("openapi_device"), .device)
        XCTAssertEqual(kind("device_code"), .device)
        XCTAssertEqual(kind("auth_code"), .authorize)
        XCTAssertEqual(DriverForm.currentMode(driver, [:]), "web_qrcode")
        XCTAssertEqual(DriverForm.currentMode(driver, ["login_mode": "paste_cookie"]), "paste_cookie")
        XCTAssertEqual(DriverForm.currentMode(["auth": ["modes": ["auth_code"]]], [:]), "auth_code", "没有 mode_field 时取唯一的方式")
        XCTAssertEqual(DriverForm.formFields(driver["fields"].array).map { $0["key"].str }, ["login_mode", "root_path"], "from_auth 字段不画输入框")
        XCTAssertEqual(DriverForm.savedAccount(driver, config: ["username": " alice "]), "alice")
        XCTAssertEqual(DriverForm.savedAccount(driver, config: ["username": ["set": true]]), "")
        XCTAssertEqual(DriverForm.savedAccount(["fields": []], config: ["username": "alice"]), "", "没有声明 account_field 时不显示账号")
        let root = driver["fields"].array[3]
        XCTAssertEqual(DriverForm.help(root, english: false), "根目录")
        XCTAssertEqual(DriverForm.help(root, english: true), "Root")
        XCTAssertEqual(DriverForm.help(driver["fields"].array[1], english: true), "c", "没有 help_en 时退回 help")
        XCTAssertEqual(DriverForm.help(driver["fields"].array[2], english: false), "", "没有说明时为空（不显示「i」）")
    }

    func testLoginKindFromModeActions() {
        // 内核给了 auth.mode_actions 时按它，不再按方式名推断（docs/design.md 本批契约）
        let driver: JSON = ["auth": ["modes": ["scan", "browser", "ck", "tk", "dev", "oauth", "keys"], "mode_field": "login_mode",
                                     "mode_actions": ["scan": "qrcode", "browser": "webview", "ck": "paste_cookie", "tk": "paste_token",
                                                      "dev": "device", "oauth": "authorize", "keys": "none"]],
                            "fields": [["key": "login_mode", "type": "select", "options": [["value": "scan"], ["value": "keys"]]]]]
        XCTAssertTrue(DriverForm.hasModeActions(driver))
        XCTAssertFalse(DriverForm.hasModeActions(["auth": ["modes": ["x"]]]))
        let kind = { (m: String) in DriverForm.loginKind(driver, mode: m) }
        XCTAssertEqual(kind("scan"), .qrcode)
        XCTAssertEqual(kind("browser"), .webview)
        XCTAssertEqual(kind("ck"), .cookie)
        XCTAssertEqual(kind("tk"), .token)
        XCTAssertEqual(kind("dev"), .device)
        XCTAssertEqual(kind("oauth"), .authorize)
        XCTAssertEqual(kind("keys"), .none)
        XCTAssertEqual(kind("qr_unknown"), .qrcode, "表里没有的方式退回按名字推断")
        XCTAssertTrue(DriverForm.needsInteractiveAuth(driver, ["login_mode": "scan"]))
        XCTAssertFalse(DriverForm.needsInteractiveAuth(driver, ["login_mode": "keys"]), "none 不需要交互登录")
    }

    func testExtensionSocketArgs() {
        // 默认不让守护进程另开 socket（扩展直接连数据目录里的 daemon.sock）；只有开发时用 LEMUNI_EXTRA_SOCKET 指定
        XCTAssertNil(DaemonPaths.extraSocketOverride(env: [:]))
        XCTAssertNil(DaemonPaths.extraSocketOverride(env: ["LEMUNI_EXTRA_SOCKET": ""]))
        XCTAssertEqual(DaemonPaths.extraSocketOverride(env: ["LEMUNI_EXTRA_SOCKET": "/tmp/x.sock"]), "/tmp/x.sock")
        XCTAssertEqual(DaemonControl.daemonArgs(dataDir: "/d", extraSockets: ["/g/daemon.sock", ""]),
                       ["daemon", "--detach", "--data", "/d", "--extra-socket", "/g/daemon.sock"])
        XCTAssertEqual(DaemonControl.daemonArgs(dataDir: "/d"), ["daemon", "--detach", "--data", "/d"])
        XCTAssertEqual(DaemonControl.serviceInstallArgs(extraSockets: ["/g/daemon.sock"]), ["service", "install", "--extra-socket", "/g/daemon.sock"])
    }
}
