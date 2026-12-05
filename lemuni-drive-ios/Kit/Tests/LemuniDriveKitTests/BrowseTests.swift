import XCTest
@testable import LemuniDriveKit

/// 浏览界面逻辑（docs/design.md §3–§8）。
final class BrowseTests: XCTestCase {
    override func setUp() {
        KitText.english = false
    }

    func testCardSizeClampAndColumns() {
        XCTAssertEqual(CardSize.clamp(10), 96)
        XCTAssertEqual(CardSize.clamp(1000), 240)
        XCTAssertEqual(CardSize.clamp(.nan), CardSize.default)
        XCTAssertEqual(CardSize.bigger(232), 240)
        XCTAssertEqual(CardSize.smaller(100), 96)
        XCTAssertEqual(CardSize.columns(width: 700, card: 150, spacing: 12), 4)
        XCTAssertEqual(CardSize.columns(width: 50, card: 150, spacing: 12), 1)
        XCTAssertEqual(CardSize.pinch(start: 150, scale: 2), 240)
        XCTAssertEqual(CardSize.pinch(start: 150, scale: 0.5), 96)
        XCTAssertEqual(CardSize.pinch(start: 150, scale: 0), 150)
    }

    func testViewPrefsPerDirectoryPersistAndEvict() {
        let b = MemoryBacking()
        let s = ViewPrefsStore(backing: b, capacity: 3)
        let fallback = ViewPrefs(mode: .list, cardSize: 120)
        XCTAssertEqual(s.prefs(for: "/a/x", fallback: fallback), fallback)
        s.set(ViewPrefs(mode: .cards, sort: .size, ascending: false, cardSize: 200), for: "/a/x/")
        XCTAssertEqual(s.prefs(for: "/a/x", fallback: fallback).sort, .size)
        // 重新打开仍在
        let s2 = ViewPrefsStore(backing: b, capacity: 3)
        XCTAssertEqual(s2.prefs(for: "/a/x", fallback: fallback).cardSize, 200)
        for d in ["/a/1", "/a/2", "/a/3"] { s2.set(ViewPrefs(), for: d) }
        XCTAssertEqual(s2.count, 3)
        XCTAssertFalse(s2.has("/a/x"), "最久没用的被丢掉")
    }

    func testLastLocations() {
        let b = MemoryBacking()
        let l = LastLocations(backing: b)
        XCTAssertEqual(l.last(storage: "baidu"), "/baidu")
        l.remember("/baidu/photos/2024")
        l.remember("/s3/bucket")
        XCTAssertEqual(LastLocations(backing: b).last(storage: "baidu"), "/baidu/photos/2024")
        l.forget(storage: "baidu")
        XCTAssertEqual(l.last(storage: "baidu"), "/baidu")
        XCTAssertEqual(l.last(storage: "s3"), "/s3/bucket")
    }

