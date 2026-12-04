import Foundation

// /api/v1/fp/* 的数据模型（docs/desktop.md §12）。字段名与内核 internal/fileprovider 的 JSON 一致。

/// 占位同步里的一个条目。
public struct FPItem: Codable, Sendable, Equatable {
    /// 稳定标识：`i…`（存储名 + 驱动 ID 派生，改名移动不变）或 `p…`（统一路径派生）；根为 `root`。
    public var id: String
    /// 父目录标识，根下的条目为 `root`。
    public var parentID: String
    /// 统一路径，例如 `/百度网盘/文档/a.txt`。
    public var path: String
    public var name: String
    public var isDir: Bool
    public var size: Int64
    public var modTime: Date?
    public var contentVersion: String
    public var metadataVersion: String
    public var hashes: [String: String]?
    public var mime: String?
    public var driverID: String?

    enum CodingKeys: String, CodingKey {
        case id, path, name, size, hashes, mime
        case parentID = "parent_id"
        case isDir = "is_dir"
        case modTime = "mod_time"
        case contentVersion = "content_version"
        case metadataVersion = "metadata_version"
        case driverID = "driver_id"
    }

    public init(id: String, parentID: String, path: String, name: String, isDir: Bool, size: Int64 = 0, modTime: Date? = nil,
                contentVersion: String, metadataVersion: String, hashes: [String: String]? = nil, mime: String? = nil,
                driverID: String? = nil) {
        self.id = id
        self.parentID = parentID
        self.path = path
        self.name = name
        self.isDir = isDir
        self.size = size
        self.modTime = modTime
        self.contentVersion = contentVersion
        self.metadataVersion = metadataVersion
        self.hashes = hashes
        self.mime = mime
        self.driverID = driverID
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decode(String.self, forKey: .id)
        parentID = try c.decodeIfPresent(String.self, forKey: .parentID) ?? ""
        path = try c.decodeIfPresent(String.self, forKey: .path) ?? ""
        name = try c.decodeIfPresent(String.self, forKey: .name) ?? ""
        isDir = try c.decodeIfPresent(Bool.self, forKey: .isDir) ?? false
        size = try c.decodeIfPresent(Int64.self, forKey: .size) ?? 0
        modTime = try c.decodeIfPresent(String.self, forKey: .modTime).flatMap(RFC3339.parse)
        contentVersion = try c.decodeIfPresent(String.self, forKey: .contentVersion) ?? ""
        metadataVersion = try c.decodeIfPresent(String.self, forKey: .metadataVersion) ?? ""
        hashes = try c.decodeIfPresent([String: String].self, forKey: .hashes)
        mime = try c.decodeIfPresent(String.self, forKey: .mime)
        driverID = try c.decodeIfPresent(String.self, forKey: .driverID)
    }

    public func encode(to encoder: Encoder) throws {
        var c = encoder.container(keyedBy: CodingKeys.self)
        try c.encode(id, forKey: .id)
        try c.encode(parentID, forKey: .parentID)
        try c.encode(path, forKey: .path)
        try c.encode(name, forKey: .name)
        try c.encode(isDir, forKey: .isDir)
        try c.encode(size, forKey: .size)
        try c.encodeIfPresent(modTime.map(RFC3339.format), forKey: .modTime)
        try c.encode(contentVersion, forKey: .contentVersion)
        try c.encode(metadataVersion, forKey: .metadataVersion)
        try c.encodeIfPresent(hashes, forKey: .hashes)
        try c.encodeIfPresent(mime, forKey: .mime)
        try c.encodeIfPresent(driverID, forKey: .driverID)
    }
}

/// GET /fp/list 的结果。
public struct FPListResult: Decodable, Sendable, Equatable {
    public var items: [FPItem]
    public var nextCursor: String?
    /// 只在第一页给出，取自扫描开始之前。
    public var anchor: String?

    enum CodingKeys: String, CodingKey {
        case items, anchor
        case nextCursor = "next_cursor"
    }

    public init(items: [FPItem], nextCursor: String? = nil, anchor: String? = nil) {
        self.items = items
        self.nextCursor = nextCursor
        self.anchor = anchor
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        items = try c.decodeIfPresent([FPItem].self, forKey: .items) ?? []
        nextCursor = try c.decodeIfPresent(String.self, forKey: .nextCursor).flatMap { $0.isEmpty ? nil : $0 }
        anchor = try c.decodeIfPresent(String.self, forKey: .anchor).flatMap { $0.isEmpty ? nil : $0 }
    }
}

