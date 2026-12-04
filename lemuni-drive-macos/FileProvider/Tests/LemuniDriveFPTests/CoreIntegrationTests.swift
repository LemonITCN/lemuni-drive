import FileProvider
import XCTest
@testable import LemuniDriveFPExtension
@testable import LemuniDriveFPKit

// 对真实内核的集成测试（可选）：设置 LEMUNI_FP_CORE=<lemuni-drive 可执行文件> 时运行，否则跳过。
// 用临时数据目录拉起守护进程（daemon --detach --data），加一个 local 存储，经真实的 Unix socket 走一遍
// 登记根、列目录、新建、条件写入冲突、下载、增量变更、删除。结束时停止守护进程并删除临时目录。
//
//   cd lemuni-drive-core && go build -o /tmp/lemuni-drive ./cmd/lemuni-drive
//   cd lemuni-drive-macos/FileProvider && LEMUNI_FP_CORE=/tmp/lemuni-drive swift test --filter CoreIntegrationTests

final class CoreIntegrationTests: XCTestCase {
    var core: String!
    var dataDir: URL!
    var client: FPClient!

    override func setUpWithError() throws {
        guard let c = ProcessInfo.processInfo.environment["LEMUNI_FP_CORE"], !c.isEmpty else {
            throw XCTSkip("未设置 LEMUNI_FP_CORE，跳过真实内核集成测试")
        }
        core = c
        // socket 路径不能超过 104 字节：用短路径
        dataDir = URL(fileURLWithPath: "/tmp/ldfpi-\(UInt32.random(in: 0...UInt32.max))")
        try FileManager.default.createDirectory(at: dataDir.appendingPathComponent("files/docs"), withIntermediateDirectories: true)
        try Data("hello".utf8).write(to: dataDir.appendingPathComponent("files/docs/a.txt"))
        // 同真实安装：扩展连数据目录里的 daemon.sock（沙盒经 entitlements 的 sbpl 例外放行，docs/desktop.md §9.2），
        // 守护进程不带 --extra-socket；组容器候选里的路径不存在，按候选顺序选中数据目录里的 socket
        try run([core, "daemon", "--detach", "--data", dataDir.path])
        let main = dataDir.appendingPathComponent("daemon.sock").path
        let socket = FPEnvironment.resolveSocket(candidates: FPEnvironment.socketCandidates(environment: ["LEMUNI_DATA_DIR": dataDir.path],
                                                                                          group: "T.nonexistent", home: dataDir.path))
        XCTAssertEqual(socket, main, "应选中数据目录里的 socket")
        var st = stat()
        XCTAssertEqual(stat(main, &st), 0)
        XCTAssertEqual(st.st_mode & 0o777, 0o600, "socket 应为 0600")
        client = FPClient(transport: UnixSocketTransport(socketPath: socket))
    }

    override func tearDownWithError() throws {
        if let core, let dataDir {
            _ = try? run([core, "stop", "--data", dataDir.path])
            try? FileManager.default.removeItem(at: dataDir)
        }
    }

    @discardableResult
    func run(_ args: [String]) throws -> String {
        let p = Process()
        p.executableURL = URL(fileURLWithPath: args[0])
        p.arguments = Array(args.dropFirst())
        var env = ProcessInfo.processInfo.environment
        env["LEMUNI_DATA_DIR"] = dataDir.path
        p.environment = env
        let pipe = Pipe()
        p.standardOutput = pipe
        p.standardError = pipe
        try p.run()
        p.waitUntilExit()
        let out = String(decoding: pipe.fileHandleForReading.readDataToEndOfFile(), as: UTF8.self)
        if p.terminationStatus != 0 { throw NSError(domain: "core", code: Int(p.terminationStatus), userInfo: [NSLocalizedDescriptionKey: out]) }
        return out
    }

