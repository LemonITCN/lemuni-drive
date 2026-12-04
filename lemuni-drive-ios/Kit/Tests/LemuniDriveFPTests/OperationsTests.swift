import FileProvider
import UniformTypeIdentifiers
import XCTest
@testable import LemuniDriveFPExtension
@testable import LemuniDriveFPKit

// 扩展业务逻辑：用 FakeKernel 驱动条目、枚举、增量、下载、新建 / 修改 / 删除与冲突处理。

/// 系统传来的条目模板 / 已有条目。
final class TemplateItem: NSObject, NSFileProviderItem {
    var itemIdentifier: NSFileProviderItemIdentifier
    var parentItemIdentifier: NSFileProviderItemIdentifier
    var filename: String
    var contentType: UTType
    var contentModificationDate: Date?

    init(id: String = "new", parent: NSFileProviderItemIdentifier = .rootContainer, name: String, type: UTType = .plainText, mod: Date? = nil) {
        itemIdentifier = NSFileProviderItemIdentifier(id)
        parentItemIdentifier = parent
        filename = name
        contentType = type
        contentModificationDate = mod
    }
}

final class EnumObserver: NSObject, NSFileProviderEnumerationObserver, NSFileProviderChangeObserver, @unchecked Sendable {
    var items: [NSFileProviderItem] = []
    var nextPage: NSFileProviderPage?
    var finished = false
    var error: Error?
    var updates: [NSFileProviderItem] = []
    var deletions: [NSFileProviderItemIdentifier] = []
    var anchor: NSFileProviderSyncAnchor?
    var moreComing = false
    let done = XCTestExpectation(description: "enumeration finished")

    func didEnumerate(_ updatedItems: [NSFileProviderItem]) { items += updatedItems }
    func finishEnumerating(upTo nextPage: NSFileProviderPage?) {
        self.nextPage = nextPage
        finished = true
        done.fulfill()
    }
    func finishEnumeratingWithError(_ error: Error) {
        self.error = error
        done.fulfill()
    }
    func didUpdate(_ updatedItems: [NSFileProviderItem]) { updates += updatedItems }
    func didDeleteItems(withIdentifiers deletedItemIdentifiers: [NSFileProviderItemIdentifier]) { deletions += deletedItemIdentifiers }
    func finishEnumeratingChanges(upTo anchor: NSFileProviderSyncAnchor, moreComing: Bool) {
        self.anchor = anchor
        self.moreComing = moreComing
        finished = true
        done.fulfill()
    }
}

final class OperationsTests: XCTestCase {
    var kernel: FakeKernel!
    var ops: ItemOperations!
    var tmp: URL!
    var now = RFC3339.parse("2026-12-04T02:00:00Z")!

    override func setUp() {
        kernel = FakeKernel()
        tmp = FileManager.default.temporaryDirectory.appendingPathComponent("fpops-\(UUID().uuidString)")
        try? FileManager.default.createDirectory(at: tmp, withIntermediateDirectories: true)
        let fixed = now
        let backend = DomainBackend(domainID: kernel.domainID, client: FPClient(transport: kernel, pageSize: 2),
                                    pins: PinStore(url: tmp.appendingPathComponent("pins.json")), deviceName: "Mac",
                                    chinese: false, now: { fixed })
        ops = ItemOperations(backend: backend)
    }

    override func tearDown() {
        try? FileManager.default.removeItem(at: tmp)
    }

    func file(_ s: String) -> URL {
        let u = tmp.appendingPathComponent(UUID().uuidString)
        try? Data(s.utf8).write(to: u)
        return u
    }

    func pid(_ path: String) -> NSFileProviderItemIdentifier { NSFileProviderItemIdentifier("p" + path) }

    // MARK: 条目与枚举

