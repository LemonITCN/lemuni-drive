import Foundation
@testable import LemuniDriveKit

/// 假的绑定层：请求交给 handler 处理（同步、在调用线程），事件经 emit 推送；
/// 数据目录锁用进程内的表模拟 daemon.lock（同一目录同一时间只能有一个 FakeEngine 在运行）。
final class FakeEngine: KernelEngine, @unchecked Sendable {
    typealias Handler = (_ method: String, _ target: String, _ headers: [String: String], _ body: Data) -> (Int, [String: String], Data)

    static let locks = NSLock()
    nonisolated(unsafe) static var holders: [String: ObjectIdentifier] = [:]

    let name: String
    var handler: Handler
    let lock = NSLock()
    private(set) var running = false
    private var dataDir = ""
    private var subscribers: [FakeEvents] = []
    var starts = 0
    var calls: [String] = []

    init(name: String, handler: @escaping Handler) {
        self.name = name
        self.handler = handler
    }

    var isRunning: Bool {
        lock.lock()
        defer { lock.unlock() }
        return running
    }

    var version: String { "0.0.0-test" }

    func start(dataDir: String, optionsJSON: String) throws {
        Self.locks.lock()
        defer { Self.locks.unlock() }
        if let h = Self.holders[dataDir], h != ObjectIdentifier(self) {
            throw NSError(domain: "fake", code: 1, userInfo: [NSLocalizedDescriptionKey: "数据目录已被另一个 lemuni-drive 守护进程占用"])
        }
        lock.lock()
        defer { lock.unlock() }
        if running { throw NSError(domain: "fake", code: 2, userInfo: [NSLocalizedDescriptionKey: "内核已经在运行"]) }
        Self.holders[dataDir] = ObjectIdentifier(self)
        self.dataDir = dataDir
        running = true
        starts += 1
    }

    func stop() throws {
        Self.locks.lock()
        defer { Self.locks.unlock() }
        lock.lock()
        let subs = subscribers
        subscribers = []
        if running, Self.holders[dataDir] == ObjectIdentifier(self) { Self.holders[dataDir] = nil }
        running = false
        lock.unlock()
        for s in subs { s.close() }
    }

    private func check() throws {
        if !isRunning { throw NSError(domain: "fake", code: 3, userInfo: [NSLocalizedDescriptionKey: "内核没有运行，请先调用 Start"]) }
    }

    static func headers(_ json: String) -> [String: String] { EngineHeaders.decode(json) }

    static func encode(_ h: [String: String]) -> String {
        let o = h.mapValues { [$0] }
        let d = (try? JSONSerialization.data(withJSONObject: o)) ?? Data("{}".utf8)
        return String(decoding: d, as: UTF8.self)
    }

    func call(method: String, target: String, headersJSON: String, body: Data?) throws -> EngineResponse {
        try check()
        lock.lock(); calls.append("\(method) \(target)"); lock.unlock()
        let (st, h, b) = handler(method, target, Self.headers(headersJSON), body ?? Data())
        return EngineResponse(status: st, headersJSON: Self.encode(h), body: b)
    }

    func openStream(method: String, target: String, headersJSON: String) throws -> EngineStream {
        try check()
        lock.lock(); calls.append("\(method) \(target)"); lock.unlock()
        let (st, h, b) = handler(method, target, Self.headers(headersJSON), Data())
        return FakeStream(status: st, headersJSON: Self.encode(h), body: b)
    }

    func openUpload(method: String, target: String, headersJSON: String, contentLength: Int64) throws -> EngineUpload {
        try check()
        lock.lock(); calls.append("\(method) \(target) [stream]"); lock.unlock()
        return FakeUpload(engine: self, method: method, target: target, headers: Self.headers(headersJSON))
    }

    func subscribe(query: String) throws -> EngineEvents {
        try check()
        let e = FakeEvents()
        lock.lock()
        subscribers.append(e)
        lock.unlock()
        return e
    }

    /// 推送一条事件给全部订阅者。
    func emit(_ type: String, _ data: [String: Any]) {
        lock.lock()
        let subs = subscribers
        lock.unlock()
        let o: [String: Any] = ["event": type, "data": data]
        let line = String(decoding: try! JSONSerialization.data(withJSONObject: o), as: UTF8.self)
        for s in subs { s.push(line) }
    }

    var subscriberCount: Int {
        lock.lock()
        defer { lock.unlock() }
        return subscribers.filter { !$0.isClosed }.count
    }
}

final class FakeStream: EngineStream {
    let status: Int
    let headersJSON: String
    private var body: Data
    private var closed = false

    init(status: Int, headersJSON: String, body: Data) {
        self.status = status
        self.headersJSON = headersJSON
        self.body = body
    }

    func read(max: Int) throws -> Data {
        if closed { throw NSError(domain: "fake", code: 4, userInfo: [NSLocalizedDescriptionKey: "流已经关闭"]) }
        // 每次最多 100 KB，模拟分块
        let n = min(max, 100_000, body.count)
        let out = body.prefix(n)
        body.removeFirst(n)
        return Data(out)
    }

    func close() { closed = true }
}

final class FakeUpload: EngineUpload {
    let engine: FakeEngine
    let method: String
    let target: String
    let headers: [String: String]
    var data = Data()
    var aborted = false
    /// 超过这个大小时 write 报错（模拟服务端提前拒绝）。
    var rejectAfter: Int?

    init(engine: FakeEngine, method: String, target: String, headers: [String: String]) {
        self.engine = engine
        self.method = method
        self.target = target
        self.headers = headers
    }

