import Foundation
import LemuniDriveKit

/// 界面文案（中英文，desktop.md §1）。键在两种语言里都必须有，--selftest 的 report.json 列出缺失的键。
enum L10n {
    /// 当前语言：zh-CN 或 en。
    nonisolated(unsafe) static var lang = "zh-CN"

    static var isZh: Bool { lang == "zh-CN" }

    /// 偏好里的语言（system / zh-CN / en）换算成实际语言。
    static func resolve(_ pref: String) -> String {
        switch pref {
        case "zh-CN", "en": return pref
        default:
            let first = Locale.preferredLanguages.first ?? "en"
            return first.hasPrefix("zh") ? "zh-CN" : "en"
        }
    }

    static func set(_ l: String) {
        lang = l
        KitText.english = l != "zh-CN"
        Fmt.locale = Locale(identifier: l == "zh-CN" ? "zh_CN" : "en_US")
    }

    static var table: [String: String] { isZh ? Strings.zh : Strings.en }

    /// 两种语言的键差异（自测报告用）。
    static func missing() -> [String: [String]] {
        let zk = Set(Strings.zh.keys), ek = Set(Strings.en.keys)
        return ["zh-CN": Array(ek.subtracting(zk)).sorted(), "en": Array(zk.subtracting(ek)).sorted()]
    }

    /// 运行时用到但表里没有的键（自测报告用）。
    nonisolated(unsafe) static var unknown = Set<String>()
}

/// 取文案；{name} 占位用 args 替换。
func tr(_ key: String, _ args: [String: Any] = [:]) -> String {
    var s: String
    if let v = L10n.table[key] {
        s = v
    } else {
        L10n.unknown.insert(key)
        s = Strings.zh[key] ?? key
    }
    for (k, v) in args { s = s.replacingOccurrences(of: "{\(k)}", with: "\(v)") }
    return s
}

/// 服务端字段的双语标签（label / label_en、name / name_en）。
func bi(_ j: JSON, _ zh: String = "label", _ en: String = "label_en") -> String {
    L10n.isZh ? (j[zh].string ?? j[en].str) : (j[en].string.flatMap { $0.isEmpty ? nil : $0 } ?? j[zh].str)
}
