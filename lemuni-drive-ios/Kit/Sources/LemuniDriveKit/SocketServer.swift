import Foundation
#if canImport(Darwin)
import Darwin
#endif

// 持有内核的进程在 App Group 容器里监听的 Unix socket（HTTP/1.1，每个请求一条连接）。
// 另一个进程（App 或 File Provider 扩展）经 SocketChannel 连过来，请求原样交给本进程的内核：
//   - 无请求体：OpenStream，响应按原头部转发（没有 Content-Length 时用 chunked）；
//   - 请求体不超过 8 MiB：读进内存后 Call；更大的：OpenUpload 边读边写（背压由绑定层负责）；
//   - GET /api/v1/events：SubscribeEvents，重新编码成 SSE，每 25 秒发一次保活注释；
//   - 协调用的两个路径（不进内核）：GET /_lemuni/ping、POST /_lemuni/handoff（请主控尽快让出内核，见 KernelCoordinator）。
//
// 安全：socket 文件在 App Group 容器里，只有同一开发者团队、声明了同一 App Group 的 App 与扩展能访问
// （iOS 沙盒保证）；文件权限 0600。请求身份与本进程内调用相同（本机所有者），与桌面端本机控制通道一致（spec §14.1）。

public final class SocketServer: @unchecked Sendable {
    public let path: String
    private let engine: KernelEngine
    private let lock = NSLock()
    private var listenFD: Int32 = -1
    private var clients: Set<Int32> = []
    private var stopped = false
    private var active = 0
    private var lastActivity = Date()

    /// 收到 POST /_lemuni/handoff 时调用（在后台线程）。
    public var onHandoff: (@Sendable () -> Void)?
    /// /_lemuni/ping 返回的角色说明（例如 "app"、"extension"）。
    public var label: String

    /// 内存请求体上限（超过走流式上传）。
    static let memoryBodyLimit = 8 * 1024 * 1024

    public init(path: String, engine: KernelEngine, label: String) {
        self.path = path
        self.engine = engine
        self.label = label
    }

    /// 进行中的连接数与最后一次活动时间（扩展据此判断空闲后让出内核）。
    public var activity: (active: Int, last: Date) {
        lock.lock()
        defer { lock.unlock() }
        return (active, lastActivity)
    }

    /// 开始监听。调用方必须已经持有内核（持锁），因此可以安全地删除残留的 socket 文件。
    public func start() throws {
        let bytes = Array(path.utf8)
        guard bytes.count <= UnixHTTPConnection.maxSocketPath else { throw ChannelError.pathTooLong(path) }
        unlink(path)
        let s = socket(AF_UNIX, SOCK_STREAM, 0)
        guard s >= 0 else { throw ChannelError.io(String(cString: strerror(errno))) }
        var one: Int32 = 1
        setsockopt(s, SOL_SOCKET, SO_NOSIGPIPE, &one, socklen_t(MemoryLayout<Int32>.size))
        var addr = sockaddr_un()
        addr.sun_family = sa_family_t(AF_UNIX)
        withUnsafeMutableBytes(of: &addr.sun_path) { raw in
            for (i, b) in bytes.enumerated() { raw[i] = b }
            raw[bytes.count] = 0
        }
        addr.sun_len = UInt8(MemoryLayout<sockaddr_un>.size)
        let rc = withUnsafePointer(to: &addr) { p in
            p.withMemoryRebound(to: sockaddr.self, capacity: 1) { Darwin.bind(s, $0, socklen_t(MemoryLayout<sockaddr_un>.size)) }
        }
        if rc != 0 {
            let e = errno
            Darwin.close(s)
            throw ChannelError.io("bind: " + String(cString: strerror(e)))
        }
        chmod(path, 0o600)
        guard listen(s, 32) == 0 else {
            let e = errno
            Darwin.close(s)
            unlink(path)
            throw ChannelError.io("listen: " + String(cString: strerror(e)))
        }
        lock.lock()
        listenFD = s
        stopped = false
        lock.unlock()
        let t = Thread { [weak self] in self?.acceptLoop(s) }
        t.name = "LemuniDrive.socket-server"
        t.start()
    }

    /// 停止监听，断开全部连接，删除 socket 文件。
    public func stop() {
        lock.lock()
        stopped = true
        let s = listenFD
        listenFD = -1
        let cs = clients
        lock.unlock()
        if s >= 0 {
            shutdown(s, SHUT_RDWR)
            Darwin.close(s)
        }
        for c in cs { shutdown(c, SHUT_RDWR) }
        unlink(path)
    }

