import FileProvider
import Foundation
import LemuniDriveFPKit

// 主程序侧的 File Provider 域管理（docs/desktop.md §9.2「域管理」「通知系统」）。主程序（界面）调用：
//
//   let fp = FileProviderDomains(client: FPClient(transport: 主程序自己的通道或 UnixSocketTransport(socketPath: 数据目录/daemon.sock)))
//   try await fp.add(path: "/百度网盘/文档")          // 挂载 → 系统级占位 → 新建
//   try await fp.remove(domainID: …)                 // 移除
//   let plan = try await fp.reconcile()              // 启动时对账（同时让守护进程开始后台比对）
//   fp.changed(domainID: …)                          // 事件流收到 fp.changed 时调用（内部防抖 1 秒）
//   try await fp.setKeepDownloaded(…)/freeUpSpace(…) // 菜单「始终保留」「释放全部空间」
//
// NSFileProviderManager 只在已安装、已签名的 .app 里可用；--selftest 不调用这里（docs/desktop.md §11）。

public final class FileProviderDomains: @unchecked Sendable {
    public let client: FPClient
    public let registry: DomainRegistry
    public let pins: PinStore
    private let lock = NSLock()
    private var pendingSignals: [String: DispatchWorkItem] = [:]
    private let signalQueue = DispatchQueue(label: "cn.lemonit.lemunidrive.fp.signal")

    public init(client: FPClient, registry: DomainRegistry = .shared(), pins: PinStore = .shared()) {
        self.client = client
        self.registry = registry
        self.pins = pins
    }

    /// 守护进程应额外监听的 socket（扩展在沙盒里只能连 App Group 容器里的 socket，docs/desktop.md §9.2）。
    /// 主程序拉起守护进程时把它传给内核（内核侧接口见 docs/desktop.md §9.2「内核待办」）。
    public static func extensionSocketPath(group: String = FPEnvironment.appGroup) -> String {
        FPEnvironment.groupContainer(group).appendingPathComponent(FPEnvironment.socketFileName).path
    }

    // MARK: 新建 / 移除

    /// 把统一路径下的目录做成 Finder 侧栏里的位置。返回域标识。
    @discardableResult
    public func add(path: String) async throws -> String {
        let root = try await background { try self.client.addRoot(path: path) }
        registry.set(domainID: root.domainID, path: root.path)
        let domain = NSFileProviderDomain(identifier: NSFileProviderDomainIdentifier(root.domainID), displayName: root.displayName)
        try await NSFileProviderManager.add(domain)
        return root.domainID
    }

    /// 先从系统移除域（本地副本随之删除），再删守护进程里的登记。
    public func remove(domainID: String) async throws {
        if let d = try await systemDomains().first(where: { $0.identifier.rawValue == domainID }) {
            try await NSFileProviderManager.remove(d)
        }
        let path = try? await background { try self.client.roots().first(where: { $0.domainID == domainID })?.path }
        if let p = path ?? nil {
            try await background { try self.client.removeRoot(path: p) }
        }
        registry.set(domainID: domainID, path: nil)
        pins.removeDomain(domainID)
    }

    // MARK: 对账

    public func systemDomains() async throws -> [NSFileProviderDomain] {
        try await NSFileProviderManager.domains()
    }

    /// 启动时对账：系统里有而守护进程没有、且知道路径的，重新登记；其余交给界面询问用户。
    /// 调用 GET /fp/roots 同时会让守护进程开始后台比对（docs/desktop.md §12）。
    public func reconcile() async throws -> ReconcilePlan {
        let roots = try await background { try self.client.roots() }
        for r in roots { registry.set(domainID: r.domainID, path: r.path) }
        let system = try await systemDomains().map(\.identifier.rawValue)
        let plan = ReconcilePlan.make(systemDomains: system, kernelRoots: roots, registry: registry.all())
        for (domainID, path) in plan.reRegister {
            let r = try await background { try self.client.addRoot(path: path) }
            if r.domainID != domainID {
                // 路径派生规则变了（不应发生）：记下来交给界面处理
                FPLog.shared.error("重新登记的域标识不一致：\(domainID) → \(r.domainID)")
            }
        }
        return plan
    }

    /// 把守护进程里有、系统里没有的根重新加回 Finder。
    public func restore(_ root: FPRoot) async throws {
        registry.set(domainID: root.domainID, path: root.path)
        try await NSFileProviderManager.add(NSFileProviderDomain(identifier: NSFileProviderDomainIdentifier(root.domainID), displayName: root.displayName))
    }

    // MARK: 变更通知

    /// 事件流收到 fp.changed（{root, domain_id, anchor}）时调用；1 秒内的多次合并成一次。
    public func changed(domainID: String) {
        lock.lock()
        pendingSignals[domainID]?.cancel()
        let work = DispatchWorkItem { [weak self] in
            self?.signal(domainID: domainID)
        }
        pendingSignals[domainID] = work
        lock.unlock()
        signalQueue.asyncAfter(deadline: .now() + 1, execute: work)
    }

    private func signal(domainID: String) {
        lock.lock()
        pendingSignals[domainID] = nil
        lock.unlock()
        let domain = NSFileProviderDomain(identifier: NSFileProviderDomainIdentifier(domainID), displayName: "")
        NSFileProviderManager(for: domain)?.signalEnumerator(for: .workingSet) { error in
            if let error { FPLog.shared.error("通知系统枚举失败（\(domainID)）：\(error)") }
        }
    }

    // MARK: 保留 / 释放

    /// 「始终保留在此 Mac 上」（item 为系统标识，根目录用 NSFileProviderItemIdentifier.rootContainer）。
    public func setKeepDownloaded(domainID: String, items: [NSFileProviderItemIdentifier], keep: Bool) {
        let ids = items.compactMap { IdentifierMap.kernel(fromSystem: $0.rawValue) }
        pins.setPinned(domain: domainID, ids: ids, pinned: keep)
        signal(domainID: domainID)
    }

    /// 释放整个域占用的空间：取消全部保留，驱逐根目录（系统递归驱逐已下载的文件；正在使用或未上传完的保留）。
    public func freeUpSpace(domainID: String) async throws {
        pins.setPinned(domain: domainID, ids: [KernelID.root], pinned: false)
        let domain = NSFileProviderDomain(identifier: NSFileProviderDomainIdentifier(domainID), displayName: "")
        guard let m = NSFileProviderManager(for: domain) else { return }
        try await m.evictItem(identifier: .rootContainer)
    }

    /// Finder 里的位置（菜单栏「在 Finder 中打开」）。
    public func userVisibleURL(domainID: String) async throws -> URL? {
        let domain = NSFileProviderDomain(identifier: NSFileProviderDomainIdentifier(domainID), displayName: "")
        guard let m = NSFileProviderManager(for: domain) else { return nil }
        return try await m.getUserVisibleURL(for: .rootContainer)
    }

    // MARK: 工具

    private func background<T: Sendable>(_ body: @escaping @Sendable () throws -> T) async throws -> T {
        try await withCheckedThrowingContinuation { cont in
            DispatchQueue.global(qos: .userInitiated).async {
                do { cont.resume(returning: try body()) } catch { cont.resume(throwing: error) }
            }
        }
    }
}
