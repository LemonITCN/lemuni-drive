import Foundation

// /api/v1/fp/* 与少量 /api/v1/fs/* 的类型化客户端（docs/desktop.md §9.2、§12）。全部是同步调用，调用方在后台队列执行。

/// 条件写入的前提。
public enum WriteCondition: Sendable, Equatable {
    /// 云端内容版本必须等于它（系统记下的 contentVersion）。
    case ifVersion(String)
    /// 云端必须不存在（新建）。
    case ifAbsent
    /// 无条件覆盖（只在冲突处理时以原名重建等少数场合使用）。
    case none
}

public final class FPClient: Sendable {
    public let transport: FPTransport
    /// 列目录的单页大小（内核上限 1000）。
    public let pageSize: Int

    public init(transport: FPTransport, pageSize: Int = 500) {
        self.transport = transport
        self.pageSize = pageSize
    }

    // MARK: 占位根

    public func roots() throws -> [FPRoot] {
        try getJSON(ItemsEnvelope<FPRoot>.self, "/api/v1/fp/roots").items
    }

    @discardableResult
    public func addRoot(path: String) throws -> FPRoot {
        try sendJSON(FPRoot.self, "POST", "/api/v1/fp/roots", body: ["path": path])
    }

    public func removeRoot(path: String) throws {
        _ = try call(HTTPRequest(method: "DELETE", target: "/api/v1/fp/roots" + Query.make(["root": path])))
    }

    // MARK: 条目、列表、变更

    /// 列目录；`id` 为 nil 或 `root` 时列根。`cursor` 为空表示第一页。
    public func list(root: String, id: String?, cursor: String?, limit: Int? = nil) throws -> FPListResult {
        var q: [(String, String?)] = [("root", root)]
        if let id, id != KernelID.root { q.append(("id", id)) }
        if let cursor, !cursor.isEmpty { q.append(("cursor", cursor)) }
        q.append(("limit", String(limit ?? pageSize)))
        return try getJSON(FPListResult.self, "/api/v1/fp/list" + Query.make(q), timeout: 60)
    }

    /// 单个条目（按标识或统一路径）。根本身返回 nil 以外的条目由调用方合成。
    public func item(root: String, id: String) throws -> FPItem {
        try getJSON(FPItem.self, "/api/v1/fp/item" + Query.make([("root", root), ("id", id)]))
    }

    public func item(root: String, path: String) throws -> FPItem {
        try getJSON(FPItem.self, "/api/v1/fp/item" + Query.make([("root", root), ("path", path)]))
    }

    /// 自锚点以来的变更；`anchor` 为 nil 时只取当前锚点。
    public func changes(root: String, anchor: String?, limit: Int? = nil) throws -> FPChangesResult {
        var q: [(String, String?)] = [("root", root)]
        if let anchor, !anchor.isEmpty { q.append(("anchor", anchor)) }
        if let limit { q.append(("limit", String(limit))) }
        return try getJSON(FPChangesResult.self, "/api/v1/fp/changes" + Query.make(q), timeout: 60)
    }

    /// 条件写入：把本地文件上传到统一路径 `path`，成功返回新条目；冲突抛 `APIError`（code = conflict，带 `conflict`）。
    public func write(root: String, path: String, from file: URL, condition: WriteCondition, modTime: Date?,
                      hooks: TransferHooks = TransferHooks()) throws -> FPItem {
        let size = (try? FileManager.default.attributesOfItem(atPath: file.path)[.size] as? NSNumber)?.int64Value ?? 0
        var q: [(String, String?)] = [("root", root), ("path", path), ("size", String(size))]
        switch condition {
        case let .ifVersion(v): q.append(("if_version", v))
        case .ifAbsent: q.append(("if_absent", "1"))
        case .none: break
        }
        if let modTime { q.append(("mod_time", RFC3339.format(modTime))) }
        let req = HTTPRequest(method: "PUT", target: "/api/v1/fp/content" + Query.make(q),
                              headers: [("Content-Type", "application/octet-stream")], body: .file(file), timeout: 300)
        let resp = try call(req, hooks: hooks)
        return try decode(FPItem.self, resp)
    }

    // MARK: 文件操作（spec §15.1）

