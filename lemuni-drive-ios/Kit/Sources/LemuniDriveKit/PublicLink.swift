import Combine
import Foundation

// 访问链接（对象存储）与原生分享管理（docs/spec.md §8.5）。
//
// 这里是与界面无关的部分：
//   LinkCaps / LinkCapsResolver  驱动的链接能力（GET /drivers 的 links）与「路径属于哪个驱动」，决定文件菜单出不出现入口；
//   PublicLinkInfo 等            POST /fs/public-link/info、/fs/public-link 的返回；
//   ExpirySetting / ExpiryMemory 有效期档位、自定义、上限校验与「记住上次选择」；
//   PublicLinkDialogModel        「生成访问链接」「导出访问链接」两个对话框共用的状态机；
//   MySharesModel                「我的分享」列表（GET /shares 的 {items, errors}、取消分享）。
//
// 生成的地址只在内存里，不写日志、不落盘（导出的文件放在临时目录，由宿主交给系统分享 / 存储到「文件」）。

// MARK: - 驱动能力

/// 一个存储的链接能力。
public struct LinkCaps: Equatable, Sendable {
    /// 原生分享（「分享链接…」）。
    public var share: Bool
    /// 访问链接（「生成访问链接…」「导出访问链接…」）。
    public var publicLink: Bool
    public init(share: Bool, publicLink: Bool) {
        self.share = share
        self.publicLink = publicLink
    }

    /// 驱动表里没有 links 字段（旧版内核 / 旧服务器）时：保持原来「分享…」总显示、没有访问链接。
    public static let legacy = LinkCaps(share: true, publicLink: false)
    public static let none = LinkCaps(share: false, publicLink: false)
}

public enum LinkCapsResolver {
    /// 驱动表（GET /drivers 的 items）是否带 links 字段：任何一项有这个键就算新版。
    public static func tableHasLinks(_ drivers: [JSON]) -> Bool {
        drivers.contains { !$0["links"].isNull }
    }

    /// 某个驱动的链接能力。驱动表没有 links 字段，或查不到这个驱动（远程服务器上的驱动本机不认识）时按旧行为。
    public static func caps(driver: String?, drivers: [JSON]) -> LinkCaps {
        guard tableHasLinks(drivers), let driver, !driver.isEmpty,
              let d = drivers.first(where: { $0["id"].str == driver }) else { return .legacy }
        let links = d["links"].stringArray
        return LinkCaps(share: links.contains("share"), publicLink: links.contains("public_link"))
    }

    /// 统一路径所在存储的驱动 ID：根下的存储直接取根目录条目的 driver；远程服务器（kind = remote）下的存储
    /// 取 /<服务器> 列表里该存储条目的 driver（远程那边的驱动 ID）。查不到时为 nil。
    /// - roots：GET /fs/list?path=/ 的条目；remoteStorages：服务器名 → /<服务器> 列表的条目。
    public static func driver(for path: String, roots: [JSON], remoteStorages: [String: [JSON]]) -> String? {
        let comps = Paths.components(path)
        guard let first = comps.first, let root = roots.first(where: { $0["name"].str == first }) else { return nil }
        if root["kind"].str == "remote" {
            guard comps.count >= 2, let list = remoteStorages[first],
                  let s = list.first(where: { $0["name"].str == comps[1] }) else { return nil }
            let d = s["driver"].str
            return d.isEmpty ? nil : d
        }
        let d = root["driver"].str
        return d.isEmpty ? nil : d
    }

    /// 统一路径的链接能力；根目录、远程服务器那一层（还不是存储）没有任何入口。
    public static func caps(for path: String, roots: [JSON], remoteStorages: [String: [JSON]], drivers: [JSON]) -> LinkCaps {
        let comps = Paths.components(path)
        guard let first = comps.first, let root = roots.first(where: { $0["name"].str == first }) else {
            return tableHasLinks(drivers) ? .none : .legacy
        }
        if root["kind"].str == "remote" && comps.count < 2 { return .none }
        return caps(driver: driver(for: path, roots: roots, remoteStorages: remoteStorages), drivers: drivers)
    }

    /// 「我的分享」入口：本机存储里有声明了 share 的（GET /shares 只遍历本机存储）。驱动表没有 links 字段时不显示。
    public static func hasShareStorage(roots: [JSON], drivers: [JSON]) -> Bool {
        guard tableHasLinks(drivers) else { return false }
        return roots.contains { r in
            r["kind"].str != "remote" && r["status"].str != "disabled" && caps(driver: r["driver"].str, drivers: drivers).share
        }
    }
}

