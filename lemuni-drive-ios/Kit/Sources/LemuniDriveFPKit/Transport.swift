import Foundation

// 本机控制通道的传输层（docs/desktop.md §4.1）：Unix socket 上的 HTTP/1.1，每个请求一条连接（Connection: close）。
// URLSession 不支持 Unix socket，所以自己写一个最小实现：请求体可以是内存数据或文件（流式发送，报告已发送字节），
// 响应体可以读进内存或流式写进文件（报告已接收字节）。全部是阻塞调用，调用方放在后台队列里执行。

/// 请求体。
public enum HTTPBody: Sendable {
    case none
    case data(Data)
    /// 从文件流式发送，长度取文件大小。
    case file(URL)
}

/// 一个 HTTP 请求。`target` 是带查询串的路径，例如 `/api/v1/fp/list?root=%2F...`。
public struct HTTPRequest: Sendable {
    public var method: String
    public var target: String
    public var headers: [(String, String)]
    public var body: HTTPBody
    /// 读写超时（秒），对每次 read / write 生效。
    public var timeout: TimeInterval

    public init(method: String, target: String, headers: [(String, String)] = [], body: HTTPBody = .none, timeout: TimeInterval = 30) {
        self.method = method
        self.target = target
        self.headers = headers
        self.body = body
        self.timeout = timeout
    }
}

/// 响应。`headers` 的键一律小写。流式写入文件时 `body` 为空。
public struct HTTPResponse: Sendable {
    public var status: Int
    public var headers: [String: String]
    public var body: Data

    public init(status: Int, headers: [String: String] = [:], body: Data = Data()) {
        self.status = status
        self.headers = headers
        self.body = body
    }
}

/// 传输过程中的回调与取消。
public struct TransferHooks {
    /// 2xx 响应体写到这个文件（覆盖）；非 2xx 的响应体仍读进内存（错误 JSON）。
    public var downloadTo: URL?
    /// 已发送的请求体字节数。
    public var onSent: ((Int64) -> Void)?
    /// 已接收的响应体字节数与总长度（未知时为 nil）。
    public var onReceived: ((Int64, Int64?) -> Void)?
    /// 返回 true 时中止传输，抛 `TransportError.cancelled`。
    public var isCancelled: (() -> Bool)?

    public init(downloadTo: URL? = nil, onSent: ((Int64) -> Void)? = nil, onReceived: ((Int64, Int64?) -> Void)? = nil,
                isCancelled: (() -> Bool)? = nil) {
        self.downloadTo = downloadTo
        self.onSent = onSent
        self.onReceived = onReceived
        self.isCancelled = isCancelled
    }
}

/// 传输层错误。
public enum TransportError: Error, Equatable, CustomStringConvertible {
    /// 连不上守护进程（socket 不存在、拒绝连接、沙盒拒绝）。
    case unreachable(path: String, errno: Int32)
    /// 读写超时。
    case timedOut
    /// 连接中途断开或响应格式错误。
    case protocolError(String)
    case cancelled
    /// 本地文件读写失败。
    case localFile(String)

    public var description: String {
        switch self {
        case let .unreachable(path, e): return "无法连接后台服务（\(path)）：\(String(cString: strerror(e)))"
        case .timedOut: return "后台服务响应超时"
        case let .protocolError(m): return "本机控制通道响应异常：\(m)"
        case .cancelled: return "已取消"
        case let .localFile(m): return "本地文件读写失败：\(m)"
        }
    }
}

/// 传输层接口：真实实现是 `UnixSocketTransport`，单元测试注入假的实现。
public protocol FPTransport: Sendable {
    func perform(_ request: HTTPRequest, hooks: TransferHooks) throws -> HTTPResponse
}

/// Unix socket 上的 HTTP/1.1 客户端。
public final class UnixSocketTransport: FPTransport {
    /// 每次请求时重新解析 socket 路径（守护进程可能后启动，或换了位置）。
    private let resolve: @Sendable () -> String

    public init(socketPath: @escaping @Sendable () -> String) {
        self.resolve = socketPath
    }

