import Foundation

// 内核主控协调（App 与 File Provider 扩展共用一个数据目录）。
//
// 数据目录在 App Group 容器里，同一时间只能有一个进程持有内核（daemon.lock）。规则：
//   1. 需要调用内核时先试着在本进程启动（engine.start）；成功即成为「主控」，同时在 App Group 容器里监听 socket，
//      另一个进程经它调用（SocketServer）。
//   2. 启动失败（锁被另一个进程持有）就连那个 socket，成为「客户端」。
//   3. App 偏好做主控：回到前台时若发现扩展是主控，发 POST /_lemuni/handoff 请它让出，随后接手。
//   4. App 进入后台前必须让出内核（停止内核、关闭数据库、释放文件锁）：iOS 会终止挂起时仍持有共享容器里文件锁的进程
//      （0xdead10cc），而且挂起的主控会让另一方的请求一直等到超时。
//   5. 扩展做主控时，空闲一段时间（没有进行中的请求与连接）后自动让出，交还给下次需要的一方。
//
// 失败切换：通道调用在「还没发出请求」时就发现对方不在（socket 不存在 / 拒绝连接、本进程内核已停止），
// 会重新选择主控并重试一次；已经发出的请求不重试（写操作不能重复执行）。

public final class KernelCoordinator: KernelChannel, @unchecked Sendable {
    public enum Role: String, Sendable { case none, host, client }

    public let dataDir: String
    public let socketPath: String
    /// 本进程能否持有内核（扩展与 App 都能；测试可以只做客户端）。
    public let engine: KernelEngine?
    /// 角色名（/_lemuni/ping 里显示）。
    public let label: String
    /// 每次启动内核时调用，返回 optionsJSON（主密钥等）。
    private let options: @Sendable () -> String
    /// 作为客户端时，是否请主控让出（App 为 true）。
    public var prefersHost: Bool
    /// 主控空闲多久后自动让出（nil 不让出；扩展用）。
    public var idleRelease: TimeInterval?
    /// 角色变化（在后台线程回调）。
    public var onRoleChange: (@Sendable (Role) -> Void)?

    private let lock = NSRecursiveLock()
    private var role: Role = .none
    private var server: SocketServer?
    private var inProcess: InProcessChannel?
    private var socketChannel: SocketChannel
    private var inflight = 0
    private var lastUse = Date()
    private var idleTimer: DispatchSourceTimer?
    /// 收到让出请求后，在这个时间之前不再自己启动内核（给 App 接手的时间）。
    private var yieldUntil: Date?
    /// 挂起：App 进入后台、已经让出内核后设置，期间任何调用都不会重新启动内核（直到 resume）。
    private var suspended = false

    public init(dataDir: String, socketPath: String, engine: KernelEngine?, label: String, prefersHost: Bool,
                options: @escaping @Sendable () -> String = { "" }) {
        self.dataDir = dataDir
        self.socketPath = socketPath
        self.engine = engine
        self.label = label
        self.prefersHost = prefersHost
        self.options = options
        self.socketChannel = SocketChannel(socketPath: socketPath, userAgent: "LemuniDrive-iOS-\(label)")
    }

    public var currentRole: Role {
        lock.lock()
        defer { lock.unlock() }
        return role
    }

    /// 当前是否有进行中的请求（App 进入后台时据此决定要不要延后让出）。
    public var busy: Bool {
        lock.lock()
        defer { lock.unlock() }
        let serving = server?.activity.active ?? 0
        return inflight > 0 || serving > 0
    }

    // MARK: 选择主控