/// 一条变更：`update` 带 item；`delete` 带 id 与 path。
public struct FPChange: Decodable, Sendable, Equatable {
    public enum Kind: String, Sendable { case update, delete }
    public var type: String
    public var item: FPItem?
    public var id: String?
    public var path: String?

    public var kind: Kind? { Kind(rawValue: type) }

    public init(type: String, item: FPItem? = nil, id: String? = nil, path: String? = nil) {
        self.type = type
        self.item = item
        self.id = id
        self.path = path
    }
}

/// GET /fp/changes 的结果。
public struct FPChangesResult: Decodable, Sendable, Equatable {
    public var changes: [FPChange]
    public var anchor: String
    public var more: Bool

    public init(changes: [FPChange], anchor: String, more: Bool) {
        self.changes = changes
        self.anchor = anchor
        self.more = more
    }

    enum CodingKeys: String, CodingKey { case changes, anchor, more }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        changes = try c.decodeIfPresent([FPChange].self, forKey: .changes) ?? []
        anchor = try c.decode(String.self, forKey: .anchor)
        more = try c.decodeIfPresent(Bool.self, forKey: .more) ?? false
    }
}

/// 一个占位根（= 一个 File Provider 域）。
public struct FPRoot: Decodable, Sendable, Equatable {
    public var domainID: String
    public var path: String
    public var anchor: String?
    public var trackedDirs: Int
    public var items: Int

    enum CodingKeys: String, CodingKey {
        case path, anchor, items
        case domainID = "domain_id"
        case trackedDirs = "tracked_dirs"
    }

    public init(domainID: String, path: String, anchor: String? = nil, trackedDirs: Int = 0, items: Int = 0) {
        self.domainID = domainID
        self.path = path
        self.anchor = anchor
        self.trackedDirs = trackedDirs
        self.items = items
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        domainID = try c.decode(String.self, forKey: .domainID)
        path = try c.decode(String.self, forKey: .path)
        anchor = try c.decodeIfPresent(String.self, forKey: .anchor)
        trackedDirs = try c.decodeIfPresent(Int.self, forKey: .trackedDirs) ?? 0
        items = try c.decodeIfPresent(Int.self, forKey: .items) ?? 0
    }

    /// 域的显示名：根目录名；根为 `/` 时用产品名。
    public var displayName: String {
        let name = (path as NSString).lastPathComponent
        return name.isEmpty || name == "/" ? "LemuniDrive" : name
    }
}

/// 存储（只取占位需要的字段：名字与是否只读）。
public struct FPStorage: Decodable, Sendable, Equatable {
    public var name: String
    public var readOnly: Bool

    enum CodingKeys: String, CodingKey {
        case name
        case readOnly = "read_only"
    }

    public init(name: String, readOnly: Bool) {
        self.name = name
        self.readOnly = readOnly
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        name = try c.decode(String.self, forKey: .name)
        readOnly = try c.decodeIfPresent(Bool.self, forKey: .readOnly) ?? false
    }
}

/// 列表包装 `{items: [...]}`。
struct ItemsEnvelope<T: Decodable>: Decodable {
    var items: [T]
}

/// 传输任务（跨存储移动会转成任务，只取等待需要的字段）。
public struct FPTask: Decodable, Sendable, Equatable {
    public var id: String
    public var state: String
    public var error: String?

    public var finished: Bool { ["done", "failed", "canceled"].contains(state) }
}

/// /fs/move 的结果：同步完成给 entry，转为任务给 task。
struct MoveResult: Decodable {
    var task: FPTask?
}

// MARK: - 错误

/// 409 conflict 的 detail（条件写入）：云端当前条目，或云端已删除。
public struct ConflictDetail: Decodable, Sendable, Equatable {
    public var current: FPItem?
    public var deleted: Bool?

    public init(current: FPItem? = nil, deleted: Bool? = nil) {
        self.current = current
        self.deleted = deleted
    }
}