    public convenience init(socketPath: String) {
        self.init(socketPath: { socketPath })
    }

    public func perform(_ request: HTTPRequest, hooks: TransferHooks) throws -> HTTPResponse {
        let path = resolve()
        let conn = try SocketConnection(path: path, timeout: request.timeout)
        defer { conn.close() }

        // 请求头
        var bodyLength: Int64 = 0
        var fileHandle: FileHandle?
        switch request.body {
        case .none: bodyLength = 0
        case let .data(d): bodyLength = Int64(d.count)
        case let .file(url):
            do {
                let attrs = try FileManager.default.attributesOfItem(atPath: url.path)
                bodyLength = (attrs[.size] as? NSNumber)?.int64Value ?? 0
                fileHandle = try FileHandle(forReadingFrom: url)
            } catch {
                throw TransportError.localFile(error.localizedDescription)
            }
        }
        defer { try? fileHandle?.close() }

        var head = "\(request.method) \(request.target) HTTP/1.1\r\nHost: lemuni-drive\r\nConnection: close\r\nUser-Agent: LemuniDriveFileProvider\r\n"
        let hasLength = request.headers.contains { $0.0.lowercased() == "content-length" }
        if !hasLength && (bodyLength > 0 || ["POST", "PUT", "PATCH", "DELETE"].contains(request.method)) {
            head += "Content-Length: \(bodyLength)\r\n"
        }
        for (k, v) in request.headers {
            // 头部不允许换行，防止注入
            let safeK = k.replacingOccurrences(of: "\r", with: "").replacingOccurrences(of: "\n", with: "")
            let safeV = v.replacingOccurrences(of: "\r", with: "").replacingOccurrences(of: "\n", with: "")
            head += "\(safeK): \(safeV)\r\n"
        }
        head += "\r\n"
        try conn.write(Data(head.utf8))

        // 请求体
        switch request.body {
        case .none: break
        case let .data(d):
            try conn.write(d)
            hooks.onSent?(Int64(d.count))
        case .file:
            var sent: Int64 = 0
            while let fh = fileHandle {
                if hooks.isCancelled?() == true { throw TransportError.cancelled }
                let chunk: Data
                do { chunk = try fh.read(upToCount: 256 * 1024) ?? Data() } catch {
                    throw TransportError.localFile(error.localizedDescription)
                }
                if chunk.isEmpty { break }
                try conn.write(chunk)
                sent += Int64(chunk.count)
                hooks.onSent?(sent)
            }
            if sent != bodyLength { throw TransportError.localFile("文件在上传过程中被修改") }
        }

        // 响应
        let reader = ResponseReader(conn: conn)
        var status = 0
        var headers: [String: String] = [:]
        repeat {
            (status, headers) = try reader.readHead()
        } while status == 100 // 忽略 100 Continue

        let chunked = headers["transfer-encoding"]?.lowercased().contains("chunked") == true
        let length = headers["content-length"].flatMap { Int64($0.trimmingCharacters(in: .whitespaces)) }
        let noBody = request.method == "HEAD" || status == 204 || status == 304

        var sink: BodySink
        if let dst = hooks.downloadTo, (200..<300).contains(status), !noBody {
            sink = try FileSink(url: dst)
        } else {
            sink = MemorySink()
        }
        defer { sink.close() }
        if !noBody {
            var received: Int64 = 0
            let report: (Int) -> Void = { n in
                received += Int64(n)
                hooks.onReceived?(received, chunked ? nil : length)
            }
            if chunked {
                try reader.readChunked(into: &sink, cancelled: hooks.isCancelled, progress: report)
            } else if let length {
                try reader.readExactly(length, into: &sink, cancelled: hooks.isCancelled, progress: report)
            } else {
                try reader.readToEnd(into: &sink, cancelled: hooks.isCancelled, progress: report)
            }
        }
        try sink.finish()
        return HTTPResponse(status: status, headers: headers, body: (sink as? MemorySink)?.data ?? Data())
    }
}

// MARK: - socket

