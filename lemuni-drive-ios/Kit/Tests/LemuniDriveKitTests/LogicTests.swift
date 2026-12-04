import Foundation
import XCTest
@testable import LemuniDriveKit

final class LogicTests: XCTestCase {
    // MARK: 内嵌登录页（docs/drivers.md §3.2）

    let specJSON: JSON = [
        "url": "https://pan.baidu.com/login",
        "success_cookies": [["domain": "baidu.com", "name": "BDUSS"], ["domain": "pan.baidu.com", "name": "STOKEN"]],
        "success_js": "",
        "after_urls": ["https://pan.baidu.com/disk/home"],
        "cookie_domains": ["baidu.com"],
        "timeout_sec": 600,
    ]

    func testWebViewSpec() throws {
        let s = try XCTUnwrap(WebViewSpec(specJSON))
        XCTAssertTrue(s.isSecure)
        XCTAssertEqual(s.successCookies.count, 2)
        XCTAssertEqual(s.afterURLs, ["https://pan.baidu.com/disk/home"])
        XCTAssertNil(WebViewSpec(["user_agent": "x"]))
        XCTAssertFalse(WebViewSpec(["url": "http://example.com"])!.isSecure)
    }

    func testDomainMatch() {
        XCTAssertTrue(WebLogin.domainMatch(".baidu.com", "baidu.com"))
        XCTAssertTrue(WebLogin.domainMatch("pan.baidu.com", "baidu.com"))
        XCTAssertTrue(WebLogin.domainMatch("PAN.Baidu.com", ".baidu.com"))
        XCTAssertFalse(WebLogin.domainMatch("notbaidu.com", "baidu.com"))
        XCTAssertFalse(WebLogin.domainMatch("baidu.com.evil.cn", "baidu.com"))
        XCTAssertFalse(WebLogin.domainMatch("", "baidu.com"))
    }

    func testSuccessAndCollect() throws {
        let s = try XCTUnwrap(WebViewSpec(specJSON))
        var cookies = [
            WebCookie(name: "BDUSS", value: "abc", domain: ".baidu.com", expires: 1_900_000_000, httpOnly: true, secure: true),
            WebCookie(name: "STOKEN", value: "", domain: "pan.baidu.com"),
            WebCookie(name: "tracker", value: "x", domain: ".evil.com"),
            WebCookie(name: "bad;name", value: "x", domain: ".baidu.com"),
            WebCookie(name: "badvalue", value: "a b", domain: ".baidu.com"),
        ]
        XCTAssertFalse(WebLogin.cookiesSatisfied(s, cookies))
        cookies[1].value = "tok"
        XCTAssertTrue(WebLogin.cookiesSatisfied(s, cookies))
        let picked = WebLogin.collect(s, cookies + [WebCookie(name: "BDUSS", value: "newer", domain: ".baidu.com")])
        XCTAssertEqual(picked.map(\.name), ["BDUSS", "STOKEN"])
        XCTAssertEqual(picked[0].value, "newer")
        let body = WebLogin.pollBody(session: "s1", cookies: [cookies[0]], result: nil, url: "https://pan.baidu.com/disk/home")
        XCTAssertEqual(body["session"].str, "s1")
        let c0 = body["inputs"]["webview_cookies"][0]
        XCTAssertEqual(c0["httpOnly"].bool, true)
        XCTAssertEqual(c0["expires"].int64, 1_900_000_000)
        XCTAssertEqual(c0["path"].str, "/")
        XCTAssertEqual(body["inputs"]["webview_result"].str, "")
        XCTAssertEqual(WebLogin.scriptSatisfied("  "), nil)
        XCTAssertEqual(WebLogin.scriptSatisfied("token-1"), "token-1")
        XCTAssertNil(WebLogin.scriptSatisfied(NSNull()))
        // 没有 cookie_domains 时不提交任何 Cookie
        XCTAssertTrue(WebLogin.collect(WebViewSpec(["url": "https://a.com"])!, cookies).isEmpty)
    }

    // MARK: 驱动表单（与 Web lib/driverForm.ts 同规则）

    let fields: [JSON] = [
        ["key": "login_mode", "type": "select", "options": [["value": "web_qrcode"], ["value": "paste_cookie"], ["value": "webview"]]],
        ["key": "cookie", "type": "password", "secret": true, "from_auth": true, "required": true,
         "show_if": ["login_mode": ["paste_cookie", "web_qrcode"]]],
        ["key": "root", "type": "text", "default": "/"],
        ["key": "chunk", "type": "number"],
    ]

