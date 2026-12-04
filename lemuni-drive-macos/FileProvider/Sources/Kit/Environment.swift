import Foundation

// 扩展运行环境：App Group、本机控制通道 socket 的位置、日志（docs/desktop.md §9.2）。
//
// 扩展在 App Sandbox 里。2026-12-04 在 macOS 27.2 上实测：
//   - 沙盒默认不许 connect 数据目录里的 ~/Library/Application Support/LemuniDrive/daemon.sock（EPERM；文件例外
//     temporary-exception.files.* 不管 Unix socket）；扩展的 entitlements 用 temporary-exception.sbpl 只放行这一个 socket 的
//     network-outbound（home-literal），就能连上，守护进程照旧按对端 UID 核对身份。
//   - 不再让守护进程在 App Group 容器里另开 socket：macOS 15 起组容器受「App 数据」保护，没有描述文件时只有创建容器的那个
//     程序（及它拉起的子进程）能写，由 fileproviderd 先建出的容器、开机自启（launchd）的守护进程都会 bind 失败（EPERM）。
// 数据目录（相对家目录）由 build.sh 写进扩展 Info.plist 的 LemuniDriveDataDir，与 sbpl 放行的路径一致。

public enum FPEnvironment {
    /// 默认 App Group；打包时 build.sh 会把实际值写进扩展 Info.plist 的 LemuniDriveAppGroup。
    public static let defaultAppGroup = "group.cn.lemonit.lemunidrive"
    public static let socketFileName = "daemon.sock"
    /// 默认数据目录（相对家目录），与内核 / 主程序一致（spec §4.1）。
    public static let defaultDataDir = "Library/Application Support/LemuniDrive"

    /// 当前进程使用的 App Group：Info.plist 的 LemuniDriveAppGroup，没有时用默认值。
    public static var appGroup: String {
        (Bundle.main.object(forInfoDictionaryKey: "LemuniDriveAppGroup") as? String).flatMap { $0.isEmpty ? nil : $0 } ?? defaultAppGroup
    }

    /// 守护进程数据目录（相对家目录）：Info.plist 的 LemuniDriveDataDir（build.sh --data-dir 写入），没有时用默认值。
    public static var dataDirRelative: String {
        let v = (Bundle.main.object(forInfoDictionaryKey: "LemuniDriveDataDir") as? String)?.trimmingCharacters(in: CharacterSet(charactersIn: "/ "))
        guard let v, !v.isEmpty, !v.hasPrefix("__") else { return defaultDataDir }
        return v
    }

    /// 当前进程是否在 App Sandbox 里（扩展是；主程序、守护进程、单元测试不是）。
    public static var isSandboxed: Bool {
        ProcessInfo.processInfo.environment["APP_SANDBOX_CONTAINER_ID"] != nil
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

    /// 按顺序尝试的 socket 路径：
    ///   1. LEMUNI_FP_SOCKET（开发与测试）；
    ///   2. 数据目录里的 daemon.sock：LEMUNI_DATA_DIR（非沙盒的开发、测试），否则 ~/<LemuniDriveDataDir>/daemon.sock
    ///      （扩展经 entitlements 的 sbpl 例外连它）；
    ///   3. App Group 容器里的 daemon.sock：兼容仍带 daemon --extra-socket 运行的守护进程（例如手动指定的开发环境）。
    public static func socketCandidates(environment: [String: String] = ProcessInfo.processInfo.environment,
                                        group: String = appGroup, dataDir: String = dataDirRelative,
                                        home: String = realHome) -> [String] {
        var out: [String] = []
        if let p = environment["LEMUNI_FP_SOCKET"], !p.isEmpty { out.append(p) }
        if let d = environment["LEMUNI_DATA_DIR"], !d.isEmpty {
            out.append((d as NSString).appendingPathComponent(socketFileName))
        } else {
            out.append((home as NSString).appendingPathComponent(dataDir + "/" + socketFileName))
        }
        out.append(URL(fileURLWithPath: home).appendingPathComponent("Library/Group Containers").appendingPathComponent(group)
            .appendingPathComponent(socketFileName).path)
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
        Host.current().localizedName ?? ProcessInfo.processInfo.hostName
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
            // 组容器不可写时（自签名的 group.* App Group 被系统拒绝：containerURL 仍返回路径但没有权限，
            // 见 docs/desktop.md §9.2「签名与权限」）写扩展自己的沙盒容器（~/Library/Containers/<扩展 Bundle ID>/Data/Library/Logs）
            if let g = FileManager.default.containerURL(forSecurityApplicationGroupIdentifier: FPEnvironment.appGroup),
               FileManager.default.isWritableFile(atPath: g.path) {
                dir = g.appendingPathComponent("Library/Logs")
            } else {
                dir = URL(fileURLWithPath: NSHomeDirectory()).appendingPathComponent("Library/Logs")
            }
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
