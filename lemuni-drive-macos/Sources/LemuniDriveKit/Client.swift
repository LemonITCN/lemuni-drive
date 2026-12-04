import Foundation

/// 接口错误（spec §15）：{"error": {"code", "message", "detail"}}。message 已是给人看的话，界面直接显示。
public struct APIError: Error, Sendable, LocalizedError {
    public var status: Int
    public var code: String
    public var message: String
    public var detail: JSON

    public init(status: Int, code: String, message: String, detail: JSON = .null) {
        self.status = status; self.code = code; self.message = message; self.detail = detail
    }

    public var errorDescription: String? {
        if !message.isEmpty { return message }
        switch code {
        case "reauth_required": return KitText.t("需要重新验证身份", "Please verify your identity again")
        case "not_found": return KitText.t("不存在", "Not found")
        case "forbidden": return KitText.t("没有权限", "Permission denied")
        default: return code.isEmpty ? "HTTP \(status)" : code
        }
    }
}

/// 进度回调：(已完成字节, 总字节；未知为 -1)。
public typealias ProgressHandler = @Sendable (Int64, Int64) -> Void

/// 守护进程接口客户端（spec §15）。线程安全；全部调用 async，阻塞 I/O 在后台线程。
/// prefix 默认 /api/v1；「管理服务器」模式用 proxied(remote:) 得到经 /remotes/{id}/proxy 转发的客户端（spec §11）。
public final class LemuniClient: Sendable {
    public let socketPath: String
    public let prefix: String
    public let userAgent: String

    public init(socketPath: String, prefix: String = "/api/v1", userAgent: String = "LemuniDrive-macOS") {
        self.socketPath = socketPath
        self.prefix = prefix
        self.userAgent = userAgent
    }

    public func proxied(remote id: Int64) -> LemuniClient {
        LemuniClient(socketPath: socketPath, prefix: "/api/v1/remotes/\(id)/proxy", userAgent: userAgent)
    }

    /// 查询串编码：只保留非保留字符与「/」（路径参数读起来清楚），其余百分号编码。
    public static func encode(_ s: String) -> String {
        var allowed = CharacterSet.alphanumerics.intersection(CharacterSet(charactersIn: Unicode.Scalar(0)...Unicode.Scalar(127)))
        allowed.insert(charactersIn: "-._~/")
        return s.addingPercentEncoding(withAllowedCharacters: allowed) ?? s
    }

    public func target(_ path: String, _ query: [String: String?] = [:]) -> String {
        var t = prefix + path
        let q = query.compactMap { k, v in v.map { (k, $0) } }.sorted { $0.0 < $1.0 }
        if !q.isEmpty { t += "?" + q.map { "\(Self.encode($0.0))=\(Self.encode($0.1))" }.joined(separator: "&") }
        return t
    }

    // MARK: 通用调用

    /// 发请求并读完整个响应体；2xx 返回 JSON，否则抛 APIError。
    public func call(_ method: String, _ path: String, query: [String: String?] = [:], body: JSON? = nil,
                     headers: [(String, String)] = [], timeout: TimeInterval = 30) async throws -> JSON {
        let b: HTTPBody = body.map { .data($0.data()) } ?? (method == "GET" || method == "DELETE" ? .none : .data(Data("{}".utf8)))
        let (head, data) = try await raw(method, target(path, query), headers: headers, body: b, timeout: timeout)
        return try Self.decode(head, data)
    }

    public func get(_ path: String, _ query: [String: String?] = [:], timeout: TimeInterval = 30) async throws -> JSON {
        try await call("GET", path, query: query, timeout: timeout)
    }
    public func post(_ path: String, _ body: JSON = [:], query: [String: String?] = [:], timeout: TimeInterval = 30) async throws -> JSON {
        try await call("POST", path, query: query, body: body, timeout: timeout)
    }
    public func patch(_ path: String, _ body: JSON) async throws -> JSON { try await call("PATCH", path, body: body) }
    public func put(_ path: String, _ body: JSON) async throws -> JSON { try await call("PUT", path, body: body) }
    public func delete(_ path: String, _ query: [String: String?] = [:]) async throws -> JSON { try await call("DELETE", path, query: query) }

