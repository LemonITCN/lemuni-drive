import Foundation

// 打开别人分享的网盘链接（spec §8.4）：识别、浏览、转存。
// 界面经守护进程的 /shares/parse、/shares/inspect、/shares/save 完成全部联网；这里只放接口调用、请求体、
// 本机预填提取码（与内核同一条规则，只用于在输入框里显示，内核仍会自己识别）、错误归类与勾选树。
// 提取码与链接只在请求体里出现，不写日志。

/// 分享链接接口。界面用 LiveShareService；离屏自测用固定数据的实现。
public protocol ShareService: Sendable {
    /// POST /shares/parse {text} → {links: [...]}（只解析文本，不联网）。
    func parse(text: String) async throws -> JSON
    /// POST /shares/inspect → {provider, provider_name, link, info, path, entries, next_cursor, truncated, stats, opened_via, can_save_to}。
    func inspect(_ req: ShareInspectRequest) async throws -> JSON
    /// POST /shares/save → {task}。
    func save(_ req: ShareSaveRequest) async throws -> JSON
}

/// 经本机控制通道调用守护进程（或「管理服务器」模式下经代理转发）。
public struct LiveShareService: ShareService {
    public let client: LemuniClient
    public init(client: LemuniClient) { self.client = client }

    public func parse(text: String) async throws -> JSON {
        try await client.post("/shares/parse", ["text": JSON(text)], timeout: 15)
    }
    public func inspect(_ req: ShareInspectRequest) async throws -> JSON {
        // 网盘可能较慢（打开会话 + 列目录），给足时间
        try await client.post("/shares/inspect", req.body, timeout: 120)
    }
    public func save(_ req: ShareSaveRequest) async throws -> JSON {
        try await client.post("/shares/save", req.body, timeout: 60)
    }
}

/// /shares/inspect 的请求。
public struct ShareInspectRequest: Sendable, Equatable {
    public var text: String
    public var password: String?
    public var index: Int?
    public var path: String?
    public var cursor: String?
    public var depth: Int?
    public var maxEntries: Int?
    public var via: String?

    public init(text: String, password: String? = nil, index: Int? = nil, path: String? = nil, cursor: String? = nil,
                depth: Int? = nil, maxEntries: Int? = nil, via: String? = nil) {
        self.text = text; self.password = password; self.index = index; self.path = path; self.cursor = cursor
        self.depth = depth; self.maxEntries = maxEntries; self.via = via
    }

    /// 请求体：空值不发（由内核取默认）。
    public var body: JSON {
        var b: JSON = ["text": JSON(text)]
        if let p = password, !p.isEmpty { b["password"] = JSON(p) }
        if let i = index { b["index"] = JSON(i) }
        if let p = path, !p.isEmpty { b["path"] = JSON(p) }
        if let c = cursor, !c.isEmpty { b["cursor"] = JSON(c) }
        if let d = depth { b["depth"] = JSON(d) }
        if let m = maxEntries { b["max_entries"] = JSON(m) }
        if let v = via, !v.isEmpty { b["via_storage"] = JSON(v) }
        return b
    }
}

/// /shares/save 的请求。all 为真时不发 paths。
public struct ShareSaveRequest: Sendable, Equatable {
    public var text: String
    public var password: String?
    public var index: Int?
    public var paths: [String]
    public var all: Bool
    public var include: [String]
    public var exclude: [String]
    public var target: String
    public var conflict: String
    public var via: String?

    public init(text: String, password: String? = nil, index: Int? = nil, paths: [String] = [], all: Bool = false,
                include: [String] = [], exclude: [String] = [], target: String, conflict: String = "rename", via: String? = nil) {
        self.text = text; self.password = password; self.index = index; self.paths = paths; self.all = all
        self.include = include; self.exclude = exclude; self.target = target; self.conflict = conflict; self.via = via
    }

    public var body: JSON {
        var b: JSON = ["text": JSON(text), "target": JSON(target), "conflict": JSON(conflict.isEmpty ? "rename" : conflict)]
        if let p = password, !p.isEmpty { b["password"] = JSON(p) }
        if let i = index { b["index"] = JSON(i) }
        if all { b["all"] = true } else { b["paths"] = JSON(paths) }
        if !include.isEmpty { b["include"] = JSON(include) }
        if !exclude.isEmpty { b["exclude"] = JSON(exclude) }
        if let v = via, !v.isEmpty { b["via_storage"] = JSON(v) }
        return b
    }
}

// MARK: - 文本识别（只用于界面预填）