// MARK: - 接口数据

/// 访问域名（POST /fs/public-link/info 的 domains）。
public struct LinkDomain: Equatable, Identifiable, Sendable {
    public var host: String
    public var scheme: String
    public var kind: String
    public var signable: Bool
    public var isDefault: Bool
    public var note: String
    public var noteEN: String
    public var id: String { host }

    public init(host: String, scheme: String = "https", kind: String = "default", signable: Bool = true, isDefault: Bool = false,
                note: String = "", noteEN: String = "") {
        self.host = host
        self.scheme = scheme
        self.kind = kind
        self.signable = signable
        self.isDefault = isDefault
        self.note = note
        self.noteEN = noteEN
    }

    public init(json j: JSON) {
        self.init(host: j["host"].str, scheme: j["scheme"].string ?? "https", kind: j["kind"].str, signable: j["signable"].bool,
                  isDefault: j["default"].bool, note: j["note"].str, noteEN: j["note_en"].str)
    }

    /// 类别名（按 kind 本地化）。
    public var kindTitle: String { Self.kindTitle(kind) }

    public static func kindTitle(_ kind: String) -> String {
        switch kind {
        case "default": return KitText.t("默认域名", "Default domain")
        case "accelerate": return KitText.t("全球加速域名", "Acceleration domain")
        case "custom_origin": return KitText.t("自定义源站域名", "Custom origin domain")
        case "website": return KitText.t("静态网站域名", "Static website domain")
        case "cdn": return KitText.t("CDN 加速域名", "CDN domain")
        case "manual": return KitText.t("手填域名", "Custom domain")
        default: return kind.isEmpty ? KitText.t("域名", "Domain") : kind
        }
    }

    /// 下拉里每项的文字：「类别名 · 主机」。
    public var title: String { kindTitle + " · " + host }

    /// 补充说明（跟界面语言；英文缺失时用中文）。
    public var localizedNote: String {
        if KitText.english && !noteEN.isEmpty { return noteEN }
        return note.isEmpty ? noteEN : note
    }
}

/// POST /fs/public-link/info 的返回。
public struct PublicLinkInfo: Equatable, Sendable {
    /// true 公共读、false 私有读、nil 判断不了。
    public var isPublic: Bool?
    public var publicSource: String
    public var domains: [LinkDomain]
    /// 签名地址的最长有效期（秒）；0 表示不限。
    public var maxExpiresSeconds: Int64
    public var warnings: [String]
    public var warningsEN: [String]

    public init(isPublic: Bool? = nil, publicSource: String = "", domains: [LinkDomain] = [], maxExpiresSeconds: Int64 = 0,
                warnings: [String] = [], warningsEN: [String] = []) {
        self.isPublic = isPublic
        self.publicSource = publicSource
        self.domains = domains
        self.maxExpiresSeconds = maxExpiresSeconds
        self.warnings = warnings
        self.warningsEN = warningsEN
    }

    public init(json j: JSON) {
        let p = j["public"]
        self.init(isPublic: p.isNull ? nil : p.bool, publicSource: j["public_source"].str,
                  domains: j["domains"].array.map(LinkDomain.init(json:)), maxExpiresSeconds: j["max_expires_seconds"].int64,
                  warnings: j["warnings"].stringArray, warningsEN: j["warnings_en"].stringArray)
    }

    /// 底部小字提示（跟界面语言；英文条数对不上时用中文）。
    public var localizedWarnings: [String] {
        if KitText.english && !warningsEN.isEmpty { return warningsEN }
        return warnings.isEmpty ? warningsEN : warnings
    }

    /// 默认选中的域名：标了 default 的，否则第一个。
    public var defaultDomain: LinkDomain? { domains.first { $0.isDefault } ?? domains.first }

    /// 权限未知时「i」里的说明。
    public var unknownReason: String {
        KitText.t("没能查到这个文件或存储桶的读权限（密钥可能没有查询 ACL / 桶策略的权限，或桶策略带条件）。公共读的文件可以生成不带签名的永久地址；不确定时用带签名的地址。",
                  "Couldn't read the ACL or bucket policy (the key may lack permission, or the policy has conditions). Public-read files can use a permanent unsigned link; when unsure, use a signed link.")
    }
}

