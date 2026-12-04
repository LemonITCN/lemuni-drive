import Foundation
import XCTest
@testable import LemuniDriveKit

final class ChannelTests: XCTestCase {
    func makeEngine(_ store: MemoryStore = MemoryStore(), name: String = "a") -> FakeEngine {
        FakeEngine(name: name) { m, t, h, b in store.handle(m, t, h, b) }
    }

    func testEngineHeaders() {
        let enc = EngineHeaders.encode([("Content-Type", "application/json"), ("X-A", "1"), ("X-A", "2")])
        XCTAssertEqual(enc, #"{"Content-Type":"application\/json","X-A":["1","2"]}"#)
        let dec = EngineHeaders.decode(#"{"Content-Type":["text/plain"],"X-Multi":["a","b"]}"#)
        XCTAssertEqual(dec["content-type"], "text/plain")
        XCTAssertEqual(dec["x-multi"], "a, b")
        XCTAssertEqual(EngineHeaders.decode("not json"), [:])
    }

    func testInProcessSmallAndStream() throws {
        let store = MemoryStore()
        store.files["/s/a.bin"] = Data((0..<250_000).map { UInt8($0 % 251) })
        let e = makeEngine(store)
        try e.start(dataDir: "/tmp/fake-inproc", optionsJSON: "")
        defer { try? e.stop() }
        let ch = InProcessChannel(engine: e)
        // 小请求体走 Call，并补上默认 Content-Type
        let (h1, d1) = try ch.exchange(KernelRequest(method: "POST", target: "/api/v1/echo", body: .data(Data("{\"x\":1}".utf8))))
        XCTAssertEqual(h1.status, 200)
        let j1 = try JSON.parse(d1)
        XCTAssertEqual(j1["len"].int, 7)
        XCTAssertEqual(j1["ct"].str, "application/json")
        XCTAssertTrue(e.calls.last!.hasPrefix("POST /api/v1/echo"))
        // 无请求体走 OpenStream，分块交给 sink
        var chunks = 0
        var got = Data()
        let h2 = try ch.perform(KernelRequest(method: "GET", target: "/api/v1/fs/content?path=/s/a.bin"), token: CancelToken(), sent: nil, onHead: nil) { d in
            chunks += 1
            got.append(d)
            return true
        }
        XCTAssertEqual(h2.status, 200)
        XCTAssertEqual(h2.header("Content-Length"), "250000")
        XCTAssertEqual(got, store.files["/s/a.bin"])
        XCTAssertGreaterThan(chunks, 1)
        // 接口错误照常返回状态码
        let (h3, d3) = try ch.exchange(KernelRequest(method: "GET", target: "/api/v1/fs/content?path=/nope"))
        XCTAssertEqual(h3.status, 404)
        XCTAssertEqual(try JSON.parse(d3)["error"]["code"].str, "not_found")
    }

    func testInProcessFileUploadStreams() throws {
        let store = MemoryStore()
        let e = makeEngine(store)
        try e.start(dataDir: "/tmp/fake-upload", optionsJSON: "")
        defer { try? e.stop() }
        let file = FileManager.default.temporaryDirectory.appendingPathComponent("lmdt-\(UUID().uuidString)")
        let payload = Data((0..<1_000_000).map { UInt8($0 & 0xFF) })
        try payload.write(to: file)
        defer { try? FileManager.default.removeItem(at: file) }
        let ch = InProcessChannel(engine: e)
        var lastSent: Int64 = 0
        let (h, _) = try ch.exchange(KernelRequest(method: "PUT", target: "/api/v1/fs/content?path=/s/up.bin&conflict=error",
                                                   body: .file(file, offset: 0, length: -1)), sent: { lastSent = $0 })
        XCTAssertEqual(h.status, 200)
        XCTAssertEqual(store.files["/s/up.bin"], payload)
        XCTAssertEqual(lastSent, Int64(payload.count))
        XCTAssertTrue(e.calls.last!.hasSuffix("[stream]"))
        // 文件区间
        let (h2, _) = try ch.exchange(KernelRequest(method: "PUT", target: "/api/v1/fs/content?path=/s/part.bin&conflict=error",
                                                    body: .file(file, offset: 10, length: 100)))
        XCTAssertEqual(h2.status, 200)
        XCTAssertEqual(store.files["/s/part.bin"], payload.subdata(in: 10..<110))
    }

    func testInProcessNotRunningAndCancel() throws {
        let e = makeEngine()
        let ch = InProcessChannel(engine: e)
        XCTAssertThrowsError(try ch.exchange(KernelRequest(method: "GET", target: "/api/v1/info"))) { err in
            XCTAssertEqual(err as? ChannelError, .notRunning("in-process"))
        }
        try e.start(dataDir: "/tmp/fake-cancel", optionsJSON: "")
        defer { try? e.stop() }
        let token = CancelToken()
        token.cancel()
        XCTAssertThrowsError(try ch.perform(KernelRequest(method: "GET", target: "/api/v1/info"), token: token, sent: nil, onHead: nil) { _ in true }) { err in
            XCTAssertEqual(err as? ChannelError, .cancelled)
        }
    }

    func testInProcessEvents() throws {
        let e = makeEngine()
        try e.start(dataDir: "/tmp/fake-events", optionsJSON: "")
        defer { try? e.stop() }
        let ch = InProcessChannel(engine: e)
        let token = CancelToken()
        let got = expectation(description: "event")
        var received: [(String, JSON)] = []
        DispatchQueue.global().async {
            try? ch.events(query: "", token: token, onOpen: {
                e.emit("task.progress", ["id": "t1", "bytes_done": 5])
            }, onEvent: { type, data in
                received.append((type, (try? JSON.parse(data)) ?? .null))
                got.fulfill()
                token.cancel()
            })
        }
        wait(for: [got], timeout: 5)
        XCTAssertEqual(received.first?.0, "task.progress")
        XCTAssertEqual(received.first?.1["bytes_done"].int, 5)
        XCTAssertNil(InProcessChannel.splitEvent("garbage"))
    }

    func testSSEParserAndEncode() {
        var p = SSEParser()
        var out = p.feed(Data(": ok\n\nevent: a\ndata: {\"x\":".utf8))
        XCTAssertTrue(out.isEmpty)
        out = p.feed(Data("1}\n\nevent: b\ndata: l1\ndata: l2\n\n".utf8))
        XCTAssertEqual(out.count, 2)
        XCTAssertEqual(out[0].0, "a")
        XCTAssertEqual(out[0].1, "{\"x\":1}")
        XCTAssertEqual(out[1].1, "l1\nl2")
        var q = SSEParser()
        let back = q.feed(SSEParser.encode(event: "fs.changed", data: "a\nb"))
        XCTAssertEqual(back.first?.0, "fs.changed")
        XCTAssertEqual(back.first?.1, "a\nb")
    }

    func testSocketServerRoundTrip() throws {
        let store = MemoryStore()
        store.files["/s/big.bin"] = Data((0..<3_000_000).map { (i: Int) -> UInt8 in UInt8((i * 7) & 0xFF) })
        let e = makeEngine(store)
        try e.start(dataDir: "/tmp/fake-socket", optionsJSON: "")
        defer { try? e.stop() }
        let path = tempSocketPath()
        let server = SocketServer(path: path, engine: e, label: "test")
        var handoffs = 0
        server.onHandoff = { handoffs += 1 }
        try server.start()
        defer { server.stop() }
        let ch = SocketChannel(socketPath: path)

        // ping / handoff 不进内核
        let (hp, dp) = try ch.exchange(KernelRequest(method: "GET", target: "/_lemuni/ping"))
        XCTAssertEqual(hp.status, 200)
        XCTAssertEqual(try JSON.parse(dp)["role"].str, "test")
        let (hh, _) = try ch.exchange(KernelRequest(method: "POST", target: "/_lemuni/handoff"))
        XCTAssertEqual(hh.status, 202)
        XCTAssertEqual(handoffs, 1)

        // 小请求体
        let (h1, d1) = try ch.exchange(KernelRequest(method: "POST", target: "/api/v1/echo", body: .data(Data("{\"k\":\"值\"}".utf8))))
        XCTAssertEqual(h1.status, 200)
        XCTAssertEqual(try JSON.parse(d1)["body"].str, "{\"k\":\"值\"}")
        // 请求头原样转发（Host / Connection 不转发）
        let (_, d2) = try ch.exchange(KernelRequest(method: "GET", target: "/api/v1/echo", headers: [("X-Lemuni-Client-Caps", "webview")]))
        let hs = try JSON.parse(d2)["headers"]
        XCTAssertEqual(hs["x-lemuni-client-caps"].str, "webview")
        XCTAssertTrue(hs["host"].isNull)
        // 大文件下载：Content-Length 原样转发
        let (h3, d3) = try ch.exchange(KernelRequest(method: "GET", target: "/api/v1/fs/content?path=/s/big.bin"))
        XCTAssertEqual(h3.status, 200)
        XCTAssertEqual(h3.header("content-length"), "3000000")
        XCTAssertEqual(d3, store.files["/s/big.bin"])
        // 404 原样转发
        let (h4, _) = try ch.exchange(KernelRequest(method: "GET", target: "/api/v1/fs/content?path=/none"))
        XCTAssertEqual(h4.status, 404)
        // 非 /api 路径拒绝
        let (h5, _) = try ch.exchange(KernelRequest(method: "GET", target: "/etc/passwd"))
        XCTAssertEqual(h5.status, 404)
    }

    func testSocketServerLargeUploadStreams() throws {
        let store = MemoryStore()
        let e = makeEngine(store)
        try e.start(dataDir: "/tmp/fake-socket-up", optionsJSON: "")
        defer { try? e.stop() }
        let path = tempSocketPath()
        let server = SocketServer(path: path, engine: e, label: "test")
        try server.start()
        defer { server.stop() }
        let file = FileManager.default.temporaryDirectory.appendingPathComponent("lmdt-\(UUID().uuidString)")
        let n: Int = 9 * 1024 * 1024 + 17
        let payload = Data((0..<n).map { (i: Int) -> UInt8 in UInt8((i * 13) & 0xFF) })
        try payload.write(to: file)
        defer { try? FileManager.default.removeItem(at: file) }
        let ch = SocketChannel(socketPath: path)
        let (h, _) = try ch.exchange(KernelRequest(method: "PUT", target: "/api/v1/fs/content?path=/s/9m.bin&conflict=error",
                                                   body: .file(file, offset: 0, length: -1), timeout: 60))
        XCTAssertEqual(h.status, 200)
        XCTAssertEqual(store.files["/s/9m.bin"], payload)
        XCTAssertTrue(e.calls.contains { $0.hasPrefix("PUT /api/v1/fs/content?path=/s/9m.bin") && $0.hasSuffix("[stream]") })
    }

    func testSocketEventsAndStop() throws {
        let e = makeEngine()
        try e.start(dataDir: "/tmp/fake-socket-ev", optionsJSON: "")
        let path = tempSocketPath()
        let server = SocketServer(path: path, engine: e, label: "test")
        try server.start()
        defer { server.stop() }
        let ch = SocketChannel(socketPath: path)
        let token = CancelToken()
        let got = expectation(description: "event")
        let ended = expectation(description: "ended")
        var data = JSON.null
        DispatchQueue.global().async {
            try? ch.events(query: "", token: token, onOpen: {
                // 订阅是在服务端处理请求时建立的；稍等再推送
                DispatchQueue.global().asyncAfter(deadline: .now() + 0.2) { e.emit("fs.changed", ["path": "/s"]) }
            }, onEvent: { type, d in
                if type == "fs.changed" {
                    data = (try? JSON.parse(d)) ?? .null
                    got.fulfill()
                }
            })
            ended.fulfill()
        }
        wait(for: [got], timeout: 5)
        XCTAssertEqual(data["path"].str, "/s")
        // 内核停止时事件流结束
        try e.stop()
        wait(for: [ended], timeout: 5)
    }

    func testSocketChannelNotRunning() {
        let ch = SocketChannel(socketPath: tempSocketPath())
        XCTAssertThrowsError(try ch.exchange(KernelRequest(method: "GET", target: "/api/v1/info"))) { err in
            guard case ChannelError.notRunning = err else { return XCTFail("应为 notRunning：\(err)") }
        }
        let long = "/tmp/" + String(repeating: "x", count: 120)
        XCTAssertThrowsError(try SocketChannel(socketPath: long).exchange(KernelRequest(method: "GET", target: "/"))) { err in
            guard case ChannelError.pathTooLong = err else { return XCTFail("应为 pathTooLong：\(err)") }
        }
    }

    func testSocketPath() {
        let short = URL(fileURLWithPath: "/private/var/mobile/Containers/Shared/AppGroup/0E3B5F4A-1234-4C55-9A0B-1F2E3D4C5B6A")
        XCTAssertEqual(SocketPath.make(container: short), short.path + "/k.sock")
        let long = URL(fileURLWithPath: "/Users/someone/Library/Developer/CoreSimulator/Devices/0E3B5F4A-1234-4C55-9A0B-1F2E3D4C5B6A/data/Containers/Shared/AppGroup/0E3B5F4A-1234-4C55-9A0B-1F2E3D4C5B6A")
        let p = SocketPath.make(container: long)
        XCTAssertTrue(p.hasPrefix("/tmp/lmd-"))
        XCTAssertEqual(p, SocketPath.make(container: long))
        XCTAssertLessThanOrEqual(p.utf8.count, UnixHTTPConnection.maxSocketPath)
    }
}
