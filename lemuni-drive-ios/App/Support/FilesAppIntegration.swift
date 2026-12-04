import FileProvider
import Foundation
import LemuniDriveKit

/// 「文件」App 接入（File Provider 域，docs/desktop.md §9.1 的公共模型）。
///
/// iOS 上只建一个域，对应统一命名空间的根「/」：全部存储与远程服务器都出现在「文件」App 的 LemuniDrive 位置下。
/// 域标识就是内核给的 domain_id（由根路径派生，数据库重建后不变）。设置里可以关闭（从「文件」App 移除并删除本地副本）。
@MainActor
final class FilesAppIntegration: ObservableObject {
    static let shared = FilesAppIntegration()
    static let rootPath = "/"
    private static let key = "filesApp.enabled"

    @Published private(set) var enabled: Bool
    @Published private(set) var domainID: String?
    @Published private(set) var lastError: String?
    @Published private(set) var working = false

    /// App Group 不可用（未签名构建）时扩展无法读取数据，不提供这个功能。
    var available: Bool { KernelEnvironment.shared }

    private init() {
        enabled = UserDefaults.standard.object(forKey: Self.key) as? Bool ?? true
    }

    private var client: LemuniClient { AppModel.shared.client }

    /// 启动时对账：开着就确保内核登记了根、系统里有这个域；关着就确保都没有。
    func reconcile() async {
        guard available else { return }
        if enabled { await add() } else { await remove() }
    }

    func setEnabled(_ on: Bool) async {
        enabled = on
        UserDefaults.standard.set(on, forKey: Self.key)
        await reconcile()
    }

    private func add() async {
        working = true
        defer { working = false }
        do {
            let r = try await client.post("/fp/roots", ["path": JSON(Self.rootPath)])
            let id = r["domain_id"].str
            guard !id.isEmpty else { throw APIError(status: 500, code: "bad_response", message: L("内核没有返回域标识", "The core returned no domain ID")) }
            let domain = NSFileProviderDomain(identifier: NSFileProviderDomainIdentifier(id), displayName: "LemuniDrive")
            try await NSFileProviderManager.add(domain)
            // 旧的域（例如根路径规则变化）一并清掉
            for d in try await NSFileProviderManager.domains() where d.identifier.rawValue != id {
                try? await NSFileProviderManager.remove(d)
            }
            domainID = id
            lastError = nil
        } catch {
            lastError = errorText(error)
        }
    }

    private func remove() async {
        working = true
        defer { working = false }
        do {
            for d in try await NSFileProviderManager.domains() {
                try await NSFileProviderManager.remove(d)
            }
            _ = try? await client.delete("/fp/roots", ["root": Self.rootPath])
            domainID = nil
            lastError = nil
        } catch {
            lastError = errorText(error)
        }
    }

    /// 事件 fp.changed：让系统来取变更（扩展经 /fp/changes 取增量）。
    func signal(domainID id: String) {
        guard !id.isEmpty else { return }
        let domain = NSFileProviderDomain(identifier: NSFileProviderDomainIdentifier(id), displayName: "LemuniDrive")
        NSFileProviderManager(for: domain)?.signalEnumerator(for: .workingSet) { _ in }
    }
}
