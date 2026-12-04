import Foundation

/// 数据目录、内核位置、守护进程拉起（docs/desktop.md §3、§4.2、§5）。
public enum DaemonPaths {
    /// 数据目录：环境变量 LEMUNI_DATA_DIR（开发与自测），否则 ~/Library/Application Support/LemuniDrive（spec §4.1）。
    public static func dataDir(env: [String: String] = ProcessInfo.processInfo.environment) -> String {
        if let d = env["LEMUNI_DATA_DIR"], !d.isEmpty { return (d as NSString).expandingTildeInPath }
        let base = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask).first?.path
            ?? (NSHomeDirectory() + "/Library/Application Support")
        return base + "/LemuniDrive"
    }

    public static func socketPath(dataDir: String) -> String { dataDir + "/daemon.sock" }
    public static func consoleLog(dataDir: String) -> String { dataDir + "/logs/daemon-console.log" }
    public static func logsDir(dataDir: String) -> String { dataDir + "/logs" }

    /// 用户真实的家目录（与沙盒无关；主程序不在沙盒里，这里与 NSHomeDirectory() 相同）。
    static var realHome: String {
        if let pw = getpwuid(getuid()), let dir = pw.pointee.pw_dir { return String(cString: dir) }
        return NSHomeDirectory()
    }

    /// App Group：打包时 scripts/build-macos.sh 写进主程序 Info.plist 的 LemuniDriveAppGroup（与扩展一致；
    /// 自签 / 临时签名为 group.cn.lemonit.lemunidrive，苹果证书为 <团队 ID>.cn.lemonit.lemunidrive）。没有扩展时为 nil。
    public static func appGroup(bundle: Bundle = .main) -> String? {
        guard let g = bundle.object(forInfoDictionaryKey: "LemuniDriveAppGroup") as? String else { return nil }
        let t = g.trimmingCharacters(in: .whitespaces)
        return t.isEmpty ? nil : t
    }

    /// File Provider 扩展连的 socket：~/Library/Group Containers/<App Group>/daemon.sock（docs/desktop.md §9.2）。
    /// 守护进程用 daemon --extra-socket 另外监听它。环境变量 LEMUNI_EXTRA_SOCKET 可覆盖（开发用；设为空串表示不要）。
    public static func extensionSocketPath(bundle: Bundle = .main, env: [String: String] = ProcessInfo.processInfo.environment,
                                           home: String? = nil) -> String? {
        if let e = env["LEMUNI_EXTRA_SOCKET"] { return e.isEmpty ? nil : (e as NSString).expandingTildeInPath }
        guard let g = appGroup(bundle: bundle) else { return nil }
        return extensionSocketPath(group: g, home: home ?? realHome)
    }

    public static func extensionSocketPath(group: String, home: String) -> String {
        (home as NSString).appendingPathComponent("Library/Group Containers/\(group)/daemon.sock")
    }

    /// 内核：环境变量 LEMUNI_CORE，否则安装包里的 Contents/Helpers/lemuni-drive-core。
    public static func corePath(bundle: Bundle = .main, env: [String: String] = ProcessInfo.processInfo.environment) -> String? {
        if let c = env["LEMUNI_CORE"], !c.isEmpty { return (c as NSString).expandingTildeInPath }
        let p = bundle.bundleURL.appendingPathComponent("Contents/Helpers/lemuni-drive-core").path
        return FileManager.default.isExecutableFile(atPath: p) ? p : nil
    }
}

public struct DaemonStartError: Error, LocalizedError, Sendable {
    public var message: String
    public var stderr: String
    public var errorDescription: String? { stderr.isEmpty ? message : message + "\n\n" + stderr }
}

public enum DaemonControl {
    /// `daemon` 子命令的参数：--detach --data <目录>，每个额外 socket 一个 --extra-socket（File Provider 扩展用，docs/desktop.md §9.2）。
    public static func daemonArgs(dataDir: String, extraSockets: [String] = []) -> [String] {
        var a = ["daemon", "--detach", "--data", dataDir]
        for p in extraSockets where !p.isEmpty { a += ["--extra-socket", p] }
        return a
    }

    /// `service install` 的参数：带上同样的 --extra-socket，开机自启的守护进程也监听扩展的 socket。
    public static func serviceInstallArgs(extraSockets: [String] = []) -> [String] {
        var a = ["service", "install"]
        for p in extraSockets where !p.isEmpty { a += ["--extra-socket", p] }
        return a
    }