    static func decode(_ head: HTTPResponseHead, _ data: Data) throws -> JSON {
        let j = (try? JSON.parse(data)) ?? .null
        if (200..<300).contains(head.status) { return j }
        let e = j["error"]
        let text = String(decoding: data.prefix(300), as: UTF8.self)
        throw APIError(status: head.status, code: e["code"].str, message: e["message"].string ?? (e.isNull ? text : ""), detail: e["detail"])
    }

    /// 底层：一次请求，读完整响应体（只用于小响应）。
    public func raw(_ method: String, _ target: String, headers: [(String, String)] = [], body: HTTPBody = .none,
                    timeout: TimeInterval = 30, sent: (@Sendable (Int64) -> Void)? = nil) async throws -> (HTTPResponseHead, Data) {
        var out = Data()
        let head = try await stream(method, target, headers: headers, body: body, timeout: timeout, sent: sent) { chunk in
            out.append(chunk)
            if out.count > 64 * 1024 * 1024 { throw ChannelError.badResponse("response too large") }
            return true
        }
        return (head, out)
    }

    /// 底层：一次请求，响应体按块交给 sink（在后台线程调用）。支持 Task 取消。
    public func stream(_ method: String, _ target: String, headers: [(String, String)] = [], body: HTTPBody = .none,
                       timeout: TimeInterval = 30, sent: (@Sendable (Int64) -> Void)? = nil,
                       onHead: (@Sendable (HTTPResponseHead) throws -> Void)? = nil,
                       sink: @escaping (Data) throws -> Bool) async throws -> HTTPResponseHead {
        let conn = UnixHTTPConnection()
        let path = socketPath
        let ua = userAgent
        nonisolated(unsafe) let sinkBox = sink
        return try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { (cont: CheckedContinuation<HTTPResponseHead, Error>) in
                DispatchQueue.global(qos: .userInitiated).async {
                    do {
                        try conn.connect(socketPath: path, timeout: timeout)
                        defer { conn.closeSocket() }
                        let hs = Self.requestHeaders(headers, userAgent: ua)
                        try conn.send(method: method, target: target, headers: hs, body: body, sent: sent)
                        let head = try conn.readHead()
                        try onHead?(head)
                        if (200..<300).contains(head.status) {
                            try conn.readBody(head: head, method: method, sink: sinkBox)
                        } else {
                            // 错误响应体总是读进来交给 sink，由上层解析成 APIError
                            try conn.readBody(head: head, method: method, sink: sinkBox)
                        }
                        cont.resume(returning: head)
                    } catch {
                        cont.resume(throwing: conn.isCancelled ? ChannelError.cancelled : error)
                    }
                }
            }
        } onCancel: {
            conn.cancel()
        }
    }

    /// 每个请求都带的请求头：User-Agent、默认 Accept，以及客户端能力 X-Lemuni-Client-Caps: webview
    /// （本客户端能内嵌官方登录页；/login/start、/login/poll 据此下发 webview 步骤，经 /remotes/{id}/proxy 时守护进程原样转发给服务器，
    /// docs/drivers.md §3.1）。
    public static func requestHeaders(_ headers: [(String, String)], userAgent: String) -> [(String, String)] {
        var hs = headers
        hs.append(("User-Agent", userAgent))
        if !hs.contains(where: { $0.0.lowercased() == "accept" }) { hs.append(("Accept", "application/json")) }
        if !hs.contains(where: { $0.0.lowercased() == WebLogin.clientCapsHeader.lowercased() }) {
            hs.append((WebLogin.clientCapsHeader, WebLogin.clientCaps))
        }
        return hs
    }

    // MARK: 文件内容

    /// 上传本机文件到统一路径（PUT /fs/content，流式发送）。conflict：error / overwrite / skip / rename。
    public func upload(file: URL, to path: String, conflict: String = "error", modTime: Date? = nil,
                       progress: ProgressHandler? = nil) async throws -> JSON {
        var q: [String: String?] = ["path": path, "conflict": conflict]
        if let m = modTime { q["mod_time"] = JSONDate.format(m) }
        let size = (try? FileManager.default.attributesOfItem(atPath: file.path)[.size] as? NSNumber)?.int64Value ?? -1
        let (head, data) = try await raw("PUT", target("/fs/content", q), body: .file(file, offset: 0, length: -1),
                                         timeout: 120, sent: { n in progress?(n, size) })
        return try Self.decode(head, data)
    }

    /// 断点续传上传（POST /uploads → PUT /uploads/{id}?offset= 分段 → complete），大文件用。
    public func resumableUpload(file: URL, to path: String, conflict: String = "error", modTime: Date? = nil,
                                partSize: Int64 = 16 * 1024 * 1024, progress: ProgressHandler? = nil) async throws -> JSON {
        let size = (try FileManager.default.attributesOfItem(atPath: file.path)[.size] as? NSNumber)?.int64Value ?? 0
        var body: JSON = ["path": JSON(path), "size": JSON(size), "conflict": JSON(conflict)]
        if let m = modTime { body["mod_time"] = JSON(JSONDate.format(m)) }
        let s = try await post("/uploads", body)
        let id = s["id"].str
        var offset = s["offset"].int64
        let part = s["part_size"].int64 > 0 ? s["part_size"].int64 : partSize
        do {
            while offset < size {
                try Task.checkCancellation()
                let len = min(part, size - offset)
                let base = offset
                let (head, data) = try await raw("PUT", target("/uploads/\(Self.encode(id))", ["offset": String(offset)]),
                                                 body: .file(file, offset: offset, length: len), timeout: 300,
                                                 sent: { n in progress?(base + n, size) })
                if !(200..<300).contains(head.status) {
                    // 偏移不符时按服务端已接收的字节数继续（spec §15.1 /uploads/{id}，detail.offset）
                    let e = ((try? JSON.parse(data)) ?? .null)["error"]
                    if !e["detail"]["offset"].isNull, e["detail"]["offset"].int64 != base {
                        offset = e["detail"]["offset"].int64
                        continue
                    }
                    _ = try Self.decode(head, data)
                }
                let r = (try? JSON.parse(data)) ?? .null
                offset = r["offset"].isNull ? offset + len : r["offset"].int64
            }
            return try await post("/uploads/\(Self.encode(id))/complete", [:], timeout: 600)
        } catch {
            if error is CancellationError || (error as? ChannelError) == .cancelled {
                _ = try? await delete("/uploads/\(Self.encode(id))")
            }
            throw error
        }
    }

    /// 下载统一路径的文件到本机文件（流式写入，不整块进内存）。
    public func download(path: String, to file: URL, progress: ProgressHandler? = nil) async throws {
        FileManager.default.createFile(atPath: file.path, contents: nil)
        let fh = try FileHandle(forWritingTo: file)
        defer { try? fh.close() }
        nonisolated(unsafe) var total: Int64 = -1
        nonisolated(unsafe) var done: Int64 = 0
        nonisolated(unsafe) var errBody = Data()
        nonisolated(unsafe) var ok = true
        let head = try await stream("GET", target("/fs/content", ["path": path]), headers: [("Accept", "*/*")], timeout: 120, onHead: { h in
            ok = (200..<300).contains(h.status)
            total = Int64(h.header("content-length") ?? "") ?? -1
        }, sink: { chunk in
            if !ok { errBody.append(chunk); return true }
            try fh.write(contentsOf: chunk)
            done += Int64(chunk.count)
            progress?(done, total)
            return true
        })
        if !ok {
            try? FileManager.default.removeItem(at: file)
            _ = try Self.decode(head, errBody)
        }
    }

    /// 读文件开头（文本预览）。
    public func readPrefix(path: String, maxBytes: Int) async throws -> Data {
        nonisolated(unsafe) var out = Data()
        let head = try await stream("GET", target("/fs/content", ["path": path]),
                                    headers: [("Range", "bytes=0-\(maxBytes - 1)"), ("Accept", "*/*")]) { chunk in
            out.append(chunk)
            return out.count < maxBytes + 1
        }
        if !(200..<300).contains(head.status) { _ = try Self.decode(head, out) }
        return out.prefix(maxBytes)
    }
}