/// POST /fs/public-link 的返回。
public struct PublicLinkResult: Equatable, Sendable {
    public var url: String
    public var domain: String
    public var signed: Bool
    public var expires: Date?
    public var isPublic: Bool?

    public init(url: String, domain: String = "", signed: Bool, expires: Date? = nil, isPublic: Bool? = nil) {
        self.url = url
        self.domain = domain
        self.signed = signed
        self.expires = expires
        self.isPublic = isPublic
    }

    public init(json j: JSON) {
        let p = j["public"]
        self.init(url: j["url"].str, domain: j["domain"].str, signed: j["signed"].bool, expires: ShareDates.date(j["expires"]),
                  isPublic: p.isNull ? nil : p.bool)
    }

    /// 不带签名、而且这次判断出是私有读：别人打不开。
    public var unsignedPrivate: Bool { !signed && isPublic == false }
}

/// 生成 / 导出的参数。
public struct PublicLinkRequest: Equatable, Sendable {
    public var path: String
    public var domain: String
    public var signed: Bool
    public var expiresSeconds: Int64
    public var download: Bool

    public init(path: String, domain: String = "", signed: Bool, expiresSeconds: Int64 = 0, download: Bool = false) {
        self.path = path
        self.domain = domain
        self.signed = signed
        self.expiresSeconds = expiresSeconds
        self.download = download
    }

    public var body: JSON {
        var b: JSON = ["path": JSON(path), "signed": JSON(signed)]
        if !domain.isEmpty { b["domain"] = JSON(domain) }
        if signed {
            b["expires_seconds"] = JSON(Double(expiresSeconds))
            if download { b["download"] = true }
        }
        return b
    }
}

/// 导出格式。
public enum LinkExportFormat: String, CaseIterable, Sendable {
    case txt, csv
    public var title: String { self == .txt ? KitText.t("文本", "Text") : "CSV" }
}

/// 导出结果：临时文件 + 数量 + 是否截断。
public struct LinkExportResult: Equatable, Sendable {
    public var file: URL
    public var count: Int
    public var truncated: Bool
    public init(file: URL, count: Int, truncated: Bool) {
        self.file = file
        self.count = count
        self.truncated = truncated
    }
}

public protocol PublicLinkService: Sendable {
    func info(path: String) async throws -> PublicLinkInfo
    func create(_ req: PublicLinkRequest) async throws -> PublicLinkResult
    /// 导出到 dir 下的文件（文件名取响应头 Content-Disposition，取不到用「<目录名>-links.<格式>」）。
    func export(_ req: PublicLinkRequest, format: LinkExportFormat, recursive: Bool, into dir: URL) async throws -> LinkExportResult
}

/// 真实接口（POST /api/v1/fs/public-link*）。
public struct PublicLinkAPI: PublicLinkService {
    public let client: LemuniClient
    public init(client: LemuniClient) { self.client = client }

    public func info(path: String) async throws -> PublicLinkInfo {
        PublicLinkInfo(json: try await client.post("/fs/public-link/info", ["path": JSON(path)], timeout: 60))
    }

    public func create(_ req: PublicLinkRequest) async throws -> PublicLinkResult {
        PublicLinkResult(json: try await client.post("/fs/public-link", req.body, timeout: 60))
    }

    public func export(_ req: PublicLinkRequest, format: LinkExportFormat, recursive: Bool, into dir: URL) async throws -> LinkExportResult {
        var b = req.body
        b["format"] = JSON(format.rawValue)
        b["recursive"] = JSON(recursive)
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        let part = dir.appendingPathComponent(UUID().uuidString + ".part")
        FileManager.default.createFile(atPath: part.path, contents: nil)
        let fh = try FileHandle(forWritingTo: part)
        let state = ExportState()
        do {
            let head = try await client.stream("POST", client.target("/fs/public-link/export"), headers: [("Accept", "*/*"), ("Content-Type", "application/json")],
                                               body: .data(b.data()), timeout: 600, onHead: { h in
                state.ok = (200..<300).contains(h.status)
            }, sink: { chunk in
                if !state.ok {
                    state.errBody.append(chunk)
                    return state.errBody.count < 64 * 1024
                }
                try fh.write(contentsOf: chunk)
                return true
            })
            try? fh.close()
            if !state.ok {
                try? FileManager.default.removeItem(at: part)
                _ = try LemuniClient.decode(head, state.errBody)
                throw APIError(status: head.status, code: "", message: KitText.t("导出失败", "Export failed"))
            }
            let name = LinkExportNaming.fileName(disposition: head.header("content-disposition"), path: req.path, format: format)
            let dest = dir.appendingPathComponent(name)
            try? FileManager.default.removeItem(at: dest)
            try FileManager.default.moveItem(at: part, to: dest)
            let count = Int(head.header("x-lemuni-count") ?? "") ?? 0
            let truncated = (head.header("x-lemuni-truncated") ?? "").lowercased() == "true"
            return LinkExportResult(file: dest, count: count, truncated: truncated)
        } catch {
            try? fh.close()
            try? FileManager.default.removeItem(at: part)
            throw error
        }
    }
}