    private var isStopped: Bool {
        lock.lock()
        defer { lock.unlock() }
        return stopped
    }

    private func acceptLoop(_ s: Int32) {
        while !isStopped {
            let c = accept(s, nil, nil)
            if c < 0 {
                if errno == EINTR { continue }
                return
            }
            var one: Int32 = 1
            setsockopt(c, SOL_SOCKET, SO_NOSIGPIPE, &one, socklen_t(MemoryLayout<Int32>.size))
            lock.lock()
            clients.insert(c)
            active += 1
            lastActivity = Date()
            lock.unlock()
            DispatchQueue.global(qos: .userInitiated).async { [weak self] in
                guard let self else { Darwin.close(c); return }
                let conn = ServerConnection(fd: c)
                self.handle(conn)
                self.lock.lock()
                self.clients.remove(c)
                self.active -= 1
                self.lastActivity = Date()
                self.lock.unlock()
                Darwin.close(c)
            }
        }
    }

    // MARK: 请求处理

    private func handle(_ conn: ServerConnection) {
        conn.setTimeout(60)
        let req: ServerRequest
        do {
            req = try conn.readRequest()
        } catch {
            conn.writeSimple(status: 400, body: Self.errorJSON("bad_request", "\(error)"))
            return
        }
        switch (req.method, req.path) {
        case ("GET", "/_lemuni/ping"):
            let body = "{\"ok\":true,\"role\":\"\(label)\",\"pid\":\(getpid())}"
            conn.writeSimple(status: 200, body: Data(body.utf8))
            return
        case ("POST", "/_lemuni/handoff"):
            conn.writeSimple(status: 202, body: Data("{\"ok\":true}".utf8))
            onHandoff?()
            return
        default:
            break
        }
        guard req.target.hasPrefix("/api/") else {
            conn.writeSimple(status: 404, body: Self.errorJSON("not_found", "not found"))
            return
        }
        if req.method == "GET" && req.path == "/api/v1/events" {
            serveEvents(conn, query: req.query)
            return
        }
        let headers = EngineHeaders.encode(req.headers.filter { !Self.hopByHop.contains($0.0.lowercased()) })
        do {
            if req.contentLength <= 0 {
                let st = try engine.openStream(method: req.method, target: req.target, headersJSON: headers)
                defer { st.close() }
                try conn.writeStream(status: st.status, headersJSON: st.headersJSON, head: req.method == "HEAD") { try st.read(max: 1 << 20) }
            } else if req.contentLength <= Int64(Self.memoryBodyLimit) {
                let body = try conn.readBody(Int(req.contentLength))
                let r = try engine.call(method: req.method, target: req.target, headersJSON: headers, body: body)
                conn.writeFull(status: r.status, headersJSON: r.headersJSON, body: r.body)
            } else {
                let up = try engine.openUpload(method: req.method, target: req.target, headersJSON: headers, contentLength: req.contentLength)
                var left = req.contentLength
                var rejected = false
                while left > 0 {
                    let chunk = try conn.readSome(Int(min(left, 256 * 1024)))
                    if chunk.isEmpty { up.abort(); return }
                    left -= Int64(chunk.count)
                    if !rejected {
                        do { try up.write(chunk) } catch { rejected = true }
                    }
                    if rejected { break }
                }
                let r = try up.finish()
                conn.writeFull(status: r.status, headersJSON: r.headersJSON, body: r.body)
            }
        } catch {
            let notRunning = !engine.isRunning
            conn.writeSimple(status: notRunning ? 503 : 502,
                             body: Self.errorJSON(notRunning ? "unavailable" : "internal", (error as NSError).localizedDescription))
        }
    }

