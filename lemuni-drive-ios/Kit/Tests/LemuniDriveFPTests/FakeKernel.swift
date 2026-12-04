import Foundation
@testable import LemuniDriveFPKit

// 假的守护进程：在内存里模拟 /api/v1/fp/* 与 /api/v1/fs/* 的行为（标识由路径派生，版本 = 大小 + 修改时间），
// 用来驱动扩展的映射逻辑。只实现测试用到的部分，语义照 docs/desktop.md §12。

final class FakeKernel: FPTransport, @unchecked Sendable {
    struct Node {
        var isDir: Bool
        var data: Data
        var mod: Date
    }

    let lock = NSLock()
    let rootPath = "/store/docs"
    let domainID = "ld-test"
    var nodes: [String: Node] = [:]
    var readOnlyStorages: Set<String> = []
    /// 下一次 /fp/changes 的返回（测试脚本化）；nil 时返回空变更。
    var scriptedChanges: [FPChangesResult] = []
    var anchorExpired = false
    /// 下载时触发一次：模拟下载期间云端被修改。
    var mutateDuringDownload: (() -> Void)?
    var requests: [String] = []
    var unreachable = false

    init() {
        let t0 = Date(timeIntervalSince1970: 1_764_806_400) // 2025-12-04
        nodes[rootPath] = Node(isDir: true, data: Data(), mod: t0)
    }

    // MARK: 模型

    func id(of path: String) -> String { path == rootPath ? "root" : "p" + path }
    func path(of id: String) -> String? {
        if id == "root" { return rootPath }
        guard id.hasPrefix("p") else { return nil }
        return String(id.dropFirst())
    }

    func version(_ n: Node) -> String { "c\(n.data.count)-\(Int64(n.mod.timeIntervalSince1970 * 1000))" }

    func item(_ path: String) -> FPItem? {
        guard let n = nodes[path] else { return nil }
        let parent = UnifiedPath.parent(path)
        return FPItem(id: id(of: path), parentID: id(of: parent), path: path, name: UnifiedPath.base(path), isDir: n.isDir,
                      size: Int64(n.data.count), modTime: n.mod, contentVersion: n.isDir ? "d" : version(n),
                      metadataVersion: "m-" + (n.isDir ? "d" : version(n)) + "-" + path)
    }

    func put(_ path: String, _ s: String, mod: Date = Date(timeIntervalSince1970: 1_764_806_400)) {
        nodes[path] = Node(isDir: false, data: Data(s.utf8), mod: mod)
    }

    func mkdirNode(_ path: String) { nodes[path] = Node(isDir: true, data: Data(), mod: Date(timeIntervalSince1970: 1_764_806_400)) }

    func children(_ dir: String) -> [String] {
        nodes.keys.filter { $0 != dir && UnifiedPath.parent($0) == dir }.sorted()
    }

    // MARK: 传输

