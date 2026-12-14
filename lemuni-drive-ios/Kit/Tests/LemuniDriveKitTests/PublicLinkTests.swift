import Foundation
import XCTest
@testable import LemuniDriveKit

/// 访问链接与「我的分享」（docs/spec.md §8.5）：菜单入口判断、有效期、对话框状态机（假接口）、分享列表解析。
final class PublicLinkTests: XCTestCase {
    override func setUp() { KitText.english = false }

    // MARK: 驱动能力

    private let drivers: [JSON] = [
        ["id": "cos", "links": ["public_link"]],
        ["id": "baidu", "links": ["share"]],
        ["id": "webdav"],
        ["id": "lemuni", "links": ["share"]],
    ]
    private let roots: [JSON] = [
        ["name": "tencent", "kind": "storage", "driver": "cos"],
        ["name": "baidu", "kind": "storage", "driver": "baidu"],
        ["name": "nas", "kind": "storage", "driver": "webdav"],
        ["name": "office", "kind": "remote", "driver": "lemuni"],
    ]
    private let remote: [String: [JSON]] = ["office": [["name": "oss", "kind": "storage", "driver": "cos"], ["name": "pan", "driver": "baidu"]]]

    func testCapsByDriver() {
        let c = { (p: String) in LinkCapsResolver.caps(for: p, roots: self.roots, remoteStorages: self.remote, drivers: self.drivers) }
        XCTAssertEqual(c("/tencent/a/b.png"), LinkCaps(share: false, publicLink: true))
        XCTAssertEqual(c("/baidu/x"), LinkCaps(share: true, publicLink: false))
        XCTAssertEqual(c("/nas/x"), .none)
        // 远程服务器下的存储按远程那边的驱动 ID
        XCTAssertEqual(c("/office/oss/a.txt"), LinkCaps(share: false, publicLink: true))
        XCTAssertEqual(c("/office/pan/a.txt"), LinkCaps(share: true, publicLink: false))
        // 服务器那一层不是存储
        XCTAssertEqual(c("/office"), .none)
        // 远程存储列表还没读到：按旧行为
        XCTAssertEqual(LinkCapsResolver.caps(for: "/office/oss/a", roots: roots, remoteStorages: [:], drivers: drivers), .legacy)
        // 本机驱动表认不出的驱动：按旧行为
        XCTAssertEqual(LinkCapsResolver.caps(driver: "newdrive", drivers: drivers), .legacy)
    }

    func testLegacyDriverTable() {
        let old: [JSON] = [["id": "cos"], ["id": "baidu"]]
        XCTAssertFalse(LinkCapsResolver.tableHasLinks(old))
        XCTAssertEqual(LinkCapsResolver.caps(for: "/tencent/a", roots: roots, remoteStorages: remote, drivers: old), .legacy)
        XCTAssertEqual(LinkCapsResolver.caps(for: "/nas/a", roots: roots, remoteStorages: remote, drivers: old), .legacy)
        XCTAssertFalse(LinkCapsResolver.hasShareStorage(roots: roots, drivers: old))
    }

    func testHasShareStorage() {
        XCTAssertTrue(LinkCapsResolver.hasShareStorage(roots: roots, drivers: drivers))
        // 远程服务器不算（GET /shares 只遍历本机存储）；停用的不算
        let r: [JSON] = [["name": "office", "kind": "remote", "driver": "lemuni"], ["name": "b", "kind": "storage", "driver": "baidu", "status": "disabled"],
                         ["name": "t", "kind": "storage", "driver": "cos"]]
        XCTAssertFalse(LinkCapsResolver.hasShareStorage(roots: r, drivers: drivers))
    }

    // MARK: 有效期

    func testExpiryPresetsAndLimit() {
        XCTAssertEqual(ExpirySetting.presets(max: 0).count, 9)
        XCTAssertEqual(ExpirySetting.presets(max: 604_800), [600, 1800, 3600, 7200, 43200, 86400, 604_800])
        XCTAssertEqual(ExpirySetting.title(600), "10 分钟")
        XCTAssertEqual(ExpirySetting.title(31_536_000), "1 年")
        XCTAssertEqual(ExpirySetting.limitText(604_800), "最长 7 天")
        var e = ExpirySetting()
        XCTAssertEqual(e.seconds, 3600)
        e.preset = nil
        e.customValue = "40"
        e.customUnit = .minute
        XCTAssertEqual(e.seconds, 2400)
        e.customValue = "8"
        e.customUnit = .day
        XCTAssertEqual(e.error(max: 604_800), "最长 7 天")
        XCTAssertNil(e.error(max: 0))
        e.customValue = ""
        XCTAssertNotNil(e.error(max: 0))
        e.customValue = "0"
        XCTAssertNil(e.seconds)
        var p = ExpirySetting(preset: 31_536_000)
        p.clamp(max: 604_800)
        XCTAssertEqual(p.preset, 604_800)
    }

