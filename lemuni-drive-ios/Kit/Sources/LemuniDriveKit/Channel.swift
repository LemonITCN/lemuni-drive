import Foundation

// 通道：界面与 File Provider 扩展调用内核 /api/v1（spec §15）的唯一入口。
//
// iOS 上内核以库的形式跑在进程里（spec §14.3），但同一个数据目录同一时间只能有一个内核（daemon.lock），
// App 与 File Provider 扩展是两个进程，所以有两种通道：
//   - InProcessChannel：本进程持有内核，直接调用绑定层（LMDMobileCall / OpenStream / OpenUpload / SubscribeEvents）；
//   - SocketChannel：另一个进程持有内核，经 App Group 容器里的 Unix socket（SocketServer）转过去。
// 上层一律用 KernelChannel，由 KernelCoordinator 决定当前是哪一种（见 KernelCoordinator.swift）。

public enum ChannelError: Error, Sendable, LocalizedError, Equatable {
    /// 内核没有运行，或 socket 不存在 / 拒绝连接。
    case notRunning(String)
    case pathTooLong(String)
    case timeout
    case cancelled
    case io(String)
    case badResponse(String)

    public var errorDescription: String? {
        switch self {
        case .notRunning: return KitText.t("内核没有运行", "The core is not running")
        case .pathTooLong(let p): return KitText.t("通道路径过长（Unix socket 上限 103 字节）：", "Socket path is too long (limit is 103 bytes): ") + p
        case .timeout: return KitText.t("内核响应超时", "The core timed out")
        case .cancelled: return KitText.t("已取消", "Cancelled")
        case .io(let m): return KitText.t("与内核通信失败：", "Failed to talk to the core: ") + m
        case .badResponse(let m): return KitText.t("内核返回了无法识别的响应：", "Unrecognized response from the core: ") + m
        }
    }
}

/// Kit 内部少量给人看的文字（界面层另有完整的中英文表）。
public enum KitText {
    nonisolated(unsafe) public static var english: Bool = {
        !(Locale.preferredLanguages.first ?? "en").hasPrefix("zh")
    }()
    public static func t(_ zh: String, _ en: String) -> String { english ? en : zh }
}

public enum HTTPBody: Sendable {
    case none
    case data(Data)
    /// 文件区间：从 offset 起 length 字节（length < 0 表示到文件末尾）。
    case file(URL, offset: Int64, length: Int64)

    /// 请求体长度（文件区间按当前文件大小计算）。
    public var length: Int64 {
        switch self {
        case .none: return 0
        case .data(let d): return Int64(d.count)
        case .file(let url, let offset, let length):
            let size = (try? FileManager.default.attributesOfItem(atPath: url.path)[.size] as? NSNumber)?.int64Value ?? 0
            let left = max(0, size - offset)
            return length < 0 ? left : min(length, left)
        }
    }
}

public struct HTTPResponseHead: Sendable {
    public var status: Int
    /// 头名一律小写。
    public var headers: [String: String]
    public init(status: Int, headers: [String: String]) {
        self.status = status
        self.headers = headers
    }
    public func header(_ name: String) -> String? { headers[name.lowercased()] }
}

/// 一次请求。`target` 是带查询串的完整路径，例如 `/api/v1/fs/list?path=%2F`。
public struct KernelRequest: Sendable {
    public var method: String
    public var target: String
    public var headers: [(String, String)]
    public var body: HTTPBody
    /// 读写超时（秒）：socket 通道对每次读写生效；进程内通道只用于等待内核响应头。
    public var timeout: TimeInterval

    public init(method: String, target: String, headers: [(String, String)] = [], body: HTTPBody = .none, timeout: TimeInterval = 30) {
        self.method = method
        self.target = target
        self.headers = headers
        self.body = body
        self.timeout = timeout
    }

    /// 补齐默认头：有请求体而没写 Content-Type 时按类型补上（与 UnixHTTPConnection 的行为一致）。
    public var effectiveHeaders: [(String, String)] {
        var h = headers
        let hasCT = h.contains { $0.0.lowercased() == "content-type" }
        switch body {
        case .data where !hasCT: h.append(("Content-Type", "application/json"))
        case .file where !hasCT: h.append(("Content-Type", "application/octet-stream"))
        default: break
        }
        return h
    }
}

/// 取消令牌：取消时调用登记的回调（关闭连接 / 流），可在任意线程调用。
public final class CancelToken: @unchecked Sendable {
    private let lock = NSLock()
    private var cancelled = false
    private var handlers: [() -> Void] = []

    public init() {}

    public var isCancelled: Bool {
        lock.lock()
        defer { lock.unlock() }
        return cancelled
    }

    public func cancel() {
        lock.lock()
        if cancelled { lock.unlock(); return }
        cancelled = true
        let hs = handlers
        handlers = []
        lock.unlock()
        for h in hs { h() }
    }