private final class ExportState: @unchecked Sendable {
    var ok = false
    var errBody = Data()
}

public enum LinkExportNaming {
    /// 从 Content-Disposition 取文件名（优先 filename*=UTF-8''…），取不到时「<目录名>-links.<格式>」；去掉路径分隔符。
    public static func fileName(disposition: String?, path: String, format: LinkExportFormat) -> String {
        var name = ""
        if let d = disposition {
            if let r = d.range(of: "filename*=", options: .caseInsensitive) {
                var v = String(d[r.upperBound...])
                if let semi = v.firstIndex(of: ";") { v = String(v[..<semi]) }
                v = v.trimmingCharacters(in: .whitespaces).trimmingCharacters(in: CharacterSet(charactersIn: "\""))
                if let q = v.range(of: "''") { v = String(v[q.upperBound...]) }
                name = v.removingPercentEncoding ?? v
            } else if let r = d.range(of: "filename=", options: .caseInsensitive) {
                var v = String(d[r.upperBound...])
                if let semi = v.firstIndex(of: ";") { v = String(v[..<semi]) }
                name = v.trimmingCharacters(in: .whitespaces).trimmingCharacters(in: CharacterSet(charactersIn: "\""))
            }
        }
        name = name.replacingOccurrences(of: "/", with: "_").replacingOccurrences(of: "\\", with: "_")
        if name.isEmpty || name == "." || name == ".." {
            var base = Paths.base(path)
            if base.isEmpty || base == "/" { base = "links" }
            name = base + "-links." + format.rawValue
        }
        return name
    }
}

// MARK: - 有效期

public enum ExpiryUnit: String, CaseIterable, Sendable {
    case minute, hour, day
    public var seconds: Int64 {
        switch self {
        case .minute: return 60
        case .hour: return 3600
        case .day: return 86400
        }
    }
    public var title: String {
        switch self {
        case .minute: return KitText.t("分钟", "minutes")
        case .hour: return KitText.t("小时", "hours")
        case .day: return KitText.t("天", "days")
        }
    }
}

/// 有效期：常用档位之一，或自定义（数字 + 单位）。
public struct ExpirySetting: Equatable, Sendable {
    /// 选中的档位（秒）；nil 表示自定义。
    public var preset: Int64?
    public var customValue: String
    public var customUnit: ExpiryUnit

    public init(preset: Int64? = 3600, customValue: String = "40", customUnit: ExpiryUnit = .minute) {
        self.preset = preset
        self.customValue = customValue
        self.customUnit = customUnit
    }

    /// 常用档位：10 分钟、30 分钟、1 小时、2 小时、12 小时、1 天、7 天、30 天、1 年。
    public static let presets: [Int64] = [600, 1800, 3600, 7200, 43200, 86400, 604_800, 2_592_000, 31_536_000]
    public static let defaultSeconds: Int64 = 3600

    /// 上限内的档位（max 为 0 表示不限）。
    public static func presets(max: Int64) -> [Int64] {
        max > 0 ? presets.filter { $0 <= max } : presets
    }

    public static func title(_ seconds: Int64) -> String {
        switch seconds {
        case 31_536_000: return KitText.t("1 年", "1 year")
        case let s where s % 86400 == 0: let n = s / 86400; return KitText.t("\(n) 天", n == 1 ? "1 day" : "\(n) days")
        case let s where s % 3600 == 0: let n = s / 3600; return KitText.t("\(n) 小时", n == 1 ? "1 hour" : "\(n) hours")
        case let s where s % 60 == 0: let n = s / 60; return KitText.t("\(n) 分钟", n == 1 ? "1 minute" : "\(n) minutes")
        default: return KitText.t("\(seconds) 秒", "\(seconds) seconds")
        }
    }

