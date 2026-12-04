import Foundation

// 浏览界面的纯逻辑（docs/design.md §3–§8）：视图与排序偏好、卡片大小、列表列宽、目录缓存、
// 前进后退历史、每个存储上次的目录、剪贴板粘贴计划、账号型存储、文件类型标签。界面层只负责画。

// MARK: - 视图偏好

/// 两种视图：卡片（图标）与列表（详细）。
public enum ViewMode: String, Codable, CaseIterable, Sendable {
    case cards, list
}

/// 排序键。名称 / 修改日期 / 大小 / 种类，另外是账号型存储桶列表与可选列用的键。
public enum SortKey: String, Codable, CaseIterable, Sendable {
    case name, modified, size, kind, path, region, storageClass, created
}

/// 卡片宽度（像资源管理器调图标大小）：96–240 连续可调。
public enum CardSize {
    public static let min: Double = 96
    public static let max: Double = 240
    public static let `default`: Double = 150
    /// ⌘+ / ⌘− 每次的步长。
    public static let step: Double = 16

    public static func clamp(_ v: Double) -> Double {
        guard v.isFinite else { return `default` }
        return Swift.min(max, Swift.max(min, v))
    }
    public static func bigger(_ v: Double) -> Double { clamp(v + step) }
    public static func smaller(_ v: Double) -> Double { clamp(v - step) }

    /// 网格列数：可用宽度里按卡片宽度与间距能放下几列（至少 1）。
    public static func columns(width: Double, card: Double, spacing: Double) -> Int {
        let c = clamp(card)
        guard width > 0 else { return 1 }
        return Swift.max(1, Int(((width + spacing) / (c + spacing)).rounded(.down)))
    }

    /// 捏合缩放：以开始捏合时的大小乘缩放比。
    public static func pinch(start: Double, scale: Double) -> Double {
        clamp(start * (scale.isFinite && scale > 0 ? scale : 1))
    }
}

/// 一个目录（存储 + 目录）的视图、排序与卡片大小。
public struct ViewPrefs: Codable, Equatable, Sendable {
    public var mode: ViewMode
    public var sort: SortKey
    public var ascending: Bool
    public var cardSize: Double

    public init(mode: ViewMode = .cards, sort: SortKey = .name, ascending: Bool = true, cardSize: Double = CardSize.default) {
        self.mode = mode
        self.sort = sort
        self.ascending = ascending
        self.cardSize = CardSize.clamp(cardSize)
    }
}

/// 简单的键值存储接口（App 里是 UserDefaults，测试里是字典）。
public protocol KeyValueBacking: AnyObject {
    func data(forKey key: String) -> Data?
    func set(_ value: Any?, forKey key: String)
}

extension UserDefaults: KeyValueBacking {}

/// 测试与离屏渲染用的内存存储。
public final class MemoryBacking: KeyValueBacking {
    public var values: [String: Any] = [:]
    public init() {}
    public func data(forKey key: String) -> Data? { values[key] as? Data }
    public func set(_ value: Any?, forKey key: String) { values[key] = value }
}

/// 按「存储 + 目录」持久化的视图偏好。没有记过的目录用外观设置里的默认视图与卡片大小。
/// 最多记 400 个目录，超出时丢掉最久没用的。
public final class ViewPrefsStore {
    struct Record: Codable {
        var prefs: ViewPrefs
        var used: Double
    }

    private let backing: KeyValueBacking
    private let key: String
    private let capacity: Int
    private var records: [String: Record]

    public init(backing: KeyValueBacking, key: String = "browse.viewPrefs", capacity: Int = 400) {
        self.backing = backing
        self.key = key
        self.capacity = capacity
        records = (backing.data(forKey: key)).flatMap { try? JSONDecoder().decode([String: Record].self, from: $0) } ?? [:]
    }

    /// 目录的偏好；没有记过时用 fallback。
    public func prefs(for dir: String, fallback: ViewPrefs) -> ViewPrefs {
        records[Self.normalize(dir)]?.prefs ?? fallback
    }

    public func has(_ dir: String) -> Bool { records[Self.normalize(dir)] != nil }

