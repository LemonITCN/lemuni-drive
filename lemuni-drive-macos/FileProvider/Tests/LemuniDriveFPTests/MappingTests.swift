import FileProvider
import UniformTypeIdentifiers
import XCTest
@testable import LemuniDriveFPExtension
@testable import LemuniDriveFPKit

// 纯映射逻辑：时间、模型解码、标识、锚点 / 分页、变更、能力、冲突命名、错误分类、查询串。

final class MappingTests: XCTestCase {
    func testRFC3339() throws {
        let d = try XCTUnwrap(RFC3339.parse("2026-12-04T10:00:00Z"))
        XCTAssertEqual(d.timeIntervalSince1970, 1_796_378_400)
        let n = try XCTUnwrap(RFC3339.parse("2026-12-04T10:00:00.123456789Z"))
        XCTAssertEqual(n.timeIntervalSince1970, 1_796_378_400.123456789, accuracy: 1e-6)
        let o = try XCTUnwrap(RFC3339.parse("2026-12-04T18:00:00+08:00"))
        XCTAssertEqual(o, d)
        XCTAssertNil(RFC3339.parse("2026-12-04 10:00"))
        XCTAssertNil(RFC3339.parse("2026-12-04T10:00:00Zjunk"))
        XCTAssertEqual(RFC3339.format(n), "2026-12-04T10:00:00.123Z")
        XCTAssertEqual(RFC3339.format(Date(timeIntervalSince1970: -0.5)), "1969-12-31T23:59:59.500Z")
    }