    func testExpiryMemory() {
        XCTAssertEqual(ExpiryMemory.decode(ExpiryMemory.encode(ExpirySetting(preset: 86400))), ExpirySetting(preset: 86400))
        let c = ExpirySetting(preset: nil, customValue: "3", customUnit: .hour)
        XCTAssertEqual(ExpiryMemory.decode(ExpiryMemory.encode(c)), c)
        XCTAssertEqual(ExpiryMemory.decode("preset:12345"), ExpirySetting())
        XCTAssertEqual(ExpiryMemory.decode("junk"), ExpirySetting())
        let suite = "lemuni.test.expiry." + UUID().uuidString
        let d = UserDefaults(suiteName: suite)!
        defer { d.removePersistentDomain(forName: suite) }
        let m = ExpiryMemory(defaults: d)
        XCTAssertEqual(m.load().preset, 3600)
        m.save(c)
        XCTAssertEqual(ExpiryMemory(defaults: d).load(), c)
    }

    // MARK: 接口数据

    func testInfoParsing() {
        let j = JSON.parse(#"{"public":null,"domains":[{"host":"a.cos.x","scheme":"https","kind":"default","signable":true,"default":true},{"host":"cdn.x","kind":"cdn","signable":false,"note":"只能公开","note_en":"Public only"}],"max_expires_seconds":0,"warnings":["没 CDN 权限"],"warnings_en":["No CDN"]}"#)
        let i = PublicLinkInfo(json: j)
        XCTAssertNil(i.isPublic)
        XCTAssertEqual(i.domains.count, 2)
        XCTAssertEqual(i.defaultDomain?.host, "a.cos.x")
        XCTAssertEqual(i.domains[1].title, "CDN 加速域名 · cdn.x")
        XCTAssertEqual(i.domains[1].localizedNote, "只能公开")
        XCTAssertEqual(i.localizedWarnings, ["没 CDN 权限"])
        KitText.english = true
        XCTAssertEqual(i.domains[1].localizedNote, "Public only")
        XCTAssertEqual(i.localizedWarnings, ["No CDN"])
        XCTAssertEqual(LinkDomain.kindTitle("custom_origin"), "Custom origin domain")
        KitText.english = false
        XCTAssertEqual(PublicLinkInfo(json: ["public": false, "domains": []]).isPublic, false)

        let r = PublicLinkResult(json: JSON.parse(#"{"url":"https://a/b","domain":"a","signed":false,"public":false}"#))
        XCTAssertTrue(r.unsignedPrivate)
        XCTAssertNil(r.expires)
    }

    func testRequestBody() {
        let signed = PublicLinkRequest(path: "/t/a", domain: "cdn.x", signed: true, expiresSeconds: 3600, download: true).body
        XCTAssertEqual(signed["expires_seconds"].int, 3600)
        XCTAssertTrue(signed["download"].bool)
        XCTAssertEqual(signed["domain"].str, "cdn.x")
        let unsigned = PublicLinkRequest(path: "/t/a", signed: false, expiresSeconds: 3600, download: true).body
        XCTAssertTrue(unsigned["expires_seconds"].isNull)
        XCTAssertTrue(unsigned["download"].isNull)
        XCTAssertTrue(unsigned["domain"].isNull)
    }

    func testExportFileName() {
        XCTAssertEqual(LinkExportNaming.fileName(disposition: "attachment; filename=\"x.txt\"; filename*=UTF-8''%E7%B4%A0%E6%9D%90-links.csv",
                                                 path: "/t/素材", format: .csv), "素材-links.csv")
        XCTAssertEqual(LinkExportNaming.fileName(disposition: "attachment; filename=\"a-links.txt\"", path: "/t/a", format: .txt), "a-links.txt")
        XCTAssertEqual(LinkExportNaming.fileName(disposition: nil, path: "/t/照片", format: .txt), "照片-links.txt")
        XCTAssertEqual(LinkExportNaming.fileName(disposition: "attachment; filename=\"../x\"", path: "/t/a", format: .txt), ".._x")
    }

    // MARK: 对话框

    final class FakeService: PublicLinkService, @unchecked Sendable {
        var info = PublicLinkInfo()
        var created: [PublicLinkRequest] = []
        var fail: Error?
        func info(path: String) async throws -> PublicLinkInfo {
            if let fail { throw fail }
            return info
        }
        func create(_ req: PublicLinkRequest) async throws -> PublicLinkResult {
            created.append(req)
            return PublicLinkResult(url: "https://\(req.domain)/x", domain: req.domain, signed: req.signed,
                                    expires: req.signed ? Date().addingTimeInterval(TimeInterval(req.expiresSeconds)) : nil, isPublic: false)
        }
        func export(_ req: PublicLinkRequest, format: LinkExportFormat, recursive: Bool, into dir: URL) async throws -> LinkExportResult {
            created.append(req)
            return LinkExportResult(file: dir.appendingPathComponent("a-links." + format.rawValue), count: 3, truncated: false)
        }
    }

    private var domains: [LinkDomain] {
        [LinkDomain(host: "a.cos", kind: "default", signable: true, isDefault: true), LinkDomain(host: "cdn.x", kind: "cdn", signable: false)]
    }

    @MainActor
    func testDialogDefaults() {
        let m = PublicLinkDialogModel(path: "/t/a.png", exporting: false, service: nil, memory: ExpiryMemory(defaults: nil))
        m.apply(PublicLinkInfo(isPublic: true, domains: domains))
        XCTAssertFalse(m.signed, "公共读默认不带签名")
        m.apply(PublicLinkInfo(isPublic: false, domains: domains))
        XCTAssertTrue(m.signed, "私有读默认带签名")
        m.apply(PublicLinkInfo(isPublic: nil, domains: domains))
        XCTAssertTrue(m.signed, "未知默认带签名")
        XCTAssertEqual(m.domainHost, "a.cos")
        XCTAssertEqual(m.expiry.seconds, 3600)
        // 切到不可签名的域名：只能不带签名
        m.selectDomain("cdn.x")
        XCTAssertFalse(m.signed)
        XCTAssertFalse(m.signableDomain)
        m.setSigned(true)
        XCTAssertFalse(m.signed)
        // 上限：超出的档位不出现，选中的档位收回
        let s = PublicLinkDialogModel(path: "/s3/a", exporting: false, service: nil, memory: ExpiryMemory(defaults: nil))
        s.expiry = ExpirySetting(preset: 31_536_000)
        s.apply(PublicLinkInfo(isPublic: false, domains: domains, maxExpiresSeconds: 604_800))
        XCTAssertEqual(s.expiry.preset, 604_800)
        XCTAssertEqual(s.presets.last, 604_800)
        s.expiry = ExpirySetting(preset: nil, customValue: "8", customUnit: .day)
        XCTAssertEqual(s.expiryError, "最长 7 天")
        XCTAssertFalse(s.canSubmit)
    }

    @MainActor
    func testGenerateRemembersExpiryAndResetsOnChange() async throws {
        let svc = FakeService()
        svc.info = PublicLinkInfo(isPublic: false, domains: domains)
        let mem = ExpiryMemory(defaults: nil)
        let m = PublicLinkDialogModel(path: "/t/a.png", exporting: false, service: svc, memory: mem)
        m.load()
        try await waitUntil { m.phase == .ready }
        m.selectPreset(86400)
        m.download = true
        m.generate()
        try await waitUntil { m.result != nil }
        XCTAssertEqual(svc.created.last, PublicLinkRequest(path: "/t/a.png", domain: "a.cos", signed: true, expiresSeconds: 86400, download: true))
        XCTAssertEqual(mem.load().preset, 86400, "记住上次选择")
        // 改了选项：地址作废
        m.setSigned(false)
        XCTAssertNil(m.result)
        m.generate()
        try await waitUntil { m.result != nil }
        XCTAssertEqual(svc.created.last?.signed, false)
        XCTAssertTrue(m.result!.unsignedPrivate)
        XCTAssertEqual(svc.created.last?.download, false)
    }

    @MainActor
    func testExportAndFailure() async throws {
        let svc = FakeService()
        svc.info = PublicLinkInfo(isPublic: true, domains: domains)
        let m = PublicLinkDialogModel(path: "/t/a", exporting: true, service: svc, memory: ExpiryMemory(defaults: nil))
        m.load()
        try await waitUntil { m.phase == .ready }
        m.format = .csv
        m.export()
        try await waitUntil { m.exportResult != nil }
        XCTAssertEqual(m.exportResult?.file.lastPathComponent, "a-links.csv")
        XCTAssertEqual(svc.created.last?.signed, false)

        let bad = FakeService()
        bad.fail = APIError(status: 400, code: "not_supported", message: "不支持")
        let f = PublicLinkDialogModel(path: "/t/a", exporting: false, service: bad, memory: ExpiryMemory(defaults: nil))
        f.load()
        try await waitUntil { if case .failed = f.phase { return true }; return false }
    }

    // MARK: 我的分享

    func testShareListParsing() {
        let j = JSON.parse(#"""
        {"items":[
          {"id":"1","url":"https://pan.baidu.com/s/1a","password":"7k2q","paths":["/工作/预算.xlsx"],"expires":"0001-01-01T00:00:00Z","created":"2026-12-10T08:00:00Z","storage":"百度"},
          {"id":"2","url":"https://www.alipan.com/s/x","paths":["/a/照片","/b","/c"],"expires":"2026-12-20T08:00:00Z","created":"2026-12-12T08:00:00Z","storage":"阿里"}
        ],"errors":[{"storage":"夸克","code":"auth_expired","message":"登录已过期"}]}
        """#)
        let (items, errors) = MySharesAPI.parse(j)
        XCTAssertEqual(items.map(\.shareID), ["2", "1"], "按创建时间从新到旧")
        let a = items[1]
        XCTAssertNil(a.expires, "零值时间当作永久")
        XCTAssertEqual(a.expiresText, "永久有效")
        XCTAssertEqual(a.name, "预算.xlsx")
        XCTAssertEqual(a.copyText, "链接：https://pan.baidu.com/s/1a 提取码：7k2q")
        XCTAssertEqual(items[0].name, "照片 等 3 项")
        XCTAssertEqual(items[0].copyText, "链接：https://www.alipan.com/s/x")
        XCTAssertEqual(errors, [ShareListError(storage: "夸克", code: "auth_expired", message: "登录已过期")])
        XCTAssertEqual(errors[0].text, "「夸克」：登录已过期")
        KitText.english = true
        XCTAssertEqual(a.copyText, "Link: https://pan.baidu.com/s/1a Code: 7k2q")
        XCTAssertEqual(items[0].name, "照片 and 2 more")
        KitText.english = false
    }

    final class FakeShares: MySharesService, @unchecked Sendable {
        var items: [ShareItem]
        var cancelled: [String] = []
        var failCancel = false
        init(items: [ShareItem]) { self.items = items }
        func list() async throws -> (items: [ShareItem], errors: [ShareListError]) { (items, [ShareListError(storage: "q", message: "x")]) }
        func cancel(_ item: ShareItem) async throws {
            if failCancel { throw APIError(status: 500, code: "internal", message: "网盘出错") }
            cancelled.append(item.shareID)
        }
    }

    @MainActor
    func testMySharesModel() async {
        let svc = FakeShares(items: [ShareItem(shareID: "1", url: "u1", paths: ["/a"], storage: "s"), ShareItem(shareID: "2", url: "u2", paths: ["/b"], storage: "s")])
        let m = MySharesModel(service: svc)
        await m.load()
        XCTAssertTrue(m.loaded)
        XCTAssertEqual(m.items.count, 2)
        XCTAssertEqual(m.errors.count, 1)
        let err = await m.cancel(m.items[0])
        XCTAssertNil(err)
        XCTAssertEqual(svc.cancelled, ["1"])
        XCTAssertEqual(m.items.map(\.shareID), ["2"])
        svc.failCancel = true
        let err2 = await m.cancel(m.items[0])
        XCTAssertNotNil(err2)
        XCTAssertEqual(m.items.count, 1)
    }

    @MainActor
    private func waitUntil(_ cond: @escaping () -> Bool, file: StaticString = #filePath, line: UInt = #line) async throws {
        for _ in 0..<200 {
            if cond() { return }
            try await Task.sleep(nanoseconds: 10_000_000)
        }
        XCTFail("等待超时", file: file, line: line)
    }
}