    /// 上限的说法：「最长 7 天」。
    public static func limitText(_ max: Int64) -> String {
        KitText.t("最长 ", "At most ") + title(max)
    }

    /// 有效期（秒）；自定义填得不对时为 nil。
    public var seconds: Int64? {
        if let p = preset { return p }
        let v = customValue.trimmingCharacters(in: .whitespaces)
        // 上限 100 年，防止溢出
        guard let n = Int64(v), n > 0, n <= 3_153_600_000 / customUnit.seconds else { return nil }
        return n * customUnit.seconds
    }

    /// 校验：自定义没填数字 / 超过上限时给出原因。
    public func error(max: Int64) -> String? {
        guard let s = seconds else { return KitText.t("请填写有效期", "Enter how long the link stays valid") }
        if max > 0 && s > max { return Self.limitText(max) }
        return nil
    }

    /// 选中的档位超过上限时退回到不超过上限的最长档位（换了存储 / 域名之后）。
    public mutating func clamp(max: Int64) {
        guard max > 0, let p = preset, p > max else { return }
        preset = Self.presets(max: max).last ?? Self.presets.first
    }
}

/// 记住上次选择的有效期（本机偏好）。
public final class ExpiryMemory: @unchecked Sendable {
    private let defaults: UserDefaults?
    private var mem: ExpirySetting?
    private static let key = "publicLink.expiry"

    public init(defaults: UserDefaults? = .standard) { self.defaults = defaults }

    public func load() -> ExpirySetting {
        if defaults == nil { return mem ?? ExpirySetting() }
        guard let s = defaults?.string(forKey: Self.key) else { return ExpirySetting() }
        return Self.decode(s)
    }

    public func save(_ e: ExpirySetting) {
        if let d = defaults { d.set(Self.encode(e), forKey: Self.key) } else { mem = e }
    }

    /// 「preset:3600」或「custom:40:minute」。
    static func encode(_ e: ExpirySetting) -> String {
        if let p = e.preset { return "preset:\(p)" }
        return "custom:\(e.customValue):\(e.customUnit.rawValue)"
    }

    static func decode(_ s: String) -> ExpirySetting {
        let parts = s.split(separator: ":", omittingEmptySubsequences: false).map(String.init)
        if parts.count == 2, parts[0] == "preset", let p = Int64(parts[1]), ExpirySetting.presets.contains(p) {
            return ExpirySetting(preset: p)
        }
        if parts.count == 3, parts[0] == "custom", let u = ExpiryUnit(rawValue: parts[2]) {
            return ExpirySetting(preset: nil, customValue: parts[1], customUnit: u)
        }
        return ExpirySetting()
    }
}

// MARK: - 对话框状态

public enum PublicLinkPhase: Equatable, Sendable {
    case loading
    case failed(String)
    case ready
}

/// 「生成访问链接」（文件）与「导出访问链接」（目录）对话框的状态。
@MainActor
public final class PublicLinkDialogModel: ObservableObject {
    public let service: PublicLinkService?
    public let memory: ExpiryMemory
    public let path: String
    /// true 为「导出访问链接」（目录）。
    public let exporting: Bool

    @Published public var phase: PublicLinkPhase = .loading
    @Published public var info = PublicLinkInfo()
    @Published public private(set) var domainHost: String = ""
    @Published public private(set) var signed: Bool = true
    @Published public var expiry: ExpirySetting { didSet { if expiry != oldValue { optionsChanged() } } }
    @Published public var download: Bool = false { didSet { if download != oldValue { optionsChanged() } } }
    @Published public var format: LinkExportFormat = .txt
    @Published public var recursive: Bool = true
    @Published public var working = false
    @Published public var result: PublicLinkResult?
    @Published public var exportResult: LinkExportResult?
    @Published public var error: String?

    /// 导出文件放在哪个目录（App 用临时目录）。
    public var exportDirectory: URL = FileManager.default.temporaryDirectory.appendingPathComponent("public-links", isDirectory: true)

    public init(path: String, exporting: Bool, service: PublicLinkService?, memory: ExpiryMemory = ExpiryMemory()) {
        self.path = path
        self.exporting = exporting
        self.service = service
        self.memory = memory
        self.expiry = memory.load()
    }