    func perform(_ request: HTTPRequest, hooks: TransferHooks) throws -> HTTPResponse {
        lock.lock()
        defer { lock.unlock() }
        if unreachable { throw TransportError.unreachable(path: "/fake.sock", errno: ENOENT) }
        let comps = URLComponents(string: "http://x" + request.target)!
        var q: [String: String] = [:]
        for it in comps.queryItems ?? [] { q[it.name] = it.value ?? "" }
        let route = "\(request.method) \(comps.path)"
        requests.append(route + (q.isEmpty ? "" : "?" + q.keys.sorted().map { "\($0)=\(q[$0]!)" }.joined(separator: "&")))
        var body = Data()
        switch request.body {
        case let .data(d): body = d
        case let .file(u): body = (try? Data(contentsOf: u)) ?? Data()
        case .none: break
        }
        let json = (try? JSONSerialization.jsonObject(with: body)) as? [String: Any] ?? [:]

        switch route {
        case "GET /api/v1/fp/roots":
            return ok(["items": [["domain_id": domainID, "path": rootPath, "anchor": "v1.e.0", "tracked_dirs": 1, "items": 0]]])
        case "GET /api/v1/storages":
            return ok(["items": [["name": "store", "read_only": readOnlyStorages.contains("store")]]])
        case "GET /api/v1/fp/item":
            let p = q["path"] ?? q["id"].flatMap(path(of:)) ?? ""
            guard let it = item(p) else { return fail(404, "not_found", "不存在") }
            return encode(it)
        case "GET /api/v1/fp/list":
            let dir = q["id"].flatMap(path(of:)) ?? q["path"] ?? rootPath
            guard nodes[dir]?.isDir == true else { return fail(404, "not_found", "不存在") }
            let all = children(dir)
            let start = Int(q["cursor"] ?? "") ?? 0
            let limit = Int(q["limit"] ?? "") ?? 1000
            let page = Array(all.dropFirst(start).prefix(limit))
            var out: [String: Any] = ["items": page.compactMap { item($0) }.map(dict)]
            if start + page.count < all.count { out["next_cursor"] = String(start + page.count) }
            if start == 0 { out["anchor"] = "v1.e.5" }
            return ok(out)
        case "GET /api/v1/fp/changes":
            if anchorExpired { return fail(410, "sync_anchor_expired", "同步锚点已失效，请重新枚举") }
            if q["anchor"] == nil { return ok(["changes": [], "anchor": "v1.e.9", "more": false]) }
            let r = scriptedChanges.isEmpty ? FPChangesResult(changes: [], anchor: q["anchor"]!, more: false) : scriptedChanges.removeFirst()
            return encode(ChangesOut(r))
        case "PUT /api/v1/fp/content":
            let p = q["path"]!
            if q["if_absent"] == "1", nodes[p] != nil {
                return conflict(current: item(p))
            }
            if let v = q["if_version"] {
                guard let n = nodes[p] else { return conflict(current: nil) }
                if version(n) != v { return conflict(current: item(p)) }
            }
            let mod = q["mod_time"].flatMap(RFC3339.parse) ?? Date()
            nodes[p] = Node(isDir: false, data: body, mod: mod)
            hooks.onSent?(Int64(body.count))
            return encode(item(p)!)
        case "GET /api/v1/fs/content":
            guard let n = nodes[q["path"] ?? ""], !n.isDir else { return fail(404, "not_found", "不存在") }
            if let dst = hooks.downloadTo { try n.data.write(to: dst) }
            hooks.onReceived?(Int64(n.data.count), Int64(n.data.count))
            if let m = mutateDuringDownload {
                mutateDuringDownload = nil
                m()
            }
            return HTTPResponse(status: 200)
        case "POST /api/v1/fs/mkdir":
            let p = json["path"] as! String
            if nodes[p] != nil { return fail(409, "already_exists", "已存在") }
            mkdirNode(p)
            return encode(item(p)!)
        case "POST /api/v1/fs/rename":
            let p = json["path"] as! String
            let dst = UnifiedPath.join(UnifiedPath.parent(p), json["new_name"] as! String)
            return moveTree(p, dst)
        case "POST /api/v1/fs/move":
            return moveTree(json["src"] as! String, json["dst"] as! String)
        case "POST /api/v1/fs/delete":
            let p = json["path"] as! String
            guard nodes[p] != nil else { return fail(404, "not_found", "不存在") }
            for k in nodes.keys where k == p || k.hasPrefix(p + "/") { nodes[k] = nil }
            return HTTPResponse(status: 204)
        default:
            return fail(404, "not_found", "没有这个接口：\(route)")
        }
    }

    private func moveTree(_ src: String, _ dst: String) -> HTTPResponse {
        guard nodes[src] != nil else { return fail(404, "not_found", "不存在") }
        if nodes[dst] != nil { return fail(409, "already_exists", "已存在") }
        for k in nodes.keys where k == src || k.hasPrefix(src + "/") {
            nodes[dst + k.dropFirst(src.count)] = nodes[k]
            nodes[k] = nil
        }
        return ok(["entry": ["path": dst]])
    }

    // MARK: 响应

    struct ChangesOut: Encodable {
        struct C: Encodable {
            var type: String
            var item: FPItem?
            var id: String?
            var path: String?
        }
        var changes: [C]
        var anchor: String
        var more: Bool
        init(_ r: FPChangesResult) {
            changes = r.changes.map { C(type: $0.type, item: $0.item, id: $0.id, path: $0.path) }
            anchor = r.anchor
            more = r.more
        }
    }

    func dict(_ it: FPItem) -> [String: Any] {
        (try? JSONSerialization.jsonObject(with: JSONEncoder().encode(it))) as? [String: Any] ?? [:]
    }

    func ok(_ v: Any) -> HTTPResponse {
        HTTPResponse(status: 200, headers: ["content-type": "application/json"], body: try! JSONSerialization.data(withJSONObject: v))
    }

    func encode<T: Encodable>(_ v: T) -> HTTPResponse {
        HTTPResponse(status: 200, headers: ["content-type": "application/json"], body: try! JSONEncoder().encode(v))
    }

    func fail(_ status: Int, _ code: String, _ message: String, detail: [String: Any]? = nil) -> HTTPResponse {
        var e: [String: Any] = ["code": code, "message": message]
        if let detail { e["detail"] = detail }
        return HTTPResponse(status: status, body: try! JSONSerialization.data(withJSONObject: ["error": e]))
    }

    func conflict(current: FPItem?) -> HTTPResponse {
        fail(409, "conflict", "云端版本已变化", detail: current.map { ["current": dict($0)] } ?? ["deleted": true])
    }
}