    public func set(_ p: ViewPrefs, for dir: String) {
        let k = Self.normalize(dir)
        records[k] = Record(prefs: p, used: Date().timeIntervalSince1970 + Double(records.count) * 1e-6)
        if records.count > capacity {
            let drop = records.sorted { $0.value.used < $1.value.used }.prefix(records.count - capacity)
            for (k, _) in drop { records.removeValue(forKey: k) }
        }
        if let d = try? JSONEncoder().encode(records) { backing.set(d, forKey: key) }
    }

    public var count: Int { records.count }

    static func normalize(_ dir: String) -> String {
        dir.count > 1 && dir.hasSuffix("/") ? String(dir.dropLast()) : dir
    }
}

/// 每个存储上次打开的目录（点侧栏的存储时回到这里，不是根目录）。
public final class LastLocations {
    private let backing: KeyValueBacking
    private let key: String
    private var map: [String: String]

    public init(backing: KeyValueBacking, key: String = "browse.lastLocations") {
        self.backing = backing
        self.key = key
        map = backing.data(forKey: key).flatMap { try? JSONDecoder().decode([String: String].self, from: $0) } ?? [:]
    }

    /// 存储（统一路径第一段）上次的目录；没有记过时是存储根。
    public func last(storage: String) -> String {
        if let d = map[storage], Self.storage(of: d) == storage { return d }
        return "/" + storage
    }

    public func remember(_ dir: String) {
        guard let s = Self.storage(of: dir) else { return }
        map[s] = dir
        if let d = try? JSONEncoder().encode(map) { backing.set(d, forKey: key) }
    }

    /// 存储被删或改名后清掉它的记录。
    public func forget(storage: String) {
        map.removeValue(forKey: storage)
        if let d = try? JSONEncoder().encode(map) { backing.set(d, forKey: key) }
    }

    public static func storage(of dir: String) -> String? { Paths.components(dir).first }
}

// MARK: - 用户自定义外观（§5）

public enum AccentChoice: String, Codable, CaseIterable, Sendable {
    case lime, ocean, indigo, coral, graphite
}

public enum ThemeChoice: String, Codable, CaseIterable, Sendable {
    case system, light, dark
}

public enum Density: String, Codable, CaseIterable, Sendable {
    case comfortable, compact

    /// 列表行高。
    public var rowHeight: Double { self == .compact ? 34 : 44 }
    /// 侧栏存储卡片的内边距。
    public var sidebarPadding: Double { self == .compact ? 8 : 12 }
    /// 文件卡片内边距。
    public var cardPadding: Double { self == .compact ? 8 : 12 }
}

public struct AppearancePrefs: Codable, Equatable, Sendable {
    public var accent: AccentChoice
    public var theme: ThemeChoice
    public var density: Density
    public var defaultView: ViewMode
    public var defaultCardSize: Double
    public var showHidden: Bool
    public var showExtensions: Bool

    public init(accent: AccentChoice = .lime, theme: ThemeChoice = .system, density: Density = .comfortable,
                defaultView: ViewMode = .cards, defaultCardSize: Double = CardSize.default,
                showHidden: Bool = false, showExtensions: Bool = true) {
        self.accent = accent
        self.theme = theme
        self.density = density
        self.defaultView = defaultView
        self.defaultCardSize = CardSize.clamp(defaultCardSize)
        self.showHidden = showHidden
        self.showExtensions = showExtensions
    }

    /// 新目录的默认偏好。
    public var defaultPrefs: ViewPrefs { ViewPrefs(mode: defaultView, cardSize: defaultCardSize) }