    public var name: String { Paths.base(path) }
    public var selectedDomain: LinkDomain? { info.domains.first { $0.host == domainHost } ?? info.defaultDomain }
    /// 选中的域名能不能生成带签名的地址。
    public var signableDomain: Bool { selectedDomain?.signable ?? true }
    public var presets: [Int64] { ExpirySetting.presets(max: info.maxExpiresSeconds) }
    public var expiryError: String? { signed ? expiry.error(max: info.maxExpiresSeconds) : nil }

    public var canSubmit: Bool {
        phase == .ready && !working && !info.domains.isEmpty && (!signed || (signableDomain && expiryError == nil))
    }

    // MARK: 加载

    public func load() {
        guard let service else { return }
        phase = .loading
        error = nil
        let p = path
        Task { [weak self] in
            do {
                let i = try await service.info(path: p)
                self?.apply(i)
            } catch {
                guard !Self.isCancel(error) else { return }
                self?.phase = .failed(ShareDialogModel.message(error))
            }
        }
    }

    /// 拿到选项信息：默认域名；公共读默认不带签名，私有读 / 未知默认带签名；选中的档位超上限时收回。
    public func apply(_ i: PublicLinkInfo) {
        info = i
        domainHost = i.defaultDomain?.host ?? ""
        let wantSigned = i.isPublic != true
        signed = wantSigned && signableDomain
        var e = expiry
        e.clamp(max: i.maxExpiresSeconds)
        expiry = e
        result = nil
        exportResult = nil
        error = nil
        phase = .ready
    }

    // MARK: 选项

    public func selectDomain(_ host: String) {
        guard host != domainHost else { return }
        domainHost = host
        if !signableDomain { signed = false }
        optionsChanged()
    }

    public func setSigned(_ on: Bool) {
        if on && !signableDomain { return }
        guard on != signed else { return }
        signed = on
        optionsChanged()
    }

    public func selectPreset(_ seconds: Int64?) {
        var e = expiry
        e.preset = seconds
        expiry = e
    }

    /// 改了选项：已生成的地址作废，要重新点「生成」。
    private func optionsChanged() {
        result = nil
        exportResult = nil
        error = nil
    }

    public var request: PublicLinkRequest {
        PublicLinkRequest(path: path, domain: selectedDomain?.host ?? "", signed: signed,
                          expiresSeconds: signed ? (expiry.seconds ?? 0) : 0, download: signed && download)
    }

    // MARK: 生成 / 导出

    public func generate() {
        guard let service, canSubmit, !exporting else { return }
        let req = request
        working = true
        error = nil
        if signed { memory.save(expiry) }
        Task { [weak self] in
            do {
                let r = try await service.create(req)
                self?.result = r
            } catch {
                if !Self.isCancel(error) { self?.error = ShareDialogModel.message(error) }
            }
            self?.working = false
        }
    }

    public func export() {
        guard let service, canSubmit, exporting else { return }
        let req = request
        let fmt = format
        let rec = recursive
        let dir = exportDirectory
        working = true
        error = nil
        exportResult = nil
        if signed { memory.save(expiry) }
        Task { [weak self] in
            do {
                let r = try await service.export(req, format: fmt, recursive: rec, into: dir)
                self?.exportResult = r
            } catch {
                if !Self.isCancel(error) { self?.error = ShareDialogModel.message(error) }
            }
            self?.working = false
        }
    }

    /// 「将于 2026-12-14 15:40 过期」。
    public static func expiresText(_ d: Date) -> String {
        let f = DateFormatter()
        f.locale = Locale(identifier: "en_US_POSIX")
        f.dateFormat = "yyyy-MM-dd HH:mm"
        return KitText.t("将于 \(f.string(from: d)) 过期", "Expires \(f.string(from: d))")
    }

    /// 截断提示。
    public static func truncatedText(_ count: Int) -> String {
        KitText.t("只导出了前 \(count) 个文件", "Only the first \(count) files were exported")
    }

    nonisolated static func isCancel(_ e: Error) -> Bool {
        e is CancellationError || (e as? ChannelError) == .cancelled
    }
}

// MARK: - 我的分享

enum ShareDates {
    /// 接口里的时间；零值（0001-01-01）与空串当作没有。
    static func date(_ j: JSON) -> Date? {
        guard let d = j.date, d.timeIntervalSince1970 > 86400 else { return nil }
        return d
    }
}

/// 一个原生分享（GET /shares 的 items）。
public struct ShareItem: Equatable, Identifiable, Sendable {
    public var shareID: String
    public var url: String
    public var password: String
    public var paths: [String]
    public var expires: Date?
    public var created: Date?
    public var storage: String
    public var id: String { storage + "\u{0}" + shareID }

