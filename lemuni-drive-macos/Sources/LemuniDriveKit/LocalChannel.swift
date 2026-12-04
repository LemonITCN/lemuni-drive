import Foundation

// 本机控制通道（docs/desktop.md §4.1、spec §14）：<数据目录>/daemon.sock 上的 HTTP/1.1。
// URLSession 不支持 Unix socket，这里用 POSIX socket 自写最小的 HTTP/1.1 客户端：
//   - 每个请求一条连接（Connection: close），请求头 Host: lemuni-drive；
//   - 请求体可以是内存数据或文件区间（大文件流式发送，不整块读进内存）；
//   - 响应体支持 Content-Length、chunked 与「读到连接关闭」三种分帧，按块交给调用方（下载、SSE 都是流式的）。
// 身份由守护进程按 LOCAL_PEERCRED 核对（同一系统用户即本机所有者），因此不带 Cookie、不需要 CSRF。
// 这一层只依赖 Foundation 与 Darwin，界面与 File Provider 扩展共用。

public enum ChannelError: Error, Sendable, LocalizedError, Equatable {
    /// socket 不存在或拒绝连接：守护进程没有运行。
    case notRunning(String)
    case pathTooLong(String)
    case timeout
    case cancelled
    case io(String)
    case badResponse(String)

    public var errorDescription: String? {
        switch self {
        case .notRunning: return KitText.t("后台服务没有运行", "The background service is not running")
        case .pathTooLong(let p): return KitText.t("本机控制通道路径过长（Unix socket 上限 103 字节）：", "Control socket path is too long (Unix socket limit is 103 bytes): ") + p
        case .timeout: return KitText.t("后台服务响应超时", "The background service timed out")
        case .cancelled: return KitText.t("已取消", "Cancelled")
        case .io(let m): return KitText.t("与后台服务通信失败：", "Failed to talk to the background service: ") + m
        case .badResponse(let m): return KitText.t("后台服务返回了无法识别的响应：", "Unrecognized response from the background service: ") + m
        }
    }
}

/// Kit 内部少量给人看的文字（界面层另有完整的中英文表）。
public enum KitText {
    nonisolated(unsafe) public static var english = false
    public static func t(_ zh: String, _ en: String) -> String { english ? en : zh }
}

public enum HTTPBody: Sendable {
    case none
    case data(Data)
    /// 文件区间：从 offset 起 length 字节（length < 0 表示到文件末尾）。
    case file(URL, offset: Int64, length: Int64)
}

public struct HTTPResponseHead: Sendable {
    public var status: Int
    /// 头名一律小写。
    public var headers: [String: String]
    public func header(_ name: String) -> String? { headers[name.lowercased()] }
}

/// 一条 Unix socket 上的 HTTP/1.1 连接（一次请求）。阻塞式 I/O，调用方放在后台线程；cancel() 可在任意线程调用。
public final class UnixHTTPConnection: @unchecked Sendable {
    public static let maxSocketPath = 103

    private var fd: Int32 = -1
    private let lock = NSLock()
    private var cancelled = false
    private var buffer = Data()
    private var eof = false

    public init() {}

    deinit { closeSocket() }

    public func connect(socketPath: String, timeout: TimeInterval) throws {
        let bytes = Array(socketPath.utf8)
        guard bytes.count <= Self.maxSocketPath else { throw ChannelError.pathTooLong(socketPath) }
        let s = socket(AF_UNIX, SOCK_STREAM, 0)
        guard s >= 0 else { throw ChannelError.io(String(cString: strerror(errno))) }
        var one: Int32 = 1
        setsockopt(s, SOL_SOCKET, SO_NOSIGPIPE, &one, socklen_t(MemoryLayout<Int32>.size))
        setTimeout(s, timeout)
        var addr = sockaddr_un()
        addr.sun_family = sa_family_t(AF_UNIX)
        withUnsafeMutableBytes(of: &addr.sun_path) { raw in
            for (i, b) in bytes.enumerated() { raw[i] = b }
            raw[bytes.count] = 0
        }
        addr.sun_len = UInt8(MemoryLayout<sockaddr_un>.size)
        let rc = withUnsafePointer(to: &addr) { p in
            p.withMemoryRebound(to: sockaddr.self, capacity: 1) { Darwin.connect(s, $0, socklen_t(MemoryLayout<sockaddr_un>.size)) }
        }
        if rc != 0 {
            let e = errno
            Darwin.close(s)
            if e == ENOENT || e == ECONNREFUSED || e == ENOTDIR { throw ChannelError.notRunning(socketPath) }
            throw ChannelError.io(String(cString: strerror(e)))
        }
        lock.lock()
        if cancelled { lock.unlock(); Darwin.close(s); throw ChannelError.cancelled }
        fd = s
        lock.unlock()
    }

