import XCTest
@testable import LemuniDriveKit

/// 访问链接与我的分享（spec §8.5）：驱动链接能力、有效期档位与校验、请求体、导出响应头、分享列表的显示规则。
final class PublicLinkTests: XCTestCase {
    override func tearDown() { KitText.english = false }

    func testCapsFromDriverTable() {
        let drivers: [JSON] = [
            ["id": "cos", "links": ["public_link"]],
            ["id": "baidu", "links": ["share"]],
            ["id": "local"],
        ]
        XCTAssertTrue(LinkCap.declared(in: drivers))
        XCTAssertEqual(LinkCap.caps(driver: "cos", drivers: drivers), ["public_link"])
        XCTAssertEqual(LinkCap.caps(driver: "baidu", drivers: drivers), ["share"])
        XCTAssertEqual(LinkCap.caps(driver: "local", drivers: drivers), [])
        XCTAssertEqual(LinkCap.caps(driver: "nope", drivers: drivers), [])
        // 旧版内核：驱动表里一个 links 都没有
        let old: [JSON] = [["id": "baidu"], ["id": "local"]]
        XCTAssertFalse(LinkCap.declared(in: old))
        XCTAssertNil(LinkCap.caps(driver: "baidu", drivers: old))
    }

    func testPresetsFilteredByMax() {
        XCTAssertEqual(LinkExpiry.presets(max: 0).count, 9)
        XCTAssertEqual(LinkExpiry.presets(max: 604_800), [600, 1800, 3600, 7200, 43200, 86400, 604_800])
        XCTAssertEqual(LinkExpiry.presets(max: 3600), [600, 1800, 3600])
    }

    func testValidate() {
        XCTAssertNil(LinkExpiry.validate(3600, max: 0))
        XCTAssertNil(LinkExpiry.validate(604_800, max: 604_800))
        XCTAssertEqual(LinkExpiry.validate(604_801, max: 604_800), .tooLong(max: 604_800))
        XCTAssertEqual(LinkExpiry.validate(0, max: 0), .invalid)
        XCTAssertEqual(LinkExpiry.seconds("40", unit: .minutes), 2400)
        XCTAssertEqual(LinkExpiry.seconds(" 3 ", unit: .days), 259_200)
        XCTAssertNil(LinkExpiry.seconds("0", unit: .hours))
        XCTAssertNil(LinkExpiry.seconds("1.5", unit: .hours))
        XCTAssertNil(LinkExpiry.seconds("abc", unit: .hours))
    }

    func testLabelsAndSplit() {
        KitText.english = false
        XCTAssertEqual(LinkExpiry.label(600), "10 分钟")
        XCTAssertEqual(LinkExpiry.label(3600), "1 小时")
        XCTAssertEqual(LinkExpiry.label(604_800), "7 天")
        XCTAssertEqual(LinkExpiry.label(31_536_000), "1 年")
        KitText.english = true
        XCTAssertEqual(LinkExpiry.label(3600), "1 hour")
        XCTAssertEqual(LinkExpiry.label(43200), "12 hours")
        XCTAssertEqual(LinkExpiry.label(2_592_000), "30 days")
        XCTAssertTrue(LinkExpiry.split(2400) == (40, .minutes))
        XCTAssertTrue(LinkExpiry.split(7200) == (2, .hours))
        XCTAssertTrue(LinkExpiry.split(259_200) == (3, .days))
    }

    func testDefaultKind() {
        XCTAssertFalse(PublicLinkKind.defaultSigned(public: true, signable: true))
        XCTAssertTrue(PublicLinkKind.defaultSigned(public: false, signable: true))
        XCTAssertTrue(PublicLinkKind.defaultSigned(public: nil, signable: true))
        XCTAssertFalse(PublicLinkKind.defaultSigned(public: false, signable: false))
    }

    func testRequestBody() {
        let s = PublicLinkRequest(path: "/COS/a.png", domain: "cdn.example.com", signed: true, expiresSeconds: 2400, download: true).body
        XCTAssertEqual(s["path"].str, "/COS/a.png")
        XCTAssertEqual(s["domain"].str, "cdn.example.com")
        XCTAssertTrue(s["signed"].bool)
        XCTAssertEqual(s["expires_seconds"].int, 2400)
        XCTAssertTrue(s["download"].bool)
        let u = PublicLinkRequest(path: "/COS/a.png", signed: false, expiresSeconds: 3600, download: true).body
        XCTAssertEqual(u, ["path": "/COS/a.png", "signed": false])
    }

    func testExportHeaders() {
        let h = HTTPResponseHead(status: 200, headers: ["x-lemuni-count": "100000", "x-lemuni-truncated": "true"])
        XCTAssertEqual(LinkExportResult(head: h), LinkExportResult(count: 100_000, truncated: true))
        let n = HTTPResponseHead(status: 200, headers: ["x-lemuni-count": "12"])
        XCTAssertEqual(LinkExportResult(head: n), LinkExportResult(count: 12, truncated: false))
    }

    func testShareListing() {
        KitText.english = false
        let one: JSON = ["id": "1", "url": "https://pan.baidu.com/s/1abc", "password": "x7k2", "paths": ["/资料/课程.pdf"],
                         "expires": "0001-01-01T00:00:00Z", "created": "2026-12-01T08:00:00Z", "storage": "百度网盘"]
        XCTAssertEqual(ShareListing.name(one), "课程.pdf")
        XCTAssertNil(ShareListing.expires(one))
        XCTAssertNotNil(ShareListing.created(one))
        XCTAssertEqual(ShareListing.copyText(one), "链接：https://pan.baidu.com/s/1abc 提取码：x7k2")
        let many: JSON = ["id": "2", "url": "https://x/s/2", "paths": ["/a/照片/", "/a/b.txt", "/c"], "expires": "2027-01-01T00:00:00Z"]
        XCTAssertEqual(ShareListing.name(many), "照片 等 3 项")
        XCTAssertNotNil(ShareListing.expires(many))
        XCTAssertEqual(ShareListing.copyText(many), "https://x/s/2")
        XCTAssertEqual(ShareListing.errorLine(["storage": "夸克", "code": "auth_expired", "message": "登录已失效"]), "夸克：登录已失效")
        KitText.english = true
        XCTAssertEqual(ShareListing.name(many), "照片 and 2 more")
        XCTAssertEqual(ShareListing.copyText(one), "Link: https://pan.baidu.com/s/1abc Passcode: x7k2")
        XCTAssertEqual(ShareListing.errorLine(["storage": "Quark", "code": "unavailable", "message": ""]), "Quark: unavailable")
    }
}