    // 新加字段时老数据里没有：逐项宽松解码
    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        let d = AppearancePrefs()
        accent = (try? c.decode(AccentChoice.self, forKey: .accent)) ?? d.accent
        theme = (try? c.decode(ThemeChoice.self, forKey: .theme)) ?? d.theme
        density = (try? c.decode(Density.self, forKey: .density)) ?? d.density
        defaultView = (try? c.decode(ViewMode.self, forKey: .defaultView)) ?? d.defaultView
        defaultCardSize = CardSize.clamp((try? c.decode(Double.self, forKey: .defaultCardSize)) ?? d.defaultCardSize)
        showHidden = (try? c.decode(Bool.self, forKey: .showHidden)) ?? d.showHidden
        showExtensions = (try? c.decode(Bool.self, forKey: .showExtensions)) ?? d.showExtensions
    }

    public static func load(_ backing: KeyValueBacking, key: String = "appearance") -> AppearancePrefs {
        backing.data(forKey: key).flatMap { try? JSONDecoder().decode(AppearancePrefs.self, from: $0) } ?? AppearancePrefs()
    }

    public func save(_ backing: KeyValueBacking, key: String = "appearance") {
        if let d = try? JSONEncoder().encode(self) { backing.set(d, forKey: key) }
    }
}

// MARK: - 设计令牌（§1）

/// 0xRRGGBB 颜色值，浅色与深色各一份。
public struct TokenPair: Equatable, Sendable {
    public let light: UInt32
    public let dark: UInt32
    public init(_ light: UInt32, _ dark: UInt32) { self.light = light; self.dark = dark }
    public func value(dark isDark: Bool) -> UInt32 { isDark ? dark : light }
}

public enum Tokens {
    public static let bg = TokenPair(0xEEF1EE, 0x0F1311)
    public static let win = TokenPair(0xF8FAF8, 0x161B18)
    public static let side = TokenPair(0xF1F4F1, 0x131815)
    public static let surface = TokenPair(0xFFFFFF, 0x1C221E)
    public static let surface2 = TokenPair(0xF4F7F4, 0x212823)
    public static let line = TokenPair(0xE1E7E1, 0x2A322D)
    public static let fg = TokenPair(0x17201A, 0xE8EEE9)
    public static let fg2 = TokenPair(0x5C685F, 0xA3ADA6)
    public static let fg3 = TokenPair(0x8B968E, 0x6F7A72)
    public static let warn = TokenPair(0xC27A12, 0xE0A54A)
    public static let warnSoft = TokenPair(0xFBF0DD, 0x3A2E18)
    public static let danger = TokenPair(0xC8463C, 0xE36B60)

    public static let radiusWindow: Double = 16
    public static let radiusCard: Double = 12
    public static let radiusControl: Double = 8
    public static let sidebarWidth: Double = 248
}

/// 强调色三件套：accent / accent-soft（选中底色）/ accent-ink（选中文字）。
public struct AccentPalette: Equatable, Sendable {
    public let accent: TokenPair
    public let soft: TokenPair
    public let ink: TokenPair

    public static func of(_ c: AccentChoice) -> AccentPalette {
        switch c {
        case .lime: return AccentPalette(accent: TokenPair(0x2F9E57, 0x4CC277), soft: TokenPair(0xE3F3E8, 0x1D3325), ink: TokenPair(0x1F7A40, 0x7FDCA0))
        case .ocean: return AccentPalette(accent: TokenPair(0x2A78C8, 0x5AA6F0), soft: TokenPair(0xE2EEFA, 0x172B40), ink: TokenPair(0x1B5C9E, 0x9CCBFA))
        case .indigo: return AccentPalette(accent: TokenPair(0x5856D6, 0x8E8CF4), soft: TokenPair(0xECEBFB, 0x25243F), ink: TokenPair(0x403EA8, 0xBEBDFA))
        case .coral: return AccentPalette(accent: TokenPair(0xD65F35, 0xF08A63), soft: TokenPair(0xFCEAE2, 0x3D2219), ink: TokenPair(0xA8451E, 0xF7B79C))
        case .graphite: return AccentPalette(accent: TokenPair(0x4B5563, 0xA7B0BB), soft: TokenPair(0xE9ECEF, 0x2A2F35), ink: TokenPair(0x2F3742, 0xD7DDE4))
        }
    }
}

