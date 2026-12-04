import Foundation

/// 驱动配置表单（vfs.DriverInfo.Fields）的纯逻辑：显示条件、初始值、校验、提交内容。
/// 与 Web 的 lib/driverForm.ts 同一套规则；界面不写死任何驱动的字段（spec §6）。
///
/// 密钥字段只写不读（spec §12.3）：接口返回 {"set": true} 表示已设置；修改时留空表示保持原值；
/// 修改了标记 endpoint 的字段时，全部可见密钥字段必须重新输入。
public enum DriverForm {
    public enum FieldError: String, Sendable { case required, number, reenter }

    public static func isSecretSet(_ v: JSON) -> Bool { v["set"].bool }

    /// 字段默认值：bool 为 false，select 为第一项，其余为空串。
    public static func defaultOf(_ f: JSON) -> JSON {
        if !f["default"].isNull { return f["default"] }
        if f["type"].str == "bool" { return .bool(false) }
        if f["type"].str == "select", let first = f["options"].array.first { return first["value"] }
        return .string("")
    }

    static func same(_ a: JSON, _ b: JSON) -> Bool {
        func s(_ j: JSON) -> String { j.isNull ? "" : j.str }
        return s(a) == s(b)
    }

    /// 按 show_if 判断是否显示；条件值可以是数组（任一相等即可）。
    public static func visible(_ f: JSON, values: [String: JSON], fields: [JSON]) -> Bool {
        let cond = f["show_if"].object
        if cond.isEmpty { return true }
        for (k, want) in cond {
            let dep = fields.first { $0["key"].str == k }
            let have = values[k] ?? (dep.map(defaultOf) ?? .null)
            if want.isArray {
                if !want.array.contains(where: { same($0, have) }) { return false }
            } else if !same(want, have) { return false }
        }
        return true
    }

    public static func visibleFields(_ fields: [JSON], _ values: [String: JSON]) -> [JSON] {
        fields.filter { visible($0, values: values, fields: fields) }
    }

    /// 初始值：编辑时取已有配置（密钥字段一律留空），否则取默认值。
    public static func initialValues(_ fields: [JSON], config: JSON = .null) -> [String: JSON] {
        var out: [String: JSON] = [:]
        for f in fields {
            let k = f["key"].str
            let has = config.object[k] != nil
            if f["secret"].bool { out[k] = "" }
            else if has && !isSecretSet(config[k]) { out[k] = config[k] }
            else { out[k] = defaultOf(f) }
        }
        return out
    }

    static func isEmpty(_ v: JSON) -> Bool {
        switch v {
        case .null: return true
        case .string(let s): return s.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
        default: return false
        }
    }

    /// 按字段类型转换输入值；数字非法时返回 nil 并给出 number 错误。
    static func coerce(_ f: JSON, _ v: JSON) -> (JSON?, Bool) {
        let t = f["type"].str
        if t == "bool" { return (.bool(v.bool), true) }
        if t == "number" {
            if isEmpty(v) { return (nil, true) }
            if case .number = v { return (v, true) }
            if let d = Double(v.str.trimmingCharacters(in: .whitespaces)), d.isFinite { return (.number(d), true) }
            return (nil, false)
        }
        if f["secret"].bool || t == "password" || t == "textarea" { return (.string(v.str), true) }
        if case .string(let s) = v { return (.string(s.trimmingCharacters(in: .whitespacesAndNewlines)), true) }
        return (v, true)
    }

    public static func endpointChanged(_ fields: [JSON], _ values: [String: JSON], original: JSON) -> Bool {
        guard original.isObject else { return false }
        return fields.contains { f in
            guard f["endpoint"].bool, visible(f, values: values, fields: fields) else { return false }
            let (v, _) = coerce(f, values[f["key"].str] ?? .null)
            let before = original.object[f["key"].str] ?? defaultOf(f)
            return !same(v ?? .null, before)
        }
    }

    /// 生成提交给接口的 config 与逐字段错误。create 提交全部可见字段；edit 只提交改过的非密钥字段与填写了的密钥字段。
    public static func build(_ fields: [JSON], _ values: [String: JSON], edit: Bool, original: JSON = .null,
                             authorized: Bool = false) -> (config: JSON, errors: [String: FieldError]) {
        var config: [String: JSON] = [:]
        var errors: [String: FieldError] = [:]
        let reenter = edit && endpointChanged(fields, values, original: original)
        for f in visibleFields(fields, values) {
            let k = f["key"].str
            let raw = values[k] ?? .null
            if f["from_auth"].bool && isEmpty(raw) { continue }
            if f["secret"].bool {
                let typed = !isEmpty(raw)
                let wasSet = isSecretSet(original[k])
                if typed { config[k] = coerce(f, raw).0 }
                else if edit && reenter && wasSet { errors[k] = .reenter }
                else if f["required"].bool && !(edit && wasSet) && !(authorized && f["from_auth"].bool) { errors[k] = .required }
                continue
            }
            let (v, okNum) = coerce(f, raw)
            if !okNum { errors[k] = .number; continue }
            if f["required"].bool && f["type"].str != "bool" && isEmpty(v ?? .null) { errors[k] = .required; continue }
            if !edit {
                if let v { config[k] = v }
            } else {
                let before = original.object[k] ?? defaultOf(f)
                if !same(v ?? .string(""), before) { config[k] = v ?? .null }
            }
        }
        return (.object(config), errors)
    }

    /// 交互授权（扫码）前要提交的配置：只取可见的非密钥、非 from_auth 字段。
    public static func authPrefill(_ fields: [JSON], _ values: [String: JSON]) -> JSON {
        var out: [String: JSON] = [:]
        for f in visibleFields(fields, values) where !f["from_auth"].bool {
            let (v, _) = coerce(f, values[f["key"].str] ?? .null)
            if let v, !isEmpty(v) { out[f["key"].str] = v }
        }
        return .object(out)
    }

