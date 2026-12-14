import Combine
import Foundation
import LemuniDriveKit
import LemuniDriveUI
import SwiftUI

/// 外观设置（docs/design.md §5）：存在 UserDefaults，改动立即生效。
@MainActor
final class AppearanceStore: ObservableObject {
    static let shared = AppearanceStore()

    @Published var prefs: AppearancePrefs {
        didSet { if prefs != oldValue { prefs.save(UserDefaults.standard) } }
    }

    private init() {
        prefs = AppearancePrefs.load(UserDefaults.standard)
    }
}

/// 浏览相关的持久化与缓存：每个目录的视图偏好、每个存储上次的目录、列表列、目录内容缓存。
@MainActor
final class BrowseStores {
    static let shared = BrowseStores()

    let viewPrefs = ViewPrefsStore(backing: UserDefaults.standard)
    let lastLocations = LastLocations(backing: UserDefaults.standard)
    let cache = DirectoryCache(capacity: 300)

    private let columnsKey = "browse.columns"
    private(set) var columns: [String: ColumnLayout]

    private init() {
        columns = UserDefaults.standard.data(forKey: columnsKey).flatMap { try? JSONDecoder().decode([String: ColumnLayout].self, from: $0) } ?? [:]
    }

    /// 列表的列：普通目录、存储桶列表、搜索结果各记一份。
    func layout(_ kind: String) -> ColumnLayout {
        if let l = columns[kind] { return l }
        switch kind {
        case "buckets": return .buckets
        case "search": return .search
        default: return .files
        }
    }

    func setLayout(_ l: ColumnLayout, kind: String) {
        columns[kind] = l
        if let d = try? JSONEncoder().encode(columns) { UserDefaults.standard.set(d, forKey: columnsKey) }
    }

    func prefs(for dir: String) -> ViewPrefs {
        viewPrefs.prefs(for: dir, fallback: AppearanceStore.shared.prefs.defaultPrefs)
    }
}

extension AppModel {
    /// 侧栏的存储卡片数据（根目录条目 + 容量 + 账号型的桶数）。
    var storageCards: [StorageCardData] {
        roots.map { r in
            let name = r["name"].str
            let driver = r["driver"].str
            let q = quotas[name] ?? .null
            let dname = DriverCatalog.shared.driver(driver).map { bi($0, "name", "name_en") } ?? driver
            return StorageCardData(name: name, driver: driver, driverName: dname, status: r["status"].str,
                                   isRemote: r["kind"].str == "remote", used: q["used"].int64, total: q["total"].int64,
                                   buckets: bucketCounts[name])
        }
    }

    /// 读各存储的容量与账号型存储的桶数（侧栏卡片用；失败不提示）。
    func refreshStorageMeta() async {
        await DriverCatalog.shared.load()
        objectWillChange.send() // 驱动表的 links 决定菜单与「我的分享」入口
        await refreshRemoteStorages()
        for r in roots where r["kind"].str != "remote" && !["disabled"].contains(r["status"].str) && !StorageStatus.needsLogin(r["status"].str) {
            let name = r["name"].str
            let path = r["path"].str
            if StorageKinds.isAccount(r["driver"].str) {
                if let l = try? await client.get("/fs/list", ["path": path, "limit": "1000"], timeout: 30) {
                    bucketCounts[name] = l.items.filter { $0["is_dir"].bool }.count
                    BrowseStores.shared.cache.put(path, items: l.items, cursor: nil)
                }
            } else if let q = try? await client.get("/quota", ["path": path], timeout: 20), !q.isNull {
                quotas[name] = q
            }
        }
    }
}
