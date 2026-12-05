import LemuniDriveKit
import SwiftUI

/// 界面上一个条目（文件、文件夹或存储桶）要显示的东西，由接口的 Entry 算出。
public struct EntryVM: Identifiable, Equatable {
    public var id: String { path }
    public let path: String
    public let name: String
    public let rawName: String
    public let isDir: Bool
    public let size: Int64
    public let modified: Date?
    public let badge: FileBadge
    public let kindText: String
    /// 账号型存储的桶：地域、存储类别、创建时间（Entry.extra）。
    public let region: String
    public let storageClass: String
    public let created: Date?
    public let hash: String
    public let isBucket: Bool
    public let json: JSON

    public init(_ e: JSON, showExtensions: Bool = true, isBucket: Bool = false) {
        json = e
        path = e["path"].str
        rawName = e["name"].str
        name = EntryListing.displayName(e, showExtensions: showExtensions)
        isDir = e["is_dir"].bool || e["kind"].str == "storage"
        size = e["size"].int64
        modified = e["mod_time"].date
        badge = FileBadge.of(name: e["name"].str, isDir: isDir, mime: e["mime"].str)
        kindText = isBucket ? T("存储桶", "Bucket") : EntryListing.kindText(e)
        region = e["extra"]["region"].str
        storageClass = e["extra"]["storage_class"].str
        created = e["extra"]["created"].date
        let h = e["hash"]
        hash = h.isObject ? (h.object.sorted { $0.key < $1.key }.first?.value.str ?? "") : h.str
        self.isBucket = isBucket
    }

    /// 卡片第二行：文件「大小 · 修改时间」，文件夹只有时间，桶「地域 · 存储类别」。
    public var subtitle: String {
        if isBucket {
            return [region, storageClass].filter { !$0.isEmpty }.joined(separator: " · ")
        }
        var parts: [String] = []
        if !isDir { parts.append(Fmt.bytes(size)) }
        if let m = modified { parts.append(Self.shortDate(m)) }
        return parts.joined(separator: " · ")
    }

    public func text(_ c: ListColumn) -> String {
        switch c {
        case .name: return name
        case .modified: return modified.map(Self.longDate) ?? "—"
        case .size: return isDir ? "—" : Fmt.bytes(size)
        case .kind: return kindText
        case .path: return path
        case .hash: return hash.isEmpty ? "—" : hash
        case .storageClass: return storageClass.isEmpty ? "—" : storageClass
        case .region: return region.isEmpty ? "—" : region
        case .created: return created.map(Self.longDate) ?? "—"
        }
    }

    static func shortDate(_ d: Date) -> String {
        let f = DateFormatter()
        f.locale = Fmt.locale
        f.setLocalizedDateFormatFromTemplate(Calendar.current.isDate(d, equalTo: Date(), toGranularity: .year) ? "MMMd" : "yyyyMMMd")
        return f.string(from: d)
    }

    static func longDate(_ d: Date) -> String {
        let f = DateFormatter()
        f.locale = Fmt.locale
        f.setLocalizedDateFormatFromTemplate("yyyyMMddHHmm")
        return f.string(from: d)
    }
}

/// 侧栏一张存储卡片的数据。
public struct StorageCardData: Identifiable, Equatable {
    public var id: String { name }
    public let name: String
    public let driver: String
    public let driverName: String
    public let status: String
    public let isRemote: Bool
    public var used: Int64
    public var total: Int64
    public var buckets: Int?

    public init(name: String, driver: String, driverName: String, status: String, isRemote: Bool = false,
                used: Int64 = 0, total: Int64 = 0, buckets: Int? = nil) {
        self.name = name
        self.driver = driver
        self.driverName = driverName
        self.status = status
        self.isRemote = isRemote
        self.used = used
        self.total = total
        self.buckets = buckets
    }

    public var subtitle: String {
        isRemote ? T("远程服务器", "Server")
            : StorageKinds.subtitle(driver: driver, driverName: driverName, buckets: buckets, used: used, total: total)
    }
    public var usage: Double? { isRemote || StorageKinds.isAccount(driver) ? nil : StorageKinds.usage(used: used, total: total) }
}

/// 面包屑的一段。
public struct Crumb: Identifiable, Equatable {
    public var id: String { path }
    public let title: String
    public let path: String
    public init(title: String, path: String) { self.title = title; self.path = path }

    /// 统一路径 → 面包屑（从存储开始，不含根）。
    public static func of(_ dir: String) -> [Crumb] {
        Paths.crumbs(dir).dropFirst().map { Crumb(title: $0.0, path: $0.1) }
    }
}
