import Foundation

// 一个 File Provider 域在扩展里的后端状态：域标识 → 占位根路径、只读存储表、保留记录。
// 系统的域标识就是内核的 domain_id（docs/desktop.md §9.1），接口参数 root 要的是根路径，因此第一次用到时
// 查一次 GET /fp/roots 并缓存。

public final class DomainBackend: @unchecked Sendable {
    public let domainID: String
    public let client: FPClient
    public let pins: PinStore
    /// 冲突副本名里的设备名。
    public let deviceName: String
    /// 冲突副本名用中文格式。
    public let chinese: Bool
    public let now: @Sendable () -> Date

    private let lock = NSLock()
    private var rootPath: String?
    private var readOnlyNames: Set<String> = []
    private var readOnlyFetchedAt: Date?

    public init(domainID: String, client: FPClient, pins: PinStore, deviceName: String = FPEnvironment.deviceName,
                chinese: Bool = preferChinese(), now: @escaping @Sendable () -> Date = { Date() }) {
        self.domainID = domainID
        self.client = client
        self.pins = pins
        self.deviceName = deviceName
        self.chinese = chinese
        self.now = now
    }

    /// 根路径未登记时的错误码（主程序对账后会重新登记，系统稍后重试）。
    public static let rootNotRegistered = "root_not_registered"

    /// 占位根的统一路径。
    public func root() throws -> String {
        lock.lock()
        if let r = rootPath {
            lock.unlock()
            return r
        }
        lock.unlock()
        let roots = try client.roots()
        guard let r = roots.first(where: { $0.domainID == domainID }) else {
            throw APIError(status: 404, code: Self.rootNotRegistered, message: "后台服务里没有这个占位目录（\(domainID)）")
        }
        lock.lock()
        rootPath = r.path
        lock.unlock()
        return r.path
    }

    /// 条目所在存储是否只读（按统一路径第一段查 /storages，缓存 60 秒；查询失败时沿用旧结果）。
    public func isReadOnly(path: String) -> Bool {
        lock.lock()
        let stale = readOnlyFetchedAt.map { now().timeIntervalSince($0) > 60 } ?? true
        lock.unlock()
        if stale, let list = try? client.storages() {
            lock.lock()
            readOnlyNames = Set(list.filter(\.readOnly).map(\.name))
            readOnlyFetchedAt = now()
            lock.unlock()
        }
        lock.lock()
        defer { lock.unlock() }
        return readOnlyNames.contains(UnifiedPath.firstComponent(path))
    }

    /// 由内核条目标识得到统一路径（系统只给标识时用）。根直接返回根路径。
    public func path(ofKernelID id: String) throws -> String {
        let r = try root()
        if id == KernelID.root { return r }
        return try client.item(root: r, id: id).path
    }

    /// 根自身的条目（内核不为根返回条目，这里合成）。
    public func rootItem() throws -> FPItem {
        let r = try root()
        let name = (r as NSString).lastPathComponent
        return FPItem(id: KernelID.root, parentID: KernelID.root, path: r, name: name.isEmpty ? "LemuniDrive" : name, isDir: true,
                      contentVersion: "root", metadataVersion: "root")
    }
}