public enum ShareText {
    /// 粘贴的文字是否值得交给 /shares/parse 看一看（太长或明显不是地址的不发）。
    public static func mayContainLink(_ text: String) -> Bool {
        let t = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !t.isEmpty, t.utf8.count <= 8192 else { return false }
        return firstURLRange(in: t) != nil
    }

    /// 文字里第一个像网址的片段（带或不带 https://，须有「域名/路径」）。
    static func firstURLRange(in text: String) -> Range<String.Index>? {
        let pattern = #"(?i)(?:https?://)?(?:[a-z0-9-]+\.)+[a-z]{2,}(?::\d+)?/[A-Za-z0-9\-._~:/?#\[\]@!$&'()*+,;=%]*"#
        return text.range(of: pattern, options: .regularExpression)
    }

    /// 文字里的提取码（spec §8.4「识别」）：地址参数 pwd / password / passcode 优先；
    /// 否则取地址后 60 个字符内「提取码 / 访问码 / 密码 / 提取 / code / pwd」后面的 4–8 位字母数字。没有时为 nil。
    public static func password(in text: String) -> String? {
        guard let r = firstURLRange(in: text) else { return nil }
        var u = String(text[r])
        if !u.lowercased().hasPrefix("http") { u = "https://" + u }
        if let items = URLComponents(string: u)?.queryItems {
            for name in ["pwd", "password", "passcode"] {
                if let v = items.first(where: { $0.name.lowercased() == name })?.value, isCode(v) { return v }
            }
        }
        let tail = String(text[r.upperBound...].prefix(60))
        let pattern = #"(?i)(提取码|访问码|密码|提取|code|pwd)\s*[:：=]?\s*([A-Za-z0-9]{4,8})(?![A-Za-z0-9])"#
        guard let re = try? NSRegularExpression(pattern: pattern),
              let m = re.firstMatch(in: tail, range: NSRange(tail.startIndex..., in: tail)),
              let cr = Range(m.range(at: 2), in: tail) else { return nil }
        return String(tail[cr])
    }

    static func isCode(_ s: String) -> Bool {
        (4...8).contains(s.count) && s.allSatisfy { $0.isASCII && ($0.isLetter || $0.isNumber) }
    }
}

// MARK: - 错误归类

/// 打开分享时的问题，对话框按它在内容区里显示对应的说明与操作（不弹二级对话框）。
public enum ShareProblem: Equatable, Sendable {
    case passwordRequired
    case passwordWrong
    case unavailable(String)
    /// 网盘要求人工验证：在浏览器里打开链接完成后重试（不绕过）。
    case verification(String)
    /// 识别出了网盘，但暂不支持（参数是网盘名）。
    case unsupported(String)
    /// 没有可用于打开 / 转存的同网盘已登录存储。
    case noStorage(String)
    case rateLimited(String)
    case authExpired(String)
    case other(String)

    /// 把接口错误归类。passwordSent：这次请求是否带了提取码（带了还报需要提取码即「提取码错误」）。
    public static func classify(_ error: Error, passwordSent: Bool) -> ShareProblem {
        guard let a = error as? APIError else {
            return .other((error as? LocalizedError)?.errorDescription ?? error.localizedDescription)
        }
        let msg = a.message
        switch a.code {
        case "share_password_required": return passwordSent ? .passwordWrong : .passwordRequired
        case "share_unavailable": return .unavailable(msg)
        case "verification_required": return .verification(msg)
        case "not_supported": return .noStorage(msg)
        case "rate_limited": return .rateLimited(msg)
        case "auth_expired", "reauth_required": return .authExpired(msg)
        default: return .other(a.errorDescription ?? a.code)
        }
    }
}

// MARK: - 勾选树

/// 分享内的一个条目（或根）。children 为 nil 表示还没加载；next 不为空表示还有下一页。
public final class ShareNode {
    public let entry: JSON
    public weak var parent: ShareNode?
    public var children: [ShareNode]?
    public var next: String?
    public var loading = false
    public var error: String?
    /// 显式勾选（目录 = 整个目录，含还没加载的内容）。
    public var checked = false

    public init(entry: JSON, parent: ShareNode? = nil) {
        self.entry = entry
        self.parent = parent
    }

    public var path: String { entry["path"].str }
    public var name: String { entry["name"].str }
    public var isDir: Bool { entry["is_dir"].bool }
    public var size: Int64 { entry["size"].int64 }
    /// 自己与下面全部内容都已加载。
    public var fullyLoaded: Bool {
        if !isDir && parent != nil { return true }
        guard let c = children, next == nil else { return false }
        return c.allSatisfy(\.fullyLoaded)
    }
}

public enum ShareCheck: Sendable { case off, on, mixed }

/// 勾选状态：勾上的目录代表整个目录；在已勾选的目录里取消某一项时，目录改为只勾选已加载的其他项。
public final class ShareTree {
    public let root: ShareNode