    /// 确保有可用的通道。会阻塞（最多几秒），放在后台线程调用。
    @discardableResult
    public func ensure(timeout: TimeInterval = 8) throws -> KernelChannel {
        lock.lock()
        defer { lock.unlock() }
        if suspended { throw ChannelError.notRunning(KitText.t("应用在后台", "The app is in the background")) }
        if role == .host, let ch = inProcess, engine?.isRunning == true { return ch }
        if role == .host { dropHostLocked() }
        // 已经是客户端：直接用（对方不在时 perform 会发现并重新选择）
        if role == .client { return socketChannel }
        let deadline = Date().addingTimeInterval(timeout)
        var lastError: Error = ChannelError.notRunning(socketPath)
        var askedHandoff = false
        while true {
            let yielding = yieldUntil.map { Date() < $0 } ?? false
            if let engine, !yielding {
                do {
                    try engine.start(dataDir: dataDir, optionsJSON: options())
                    try becomeHostLocked(engine)
                    return inProcess!
                } catch {
                    lastError = error
                }
            }
            if ping() {
                if prefersHost && engine != nil && !askedHandoff {
                    // 请对方让出后继续尝试自己启动；对方做完手头的请求才会让出，超时就先当客户端
                    askedHandoff = requestHandoff()
                } else {
                    setRoleLocked(.client)
                    return socketChannel
                }
            }
            if Date() >= deadline {
                if ping() {
                    setRoleLocked(.client)
                    return socketChannel
                }
                throw lastError
            }
            lock.unlock()
            Thread.sleep(forTimeInterval: 0.25)
            lock.lock()
        }
    }

    private func becomeHostLocked(_ engine: KernelEngine) throws {
        let s = SocketServer(path: socketPath, engine: engine, label: label)
        s.onHandoff = { [weak self] in self?.handoffRequested() }
        do {
            try s.start()
        } catch {
            // socket 建不起来（路径过长等）不影响本进程使用内核，只是另一个进程连不上
            FileHandle.standardError.write(Data("LemuniDrive: socket 监听失败：\(error)\n".utf8))
        }
        server = s
        inProcess = InProcessChannel(engine: engine)
        yieldUntil = nil
        setRoleLocked(.host)
        startIdleTimerLocked()
    }

    private func setRoleLocked(_ r: Role) {
        guard role != r else { return }
        role = r
        let cb = onRoleChange
        DispatchQueue.global().async { cb?(r) }
    }

    private func dropHostLocked() {
        server?.stop()
        server = nil
        inProcess = nil
        idleTimer?.cancel()
        idleTimer = nil
        setRoleLocked(.none)
    }

    /// 让出内核并挂起（App 进入后台）。
    public func suspend() {
        lock.lock()
        suspended = true
        lock.unlock()
        release()
    }

    /// 解除挂起（App 回到前台），并尽量接手内核。
    public func resume() {
        lock.lock()
        suspended = false
        lock.unlock()
        takeOver()
    }

    /// 回到前台时调用（App）：当前是客户端就请主控让出并接手。
    public func takeOver() {
        lock.lock()
        defer { lock.unlock() }
        if role == .client { setRoleLocked(.none) }
        _ = try? ensure()
    }

    /// 让出内核：停止监听、停止内核（释放数据库与文件锁）。作为客户端时只是忘记当前角色。
    public func release() {
        lock.lock()
        defer { lock.unlock() }
        if role == .host {
            server?.stop()
            try? engine?.stop()
        }
        dropHostLocked()
    }

    /// 有人请本进程让出：等进行中的请求做完后让出，并在几秒内不自己重新启动。
    private func handoffRequested() {
        DispatchQueue.global().async { [weak self] in
            guard let self else { return }
            let deadline = Date().addingTimeInterval(20)
            while self.busyExcludingHandoff && Date() < deadline { Thread.sleep(forTimeInterval: 0.2) }
            self.lock.lock()
            self.yieldUntil = Date().addingTimeInterval(10)
            self.lock.unlock()
            self.release()
        }
    }

    private var busyExcludingHandoff: Bool {
        lock.lock()
        defer { lock.unlock() }
        // handoff 自己那条连接在回调时已经写完响应，但计数可能还没减掉
        let serving = max(0, (server?.activity.active ?? 0) - 1)
        return inflight > 0 || serving > 0
    }