    func testItemLookupAndRoot() throws {
        kernel.put("/store/docs/a.txt", "hello")
        let root = try ops.item(for: .rootContainer)
        XCTAssertEqual(root.itemIdentifier, .rootContainer)
        XCTAssertEqual(root.filename, "docs")
        let a = try ops.item(for: pid("/store/docs/a.txt"))
        XCTAssertEqual(a.filename, "a.txt")
        XCTAssertEqual(a.parentItemIdentifier, .rootContainer)
        XCTAssertEqual(a.documentSize, 5)
        XCTAssertThrowsError(try ops.item(for: .workingSet))
        XCTAssertThrowsError(try ops.item(for: pid("/store/docs/missing"))) { e in
            XCTAssertEqual(FPErrors.ns(e).code, NSFileProviderError.Code.noSuchItem.rawValue)
        }
        // 只读存储：只能读
        kernel.readOnlyStorages = ["store"]
        let ops2 = ItemOperations(backend: DomainBackend(domainID: kernel.domainID, client: FPClient(transport: kernel), pins: ops.backend.pins))
        XCTAssertFalse(try ops2.item(for: pid("/store/docs/a.txt")).capabilities.contains(.allowsWriting))
    }

    func testDirectoryEnumerationPaging() throws {
        for n in ["a", "b", "c"] { kernel.put("/store/docs/\(n).txt", n) }
        let en = FileProviderEnumerator(kind: .directory(kernelID: "root"), ops: ops)
        let o1 = EnumObserver()
        en.enumerateItems(for: o1, startingAt: NSFileProviderPage(NSFileProviderPage.initialPageSortedByName as Data))
        wait(for: [o1.done], timeout: 5)
        XCTAssertNil(o1.error)
        XCTAssertEqual(o1.items.map(\.filename), ["a.txt", "b.txt"])
        let next = try XCTUnwrap(o1.nextPage)
        let o2 = EnumObserver()
        en.enumerateItems(for: o2, startingAt: next)
        wait(for: [o2.done], timeout: 5)
        XCTAssertEqual(o2.items.map(\.filename), ["c.txt"])
        XCTAssertNil(o2.nextPage)
        // 目录枚举器的锚点取第一页给出的
        let got = expectation(description: "anchor")
        en.currentSyncAnchor { a in
            XCTAssertEqual(a.map { SyncCodec.anchor(from: $0.rawValue) }, "v1.e.5")
            got.fulfill()
        }
        wait(for: [got], timeout: 5)
        XCTAssertTrue(kernel.requests.contains { $0.hasPrefix("GET /api/v1/fp/list?cursor=2") })

        // 工作集：列表为空
        let ws = FileProviderEnumerator(kind: .workingSet, ops: ops)
        let o3 = EnumObserver()
        ws.enumerateItems(for: o3, startingAt: NSFileProviderPage(NSFileProviderPage.initialPageSortedByName as Data))
        wait(for: [o3.done], timeout: 5)
        XCTAssertTrue(o3.items.isEmpty)
        XCTAssertTrue(o3.finished)
    }

    func testWorkingSetChanges() throws {
        kernel.put("/store/docs/a.txt", "a")
        kernel.put("/store/docs/pinned.txt", "p")
        let a = kernel.item("/store/docs/a.txt")!
        kernel.scriptedChanges = [FPChangesResult(changes: [FPChange(type: "update", item: a), FPChange(type: "delete", id: "p/store/docs/gone", path: "/store/docs/gone")],
                                                  anchor: "v1.e.12", more: true)]
        // 改了保留状态的条目随变更一起报告
        ops.backend.pins.setPinned(domain: kernel.domainID, ids: ["p/store/docs/pinned.txt"], pinned: true)
        let ws = FileProviderEnumerator(kind: .workingSet, ops: ops)
        let o = EnumObserver()
        ws.enumerateChanges(for: o, from: NSFileProviderSyncAnchor(SyncCodec.anchorData("v1.e.5")))
        wait(for: [o.done], timeout: 5)
        XCTAssertNil(o.error)
        XCTAssertEqual(o.updates.map(\.filename).sorted(), ["a.txt", "pinned.txt"])
        let pinned = o.updates.first { $0.filename == "pinned.txt" } as? FileProviderItem
        XCTAssertEqual(pinned?.contentPolicy, .downloadEagerlyAndKeepDownloaded)
        XCTAssertEqual(o.deletions.map(\.rawValue), ["p/store/docs/gone"])
        XCTAssertEqual(o.anchor.flatMap { SyncCodec.anchor(from: $0.rawValue) }, "v1.e.12")
        XCTAssertTrue(o.moreComing)
        XCTAssertEqual(ops.backend.pins.takeDirty(domain: kernel.domainID), [])

        // 当前锚点
        let got = expectation(description: "anchor")
        ws.currentSyncAnchor { a in
            XCTAssertEqual(a.map { SyncCodec.anchor(from: $0.rawValue) }, "v1.e.9")
            got.fulfill()
        }
        wait(for: [got], timeout: 5)

        // 锚点失效 → syncAnchorExpired
        kernel.anchorExpired = true
        let o2 = EnumObserver()
        ws.enumerateChanges(for: o2, from: NSFileProviderSyncAnchor(SyncCodec.anchorData("v1.old.1")))
        wait(for: [o2.done], timeout: 5)
        XCTAssertEqual((o2.error as NSError?)?.code, NSFileProviderError.Code.syncAnchorExpired.rawValue)
        // 锚点字节无法解码 → 同样失效
        let o3 = EnumObserver()
        ws.enumerateChanges(for: o3, from: NSFileProviderSyncAnchor(Data()))
        wait(for: [o3.done], timeout: 5)
        XCTAssertEqual((o3.error as NSError?)?.code, NSFileProviderError.Code.syncAnchorExpired.rawValue)

        // 守护进程不在 → serverUnreachable
        kernel.unreachable = true
        let ws2 = FileProviderEnumerator(kind: .workingSet, ops: ItemOperations(backend: DomainBackend(domainID: "ld-test", client: FPClient(transport: kernel), pins: ops.backend.pins)))
        let o4 = EnumObserver()
        ws2.enumerateChanges(for: o4, from: NSFileProviderSyncAnchor(SyncCodec.anchorData("v1.e.5")))
        wait(for: [o4.done], timeout: 5)
        XCTAssertEqual((o4.error as NSError?)?.code, NSFileProviderError.Code.serverUnreachable.rawValue)
    }