    /// 当前登录方式是否需要交互授权。
    public static func needsInteractiveAuth(_ driver: JSON, _ values: [String: JSON]) -> Bool {
        let auth = driver["auth"]
        let modes = auth["modes"].stringArray
        if modes.isEmpty { return false }
        let mf = auth["mode_field"].str
        if mf.isEmpty { return true }
        let f = driver["fields"].array.first { $0["key"].str == mf }
        let v = values[mf] ?? (f.map(defaultOf) ?? .null)
        // auth.mode_actions 标成 none 的方式不需要交互登录
        if auth["mode_actions"][v.str].str == "none" { return false }
        return modes.contains(v.str)
    }

    /// 当前登录方式是否是「内嵌官方登录页」（auth.webview_modes，docs/drivers.md §3.1）。
    /// 桌面客户端能完成这种登录（WKWebView），所以登录方式下拉里照常显示这些方式（Web 与终端才隐藏）。
    public static func isWebViewMode(_ driver: JSON, _ values: [String: JSON]) -> Bool {
        let auth = driver["auth"]
        let web = auth["webview_modes"].stringArray
        let mf = auth["mode_field"].str
        if web.isEmpty || mf.isEmpty { return false }
        let f = driver["fields"].array.first { $0["key"].str == mf }
        let v = values[mf] ?? (f.map(defaultOf) ?? .null)
        return web.contains(v.str)
    }

    /// 当前选中的登录方式（auth.mode_field 的值；只有一种方式时取 auth.modes 的第一项）。
    public static func currentMode(_ driver: JSON, _ values: [String: JSON]) -> String {
        let auth = driver["auth"]
        let mf = auth["mode_field"].str
        if mf.isEmpty { return auth["modes"].stringArray.first ?? "" }
        let f = driver["fields"].array.first { $0["key"].str == mf }
        return (values[mf] ?? (f.map(defaultOf) ?? .null)).str
    }

    /// 登录按钮的种类（docs/desktop.md §6.1.1：按钮文字随方式变化）。
    /// 内核给了 auth.mode_actions（登录方式 → qrcode / webview / paste_cookie / paste_token / device / authorize / none）时按它；
    /// 没有该键时按通用约定推断：webview_modes 里的是官方登录页；名字含 qr 的是扫码；含 cookie / token 的是粘贴；含 device 的是设备码；其余是授权（OAuth 授权码等）。
    public enum LoginKind: String, Sendable { case qrcode, webview, cookie, token, device, authorize, none }

    /// 内核是否提供 auth.mode_actions（同一批新增的还有 login/start 接受未保存的 config）。
    public static func hasModeActions(_ driver: JSON) -> Bool { driver["auth"]["mode_actions"].isObject }

    public static func loginKind(_ driver: JSON, mode: String) -> LoginKind {
        switch driver["auth"]["mode_actions"][mode].str {
        case "qrcode": return .qrcode
        case "webview": return .webview
        case "paste_cookie": return .cookie
        case "paste_token": return .token
        case "device": return .device
        case "authorize": return .authorize
        case "none": return .none
        default: break
        }
        if driver["auth"]["webview_modes"].stringArray.contains(mode) { return .webview }
        let m = mode.lowercased()
        if m.contains("qr") { return .qrcode }
        if m.contains("cookie") { return .cookie }
        if m.contains("token") { return .token }
        if m.contains("device") { return .device }
        return .authorize
    }

    /// 表单里要画成输入框的字段：from_auth 字段（Cookie、令牌、账号名等）一律不画，由登录流程写入（docs/drivers.md §3.3）。
    public static func formFields(_ fields: [JSON]) -> [JSON] { fields.filter { !$0["from_auth"].bool } }

    /// 已保存配置里的账号显示名（DriverInfo.account_field 对应的值），没有时为空串。
    public static func savedAccount(_ driver: JSON, config: JSON) -> String {
        let k = driver["account_field"].str
        guard !k.isEmpty, !isSecretSet(config[k]) else { return "" }
        let v = config[k]
        return v.isNull ? "" : v.str.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    /// 字段说明（「i」气泡）：英文界面用 help_en，没有时退回 help；两者都空时为空串（界面不显示「i」）。
    public static func help(_ f: JSON, english: Bool) -> String {
        let zh = f["help"].str.trimmingCharacters(in: .whitespacesAndNewlines)
        let en = f["help_en"].str.trimmingCharacters(in: .whitespacesAndNewlines)
        return english ? (en.isEmpty ? zh : en) : (zh.isEmpty ? en : zh)
    }

    /// 存储名（spec §7）：字母数字、汉字、_ . -，1～64 个字符。
    public static func validStorageName(_ name: String) -> Bool {
        guard (1...64).contains(name.count), name != ".", name != ".." else { return false }
        return name.unicodeScalars.allSatisfy { c in
            (c.isASCII && (CharacterSet.alphanumerics.contains(c) || "_.-".unicodeScalars.contains(c)))
                || (0x4E00...0x9FFF).contains(c.value) || (0x3400...0x4DBF).contains(c.value) || (0x20000...0x2EBEF).contains(c.value)
        }
    }

    /// 轮询间隔：poll_after 可能是 Go Duration 纳秒、毫秒或秒（同 Web lib/format.ts pollDelayMs）。
    public static func pollDelay(_ v: JSON) -> TimeInterval {
        let n = v.double
        if n <= 0 { return 2 }
        var s: Double
        if n >= 1_000_000 { s = n / 1e9 } else if n >= 100 { s = n / 1000 } else { s = n }
        return min(10, max(1, s))
    }
}
