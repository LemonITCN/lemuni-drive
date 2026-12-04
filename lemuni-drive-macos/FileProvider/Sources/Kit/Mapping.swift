import Foundation

// 内核占位模型与 File Provider 模型之间的纯映射逻辑（docs/desktop.md §9.1、§9.2）。不依赖 FileProvider 框架，
// 方便单元测试；扩展里只做类型转换。

/// 内核的特殊标识。
public enum KernelID {
    /// 根自身；根下条目的 parent_id。
    public static let root = "root"
}

/// 系统的特殊条目标识（与 NSFileProviderItemIdentifier 的原始值一致，扩展的单元测试会核对）。
public enum SystemID {
    public static let rootContainer = "NSFileProviderRootContainerItemIdentifier"
    public static let workingSet = "NSFileProviderWorkingSetContainerItemIdentifier"
    public static let trash = "NSFileProviderTrashContainerItemIdentifier"
}

/// 条目标识互转。内核标识（`i…` / `p…`）原样作为系统标识，只有根需要换成系统的根容器标识。
public enum IdentifierMap {
    public static func system(fromKernel id: String) -> String {
        id == KernelID.root || id.isEmpty ? SystemID.rootContainer : id
    }

    /// 工作集与回收站没有对应的内核条目，返回 nil。
    public static func kernel(fromSystem id: String) -> String? {
        switch id {
        case SystemID.rootContainer: return KernelID.root
        case SystemID.workingSet, SystemID.trash: return nil
        default: return id
        }
    }
}

/// 同步锚点与分页游标的字节编码（NSFileProviderSyncAnchor / NSFileProviderPage 都是 Data）。
public enum SyncCodec {
    /// 我们自己的分页数据加这个前缀，与系统的「初始页」常量区分开。
    static let pagePrefix = Data("ldc:".utf8)

    public static func anchorData(_ anchor: String) -> Data { Data(anchor.utf8) }

    /// 锚点字节解码；不是合法 UTF-8 或为空时返回 nil（调用方当作锚点失效）。
    public static func anchor(from data: Data) -> String? {
        guard !data.isEmpty, let s = String(data: data, encoding: .utf8), !s.isEmpty else { return nil }
        return s
    }

    public static func pageData(cursor: String) -> Data { pagePrefix + Data(cursor.utf8) }

    /// 分页数据解码：系统的初始页（或任何不认识的数据）返回 nil，表示从第一页开始。
    public static func cursor(from page: Data) -> String? {
        guard page.count > pagePrefix.count, page.prefix(pagePrefix.count) == pagePrefix else { return nil }
        return String(data: page.dropFirst(pagePrefix.count), encoding: .utf8)
    }

    /// 版本字节（NSFileProviderItemVersion 的 contentVersion / metadataVersion）。
    public static func versionData(_ v: String) -> Data { Data(v.utf8) }

    public static func version(from data: Data) -> String { String(data: data, encoding: .utf8) ?? "" }
}

/// 统一路径工具（spec §7：以 / 开头，/ 分隔）。
public enum UnifiedPath {
    public static func join(_ dir: String, _ name: String) -> String {
        dir == "/" || dir.isEmpty ? "/" + name : (dir.hasSuffix("/") ? dir + name : dir + "/" + name)
    }

    public static func parent(_ path: String) -> String {
        guard let r = path.range(of: "/", options: .backwards), r.lowerBound != path.startIndex else { return "/" }
        return String(path[..<r.lowerBound])
    }

    public static func base(_ path: String) -> String {
        guard let r = path.range(of: "/", options: .backwards) else { return path }
        return String(path[r.upperBound...])
    }

    /// 第一段（存储名或远程服务器名）。
    public static func firstComponent(_ path: String) -> String {
        path.split(separator: "/", omittingEmptySubsequences: true).first.map(String.init) ?? ""
    }

    /// 文件名是否可以交给内核（不允许空、`.`、`..`、含 `/` 或 NUL）。
    public static func isValidName(_ name: String) -> Bool {
        !(name.isEmpty || name == "." || name == ".." || name.contains("/") || name.contains("\u{0}"))
    }
}

/// 一批变更映射成系统需要的「更新的条目」与「删除的标识」。
public struct ChangeBatch: Equatable, Sendable {
    public var updates: [FPItem]
    /// 系统标识。
    public var deletions: [String]
    public var anchor: String
    public var more: Bool

    public init(updates: [FPItem], deletions: [String], anchor: String, more: Bool) {
        self.updates = updates
        self.deletions = deletions
        self.anchor = anchor
        self.more = more
    }

    public static func from(_ r: FPChangesResult) -> ChangeBatch {
        var updates: [FPItem] = []
        var deletions: [String] = []
        var seen = Set<String>()
        // 内核已保证同一条目只给最后状态；这里再防御一次（后出现的为准）
        for ch in r.changes.reversed() {
            switch ch.kind {
            case .update:
                guard let it = ch.item, !it.id.isEmpty, seen.insert(it.id).inserted else { continue }
                // 根自身的更新不报告给系统（根容器由系统维护）
                if it.id == KernelID.root { continue }
                updates.append(it)
            case .delete:
                guard let id = ch.id, !id.isEmpty, id != KernelID.root, seen.insert(id).inserted else { continue }
                deletions.append(IdentifierMap.system(fromKernel: id))
            case .none:
                continue
            }
        }
        return ChangeBatch(updates: updates.reversed(), deletions: deletions.reversed(), anchor: r.anchor, more: r.more)
    }
}

