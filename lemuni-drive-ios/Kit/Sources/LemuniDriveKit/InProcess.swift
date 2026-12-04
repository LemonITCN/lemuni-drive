import Foundation

// 进程内内核（spec §14.3）。KernelEngine 把绑定层（gomobile 生成的 LMDMobile*）抽象出来：
// App 与扩展里的实现在 Xcode 工程的 LMDEngine.swift（唯一 import LemuniDriveCore 的地方），单元测试用假的实现。

/// 一次完整响应。
public struct EngineResponse: Sendable {
    public var status: Int
    /// 响应头 JSON：{"Content-Type": ["application/json"], ...}
    public var headersJSON: String
    public var body: Data

    public init(status: Int, headersJSON: String, body: Data) {
        self.status = status
        self.headersJSON = headersJSON
        self.body = body
    }
}

/// 流式响应（Read 返回空表示读完）。
public protocol EngineStream: AnyObject {
    var status: Int { get }
    var headersJSON: String { get }
    func read(max: Int) throws -> Data
    func close()
}

/// 流式上传。
public protocol EngineUpload: AnyObject {
    func write(_ chunk: Data) throws
    func finish() throws -> EngineResponse
    func abort()
}

/// 事件流：next 阻塞到下一条事件，返回 {"event","data"} 的 JSON；空串表示结束。
public protocol EngineEvents: AnyObject {
    func next() throws -> String
    func close()
}

/// 绑定层。全部方法可在任意线程调用，都会阻塞。
public protocol KernelEngine: AnyObject, Sendable {
    var isRunning: Bool { get }
    var version: String { get }
    func start(dataDir: String, optionsJSON: String) throws
    func stop() throws
    func call(method: String, target: String, headersJSON: String, body: Data?) throws -> EngineResponse
    func openStream(method: String, target: String, headersJSON: String) throws -> EngineStream
    func openUpload(method: String, target: String, headersJSON: String, contentLength: Int64) throws -> EngineUpload
    func subscribe(query: String) throws -> EngineEvents
}

public enum EngineHeaders {
    /// 请求头 → 绑定层要的 JSON（同名头合并成数组）。
    public static func encode(_ headers: [(String, String)]) -> String {
        var m: [String: [String]] = [:]
        var order: [String] = []
        for (k, v) in headers {
            if m[k] == nil { order.append(k) }
            m[k, default: []].append(v)
        }
        var o: [String: Any] = [:]
        for k in order { o[k] = m[k]!.count == 1 ? m[k]![0] : m[k]! }
        let d = (try? JSONSerialization.data(withJSONObject: o, options: [.sortedKeys])) ?? Data("{}".utf8)
        return String(decoding: d, as: UTF8.self)
    }

    /// 绑定层响应头 JSON → 小写头名的字典（多值用「, 」连接）。
    public static func decode(_ json: String) -> [String: String] {
        guard let d = json.data(using: .utf8), let o = try? JSONSerialization.jsonObject(with: d) as? [String: Any] else { return [:] }
        var out: [String: String] = [:]
        for (k, v) in o {
            let key = k.lowercased()
            let value: String
            if let a = v as? [Any] { value = a.map { "\($0)" }.joined(separator: ", ") } else { value = "\(v)" }
            out[key] = out[key].map { $0 + ", " + value } ?? value
        }
        return out
    }
}

/// 本进程持有内核时的通道。
public final class InProcessChannel: KernelChannel {
    public let engine: KernelEngine
    /// 内存请求体不超过它时走 Call（一次往返），更大的或文件请求体走 OpenUpload 流式写入。
    public static let callBodyLimit = 8 * 1024 * 1024
    static let readChunk = 1 << 20

    public init(engine: KernelEngine) {
        self.engine = engine
    }

    public func perform(_ req: KernelRequest, token: CancelToken, sent: ((Int64) -> Void)?,
                        onHead: ((HTTPResponseHead) throws -> Void)?, sink: (Data) throws -> Bool) throws -> HTTPResponseHead {
        if token.isCancelled { throw ChannelError.cancelled }
        let headers = EngineHeaders.encode(req.effectiveHeaders)
        do {
            switch req.body {
            case .none:
                let s = try engine.openStream(method: req.method, target: req.target, headersJSON: headers)
                token.onCancel { s.close() }
                defer { s.close() }
                let head = HTTPResponseHead(status: s.status, headers: EngineHeaders.decode(s.headersJSON))
                try onHead?(head)
                if req.method == "HEAD" { return head }
                while true {
                    if token.isCancelled { throw ChannelError.cancelled }
                    let d = try s.read(max: Self.readChunk)
                    if d.isEmpty { break }
                    if try !sink(d) { break }
                }
                return head
            case .data(let d) where d.count <= Self.callBodyLimit:
                let r = try engine.call(method: req.method, target: req.target, headersJSON: headers, body: d)
                sent?(Int64(d.count))
                return try deliver(r, onHead: onHead, sink: sink)
            default:
                return try upload(req, headers: headers, token: token, sent: sent, onHead: onHead, sink: sink)
            }
        } catch let e as ChannelError {
            throw e
        } catch {
            if token.isCancelled { throw ChannelError.cancelled }
            throw Self.classify(error, engine: engine)
        }
    }