    func testEndToEnd() throws {
        // 加 local 存储
        let body = try JSONSerialization.data(withJSONObject: ["name": "s", "driver": "local",
                                                               "config": ["root": dataDir.appendingPathComponent("files").path]])
        try client.call(HTTPRequest(method: "POST", target: "/api/v1/storages", headers: [("Content-Type", "application/json")], body: .data(body)))

        let root = try client.addRoot(path: "/s/docs")
        XCTAssertTrue(root.domainID.hasPrefix("ld-"))
        XCTAssertEqual(try client.roots().map(\.domainID), [root.domainID])

        let tmp = dataDir.appendingPathComponent("work")
        try FileManager.default.createDirectory(at: tmp, withIntermediateDirectories: true)
        let backend = DomainBackend(domainID: root.domainID, client: client, pins: PinStore(url: tmp.appendingPathComponent("pins.json")),
                                    deviceName: "Mac", chinese: true)
        let ops = ItemOperations(backend: backend)

        // 第一页带锚点
        let first = try client.list(root: "/s/docs", id: nil, cursor: nil)
        XCTAssertEqual(first.items.map(\.name), ["a.txt"])
        let anchor = try XCTUnwrap(first.anchor)
        let a = first.items[0]
        XCTAssertEqual(a.parentID, "root")

        // 条目映射与下载
        let item = try ops.item(for: NSFileProviderItemIdentifier(a.id))
        XCTAssertEqual(item.filename, "a.txt")
        XCTAssertEqual(item.parentItemIdentifier, .rootContainer)
        let (url, fetched) = try ops.fetchContents(for: item.itemIdentifier, into: tmp, progress: Progress())
        XCTAssertEqual(try String(contentsOf: url, encoding: .utf8), "hello")
        XCTAssertEqual(fetched.base.contentVersion, a.contentVersion)

        // 新建文件与目录
        let src = tmp.appendingPathComponent("src.txt")
        try Data("new content".utf8).write(to: src)
        let created = try ops.create(template: TemplateItem(name: "b.txt"), contents: src, progress: Progress())
        XCTAssertEqual(created.item.base.path, "/s/docs/b.txt")
        XCTAssertEqual(try String(contentsOf: dataDir.appendingPathComponent("files/docs/b.txt"), encoding: .utf8), "new content")
        let dir = try ops.create(template: TemplateItem(name: "sub", type: .folder), contents: nil, progress: Progress())
        XCTAssertTrue(dir.item.base.isDir)

        // 别处修改了 a.txt，本地也改了：两份都保留
        Thread.sleep(forTimeInterval: 0.05)
        try Data("changed elsewhere".utf8).write(to: dataDir.appendingPathComponent("files/docs/a.txt"))
        try Data("local edit".utf8).write(to: src)
        let out = try ops.modify(item: TemplateItem(id: a.id, name: "a.txt"), baseVersion: item.itemVersion, changedFields: [.contents],
                                 contents: src, progress: Progress())
        XCTAssertTrue(out.shouldFetchContent)
        XCTAssertEqual(try String(contentsOf: dataDir.appendingPathComponent("files/docs/a.txt"), encoding: .utf8), "changed elsewhere")
        let names = try FileManager.default.contentsOfDirectory(atPath: dataDir.appendingPathComponent("files/docs").path)
        let copy = try XCTUnwrap(names.first { $0.hasPrefix("a（与 Mac 冲突 ") && $0.hasSuffix("）.txt") }, "\(names)")
        XCTAssertEqual(try String(contentsOf: dataDir.appendingPathComponent("files/docs/" + copy), encoding: .utf8), "local edit")

        // 改名
        let b = created.item
        let renamed = try ops.modify(item: TemplateItem(id: b.itemIdentifier.rawValue, name: "c.txt"), baseVersion: b.itemVersion,
                                     changedFields: [.filename], contents: nil, progress: Progress())
        XCTAssertEqual(renamed.item.base.path, "/s/docs/c.txt")

        // 增量：从第一页的锚点起，至少看到新建的 sub、c.txt、冲突副本，以及 b.txt 的删除（路径派生标识）或更新
        var batch = ChangeBatch.from(try client.changes(root: "/s/docs", anchor: anchor))
        var updates = batch.updates
        var deletions = batch.deletions
        while batch.more {
            batch = ChangeBatch.from(try client.changes(root: "/s/docs", anchor: batch.anchor))
            updates += batch.updates
            deletions += batch.deletions
        }
        let updated = Set(updates.map(\.name))
        XCTAssertTrue(updated.isSuperset(of: ["sub", "c.txt", copy]), "\(updated)")
        XCTAssertNotEqual(batch.anchor, anchor)

        // 删除进回收站
        try ops.delete(identifier: renamed.item.itemIdentifier, recursive: false)
        XCTAssertFalse(FileManager.default.fileExists(atPath: dataDir.appendingPathComponent("files/docs/c.txt").path))
        let after = ChangeBatch.from(try client.changes(root: "/s/docs", anchor: batch.anchor))
        XCTAssertTrue(after.deletions.contains(renamed.item.itemIdentifier.rawValue), "\(after)")

        // 失效的锚点
        XCTAssertThrowsError(try client.changes(root: "/s/docs", anchor: "v1.bogus.1")) { e in
            let c = ErrorClass.classify(e)
            XCTAssertTrue(c == .syncAnchorExpired || c == .other("同步锚点格式不正确"), "\(e)")
        }

        try client.removeRoot(path: "/s/docs")
        XCTAssertEqual(try client.roots(), [])
        _ = deletions
    }
}
