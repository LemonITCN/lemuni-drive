import Foundation

/// 接口错误（spec §15）：{"error": {"code", "message", "detail"}}。message 已是给人看的话，界面直接显示。
public struct APIError: Error, Sendable, LocalizedError {
    public var status: Int
    public var code: String
    public var message: String
    public var detail: JSON

    public init(status: Int, code: String, message: String, detail: JSON = .null) {
        self.status = status
        self.code = code
        self.message = message
        self.detail = detail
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

/// 接口客户端（spec §15，复制自 lemuni-drive-macos 的 LemuniClient，底层换成 KernelChannel）。
/// 线程安全；全部调用 async，阻塞 I/O 在后台线程。
/// prefix 默认 /api/v1；「管理服务器」模式用 proxied(remote:) 得到经 /remotes/{id}/proxy 转发的客户端（spec §11）。
public final class LemuniClient: Sendable {
    public let channel: KernelChannel
    public let prefix: String

    public init(channel: KernelChannel, prefix: String = "/api/v1") {
        self.channel = channel
        self.prefix = prefix
    }

    public func proxied(remote id: Int64) -> LemuniClient {
        LemuniClient(channel: channel, prefix: "/api/v1/remotes/\(id)/proxy")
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
    public func post(_ path: String, _ body: JSON = [:], query: [String: String?] = [:], headers: [(String, String)] = [],
                     timeout: TimeInterval = 30) async throws -> JSON {
        try await call("POST", path, query: query, body: body, headers: headers, timeout: timeout)
    }
    public func patch(_ path: String, _ body: JSON) async throws -> JSON { try await call("PATCH", path, body: body) }
    public func put(_ path: String, _ body: JSON) async throws -> JSON { try await call("PUT", path, body: body) }
    public func delete(_ path: String, _ query: [String: String?] = [:]) async throws -> JSON { try await call("DELETE", path, query: query) }

    public static func decode(_ head: HTTPResponseHead, _ data: Data) throws -> JSON {
        let j = (try? JSON.parse(data)) ?? .null
        if (200..<300).contains(head.status) { return j }
        let e = j["error"]
        let text = String(decoding: data.prefix(300), as: UTF8.self)
        throw APIError(status: head.status, code: e["code"].str, message: e["message"].string ?? (e.isNull ? text : ""), detail: e["detail"])
    }

    /// 底层：一次请求，读完整响应体（只用于小响应）。
    public func raw(_ method: String, _ target: String, headers: [(String, String)] = [], body: HTTPBody = .none,
                    timeout: TimeInterval = 30, sent: (@Sendable (Int64) -> Void)? = nil) async throws -> (HTTPResponseHead, Data) {
        let out = DataBox()
        let head = try await stream(method, target, headers: headers, body: body, timeout: timeout, sent: sent) { chunk in
            out.data.append(chunk)
            if out.data.count > 64 * 1024 * 1024 { throw ChannelError.badResponse("response too large") }
            return true
        }
        return (head, out.data)
    }

    /// 底层：一次请求，响应体按块交给 sink（在后台线程调用）。支持 Task 取消。
    public func stream(_ method: String, _ target: String, headers: [(String, String)] = [], body: HTTPBody = .none,
                       timeout: TimeInterval = 30, sent: (@Sendable (Int64) -> Void)? = nil,
                       onHead: (@Sendable (HTTPResponseHead) throws -> Void)? = nil,
                       sink: @escaping @Sendable (Data) throws -> Bool) async throws -> HTTPResponseHead {
        let token = CancelToken()
        let channel = self.channel
        var hs = headers
        if !hs.contains(where: { $0.0.lowercased() == "accept" }) { hs.append(("Accept", "application/json")) }
        let req = KernelRequest(method: method, target: target, headers: hs, body: body, timeout: timeout)
        return try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { (cont: CheckedContinuation<HTTPResponseHead, Error>) in
                DispatchQueue.global(qos: .userInitiated).async {
                    do {
                        let head = try channel.perform(req, token: token, sent: sent, onHead: onHead, sink: sink)
                        cont.resume(returning: head)
                    } catch {
                        cont.resume(throwing: token.isCancelled ? ChannelError.cancelled : error)
                    }
                }
            }
        } onCancel: {
            token.cancel()
        }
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

    /// 下载统一路径的文件到本机文件（流式写入，不整块进内存）。失败时删除半截文件。
    public func download(path: String, to file: URL, progress: ProgressHandler? = nil) async throws {
        FileManager.default.createFile(atPath: file.path, contents: nil)
        let fh = try FileHandle(forWritingTo: file)
        let state = DownloadState()
        do {
            let head = try await stream("GET", target("/fs/content", ["path": path]), headers: [("Accept", "*/*")], timeout: 120, onHead: { h in
                state.ok = (200..<300).contains(h.status)
                state.total = Int64(h.header("content-length") ?? "") ?? -1
            }, sink: { chunk in
                if !state.ok { state.errBody.append(chunk); return true }
                try fh.write(contentsOf: chunk)
                state.done += Int64(chunk.count)
                progress?(state.done, state.total)
                return true
            })
            try? fh.close()
            if !state.ok {
                try? FileManager.default.removeItem(at: file)
                _ = try Self.decode(head, state.errBody)
            }
        } catch {
            try? fh.close()
            try? FileManager.default.removeItem(at: file)
            throw error
        }
    }

    /// 读文件开头（文本预览）。
    public func readPrefix(path: String, maxBytes: Int) async throws -> Data {
        let out = DataBox()
        let head = try await stream("GET", target("/fs/content", ["path": path]),
                                    headers: [("Range", "bytes=0-\(maxBytes - 1)"), ("Accept", "*/*")]) { chunk in
            out.data.append(chunk)
            return out.data.count < maxBytes + 1
        }
        if !(200..<300).contains(head.status) { _ = try Self.decode(head, out.data) }
        return out.data.prefix(maxBytes)
    }
}

/// 回调里累积数据用的盒子（回调在同一个后台线程上顺序调用）。
final class DataBox: @unchecked Sendable {
    var data = Data()
}

final class DownloadState: @unchecked Sendable {
    var ok = true
    var total: Int64 = -1
    var done: Int64 = 0
    var errBody = Data()
}

// MARK: - 事件流长连接

/// 事件流（spec §15.3）：断开后每 2 秒重连。回调在后台线程。
public final class EventStream: @unchecked Sendable {
    private let channel: KernelChannel
    private let lock = NSLock()
    private var running = false
    private var token: CancelToken?
    private let onEvent: @Sendable (String, JSON) -> Void
    private let onState: @Sendable (Bool) -> Void

    public init(channel: KernelChannel, onEvent: @escaping @Sendable (String, JSON) -> Void, onState: @escaping @Sendable (Bool) -> Void) {
        self.channel = channel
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
        let t = token
        lock.unlock()
        t?.cancel()
    }

    private var isRunning: Bool {
        lock.lock()
        defer { lock.unlock() }
        return running
    }

    private func loop() {
        while isRunning {
            let t = CancelToken()
            lock.lock()
            token = t
            lock.unlock()
            var connected = false
            do {
                try channel.events(query: "", token: t, onOpen: {
                    connected = true
                    self.onState(true)
                }, onEvent: { type, data in
                    self.onEvent(type, (try? JSON.parse(data)) ?? .null)
                })
            } catch {}
            if connected { onState(false) }
            var waited = 0.0
            while isRunning && waited < 2 {
                Thread.sleep(forTimeInterval: 0.2)
                waited += 0.2
            }
        }
    }
}