    private func serveEvents(_ conn: ServerConnection, query: String) {
        let ev: EngineEvents
        do { ev = try engine.subscribe(query: query) } catch {
            conn.writeSimple(status: 503, body: Self.errorJSON("unavailable", (error as NSError).localizedDescription))
            return
        }
        defer { ev.close() }
        let head = "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nCache-Control: no-cache\r\nConnection: close\r\n\r\n"
        guard conn.writeLocked(Data(head.utf8) + Data(": ok\n\n".utf8)) else { return }
        // 保活：每 25 秒一条注释；写失败（对端断开）时关闭订阅，让阻塞的 next 返回
        let keepalive = DispatchSource.makeTimerSource(queue: .global(qos: .utility))
        keepalive.schedule(deadline: .now() + 25, repeating: 25)
        keepalive.setEventHandler {
            if !conn.writeLocked(Data(": ping\n\n".utf8)) { ev.close() }
        }
        keepalive.resume()
        defer { keepalive.cancel() }
        while true {
            guard let line = try? ev.next(), !line.isEmpty else { return }
            guard let (type, data) = InProcessChannel.splitEvent(line) else { continue }
            if !conn.writeLocked(SSEParser.encode(event: type, data: String(decoding: data, as: UTF8.self))) { return }
        }
    }

    static let hopByHop: Set<String> = ["connection", "keep-alive", "transfer-encoding", "te", "upgrade", "proxy-connection", "host"]

    static func errorJSON(_ code: String, _ message: String) -> Data {
        let o: [String: Any] = ["error": ["code": code, "message": message]]
        return (try? JSONSerialization.data(withJSONObject: o)) ?? Data()
    }
}

/// 解析出的请求。
struct ServerRequest {
    var method: String
    var target: String
    var headers: [(String, String)]
    var contentLength: Int64

    var path: String { String(target.split(separator: "?", maxSplits: 1, omittingEmptySubsequences: false).first ?? "") }
    var query: String {
        let parts = target.split(separator: "?", maxSplits: 1, omittingEmptySubsequences: false)
        return parts.count > 1 ? String(parts[1]) : ""
    }
}

/// 服务端的一条连接（阻塞 I/O）。
final class ServerConnection: @unchecked Sendable {
    let fd: Int32
    private var buffer = Data()
    private let writeLock = NSLock()

    init(fd: Int32) { self.fd = fd }

    func setTimeout(_ t: TimeInterval) {
        var tv = timeval(tv_sec: Int(t), tv_usec: 0)
        setsockopt(fd, SOL_SOCKET, SO_RCVTIMEO, &tv, socklen_t(MemoryLayout<timeval>.size))
        setsockopt(fd, SOL_SOCKET, SO_SNDTIMEO, &tv, socklen_t(MemoryLayout<timeval>.size))
    }

    private func fill() throws -> Bool {
        var tmp = [UInt8](repeating: 0, count: 64 * 1024)
        while true {
            let n = tmp.withUnsafeMutableBytes { Darwin.read(fd, $0.baseAddress, $0.count) }
            if n > 0 { buffer.append(contentsOf: tmp[0..<n]); return true }
            if n == 0 { return false }
            if errno == EINTR { continue }
            if errno == EAGAIN || errno == EWOULDBLOCK { throw ChannelError.timeout }
            throw ChannelError.io(String(cString: strerror(errno)))
        }
    }

    func readRequest() throws -> ServerRequest {
        let sep = Data("\r\n\r\n".utf8)
        while true {
            if let r = buffer.range(of: sep) {
                let headData = buffer.subdata(in: buffer.startIndex..<r.lowerBound)
                buffer.removeSubrange(buffer.startIndex..<r.upperBound)
                return try Self.parse(headData)
            }
            if buffer.count > 64 * 1024 { throw ChannelError.badResponse("header too large") }
            if try !fill() { throw ChannelError.badResponse("connection closed") }
        }
    }

    static func parse(_ d: Data) throws -> ServerRequest {
        let text = String(decoding: d, as: UTF8.self)
        var lines = text.components(separatedBy: "\r\n")
        let first = lines.removeFirst().split(separator: " ")
        guard first.count == 3, first[2].hasPrefix("HTTP/1."), first[1].hasPrefix("/") else {
            throw ChannelError.badResponse("bad request line")
        }
        var headers: [(String, String)] = []
        var length: Int64 = 0
        for l in lines {
            guard let c = l.firstIndex(of: ":") else { continue }
            let k = l[..<c].trimmingCharacters(in: .whitespaces)
            let v = l[l.index(after: c)...].trimmingCharacters(in: .whitespaces)
            switch k.lowercased() {
            case "content-length":
                guard let n = Int64(v), n >= 0 else { throw ChannelError.badResponse("bad content-length") }
                length = n
            case "transfer-encoding":
                // 客户端（SocketChannel）总是给出 Content-Length，不接受 chunked 请求体
                throw ChannelError.badResponse("chunked request body is not supported")
            default:
                break
            }
            headers.append((k, v))
        }
        return ServerRequest(method: String(first[0]), target: String(first[1]), headers: headers, contentLength: length)
    }