    /// 登记取消回调；已经取消时立即调用。
    public func onCancel(_ h: @escaping () -> Void) {
        lock.lock()
        if cancelled {
            lock.unlock()
            h()
            return
        }
        handlers.append(h)
        lock.unlock()
    }
}

/// 调用内核 /api/v1 的通道。全部是阻塞调用，调用方放在后台线程。
public protocol KernelChannel: AnyObject, Sendable {
    /// 一次请求：响应头就绪后调用 onHead，响应体按块交给 sink（返回 false 时停止读取）。
    /// 接口层的 4xx / 5xx 照常返回，只有通道本身出错才抛出（ChannelError）。
    func perform(_ req: KernelRequest, token: CancelToken, sent: ((Int64) -> Void)?,
                 onHead: ((HTTPResponseHead) throws -> Void)?, sink: (Data) throws -> Bool) throws -> HTTPResponseHead

    /// 事件流（spec §15.3）：连上后调用 onOpen，之后每条事件调用 onEvent(类型, data 的 JSON 文本)；
    /// 流结束（内核停止、令牌取消、连接断开）时返回或抛出。query 不带「?」。
    func events(query: String, token: CancelToken, onOpen: () -> Void, onEvent: (String, Data) -> Void) throws
}

public extension KernelChannel {
    /// 读完整个响应体（只用于小响应，上限 64 MiB）。
    func exchange(_ req: KernelRequest, token: CancelToken = CancelToken(), sent: ((Int64) -> Void)? = nil) throws -> (HTTPResponseHead, Data) {
        var out = Data()
        let head = try perform(req, token: token, sent: sent, onHead: nil) { chunk in
            out.append(chunk)
            if out.count > 64 * 1024 * 1024 { throw ChannelError.badResponse("response too large") }
            return true
        }
        return (head, out)
    }
}

// MARK: - socket 通道

/// 经 Unix socket 调用另一个进程里的内核（SocketServer）。
public final class SocketChannel: KernelChannel {
    public let socketPath: String
    public let userAgent: String

    public init(socketPath: String, userAgent: String = "LemuniDrive-iOS") {
        self.socketPath = socketPath
        self.userAgent = userAgent
    }

    public func perform(_ req: KernelRequest, token: CancelToken, sent: ((Int64) -> Void)?,
                        onHead: ((HTTPResponseHead) throws -> Void)?, sink: (Data) throws -> Bool) throws -> HTTPResponseHead {
        let conn = UnixHTTPConnection()
        token.onCancel { conn.cancel() }
        do {
            try conn.connect(socketPath: socketPath, timeout: req.timeout)
            defer { conn.closeSocket() }
            var hs = req.headers
            if !hs.contains(where: { $0.0.lowercased() == "user-agent" }) { hs.append(("User-Agent", userAgent)) }
            try conn.send(method: req.method, target: req.target, headers: hs, body: req.body, sent: sent)
            let head = try conn.readHead()
            try onHead?(head)
            try conn.readBody(head: head, method: req.method, sink: sink)
            return head
        } catch {
            if token.isCancelled || conn.isCancelled { throw ChannelError.cancelled }
            throw error
        }
    }

    public func events(query: String, token: CancelToken, onOpen: () -> Void, onEvent: (String, Data) -> Void) throws {
        let conn = UnixHTTPConnection()
        token.onCancel { conn.cancel() }
        defer { conn.closeSocket() }
        do {
            try conn.connect(socketPath: socketPath, timeout: 10)
            let target = "/api/v1/events" + (query.isEmpty ? "" : "?" + query)
            try conn.send(method: "GET", target: target, headers: [("Accept", "text/event-stream"), ("User-Agent", userAgent)], body: .none)
            let head = try conn.readHead()
            guard head.status == 200 else { throw ChannelError.badResponse("events \(head.status)") }
            // 服务端每 25 秒发一次保活注释
            conn.setTimeout(90)
            onOpen()
            var parser = SSEParser()
            try conn.readBody(head: head) { chunk in
                for (type, data) in parser.feed(chunk) { onEvent(type, Data(data.utf8)) }
                return !token.isCancelled
            }
        } catch {
            if token.isCancelled || conn.isCancelled { throw ChannelError.cancelled }
            throw error
        }
    }
}

// MARK: - SSE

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
                event = ""
                data = []
                continue
            }
            if line.hasPrefix(":") { continue }
            let field: String, value: String
            if let c = line.firstIndex(of: ":") {
                field = String(line[..<c])
                var v = line[line.index(after: c)...]
                if v.hasPrefix(" ") { v = v.dropFirst() }
                value = String(v)
            } else {
                field = line
                value = ""
            }
            switch field {
            case "event": event = value
            case "data": data.append(value)
            default: break
            }
        }
        return out
    }

    /// 编码一条事件（SocketServer 转发事件流用）。data 里的换行拆成多行 data:。
    public static func encode(event: String, data: String) -> Data {
        var s = "event: \(event)\n"
        for line in data.split(separator: "\n", omittingEmptySubsequences: false) { s += "data: \(line)\n" }
        s += "\n"
        return Data(s.utf8)
    }
}