/// 颜色对比度（WCAG 相对亮度），测试用来保证强调色在深浅色下都可读。
public enum Contrast {
    public static func luminance(_ rgb: UInt32) -> Double {
        func ch(_ v: UInt32) -> Double {
            let c = Double(v) / 255
            return c <= 0.03928 ? c / 12.92 : pow((c + 0.055) / 1.055, 2.4)
        }
        return 0.2126 * ch((rgb >> 16) & 0xFF) + 0.7152 * ch((rgb >> 8) & 0xFF) + 0.0722 * ch(rgb & 0xFF)
    }

    public static func ratio(_ a: UInt32, _ b: UInt32) -> Double {
        let la = luminance(a), lb = luminance(b)
        return (Swift.max(la, lb) + 0.05) / (Swift.min(la, lb) + 0.05)
    }
}

// MARK: - 条目排序、过滤与显示

public enum EntryListing {
    /// 隐藏文件：名字以「.」开头。
    public static func isHidden(_ e: JSON) -> Bool { e["name"].str.hasPrefix(".") }

    /// 显示名：关掉「显示扩展名」时去掉文件的扩展名（文件夹、以点开头的名字不动）。
    public static func displayName(_ e: JSON, showExtensions: Bool) -> String {
        let n = e["name"].str
        if showExtensions || e["is_dir"].bool || n.hasPrefix(".") { return n }
        let ext = (n as NSString).pathExtension
        if ext.isEmpty { return n }
        return String(n.dropLast(ext.count + 1))
    }

    /// 种类文字（列表视图「种类」列、排序用）。
    public static func kindText(_ e: JSON) -> String {
        if e["is_dir"].bool { return KitText.t("文件夹", "Folder") }
        let b = FileBadge.of(name: e["name"].str, isDir: false, mime: e["mime"].str)
        return b.kindName
    }

    /// 过滤隐藏文件并排序；文件夹总在前面（与访达、资源管理器的默认一致）。
    public static func arrange(_ items: [JSON], sort: SortKey, ascending: Bool, showHidden: Bool, foldersFirst: Bool = true) -> [JSON] {
        let base = showHidden ? items : items.filter { !isHidden($0) }
        return base.sorted { a, b in
            if foldersFirst && a["is_dir"].bool != b["is_dir"].bool { return a["is_dir"].bool }
            let c = compare(a, b, sort)
            if c == .orderedSame {
                let n = a["name"].str.localizedStandardCompare(b["name"].str)
                return ascending ? n == .orderedAscending : n == .orderedDescending
            }
            return ascending ? c == .orderedAscending : c == .orderedDescending
        }
    }

    static func compare(_ a: JSON, _ b: JSON, _ key: SortKey) -> ComparisonResult {
        func cmp<T: Comparable>(_ x: T, _ y: T) -> ComparisonResult { x < y ? .orderedAscending : (x > y ? .orderedDescending : .orderedSame) }
        switch key {
        case .name: return a["name"].str.localizedStandardCompare(b["name"].str)
        case .modified: return cmp(a["mod_time"].date ?? .distantPast, b["mod_time"].date ?? .distantPast)
        case .size: return cmp(a["size"].int64, b["size"].int64)
        case .kind: return kindText(a).localizedStandardCompare(kindText(b))
        case .path: return a["path"].str.localizedStandardCompare(b["path"].str)
        case .region: return a["extra"]["region"].str.localizedStandardCompare(b["extra"]["region"].str)
        case .storageClass: return a["extra"]["storage_class"].str.localizedStandardCompare(b["extra"]["storage_class"].str)
        case .created: return cmp(a["extra"]["created"].date ?? .distantPast, b["extra"]["created"].date ?? .distantPast)
        }
    }
}

/// 文件类型标签：卡片缩略图区的彩色标签与种类名。PDF 红、文档蓝、表格绿、演示橙、压缩包琥珀、代码灰紫。
public struct FileBadge: Equatable, Sendable {
    public enum Tint: String, Sendable { case red, blue, green, orange, amber, purple, teal, pink, gray }

    public let label: String
    public let tint: Tint
    public let kind: FileKind
    public let kindName: String