    private func setTimeout(_ s: Int32, _ timeout: TimeInterval) {
        var tv = timeval(tv_sec: Int(timeout), tv_usec: Int32((timeout - floor(timeout)) * 1_000_000))
        setsockopt(s, SOL_SOCKET, SO_RCVTIMEO, &tv, socklen_t(MemoryLayout<timeval>.size))
        setsockopt(s, SOL_SOCKET, SO_SNDTIMEO, &tv, socklen_t(MemoryLayout<timeval>.size))
    }

    /// 修改读写超时（SSE 长连接用较长的超时，守护进程每 25 秒发一次保活注释）。
    public func setTimeout(_ timeout: TimeInterval) {
        lock.lock(); let s = fd; lock.unlock()
        if s >= 0 { setTimeout(s, timeout) }
    }

    public func cancel() {
        lock.lock()
        cancelled = true
        let s = fd
        lock.unlock()
        if s >= 0 { shutdown(s, SHUT_RDWR) }
    }

    public var isCancelled: Bool { lock.lock(); defer { lock.unlock() }; return cancelled }

    public func closeSocket() {
        lock.lock()
        let s = fd
        fd = -1
        lock.unlock()
        if s >= 0 { Darwin.close(s) }
    }

    // MARK: 写

    private func writeAll(_ data: Data) throws {
        try data.withUnsafeBytes { (raw: UnsafeRawBufferPointer) in
            guard var p = raw.baseAddress else { return }
            var left = raw.count
            while left > 0 {
                if isCancelled { throw ChannelError.cancelled }
                let n = Darwin.write(fd, p, left)
                if n < 0 {
                    if errno == EINTR { continue }
                    if errno == EAGAIN || errno == EWOULDBLOCK { throw ChannelError.timeout }
                    throw isCancelled ? ChannelError.cancelled : ChannelError.io(String(cString: strerror(errno)))
                }
                left -= n
                p = p.advanced(by: n)
            }
        }
    }

    /// 发送请求（请求头 + 请求体）。sent 回调报告已发送的请求体字节数。
    public func send(method: String, target: String, headers: [(String, String)], body: HTTPBody,
                     sent: (@Sendable (Int64) -> Void)? = nil) throws {
        var head = "\(method) \(target) HTTP/1.1\r\nHost: lemuni-drive\r\nConnection: close\r\n"
        var hasCT = false
        for (k, v) in headers {
            if k.lowercased() == "content-type" { hasCT = true }
            head += "\(k): \(v)\r\n"
        }
        switch body {
        case .none:
            if method != "GET" && method != "HEAD" { head += "Content-Length: 0\r\n" }
            head += "\r\n"
            try writeAll(Data(head.utf8))
        case .data(let d):
            if !hasCT { head += "Content-Type: application/json\r\n" }
            head += "Content-Length: \(d.count)\r\n\r\n"
            try writeAll(Data(head.utf8))
            try writeAll(d)
            sent?(Int64(d.count))
        case .file(let url, let offset, let length):
            let fh = try FileHandle(forReadingFrom: url)
            defer { try? fh.close() }
            let size = Int64((try? fh.seekToEnd()) ?? 0)
            let len = length < 0 ? max(0, size - offset) : min(length, max(0, size - offset))
            try fh.seek(toOffset: UInt64(offset))
            if !hasCT { head += "Content-Type: application/octet-stream\r\n" }
            head += "Content-Length: \(len)\r\n\r\n"
            try writeAll(Data(head.utf8))
            var done: Int64 = 0
            while done < len {
                let want = Int(min(Int64(256 * 1024), len - done))
                guard let chunk = try fh.read(upToCount: want), !chunk.isEmpty else {
                    throw ChannelError.io(KitText.t("读取本机文件时文件变短了", "The local file shrank while reading"))
                }
                try writeAll(chunk)
                done += Int64(chunk.count)
                sent?(done)
            }
        }
    }

    // MARK: 读

    private func fill() throws -> Bool {
        if eof { return false }
        var tmp = [UInt8](repeating: 0, count: 64 * 1024)
        while true {
            let n = tmp.withUnsafeMutableBytes { Darwin.read(fd, $0.baseAddress, $0.count) }
            if n > 0 { buffer.append(contentsOf: tmp[0..<n]); return true }
            if n == 0 { eof = true; return false }
            if errno == EINTR { continue }
            if isCancelled { throw ChannelError.cancelled }
            if errno == EAGAIN || errno == EWOULDBLOCK { throw ChannelError.timeout }
            throw ChannelError.io(String(cString: strerror(errno)))
        }
    }

