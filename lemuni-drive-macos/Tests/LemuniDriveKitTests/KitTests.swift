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
}