    private func deliver(_ r: EngineResponse, onHead: ((HTTPResponseHead) throws -> Void)?, sink: (Data) throws -> Bool) throws -> HTTPResponseHead {
        let head = HTTPResponseHead(status: r.status, headers: EngineHeaders.decode(r.headersJSON))
        try onHead?(head)
        if !r.body.isEmpty { _ = try sink(r.body) }
        return head
    }

    private func upload(_ req: KernelRequest, headers: String, token: CancelToken, sent: ((Int64) -> Void)?,
                        onHead: ((HTTPResponseHead) throws -> Void)?, sink: (Data) throws -> Bool) throws -> HTTPResponseHead {
        let length = req.body.length
        let up = try engine.openUpload(method: req.method, target: req.target, headersJSON: headers, contentLength: length)
        token.onCancel { up.abort() }
        var done: Int64 = 0
        var writeFailed = false
        func write(_ chunk: Data) throws {
            if token.isCancelled { up.abort(); throw ChannelError.cancelled }
            do {
                try up.write(chunk)
            } catch {
                // 服务端提前结束了请求（例如参数错误、冲突）：不再写，取它的响应
                writeFailed = true
                return
            }
            done += Int64(chunk.count)
            sent?(done)
        }
        switch req.body {
        case .none:
            break
        case .data(let d):
            var i = 0
            while i < d.count, !writeFailed {
                let n = min(256 * 1024, d.count - i)
                try write(d.subdata(in: i..<(i + n)))
                i += n
            }
        case .file(let url, let offset, _):
            let fh: FileHandle
            do { fh = try FileHandle(forReadingFrom: url) } catch {
                up.abort()
                throw ChannelError.io(error.localizedDescription)
            }
            defer { try? fh.close() }
            try fh.seek(toOffset: UInt64(max(0, offset)))
            while done < length, !writeFailed {
                let want = Int(min(Int64(256 * 1024), length - done))
                guard let chunk = try fh.read(upToCount: want), !chunk.isEmpty else {
                    up.abort()
                    throw ChannelError.io(KitText.t("读取本机文件时文件变短了", "The local file shrank while reading"))
                }
                try write(chunk)
            }
        }
        if token.isCancelled { up.abort(); throw ChannelError.cancelled }
        let r = try up.finish()
        return try deliver(r, onHead: onHead, sink: sink)
    }

    public func events(query: String, token: CancelToken, onOpen: () -> Void, onEvent: (String, Data) -> Void) throws {
        let ev: EngineEvents
        do { ev = try engine.subscribe(query: query) } catch { throw Self.classify(error, engine: engine) }
        token.onCancel { ev.close() }
        defer { ev.close() }
        onOpen()
        while !token.isCancelled {
            let line: String
            do { line = try ev.next() } catch { throw Self.classify(error, engine: engine) }
            if line.isEmpty { return }
            guard let (type, data) = Self.splitEvent(line) else { continue }
            onEvent(type, data)
        }
    }

    /// 绑定层事件 {"event": "...", "data": {...}} → (类型, data 的 JSON 文本)。
    public static func splitEvent(_ line: String) -> (String, Data)? {
        guard let d = line.data(using: .utf8),
              let o = try? JSONSerialization.jsonObject(with: d, options: [.fragmentsAllowed]) as? [String: Any],
              let type = o["event"] as? String else { return nil }
        let data = o["data"].flatMap { try? JSONSerialization.data(withJSONObject: $0, options: [.fragmentsAllowed, .withoutEscapingSlashes]) } ?? Data("null".utf8)
        return (type, data)
    }

    /// 绑定层的错误：内核没在运行时归为 notRunning（KernelCoordinator 据此重新选择主控）。
    static func classify(_ error: Error, engine: KernelEngine) -> Error {
        if !engine.isRunning { return ChannelError.notRunning("in-process") }
        return ChannelError.io((error as NSError).localizedDescription)
    }
}