    public static func of(name: String, isDir: Bool, mime: String = "") -> FileBadge {
        let kind = FileKind.of(name: name, isDir: isDir, mime: mime)
        let ext = (name as NSString).pathExtension.lowercased()
        let label = ext.isEmpty ? "" : String(ext.uppercased().prefix(4))
        switch ext {
        case "xls", "xlsx", "numbers", "ods", "csv", "tsv":
            return FileBadge(label: label, tint: .green, kind: kind, kindName: KitText.t("表格", "Spreadsheet"))
        case "ppt", "pptx", "key", "odp":
            return FileBadge(label: label, tint: .orange, kind: kind, kindName: KitText.t("演示文稿", "Presentation"))
        default: break
        }
        switch kind {
        case .folder: return FileBadge(label: "", tint: .gray, kind: kind, kindName: KitText.t("文件夹", "Folder"))
        case .pdf: return FileBadge(label: "PDF", tint: .red, kind: kind, kindName: "PDF")
        case .document: return FileBadge(label: label, tint: .blue, kind: kind, kindName: KitText.t("文稿", "Document"))
        case .archive: return FileBadge(label: label, tint: .amber, kind: kind, kindName: KitText.t("压缩包", "Archive"))
        case .code: return FileBadge(label: label, tint: .purple, kind: kind, kindName: KitText.t("代码", "Source code"))
        case .image: return FileBadge(label: label, tint: .teal, kind: kind, kindName: KitText.t("图片", "Image"))
        case .video: return FileBadge(label: label, tint: .pink, kind: kind, kindName: KitText.t("视频", "Video"))
        case .audio: return FileBadge(label: label, tint: .pink, kind: kind, kindName: KitText.t("音频", "Audio"))
        case .markdown, .text: return FileBadge(label: label, tint: .gray, kind: kind, kindName: KitText.t("文本", "Text"))
        case .other: return FileBadge(label: label, tint: .gray, kind: kind, kindName: label.isEmpty ? KitText.t("文件", "File") : KitText.t("\(label) 文件", "\(label) file"))
        }
    }

    /// 颜色（浅色 / 深色），各端同一套。
    public var color: TokenPair {
        switch tint {
        case .red: return TokenPair(0xD94A3D, 0xEF6E61)
        case .blue: return TokenPair(0x2F6FD6, 0x5E9BF2)
        case .green: return TokenPair(0x23955A, 0x45C27E)
        case .orange: return TokenPair(0xE07A2E, 0xF29A57)
        case .amber: return TokenPair(0xC98A12, 0xE5AE3D)
        case .purple: return TokenPair(0x6E6A92, 0xA29DC9)
        case .teal: return TokenPair(0x1F8E8E, 0x46BDBD)
        case .pink: return TokenPair(0xC24C86, 0xE57BAE)
        case .gray: return TokenPair(0x6B756E, 0x9AA49D)
        }
    }
}

// MARK: - 列表视图的列（§3）

public enum ListColumn: String, Codable, CaseIterable, Sendable {
    case name, modified, size, kind, path, hash, storageClass, region, created

    public var title: String {
        switch self {
        case .name: return KitText.t("名称", "Name")
        case .modified: return KitText.t("修改日期", "Date Modified")
        case .size: return KitText.t("大小", "Size")
        case .kind: return KitText.t("种类", "Kind")
        case .path: return KitText.t("路径", "Path")
        case .hash: return KitText.t("哈希", "Hash")
        case .storageClass: return KitText.t("存储类别", "Storage Class")
        case .region: return KitText.t("地域", "Region")
        case .created: return KitText.t("创建时间", "Created")
        }
    }

    public var sortKey: SortKey? {
        switch self {
        case .name: return .name
        case .modified: return .modified
        case .size: return .size
        case .kind: return .kind
        case .path: return .path
        case .storageClass: return .storageClass
        case .region: return .region
        case .created: return .created
        case .hash: return nil
        }
    }

    public var minWidth: Double { self == .name ? 160 : 64 }
    public var maxWidth: Double { self == .name ? 900 : 480 }
    public var defaultWidth: Double {
        switch self {
        case .name: return 280
        case .modified, .created: return 150
        case .size: return 88
        case .kind: return 110
        case .path: return 240
        case .hash: return 180
        case .storageClass: return 120
        case .region: return 130
        }
    }
    /// 右对齐（数字）。
    public var trailing: Bool { self == .size }
}