/// 条目能力（与 NSFileProviderItemCapabilities 一一对应，扩展里转换）。
public struct ItemCapabilities: OptionSet, Sendable, Hashable {
    public let rawValue: Int
    public init(rawValue: Int) { self.rawValue = rawValue }

    public static let reading = ItemCapabilities(rawValue: 1 << 0)
    public static let writing = ItemCapabilities(rawValue: 1 << 1)
    public static let reparenting = ItemCapabilities(rawValue: 1 << 2)
    public static let renaming = ItemCapabilities(rawValue: 1 << 3)
    public static let deleting = ItemCapabilities(rawValue: 1 << 4)
    public static let contentEnumerating = ItemCapabilities(rawValue: 1 << 5)
    public static let addingSubItems = ItemCapabilities(rawValue: 1 << 6)

    /// 只读存储只有读取与枚举；根容器不能改名、移动、删除。释放空间（驱逐）在 macOS 13 起由 contentPolicy 决定，
    /// 不再是能力位（.allowsEvicting 已废弃），默认允许。
    public static func policy(isDir: Bool, readOnly: Bool, isRoot: Bool = false) -> ItemCapabilities {
        var c: ItemCapabilities = isDir ? [.reading, .contentEnumerating] : [.reading]
        if !readOnly {
            c.insert(isDir ? .addingSubItems : .writing)
            if !isRoot { c.formUnion([.renaming, .reparenting, .deleting]) }
        }
        return c
    }
}

/// 接口错误的分类（扩展里转成 NSFileProviderError / CocoaError）。
public enum ErrorClass: Equatable, Sendable {
    case serverUnreachable
    case notAuthenticated
    case noSuchItem
    case filenameCollision
    case syncAnchorExpired
    case insufficientQuota
    case noPermission
    case cancelled
    case other(String)

    public static func classify(_ error: Error) -> ErrorClass {
        if let t = error as? TransportError {
            switch t {
            case .unreachable, .timedOut: return .serverUnreachable
            case .cancelled: return .cancelled
            case let .protocolError(m): return .other(m)
            case let .localFile(m): return .other(m)
            }
        }
        if let a = error as? APIError {
            switch (a.status, a.code) {
            case (_, "sync_anchor_expired"), (410, _): return .syncAnchorExpired
            // 域还没在守护进程登记（主程序对账时会补登记）：让系统稍后重试
            case (_, "root_not_registered"): return .serverUnreachable
            case (_, "auth_expired"): return .notAuthenticated
            case (_, "not_found"), (404, _): return .noSuchItem
            case (_, "already_exists"): return .filenameCollision
            case (_, "quota_exceeded"), (507, _): return .insufficientQuota
            case (_, "permission_denied"), (_, "forbidden"), (403, _): return .noPermission
            case (_, "unavailable"), (_, "timeout"), (503, _), (504, _): return .serverUnreachable
            case (_, "canceled"): return .cancelled
            default: return .other(a.message)
            }
        }
        return .other(String(describing: error))
    }
}

/// 冲突副本的命名（docs/desktop.md §9.2）：「名字（与 <设备名> 冲突 2026-12-04 10.00）.扩展名」。
public enum ConflictNamer {
    public static func name(for original: String, device: String, date: Date, chinese: Bool, timeZone: TimeZone = .current) -> String {
        var cal = Calendar(identifier: .gregorian)
        cal.timeZone = timeZone
        let c = cal.dateComponents([.year, .month, .day, .hour, .minute], from: date)
        let stamp = String(format: "%04d-%02d-%02d %02d.%02d", c.year ?? 0, c.month ?? 0, c.day ?? 0, c.hour ?? 0, c.minute ?? 0)
        let dev = device.replacingOccurrences(of: "/", with: "-").replacingOccurrences(of: ":", with: "-")
        let tag = chinese ? "（与 \(dev) 冲突 \(stamp)）" : " (conflict with \(dev) \(stamp))"
        let (stem, ext) = split(original)
        return stem + tag + ext
    }

    /// 拆成主名与扩展名（含点）；隐藏文件「.bashrc」没有扩展名。
    static func split(_ name: String) -> (String, String) {
        guard let dot = name.lastIndex(of: "."), dot != name.startIndex else { return (name, "") }
        let ext = name[dot...]
        if ext.count > 16 || ext.contains(" ") { return (name, "") }
        return (String(name[..<dot]), String(ext))
    }
}

/// 条件写入冲突时怎么办（docs/desktop.md §9.2）。
public enum ConflictPlan: Equatable, Sendable {
    /// 云端改过：本地内容以冲突副本名新建（if_absent），云端条目原样回给系统。
    case keepBoth(copyPath: String, current: FPItem)
    /// 云端已删除：本地内容以原名重新创建（if_absent）。
    case recreate(path: String)
    /// 没有 detail：无法判断，按普通错误处理。
    case fail

    public static func plan(for detail: ConflictDetail?, path: String, device: String, now: Date, chinese: Bool) -> ConflictPlan {
        if let cur = detail?.current {
            let copy = ConflictNamer.name(for: UnifiedPath.base(path), device: device, date: now, chinese: chinese)
            return .keepBoth(copyPath: UnifiedPath.join(UnifiedPath.parent(path), copy), current: cur)
        }
        if detail?.deleted == true { return .recreate(path: path) }
        return .fail
    }
}

/// 系统语言是否中文（决定冲突副本名用哪种格式）。
public func preferChinese() -> Bool {
    (Locale.preferredLanguages.first ?? "en").lowercased().hasPrefix("zh")
}