    // MARK: 下载

    func testFetchContents() throws {
        kernel.put("/store/docs/a.txt", "v1")
        let p = Progress(totalUnitCount: 100)
        let (url, item) = try ops.fetchContents(for: pid("/store/docs/a.txt"), into: tmp, progress: p)
        XCTAssertEqual(try String(contentsOf: url, encoding: .utf8), "v1")
        XCTAssertEqual(item.base.contentVersion, kernel.version(kernel.nodes["/store/docs/a.txt"]!))
        XCTAssertEqual(p.completedUnitCount, p.totalUnitCount)

        // 下载期间云端改了：重下，返回的内容与版本一致
        kernel.mutateDuringDownload = { [kernel] in kernel!.put("/store/docs/a.txt", "v2-longer", mod: Date(timeIntervalSince1970: 1_800_000_000)) }
        let (url2, item2) = try ops.fetchContents(for: pid("/store/docs/a.txt"), into: tmp, progress: Progress())
        XCTAssertEqual(try String(contentsOf: url2, encoding: .utf8), "v2-longer")
        XCTAssertEqual(item2.base.size, 9)
        XCTAssertEqual(kernel.requests.filter { $0.hasPrefix("GET /api/v1/fs/content") }.count, 3)
    }

    // MARK: 新建

    func testCreateFileFolderAndConflict() throws {
        let mod = RFC3339.parse("2026-12-01T00:00:00Z")!
        let out = try ops.create(template: TemplateItem(name: "new.txt", mod: mod), contents: file("local"), progress: Progress())
        XCTAssertEqual(out.item.filename, "new.txt")
        XCTAssertEqual(kernel.nodes["/store/docs/new.txt"]?.data, Data("local".utf8))
        XCTAssertEqual(kernel.nodes["/store/docs/new.txt"]?.mod, mod)
        XCTAssertTrue(kernel.requests.contains { $0.hasPrefix("PUT /api/v1/fp/content") && $0.contains("if_absent=1") })

        let dir = try ops.create(template: TemplateItem(name: "sub", type: .folder), contents: nil, progress: Progress())
        XCTAssertEqual(dir.item.contentType, .folder)
        XCTAssertEqual(kernel.nodes["/store/docs/sub"]?.isDir, true)
        // 同名目录：合并
        XCTAssertNoThrow(try ops.create(template: TemplateItem(name: "sub", type: .folder), contents: nil, progress: Progress()))

        // 子目录里新建空文件
        let empty = try ops.create(template: TemplateItem(parent: pid("/store/docs/sub"), name: "empty.txt"), contents: nil, progress: Progress())
        XCTAssertEqual(empty.item.base.path, "/store/docs/sub/empty.txt")
        XCTAssertEqual(kernel.nodes["/store/docs/sub/empty.txt"]?.data, Data())

        // 云端已有同名文件：本地另存为冲突副本，两份都在
        kernel.put("/store/docs/same.txt", "cloud")
        let c = try ops.create(template: TemplateItem(name: "same.txt"), contents: file("mine"), progress: Progress())
        XCTAssertTrue(c.needsSignal)
        XCTAssertEqual(kernel.nodes["/store/docs/same.txt"]?.data, Data("cloud".utf8))
        let copy = c.item.base.path
        XCTAssertTrue(copy.hasPrefix("/store/docs/same (conflict with Mac "), copy)
        XCTAssertEqual(kernel.nodes[copy]?.data, Data("mine".utf8))

        // 非法文件名
        XCTAssertThrowsError(try ops.create(template: TemplateItem(name: "a/b"), contents: file("x"), progress: Progress()))
    }