    public func readHead() throws -> HTTPResponseHead {
        let sep = Data("\r\n\r\n".utf8)
        while true {
            if let r = buffer.range(of: sep) {
                let headData = buffer.subdata(in: buffer.startIndex..<r.lowerBound)
                buffer.removeSubrange(buffer.startIndex..<r.upperBound)
                return try Self.parseHead(headData)
            }
            if buffer.count > 64 * 1024 { throw ChannelError.badResponse("header too large") }
            if try !fill() { throw isCancelled ? ChannelError.cancelled : ChannelError.badResponse("connection closed before response") }
        }
    }

    static func parseHead(_ d: Data) throws -> HTTPResponseHead {
        let text = String(decoding: d, as: UTF8.self)
        var lines = text.components(separatedBy: "\r\n")
        guard !lines.isEmpty else { throw ChannelError.badResponse("empty") }
        let status = lines.removeFirst().split(separator: " ")
        guard status.count >= 2, status[0].hasPrefix("HTTP/1."), let code = Int(status[1]) else {
            throw ChannelError.badResponse(String(text.prefix(80)))
        }
        var h: [String: String] = [:]
        for l in lines {
            guard let c = l.firstIndex(of: ":") else { continue }
            let k = l[..<c].trimmingCharacters(in: .whitespaces).lowercased()
            let v = l[l.index(after: c)...].trimmingCharacters(in: .whitespaces)
            h[k] = h[k].map { $0 + ", " + v } ?? v
        }
        return HTTPResponseHead(status: code, headers: h)
    }

    /// 按响应头的分帧方式读响应体，每块交给 sink；sink 返回 false 时停止读取。
    public func readBody(head: HTTPResponseHead, method: String = "GET", sink: (Data) throws -> Bool) throws {
        if method == "HEAD" || head.status == 204 || head.status == 304 || (100..<200).contains(head.status) { return }
        if head.header("transfer-encoding")?.lowercased().contains("chunked") == true {
            var dec = ChunkedDecoder()
            while true {
                if !buffer.isEmpty {
                    let chunk = buffer
                    buffer.removeAll(keepingCapacity: true)
                    let (payload, done) = try dec.feed(chunk)
                    if !payload.isEmpty, try !sink(payload) { return }
                    if done { return }
                }
                if try !fill() { throw ChannelError.badResponse("chunked body truncated") }
            }
        } else if let cl = head.header("content-length"), let total = Int64(cl) {
            var left = total
            while left > 0 {
                if buffer.isEmpty, try !fill() { throw ChannelError.badResponse("body truncated") }
                let take = Int(min(Int64(buffer.count), left))
                let part = buffer.prefix(take)
                buffer.removeFirst(take)
                left -= Int64(take)
                if try !sink(Data(part)) { return }
            }
        } else {
            while true {
                if !buffer.isEmpty {
                    let part = buffer
                    buffer.removeAll(keepingCapacity: true)
                    if try !sink(part) { return }
                }
                if try !fill() { return }
            }
        }
    }
}

/// chunked 传输编码的增量解码器（单独成类型便于单元测试）。
public struct ChunkedDecoder: Sendable {
    private enum State: Sendable { case size, data(Int), dataCRLF, trailer, done }
    private var state: State = .size
    private var pending = Data()

    public init() {}

    /// 喂入原始字节，返回解出的负载与是否已结束。
    public mutating func feed(_ input: Data) throws -> (Data, Bool) {
        pending.append(input)
        var out = Data()
        loop: while true {
            switch state {
            case .done:
                break loop
            case .size:
                guard let r = pending.range(of: Data("\r\n".utf8)) else { break loop }
                let line = String(decoding: pending[pending.startIndex..<r.lowerBound], as: UTF8.self)
                pending.removeSubrange(pending.startIndex..<r.upperBound)
                let hex = line.split(separator: ";").first.map(String.init)?.trimmingCharacters(in: .whitespaces) ?? ""
                guard let n = Int(hex, radix: 16), n >= 0 else { throw ChannelError.badResponse("bad chunk size") }
                state = n == 0 ? .trailer : .data(n)
            case .data(let n):
                if pending.isEmpty { break loop }
                let take = min(n, pending.count)
                out.append(pending.prefix(take))
                pending.removeFirst(take)
                state = take == n ? .dataCRLF : .data(n - take)
            case .dataCRLF:
                guard pending.count >= 2 else { break loop }
                pending.removeFirst(2)
                state = .size
            case .trailer:
                guard let r = pending.range(of: Data("\r\n".utf8)) else { break loop }
                let empty = r.lowerBound == pending.startIndex
                pending.removeSubrange(pending.startIndex..<r.upperBound)
                if empty { state = .done }
            }
        }
        if case .done = state { return (out, true) }
        return (out, false)
    }
}
