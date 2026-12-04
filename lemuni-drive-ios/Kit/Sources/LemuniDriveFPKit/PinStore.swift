import Foundation

// 「始终保留在此 Mac 上」的记录（docs/desktop.md §9.2）。
//
// 保留状态通过条目的 contentPolicy（.downloadEagerlyAndKeepDownloaded）告诉系统；系统只在我们报告条目时读取它，
// 所以改了保留状态的条目要记为「待报告」，在下一次工作集变更枚举里随其他变更一起报告。记录放在 App Group 容器里，
// 扩展与主程序都能读写。内核目前没有占位的保留接口，内核加上后改为以内核为准（见 docs/desktop.md §9.2 待办）。

public final class PinStore: @unchecked Sendable {
    struct Domain: Codable {
        var pinned: Set<String> = []
        var dirty: Set<String> = []
    }

    private let url: URL
    private let lock = NSLock()

    public init(url: URL) {
        self.url = url
    }

    /// 默认位置：App Group 容器里的 FileProvider/pins.json。
    public static func shared() -> PinStore {
        PinStore(url: FPEnvironment.groupContainer().appendingPathComponent("FileProvider/pins.json"))
    }

    private func load() -> [String: Domain] {
        guard let d = try? Data(contentsOf: url) else { return [:] }
        return (try? JSONDecoder().decode([String: Domain].self, from: d)) ?? [:]
    }

    private func save(_ v: [String: Domain]) {
        try? FileManager.default.createDirectory(at: url.deletingLastPathComponent(), withIntermediateDirectories: true)
        if let d = try? JSONEncoder().encode(v) { try? d.write(to: url, options: .atomic) }
    }

    public func isPinned(domain: String, id: String) -> Bool {
        lock.lock()
        defer { lock.unlock() }
        return load()[domain]?.pinned.contains(id) ?? false
    }

    /// 设定保留状态；返回状态真正变化的标识（已记为待报告）。
    @discardableResult
    public func setPinned(domain: String, ids: [String], pinned: Bool) -> [String] {
        lock.lock()
        defer { lock.unlock() }
        var all = load()
        var d = all[domain] ?? Domain()
        var changed: [String] = []
        for id in ids {
            let had = d.pinned.contains(id)
            if pinned && !had {
                d.pinned.insert(id)
                changed.append(id)
            } else if !pinned && had {
                d.pinned.remove(id)
                changed.append(id)
            }
        }
        d.dirty.formUnion(changed)
        all[domain] = d
        save(all)
        return changed
    }

    /// 取出并清空待报告的标识。
    public func takeDirty(domain: String) -> [String] {
        lock.lock()
        defer { lock.unlock() }
        var all = load()
        guard var d = all[domain], !d.dirty.isEmpty else { return [] }
        let out = d.dirty.sorted()
        d.dirty = []
        all[domain] = d
        save(all)
        return out
    }

    /// 报告失败时放回去，下次再报。
    public func restoreDirty(domain: String, ids: [String]) {
        guard !ids.isEmpty else { return }
        lock.lock()
        defer { lock.unlock() }
        var all = load()
        var d = all[domain] ?? Domain()
        d.dirty.formUnion(ids)
        all[domain] = d
        save(all)
    }

    /// 条目被删除时去掉记录。
    public func forget(domain: String, ids: [String]) {
        guard !ids.isEmpty else { return }
        lock.lock()
        defer { lock.unlock() }
        var all = load()
        guard var d = all[domain] else { return }
        for id in ids {
            d.pinned.remove(id)
            d.dirty.remove(id)
        }
        all[domain] = d
        save(all)
    }

    /// 域移除时清掉全部记录。
    public func removeDomain(_ domain: String) {
        lock.lock()
        defer { lock.unlock() }
        var all = load()
        all[domain] = nil
        save(all)
    }
}