/// 列表的显示列与列宽（全局记住一份普通目录的，一份存储桶列表的）。
public struct ColumnLayout: Codable, Equatable, Sendable {
    public var visible: [ListColumn]
    public var widths: [String: Double]

    public init(visible: [ListColumn], widths: [String: Double] = [:]) {
        self.visible = visible
        self.widths = widths
    }

    public static let files = ColumnLayout(visible: [.name, .modified, .size, .kind], widths: [:])
    public static let buckets = ColumnLayout(visible: [.name, .region, .storageClass, .created], widths: [:])
    public static let search = ColumnLayout(visible: [.name, .path, .modified, .size], widths: [:])

    /// 可选的列（名称总在且在最前）。
    public static func optional(buckets: Bool) -> [ListColumn] {
        buckets ? [.region, .storageClass, .created, .modified] : [.modified, .size, .kind, .path, .hash, .storageClass]
    }

    public func width(_ c: ListColumn) -> Double { widths[c.rawValue].map { Swift.min(c.maxWidth, Swift.max(c.minWidth, $0)) } ?? c.defaultWidth }

    public mutating func resize(_ c: ListColumn, to w: Double) {
        widths[c.rawValue] = Swift.min(c.maxWidth, Swift.max(c.minWidth, w.isFinite ? w : c.defaultWidth))
    }

    public mutating func toggle(_ c: ListColumn) {
        guard c != .name else { return }
        if let i = visible.firstIndex(of: c) {
            visible.remove(at: i)
        } else {
            // 按 allCases 的顺序插入
            let order = ListColumn.allCases
            let pos = visible.firstIndex { order.firstIndex(of: $0)! > order.firstIndex(of: c)! } ?? visible.count
            visible.insert(c, at: pos)
        }
        if !visible.contains(.name) { visible.insert(.name, at: 0) }
    }

    /// 总宽度（名称列按可用宽度撑满剩余部分）。
    /// 名称列：撑满可用宽度的剩余部分；不够时不小于用户拖出的宽度（没拖过时 200），再不够就横向滚动。
    public func nameWidth(available: Double) -> Double {
        let others = visible.filter { $0 != .name }.reduce(0) { $0 + width($1) }
        let floor = widths[ListColumn.name.rawValue] != nil ? width(.name) : 200
        return Swift.max(floor, available - others)
    }

    public func totalWidth(available: Double) -> Double {
        visible.filter { $0 != .name }.reduce(0) { $0 + width($1) } + nameWidth(available: available)
    }
}

// MARK: - 目录缓存（§6：先显示上次内容，后台刷新后替换）

public final class DirectoryCache: @unchecked Sendable {
    public struct Entry: Sendable {
        public var items: [JSON]
        public var cursor: String?
        public var fetched: Date
    }

    private let lock = NSLock()
    private var map: [String: Entry] = [:]
    private var order: [String] = []
    private let capacity: Int

    public init(capacity: Int = 200) { self.capacity = capacity }

    public func get(_ dir: String) -> Entry? {
        lock.lock(); defer { lock.unlock() }
        guard let e = map[dir] else { return nil }
        touch(dir)
        return e
    }

    public func put(_ dir: String, items: [JSON], cursor: String?, at: Date = Date()) {
        lock.lock(); defer { lock.unlock() }
        map[dir] = Entry(items: items, cursor: cursor, fetched: at)
        touch(dir)
        while order.count > capacity {
            let old = order.removeFirst()
            map.removeValue(forKey: old)
        }
    }

    /// 某目录变了：只标记为过期（保留内容以便先显示），下次打开时照常后台刷新。
    public func invalidate(_ dir: String) {
        lock.lock(); defer { lock.unlock() }
        if var e = map[dir] { e.fetched = .distantPast; map[dir] = e }
    }

    /// 存储被删除 / 改名：去掉它下面的全部缓存。
    public func removeTree(_ prefix: String) {
        lock.lock(); defer { lock.unlock() }
        let keys = map.keys.filter { $0 == prefix || $0.hasPrefix(prefix + "/") }
        for k in keys { map.removeValue(forKey: k) }
        order.removeAll { keys.contains($0) }
    }

