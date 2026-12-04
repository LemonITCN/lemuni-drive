import Foundation
import XCTest
@testable import LemuniDriveKit

final class ClientTests: XCTestCase {
    var store: MemoryStore!
    var engine: FakeEngine!
    var client: LemuniClient!
    var tmp: URL!

    override func setUpWithError() throws {
        store = MemoryStore()
        engine = FakeEngine(name: "c") { [store] m, t, h, b in store!.handle(m, t, h, b) }
        try engine.start(dataDir: "/tmp/fake-client-\(UUID().uuidString)", optionsJSON: "")
        client = LemuniClient(channel: InProcessChannel(engine: engine))
        tmp = FileManager.default.temporaryDirectory.appendingPathComponent("lmdc-\(UUID().uuidString)")
        try FileManager.default.createDirectory(at: tmp, withIntermediateDirectories: true)
    }

    override func tearDownWithError() throws {
        try? engine.stop()
        try? FileManager.default.removeItem(at: tmp)
    }

    func testTargetEncoding() {
        XCTAssertEqual(client.target("/fs/list", ["path": "/百度 网盘/a&b", "limit": "10", "cursor": nil]),
                       "/api/v1/fs/list?limit=10&path=/%E7%99%BE%E5%BA%A6%20%E7%BD%91%E7%9B%98/a%26b")
        XCTAssertEqual(client.proxied(remote: 3).target("/storages"), "/api/v1/remotes/3/proxy/storages")
    }

    func testCallAndErrors() async throws {
        let info = try await client.get("/info")
        XCTAssertEqual(info["version"].str, "0.0.0-test")
        do {
            _ = try await client.get("/nope")
            XCTFail("应抛出")
        } catch let e as APIError {
            XCTAssertEqual(e.status, 404)
            XCTAssertEqual(e.code, "not_found")
            XCTAssertTrue(e.localizedDescription.contains("没有这个接口"))
        }
    }

    func testUploadDownloadAndPrefix() async throws {
        let src = tmp.appendingPathComponent("a.txt")
        let payload = Data(String(repeating: "柠檬", count: 50_000).utf8)
        try payload.write(to: src)
        let r = try await client.upload(file: src, to: "/s/a.txt")
        XCTAssertEqual(r["size"].int, payload.count)
        do {
            _ = try await client.upload(file: src, to: "/s/a.txt")
            XCTFail("同名应冲突")
        } catch let e as APIError {
            XCTAssertEqual(e.status, 409)
        }
        let dst = tmp.appendingPathComponent("b.txt")
        let progress = ProgressBox()
        try await client.download(path: "/s/a.txt", to: dst, progress: { done, total in progress.set(done, total) })
        XCTAssertEqual(try Data(contentsOf: dst), payload)
        XCTAssertEqual(progress.done, Int64(payload.count))
        XCTAssertEqual(progress.total, Int64(payload.count))
        // 下载失败时不留半截文件
        let missing = tmp.appendingPathComponent("missing.txt")
        do {
            try await client.download(path: "/s/none", to: missing)
            XCTFail("应抛出")
        } catch {
            XCTAssertFalse(FileManager.default.fileExists(atPath: missing.path))
        }
        let head = try await client.readPrefix(path: "/s/a.txt", maxBytes: 6)
        XCTAssertEqual(String(decoding: head, as: UTF8.self), "柠檬")
    }

    func testResumableUpload() async throws {
        let src = tmp.appendingPathComponent("big.bin")
        let n: Int = 7 * 1024 * 1024 + 5
        let payload = Data((0..<n).map { (i: Int) -> UInt8 in UInt8(i % 241) })
        try payload.write(to: src)
        let r = try await client.resumableUpload(file: src, to: "/s/big.bin")
        XCTAssertEqual(r["path"].str, "/s/big.bin")
        XCTAssertEqual(store.files["/s/big.bin"], payload)
        // 3 MiB 一段：PUT 3 次
        XCTAssertEqual(engine.calls.filter { $0.hasPrefix("PUT /api/v1/uploads/") }.count, 3)
    }

    func testEventStreamReconnects() throws {
        let got = expectation(description: "events")
        got.expectedFulfillmentCount = 2
        let states = StateBox()
        let es = EventStream(channel: InProcessChannel(engine: engine), onEvent: { type, data in
            if type == "task.done" { got.fulfill() }
        }, onState: { states.append($0) })
        es.start()
        defer { es.stop() }
        waitUntil { self.engine.subscriberCount == 1 }
        engine.emit("task.done", ["id": "1"])
        // 内核重启：事件流断开后自动重连
        try engine.stop()
        try engine.start(dataDir: "/tmp/fake-client-restart-\(UUID().uuidString)", optionsJSON: "")
        waitUntil(timeout: 6) { self.engine.subscriberCount == 1 }
        engine.emit("task.done", ["id": "2"])
        wait(for: [got], timeout: 5)
        XCTAssertEqual(states.values.prefix(3), [true, false, true])
    }

    func waitUntil(timeout: TimeInterval = 3, _ cond: () -> Bool) {
        let deadline = Date().addingTimeInterval(timeout)
        while !cond() && Date() < deadline { Thread.sleep(forTimeInterval: 0.05) }
    }
}

final class ProgressBox: @unchecked Sendable {
    private let lock = NSLock()
    private(set) var done: Int64 = 0
    private(set) var total: Int64 = 0
    func set(_ d: Int64, _ t: Int64) {
        lock.lock()
        done = d
        total = t
        lock.unlock()
    }
}

final class StateBox: @unchecked Sendable {
    private let lock = NSLock()
    private var v: [Bool] = []
    func append(_ b: Bool) {
        lock.lock()
        v.append(b)
        lock.unlock()
    }
    var values: [Bool] {
        lock.lock()
        defer { lock.unlock() }
        return v
    }
}