/// 接口返回的错误 `{"error": {"code", "message", "detail"}}`。
public struct APIError: Error, Equatable, CustomStringConvertible {
    public var status: Int
    public var code: String
    public var message: String
    /// 只在条件写入冲突时解析出来。
    public var conflict: ConflictDetail?

    public init(status: Int, code: String, message: String, conflict: ConflictDetail? = nil) {
        self.status = status
        self.code = code
        self.message = message
        self.conflict = conflict
    }

    public var description: String { "\(status) \(code)：\(message)" }

    /// 从响应解析；正文不是标准错误格式时按状态码兜底。
    public static func from(_ resp: HTTPResponse) -> APIError {
        struct Body: Decodable {
            struct E: Decodable {
                var code: String?
                var message: String?
            }
            var error: E?
        }
        struct DetailBody: Decodable {
            struct E: Decodable { var detail: ConflictDetail? }
            var error: E?
        }
        let body = try? JSONDecoder().decode(Body.self, from: resp.body)
        var e = APIError(status: resp.status, code: body?.error?.code ?? "http_\(resp.status)",
                         message: body?.error?.message ?? HTTPURLResponse.localizedString(forStatusCode: resp.status))
        if e.code == "conflict" {
            e.conflict = (try? JSONDecoder().decode(DetailBody.self, from: resp.body))?.error?.detail
        }
        return e
    }
}

// MARK: - 时间

/// RFC 3339 时间（Go 的 time.Time JSON 格式，可能带纳秒与时区偏移）。不用 DateFormatter，避免线程安全问题。
public enum RFC3339 {
    public static func parse(_ s: String) -> Date? {
        let u = Array(s.utf8)
        func num(_ from: Int, _ len: Int) -> Int? {
            guard from + len <= u.count else { return nil }
            var v = 0
            for i in from..<(from + len) {
                let c = u[i]
                guard c >= 48 && c <= 57 else { return nil }
                v = v * 10 + Int(c - 48)
            }
            return v
        }
        guard u.count >= 20, let y = num(0, 4), u[4] == 45, let mo = num(5, 2), u[7] == 45, let d = num(8, 2),
              u[10] == 84 || u[10] == 116 || u[10] == 32, let h = num(11, 2), u[13] == 58, let mi = num(14, 2), u[16] == 58,
              let sec = num(17, 2) else { return nil }
        var i = 19
        var frac = 0.0
        if i < u.count, u[i] == 46 {
            i += 1
            var scale = 0.1
            while i < u.count, u[i] >= 48, u[i] <= 57 {
                frac += Double(u[i] - 48) * scale
                scale /= 10
                i += 1
            }
        }
        guard i < u.count else { return nil }
        var offset = 0
        if u[i] == 90 || u[i] == 122 {
            i += 1
        } else if u[i] == 43 || u[i] == 45 {
            guard let oh = num(i + 1, 2), i + 3 < u.count, u[i + 3] == 58, let om = num(i + 4, 2) else { return nil }
            offset = (oh * 3600 + om * 60) * (u[i] == 45 ? -1 : 1)
            i += 6
        } else {
            return nil
        }
        guard i == u.count else { return nil }
        var t = tm()
        t.tm_year = Int32(y - 1900)
        t.tm_mon = Int32(mo - 1)
        t.tm_mday = Int32(d)
        t.tm_hour = Int32(h)
        t.tm_min = Int32(mi)
        t.tm_sec = Int32(sec)
        let epoch = timegm(&t)
        return Date(timeIntervalSince1970: Double(epoch - offset) + frac)
    }

    /// UTC，毫秒精度（内核的内容版本按毫秒比较修改时间）。
    public static func format(_ date: Date) -> String {
        let ms = Int64((date.timeIntervalSince1970 * 1000).rounded(.down))
        var secs = time_t(ms >= 0 ? ms / 1000 : (ms - 999) / 1000)
        let rem = Int(ms - Int64(secs) * 1000)
        var t = tm()
        gmtime_r(&secs, &t)
        return String(format: "%04d-%02d-%02dT%02d:%02d:%02d.%03dZ", Int(t.tm_year) + 1900, Int(t.tm_mon) + 1, Int(t.tm_mday),
                      Int(t.tm_hour), Int(t.tm_min), Int(t.tm_sec), rem)
    }
}