    func testDecodeItemAndResults() throws {
        let json = """
        {"id":"p3f0c","parent_id":"root","path":"/百度网盘/文档/a.txt","name":"a.txt","is_dir":false,"size":12345,
         "mod_time":"2026-12-04T10:00:00Z","content_version":"c1a2b","metadata_version":"m9f8e","hashes":{"md5":"x"},
         "mime":"text/plain","driver_id":"123"}
        """
        let it = try JSONDecoder().decode(FPItem.self, from: Data(json.utf8))
        XCTAssertEqual(it.id, "p3f0c")
        XCTAssertEqual(it.parentID, "root")
        XCTAssertEqual(it.size, 12345)
        XCTAssertEqual(it.modTime, RFC3339.parse("2026-12-04T10:00:00Z"))
        XCTAssertEqual(it.driverID, "123")
        // 编码再解码不变
        XCTAssertEqual(try JSONDecoder().decode(FPItem.self, from: JSONEncoder().encode(it)), it)

        let list = try JSONDecoder().decode(FPListResult.self, from: Data(#"{"items":[],"next_cursor":"","anchor":"v1.a.1"}"#.utf8))
        XCTAssertNil(list.nextCursor)
        XCTAssertEqual(list.anchor, "v1.a.1")

        let ch = try JSONDecoder().decode(FPChangesResult.self, from: Data("""
        {"changes":[{"type":"update","item":\(json)},{"type":"delete","id":"p9","path":"/x"}],"anchor":"v1.a.7","more":true}
        """.utf8))
        XCTAssertEqual(ch.changes.count, 2)
        XCTAssertEqual(ch.changes[0].kind, .update)
        XCTAssertEqual(ch.changes[1].kind, .delete)
        XCTAssertTrue(ch.more)

        let conflict = HTTPResponse(status: 409, body: Data(#"{"error":{"code":"conflict","message":"云端已变化","detail":{"current":\#(json)}}}"#.utf8))
        let e = APIError.from(conflict)
        XCTAssertEqual(e.code, "conflict")
        XCTAssertEqual(e.conflict?.current?.id, "p3f0c")
        let deleted = APIError.from(HTTPResponse(status: 409, body: Data(#"{"error":{"code":"conflict","message":"x","detail":{"deleted":true}}}"#.utf8)))
        XCTAssertEqual(deleted.conflict?.deleted, true)
        XCTAssertNil(deleted.conflict?.current)
        let garbage = APIError.from(HTTPResponse(status: 502, body: Data("bad gateway".utf8)))
        XCTAssertEqual(garbage.code, "http_502")
    }

    func testIdentifiers() {
        // 与系统常量一致
        XCTAssertEqual(SystemID.rootContainer, NSFileProviderItemIdentifier.rootContainer.rawValue)
        XCTAssertEqual(SystemID.workingSet, NSFileProviderItemIdentifier.workingSet.rawValue)
        XCTAssertEqual(SystemID.trash, NSFileProviderItemIdentifier.trashContainer.rawValue)
        XCTAssertEqual(IdentifierMap.system(fromKernel: "root"), SystemID.rootContainer)
        XCTAssertEqual(IdentifierMap.system(fromKernel: "iabc"), "iabc")
        XCTAssertEqual(IdentifierMap.kernel(fromSystem: SystemID.rootContainer), "root")
        XCTAssertNil(IdentifierMap.kernel(fromSystem: SystemID.workingSet))
        XCTAssertNil(IdentifierMap.kernel(fromSystem: SystemID.trash))
        XCTAssertEqual(IdentifierMap.kernel(fromSystem: "p123"), "p123")
    }

    func testAnchorsAndPages() {
        XCTAssertEqual(SyncCodec.anchor(from: SyncCodec.anchorData("v1.abc.42")), "v1.abc.42")
        XCTAssertNil(SyncCodec.anchor(from: Data()))
        XCTAssertNil(SyncCodec.anchor(from: Data([0xff, 0xfe])))
        // 系统的初始页常量一律当作第一页
        XCTAssertNil(SyncCodec.cursor(from: NSFileProviderPage.initialPageSortedByName as Data))
        XCTAssertNil(SyncCodec.cursor(from: NSFileProviderPage.initialPageSortedByDate as Data))
        XCTAssertNil(SyncCodec.cursor(from: Data()))
        XCTAssertEqual(SyncCodec.cursor(from: SyncCodec.pageData(cursor: "o:500")), "o:500")
        XCTAssertEqual(SyncCodec.version(from: SyncCodec.versionData("c1")), "c1")
    }

    func testChangeBatch() {
        func item(_ id: String) -> FPItem { FPItem(id: id, parentID: "root", path: "/s/" + id, name: id, isDir: false, contentVersion: "c", metadataVersion: "m") }
        let r = FPChangesResult(changes: [
            FPChange(type: "update", item: item("p1")),
            FPChange(type: "delete", id: "p2", path: "/s/p2"),
            FPChange(type: "update", item: item("root")), // 根自身不报告
            FPChange(type: "update", item: item("p1")), // 重复：只留一次
            FPChange(type: "delete", id: "root"), // 根不能删
            FPChange(type: "rename", id: "p3"), // 不认识的类型忽略
            FPChange(type: "update", item: item("p4")),
        ], anchor: "v1.e.9", more: true)
        let b = ChangeBatch.from(r)
        XCTAssertEqual(b.updates.map(\.id), ["p1", "p4"])
        XCTAssertEqual(b.deletions, ["p2"])
        XCTAssertEqual(b.anchor, "v1.e.9")
        XCTAssertTrue(b.more)
    }

    func testCapabilities() {
        let file = ItemCapabilities.policy(isDir: false, readOnly: false)
        XCTAssertEqual(file, [.reading, .writing, .renaming, .reparenting, .deleting])
        let dir = ItemCapabilities.policy(isDir: true, readOnly: false)
        XCTAssertEqual(dir, [.reading, .contentEnumerating, .addingSubItems, .renaming, .reparenting, .deleting])
        XCTAssertEqual(ItemCapabilities.policy(isDir: true, readOnly: true), [.reading, .contentEnumerating])
        XCTAssertEqual(ItemCapabilities.policy(isDir: false, readOnly: true), [.reading])
        XCTAssertEqual(ItemCapabilities.policy(isDir: true, readOnly: false, isRoot: true), [.reading, .contentEnumerating, .addingSubItems])
        let ns = FileProviderItem.capabilities(dir)
        XCTAssertTrue(ns.contains(.allowsAddingSubItems))
        XCTAssertTrue(ns.contains(.allowsContentEnumerating))
        // 系统里 allowsWriting 与 allowsAddingSubItems 是同一位（文件可写 / 目录可新建子项）
        XCTAssertEqual(NSFileProviderItemCapabilities.allowsWriting, .allowsAddingSubItems)
        XCTAssertFalse(FileProviderItem.capabilities(.policy(isDir: true, readOnly: true)).contains(.allowsAddingSubItems))
    }

    func testConflictNames() {
        let tz = TimeZone(identifier: "Asia/Shanghai")!
        let d = RFC3339.parse("2026-12-04T02:00:00Z")!
        XCTAssertEqual(ConflictNamer.name(for: "报告.docx", device: "Ri 的 MacBook", date: d, chinese: true, timeZone: tz),
                       "报告（与 Ri 的 MacBook 冲突 2026-12-04 10.00）.docx")
        XCTAssertEqual(ConflictNamer.name(for: "a.tar.gz", device: "Mac", date: d, chinese: false, timeZone: tz),
                       "a.tar (conflict with Mac 2026-12-04 10.00).gz")
        XCTAssertEqual(ConflictNamer.name(for: ".bashrc", device: "Mac", date: d, chinese: false, timeZone: tz),
                       ".bashrc (conflict with Mac 2026-12-04 10.00)")
        XCTAssertEqual(ConflictNamer.name(for: "README", device: "A/B:C", date: d, chinese: false, timeZone: tz),
                       "README (conflict with A-B-C 2026-12-04 10.00)")

        let cur = FPItem(id: "p1", parentID: "root", path: "/s/a.txt", name: "a.txt", isDir: false, contentVersion: "c2", metadataVersion: "m")
        let plan = ConflictPlan.plan(for: ConflictDetail(current: cur), path: "/s/a.txt", device: "Mac", now: d, chinese: false)
        if case let .keepBoth(copy, current) = plan {
            XCTAssertTrue(copy.hasPrefix("/s/a (conflict with Mac "))
            XCTAssertTrue(copy.hasSuffix(").txt"))
            XCTAssertEqual(current, cur)
        } else {
            XCTFail("应当两份都保留：\(plan)")
        }
        XCTAssertEqual(ConflictPlan.plan(for: ConflictDetail(deleted: true), path: "/s/a.txt", device: "Mac", now: d, chinese: true),
                       .recreate(path: "/s/a.txt"))
        XCTAssertEqual(ConflictPlan.plan(for: nil, path: "/s/a.txt", device: "Mac", now: d, chinese: true), .fail)
    }

    func testErrorClassification() {
        XCTAssertEqual(ErrorClass.classify(TransportError.unreachable(path: "/x", errno: ENOENT)), .serverUnreachable)
        XCTAssertEqual(ErrorClass.classify(TransportError.timedOut), .serverUnreachable)
        XCTAssertEqual(ErrorClass.classify(APIError(status: 410, code: "sync_anchor_expired", message: "")), .syncAnchorExpired)
        XCTAssertEqual(ErrorClass.classify(APIError(status: 404, code: "not_found", message: "")), .noSuchItem)
        XCTAssertEqual(ErrorClass.classify(APIError(status: 404, code: DomainBackend.rootNotRegistered, message: "")), .serverUnreachable)
        XCTAssertEqual(ErrorClass.classify(APIError(status: 409, code: "already_exists", message: "")), .filenameCollision)
        XCTAssertEqual(ErrorClass.classify(APIError(status: 507, code: "quota_exceeded", message: "")), .insufficientQuota)
        XCTAssertEqual(ErrorClass.classify(APIError(status: 424, code: "auth_expired", message: "")), .notAuthenticated)
        XCTAssertEqual(ErrorClass.classify(APIError(status: 403, code: "permission_denied", message: "")), .noPermission)
        XCTAssertEqual(ErrorClass.classify(APIError(status: 503, code: "unavailable", message: "")), .serverUnreachable)
        XCTAssertEqual(ErrorClass.classify(APIError(status: 400, code: "bad_request", message: "参数错")), .other("参数错"))

        let ns = FPErrors.ns(APIError(status: 410, code: "sync_anchor_expired", message: ""))
        XCTAssertEqual(ns.domain, NSFileProviderErrorDomain)
        XCTAssertEqual(ns.code, NSFileProviderError.Code.syncAnchorExpired.rawValue)
        XCTAssertEqual(FPErrors.ns(TransportError.unreachable(path: "/x", errno: EPERM)).code, NSFileProviderError.Code.serverUnreachable.rawValue)
        XCTAssertEqual(FPErrors.ns(APIError(status: 400, code: "bad_request", message: "参数错")).localizedDescription, "参数错")
    }

    func testQueryAndPaths() {
        XCTAssertEqual(Query.make([("root", "/百度网盘/a b&c"), ("cursor", nil), ("limit", "5")]),
                       "?root=%2F%E7%99%BE%E5%BA%A6%E7%BD%91%E7%9B%98%2Fa%20b%26c&limit=5")
        XCTAssertEqual(Query.make([(String, String?)]()), "")
        XCTAssertEqual(UnifiedPath.join("/", "a"), "/a")
        XCTAssertEqual(UnifiedPath.join("/s/d", "a"), "/s/d/a")
        XCTAssertEqual(UnifiedPath.parent("/s/d/a"), "/s/d")
        XCTAssertEqual(UnifiedPath.parent("/s"), "/")
        XCTAssertEqual(UnifiedPath.base("/s/d/a.txt"), "a.txt")
        XCTAssertEqual(UnifiedPath.firstComponent("/百度网盘/x"), "百度网盘")
        XCTAssertFalse(UnifiedPath.isValidName("a/b"))
        XCTAssertFalse(UnifiedPath.isValidName(".."))
        XCTAssertTrue(UnifiedPath.isValidName("a.txt"))
    }

    func testFileProviderItemMapping() {
        let base = FPItem(id: "p/s/a.pdf", parentID: "root", path: "/s/a.pdf", name: "a.pdf", isDir: false, size: 42,
                          modTime: RFC3339.parse("2026-12-04T10:00:00Z"), contentVersion: "c42", metadataVersion: "m1")
        let it = FileProviderItem(base, readOnly: false, pinned: true)
        XCTAssertEqual(it.itemIdentifier.rawValue, "p/s/a.pdf")
        XCTAssertEqual(it.parentItemIdentifier, .rootContainer)
        XCTAssertEqual(it.filename, "a.pdf")
        XCTAssertEqual(it.contentType, .pdf)
        XCTAssertEqual(it.documentSize, 42)
        XCTAssertEqual(it.contentModificationDate, base.modTime)
        XCTAssertEqual(it.itemVersion.contentVersion, Data("c42".utf8))
        XCTAssertEqual(it.itemVersion.metadataVersion, Data("m1".utf8))
        XCTAssertEqual(it.contentPolicy, .downloadEagerlyAndKeepDownloaded)
        XCTAssertEqual(it.userInfo?["pinned"] as? Bool, true)
        XCTAssertTrue(it.capabilities.contains(.allowsWriting))

        let dir = FileProviderItem(FPItem(id: "p/s/d", parentID: "p/s", path: "/s/d", name: "d", isDir: true, contentVersion: "d", metadataVersion: "m"),
                                   readOnly: true, pinned: false)
        XCTAssertEqual(dir.contentType, .folder)
        XCTAssertNil(dir.documentSize)
        XCTAssertEqual(dir.parentItemIdentifier.rawValue, "p/s")
        XCTAssertEqual(dir.contentPolicy, .inherited)
        XCTAssertFalse(dir.capabilities.contains(.allowsAddingSubItems))

        let root = FileProviderItem(FPItem(id: "root", parentID: "root", path: "/s", name: "s", isDir: true, contentVersion: "root", metadataVersion: "root"),
                                    readOnly: false, pinned: false)
        XCTAssertEqual(root.itemIdentifier, .rootContainer)
        XCTAssertEqual(root.parentItemIdentifier, .rootContainer)
        XCTAssertFalse(root.capabilities.contains(.allowsDeleting))

        XCTAssertEqual(FileProviderItem.contentType(name: "noext", isDir: false, mime: "image/png"), .png)
        XCTAssertEqual(FileProviderItem.contentType(name: "noext", isDir: false, mime: nil), .data)
    }

    func testStoresAndReconcile() throws {
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent("fp-\(UUID().uuidString)")
        defer { try? FileManager.default.removeItem(at: dir) }
        let pins = PinStore(url: dir.appendingPathComponent("pins.json"))
        XCTAssertEqual(pins.setPinned(domain: "d", ids: ["a", "b"], pinned: true), ["a", "b"])
        XCTAssertEqual(pins.setPinned(domain: "d", ids: ["a"], pinned: true), [])
        XCTAssertTrue(pins.isPinned(domain: "d", id: "a"))
        XCTAssertFalse(pins.isPinned(domain: "other", id: "a"))
        // 换一个实例读同一个文件（扩展与主程序共享）
        let pins2 = PinStore(url: dir.appendingPathComponent("pins.json"))
        XCTAssertEqual(pins2.takeDirty(domain: "d"), ["a", "b"])
        XCTAssertEqual(pins2.takeDirty(domain: "d"), [])
        pins2.restoreDirty(domain: "d", ids: ["b"])
        XCTAssertEqual(pins.takeDirty(domain: "d"), ["b"])
        pins.forget(domain: "d", ids: ["a"])
        XCTAssertFalse(pins.isPinned(domain: "d", id: "a"))
        pins.removeDomain("d")
        XCTAssertFalse(pins.isPinned(domain: "d", id: "b"))

        let reg = DomainRegistry(url: dir.appendingPathComponent("domains.json"))
        reg.set(domainID: "ld-1", path: "/a")
        reg.set(domainID: "ld-2", path: "/b")
        reg.set(domainID: "ld-2", path: nil)
        XCTAssertEqual(reg.all(), ["ld-1": "/a"])

        let plan = ReconcilePlan.make(systemDomains: ["ld-1", "ld-x", "ld-3"],
                                      kernelRoots: [FPRoot(domainID: "ld-3", path: "/c"), FPRoot(domainID: "ld-4", path: "/d")],
                                      registry: ["ld-1": "/a"])
        XCTAssertEqual(plan.reRegister.map(\.domainID), ["ld-1"])
        XCTAssertEqual(plan.reRegister.map(\.path), ["/a"])
        XCTAssertEqual(plan.orphanedDomains, ["ld-x"])
        XCTAssertEqual(plan.missingDomains.map(\.domainID), ["ld-4"])
        XCTAssertEqual(FPRoot(domainID: "x", path: "/").displayName, "LemuniDrive")
        XCTAssertEqual(FPRoot(domainID: "x", path: "/百度网盘/照片").displayName, "照片")
    }

    func testSocketCandidates() {
        // 顺序：LEMUNI_FP_SOCKET → 数据目录（LEMUNI_DATA_DIR 优先）→ 组容器（兼容 --extra-socket）
        let c = FPEnvironment.socketCandidates(environment: ["LEMUNI_FP_SOCKET": "/tmp/x.sock", "LEMUNI_DATA_DIR": "/data"], group: "group.t",
                                               home: "/Users/a")
        XCTAssertEqual(c, ["/tmp/x.sock", "/data/daemon.sock", "/Users/a/Library/Group Containers/group.t/daemon.sock"])
        // 扩展（没有环境变量）：家目录 + Info.plist 的 LemuniDriveDataDir，与 entitlements 里 sbpl 放行的路径一致
        let e = FPEnvironment.socketCandidates(environment: [:], group: "T.g", dataDir: "Library/Application Support/LemuniDriveFPTest", home: "/Users/a")
        XCTAssertEqual(e, ["/Users/a/Library/Application Support/LemuniDriveFPTest/daemon.sock", "/Users/a/Library/Group Containers/T.g/daemon.sock"])
        // 单元测试进程没有 LemuniDriveDataDir：用默认数据目录
        XCTAssertEqual(FPEnvironment.dataDirRelative, "Library/Application Support/LemuniDrive")
        // 都不存在时返回第一个候选
        XCTAssertEqual(FPEnvironment.resolveSocket(candidates: ["/nonexistent/a.sock", "/nonexistent/b.sock"]), "/nonexistent/a.sock")
    }
}
