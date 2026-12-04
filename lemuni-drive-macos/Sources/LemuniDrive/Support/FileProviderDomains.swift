import FileProvider
import Foundation
import LemuniDriveKit

/// File Provider 域管理（主程序负责，docs/desktop.md §9.2）：
/// 新建占位 = POST /fp/roots 登记根 → NSFileProviderManager.add(域)；移除 = 先移除域，再 DELETE /fp/roots；
/// 启动时对账；收到 fp.changed 后通知系统重新枚举工作集（防抖 1 秒）。
/// 扩展本身（PlugIns/LemuniDriveFileProvider.appex）由另一个工作流实现；安装包里没有扩展时只在守护进程里登记根。
enum FileProviderDomains {
    /// 安装包里是否带了 File Provider 扩展。
    static var extensionInstalled: Bool {
        guard !App.selftest, let p = Bundle.main.builtInPlugInsURL?.appendingPathComponent("LemuniDriveFileProvider.appex") else { return false }
        return FileManager.default.fileExists(atPath: p.path)
    }

    private nonisolated(unsafe) static var pending: [String: DispatchWorkItem] = [:]

    static func displayName(for path: String) -> String {
        let b = Paths.base(path)
        return b == "/" ? "LemuniDrive" : b
    }

    static func add(domainID: String, path: String) async throws {
        guard extensionInstalled else { return }
        let d = NSFileProviderDomain(identifier: NSFileProviderDomainIdentifier(rawValue: domainID), displayName: displayName(for: path))
        try await NSFileProviderManager.add(d)
    }

    static func remove(domainID: String, path: String) async throws {
        guard extensionInstalled else { return }
        let d = NSFileProviderDomain(identifier: NSFileProviderDomainIdentifier(rawValue: domainID), displayName: displayName(for: path))
        try await NSFileProviderManager.remove(d)
    }

    static func systemDomainIDs() async -> [String] {
        guard extensionInstalled else { return [] }
        return await withCheckedContinuation { (c: CheckedContinuation<[String], Never>) in
            NSFileProviderManager.getDomainsWithCompletionHandler { domains, _ in
                c.resume(returning: domains.map { $0.identifier.rawValue })
            }
        }
    }

    /// 启动时对账：守护进程有而系统没有的域重新加入（返回系统里有而守护进程没有的域，由界面询问用户）。
    static func reconcile(roots: [JSON]) async -> [String] {
        guard extensionInstalled else { return [] }
        let sys = Set(await systemDomainIDs())
        for r in roots where !sys.contains(r["domain_id"].str) {
            try? await add(domainID: r["domain_id"].str, path: r["path"].str)
        }
        let known = Set(roots.map { $0["domain_id"].str })
        return sys.filter { !known.contains($0) }.sorted()
    }

    /// 收到 fp.changed：防抖 1 秒后通知系统重新枚举该域的工作集。
    static func signal(domainID: String) {
        guard extensionInstalled, !domainID.isEmpty else { return }
        pending[domainID]?.cancel()
        let w = DispatchWorkItem {
            pending[domainID] = nil
            let d = NSFileProviderDomain(identifier: NSFileProviderDomainIdentifier(rawValue: domainID), displayName: "")
            NSFileProviderManager(for: d)?.signalEnumerator(for: .workingSet) { _ in }
        }
        pending[domainID] = w
        DispatchQueue.main.asyncAfter(deadline: .now() + 1, execute: w)
    }
}