/// 一条 Unix socket 连接（阻塞读写，带超时）。
final class SocketConnection {
    private var fd: Int32

    init(path: String, timeout: TimeInterval) throws {
        let fd = socket(AF_UNIX, SOCK_STREAM, 0)
        guard fd >= 0 else { throw TransportError.unreachable(path: path, errno: errno) }
        var on: Int32 = 1
        setsockopt(fd, SOL_SOCKET, SO_NOSIGPIPE, &on, socklen_t(MemoryLayout<Int32>.size))
        var tv = timeval(tv_sec: Int(timeout), tv_usec: Int32((timeout - floor(timeout)) * 1_000_000))
        setsockopt(fd, SOL_SOCKET, SO_RCVTIMEO, &tv, socklen_t(MemoryLayout<timeval>.size))
        setsockopt(fd, SOL_SOCKET, SO_SNDTIMEO, &tv, socklen_t(MemoryLayout<timeval>.size))

        var addr = sockaddr_un()
        addr.sun_family = sa_family_t(AF_UNIX)
        let bytes = Array(path.utf8)
        let capacity = MemoryLayout.size(ofValue: addr.sun_path)
        guard bytes.count < capacity else {
            Darwin.close(fd)
            throw TransportError.unreachable(path: path, errno: ENAMETOOLONG)
        }
        withUnsafeMutableBytes(of: &addr.sun_path) { raw in
            raw.copyBytes(from: bytes)
            raw[bytes.count] = 0
        }
        let rc = withUnsafePointer(to: &addr) {
            $0.withMemoryRebound(to: sockaddr.self, capacity: 1) {
                connect(fd, $0, socklen_t(MemoryLayout<sockaddr_un>.size))
            }
        }
        if rc != 0 {
            let e = errno
            Darwin.close(fd)
            throw TransportError.unreachable(path: path, errno: e)
        }
        self.fd = fd
    }

    func write(_ data: Data) throws {
        try data.withUnsafeBytes { (raw: UnsafeRawBufferPointer) in
            guard var p = raw.baseAddress else { return }
            var left = raw.count
            while left > 0 {
                let n = Darwin.write(fd, p, left)
                if n < 0 {
                    if errno == EINTR { continue }
                    if errno == EAGAIN || errno == EWOULDBLOCK { throw TransportError.timedOut }
                    throw TransportError.protocolError("写入失败：\(String(cString: strerror(errno)))")
                }
                left -= n
                p += n
            }
        }
    }

    /// 读一块；0 表示对端关闭。
    func read(into buf: UnsafeMutableRawBufferPointer) throws -> Int {
        while true {
            let n = Darwin.read(fd, buf.baseAddress, buf.count)
            if n >= 0 { return n }
            if errno == EINTR { continue }
            if errno == EAGAIN || errno == EWOULDBLOCK { throw TransportError.timedOut }
            throw TransportError.protocolError("读取失败：\(String(cString: strerror(errno)))")
        }
    }

    func close() {
        if fd >= 0 {
            Darwin.close(fd)
            fd = -1
        }
    }
}

// MARK: - 响应解析

protocol BodySink {
    mutating func append(_ data: Data) throws
    mutating func finish() throws
    mutating func close()
}

struct MemorySink: BodySink {
    var data = Data()
    /// 内存里最多收 64 MB，超过说明调用方用错了（大文件应写文件）。
    mutating func append(_ d: Data) throws {
        if data.count + d.count > 64 << 20 { throw TransportError.protocolError("响应过大") }
        data.append(d)
    }
    mutating func finish() throws {}
    mutating func close() {}
}

struct FileSink: BodySink {
    let handle: FileHandle
    init(url: URL) throws {
        if !FileManager.default.createFile(atPath: url.path, contents: nil) {
            throw TransportError.localFile("无法创建 \(url.path)")
        }
        do { handle = try FileHandle(forWritingTo: url) } catch {
            throw TransportError.localFile(error.localizedDescription)
        }
    }
    mutating func append(_ d: Data) throws {
        do { try handle.write(contentsOf: d) } catch { throw TransportError.localFile(error.localizedDescription) }
    }
    mutating func finish() throws {
        do { try handle.synchronize() } catch { throw TransportError.localFile(error.localizedDescription) }
    }
    mutating func close() { try? handle.close() }
}

