import Foundation

// 扩展运行环境：App Group、本机控制通道 socket 的位置、日志（docs/desktop.md §9.2）。
// 复制自 lemuni-drive-macos/FileProvider/Sources/Kit/Environment.swift；iOS 上 App 与扩展都在沙盒里，
// App Group 容器一律经系统接口取得，socket 由 LemuniDriveKit.SocketPath 决定（见 lemuni-drive-ios/README.md）。
//
// 扩展在 App Sandbox 里，实测（macOS 27.2）连 ~/Library/Application Support/LemuniDrive/daemon.sock 会被沙盒拒绝
// （connect 返回 EPERM，加 temporary-exception 文件例外也不行），连 App Group 容器里的 socket 可以。因此守护进程要在
// App Group 容器里再监听一个 socket：~/Library/Group Containers/<App Group>/daemon.sock（内核侧改动见 docs/desktop.md §9.2）。

public enum FPEnvironment {
    /// 默认 App Group；打包时 build.sh 会把实际值写进扩展 Info.plist 的 LemuniDriveAppGroup。
    public static let defaultAppGroup = "group.cn.lemonit.lemunidrive"
    public static let socketFileName = "daemon.sock"

    /// 当前进程使用的 App Group：Info.plist 的 LemuniDriveAppGroup，没有时用默认值。
    public static var appGroup: String {
        (Bundle.main.object(forInfoDictionaryKey: "LemuniDriveAppGroup") as? String).flatMap { $0.isEmpty ? nil : $0 } ?? defaultAppGroup
    }

    /// 当前进程是否在 App Sandbox 里（扩展是；主程序、守护进程、单元测试不是）。
    public static var isSandboxed: Bool {
        #if os(iOS)
        return true
        #else
        return ProcessInfo.processInfo.environment["APP_SANDBOX_CONTAINER_ID"] != nil
        #endif
    }

    /// 用户真实的家目录（沙盒里 NSHomeDirectory() 指向容器）。
    public static var realHome: String {
        if let pw = getpwuid(getuid()), let dir = pw.pointee.pw_dir { return String(cString: dir) }
        return NSHomeDirectory()
    }

    /// App Group 容器目录。沙盒进程用系统接口取；拿不到时按约定拼出路径（非沙盒的主程序、守护进程也用这个位置）。
    public static func groupContainer(_ group: String = appGroup) -> URL {
        // 只在沙盒里调系统接口：非沙盒进程调用它会顺手建出容器目录（测试、开发时不希望这样）
        if isSandboxed, let u = FileManager.default.containerURL(forSecurityApplicationGroupIdentifier: group) { return u }
        return URL(fileURLWithPath: realHome).appendingPathComponent("Library/Group Containers").appendingPathComponent(group)
    }

    /// 按顺序尝试的 socket 路径：LEMUNI_FP_SOCKET（开发与测试）、App Group 容器、数据目录（非沙盒进程才连得上）。
    public static func socketCandidates(environment: [String: String] = ProcessInfo.processInfo.environment,
                                        group: String = appGroup) -> [String] {
        var out: [String] = []
        if let p = environment["LEMUNI_FP_SOCKET"], !p.isEmpty { out.append(p) }
        out.append(groupContainer(group).appendingPathComponent(socketFileName).path)
        if let d = environment["LEMUNI_DATA_DIR"], !d.isEmpty {
            out.append((d as NSString).appendingPathComponent(socketFileName))
        } else {
            out.append(realHome + "/Library/Application Support/LemuniDrive/" + socketFileName)
        }
        return out
    }

    /// 选第一个存在的 socket；都不存在时返回第一个候选（报错信息里显示它）。
    public static func resolveSocket(candidates: [String] = socketCandidates()) -> String {
        for p in candidates {
            var st = stat()
            if stat(p, &st) == 0, (st.st_mode & S_IFMT) == S_IFSOCK { return p }
        }
        return candidates.first ?? ""
    }

    /// 设备名（冲突副本名里用）。
    public static var deviceName: String {
        #if os(macOS)
        return Host.current().localizedName ?? ProcessInfo.processInfo.hostName
        #else
        // iOS 16 起应用拿不到用户起的设备名（需要专门的权限），冲突副本名里用设备类型
        var size = 0
        sysctlbyname("hw.machine", nil, &size, nil, 0)
        var buf = [CChar](repeating: 0, count: max(size, 1))
        sysctlbyname("hw.machine", &buf, &size, nil, 0)
        let machine = String(cString: buf)
        return machine.hasPrefix("iPad") ? "iPad" : "iPhone"
        #endif
    }
}

/// 扩展日志：App Group 容器的 Library/Logs/LemuniDriveFileProvider.log，按天轮转，保留 7 天。
public final class FPLog: @unchecked Sendable {
    public static let shared = FPLog()

    private let lock = NSLock()
    private var dir: URL?
    private var currentDay = ""

    public init(directory: URL? = nil) {
        dir = directory
    }

    /// 日志目录：LEMUNI_FP_LOG_DIR，或沙盒里（扩展）的 App Group 容器；其余情况（单元测试、主程序）不写文件。
    private var logDir: URL? {
        if let dir { return dir }
        let env = ProcessInfo.processInfo.environment
        if let d = env["LEMUNI_FP_LOG_DIR"], !d.isEmpty {
            dir = URL(fileURLWithPath: d)
        } else if FPEnvironment.isSandboxed {
            dir = FPEnvironment.groupContainer().appendingPathComponent("Library/Logs")
        }
        return dir
    }

    public func info(_ message: @autoclosure () -> String) { write("INFO", message()) }
    public func error(_ message: @autoclosure () -> String) { write("ERROR", message()) }

    private func write(_ level: String, _ message: String) {
        lock.lock()
        defer { lock.unlock() }
        let now = Date()
        let stamp = RFC3339.format(now)
        let day = String(stamp.prefix(10))
        guard let d = logDir else { return }
        let file = d.appendingPathComponent("LemuniDriveFileProvider.log")
        let fm = FileManager.default
        try? fm.createDirectory(at: d, withIntermediateDirectories: true)
        if currentDay != day {
            // 文件最后修改日期不是今天就轮转
            if let attrs = try? fm.attributesOfItem(atPath: file.path), let m = attrs[.modificationDate] as? Date {
                let old = String(RFC3339.format(m).prefix(10))
                if old != day {
                    try? fm.moveItem(at: file, to: d.appendingPathComponent("LemuniDriveFileProvider.\(old).log"))
                    prune(d, now: now)
                }
            }
            currentDay = day
        }
        let line = "\(stamp) \(level) \(message)\n"
        if let h = try? FileHandle(forWritingTo: file) {
            defer { try? h.close() }
            _ = try? h.seekToEnd()
            try? h.write(contentsOf: Data(line.utf8))
        } else {
            try? Data(line.utf8).write(to: file)
        }
    }

    private func prune(_ d: URL, now: Date) {
        let fm = FileManager.default
        guard let names = try? fm.contentsOfDirectory(atPath: d.path) else { return }
        let limit = now.addingTimeInterval(-7 * 86400)
        for n in names where n.hasPrefix("LemuniDriveFileProvider.") && n != "LemuniDriveFileProvider.log" {
            let u = d.appendingPathComponent(n)
            if let m = (try? fm.attributesOfItem(atPath: u.path))?[.modificationDate] as? Date, m < limit {
                try? fm.removeItem(at: u)
            }
        }
    }
}