    func testDriverForm() {
        var v = DriverForm.initialValues(fields)
        XCTAssertEqual(v["login_mode"]?.str, "web_qrcode")
        XCTAssertEqual(v["root"]?.str, "/")
        XCTAssertEqual(DriverForm.visibleFields(fields, v).map { $0["key"].str }, ["login_mode", "cookie", "root", "chunk"])
        v["login_mode"] = "webview"
        XCTAssertEqual(DriverForm.visibleFields(fields, v).map { $0["key"].str }, ["login_mode", "root", "chunk"])
        v["chunk"] = "abc"
        XCTAssertEqual(DriverForm.build(fields, v, edit: false).errors["chunk"], .number)
        v["chunk"] = "8"
        let (cfg, errs) = DriverForm.build(fields, v, edit: false)
        XCTAssertTrue(errs.isEmpty)
        XCTAssertEqual(cfg["chunk"].int, 8)
        let driver: JSON = ["fields": .array(fields), "auth": ["modes": ["web_qrcode", "webview"], "mode_field": "login_mode", "webview_modes": ["webview"]]]
        XCTAssertTrue(DriverForm.needsInteractiveAuth(driver, v))
        v["login_mode"] = "paste_cookie"
        XCTAssertFalse(DriverForm.needsInteractiveAuth(driver, v))
        XCTAssertTrue(DriverForm.validStorageName("百度网盘_1"))
        XCTAssertFalse(DriverForm.validStorageName("a/b"))
        XCTAssertEqual(DriverForm.pollDelay(2_000_000_000), 2)
    }

    // MARK: 杂项

    func testPaths() {
        XCTAssertEqual(Paths.join("/", "a"), "/a")
        XCTAssertEqual(Paths.join("/a", "b"), "/a/b")
        XCTAssertEqual(Paths.parent("/a/b"), "/a")
        XCTAssertEqual(Paths.parent("/a"), "/")
        XCTAssertEqual(Paths.base("/a/b.txt"), "b.txt")
        XCTAssertEqual(Paths.crumbs("/x/y").map(\.1), ["/", "/x", "/x/y"])
        XCTAssertEqual(Paths.uniqueName("a.txt", taken: ["a.txt", "a (1).txt"]), "a (2).txt")
        XCTAssertEqual(Paths.uniqueName("dir", taken: ["dir"]), "dir (1)")
        XCTAssertFalse(Paths.validName("a/b"))
        XCTAssertFalse(Paths.validName(" .. "))
        XCTAssertTrue(Paths.validName("报告.pdf"))
    }

    func testFileKind() {
        XCTAssertEqual(FileKind.of(name: "IMG_1.HEIC", isDir: false), .image)
        XCTAssertEqual(FileKind.of(name: "a", isDir: true), .folder)
        XCTAssertEqual(FileKind.of(name: "x.go", isDir: false), .code)
        XCTAssertEqual(FileKind.of(name: "noext", isDir: false, mime: "video/mp4"), .video)
        XCTAssertEqual(FileKind.of(name: "noext", isDir: false), .other)
    }

    func testTaskState() {
        let t: JSON = ["state": "running", "bytes_total": 100, "bytes_done": 25, "speed": 25]
        XCTAssertEqual(TaskState.fraction(t), 0.25)
        XCTAssertEqual(TaskState.eta(t), 3)
        XCTAssertTrue(TaskState.isActive(t))
        XCTAssertNil(TaskState.fraction(["state": "queued"]))
        XCTAssertEqual(TaskState.fraction(["state": "done"]), 1)
    }

    func testRemoteURL() {
        XCTAssertEqual(RemoteURL.check("https://drive.example.com"), .ok)
        XCTAssertEqual(RemoteURL.check("http://192.168.1.10:7800"), .needsConfirm)
        XCTAssertEqual(RemoteURL.check("http://127.0.0.1:7800"), .needsConfirm)
        XCTAssertEqual(RemoteURL.check("http://172.20.0.1"), .needsConfirm)
        XCTAssertEqual(RemoteURL.check("http://8.8.8.8"), .invalid)
        XCTAssertEqual(RemoteURL.check("http://example.com"), .invalid)
        XCTAssertEqual(RemoteURL.check("ftp://x"), .invalid)
        XCTAssertEqual(RemoteURL.check("not a url"), .invalid)
    }

    func testMCPSnippetsRemote() {
        let s = MCPSnippets.make(exe: "", token: "lmd_x", url: "https://d.example.com/mcp")
        XCTAssertEqual(s.first?.client, "Claude Code")
        XCTAssertTrue(s.first!.text.contains("Authorization: Bearer lmd_x"))
    }