    /// `lemuni-drive-core daemon --detach --data <目录> [--extra-socket <路径>]`：就绪后才返回（最多 30 秒，desktop.md §3）。
    public static func start(core: String, dataDir: String, extraSockets: [String] = [], timeout: TimeInterval = 40) async throws {
        try await withCheckedThrowingContinuation { (cont: CheckedContinuation<Void, Error>) in
            DispatchQueue.global(qos: .userInitiated).async {
                let p = Process()
                p.executableURL = URL(fileURLWithPath: core)
                p.arguments = daemonArgs(dataDir: dataDir, extraSockets: extraSockets)
                var env = ProcessInfo.processInfo.environment
                env["LEMUNI_DATA_DIR"] = dataDir
                p.environment = env
                let errPipe = Pipe()
                let outPipe = Pipe()
                p.standardError = errPipe
                p.standardOutput = outPipe
                p.standardInput = FileHandle.nullDevice
                do {
                    try p.run()
                } catch {
                    cont.resume(throwing: DaemonStartError(message: KitText.t("无法运行内核：", "Cannot run the core: ") + core, stderr: error.localizedDescription))
                    return
                }
                // 守护进程 --detach 后父进程退出；读管道要在等待前开始，避免缓冲区写满卡住
                let deadline = DispatchTime.now() + timeout
                let group = DispatchGroup()
                nonisolated(unsafe) var errData = Data()
                group.enter()
                DispatchQueue.global().async {
                    errData = errPipe.fileHandleForReading.readDataToEndOfFile()
                    group.leave()
                }
                DispatchQueue.global().async { _ = outPipe.fileHandleForReading.readDataToEndOfFile() }
                let waited = DispatchSemaphore(value: 0)
                DispatchQueue.global().async { p.waitUntilExit(); waited.signal() }
                if waited.wait(timeout: deadline) == .timedOut {
                    p.terminate()
                    cont.resume(throwing: DaemonStartError(message: KitText.t("后台服务启动超时", "The background service did not start in time"), stderr: ""))
                    return
                }
                _ = group.wait(timeout: .now() + 2)
                if p.terminationStatus != 0 {
                    let text = String(decoding: errData, as: UTF8.self).trimmingCharacters(in: .whitespacesAndNewlines)
                    cont.resume(throwing: DaemonStartError(message: KitText.t("后台服务启动失败", "The background service failed to start"), stderr: text))
                    return
                }
                cont.resume()
            }
        }
    }

    /// 运行内核的一个子命令（例如 service install），返回 (退出码, 输出)。
    public static func run(core: String, args: [String], dataDir: String?) async -> (Int32, String) {
        await withCheckedContinuation { (cont: CheckedContinuation<(Int32, String), Never>) in
            DispatchQueue.global(qos: .userInitiated).async {
                let p = Process()
                p.executableURL = URL(fileURLWithPath: core)
                p.arguments = args
                var env = ProcessInfo.processInfo.environment
                if let d = dataDir { env["LEMUNI_DATA_DIR"] = d }
                p.environment = env
                let pipe = Pipe()
                p.standardOutput = pipe
                p.standardError = pipe
                p.standardInput = FileHandle.nullDevice
                do { try p.run() } catch { cont.resume(returning: (-1, error.localizedDescription)); return }
                let d = pipe.fileHandleForReading.readDataToEndOfFile()
                p.waitUntilExit()
                cont.resume(returning: (p.terminationStatus, String(decoding: d, as: UTF8.self)))
            }
        }
    }

    /// daemon.lock 是否被别的进程锁住（守护进程在运行）。通道连不上而锁被占 = 守护进程卡死。
    public static func lockHeld(dataDir: String) -> Bool {
        let path = dataDir + "/daemon.lock"
        let fd = open(path, O_RDWR)
        if fd < 0 { return false }
        defer { close(fd) }
        if flock(fd, LOCK_EX | LOCK_NB) == 0 {
            flock(fd, LOCK_UN)
            return false
        }
        return errno == EWOULDBLOCK
    }

    /// 占着 daemon.lock 的进程号（用 lsof 查；「强制重新启动」用）。
    public static func lockHolders(dataDir: String) async -> [Int32] {
        let (code, out) = await run(core: "/usr/sbin/lsof", args: ["-t", dataDir + "/daemon.lock"], dataDir: nil)
        guard code == 0 else { return [] }
        return out.split(whereSeparator: \.isNewline).compactMap { Int32($0.trimmingCharacters(in: .whitespaces)) }.filter { $0 != getpid() }
    }

    /// 等 socket 消失（停止守护进程后）。
    public static func waitGone(socket: String, timeout: TimeInterval = 15) async -> Bool {
        let end = Date().addingTimeInterval(timeout)
        while Date() < end {
            if !FileManager.default.fileExists(atPath: socket) { return true }
            try? await Task.sleep(nanoseconds: 200_000_000)
        }
        return !FileManager.default.fileExists(atPath: socket)
    }
}

/// 握手（POST /client/hello，desktop.md §4.3）。
public struct Hello: Sendable {
    public static let protocolVersion = 1
    public var raw: JSON
    public var action: String { raw["action"].string ?? "none" }
    public var compatible: Bool { raw["compatible"].isNull ? true : raw["compatible"].bool }
    public var version: String { raw["version"].str }
    public var features: [String] { raw["features"].stringArray }
    public var bundledCore: Bool { raw["bundled_core"].bool }
    public var message: String { raw["message"].str }

    public init(raw: JSON) { self.raw = raw }

    public static func perform(_ client: LemuniClient, version: String, corePath: String?) async throws -> Hello {
        let body: JSON = ["name": "LemuniDrive", "platform": "macos", "version": JSON(version), "protocol": JSON(protocolVersion),
                          "core_path": JSON(corePath ?? "")]
        do {
            return Hello(raw: try await client.post("/client/hello", body, timeout: 10))
        } catch let e as APIError where e.status == 404 {
            // 很旧的守护进程没有握手接口：按协议不兼容处理（界面需要的 /fp/* 也没有）
            return Hello(raw: ["action": "upgrade_daemon", "compatible": false, "message": JSON(e.message)])
        }
    }
}
