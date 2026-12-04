import FileProvider
import XCTest
@testable import LemuniDriveFPBridge
@testable import LemuniDriveFPExtension
@testable import LemuniDriveFPKit
import LemuniDriveKit

/// 把 FakeKernel（File Provider 接口的内存模拟）包装成绑定层，经 KernelCoordinator → SocketServer → SocketChannel
/// → ChannelFPTransport → FPClient 走一遍扩展的真实调用链（iOS 上 App 持有内核、扩展做客户端的情形）。
final class FakeKernelEngine: KernelEngine, @unchecked Sendable {
    let kernel: FakeKernel
    private let lock = NSLock()
    private var running = false

    init(kernel: FakeKernel) { self.kernel = kernel }

    var isRunning: Bool {
        lock.lock()
        defer { lock.unlock() }
        return running
    }
    var version: String { "test" }

    func start(dataDir: String, optionsJSON: String) throws {
        lock.lock()
        defer { lock.unlock() }
        running = true
    }

    func stop() throws {
        lock.lock()
        defer { lock.unlock() }
        running = false
    }

    private func run(_ method: String, _ target: String, _ body: Data?) throws -> EngineResponse {
        guard isRunning else { throw NSError(domain: "fake", code: 1) }
        var b: LemuniDriveFPKit.HTTPBody = .none
        if let body, !body.isEmpty {
            // FakeKernel 读文件请求体：落到临时文件
            let u = FileManager.default.temporaryDirectory.appendingPathComponent("fkb-\(UUID().uuidString)")
            try body.write(to: u)
            b = .file(u)
        }
        // FakeKernel 只把下载内容写进 hooks.downloadTo：落到临时文件再读回来
        let dl = FileManager.default.temporaryDirectory.appendingPathComponent("fkd-\(UUID().uuidString)")
        defer { try? FileManager.default.removeItem(at: dl) }
        var r = try kernel.perform(LemuniDriveFPKit.HTTPRequest(method: method, target: target, body: b), hooks: TransferHooks(downloadTo: dl))
        if case .file(let u) = b { try? FileManager.default.removeItem(at: u) }
        if r.body.isEmpty, let d = try? Data(contentsOf: dl) { r.body = d }
        let h = r.headers.mapValues { [$0] }
        let hj = String(decoding: try JSONSerialization.data(withJSONObject: h), as: UTF8.self)
        return EngineResponse(status: r.status, headersJSON: hj, body: r.body)
    }

    func call(method: String, target: String, headersJSON: String, body: Data?) throws -> EngineResponse {
        try run(method, target, body)
    }

    func openStream(method: String, target: String, headersJSON: String) throws -> EngineStream {
        let r = try run(method, target, nil)
        return Buffered(r)
    }

    func openUpload(method: String, target: String, headersJSON: String, contentLength: Int64) throws -> EngineUpload {
        Collector(engine: self, method: method, target: target)
    }

    func subscribe(query: String) throws -> EngineEvents { throw NSError(domain: "fake", code: 2) }

    final class Buffered: EngineStream {
        let status: Int
        let headersJSON: String
        var body: Data
        init(_ r: EngineResponse) {
            status = r.status
            headersJSON = r.headersJSON
            body = r.body
        }
        func read(max: Int) throws -> Data {
            let n = min(max, body.count)
            let out = body.prefix(n)
            body.removeFirst(n)
            return Data(out)
        }
        func close() {}
    }

    final class Collector: EngineUpload {
        let engine: FakeKernelEngine
        let method: String
        let target: String
        var data = Data()
        init(engine: FakeKernelEngine, method: String, target: String) {
            self.engine = engine
            self.method = method
            self.target = target
        }
        func write(_ chunk: Data) throws { data.append(chunk) }
        func finish() throws -> EngineResponse { try engine.run(method, target, data) }
        func abort() {}
    }
}

final class BridgeTests: XCTestCase {
    var kernel: FakeKernel!
    var host: KernelCoordinator!
    var ext: KernelCoordinator!
    var ops: ItemOperations!
    var tmp: URL!

    override func setUpWithError() throws {
        kernel = FakeKernel()
        let dir = "/tmp/fake-bridge-\(UUID().uuidString)"
        let sock = "/tmp/lmdb-\(UInt32.random(in: 0...UInt32.max)).sock"
        host = KernelCoordinator(dataDir: dir, socketPath: sock, engine: FakeKernelEngine(kernel: kernel), label: "app", prefersHost: true)
        try host.ensure()
        XCTAssertEqual(host.currentRole, .host)
        // 扩展只做客户端（engine 为 nil）
        ext = KernelCoordinator(dataDir: dir, socketPath: sock, engine: nil, label: "extension", prefersHost: false)
        let client = FPClient(transport: ChannelFPTransport(channel: ext))
        tmp = FileManager.default.temporaryDirectory.appendingPathComponent("fpb-\(UUID().uuidString)")
        try FileManager.default.createDirectory(at: tmp, withIntermediateDirectories: true)
        let pins = PinStore(url: tmp.appendingPathComponent("pins.json"))
        ops = ItemOperations(backend: DomainBackend(domainID: kernel.domainID, client: client, pins: pins, deviceName: "iPhone", chinese: true))
    }

    override func tearDownWithError() throws {
        host?.release()
        try? FileManager.default.removeItem(at: tmp)
    }

    func pid(_ p: String) -> NSFileProviderItemIdentifier { NSFileProviderItemIdentifier(IdentifierMap.system(fromKernel: kernel.id(of: p))) }

    func testItemFetchCreateOverSocket() throws {
        kernel.put("/store/docs/a.txt", "hello over socket")
        let a = try ops.item(for: pid("/store/docs/a.txt"))
        XCTAssertEqual(a.filename, "a.txt")
        XCTAssertEqual(ext.currentRole, .client)

        let (url, item) = try ops.fetchContents(for: pid("/store/docs/a.txt"), into: tmp, progress: Progress(totalUnitCount: 100))
        XCTAssertEqual(try String(contentsOf: url, encoding: .utf8), "hello over socket")
        XCTAssertEqual(item.base.size, 17)

        let local = tmp.appendingPathComponent("up.txt")
        try Data("new content".utf8).write(to: local)
        let out = try ops.create(template: TemplateItem(name: "new.txt"), contents: local, progress: Progress())
        XCTAssertEqual(out.item.filename, "new.txt")
        XCTAssertEqual(kernel.nodes["/store/docs/new.txt"]?.data, Data("new content".utf8))

        // 主控停止后（App 进入后台），扩展没有自己的内核：报服务不可达，系统稍后重试
        host.release()
        XCTAssertThrowsError(try ops.item(for: pid("/store/docs/a.txt"))) { e in
            XCTAssertEqual(FPErrors.ns(e).code, NSFileProviderError.Code.serverUnreachable.rawValue)
        }
    }

    func testTransportErrorMapping() {
        XCTAssertEqual(ChannelFPTransport.map(.timeout), .timedOut)
        XCTAssertEqual(ChannelFPTransport.map(.cancelled), .cancelled)
        if case .unreachable = ChannelFPTransport.map(.notRunning("x")) {} else { XCTFail() }
    }
}