    /// 主控是否在线（GET /_lemuni/ping，2 秒超时）。
    public func ping() -> Bool {
        let ch = SocketChannel(socketPath: socketPath)
        guard let (head, _) = try? ch.exchange(KernelRequest(method: "GET", target: "/_lemuni/ping", timeout: 2)) else { return false }
        return head.status == 200
    }

    /// 请当前主控让出内核。
    @discardableResult
    public func requestHandoff() -> Bool {
        let ch = SocketChannel(socketPath: socketPath)
        guard let (head, _) = try? ch.exchange(KernelRequest(method: "POST", target: "/_lemuni/handoff", timeout: 3)) else { return false }
        return head.status == 202
    }

    private func startIdleTimerLocked() {
        idleTimer?.cancel()
        idleTimer = nil
        guard let idle = idleRelease else { return }
        let t = DispatchSource.makeTimerSource(queue: .global(qos: .utility))
        t.schedule(deadline: .now() + 5, repeating: 5)
        t.setEventHandler { [weak self] in
            guard let self else { return }
            self.lock.lock()
            let act = self.server?.activity
            let quiet = self.inflight == 0 && (act?.active ?? 0) == 0
            let last = max(self.lastUse, act?.last ?? .distantPast)
            let shouldRelease = self.role == .host && quiet && Date().timeIntervalSince(last) > idle
            self.lock.unlock()
            if shouldRelease { self.release() }
        }
        idleTimer = t
        t.resume()
    }

    // MARK: KernelChannel

    private func begin() {
        lock.lock()
        inflight += 1
        lastUse = Date()
        lock.unlock()
    }

    private func end() {
        lock.lock()
        inflight -= 1
        lastUse = Date()
        lock.unlock()
    }

    /// 通道在请求发出之前就发现主控不在。
    static func isNotThere(_ error: Error) -> Bool {
        if case ChannelError.notRunning = error { return true }
        return false
    }

    private func reset(after error: Error) {
        lock.lock()
        defer { lock.unlock() }
        if role == .client { setRoleLocked(.none) }
        if role == .host, engine?.isRunning != true { dropHostLocked() }
    }

    public func perform(_ req: KernelRequest, token: CancelToken, sent: ((Int64) -> Void)?,
                        onHead: ((HTTPResponseHead) throws -> Void)?, sink: (Data) throws -> Bool) throws -> HTTPResponseHead {
        begin()
        defer { end() }
        var attempt = 0
        while true {
            let ch = try ensure()
            do {
                return try ch.perform(req, token: token, sent: sent, onHead: onHead, sink: sink)
            } catch {
                guard attempt == 0, Self.isNotThere(error), !token.isCancelled else { throw error }
                attempt += 1
                reset(after: error)
            }
        }
    }

    public func events(query: String, token: CancelToken, onOpen: () -> Void, onEvent: (String, Data) -> Void) throws {
        let ch = try ensure()
        do {
            try ch.events(query: query, token: token, onOpen: onOpen, onEvent: onEvent)
        } catch {
            if Self.isNotThere(error) { reset(after: error) }
            throw error
        }
    }
}

/// socket 路径：App Group 容器里的 k.sock；路径超过 Unix socket 上限时（模拟器的容器路径很长）改用 /tmp 下按容器路径派生的名字。
public enum SocketPath {
    public static func make(container: URL) -> String {
        let p = container.appendingPathComponent("k.sock").path
        if p.utf8.count <= UnixHTTPConnection.maxSocketPath { return p }
        return "/tmp/lmd-\(fnv1a(container.path)).sock"
    }

    /// FNV-1a 64 位（十六进制），只用于派生稳定的短文件名。
    public static func fnv1a(_ s: String) -> String {
        var h: UInt64 = 0xcbf29ce484222325
        for b in s.utf8 {
            h ^= UInt64(b)
            h = h &* 0x100000001b3
        }
        return String(h, radix: 16)
    }
}
