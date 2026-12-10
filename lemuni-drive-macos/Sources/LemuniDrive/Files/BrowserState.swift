import AppKit
import LemuniDriveKit

// 浏览状态的持久化（design.md §3、§4、§6）：
//   标签页与窗格（位置、前进后退、选择、滚动）——关窗或退出后重开恢复；
//   每个「存储 + 目录」的视图、排序与卡片大小；每个存储上次打开的目录；
//   目录列表缓存（先显示上次内容，后台刷新后替换）；图片缩略图。

/// 一个浏览窗格的状态。
struct PaneState: Codable, Equatable {
    var path: String
    var back: [String] = []
    var forward: [String] = []
    var selection: [String] = []
    var scroll: Double = 0
}

/// 一个标签页：一个或两个窗格（分屏），focus 为有焦点的窗格。
struct TabState: Codable, Equatable {
    var id = UUID().uuidString
    var panes: [PaneState]
    var focus = 0
}

/// 目录的视图设置。
struct DirView: Codable, Equatable {
    var view: String          // cards / list
    var sort: String          // name / modified / size / kind / region / created
    var asc: Bool
    var card: Int             // 卡片宽度 96–240

    static var defaults: DirView { DirView(view: Prefs.defaultView, sort: "name", asc: true, card: Prefs.defaultCardSize) }
}

enum TabStore {
    private static let key = "browser_tabs_v1"

    static func load() -> (tabs: [TabState], active: Int)? {
        guard let data = Prefs.d.data(forKey: key),
              let v = try? JSONDecoder().decode(Saved.self, from: data), !v.tabs.isEmpty else { return nil }
        return (v.tabs, min(max(0, v.active), v.tabs.count - 1))
    }

    static func save(_ tabs: [TabState], active: Int) {
        // 历史与选择只留最近的一部分，避免偏好文件无限变大
        let trimmed = tabs.map { t -> TabState in
            var t = t
            t.panes = t.panes.map { p in
                var p = p
                p.back = Array(p.back.suffix(30)); p.forward = Array(p.forward.suffix(30)); p.selection = Array(p.selection.prefix(200))
                return p
            }
            return t
        }
        if let d = try? JSONEncoder().encode(Saved(tabs: trimmed, active: active)) { Prefs.d.set(d, forKey: key) }
    }

    private struct Saved: Codable { var tabs: [TabState]; var active: Int }
}

/// 每个「存储 + 目录」的视图、排序与卡片大小；没有记录时用最近的上级目录的设置，再没有用默认值。
enum ViewMemory {
    private static let key = "dir_views_v1"
    private static var cache: [String: DirView]?

    private static var all: [String: DirView] {
        get {
            if let c = cache { return c }
            let v = Prefs.d.data(forKey: key).flatMap { try? JSONDecoder().decode([String: DirView].self, from: $0) } ?? [:]
            cache = v
            return v
        }
        set {
            var v = newValue
            if v.count > 3000 { v = Dictionary(uniqueKeysWithValues: v.prefix(2000).map { ($0.key, $0.value) }) }
            cache = v
            if let d = try? JSONEncoder().encode(v) { Prefs.d.set(d, forKey: key) }
        }
    }

    static func get(_ path: String) -> DirView {
        let m = all
        var p = path
        while true {
            if let v = m[p] { return v }
            if p == "/" { break }
            p = Paths.parent(p)
        }
        return .defaults
    }

    static func set(_ path: String, _ v: DirView) { all[path] = v }

    static func reset() { cache = nil }
}

/// 每个存储上次打开的目录（点侧栏的存储时回到这里，design.md §4）。
enum LastDir {
    private static let key = "last_dirs_v1"

    static func get(_ storage: String) -> String? {
        (Prefs.d.dictionary(forKey: key) as? [String: String])?[storage]
    }

    static func set(_ path: String) {
        let c = Paths.components(path)
        guard let s = c.first else { return }
        var m = (Prefs.d.dictionary(forKey: key) as? [String: String]) ?? [:]
        m[s] = path
        Prefs.d.set(m, forKey: key)
    }

    /// 点侧栏的某个存储时要去的位置：上次打开的目录（仍在这个存储下），否则存储根。
    static func target(storagePath: String) -> String {
        let name = Paths.components(storagePath).first ?? ""
        if let p = get(name), p == storagePath || p.hasPrefix(storagePath + "/") { return p }
        return storagePath
    }
}

/// 目录列表缓存：内存 + 磁盘（~/Library/Caches/cn.lemonit.lemunidrive/listing/，自测时只用内存）。
/// 键带上数据来源（本机或经代理的服务器），切换「管理服务器」模式不会串。
final class DirCache {
    static let shared = DirCache()
    struct Item { var entries: [JSON]; var truncated: Bool; var at: Date }
    private var mem: [String: Item] = [:]
    private var order: [String] = []

    private var dir: URL {
        let base = FileManager.default.urls(for: .cachesDirectory, in: .userDomainMask).first ?? URL(fileURLWithPath: NSTemporaryDirectory())
        return base.appendingPathComponent(App.bundleID).appendingPathComponent("listing")
    }

    private func file(_ key: String) -> URL {
        var h: UInt64 = 1469598103934665603
        for b in key.utf8 { h = (h ^ UInt64(b)) &* 1099511628211 }
        return dir.appendingPathComponent(String(format: "%016llx.json", h))
    }