    public var count: Int { lock.lock(); defer { lock.unlock() }; return map.count }

    private func touch(_ dir: String) {
        order.removeAll { $0 == dir }
        order.append(dir)
    }
}

/// 加载阶段（§6）：缓存先显示 + 顶栏小进度；没缓存时骨架；超过 10 秒提示网盘慢；失败在内容区显示原因。
public enum LoadPhase: Equatable, Sendable {
    case idle
    /// 没有缓存，正在读取（骨架）。slow 为超过 10 秒。
    case skeleton(slow: Bool)
    /// 有缓存的内容在显示，后台刷新中。
    case refreshing
    case failed(String)

    public static let slowAfter: TimeInterval = 10

    public static func start(hasCache: Bool) -> LoadPhase { hasCache ? .refreshing : .skeleton(slow: false) }
}

// MARK: - 前进后退历史

public struct NavHistory: Codable, Equatable, Sendable {
    public private(set) var current: String
    public private(set) var back: [String] = []
    public private(set) var forward: [String] = []

    public init(_ start: String) { current = start }

    public var canBack: Bool { !back.isEmpty }
    public var canForward: Bool { !forward.isEmpty }

    public mutating func go(_ dir: String) {
        guard dir != current else { return }
        back.append(current)
        if back.count > 100 { back.removeFirst() }
        forward.removeAll()
        current = dir
    }

    @discardableResult public mutating func goBack() -> String? {
        guard let p = back.popLast() else { return nil }
        forward.append(current)
        current = p
        return p
    }

    @discardableResult public mutating func goForward() -> String? {
        guard let n = forward.popLast() else { return nil }
        back.append(current)
        current = n
        return n
    }

    /// 上一级（统一路径不越过存储根）。
    public var parent: String? {
        let c = Paths.components(current)
        return c.count > 1 ? Paths.parent(current) : nil
    }
}

// MARK: - 复制粘贴（§7）

/// 应用内剪贴板的内容：统一路径 + 是否剪切。
public struct ClipboardItems: Codable, Equatable, Sendable {
    public var paths: [String]
    public var cut: Bool
    public init(paths: [String], cut: Bool) { self.paths = paths; self.cut = cut }

    /// 系统剪贴板上用的私有类型的数据。
    public func encoded() -> Data { (try? JSONEncoder().encode(self)) ?? Data() }
    public static func decode(_ d: Data) -> ClipboardItems? { try? JSONDecoder().decode(ClipboardItems.self, from: d) }

    public static let typeIdentifier = "cn.lemonit.lemunidrive.items"
}

/// 一次粘贴要做的操作。
public struct PasteOp: Equatable, Sendable {
    public var src: String
    public var dst: String
    public var move: Bool
    /// 冲突处理：error（询问用户）/ rename（同一目录复制出副本）。
    public var conflict: String

    public init(src: String, dst: String, move: Bool, conflict: String) {
        self.src = src
        self.dst = dst
        self.move = move
        self.conflict = conflict
    }
}

public enum PastePlan {
    /// 计算粘贴到 target 的操作；跳过粘到自己里面、剪切到原目录这类无意义的项。
    public static func make(_ items: ClipboardItems, into target: String) -> (ops: [PasteOp], skipped: [String]) {
        var ops: [PasteOp] = []
        var skipped: [String] = []
        for p in items.paths where !p.isEmpty {
            if target == p || target.hasPrefix(p + "/") { skipped.append(p); continue }
            let sameDir = Paths.parent(p) == target
            if sameDir && items.cut { skipped.append(p); continue }
            if Paths.components(p).count < 2 || Paths.components(target).isEmpty { skipped.append(p); continue }
            ops.append(PasteOp(src: p, dst: Paths.join(target, Paths.base(p)), move: items.cut, conflict: sameDir ? "rename" : "error"))
        }
        return (ops, skipped)
    }
}

// MARK: - 存储（侧栏卡片、账号型存储 §8）