    // MARK: 修改

    func testModifyContentRenameMove() throws {
        kernel.put("/store/docs/a.txt", "v1")
        kernel.mkdirNode("/store/docs/sub")
        let a = try ops.item(for: pid("/store/docs/a.txt"))

        // 内容：带 if_version 条件写入
        let t = TemplateItem(id: a.itemIdentifier.rawValue, name: "a.txt")
        let out = try ops.modify(item: t, baseVersion: a.itemVersion, changedFields: [.contents], contents: file("v2"), progress: Progress())
        XCTAssertEqual(kernel.nodes["/store/docs/a.txt"]?.data, Data("v2".utf8))
        XCTAssertFalse(out.shouldFetchContent)
        XCTAssertTrue(kernel.requests.contains { $0.hasPrefix("PUT") && $0.contains("if_version=\(a.base.contentVersion)") })

        // 改名
        let t2 = TemplateItem(id: a.itemIdentifier.rawValue, name: "b.txt")
        let renamed = try ops.modify(item: t2, baseVersion: out.item.itemVersion, changedFields: [.filename], contents: nil, progress: Progress())
        XCTAssertEqual(renamed.item.base.path, "/store/docs/b.txt")
        XCTAssertNil(kernel.nodes["/store/docs/a.txt"])
        XCTAssertTrue(kernel.requests.contains("POST /api/v1/fs/rename"))

        // 移动到子目录（同时改名）
        let t3 = TemplateItem(id: renamed.item.itemIdentifier.rawValue, parent: pid("/store/docs/sub"), name: "c.txt")
        let moved = try ops.modify(item: t3, baseVersion: renamed.item.itemVersion, changedFields: [.parentItemIdentifier, .filename],
                                   contents: nil, progress: Progress())
        XCTAssertEqual(moved.item.base.path, "/store/docs/sub/c.txt")
        XCTAssertTrue(kernel.requests.contains("POST /api/v1/fs/move"))

        // 只改了本机属性：不发写请求
        let before = kernel.requests.count
        _ = try ops.modify(item: TemplateItem(id: moved.item.itemIdentifier.rawValue, parent: pid("/store/docs/sub"), name: "c.txt"),
                           baseVersion: moved.item.itemVersion, changedFields: [.lastUsedDate], contents: nil, progress: Progress())
        XCTAssertFalse(kernel.requests[before...].contains { $0.hasPrefix("PUT") || $0.hasPrefix("POST") })
    }