    func testJSONAndDates() {
        let j = JSON.parse(#"{"a":[1,"2",true],"t":"2026-12-04T10:00:00.123456789Z"}"#)
        XCTAssertEqual(j["a"][1].int, 2)
        XCTAssertNotNil(j["t"].date)
        XCTAssertNil(JSON.string("0001-01-01T00:00:00Z").date)
    }

    // MARK: 存储表单登录区（docs/desktop.md §6.1.1）

    func testStorageLogin() {
        let fields: [JSON] = [
            ["key": "login_mode", "type": "select", "help": "登录方式",
             "options": [["value": "web_qrcode"], ["value": "web_login"], ["value": "paste_cookie"], ["value": "openapi_device"]]],
            ["key": "cookie", "type": "password", "secret": true, "from_auth": true, "show_if": ["login_mode": ["web_qrcode", "web_login", "paste_cookie"]]],
            ["key": "username", "type": "text", "from_auth": true],
            ["key": "root", "type": "text", "default": "/", "help": "根目录"],
        ]
        let driver: JSON = ["fields": .array(fields), "account_field": "username",
                            "auth": ["modes": ["web_qrcode", "web_login", "paste_cookie", "openapi_device"], "mode_field": "login_mode", "webview_modes": ["web_login"]]]
        var v = DriverForm.initialValues(fields)
        // from_auth 字段与登录方式字段都不画成输入框
        XCTAssertEqual(StorageLogin.formFields(driver, v).map { $0["key"].str }, ["root"])
        // 本端没有内嵌浏览器时隐藏 webview 方式
        XCTAssertEqual(StorageLogin.modeOptions(driver, webview: true).count, 4)
        XCTAssertEqual(StorageLogin.modeOptions(driver, webview: false).map { $0["value"].str }, ["web_qrcode", "paste_cookie", "openapi_device"])
        // 按钮动作随方式变化
        XCTAssertEqual(StorageLogin.action(driver, mode: "web_qrcode"), .qrcode)
        XCTAssertEqual(StorageLogin.action(driver, mode: "web_login"), .webview)
        XCTAssertEqual(StorageLogin.action(driver, mode: "paste_cookie"), .pasteCookie)
        XCTAssertEqual(StorageLogin.action(driver, mode: "paste_token"), .pasteToken)
        XCTAssertEqual(StorageLogin.action(driver, mode: "openapi_device"), .deviceCode)
        XCTAssertEqual(StorageLogin.action(driver, mode: "device_code"), .deviceCode)
        XCTAssertEqual(StorageLogin.action(driver, mode: "open_qrcode"), .qrcode)
        XCTAssertEqual(StorageLogin.action(driver, mode: "auth_code"), .authorize)
        XCTAssertEqual(StorageLogin.action(["auth": ["modes": ["oauth_web"], "webview_modes": ["oauth_web"]]], mode: "oauth_web"), .webview)
        // 只有一种方式的驱动（无 mode_field）
        let single: JSON = ["fields": [], "auth": ["modes": ["auth_code"]]]
        XCTAssertNil(StorageLogin.modeField(single))
        XCTAssertEqual(StorageLogin.currentMode(single, [:]), "auth_code")
        XCTAssertEqual(StorageLogin.currentMode(driver, v), "web_qrcode")

        // 状态：添加时
        XCTAssertEqual(StorageLogin.state(driver, storage: nil, values: v, sessionAccount: nil), .signedOut)
        XCTAssertEqual(StorageLogin.state(driver, storage: nil, values: v, sessionAccount: "张三"), .signedIn("张三"))
        XCTAssertEqual(StorageLogin.state(driver, storage: nil, values: v, sessionAccount: ""), .signedIn(""))
        // 编辑时：账号取已保存配置里 account_field 的值
        let saved: JSON = ["status": "ok", "config": ["login_mode": "web_qrcode", "cookie": ["set": true], "username": "lemon"]]
        v = DriverForm.initialValues(fields, config: saved["config"])
        XCTAssertEqual(StorageLogin.state(driver, storage: saved, values: v, sessionAccount: nil), .signedIn("lemon"))
        XCTAssertNil(StorageLogin.pendingModeChange(driver, storage: saved, values: v))
        let expired: JSON = ["status": "auth_expired", "config": saved["config"]]
        XCTAssertEqual(StorageLogin.state(driver, storage: expired, values: v, sessionAccount: nil), .needsLogin)
        // 改了登录方式：未登录，登录前先保存新方式
        v["login_mode"] = "paste_cookie"
        XCTAssertEqual(StorageLogin.state(driver, storage: saved, values: v, sessionAccount: nil), .signedOut)
        XCTAssertEqual(StorageLogin.pendingModeChange(driver, storage: saved, values: v)?["login_mode"].str, "paste_cookie")
        // 没有声明 account_field、或值是密钥：账号为空，只显示「已登录」
        XCTAssertEqual(StorageLogin.savedAccount(["fields": []], config: saved["config"]), "")
        XCTAssertEqual(StorageLogin.savedAccount(["account_field": "cookie"], config: saved["config"]), "")
    }
}
