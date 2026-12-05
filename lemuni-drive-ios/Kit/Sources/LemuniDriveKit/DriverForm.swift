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
        // 驱动声明这种方式不需要交互登录（AuthInfo.mode_actions = none）
        if auth["mode_actions"][v.str].string == "none" { return false }
        return modes.contains(v.str)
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

/// 存储表单的登录区（docs/desktop.md §6.1.1、docs/drivers.md §3.3）：
/// 登录方式下拉右边同一行是登录按钮（文字随方式变化），按钮右边是登录状态；from_auth 字段一律不画输入框。
public enum StorageLogin {
    /// 登录按钮的动作种类，界面按它给出按钮文字。
    public enum Action: Equatable, Sendable {
        case qrcode       // 扫码登录
        case webview      // 打开官方登录页
        case pasteCookie  // 粘贴 Cookie
        case pasteToken   // 粘贴令牌
        case deviceCode   // 设备码授权
        case authorize    // 授权（浏览器授权码等其他方式）
        case none         // 这种方式不需要交互登录（例如填 AccessKey），不显示登录按钮
    }

    /// 登录状态：未登录 / 已登录（账号可能为空）/ 需要重新登录。
    public enum State: Equatable, Sendable {
        case signedOut
        case signedIn(String)
        case needsLogin
    }

    /// 选择登录方式的字段（驱动只有一种方式时为 nil）。
    public static func modeField(_ driver: JSON) -> JSON? {
        let key = driver["auth"]["mode_field"].str
        if key.isEmpty { return nil }
        return driver["fields"].array.first { $0["key"].str == key }
    }

    /// 登录方式下拉的选项：本端没有内嵌浏览器时隐藏 webview_modes 里的方式。
    public static func modeOptions(_ driver: JSON, webview: Bool) -> [JSON] {
        guard let f = modeField(driver) else { return [] }
        let hidden = Set(webview ? [] : driver["auth"]["webview_modes"].stringArray)
        return f["options"].array.filter { !hidden.contains($0["value"].str) }
    }

    /// 当前选中的登录方式（没有登录方式字段时为唯一的那种方式）。
    public static func currentMode(_ driver: JSON, _ values: [String: JSON]) -> String {
        guard let f = modeField(driver) else { return driver["auth"]["modes"].stringArray.first ?? "" }
        let v = values[f["key"].str] ?? DriverForm.defaultOf(f)
        return v.str
    }

    /// 登录方式对应的按钮动作。优先用驱动声明的 AuthInfo.mode_actions；没有该键时按方式名推断（老内核）。
    public static func action(_ driver: JSON, mode: String) -> Action {
        switch driver["auth"]["mode_actions"][mode].string {
        case "qrcode": return .qrcode
        case "webview": return .webview
        case "paste_cookie": return .pasteCookie
        case "paste_token": return .pasteToken
        case "device": return .deviceCode
        case "authorize": return .authorize
        case "none": return .none
        default: break
        }
        if driver["auth"]["webview_modes"].stringArray.contains(mode) { return .webview }
        let m = mode.lowercased()
        if m.contains("cookie") { return .pasteCookie }
        if m.contains("paste") || m.contains("token") { return .pasteToken }
        if m.contains("qr") { return .qrcode }
        if m.contains("device") { return .deviceCode }
        return .authorize
    }

    /// 表单里要画成输入框的字段：去掉登录方式字段（在登录区单独显示）与全部 from_auth 字段。
    public static func formFields(_ driver: JSON, _ values: [String: JSON]) -> [JSON] {
        let fields = driver["fields"].array
        let modeKey = driver["auth"]["mode_field"].str
        return DriverForm.visibleFields(fields, values).filter { f in
            !f["from_auth"].bool && (modeKey.isEmpty || f["key"].str != modeKey)
        }
    }

    /// 已保存配置里的账号名（DriverInfo.account_field 对应的值）。
    public static func savedAccount(_ driver: JSON, config: JSON) -> String {
        let key = driver["account_field"].str
        guard !key.isEmpty else { return "" }
        let v = config[key]
        if v.isObject { return "" } // 密钥字段（{"set": true}）不是账号名
        return v.str.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    /// 登录状态。
    /// - sessionAccount：本次在表单里刚完成登录时的账号（AuthStep.account，可能为空串）；没有登录过为 nil。
    /// - storage：编辑已有存储时的存储（含 status 与 config）；添加时为 nil。
    public static func state(_ driver: JSON, storage: JSON?, values: [String: JSON], sessionAccount: String?) -> State {
        if let a = sessionAccount { return .signedIn(a) }
        guard let s = storage else { return .signedOut }
        // 编辑时改了登录方式：在新方式下还没登录
        if let f = modeField(driver) {
            let key = f["key"].str
            let saved = s["config"].object[key] ?? DriverForm.defaultOf(f)
            if !DriverForm.same(saved, values[key] ?? DriverForm.defaultOf(f)) { return .signedOut }
        }
        if StorageStatus.needsLogin(s["status"].str) { return .needsLogin }
        return .signedIn(savedAccount(driver, config: s["config"]))
    }

    /// 编辑已有存储时表单里改了的登录方式（改了时返回 {mode_field: 新值}，否则 nil）。
    /// 登录时作为 POST /storages/{id}/login/start 的 {"config": …} 一起提交，不必先保存。
    public static func pendingModeChange(_ driver: JSON, storage: JSON, values: [String: JSON]) -> JSON? {
        guard let f = modeField(driver) else { return nil }
        let key = f["key"].str
        let saved = storage["config"].object[key] ?? DriverForm.defaultOf(f)
        let now = values[key] ?? DriverForm.defaultOf(f)
        if DriverForm.same(saved, now) { return nil }
        return [key: now]
    }
}