    func testModifyConflicts() throws {
        kernel.put("/store/docs/a.txt", "base")
        let a = try ops.item(for: pid("/store/docs/a.txt"))
        // 别处改了云端
        kernel.put("/store/docs/a.txt", "cloud-edit", mod: Date(timeIntervalSince1970: 1_800_000_000))
        let t = TemplateItem(id: a.itemIdentifier.rawValue, name: "a.txt")
        let out = try ops.modify(item: t, baseVersion: a.itemVersion, changedFields: [.contents], contents: file("local-edit"), progress: Progress())
        // 云端保持原名，返回云端条目并要求系统重新下载；本地修改在冲突副本里
        XCTAssertTrue(out.shouldFetchContent)
        XCTAssertTrue(out.needsSignal)
        XCTAssertEqual(out.item.base.path, "/store/docs/a.txt")
        XCTAssertEqual(kernel.nodes["/store/docs/a.txt"]?.data, Data("cloud-edit".utf8))
        let copies = kernel.nodes.filter { $0.key.hasPrefix("/store/docs/a (conflict with Mac ") }
        XCTAssertEqual(copies.count, 1)
        XCTAssertEqual(copies.first?.value.data, Data("local-edit".utf8))

        // 云端已删除：按原名重建
        kernel.nodes["/store/docs/a.txt"] = nil
        let out2 = try ops.modify(item: t, baseVersion: out.item.itemVersion, changedFields: [.contents], contents: file("again"), progress: Progress())
        XCTAssertEqual(out2.item.base.path, "/store/docs/a.txt")
        XCTAssertEqual(kernel.nodes["/store/docs/a.txt"]?.data, Data("again".utf8))

        // 云端已删除、只是改名：报告条目不存在
        kernel.nodes["/store/docs/a.txt"] = nil
        XCTAssertThrowsError(try ops.modify(item: TemplateItem(id: a.itemIdentifier.rawValue, name: "z.txt"), baseVersion: a.itemVersion,
                                            changedFields: [.filename], contents: nil, progress: Progress())) { e in
            XCTAssertEqual(FPErrors.ns(e).code, NSFileProviderError.Code.noSuchItem.rawValue)
        }
    }

    // MARK: 删除

    func testDelete() throws {
        kernel.put("/store/docs/a.txt", "x")
        kernel.mkdirNode("/store/docs/d")
        kernel.put("/store/docs/d/inner.txt", "y")
        ops.backend.pins.setPinned(domain: kernel.domainID, ids: ["p/store/docs/a.txt"], pinned: true)
        try ops.delete(identifier: pid("/store/docs/a.txt"), recursive: false)
        XCTAssertNil(kernel.nodes["/store/docs/a.txt"])
        XCTAssertFalse(ops.backend.pins.isPinned(domain: kernel.domainID, id: "p/store/docs/a.txt"))
        // 已经不在：成功
        XCTAssertNoThrow(try ops.delete(identifier: pid("/store/docs/a.txt"), recursive: false))
        // 非空目录且不递归：拒绝
        XCTAssertThrowsError(try ops.delete(identifier: pid("/store/docs/d"), recursive: false)) { e in
            XCTAssertEqual((e as NSError).code, NSFileProviderError.Code.directoryNotEmpty.rawValue)
        }
        try ops.delete(identifier: pid("/store/docs/d"), recursive: true)
        XCTAssertNil(kernel.nodes["/store/docs/d/inner.txt"])
        // 根不能删
        XCTAssertThrowsError(try ops.delete(identifier: .rootContainer, recursive: true))
    }

    // MARK: 扩展主类

    func testExtensionEntryPoints() throws {
        kernel.put("/store/docs/a.txt", "hello")
        let domain = NSFileProviderDomain(identifier: NSFileProviderDomainIdentifier(kernel.domainID), displayName: "docs")
        let ext = FileProviderExtension(domain: domain, backend: ops.backend)
        XCTAssertTrue(try ext.enumerator(for: .workingSet, request: NSFileProviderRequest()) is FileProviderEnumerator)
        let en = try ext.enumerator(for: .rootContainer, request: NSFileProviderRequest()) as? FileProviderEnumerator
        XCTAssertEqual(en?.kind, .directory(kernelID: "root"))
        XCTAssertThrowsError(try ext.enumerator(for: .trashContainer, request: NSFileProviderRequest()))

        let got = expectation(description: "item")
        _ = ext.item(for: pid("/store/docs/a.txt"), request: NSFileProviderRequest()) { item, error in
            XCTAssertNil(error)
            XCTAssertEqual(item?.filename, "a.txt")
            got.fulfill()
        }
        wait(for: [got], timeout: 5)

        let del = expectation(description: "delete")
        _ = ext.deleteItem(identifier: pid("/store/docs/a.txt"), baseVersion: NSFileProviderItemVersion(), options: [], request: NSFileProviderRequest()) { error in
            XCTAssertNil(error)
            del.fulfill()
        }
        wait(for: [del], timeout: 5)
        XCTAssertNil(kernel.nodes["/store/docs/a.txt"])
    }
}
