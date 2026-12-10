import Foundation
import XCTest
@testable import LemuniDriveKit

/// 对真实内核的集成测试（可选）：设置 LEMUNI_CORE=<lemuni-drive 可执行文件> 时运行，否则跳过。
///
/// iOS 的绑定层只能在 iOS 上加载，这里在 macOS 上拉起同一份内核的守护进程，经它的 Unix socket（与 SocketServer
/// 说同样的 HTTP/1.1）把 App 用到的接口走一遍：LemuniClient 的上传 / 断点续传 / 下载 / 前缀读取、事件流（SSE）、
/// 回收站、分享与直链的错误路径、File Provider 根「/」的登记、设置与 Web 端状态。
///
///   cd lemuni-drive-core && go build -o /tmp/lemuni-drive ./cmd/lemuni-drive
///   cd lemuni-drive-ios/Kit && LEMUNI_CORE=/tmp/lemuni-drive swift test --filter CoreIntegrationTests
final class CoreIntegrationTests: XCTestCase {
    var core = ""
    var dataDir = ""
    var client: LemuniClient!

    override func setUpWithError() throws {
        guard let c = ProcessInfo.processInfo.environment["LEMUNI_CORE"], FileManager.default.isExecutableFile(atPath: c) else {
            throw XCTSkip("设置 LEMUNI_CORE 指向 lemuni-drive 内核后运行")
        }
        core = c
        var tmpl = Array("/tmp/lmdios.XXXXXX".utf8CString)
        guard let p = mkdtemp(&tmpl) else { throw XCTSkip("mkdtemp") }
        dataDir = String(cString: p)
        try run([core, "daemon", "--detach", "--data", dataDir])
        let sock = dataDir + "/daemon.sock"
        let deadline = Date().addingTimeInterval(30)
        while !FileManager.default.fileExists(atPath: sock) && Date() < deadline { Thread.sleep(forTimeInterval: 0.1) }
        client = LemuniClient(channel: SocketChannel(socketPath: sock))
    }

    override func tearDownWithError() throws {
        guard !dataDir.isEmpty else { return }
        _ = try? run([core, "stop", "--data", dataDir])
        for _ in 0..<10 {
            try? FileManager.default.removeItem(atPath: dataDir)
            Thread.sleep(forTimeInterval: 0.3)
            if !FileManager.default.fileExists(atPath: dataDir) { break }
        }
    }

    @discardableResult
    func run(_ args: [String]) throws -> String {
        let p = Process()
        p.executableURL = URL(fileURLWithPath: args[0])
        p.arguments = Array(args.dropFirst())
        var env = ProcessInfo.processInfo.environment
        env["LEMUNI_DATA_DIR"] = dataDir
        p.environment = env
        let out = Pipe()
        p.standardOutput = out
        p.standardError = out
        p.standardInput = FileHandle.nullDevice
        try p.run()
        let d = out.fileHandleForReading.readDataToEndOfFile()
        p.waitUntilExit()
        return String(decoding: d, as: UTF8.self)
    }