    func get(_ key: String) -> Item? {
        if let m = mem[key] { return m }
        guard !App.selftest, let d = try? Data(contentsOf: file(key)) else { return nil }
        let j = JSON.parse(String(decoding: d, as: UTF8.self))
        guard j["key"].str == key else { return nil }
        let it = Item(entries: j["entries"].array, truncated: j["truncated"].bool, at: j["at"].date ?? Date.distantPast)
        put(key, it, disk: false)
        return it
    }

    func set(_ key: String, entries: [JSON], truncated: Bool) {
        let it = Item(entries: entries, truncated: truncated, at: Date())
        put(key, it, disk: !App.selftest)
    }

    func remove(_ key: String) {
        mem[key] = nil
        try? FileManager.default.removeItem(at: file(key))
    }

    private func put(_ key: String, _ it: Item, disk: Bool) {
        mem[key] = it
        order.removeAll { $0 == key }
        order.append(key)
        if order.count > 300 { mem[order.removeFirst()] = nil }
        guard disk, it.entries.count <= 5000 else { return }
        let j: JSON = ["key": JSON(key), "entries": .array(it.entries), "truncated": JSON(it.truncated), "at": JSON(JSONDate.format(it.at))]
        let url = file(key)
        let data = j.text()
        Task.detached(priority: .utility) {
            try? FileManager.default.createDirectory(at: url.deletingLastPathComponent(), withIntermediateDirectories: true)
            try? Data(data.utf8).write(to: url, options: .atomic)
        }
    }
}

/// 缩略图：先向内核要 /fs/thumb（网盘生成的缩略图 / 视频封面，没有时内核缩原图，spec §15.6）；
/// 拿不到且是小于 12 MB 的图片时，下载到预览缓存后在本机缩成 480 像素以内（内核不认识的格式如 HEIC）。最多同时取 3 张。
final class ThumbCache {
    static let shared = ThumbCache()
    static let maxBytes: Int64 = 12 * 1024 * 1024
    private var images: [String: NSImage] = [:]
    private var failed: Set<String> = []
    private var waiting: [String: [(NSImage?) -> Void]] = [:]
    private var queue: [(String, JSON, LemuniClient)] = []
    private var running = 0

    static func key(_ e: JSON) -> String { e["path"].str + "|" + e["mod_time"].str + "|" + e["size"].str }

    static func eligible(_ e: JSON) -> Bool {
        guard !e["is_dir"].bool, e["kind"].isNull, e["size"].int64 > 0 else { return false }
        let k = FileKind.of(e)
        return k == .video || (k == .image && (e["name"].str as NSString).pathExtension.lowercased() != "svg")
    }

    /// 内核没给缩略图时，本机能不能下载原图自己缩。
    static func localEligible(_ e: JSON) -> Bool {
        FileKind.of(e) == .image && e["size"].int64 <= maxBytes
            && !["svg", "psd", "raw"].contains((e["name"].str as NSString).pathExtension.lowercased())
    }

    func cached(_ e: JSON) -> NSImage? { images[Self.key(e)] }

    /// 取缩略图；已有时同步回调。
    func request(_ e: JSON, api: LemuniClient, _ done: @escaping (NSImage?) -> Void) {
        let k = Self.key(e)
        if let i = images[k] { done(i); return }
        if failed.contains(k) { done(nil); return }
        if waiting[k] != nil { waiting[k]!.append(done); return }
        waiting[k] = [done]
        queue.append((k, e, api))
        pump()
    }

    /// 所有请求都已完成（自测等缩略图用）。
    var idle: Bool { running == 0 && queue.isEmpty }

    private func pump() {
        while running < 3, !queue.isEmpty {
            let (k, e, api) = queue.removeFirst()
            running += 1
            Task {
                var img = await Self.serverThumb(e, api: api)
                if img == nil, Self.localEligible(e), let url = try? await PreviewCache.fetch(e, api: api) {
                    img = await Task.detached(priority: .utility) { () -> NSImage? in
                        Self.downscale(url, max: 480)
                    }.value
                }
                if let img { images[k] = img } else { failed.insert(k) }
                let cbs = waiting.removeValue(forKey: k) ?? []
                for cb in cbs { cb(img) }
                running -= 1
                pump()
            }
        }
    }

    /// 向内核要缩略图（GET /fs/thumb?size=small，长边 320 像素）；没有或失败返回 nil。
    nonisolated static func serverThumb(_ e: JSON, api: LemuniClient) async -> NSImage? {
        guard let (head, data) = try? await api.raw("GET", api.target("/fs/thumb", ["path": e["path"].str, "size": "small"]), timeout: 60),
              head.status == 200, !data.isEmpty else { return nil }
        return NSImage(data: data)
    }

    nonisolated static func downscale(_ url: URL, max side: CGFloat) -> NSImage? {
        guard let src = CGImageSourceCreateWithURL(url as CFURL, nil) else { return nil }
        let opts: [CFString: Any] = [kCGImageSourceCreateThumbnailFromImageAlways: true, kCGImageSourceThumbnailMaxPixelSize: side,
                                     kCGImageSourceCreateThumbnailWithTransform: true]
        guard let cg = CGImageSourceCreateThumbnailAtIndex(src, 0, opts as CFDictionary) else { return nil }
        return NSImage(cgImage: cg, size: NSSize(width: cg.width, height: cg.height))
    }
}
