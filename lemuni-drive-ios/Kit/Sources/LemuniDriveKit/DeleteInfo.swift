import Foundation

// 删除确认（docs/spec.md §8.3「删除确认」）：删除前调 POST /fs/delete-info 看每个条目进哪种回收站、能否彻底删除，
// 据此决定确认框里有哪些按钮、要不要显示说明图标 i；按下按钮后逐个调 POST /fs/delete。
// 这里只放纯逻辑（解析、按钮与文字的决定、逐个删除），界面在 LemuniDriveUI.DeleteConfirmView。

/// 「移到回收站」时条目去哪里。
public enum TrashMode: String, Sendable {
    /// 网盘自带的回收站（百度网盘等），在网盘官方客户端的回收站里也能看到。
    case native
    /// 存储没有可用的自带回收站，由 LemuniDrive 移到存储里的隐藏目录 /.lemuni-trash。
    case emulated
    /// 回收站已关闭（保留 0 天），删除即彻底删除。
    case off
    /// 多个条目方式不同（只出现在汇总里）。
    case mixed

    init(raw: String) { self = TrashMode(rawValue: raw) ?? .emulated }
}

public struct DeleteInfoItem: Equatable, Sendable {
    public var path: String
    public var mode: TrashMode
    public var days: Int
    public var canPurge: Bool

    public init(path: String, mode: TrashMode, days: Int, canPurge: Bool) {
        self.path = path
        self.mode = mode
        self.days = days
        self.canPurge = canPurge
    }
}

/// /fs/delete-info 的返回。
public struct DeleteInfo: Equatable, Sendable {
    public var mode: TrashMode
    public var days: Int
    public var canPurge: Bool
    public var items: [DeleteInfoItem]

    public init(mode: TrashMode, days: Int, canPurge: Bool, items: [DeleteInfoItem] = []) {
        self.mode = mode
        self.days = days
        self.canPurge = canPurge
        self.items = items
    }

    public init(json j: JSON) {
        mode = TrashMode(raw: j["mode"].str)
        days = j["days"].int
        canPurge = j["can_purge"].bool
        items = j["items"].items.map { DeleteInfoItem(path: $0["path"].str, mode: TrashMode(raw: $0["mode"].str), days: $0["days"].int, canPurge: $0["can_purge"].bool) }
    }

    /// 取删除说明；失败（老内核没有这个接口、网络问题等）返回 nil，确认框照样给两个按钮。
    public static func fetch(_ client: LemuniClient, paths: [String]) async -> DeleteInfo? {
        guard !paths.isEmpty else { return nil }
        do {
            let r = try await client.post("/fs/delete-info", ["paths": .array(paths.map { .string($0) })], timeout: 15)
            guard r.isObject, !r["mode"].str.isEmpty else { return nil }
            return DeleteInfo(json: r)
        } catch {
            return nil
        }
    }
}

/// 确认框的内容：标题、哪些按钮、说明文字、是否显示 i。
public struct DeletePlan: Equatable, Sendable {
    /// 条目数与单个条目时的名字。
    public var count: Int
    public var name: String
    /// 说明是否取到了（没取到时两个按钮都给，不显示 i）。
    public var known: Bool
    public var mode: TrashMode
    public var days: Int
    public var canPurge: Bool
    /// 用 LemuniDrive 模拟回收站的存储名（按出现顺序去重）。
    public var emulatedStorages: [String]
    /// 回收站已关闭的条目数（mixed 时提示这些会直接彻底删除）。
    public var offCount: Int

    public init(names: [String], info: DeleteInfo?) {
        count = names.count
        name = names.count == 1 ? names[0] : ""
        known = info != nil
        mode = info?.mode ?? .native
        days = info?.days ?? 0
        canPurge = info?.canPurge ?? true
        var seen = Set<String>()
        var storages: [String] = []
        for it in info?.items ?? [] where it.mode == .emulated {
            let s = Self.storage(of: it.path)
            if !s.isEmpty, seen.insert(s).inserted { storages.append(s) }
        }
        emulatedStorages = storages
        offCount = (info?.items ?? []).filter { $0.mode == .off }.count
    }

    /// 统一路径的第一段是存储名。
    static func storage(of path: String) -> String {
        path.split(separator: "/", omittingEmptySubsequences: true).first.map(String.init) ?? ""
    }

    // MARK: 按钮

    /// 「移到回收站」：回收站全部关闭时没有。
    public var showsTrash: Bool { !known || mode != .off }
    /// 「彻底删除」：没有 purge 权限时没有（说明没取到时照样给，由内核判断）。
    public var showsPurge: Bool { !known || canPurge }
    /// 小 i：有条目用 LemuniDrive 模拟的回收站时显示（只在「移到回收站」旁）。
    public var showsInfo: Bool { known && showsTrash && !emulatedStorages.isEmpty }
    /// 一个能删的按钮都没有（回收站关闭且没有彻底删除的权限）。
    public var nothingAllowed: Bool { !showsTrash && !showsPurge }

    // MARK: 文字

    public var title: String {
        count == 1 ? KitText.t("删除“\(name)”？", "Delete “\(name)”?")
                   : KitText.t("删除 \(count) 项？", "Delete \(count) items?")
    }