    public init(shareID: String, url: String, password: String = "", paths: [String], expires: Date? = nil, created: Date? = nil, storage: String) {
        self.shareID = shareID
        self.url = url
        self.password = password
        self.paths = paths
        self.expires = expires
        self.created = created
        self.storage = storage
    }

    public init(json j: JSON) {
        self.init(shareID: j["id"].str, url: j["url"].str, password: j["password"].str, paths: j["paths"].stringArray,
                  expires: ShareDates.date(j["expires"]), created: ShareDates.date(j["created"]), storage: j["storage"].str)
    }

    /// 名称：第一个路径的文件名，多项时「等 N 项」。
    public var name: String {
        let first = paths.first.map { Paths.base($0) } ?? ""
        let base = first.isEmpty || first == "/" ? (url.isEmpty ? shareID : url) : first
        if paths.count > 1 { return KitText.t("\(base) 等 \(paths.count) 项", "\(base) and \(paths.count - 1) more") }
        return base
    }

    /// 过期时间（永久显示「永久有效」）。
    public var expiresText: String {
        guard let e = expires else { return KitText.t("永久有效", "Never expires") }
        if e < Date() { return KitText.t("已过期", "Expired") }
        return Fmt.date(e)
    }

    public var expired: Bool { (expires.map { $0 < Date() }) ?? false }

    /// 复制的文字：「链接：… 提取码：…」。
    public var copyText: String {
        if password.isEmpty { return KitText.t("链接：", "Link: ") + url }
        return KitText.t("链接：\(url) 提取码：\(password)", "Link: \(url) Code: \(password)")
    }
}

/// GET /shares 里某个存储列出失败。
public struct ShareListError: Equatable, Identifiable, Sendable {
    public var storage: String
    public var code: String
    public var message: String
    public var id: String { storage }
    public init(storage: String, code: String = "", message: String) {
        self.storage = storage
        self.code = code
        self.message = message
    }
    public init(json j: JSON) { self.init(storage: j["storage"].str, code: j["code"].str, message: j["message"].str) }
    public var text: String { KitText.t("「\(storage)」：", "“\(storage)”: ") + (message.isEmpty ? code : message) }
}

public protocol MySharesService: Sendable {
    func list() async throws -> (items: [ShareItem], errors: [ShareListError])
    func cancel(_ item: ShareItem) async throws
}

public struct MySharesAPI: MySharesService {
    public let client: LemuniClient
    public init(client: LemuniClient) { self.client = client }

    public func list() async throws -> (items: [ShareItem], errors: [ShareListError]) {
        let r = try await client.get("/shares", timeout: 60)
        return MySharesAPI.parse(r)
    }

    /// {items, errors}；按创建时间从新到旧。
    public static func parse(_ r: JSON) -> (items: [ShareItem], errors: [ShareListError]) {
        let items = r.items.map(ShareItem.init(json:)).sorted { ($0.created ?? .distantPast) > ($1.created ?? .distantPast) }
        return (items, r["errors"].array.map(ShareListError.init(json:)))
    }

    public func cancel(_ item: ShareItem) async throws {
        _ = try await client.delete("/shares/" + LemuniClient.encode(item.shareID), ["storage": item.storage])
    }
}

@MainActor
public final class MySharesModel: ObservableObject {
    public let service: MySharesService?
    @Published public var items: [ShareItem] = []
    @Published public var errors: [ShareListError] = []
    @Published public var loading = false
    @Published public var loaded = false
    @Published public var failure: String?
    @Published public var cancelling: Set<String> = []

    public init(service: MySharesService?) { self.service = service }

    public func load() async {
        guard let service else { return }
        loading = true
        defer { loading = false }
        do {
            let r = try await service.list()
            items = r.items
            errors = r.errors
            failure = nil
        } catch {
            if !PublicLinkDialogModel.isCancel(error) { failure = ShareDialogModel.message(error) }
        }
        loaded = true
    }

    /// 取消分享；成功后从列表去掉。失败时返回原因。
    public func cancel(_ item: ShareItem) async -> String? {
        guard let service else { return nil }
        cancelling.insert(item.id)
        defer { cancelling.remove(item.id) }
        do {
            try await service.cancel(item)
            items.removeAll { $0.id == item.id }
            return nil
        } catch {
            return ShareDialogModel.message(error)
        }
    }
}
