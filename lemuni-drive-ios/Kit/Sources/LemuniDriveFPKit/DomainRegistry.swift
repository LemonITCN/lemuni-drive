import Foundation

// 域标识 → 占位根路径的本地记录（App Group 容器里的 FileProvider/domains.json）。
// domain_id 由根路径的哈希派生（内核 fileprovider.DomainID），反推不出路径；守护进程的 fileprovider.db 被删除重建后，
// 主程序靠这份记录把系统里还在的域重新登记回去（docs/desktop.md §9.2「对账」）。

public final class DomainRegistry: @unchecked Sendable {
    private let url: URL
    private let lock = NSLock()

    public init(url: URL) {
        self.url = url
    }

    public static func shared(group: String = FPEnvironment.appGroup) -> DomainRegistry {
        DomainRegistry(url: FPEnvironment.groupContainer(group).appendingPathComponent("FileProvider/domains.json"))
    }

    public func all() -> [String: String] {
        lock.lock()
        defer { lock.unlock() }
        return load()
    }

    public func path(for domainID: String) -> String? { all()[domainID] }

    public func set(domainID: String, path: String?) {
        lock.lock()
        defer { lock.unlock() }
        var m = load()
        m[domainID] = path
        try? FileManager.default.createDirectory(at: url.deletingLastPathComponent(), withIntermediateDirectories: true)
        if let d = try? JSONEncoder().encode(m) { try? d.write(to: url, options: .atomic) }
    }

    private func load() -> [String: String] {
        guard let d = try? Data(contentsOf: url) else { return [:] }
        return (try? JSONDecoder().decode([String: String].self, from: d)) ?? [:]
    }
}

/// 主程序启动时的对账结果（纯逻辑，便于测试）。
public struct ReconcilePlan: Equatable, Sendable {
    /// 系统里有、守护进程没有、本地记录知道路径：重新登记到守护进程。
    public var reRegister: [(domainID: String, path: String)]
    /// 系统里有、守护进程没有、也不知道路径：只能移除域（询问用户）。
    public var orphanedDomains: [String]
    /// 守护进程有、系统里没有：询问用户是否重新加回 Finder（或删除登记）。
    public var missingDomains: [FPRoot]

    public static func == (a: ReconcilePlan, b: ReconcilePlan) -> Bool {
        a.reRegister.map { "\($0.domainID)=\($0.path)" } == b.reRegister.map { "\($0.domainID)=\($0.path)" }
            && a.orphanedDomains == b.orphanedDomains && a.missingDomains == b.missingDomains
    }

    public static func make(systemDomains: [String], kernelRoots: [FPRoot], registry: [String: String]) -> ReconcilePlan {
        let kernel = Set(kernelRoots.map(\.domainID))
        let system = Set(systemDomains)
        var plan = ReconcilePlan(reRegister: [], orphanedDomains: [], missingDomains: [])
        for d in systemDomains.sorted() where !kernel.contains(d) {
            if let p = registry[d] { plan.reRegister.append((d, p)) } else { plan.orphanedDomains.append(d) }
        }
        plan.missingDomains = kernelRoots.filter { !system.contains($0.domainID) }.sorted { $0.path < $1.path }
        return plan
    }
}