public enum StorageKinds {
    public static let accountDrivers: Set<String> = ["cos_account", "oss_account", "s3_account"]

    public static func isAccount(_ driver: String) -> Bool { accountDrivers.contains(driver) || driver.hasSuffix("_account") }

    /// 账号型存储的根目录第一层是存储桶。
    public static func isBucketList(dir: String, driver: String) -> Bool {
        isAccount(driver) && Paths.components(dir).count == 1
    }

    /// 侧栏卡片副标题：账号型「N 个存储桶」，有容量时「已用 / 共」，否则驱动名。
    public static func subtitle(driver: String, driverName: String, buckets: Int?, used: Int64, total: Int64) -> String {
        if isAccount(driver) {
            guard let n = buckets else { return driverName }
            return KitText.t("\(n) 个存储桶", n == 1 ? "1 bucket" : "\(n) buckets")
        }
        if total > 0 { return KitText.t("\(Fmt.bytes(used)) / \(Fmt.bytes(total))", "\(Fmt.bytes(used)) of \(Fmt.bytes(total))") }
        if used > 0 { return KitText.t("已用 \(Fmt.bytes(used))", "\(Fmt.bytes(used)) used") }
        return driverName
    }

    /// 容量条比例（没有总量时为 nil）。
    public static func usage(used: Int64, total: Int64) -> Double? {
        guard total > 0 else { return nil }
        return Swift.min(1, Swift.max(0, Double(used) / Double(total)))
    }
}

/// 侧栏存储卡片的品牌色方块：两字以内缩写 + 品牌色。
public enum DriverBrand {
    public static func abbreviation(driver: String, name: String) -> String {
        switch driver {
        case "baidu": return KitText.t("百度", "BD")
        case "aliyundrive": return KitText.t("阿里", "AL")
        case "cloud115": return "115"
        case "pan123": return "123"
        case "quark": return KitText.t("夸克", "QK")
        case "uc": return "UC"
        case "tianyi": return KitText.t("天翼", "TY")
        case "onedrive": return "OD"
        case "googledrive": return "GD"
        case "dropbox": return "DB"
        case "s3", "s3_account": return "S3"
        case "cos", "cos_account": return "COS"
        case "oss", "oss_account": return "OSS"
        case "azureblob": return "AZ"
        case "webdav": return "DAV"
        case "ftp": return "FTP"
        case "sftp": return "SSH"
        case "smb": return "SMB"
        case "local": return KitText.t("本机", "PC")
        case "lemuni": return "LD"
        default: break
        }
        let t = name.trimmingCharacters(in: .whitespaces)
        guard let f = t.first else { return "?" }
        if f.isASCII { return String(t.prefix(2)).uppercased() }
        return String(t.prefix(2))
    }

    public static func color(_ driver: String) -> UInt32 {
        switch driver {
        case "baidu": return 0x2F5BEA
        case "aliyundrive": return 0xF26B1D
        case "cloud115": return 0x2B7DE9
        case "pan123": return 0x3C8CF0
        case "quark": return 0x4A5CF0
        case "uc": return 0xF2802A
        case "tianyi": return 0x2E86DE
        case "onedrive": return 0x1F6FD0
        case "googledrive": return 0x1E8E3E
        case "dropbox": return 0x0061FE
        case "s3", "s3_account": return 0xE07B1A
        case "cos", "cos_account": return 0x2C6BE8
        case "oss", "oss_account": return 0xEE6A1F
        case "azureblob": return 0x1B7FD6
        case "webdav", "ftp", "sftp", "smb": return 0x5E6B63
        case "local": return 0x3A8F5C
        case "lemuni": return 0x2F9E57
        default:
            // 未知驱动：按名字散列到一组柔和的颜色上
            let palette: [UInt32] = [0x3B82C4, 0x8B5CF6, 0x0E9F8E, 0xD9653B, 0x5C7C3A, 0xB04F8C]
            let h = driver.unicodeScalars.reduce(0) { ($0 &* 31 &+ Int($1.value)) & 0xFFFF }
            return palette[h % palette.count]
        }
    }
}
