import Foundation
import LemuniDriveKit

/// 界面文字：中英双语，跟随系统首选语言（中文系统显示中文，其余显示英文）。
/// 文字直接写在调用处（L("中文", "English")），读代码时一眼能看到两种写法，不维护键名表。
enum Lang {
    static let chinese: Bool = (Locale.preferredLanguages.first ?? "en").hasPrefix("zh")
}

func L(_ zh: String, _ en: String) -> String { Lang.chinese ? zh : en }

/// 接口错误的展示文字（message 已是给人看的话）。
func errorText(_ error: Error) -> String {
    if let e = error as? APIError { return e.localizedDescription }
    if let e = error as? ChannelError { return e.localizedDescription }
    if error is CancellationError { return L("已取消", "Cancelled") }
    return (error as NSError).localizedDescription
}

extension Fmt {
    static func relative(_ d: Date?) -> String {
        guard let d else { return "—" }
        let f = RelativeDateTimeFormatter()
        f.unitsStyle = .short
        f.locale = Locale(identifier: Lang.chinese ? "zh-Hans" : "en")
        return f.localizedString(for: d, relativeTo: Date())
    }
}

/// 权限名（spec §10.3：read / write / delete / manage）。
enum Perm: String, CaseIterable, Identifiable {
    case read, write, delete, manage
    var id: String { rawValue }
    var title: String {
        switch self {
        case .read: return L("读取", "Read")
        case .write: return L("读写", "Read & write")
        case .delete: return L("读写删除", "Read, write & delete")
        case .manage: return L("管理", "Manage")
        }
    }
    /// 接口里可能是名字或 1–4 的整数。
    static func of(_ j: JSON) -> Perm {
        if let s = j.string, let p = Perm(rawValue: s) { return p }
        switch j.int {
        case 1: return .read
        case 2: return .write
        case 3: return .delete
        case 4: return .manage
        default: return .read
        }
    }
}
