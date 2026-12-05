import Combine
import Foundation

// 分享链接：识别、浏览、转存（docs/spec.md §8.4）。
//
// 这里是与界面无关的部分：
//   ShareText          本地的轻量判断（文本里有没有像地址的东西、附近的提取码），只用来决定要不要调 /shares/parse、预填提取码；
//                      哪个网盘、能不能支持一律以内核 /shares/parse 的结果为准。
//   ShareService       /shares/parse、/shares/inspect、/shares/save 三个接口（ShareAPI 是真实实现，测试与离屏自测用假的）。
//   ShareTree          对话框里的勾选目录树：逐级加载、分页、三态勾选、已选数量与大小、转存参数。
//   ShareDialogModel   对话框的状态机（解析 → 打开 → 浏览 → 选目标 → 转存）与各种错误状态。
//
// 提取码、分享令牌只在内存里，不写日志、不落盘（「上次转存目录」只记统一路径）。

// MARK: - 文本

public enum ShareText {
    /// 文本里是否有像网址的片段（http(s):// 或「域名/路径」），用于粘贴时决定要不要交给内核识别。
    public static func mayContainLink(_ text: String) -> Bool {
        let t = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !t.isEmpty, t.count <= 8192 else { return false }
        if t.range(of: "https?://", options: [.regularExpression, .caseInsensitive]) != nil { return true }
        return t.range(of: #"[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+/[^\s]+"#, options: .regularExpression) != nil
    }

    /// 按 spec §8.4「识别」的规则从文本里找提取码，用于预填输入框：
    /// 地址参数 pwd / password / passcode 优先；否则取地址后 60 个字符内「提取码 / 访问码 / 密码 / 提取 / code / pwd」后面的 4–8 位字母数字。
    /// 找不到时返回空串。内核会按同一规则再识别一次（调用方显式给的提取码最优先）。
    public static func password(in text: String) -> String {
        let ns = text as NSString
        guard let urlRE = try? NSRegularExpression(pattern: #"(?:https?://)?(?:[A-Za-z0-9-]+\.)+[A-Za-z]{2,}(?::\d+)?/[^\s，。；、）)」"'<>]*"#,
                                                   options: [.caseInsensitive]),
              let codeRE = try? NSRegularExpression(pattern: #"(?:提取码|访问码|密码|提取|code|pwd)\s*[:：=]?\s*([A-Za-z0-9]{4,8})(?![A-Za-z0-9])"#,
                                                    options: [.caseInsensitive])
        else { return "" }
        let matches = urlRE.matches(in: text, range: NSRange(location: 0, length: ns.length))
        for m in matches {
            let raw = ns.substring(with: m.range)
            let s = raw.lowercased().hasPrefix("http") ? raw : "https://" + raw
            if let c = URLComponents(string: s) {
                for q in c.queryItems ?? [] where ["pwd", "password", "passcode"].contains(q.name.lowercased()) {
                    if let v = q.value, v.range(of: #"^[A-Za-z0-9]{3,12}$"#, options: .regularExpression) != nil { return v }
                }
            }
            let start = m.range.location + m.range.length
            let len = min(60, ns.length - start)
            guard len > 0 else { continue }
            let window = NSRange(location: start, length: len)
            if let c = codeRE.firstMatch(in: text, range: window), c.numberOfRanges > 1 {
                return ns.substring(with: c.range(at: 1))
            }
        }
        // 没有地址（只粘贴了「提取码：xxxx」这一行）时也认
        if matches.isEmpty, let c = codeRE.firstMatch(in: text, range: NSRange(location: 0, length: ns.length)), c.numberOfRanges > 1 {
            return ns.substring(with: c.range(at: 1))
        }
        return ""
    }

    /// 分享里的名字是外部数据：去掉控制字符（含换行、方向控制符），防止把界面排乱。
    public static func clean(_ s: String) -> String {
        String(String.UnicodeScalarView(s.unicodeScalars.filter { u in
            !(CharacterSet.controlCharacters.contains(u) || (0x202A...0x202E).contains(u.value) || (0x2066...0x2069).contains(u.value))
        }))
    }
}

// MARK: - 接口模型

/// /shares/parse 返回的一个链接。
public struct ShareLink: Equatable, Sendable {
    public var provider: String
    public var providerName: String
    public var supported: Bool
    public var url: String
    public var id: String
    public var hasPassword: Bool
    public var subPath: String

    public init(provider: String, providerName: String, supported: Bool, url: String, id: String = "", hasPassword: Bool = false, subPath: String = "") {
        self.provider = provider
        self.providerName = providerName
        self.supported = supported
        self.url = url
        self.id = id
        self.hasPassword = hasPassword
        self.subPath = subPath
    }

    public init(json j: JSON) {
        self.init(provider: j["provider"].str, providerName: ShareText.clean(j["provider_name"].str), supported: j["supported"].bool,
                  url: j["url"].str, id: j["id"].str, hasPassword: j["has_password"].bool, subPath: j["sub_path"].str)
    }
}

/// 分享信息（info）。
public struct ShareInfo: Equatable, Sendable {
    public var title: String
    public var owner: String
    public var created: Date?
    public var expires: Date?
    /// 网盘给出的文件数 / 总大小，没有时为 -1。
    public var fileCount: Int64
    public var totalSize: Int64

    public init(title: String = "", owner: String = "", created: Date? = nil, expires: Date? = nil, fileCount: Int64 = -1, totalSize: Int64 = -1) {
        self.title = title
        self.owner = owner
        self.created = created
        self.expires = expires
        self.fileCount = fileCount
        self.totalSize = totalSize
    }

    public init(json j: JSON) {
        self.init(title: ShareText.clean(j["title"].str), owner: ShareText.clean(j["owner"].str), created: j["created"].date, expires: j["expires"].date,
                  fileCount: j["file_count"].isNull ? -1 : j["file_count"].int64, totalSize: j["total_size"].isNull ? -1 : j["total_size"].int64)
    }
}

/// 分享里的一个条目。path 是分享内路径（以 / 开头）。
public struct ShareNode: Equatable, Sendable, Identifiable {
    public var id: String { path }
    public var path: String
    public var name: String
    public var isDir: Bool
    /// 目录为 -1（未知）。
    public var size: Int64
    public var modified: Date?

    public init(path: String, name: String, isDir: Bool, size: Int64 = -1, modified: Date? = nil) {
        self.path = path
        self.name = name
        self.isDir = isDir
        self.size = isDir ? -1 : size
        self.modified = modified
    }

    public init(json j: JSON) {
        let name = ShareText.clean(j["name"].str)
        self.init(path: j["path"].str, name: name.isEmpty ? Paths.base(j["path"].str) : name, isDir: j["is_dir"].bool,
                  size: j["size"].isNull ? -1 : j["size"].int64, modified: j["mod_time"].date)
    }
}

/// /shares/inspect 的结果。
public struct ShareInspectResult: Sendable {
    public var provider: String
    public var providerName: String
    public var link: String
    public var info: ShareInfo
    public var path: String
    public var entries: [ShareNode]
    public var nextCursor: String
    public var truncated: Bool
    public var openedVia: String
    public var canSaveTo: [String]

    public init(provider: String, providerName: String, link: String, info: ShareInfo, path: String, entries: [ShareNode],
                nextCursor: String = "", truncated: Bool = false, openedVia: String = "anonymous", canSaveTo: [String] = []) {
        self.provider = provider
        self.providerName = providerName
        self.link = link
        self.info = info
        self.path = path
        self.entries = entries
        self.nextCursor = nextCursor
        self.truncated = truncated
        self.openedVia = openedVia
        self.canSaveTo = canSaveTo
    }

    public init(json j: JSON) {
        self.init(provider: j["provider"].str, providerName: ShareText.clean(j["provider_name"].str), link: j["link"].str,
                  info: ShareInfo(json: j["info"]), path: j["path"].string ?? "/", entries: j["entries"].array.map(ShareNode.init(json:)),
                  nextCursor: j["next_cursor"].str, truncated: j["truncated"].bool, openedVia: j["opened_via"].str,
                  canSaveTo: j["can_save_to"].stringArray)
    }
}

/// /shares/inspect 的参数。
public struct ShareInspectRequest: Equatable, Sendable {
    public var text: String
    public var password: String
    public var index: Int?
    public var path: String
    public var cursor: String
    public var viaStorage: String

    public init(text: String, password: String = "", index: Int? = nil, path: String = "/", cursor: String = "", viaStorage: String = "") {
        self.text = text
        self.password = password
        self.index = index
        self.path = path
        self.cursor = cursor
        self.viaStorage = viaStorage
    }

    public var body: JSON {
        var b: JSON = ["text": JSON(text), "path": JSON(path), "depth": 1, "max_entries": 500]
        if !password.isEmpty { b["password"] = JSON(password) }
        if let index { b["index"] = JSON(index) }
        if !cursor.isEmpty { b["cursor"] = JSON(cursor) }
        if !viaStorage.isEmpty { b["via_storage"] = JSON(viaStorage) }
        return b
    }
}

/// /shares/save 的参数。
public struct ShareSaveRequest: Equatable, Sendable {
    public var text: String
    public var password: String
    public var index: Int?
    /// 为空且 all 为 true 时转存全部。
    public var paths: [String]
    public var all: Bool
    /// 统一路径 /<存储>/<目录>。
    public var target: String
    public var conflict: String
    /// 跨网盘时的中转存储（同网盘时为空）。
    public var viaStorage: String

    public init(text: String, password: String = "", index: Int? = nil, paths: [String] = [], all: Bool = false, target: String,
                conflict: String = "rename", viaStorage: String = "") {
        self.text = text
        self.password = password
        self.index = index
        self.paths = paths
        self.all = all
        self.target = target
        self.conflict = conflict
        self.viaStorage = viaStorage
    }

    public var body: JSON {
        var b: JSON = ["text": JSON(text), "target": JSON(target), "conflict": JSON(conflict)]
        if !password.isEmpty { b["password"] = JSON(password) }
        if let index { b["index"] = JSON(index) }
        if all { b["all"] = true } else { b["paths"] = .array(paths.map { JSON($0) }) }
        if !viaStorage.isEmpty { b["via_storage"] = JSON(viaStorage) }
        return b
    }
}

public protocol ShareService: Sendable {
    func parse(_ text: String) async throws -> [ShareLink]
    func inspect(_ req: ShareInspectRequest) async throws -> ShareInspectResult
    /// 返回任务（kind = share_save）。
    func save(_ req: ShareSaveRequest) async throws -> JSON
}

/// 真实接口（POST /api/v1/shares/*）。
public struct ShareAPI: ShareService {
    public let client: LemuniClient
    public init(client: LemuniClient) { self.client = client }

    public func parse(_ text: String) async throws -> [ShareLink] {
        let r = try await client.post("/shares/parse", ["text": JSON(text)], timeout: 15)
        return r["links"].array.map(ShareLink.init(json:))
    }

    public func inspect(_ req: ShareInspectRequest) async throws -> ShareInspectResult {
        ShareInspectResult(json: try await client.post("/shares/inspect", req.body, timeout: 90))
    }

    public func save(_ req: ShareSaveRequest) async throws -> JSON {
        let r = try await client.post("/shares/save", req.body, timeout: 90)
        return r["task"].isNull ? r : r["task"]
    }
}

// MARK: - 勾选目录树

public enum CheckState: Equatable, Sendable { case off, mixed, on }

/// 对话框里带勾选框的目录树。selection 是规范化的：其中任何一项的祖先都不在其中；含 root 表示「全部」。
public struct ShareTree: Equatable, Sendable {
    public private(set) var root: String
    /// 目录 → 已加载的子项（按加载顺序）。
    public private(set) var children: [String: [ShareNode]] = [:]
    /// 目录 → 下一页游标（有值表示还有更多）。
    public private(set) var next: [String: String] = [:]
    public var expanded: Set<String> = []
    public var loading: Set<String> = []
    /// 目录 → 加载失败原因（展开子目录失败时就地显示，可重试）。
    public var errors: [String: String] = [:]
    public private(set) var selection: Set<String> = []
    private var nodes: [String: ShareNode] = [:]

    public init(root: String = "/") { self.root = root }

    public static func isAncestor(_ a: String, of p: String) -> Bool {
        if a == p { return false }
        return a == "/" ? p.hasPrefix("/") : p.hasPrefix(a + "/")
    }

    public func node(_ path: String) -> ShareNode? { nodes[path] }
    public func isLoaded(_ dir: String) -> Bool { children[dir] != nil }
    public func hasMore(_ dir: String) -> Bool { !(next[dir] ?? "").isEmpty }
    public func cursor(_ dir: String) -> String { next[dir] ?? "" }
    /// 目录已经完整加载（全部分页）。
    public func isComplete(_ dir: String) -> Bool { isLoaded(dir) && !hasMore(dir) }

    /// 收到一页：append = 是「加载更多」的结果。
    public mutating func receive(dir: String, entries: [ShareNode], next cursor: String, append: Bool) {
        var list = append ? (children[dir] ?? []) : []
        var seen = Set(list.map(\.path))
        for e in entries where !seen.contains(e.path) {
            list.append(e)
            seen.insert(e.path)
            nodes[e.path] = e
        }
        children[dir] = list
        next[dir] = cursor.isEmpty ? nil : cursor
        loading.remove(dir)
        errors[dir] = nil
    }

    /// 重新打开（换了链接或提取码）。
    public mutating func reset(root: String) {
        self = ShareTree(root: root)
    }

    // MARK: 勾选

    public func state(_ path: String) -> CheckState {
        if selection.contains(path) || selection.contains(where: { Self.isAncestor($0, of: path) }) { return .on }
        if selection.contains(where: { Self.isAncestor(path, of: $0) }) { return .mixed }
        return .off
    }

    public var allSelected: Bool { selection.contains(root) }

    public mutating func selectAll(_ on: Bool) {
        selection = on ? [root] : []
    }

    /// 勾选 / 取消。取消一个「祖先已整体勾选」的条目时，需要把祖先拆成它下面已加载的子项；
    /// 拆分路径上某个目录还没加载完全部分页时返回该目录（调用方加载完再调一次），否则返回 nil。
    @discardableResult
    public mutating func toggle(_ path: String) -> String? {
        switch state(path) {
        case .off, .mixed:
            selection = selection.filter { !Self.isAncestor(path, of: $0) }
            selection.insert(path)
            collapseUp(from: path)
            return nil
        case .on:
            if selection.remove(path) != nil { return nil }
            guard let anc = selection.first(where: { Self.isAncestor($0, of: path) }) else { return nil }
            // anc → … → parent(path) 每一层都要完整加载
            var chain: [String] = []
            var d = Paths.parent(path)
            while true {
                chain.append(d)
                if d == anc || d == "/" { break }
                d = Paths.parent(d)
            }
            chain.reverse()
            for dir in chain where !isComplete(dir) { return dir }
            selection.remove(anc)
            for (i, dir) in chain.enumerated() {
                let keep = i + 1 < chain.count ? chain[i + 1] : path
                for c in children[dir] ?? [] where c.path != keep { selection.insert(c.path) }
            }
            return nil
        }
    }

    /// 一个目录的子项全部勾上（且该目录已完整加载）时，合并成勾选该目录本身。
    private mutating func collapseUp(from path: String) {
        var p = path
        while p != root {
            let parent = Paths.parent(p)
            guard isComplete(parent), let kids = children[parent], !kids.isEmpty,
                  kids.allSatisfy({ selection.contains($0.path) }) else { return }
            for k in kids { selection.remove(k.path) }
            selection.insert(parent)
            p = parent
        }
    }

    // MARK: 统计与转存参数

    public struct Summary: Equatable, Sendable {
        /// 勾选的条目数（目录算一项）。
        public var items: Int
        public var files: Int
        public var dirs: Int
        /// 已知部分的大小。
        public var bytes: Int64
        /// 有目录内容没加载、大小不全时为 false。
        public var exact: Bool
    }

    /// 已选数量与大小。勾了「全部」时用分享信息里的统计（有的话）。
    public func summary(info: ShareInfo? = nil) -> Summary {
        if allSelected, let info, info.fileCount >= 0, info.totalSize >= 0 {
            return Summary(items: Int(info.fileCount), files: Int(info.fileCount), dirs: 0, bytes: info.totalSize, exact: true)
        }
        var s = Summary(items: 0, files: 0, dirs: 0, bytes: 0, exact: true)
        let tops = allSelected ? (children[root] ?? []).map(\.path) : Array(selection)
        if allSelected && !isComplete(root) { s.exact = false }
        for p in tops {
            s.items += 1
            guard let n = nodes[p] else { s.exact = false; continue }
            if n.isDir {
                s.dirs += 1
                let (b, ok) = subtreeBytes(p)
                s.bytes += b
                if !ok { s.exact = false }
            } else {
                s.files += 1
                if n.size >= 0 { s.bytes += n.size } else { s.exact = false }
            }
        }
        return s
    }

    private func subtreeBytes(_ dir: String) -> (Int64, Bool) {
        guard isComplete(dir), let kids = children[dir] else { return (0, false) }
        var total: Int64 = 0
        var ok = true
        for k in kids {
            if k.isDir {
                let (b, o) = subtreeBytes(k.path)
                total += b
                ok = ok && o
            } else if k.size >= 0 {
                total += k.size
            } else {
                ok = false
            }
        }
        return (total, ok)
    }

    /// 转存参数：全部 → (all: true)；否则勾选的分享内路径（排序，便于核对）。
    public var saveSelection: (all: Bool, paths: [String]) {
        if allSelected { return (true, []) }
        return (false, selection.sorted())
    }

    // MARK: 显示

    /// 一行：条目或「加载更多 / 正在加载 / 失败」。
    public enum Row: Equatable, Identifiable, Sendable {
        case node(ShareNode, depth: Int)
        case more(dir: String, depth: Int)
        case loading(dir: String, depth: Int)
        case failed(dir: String, message: String, depth: Int)
        case empty(dir: String, depth: Int)

        public var id: String {
            switch self {
            case .node(let n, _): return n.path
            case .more(let d, _): return "more:" + d
            case .loading(let d, _): return "loading:" + d
            case .failed(let d, _, _): return "failed:" + d
            case .empty(let d, _): return "empty:" + d
            }
        }
    }

    /// 展开后的可见行（深度优先）。
    public var rows: [Row] {
        var out: [Row] = []
        func walk(_ dir: String, _ depth: Int) {
            if let kids = children[dir] {
                if kids.isEmpty && !hasMore(dir) && dir != root { out.append(.empty(dir: dir, depth: depth)) }
                for k in kids {
                    out.append(.node(k, depth: depth))
                    if k.isDir && expanded.contains(k.path) { walk(k.path, depth + 1) }
                }
            }
            if loading.contains(dir) {
                out.append(.loading(dir: dir, depth: depth))
            } else if let e = errors[dir] {
                out.append(.failed(dir: dir, message: e, depth: depth))
            } else if hasMore(dir) {
                out.append(.more(dir: dir, depth: depth))
            }
        }
        walk(root, 0)
        return out
    }
}

// MARK: - 目标存储

/// 对话框可选的存储（来自根目录列表）。
public struct ShareStorage: Equatable, Sendable, Identifiable {
    public var id: String { name }
    public var name: String
    public var driver: String
    public var driverName: String
    public var isRemote: Bool

    public init(name: String, driver: String, driverName: String = "", isRemote: Bool = false) {
        self.name = name
        self.driver = driver
        self.driverName = driverName
        self.isRemote = isRemote
    }
}

/// 每个存储「上次转存到的目录」（统一路径），保存在 UserDefaults。不含任何提取码或链接。
public final class ShareTargetMemory: @unchecked Sendable {
    private let defaults: UserDefaults?
    private var mem: [String: String] = [:]
    private let lock = NSLock()

    public init(defaults: UserDefaults? = .standard) { self.defaults = defaults }

    public func last(storage: String) -> String? {
        lock.lock(); defer { lock.unlock() }
        if let d = defaults { return d.string(forKey: "share.lastTarget." + storage) }
        return mem[storage]
    }

    public func remember(_ path: String) {
        let s = Paths.components(path).first ?? ""
        guard !s.isEmpty else { return }
        lock.lock(); defer { lock.unlock() }
        if let d = defaults { d.set(path, forKey: "share.lastTarget." + s) } else { mem[s] = path }
    }
}

// MARK: - 对话框状态机

public enum SharePhase: Equatable, Sendable {
    /// 还没有输入。
    case empty
    /// 输入的文字里没有识别出分享链接。
    case notLink
    case parsing
    /// 识别出了网盘但暂不支持（显示网盘名）。
    case unsupported(name: String)
    case opening
    /// 需要提取码（wrong = 已经给了但不对）。
    case needsPassword(wrong: Bool, message: String)
    case unavailable(message: String)
    /// 网盘要求人工验证：在浏览器里打开链接完成验证后重试。
    case verification(message: String, url: String)
    /// 没有可用的同网盘已登录存储（引导去添加）。
    case noStorage(provider: String, name: String, message: String)
    case failed(message: String)
    case ready
}

@MainActor
public final class ShareDialogModel: ObservableObject {
    public let service: ShareService?
    public let memory: ShareTargetMemory

    /// 链接（或含链接的整段文字）。
    @Published public var text: String = ""
    @Published public var password: String = ""
    @Published public var autoPassword: String = ""
    @Published public var phase: SharePhase = .empty
    @Published public var links: [ShareLink] = []
    /// 当前处理的链接在 links 里的序号（多个链接时可切换）。
    @Published public var linkIndex: Int = 0
    @Published public var provider: String = ""
    @Published public var providerName: String = ""
    @Published public var linkURL: String = ""
    @Published public var info = ShareInfo()
    @Published public var openedVia: String = ""
    @Published public var canSaveTo: [String] = []
    @Published public var tree = ShareTree()
    @Published public var storages: [ShareStorage] = []
    /// 目标：统一路径 /<存储>/<目录>。
    @Published public var target: String = ""
    /// 用户自己选过目标后不再自动改。
    @Published public var targetChosen = false
    @Published public var relay: String = ""
    @Published public var conflict: String = "rename"
    @Published public var saving = false
    @Published public var saveError: String?

    private var parseTask: Task<Void, Never>?
    private var generation = 0

    public init(service: ShareService?, memory: ShareTargetMemory = ShareTargetMemory()) {
        self.service = service
        self.memory = memory
    }

    // MARK: 派生

    public var currentLink: ShareLink? { links.indices.contains(linkIndex) ? links[linkIndex] : nil }
    public var supportedLinks: [(Int, ShareLink)] { links.enumerated().filter { $0.element.supported }.map { ($0.offset, $0.element) } }

    public var targetStorage: String { Paths.components(target).first ?? "" }
    public var targetStorageInfo: ShareStorage? { storages.first { $0.name == targetStorage } }

    /// 目标不是分享所在网盘（或是远程服务器上的存储）：要先转存到中转存储再经本机复制。
    public var crossDrive: Bool {
        guard !target.isEmpty else { return false }
        if canSaveTo.contains(targetStorage) { return false }
        guard let s = targetStorageInfo else { return true }
        return s.isRemote || s.driver != provider
    }

    public var summary: ShareTree.Summary { tree.summary(info: info) }

    /// 「转存」按钮可用。
    public var canSave: Bool {
        guard phase == .ready, !saving, !target.isEmpty, targetStorage != "", !tree.selection.isEmpty else { return false }
        if canSaveTo.isEmpty { return false }
        if crossDrive && relay.isEmpty { return false }
        return true
    }

    /// 打开成功但没有能直接转存的同网盘存储（匿名打开的）：只能看，不能转存。
    public var readOnlyBrowse: Bool { phase == .ready && canSaveTo.isEmpty }

    // MARK: 输入

    /// 输入框文字变了：稍等再交给内核识别（不联网）。
    public func textChanged() {
        let auto = ShareText.password(in: text)
        if password.isEmpty || password == autoPassword { password = auto }
        autoPassword = auto
        parseTask?.cancel()
        let t = text
        parseTask = Task { [weak self] in
            try? await Task.sleep(nanoseconds: 350_000_000)
            guard !Task.isCancelled else { return }
            await self?.parse(t, open: true)
        }
    }

    /// 直接给一段文字（粘贴进来的、系统分享进来的）并立即识别、打开。
    public func start(text t: String) {
        text = t
        let auto = ShareText.password(in: t)
        password = auto
        autoPassword = auto
        parseTask?.cancel()
        parseTask = Task { [weak self] in await self?.parse(t, open: true) }
    }

    func parse(_ t: String, open: Bool) async {
        guard let service else { return }
        let trimmed = t.trimmingCharacters(in: .whitespacesAndNewlines)
        generation += 1
        let gen = generation
        if trimmed.isEmpty { phase = .empty; links = []; clearShare(); return }
        phase = .parsing
        do {
            let ls = try await service.parse(trimmed)
            guard gen == generation else { return }
            links = ls
            if let first = ls.firstIndex(where: \.supported) {
                linkIndex = first
                if open { await self.open(gen: gen) }
            } else if let l = ls.first {
                linkIndex = 0
                clearShare()
                provider = l.provider
                providerName = l.providerName
                phase = .unsupported(name: l.providerName.isEmpty ? l.provider : l.providerName)
            } else {
                clearShare()
                phase = .notLink
            }
        } catch {
            guard gen == generation else { return }
            phase = .failed(message: Self.message(error))
        }
    }

    /// 切换到文字里的另一个链接。
    public func selectLink(_ i: Int) {
        guard links.indices.contains(i), i != linkIndex else { return }
        linkIndex = i
        let l = links[i]
        generation += 1
        let gen = generation
        if l.supported {
            Task { await open(gen: gen) }
        } else {
            clearShare()
            provider = l.provider
            providerName = l.providerName
            phase = .unsupported(name: l.providerName.isEmpty ? l.provider : l.providerName)
        }
    }

    /// 「打开」/「重试」：用当前提取码重新打开。
    public func reopen() {
        generation += 1
        let gen = generation
        if links.isEmpty {
            let t = text
            Task { await parse(t, open: true) }
        } else {
            Task { await open(gen: gen) }
        }
    }

    private func clearShare() {
        provider = ""
        providerName = ""
        linkURL = ""
        info = ShareInfo()
        openedVia = ""
        canSaveTo = []
        tree = ShareTree()
    }

    private func open(gen: Int) async {
        guard let service, let link = currentLink else { return }
        phase = .opening
        provider = link.provider
        providerName = link.providerName
        linkURL = link.url
        saveError = nil
        let req = ShareInspectRequest(text: text, password: password, index: links.count > 1 ? linkIndex : nil, path: "/")
        do {
            let r = try await service.inspect(req)
            guard gen == generation else { return }
            provider = r.provider.isEmpty ? link.provider : r.provider
            providerName = r.providerName.isEmpty ? link.providerName : r.providerName
            linkURL = r.link.isEmpty ? link.url : r.link
            info = r.info
            openedVia = r.openedVia
            canSaveTo = r.canSaveTo
            var t = ShareTree(root: r.path.isEmpty ? "/" : r.path)
            t.receive(dir: t.root, entries: r.entries, next: r.nextCursor, append: false)
            tree = t
            chooseDefaultTarget()
            phase = .ready
        } catch {
            guard gen == generation else { return }
            phase = phaseFor(error, link: link)
        }
    }

    private func phaseFor(_ error: Error, link: ShareLink) -> SharePhase {
        let msg = Self.message(error)
        guard let e = error as? APIError else { return .failed(message: msg) }
        switch e.code {
        case "share_password_required":
            return .needsPassword(wrong: !password.isEmpty, message: e.message)
        case "share_unavailable":
            return .unavailable(message: e.message)
        case "verification_required":
            let u = e.detail["url"].string ?? link.url
            return .verification(message: e.message, url: u)
        case "not_supported":
            return .noStorage(provider: link.provider, name: link.providerName, message: e.message)
        default:
            return .failed(message: msg)
        }
    }

    public static func message(_ error: Error) -> String {
        if let e = error as? APIError { return e.localizedDescription }
        if let e = error as? LocalizedError, let d = e.errorDescription { return d }
        return (error as NSError).localizedDescription
    }

    // MARK: 浏览

    public func toggleExpand(_ dir: String) {
        if tree.expanded.contains(dir) {
            tree.expanded.remove(dir)
            return
        }
        tree.expanded.insert(dir)
        if !tree.isLoaded(dir) { load(dir, append: false) }
    }

    public func loadMore(_ dir: String) { load(dir, append: true) }

    public func retry(_ dir: String) { load(dir, append: tree.isLoaded(dir)) }

    /// 读取一个目录（第一页或下一页）。
    public func load(_ dir: String, append: Bool) {
        guard let service, !tree.loading.contains(dir) else { return }
        tree.loading.insert(dir)
        tree.errors[dir] = nil
        let gen = generation
        let req = ShareInspectRequest(text: text, password: password, index: links.count > 1 ? linkIndex : nil, path: dir,
                                      cursor: append ? tree.cursor(dir) : "", viaStorage: openedVia == "anonymous" ? "" : openedVia)
        Task {
            do {
                let r = try await service.inspect(req)
                guard gen == generation else { return }
                tree.receive(dir: dir, entries: r.entries, next: r.nextCursor, append: append)
                if !r.canSaveTo.isEmpty { canSaveTo = r.canSaveTo }
            } catch {
                guard gen == generation else { return }
                tree.loading.remove(dir)
                if let e = error as? APIError, ["share_password_required", "share_unavailable", "verification_required"].contains(e.code),
                   let link = currentLink {
                    phase = phaseFor(error, link: link)
                } else {
                    tree.errors[dir] = Self.message(error)
                }
            }
        }
    }

    /// 勾选 / 取消；需要先把某个目录的剩余分页读完时自动读完再继续。
    public func toggle(_ path: String) {
        guard let need = tree.toggle(path) else { return }
        Task { await loadAll(need); _ = tree.toggle(path) }
    }

    public func selectAll(_ on: Bool) { tree.selectAll(on) }

    /// 读完一个目录的全部分页。
    func loadAll(_ dir: String) async {
        guard let service else { return }
        var guardCount = 0
        while !tree.isComplete(dir) && guardCount < 100 {
            guardCount += 1
            let append = tree.isLoaded(dir)
            let req = ShareInspectRequest(text: text, password: password, index: links.count > 1 ? linkIndex : nil, path: dir,
                                          cursor: append ? tree.cursor(dir) : "", viaStorage: openedVia == "anonymous" ? "" : openedVia)
            tree.loading.insert(dir)
            guard let r = try? await service.inspect(req) else { tree.loading.remove(dir); return }
            tree.receive(dir: dir, entries: r.entries, next: r.nextCursor, append: append)
        }
    }

    // MARK: 目标

    /// 默认目标：同网盘第一个可直接转存的存储的「上次转存目录」（没有时为该存储根目录）。
    public func chooseDefaultTarget() {
        if relay.isEmpty || !canSaveTo.contains(relay) { relay = canSaveTo.first ?? "" }
        guard !targetChosen else { return }
        if let s = canSaveTo.first {
            target = memory.last(storage: s) ?? "/" + s
        } else if target.isEmpty {
            target = ""
        }
    }

    public func setTarget(_ path: String) {
        target = path
        targetChosen = true
        saveError = nil
    }

    // MARK: 转存

    /// 转存：成功返回任务（调用方关闭对话框、打开传输页）。
    public func save() async -> JSON? {
        guard let service, canSave else { return nil }
        saving = true
        saveError = nil
        defer { saving = false }
        let sel = tree.saveSelection
        let req = ShareSaveRequest(text: text, password: password, index: links.count > 1 ? linkIndex : nil, paths: sel.paths, all: sel.all,
                                   target: target, conflict: conflict, viaStorage: crossDrive ? relay : "")
        do {
            let task = try await service.save(req)
            memory.remember(target)
            return task
        } catch {
            if let e = error as? APIError, ["share_password_required", "share_unavailable", "verification_required"].contains(e.code),
               let link = currentLink {
                phase = phaseFor(error, link: link)
            } else {
                saveError = Self.message(error)
            }
            return nil
        }
    }
}