    public var trashTitle: String { KitText.t("移到回收站", "Move to Trash") }
    public var purgeTitle: String { KitText.t("彻底删除", "Delete Permanently") }
    public var cancelTitle: String { KitText.t("取消", "Cancel") }

    /// 「移到回收站」下面的一行说明。
    public var trashNote: String {
        var s = days > 0 ? KitText.t("可在回收站恢复，保留 \(days) 天", "Can be restored from Trash for \(days) days")
                         : KitText.t("可在回收站恢复", "Can be restored from Trash")
        if known && mode == .mixed && offCount > 0 {
            s += KitText.t("；其中 \(offCount) 项所在存储的回收站已关闭，会直接彻底删除",
                           ". \(offCount) of them are on storage with Trash turned off and will be deleted permanently")
        }
        return s
    }

    /// 「彻底删除」下面的一行说明。
    public var purgeNote: String { KitText.t("无法恢复", "This can't be undone") }

    /// 回收站关闭 / 没有权限时显示在按钮上方的提示；没有时为空。
    public var notice: String {
        guard known else { return "" }
        if mode == .off {
            return canPurge ? KitText.t("回收站已关闭，删除后无法恢复。", "Trash is turned off. Deleted items can't be restored.")
                            : KitText.t("回收站已关闭，且你没有彻底删除的权限，无法删除。",
                                        "Trash is turned off and you don't have permission to delete permanently.")
        }
        return ""
    }

    /// 点 i 展开的说明。
    public var infoText: String {
        guard showsInfo else { return "" }
        let n = days > 0 ? days : 30
        let lead: String
        if mode == .emulated || emulatedStorages.count == 0 {
            lead = KitText.t("这个存储没有可用的自带回收站，", "This storage has no usable built-in trash, so ")
        } else {
            let shown = emulatedStorages.prefix(3)
            let more = emulatedStorages.count > 3
            lead = KitText.t("\(shown.joined(separator: "、"))\(more ? " 等" : "")没有可用的自带回收站，",
                             "\(shown.joined(separator: ", "))\(more ? " and others" : "") \(emulatedStorages.count == 1 ? "has" : "have") no usable built-in trash, so ")
        }
        return lead + KitText.t(
            "「移到回收站」由 LemuniDrive 实现：文件会移到存储里的隐藏目录 .lemuni-trash，仍占用空间与费用，保留 \(n) 天后才真正删除；在网盘官方客户端或控制台里能看到这个目录。",
            "“Move to Trash” is handled by LemuniDrive: items go to a hidden .lemuni-trash folder in the storage, still use space and may still be billed, and are removed after \(n) days. The folder is visible in the provider's own app or console.")
    }
}

/// 逐个删除的结果。
public struct DeleteOutcome: Equatable, Sendable {
    public var done: [String] = []
    /// 失败的路径与错误文字。
    public var failed: [Failure] = []
    public var cancelled = false

    public struct Failure: Equatable, Sendable {
        public var path: String
        public var message: String
    }

    public init() {}

    /// 结束后的提示文字与是否当错误显示。
    public func summary(permanent: Bool) -> (text: String, error: Bool) {
        let n = done.count
        if failed.isEmpty && !cancelled {
            if permanent {
                return (n == 1 ? KitText.t("已彻底删除", "Deleted permanently") : KitText.t("已彻底删除 \(n) 项", "\(n) items deleted permanently"), false)
            }
            return (n == 1 ? KitText.t("已移到回收站", "Moved to Trash") : KitText.t("\(n) 项已移到回收站", "\(n) items moved to Trash"), false)
        }
        if let f = failed.first {
            let head = done.isEmpty ? "" : KitText.t("已删除 \(n) 项，", "\(n) deleted, ")
            let name = (f.path as NSString).lastPathComponent
            let tail = failed.count > 1 ? KitText.t("（另有 \(failed.count - 1) 项失败）", " (\(failed.count - 1) more failed)") : ""
            return (head + KitText.t("“\(name)”删除失败：\(f.message)", "couldn't delete “\(name)”: \(f.message)") + tail, true)
        }
        return (KitText.t("已取消，删除了 \(n) 项", "Cancelled after deleting \(n) items"), false)
    }
}

public enum DeleteRunner {
    /// 逐个删除：单个失败不影响其余条目；任务取消时停下。progress(已处理数)。
    public static func run(paths: [String], permanent: Bool,
                           delete: (String, Bool) async throws -> Void,
                           message: (Error) -> String,
                           progress: (Int) -> Void = { _ in }) async -> DeleteOutcome {
        var out = DeleteOutcome()
        for (i, p) in paths.enumerated() {
            if Task.isCancelled { out.cancelled = true; break }
            do {
                try await delete(p, permanent)
                out.done.append(p)
            } catch is CancellationError {
                out.cancelled = true
                break
            } catch {
                // 通道层把取消报成自己的错误：任务已取消时按取消处理
                if Task.isCancelled { out.cancelled = true; break }
                out.failed.append(.init(path: p, message: message(error)))
            }
            progress(i + 1)
        }
        return out
    }
}