    func testAppEndpoints() async throws {
        let api = client!
        let info = try await api.get("/info")
        XCTAssertTrue(info["local_owner"].bool)

        // 事件流
        let events = EventBox()
        let stream = EventStream(channel: api.channel, onEvent: { t, d in events.add(t, d) }, onState: { _ in })
        stream.start()
        defer { stream.stop() }

        // 存储
        let root = dataDir + "/files"
        try FileManager.default.createDirectory(atPath: root + "/docs", withIntermediateDirectories: true)
        try Data("hello\n".utf8).write(to: URL(fileURLWithPath: root + "/docs/a.txt"))
        let st = try await api.post("/storages", ["name": "手机", "driver": "local", "config": ["root": JSON(root)]])
        XCTAssertEqual(st["status"].str, "ok")
        let roots = try await api.get("/fs/list", ["path": "/", "limit": "1000"]).items
        XCTAssertEqual(roots.first?["kind"].str, "storage")
        XCTAssertEqual(roots.first?["path"].str, "/手机")
        let drivers = try await api.get("/drivers").items
        XCTAssertFalse(drivers.isEmpty)

        // 上传（小文件 PUT、大文件断点续传）、下载、前缀
        let local = URL(fileURLWithPath: dataDir + "/up.bin")
        let n: Int = 700_000
        let payload = Data((0..<n).map { (i: Int) -> UInt8 in UInt8(i % 253) })
        try payload.write(to: local)
        let up = try await api.upload(file: local, to: "/手机/up.bin", conflict: "rename")
        XCTAssertEqual(up["size"].int, n)
        let again = try await api.upload(file: local, to: "/手机/up.bin", conflict: "rename")
        XCTAssertNotEqual(again["path"].str, "/手机/up.bin", "同名上传应当改名：\(again)")
        let big = try await api.resumableUpload(file: local, to: "/手机/big.bin", conflict: "rename", partSize: 128 * 1024)
        XCTAssertEqual(big["size"].int, n, big.text())
        let back = URL(fileURLWithPath: dataDir + "/down.bin")
        try await api.download(path: "/手机/big.bin", to: back)
        XCTAssertEqual(try Data(contentsOf: back), payload)
        let prefix = try await api.readPrefix(path: "/手机/docs/a.txt", maxBytes: 4)
        XCTAssertEqual(String(decoding: prefix, as: UTF8.self), "hell")

        // 文件操作 + 事件 fs.changed
        _ = try await api.post("/fs/mkdir", ["path": "/手机/新建文件夹"])
        _ = try await api.post("/fs/rename", ["path": "/手机/新建文件夹", "new_name": "资料"])
        _ = try await api.post("/fs/copy", ["src": "/手机/docs/a.txt", "dst": "/手机/资料/a.txt", "conflict": "error"])
        do {
            _ = try await api.post("/fs/copy", ["src": "/手机/docs/a.txt", "dst": "/手机/资料/a.txt", "conflict": "error"])
            XCTFail("同名复制应当冲突")
        } catch let e as APIError {
            XCTAssertEqual(e.status, 409)
        }
        let found = try await api.get("/fs/find", ["path": "/手机", "name": "*a.txt*", "limit": "500"])
        XCTAssertEqual(found.items.count, 2)
        let changed = await events.wait { $0 == "fs.changed" }
        XCTAssertTrue(changed, "事件流没有收到 fs.changed：\(events.types())")

        // 回收站
        _ = try await api.post("/fs/delete", ["path": "/手机/资料/a.txt"])
        let trash = try await api.get("/trash", ["storage": "手机", "limit": "1000"]).items
        XCTAssertEqual(trash.count, 1)
        _ = try await api.post("/trash/\(LemuniClient.encode(trash[0]["id"].str))/restore", ["conflict": "error"])
        _ = try await api.get("/fs/stat", ["path": "/手机/资料/a.txt"])

        // 本机目录不支持分享：错误照常带 message
        do {
            _ = try await api.post("/shares", ["paths": ["/手机/docs/a.txt"], "expires_seconds": 86400])
        } catch let e as APIError {
            XCTAssertFalse(e.localizedDescription.isEmpty)
        }

        // 「文件」App 接入：根「/」
        let fp = try await api.post("/fp/roots", ["path": "/"])
        XCTAssertTrue(fp["domain_id"].str.hasPrefix("ld-"))
        let fp2 = try await api.post("/fp/roots", ["path": "/"])
        XCTAssertEqual(fp2["domain_id"].str, fp["domain_id"].str, "重复登记应当得到同一个域")
        let list = try await api.get("/fp/list", ["root": "/"])
        XCTAssertFalse(list["anchor"].str.isEmpty)
        _ = try await api.delete("/fp/roots", ["root": "/"])

        // 设置与 Web 端状态（界面读的字段）
        let s = try await api.patch("/settings", ["trash_retention_days": 14, "task_concurrency": 3])
        XCTAssertEqual(s["trash_retention_days"].int, 14)
        let srv = try await api.get("/server")
        XCTAssertTrue(srv["needs_setup"].bool)
        XCTAssertFalse(srv["listen"].str.isEmpty)

        // 远程服务器：明文公网地址被拒绝
        do {
            _ = try await api.post("/remotes", ["name": "x", "url": "http://8.8.8.8:7800", "username": "a", "password": "b", "code": "000000"], timeout: 20)
            XCTFail("公网明文地址应当被拒绝")
        } catch let e as APIError {
            XCTAssertEqual(e.status / 100, 4)
        }

        // 存储删除后根目录为空
        _ = try await api.delete("/storages/\(st["id"].int)")
        let empty = try await api.get("/fs/list", ["path": "/"])
        XCTAssertTrue(empty.items.isEmpty)
    }
}

final class EventBox: @unchecked Sendable {
    private let lock = NSLock()
    private var list: [(String, JSON)] = []
    func add(_ t: String, _ d: JSON) { lock.lock(); list.append((t, d)); lock.unlock() }
    func types() -> [String] { lock.lock(); defer { lock.unlock() }; return list.map(\.0) }
    func wait(timeout: Double = 10, _ match: @escaping (String) -> Bool) async -> Bool {
        let end = Date().addingTimeInterval(timeout)
        while Date() < end {
            if types().contains(where: match) { return true }
            try? await Task.sleep(nanoseconds: 100_000_000)
        }
        return false
    }
}