    func testAppearanceDecodeIsLenient() throws {
        let b = MemoryBacking()
        b.set(Data(#"{"accent":"coral","defaultCardSize":999,"unknown":1}"#.utf8), forKey: "appearance")
        let a = AppearancePrefs.load(b)
        XCTAssertEqual(a.accent, .coral)
        XCTAssertEqual(a.defaultCardSize, 240)
        XCTAssertEqual(a.theme, .system)
        XCTAssertTrue(a.showExtensions)
        var c = a
        c.density = .compact
        c.save(b)
        XCTAssertEqual(AppearancePrefs.load(b).density, .compact)
        XCTAssertEqual(AppearancePrefs.load(MemoryBacking()), AppearancePrefs())
    }

    /// 五种强调色在深浅色下都可读：选中文字对选中底色 ≥ 4.5，强调色对窗口底色 ≥ 3（图形与大字）。
    func testAccentPalettesReadable() {
        for c in AccentChoice.allCases {
            let p = AccentPalette.of(c)
            for dark in [false, true] {
                let ink = p.ink.value(dark: dark), soft = p.soft.value(dark: dark), acc = p.accent.value(dark: dark)
                XCTAssertGreaterThanOrEqual(Contrast.ratio(ink, soft), 4.5, "\(c) dark=\(dark) ink/soft")
                XCTAssertGreaterThanOrEqual(Contrast.ratio(acc, Tokens.surface.value(dark: dark)), 3, "\(c) dark=\(dark) accent/surface")
            }
        }
    }

    func testArrangeFoldersFirstHiddenAndSort() {
        let items: [JSON] = [
            ["name": "b.txt", "is_dir": false, "size": 10, "mod_time": "2024-01-02T00:00:00Z"],
            ["name": "a.pdf", "is_dir": false, "size": 30, "mod_time": "2024-01-01T00:00:00Z"],
            ["name": "Z", "is_dir": true],
            ["name": ".hidden", "is_dir": false, "size": 1],
            ["name": "file10", "is_dir": false, "size": 5],
            ["name": "file9", "is_dir": false, "size": 5],
        ]
        let byName = EntryListing.arrange(items, sort: .name, ascending: true, showHidden: false).map { $0["name"].str }
        XCTAssertEqual(byName, ["Z", "a.pdf", "b.txt", "file9", "file10"])
        let bySizeDesc = EntryListing.arrange(items, sort: .size, ascending: false, showHidden: true).map { $0["name"].str }
        XCTAssertEqual(bySizeDesc.first, "Z")
        XCTAssertEqual(bySizeDesc[1], "a.pdf")
        XCTAssertTrue(bySizeDesc.contains(".hidden"))
        let byDate = EntryListing.arrange(items, sort: .modified, ascending: false, showHidden: false).map { $0["name"].str }
        XCTAssertEqual(Array(byDate.prefix(3)), ["Z", "b.txt", "a.pdf"])
    }

    func testDisplayNameExtensions() {
        XCTAssertEqual(EntryListing.displayName(["name": "a.tar.gz"], showExtensions: false), "a.tar")
        XCTAssertEqual(EntryListing.displayName(["name": "a.pdf"], showExtensions: true), "a.pdf")
        XCTAssertEqual(EntryListing.displayName(["name": "dir.d", "is_dir": true], showExtensions: false), "dir.d")
        XCTAssertEqual(EntryListing.displayName(["name": ".env"], showExtensions: false), ".env")
    }

    func testFileBadges() {
        XCTAssertEqual(FileBadge.of(name: "x.pdf", isDir: false).tint, .red)
        XCTAssertEqual(FileBadge.of(name: "x.docx", isDir: false).tint, .blue)
        XCTAssertEqual(FileBadge.of(name: "x.xlsx", isDir: false).tint, .green)
        XCTAssertEqual(FileBadge.of(name: "x.csv", isDir: false).tint, .green)
        XCTAssertEqual(FileBadge.of(name: "x.zip", isDir: false).tint, .amber)
        XCTAssertEqual(FileBadge.of(name: "x.swift", isDir: false).tint, .purple)
        XCTAssertEqual(FileBadge.of(name: "x.pptx", isDir: false).label, "PPTX")
        XCTAssertEqual(FileBadge.of(name: "x.pptx", isDir: false).kindName, "演示文稿")
    }

    func testColumnLayout() {
        var l = ColumnLayout.files
        l.resize(.size, to: 10)
        XCTAssertEqual(l.width(.size), ListColumn.size.minWidth)
        l.resize(.size, to: 120)
        XCTAssertEqual(l.width(.size), 120)
        l.toggle(.path)
        XCTAssertEqual(l.visible, [.name, .modified, .size, .kind, .path])
        l.toggle(.kind)
        XCTAssertEqual(l.visible, [.name, .modified, .size, .path])
        l.toggle(.name)
        XCTAssertTrue(l.visible.contains(.name), "名称列不能关")
        XCTAssertEqual(l.nameWidth(available: 2000), 2000 - 150 - 120 - 240)
        XCTAssertEqual(l.nameWidth(available: 100), 200)
        l.resize(.name, to: 320)
        XCTAssertEqual(l.nameWidth(available: 100), 320)
    }

    func testDirectoryCache() {
        let c = DirectoryCache(capacity: 2)
        c.put("/a", items: [["name": "1"]], cursor: nil)
        c.put("/b", items: [], cursor: "x")
        _ = c.get("/a")
        c.put("/c", items: [], cursor: nil)
        XCTAssertNil(c.get("/b"), "最久没用的被丢掉")
        XCTAssertEqual(c.get("/a")?.items.count, 1)
        c.invalidate("/a")
        XCTAssertEqual(c.get("/a")?.fetched, .distantPast)
        XCTAssertEqual(c.get("/a")?.items.count, 1, "过期仍保留内容以便先显示")
        c.put("/s/x", items: [], cursor: nil)
        c.removeTree("/s")
        XCTAssertNil(c.get("/s/x"))
        XCTAssertEqual(LoadPhase.start(hasCache: true), .refreshing)
        XCTAssertEqual(LoadPhase.start(hasCache: false), .skeleton(slow: false))
    }

    func testHistory() {
        var h = NavHistory("/a")
        h.go("/a/b")
        h.go("/a/b/c")
        XCTAssertEqual(h.parent, "/a/b")
        XCTAssertEqual(h.goBack(), "/a/b")
        XCTAssertTrue(h.canForward)
        h.go("/a/d")
        XCTAssertFalse(h.canForward)
        XCTAssertEqual(h.goBack(), "/a/b")
        XCTAssertEqual(h.goBack(), "/a")
        XCTAssertNil(h.goBack())
        XCTAssertNil(h.parent, "存储根没有上一级")
        h.go("/a")
        XCTAssertEqual(h.back.count, 0, "同一位置不入历史")
    }

    func testPastePlan() {
        let copy = ClipboardItems(paths: ["/s/a.txt", "/s/dir", "/t/b.txt"], cut: false)
        let (ops, skipped) = PastePlan.make(copy, into: "/s")
        XCTAssertEqual(ops.map(\.dst), ["/s/a.txt", "/s/dir", "/s/b.txt"])
        XCTAssertEqual(ops.map(\.conflict), ["rename", "rename", "error"])
        XCTAssertTrue(skipped.isEmpty)
        let cut = ClipboardItems(paths: ["/s/a.txt", "/s/dir", "/t/b.txt"], cut: true)
        let r = PastePlan.make(cut, into: "/s/dir/sub")
        XCTAssertEqual(r.skipped, ["/s/dir"], "不能粘到自己里面")
        XCTAssertEqual(r.ops.map(\.move), [true, true])
        XCTAssertEqual(PastePlan.make(cut, into: "/s").skipped, ["/s/a.txt", "/s/dir"], "剪切到原目录什么也不做")
        XCTAssertEqual(ClipboardItems.decode(cut.encoded()), cut)
    }

    func testAccountStorages() {
        XCTAssertTrue(StorageKinds.isAccount("cos_account"))
        XCTAssertFalse(StorageKinds.isAccount("cos"))
        XCTAssertTrue(StorageKinds.isBucketList(dir: "/tc", driver: "cos_account"))
        XCTAssertFalse(StorageKinds.isBucketList(dir: "/tc/bucket", driver: "cos_account"))
        XCTAssertEqual(StorageKinds.subtitle(driver: "oss_account", driverName: "OSS", buckets: 3, used: 0, total: 0), "3 个存储桶")
        XCTAssertEqual(StorageKinds.subtitle(driver: "oss_account", driverName: "OSS", buckets: nil, used: 0, total: 0), "OSS")
        XCTAssertEqual(StorageKinds.subtitle(driver: "baidu", driverName: "百度网盘", buckets: nil, used: 0, total: 0), "百度网盘")
        XCTAssertNil(StorageKinds.usage(used: 1, total: 0))
        XCTAssertEqual(StorageKinds.usage(used: 5, total: 10), 0.5)
        KitText.english = true
        XCTAssertEqual(StorageKinds.subtitle(driver: "s3_account", driverName: "S3", buckets: 1, used: 0, total: 0), "1 bucket")
        KitText.english = false
        XCTAssertEqual(DriverBrand.abbreviation(driver: "x", name: "我的网盘"), "我的")
        XCTAssertEqual(DriverBrand.abbreviation(driver: "x", name: "nas"), "NA")
    }

    func testModeActions() {
        let driver: JSON = [
            "auth": ["modes": ["scan", "keys"], "mode_field": "how",
                     "mode_actions": ["scan": "qrcode", "keys": "none", "web": "webview"]],
            "fields": [["key": "how", "type": "select", "default": "scan"]],
        ]
        XCTAssertEqual(StorageLogin.action(driver, mode: "scan"), .qrcode)
        XCTAssertEqual(StorageLogin.action(driver, mode: "keys"), .none)
        XCTAssertEqual(StorageLogin.action(driver, mode: "web"), .webview)
        // 没有该键：按方式名推断
        XCTAssertEqual(StorageLogin.action(driver, mode: "paste_cookie"), .pasteCookie)
        XCTAssertTrue(DriverForm.needsInteractiveAuth(driver, ["how": "scan"]))
        XCTAssertFalse(DriverForm.needsInteractiveAuth(driver, ["how": "keys"]))
    }
}
