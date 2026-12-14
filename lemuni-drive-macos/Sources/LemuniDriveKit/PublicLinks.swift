import Foundation

// 访问链接（对象存储）与原生分享管理（spec §8.5）。
// 界面经守护进程的 /fs/public-link/info、/fs/public-link、/fs/public-link/export 与 /shares 完成全部联网；
// 这里只放接口调用、请求体、驱动链接能力的判断、有效期档位与「我的分享」的显示规则，界面与单元测试共用。

/// 驱动的链接能力（DriverInfo.Links）。
public enum LinkCap {
    public static let share = "share"
    public static let publicLink = "public_link"

    /// 驱动表里是否带链接能力声明：一个驱动都没有 links 字段时是旧版内核（界面保持原来「分享…」总显示的行为）。
    public static func declared(in drivers: [JSON]) -> Bool {
        drivers.contains { !$0["links"].isNull }
    }

    /// 某个驱动的链接能力；驱动表没有 links 声明（旧版内核）时为 nil。
    public static func caps(driver: String, drivers: [JSON]) -> Set<String>? {
        guard declared(in: drivers) else { return nil }
        guard let d = drivers.first(where: { $0["id"].str == driver }) else { return [] }
        return Set(d["links"].array.map(\.str))
    }
}

// MARK: - 有效期

public enum LinkExpiry {
    /// 常用档位（秒）：10 分钟、30 分钟、1 小时、2 小时、12 小时、1 天、7 天、30 天、1 年。
    public static let presets: [Int64] = [600, 1800, 3600, 7200, 43200, 86400, 604_800, 2_592_000, 31_536_000]
    /// 默认 1 小时。
    public static let defaultSeconds: Int64 = 3600

    /// 不超过上限的档位（max 为 0 表示不限）。
    public static func presets(max: Int64) -> [Int64] {
        max > 0 ? presets.filter { $0 <= max } : presets
    }

    /// 自定义有效期的单位。
    public enum Unit: String, CaseIterable, Sendable {
        case minutes, hours, days
        public var seconds: Int64 {
            switch self {
            case .minutes: return 60
            case .hours: return 3600
            case .days: return 86400
            }
        }
    }

    public enum Problem: Equatable, Sendable {
        case invalid
        case tooLong(max: Int64)
    }

    /// 校验有效期：必须是正数，且不超过上限（max 为 0 表示不限）。
    public static func validate(_ seconds: Int64, max: Int64) -> Problem? {
        if seconds <= 0 { return .invalid }
        if max > 0 && seconds > max { return .tooLong(max: max) }
        return nil
    }

    /// 自定义输入换成秒：数字必须是正整数。
    public static func seconds(_ text: String, unit: Unit) -> Int64? {
        let t = text.trimmingCharacters(in: .whitespaces)
        guard let n = Int64(t), n > 0, n <= 100_000_000 else { return nil }
        return n * unit.seconds
    }

    /// 档位的名字：「10 分钟」「1 小时」「7 天」「1 年」（取能整除的最大单位）。
    public static func label(_ seconds: Int64) -> String {
        let en = KitText.english
        func unit(_ n: Int64, _ zh: String, _ one: String, _ many: String) -> String {
            en ? "\(n) \(n == 1 ? one : many)" : "\(n) \(zh)"
        }
        if seconds >= 31_536_000 && seconds % 31_536_000 == 0 { return unit(seconds / 31_536_000, "年", "year", "years") }
        if seconds >= 86400 && seconds % 86400 == 0 { return unit(seconds / 86400, "天", "day", "days") }
        if seconds >= 3600 && seconds % 3600 == 0 { return unit(seconds / 3600, "小时", "hour", "hours") }
        if seconds >= 60 && seconds % 60 == 0 { return unit(seconds / 60, "分钟", "minute", "minutes") }
        return unit(seconds, "秒", "second", "seconds")
    }

    /// 自定义时把已有的秒数拆成「数字 + 单位」（取能整除的最大单位）。
    public static func split(_ seconds: Int64) -> (Int64, Unit) {
        if seconds >= 86400 && seconds % 86400 == 0 { return (seconds / 86400, .days) }
        if seconds >= 3600 && seconds % 3600 == 0 { return (seconds / 3600, .hours) }
        return (max(1, seconds / 60), .minutes)
    }
}

// MARK: - 生成访问链接

public enum PublicLinkKind {
    /// 默认选「带签名」：公共读 → 不带签名；私有读或未知 → 带签名（域名不能签名时只能不带签名）。
    public static func defaultSigned(public isPublic: Bool?, signable: Bool) -> Bool {
        signable && isPublic != true
    }
}

/// POST /fs/public-link 与 /fs/public-link/export 的公共参数。
public struct PublicLinkRequest: Sendable, Equatable {
    public var path: String
    public var domain: String
    public var signed: Bool
    public var expiresSeconds: Int64
    public var download: Bool

    public init(path: String, domain: String = "", signed: Bool, expiresSeconds: Int64 = 0, download: Bool = false) {
        self.path = path; self.domain = domain; self.signed = signed; self.expiresSeconds = expiresSeconds; self.download = download
    }

    /// 请求体：不带签名时不发有效期与附件（内核对不带签名的地址忽略附件）。
    public var body: JSON {
        var b: JSON = ["path": JSON(path), "signed": JSON(signed)]
        if !domain.isEmpty { b["domain"] = JSON(domain) }
        if signed {
            b["expires_seconds"] = JSON(expiresSeconds)
            if download { b["download"] = true }
        }
        return b
    }
}