    /// 下载统一路径 `path` 的内容到本地文件，返回写入的字节数。
    @discardableResult
    public func download(path: String, to dst: URL, hooks: TransferHooks = TransferHooks()) throws -> Int64 {
        var h = hooks
        h.downloadTo = dst
        _ = try call(HTTPRequest(method: "GET", target: "/api/v1/fs/content" + Query.make(["path": path]), timeout: 120), hooks: h)
        return (try? FileManager.default.attributesOfItem(atPath: dst.path)[.size] as? NSNumber)?.int64Value ?? 0
    }

    public func mkdir(path: String) throws {
        _ = try call(jsonRequest("POST", "/api/v1/fs/mkdir", ["path": path]))
    }

    public func rename(path: String, newName: String) throws {
        _ = try call(jsonRequest("POST", "/api/v1/fs/rename", ["path": path, "new_name": newName]))
    }

    /// 移动到完整的目标路径。跨存储时内核转成传输任务（202），这里等它结束（最长 `maxWait` 秒）。
    public func move(src: String, dst: String, maxWait: TimeInterval = 3600) throws {
        let resp = try call(jsonRequest("POST", "/api/v1/fs/move", ["src": src, "dst": dst, "conflict": "error"]))
        guard resp.status == 202, let task = (try? JSONDecoder().decode(MoveResult.self, from: resp.body))?.task else { return }
        let deadline = Date().addingTimeInterval(maxWait)
        var t = task
        while !t.finished {
            if Date() > deadline { throw APIError(status: 504, code: "timeout", message: "跨存储移动超时") }
            t = try getJSON(FPTask.self, "/api/v1/tasks/\(Query.escape(t.id))/wait?timeout=60", timeout: 90)
        }
        if t.state != "done" {
            throw APIError(status: 500, code: t.state, message: t.error ?? "跨存储移动没有完成")
        }
    }

    /// 删除（进回收站，spec §8.3）。
    public func delete(path: String) throws {
        _ = try call(jsonRequest("POST", "/api/v1/fs/delete", ["path": path]))
    }

    public func storages() throws -> [FPStorage] {
        try getJSON(ItemsEnvelope<FPStorage>.self, "/api/v1/storages").items
    }

    // MARK: 底层

    /// 发请求；非 2xx 抛 `APIError`。
    @discardableResult
    public func call(_ req: HTTPRequest, hooks: TransferHooks = TransferHooks()) throws -> HTTPResponse {
        let resp = try transport.perform(req, hooks: hooks)
        guard (200..<300).contains(resp.status) else { throw APIError.from(resp) }
        return resp
    }

    private func getJSON<T: Decodable>(_ type: T.Type, _ target: String, timeout: TimeInterval = 30) throws -> T {
        try decode(type, call(HTTPRequest(method: "GET", target: target, timeout: timeout)))
    }

    private func sendJSON<T: Decodable>(_ type: T.Type, _ method: String, _ target: String, body: [String: String]) throws -> T {
        try decode(type, call(jsonRequest(method, target, body)))
    }

    private func jsonRequest(_ method: String, _ target: String, _ body: [String: String]) -> HTTPRequest {
        let data = (try? JSONSerialization.data(withJSONObject: body, options: [.sortedKeys])) ?? Data("{}".utf8)
        return HTTPRequest(method: method, target: target, headers: [("Content-Type", "application/json")], body: .data(data))
    }

    private func decode<T: Decodable>(_ type: T.Type, _ resp: HTTPResponse) throws -> T {
        do {
            return try JSONDecoder().decode(type, from: resp.body)
        } catch {
            throw TransportError.protocolError("无法解析 \(T.self)：\(error)")
        }
    }
}

/// 查询串编码（只保留 RFC 3986 非保留字符，其余一律百分号编码）。
public enum Query {
    private static let allowed: CharacterSet = {
        var s = CharacterSet()
        s.insert(charactersIn: "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-._~")
        return s
    }()

    public static func escape(_ s: String) -> String {
        s.addingPercentEncoding(withAllowedCharacters: allowed) ?? ""
    }

    public static func make(_ pairs: [(String, String?)]) -> String {
        let parts = pairs.compactMap { k, v in v.map { "\(escape(k))=\(escape($0))" } }
        return parts.isEmpty ? "" : "?" + parts.joined(separator: "&")
    }

    public static func make(_ dict: [String: String]) -> String {
        make(dict.sorted { $0.key < $1.key }.map { ($0.key, Optional($0.value)) })
    }
}