// MARK: - 事件流（SSE，spec §15.3）

/// SSE 增量解析：按空行分帧，event: 类型，data: 可多行，: 开头的是注释（保活）。
public struct SSEParser: Sendable {
    private var pending = Data()
    private var event = ""
    private var data: [String] = []

    public init() {}

    /// 按字节找换行（多字节 UTF-8 字符可能被拆在两块里，不能先转字符串）。
    public mutating func feed(_ chunk: Data) -> [(String, String)] {
        pending.append(chunk)
        var out: [(String, String)] = []
        while let nl = pending.firstIndex(of: 0x0A) {
            var lineData = pending[pending.startIndex..<nl]
            pending.removeSubrange(pending.startIndex...nl)
            if lineData.last == 0x0D { lineData = lineData.dropLast() }
            let line = String(decoding: lineData, as: UTF8.self)
            if line.isEmpty {
                if !data.isEmpty || !event.isEmpty { out.append((event.isEmpty ? "message" : event, data.joined(separator: "\n"))) }
                event = ""; data = []
                continue
            }
            if line.hasPrefix(":") { continue }
            let field: String, value: String
            if let c = line.firstIndex(of: ":") {
                field = String(line[..<c])
                var v = line[line.index(after: c)...]
                if v.hasPrefix(" ") { v = v.dropFirst() }
                value = String(v)
            } else { field = line; value = "" }
            switch field {
            case "event": event = value
            case "data": data.append(value)
            default: break
            }
        }
        return out
    }
}