/// 导出格式。
public enum LinkExportFormat: String, Sendable {
    case txt, csv
}

/// 导出的结果（响应头 X-Lemuni-Count、X-Lemuni-Truncated）。
public struct LinkExportResult: Sendable, Equatable {
    public var count: Int
    public var truncated: Bool
    public init(count: Int, truncated: Bool) { self.count = count; self.truncated = truncated }

    public init(head: HTTPResponseHead) {
        count = Int(head.header("x-lemuni-count") ?? "") ?? 0
        truncated = (head.header("x-lemuni-truncated") ?? "").lowercased() == "true"
    }
}

/// 访问链接与分享管理接口。界面用 LivePublicLinkService；离屏自测用固定数据的实现。
public protocol PublicLinkService: Sendable {
    /// POST /fs/public-link/info {path}。
    func info(path: String) async throws -> JSON
    /// POST /fs/public-link → {url, domain, signed, expires?, public}。
    func create(_ req: PublicLinkRequest) async throws -> JSON
    /// POST /fs/public-link/export，内容写进本机文件。
    func export(_ req: PublicLinkRequest, format: LinkExportFormat, recursive: Bool, to file: URL) async throws -> LinkExportResult
    /// GET /shares → {items, errors}。
    func shares() async throws -> JSON
    /// DELETE /shares/{id}?storage=。
    func cancelShare(id: String, storage: String) async throws
}

public struct LivePublicLinkService: PublicLinkService {
    public let client: LemuniClient
    public init(client: LemuniClient) { self.client = client }

    public func info(path: String) async throws -> JSON {
        // 要查域名（含 CDN 接口）与对象 ACL，给足时间
        try await client.post("/fs/public-link/info", ["path": JSON(path)], timeout: 60)
    }

    public func create(_ req: PublicLinkRequest) async throws -> JSON {
        try await client.post("/fs/public-link", req.body, timeout: 60)
    }

    public func export(_ req: PublicLinkRequest, format: LinkExportFormat, recursive: Bool, to file: URL) async throws -> LinkExportResult {
        var b = req.body
        b["format"] = JSON(format.rawValue)
        b["recursive"] = JSON(recursive)
        FileManager.default.createFile(atPath: file.path, contents: nil)
        let fh = try FileHandle(forWritingTo: file)
        defer { try? fh.close() }
        nonisolated(unsafe) var ok = true
        nonisolated(unsafe) var errBody = Data()
        do {
            // 先列完目录再写出（大目录可能要几分钟），之后才有响应头
            let head = try await client.stream("POST", client.target("/fs/public-link/export"), headers: [("Content-Type", "application/json"), ("Accept", "*/*")],
                                               body: .data(b.data()), timeout: 900, onHead: { h in
                ok = (200..<300).contains(h.status)
            }, sink: { chunk in
                if !ok { errBody.append(chunk); return true }
                try fh.write(contentsOf: chunk)
                return true
            })
            if !ok { _ = try LemuniClient.decode(head, errBody) }
            return LinkExportResult(head: head)
        } catch {
            try? fh.close()
            try? FileManager.default.removeItem(at: file)
            throw error
        }
    }

    public func shares() async throws -> JSON {
        // 内核对每个存储 20 秒超时、并发遍历
        try await client.get("/shares", timeout: 60)
    }

    public func cancelShare(id: String, storage: String) async throws {
        _ = try await client.delete("/shares/\(LemuniClient.encode(id))", ["storage": storage])
    }
}

// MARK: - 我的分享

public enum ShareListing {
    /// 名称：第一个路径的文件名，多项时「等 N 项」。
    public static func name(_ share: JSON) -> String {
        let paths = share["paths"].array.map(\.str)
        guard let first = paths.first else { return share["id"].str }
        let trimmed = first.hasSuffix("/") && first.count > 1 ? String(first.dropLast()) : first
        var base = trimmed.split(separator: "/").last.map(String.init) ?? trimmed
        if base.isEmpty { base = "/" }
        if paths.count > 1 { return base + KitText.t(" 等 \(paths.count) 项", " and \(paths.count - 1) more") }
        return base
    }

    /// 过期时间；永久有效（没有或零值时间）时为 nil。
    public static func expires(_ share: JSON) -> Date? {
        guard let d = share["expires"].date, d.timeIntervalSince1970 > 86400 else { return nil }
        return d
    }

    /// 创建时间；没有或零值时为 nil。
    public static func created(_ share: JSON) -> Date? {
        guard let d = share["created"].date, d.timeIntervalSince1970 > 86400 else { return nil }
        return d
    }

    /// 复制到剪贴板的文字：「链接：… 提取码：…」（没有提取码时只有地址）。
    public static func copyText(_ share: JSON) -> String {
        let url = share["url"].str
        let pw = share["password"].str
        if pw.isEmpty { return url }
        return KitText.t("链接：\(url) 提取码：\(pw)", "Link: \(url) Passcode: \(pw)")
    }

    /// 某个存储列出失败的提示：「<存储>：<原因>」。
    public static func errorLine(_ e: JSON) -> String {
        let msg = e["message"].string.flatMap { $0.isEmpty ? nil : $0 } ?? e["code"].str
        return e["storage"].str + KitText.t("：", ": ") + msg
    }
}