    public init(rootPath: String = "/") {
        root = ShareNode(entry: ["path": JSON(rootPath), "name": "", "is_dir": true])
    }

    /// 根被整体勾选 = 全选（含还没加载的页）。
    public var allSelected: Bool { root.checked }

    /// 把一页条目接到目录下。
    @discardableResult
    public func append(_ entries: [JSON], to node: ShareNode, next: String?) -> [ShareNode] {
        let nodes = entries.map { ShareNode(entry: $0, parent: node) }
        node.children = (node.children ?? []) + nodes
        node.next = (next?.isEmpty ?? true) ? nil : next
        return nodes
    }

    /// 自己或某个上级被整体勾选。
    public func effective(_ n: ShareNode) -> Bool {
        var p: ShareNode? = n
        while let x = p { if x.checked { return true }; p = x.parent }
        return false
    }

    public func state(_ n: ShareNode) -> ShareCheck {
        if effective(n) { return .on }
        return hasCheckedDescendant(n) ? .mixed : .off
    }

    private func hasCheckedDescendant(_ n: ShareNode) -> Bool {
        for c in n.children ?? [] { if c.checked || hasCheckedDescendant(c) { return true } }
        return false
    }

    private func clearDescendants(_ n: ShareNode) {
        for c in n.children ?? [] { c.checked = false; clearDescendants(c) }
    }

    public func setAll(_ on: Bool) {
        clearDescendants(root)
        root.checked = on
    }

    public func set(_ n: ShareNode, on: Bool) {
        if n === root { setAll(on); return }
        if on {
            n.checked = true
            clearDescendants(n)
            normalizeUp(from: n.parent)
            return
        }
        // 取消：若由上级整体勾选，把上级拆开成「已加载的其他项」
        var chain: [ShareNode] = []
        var p: ShareNode? = n.parent
        var anchor: ShareNode?
        while let x = p {
            chain.append(x)
            if x.checked { anchor = x; break }
            p = x.parent
        }
        if let a = anchor {
            // chain 自下而上，到 a 为止；从 a 往下逐层把路径以外的兄弟勾上
            var below: ShareNode = n
            for x in chain {
                x.checked = false
                for c in x.children ?? [] where c !== below { c.checked = true }
                below = x
                if x === a { break }
            }
        }
        n.checked = false
        clearDescendants(n)
    }

    /// 目录的已加载子项全部勾上且没有下一页时，改为勾选目录本身。
    private func normalizeUp(from node: ShareNode?) {
        var p = node
        while let x = p {
            guard let c = x.children, !c.isEmpty, x.next == nil, c.allSatisfy(\.checked) else { return }
            for y in c { y.checked = false }
            x.checked = true
            p = x.parent
        }
    }

    /// 要转存的分享内路径（全选时为空，用 all）。
    public func selectedPaths() -> [String] {
        var out: [String] = []
        func walk(_ n: ShareNode) {
            if n.checked && n !== root { out.append(n.path); return }
            for c in n.children ?? [] { walk(c) }
        }
        walk(root)
        return out
    }

    public struct Summary: Equatable, Sendable {
        public var items = 0
        public var dirs = 0
        public var size: Int64 = 0
        /// 大小是否准确（选中的目录没加载完时只是已知部分）。
        public var exact = true
    }

    /// 已选数量与大小。全选时 items 为根下已加载的条目数。
    public func summary() -> Summary {
        var s = Summary()
        func addSize(_ n: ShareNode) {
            if n.isDir { if !n.fullyLoaded { s.exact = false }; for c in n.children ?? [] { addSize(c) } } else { s.size += max(0, n.size) }
        }
        func walk(_ n: ShareNode) {
            if n.checked {
                if n === root {
                    for c in n.children ?? [] { s.items += 1; if c.isDir { s.dirs += 1 }; addSize(c) }
                    if n.next != nil || n.children == nil { s.exact = false }
                } else {
                    s.items += 1
                    if n.isDir { s.dirs += 1 }
                    addSize(n)
                }
                return
            }
            for c in n.children ?? [] { walk(c) }
        }
        walk(root)
        return s
    }

    /// 按分享内路径找已加载的节点。
    public func find(_ path: String) -> ShareNode? {
        if path == root.path { return root }
        var stack = [root]
        while let n = stack.popLast() {
            if n.path == path { return n }
            stack += n.children ?? []
        }
        return nil
    }
}

/// 统一路径里的存储名（第一段）。
public func storageName(of unifiedPath: String) -> String {
    unifiedPath.split(separator: "/").first.map(String.init) ?? ""
}