    func write(_ chunk: Data) throws {
        if aborted { throw NSError(domain: "fake", code: 5) }
        data.append(chunk)
    }

    func finish() throws -> EngineResponse {
        if aborted { throw NSError(domain: "fake", code: 6, userInfo: [NSLocalizedDescriptionKey: "已放弃"]) }
        let (st, h, b) = engine.handler(method, target, headers, data)
        return EngineResponse(status: st, headersJSON: FakeEngine.encode(h), body: b)
    }

    func abort() { aborted = true }
}

final class FakeEvents: EngineEvents {
    private let cond = NSCondition()
    private var queue: [String] = []
    private var closed = false

    var isClosed: Bool {
        cond.lock()
        defer { cond.unlock() }
        return closed
    }

    func push(_ line: String) {
        cond.lock()
        queue.append(line)
        cond.signal()
        cond.unlock()
    }

    func next() throws -> String {
        cond.lock()
        defer { cond.unlock() }
        while queue.isEmpty && !closed { cond.wait() }
        if !queue.isEmpty { return queue.removeFirst() }
        return ""
    }

    func close() {
        cond.lock()
        closed = true
        cond.broadcast()
        cond.unlock()
    }
}

/// 一个小的内存文件存储，按 /api/v1 的少量接口回应（测试 LemuniClient 与通道用）。
final class MemoryStore: @unchecked Sendable {
    let lock = NSLock()
    var files: [String: Data] = [:]
    var uploads: [String: (path: String, size: Int64, data: Data)] = [:]

    func handle(_ method: String, _ target: String, _ headers: [String: String], _ body: Data) -> (Int, [String: String], Data) {
        lock.lock()
        defer { lock.unlock() }
        let comps = URLComponents(string: "http://x" + target)!
        let path = comps.path
        var q: [String: String] = [:]
        for i in comps.queryItems ?? [] { q[i.name] = i.value ?? "" }
        let json = ["Content-Type": "application/json"]
        func ok(_ o: Any) -> (Int, [String: String], Data) { (200, json, try! JSONSerialization.data(withJSONObject: o, options: [.fragmentsAllowed])) }
        func err(_ st: Int, _ code: String, _ msg: String, detail: [String: Any]? = nil) -> (Int, [String: String], Data) {
            var e: [String: Any] = ["code": code, "message": msg]
            if let detail { e["detail"] = detail }
            return (st, json, try! JSONSerialization.data(withJSONObject: ["error": e]))
        }
        switch (method, path) {
        case ("GET", "/api/v1/info"):
            return ok(["version": "0.0.0-test", "local_owner": true])
        case ("GET", "/api/v1/echo"):
            return ok(["headers": headers])
        case ("POST", "/api/v1/echo"):
            return ok(["len": body.count, "body": String(decoding: body, as: UTF8.self), "ct": headers["content-type"] ?? ""])
        case ("PUT", "/api/v1/fs/content"):
            let p = q["path"] ?? ""
            if files[p] != nil && q["conflict"] == "error" { return err(409, "exists", "已存在") }
            files[p] = body
            return ok(["path": p, "size": body.count])
        case ("GET", "/api/v1/fs/content"):
            guard let d = files[q["path"] ?? ""] else { return err(404, "not_found", "不存在") }
            if let r = headers["range"], r.hasPrefix("bytes=0-"), let end = Int(r.dropFirst(8)) {
                let part = d.prefix(end + 1)
                return (206, ["Content-Type": "application/octet-stream", "Content-Length": String(part.count)], Data(part))
            }
            return (200, ["Content-Type": "application/octet-stream", "Content-Length": String(d.count)], d)
        case ("POST", "/api/v1/uploads"):
            let o = (try? JSONSerialization.jsonObject(with: body) as? [String: Any]) ?? [:]
            let id = "u\(uploads.count + 1)"
            uploads[id] = (o["path"] as? String ?? "", (o["size"] as? NSNumber)?.int64Value ?? 0, Data())
            return ok(["id": id, "offset": 0, "part_size": 3 * 1024 * 1024])
        case ("POST", _) where path.hasPrefix("/api/v1/uploads/") && path.hasSuffix("/complete"):
            let id = String(path.dropFirst("/api/v1/uploads/".count).dropLast("/complete".count))
            guard let u = uploads[id] else { return err(404, "not_found", "没有这个上传") }
            files[u.path] = u.data
            uploads[id] = nil
            return ok(["path": u.path, "size": u.data.count])
        case ("PUT", _) where path.hasPrefix("/api/v1/uploads/"):
            let id = String(path.dropFirst("/api/v1/uploads/".count))
            guard var u = uploads[id] else { return err(404, "not_found", "没有这个上传") }
            let off = Int64(q["offset"] ?? "") ?? -1
            if off != Int64(u.data.count) { return err(409, "offset_mismatch", "偏移不符", detail: ["offset": u.data.count]) }
            u.data.append(body)
            uploads[id] = u
            return ok(["offset": u.data.count])
        case ("DELETE", _) where path.hasPrefix("/api/v1/uploads/"):
            uploads[String(path.dropFirst("/api/v1/uploads/".count))] = nil
            return ok([:] as [String: Any])
        default:
            return err(404, "not_found", "没有这个接口：\(method) \(path)")
        }
    }
}

func tempSocketPath() -> String { "/tmp/lmdt-\(UInt32.random(in: 0...UInt32.max)).sock" }