/// 事件流长连接：断开后每 2 秒重连（docs/desktop.md §3「断线」）。回调在后台线程。
public final class EventStream: @unchecked Sendable {
    private let client: LemuniClient
    private let lock = NSLock()
    private var running = false
    private var conn: UnixHTTPConnection?
    private let onEvent: @Sendable (String, JSON) -> Void
    private let onState: @Sendable (Bool) -> Void

    public init(client: LemuniClient, onEvent: @escaping @Sendable (String, JSON) -> Void, onState: @escaping @Sendable (Bool) -> Void) {
        self.client = client
        self.onEvent = onEvent
        self.onState = onState
    }

    public func start() {
        lock.lock()
        if running { lock.unlock(); return }
        running = true
        lock.unlock()
        let t = Thread { [weak self] in self?.loop() }
        t.name = "LemuniDrive.events"
        t.start()
    }

    public func stop() {
        lock.lock()
        running = false
        let c = conn
        lock.unlock()
        c?.cancel()
    }

    private var isRunning: Bool { lock.lock(); defer { lock.unlock() }; return running }

    private func loop() {
        while isRunning {
            let c = UnixHTTPConnection()
            lock.lock(); conn = c; lock.unlock()
            var connected = false
            do {
                try c.connect(socketPath: client.socketPath, timeout: 10)
                try c.send(method: "GET", target: client.target("/events"), headers: [("Accept", "text/event-stream"), ("User-Agent", client.userAgent)], body: .none)
                let head = try c.readHead()
                guard head.status == 200 else { throw ChannelError.badResponse("events \(head.status)") }
                c.setTimeout(90)
                connected = true
                onState(true)
                var parser = SSEParser()
                try c.readBody(head: head) { chunk in
                    for (type, data) in parser.feed(chunk) {
                        self.onEvent(type, JSON.parse(data))
                    }
                    return self.isRunning
                }
            } catch {}
            c.closeSocket()
            if connected || isRunning { onState(false) }
            var waited = 0.0
            while isRunning && waited < 2 { Thread.sleep(forTimeInterval: 0.2); waited += 0.2 }
        }
    }
}