    func readBody(_ n: Int) throws -> Data {
        while buffer.count < n {
            if try !fill() { throw ChannelError.badResponse("body truncated") }
        }
        let out = buffer.prefix(n)
        buffer.removeFirst(n)
        return Data(out)
    }

    /// 读最多 n 字节；对端关闭时返回空。
    func readSome(_ n: Int) throws -> Data {
        if buffer.isEmpty, try !fill() { return Data() }
        let k = min(n, buffer.count)
        let out = buffer.prefix(k)
        buffer.removeFirst(k)
        return Data(out)
    }

    @discardableResult
    func writeLocked(_ d: Data) -> Bool {
        writeLock.lock()
        defer { writeLock.unlock() }
        return d.withUnsafeBytes { (raw: UnsafeRawBufferPointer) -> Bool in
            guard var p = raw.baseAddress else { return true }
            var left = raw.count
            while left > 0 {
                let n = Darwin.write(fd, p, left)
                if n < 0 {
                    if errno == EINTR { continue }
                    return false
                }
                left -= n
                p = p.advanced(by: n)
            }
            return true
        }
    }

    static func reason(_ status: Int) -> String {
        switch status {
        case 200: return "OK"
        case 201: return "Created"
        case 202: return "Accepted"
        case 204: return "No Content"
        case 206: return "Partial Content"
        case 304: return "Not Modified"
        case 400: return "Bad Request"
        case 401: return "Unauthorized"
        case 403: return "Forbidden"
        case 404: return "Not Found"
        case 409: return "Conflict"
        case 416: return "Range Not Satisfiable"
        case 500: return "Internal Server Error"
        case 501: return "Not Implemented"
        case 502: return "Bad Gateway"
        case 503: return "Service Unavailable"
        default: return "Status"
        }
    }

    private func headLines(status: Int, headersJSON: String, skipLength: Bool) -> (String, Int64?) {
        var s = "HTTP/1.1 \(status) \(Self.reason(status))\r\n"
        var length: Int64?
        let h = EngineHeaders.decode(headersJSON)
        for (k, v) in h.sorted(by: { $0.key < $1.key }) {
            if SocketServer.hopByHop.contains(k) { continue }
            if k == "content-length" {
                length = Int64(v)
                if skipLength { continue }
            }
            let safe = v.replacingOccurrences(of: "\r", with: "").replacingOccurrences(of: "\n", with: "")
            s += "\(k): \(safe)\r\n"
        }
        s += "Connection: close\r\n"
        return (s, length)
    }

    func writeSimple(status: Int, body: Data) {
        let s = "HTTP/1.1 \(status) \(Self.reason(status))\r\nContent-Type: application/json\r\nContent-Length: \(body.count)\r\nConnection: close\r\n\r\n"
        writeLocked(Data(s.utf8) + body)
    }

    func writeFull(status: Int, headersJSON: String, body: Data) {
        var (s, _) = headLines(status: status, headersJSON: headersJSON, skipLength: true)
        s += "Content-Length: \(body.count)\r\n\r\n"
        writeLocked(Data(s.utf8) + body)
    }

    /// 流式响应：响应头带 Content-Length 时原样转发；否则 chunked。
    func writeStream(status: Int, headersJSON: String, head: Bool, next: () throws -> Data) throws {
        var (s, length) = headLines(status: status, headersJSON: headersJSON, skipLength: false)
        let noBody = head || status == 204 || status == 304
        let chunked = length == nil && !noBody
        if chunked { s += "Transfer-Encoding: chunked\r\n" }
        s += "\r\n"
        guard writeLocked(Data(s.utf8)) else { return }
        if noBody { return }
        while true {
            let d = try next()
            if d.isEmpty { break }
            if chunked {
                var frame = Data((String(d.count, radix: 16) + "\r\n").utf8)
                frame.append(d)
                frame.append(Data("\r\n".utf8))
                guard writeLocked(frame) else { return }
            } else {
                guard writeLocked(d) else { return }
            }
        }
        if chunked { writeLocked(Data("0\r\n\r\n".utf8)) }
    }
}