/// 带缓冲的响应读取器。
final class ResponseReader {
    private let conn: SocketConnection
    private var buffer = Data()
    private var eof = false

    init(conn: SocketConnection) { self.conn = conn }

    private func fill() throws -> Bool {
        if eof { return false }
        var chunk = Data(count: 64 * 1024)
        let n = try chunk.withUnsafeMutableBytes { try conn.read(into: $0) }
        if n == 0 {
            eof = true
            return false
        }
        buffer.append(chunk.prefix(n))
        return true
    }

    /// 读到 CRLF 为止的一行（不含 CRLF）。
    func readLine(limit: Int = 64 * 1024) throws -> String {
        while true {
            if let r = buffer.firstRange(of: Data([13, 10])) {
                let line = buffer[buffer.startIndex..<r.lowerBound]
                buffer.removeSubrange(buffer.startIndex..<r.upperBound)
                return String(decoding: line, as: UTF8.self)
            }
            if buffer.count > limit { throw TransportError.protocolError("响应头过长") }
            if try !fill() { throw TransportError.protocolError("连接提前关闭") }
        }
    }

    func readHead() throws -> (Int, [String: String]) {
        let statusLine = try readLine()
        let parts = statusLine.split(separator: " ", maxSplits: 2)
        guard parts.count >= 2, parts[0].hasPrefix("HTTP/1."), let status = Int(parts[1]) else {
            throw TransportError.protocolError("状态行格式错误：\(statusLine.prefix(80))")
        }
        var headers: [String: String] = [:]
        while true {
            let line = try readLine()
            if line.isEmpty { break }
            guard let colon = line.firstIndex(of: ":") else { continue }
            let k = line[..<colon].trimmingCharacters(in: .whitespaces).lowercased()
            let v = line[line.index(after: colon)...].trimmingCharacters(in: .whitespaces)
            if let old = headers[k] { headers[k] = old + ", " + v } else { headers[k] = v }
        }
        return (status, headers)
    }

    private func take(max: Int) throws -> Data? {
        if buffer.isEmpty, try !fill() { return nil }
        let n = min(max, buffer.count)
        let out = buffer.prefix(n)
        buffer.removeFirst(n)
        return Data(out)
    }

    func readExactly(_ length: Int64, into sink: inout BodySink, cancelled: (() -> Bool)?, progress: (Int) -> Void) throws {
        var left = length
        while left > 0 {
            if cancelled?() == true { throw TransportError.cancelled }
            guard let d = try take(max: Int(min(left, 1 << 20))) else {
                throw TransportError.protocolError("响应体不完整（还差 \(left) 字节）")
            }
            try sink.append(d)
            left -= Int64(d.count)
            progress(d.count)
        }
    }

    func readToEnd(into sink: inout BodySink, cancelled: (() -> Bool)?, progress: (Int) -> Void) throws {
        while let d = try take(max: 1 << 20) {
            if cancelled?() == true { throw TransportError.cancelled }
            try sink.append(d)
            progress(d.count)
        }
    }

    func readChunked(into sink: inout BodySink, cancelled: (() -> Bool)?, progress: (Int) -> Void) throws {
        while true {
            let sizeLine = try readLine()
            let hex = sizeLine.split(separator: ";", maxSplits: 1).first.map(String.init)?.trimmingCharacters(in: .whitespaces) ?? ""
            guard let size = Int64(hex, radix: 16), size >= 0 else {
                throw TransportError.protocolError("分块长度格式错误")
            }
            if size == 0 {
                // 跳过尾部头部直到空行
                while try !readLine().isEmpty {}
                return
            }
            try readExactly(size, into: &sink, cancelled: cancelled, progress: progress)
            let crlf = try readLine()
            if !crlf.isEmpty { throw TransportError.protocolError("分块结尾格式错误") }
        }
    }
}
