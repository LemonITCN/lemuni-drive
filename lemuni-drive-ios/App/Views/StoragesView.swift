import LemuniDriveKit
import SwiftUI

/// 中英文字段：name / name_en、label / label_en、help / help_en。
func bi(_ j: JSON, _ zh: String = "label", _ en: String = "label_en") -> String {
    if !Lang.chinese, let e = j[en].string, !e.isEmpty { return e }
    return j[zh].str
}

/// 驱动列表的缓存（/drivers 很少变）。
@MainActor
final class DriverCatalog: ObservableObject {
    static let shared = DriverCatalog()
    @Published var drivers: [JSON] = []

    func load() async {
        if !drivers.isEmpty { return }
        if let r = try? await AppModel.shared.client.get("/drivers") { drivers = r.items }
    }

    func driver(_ id: String) -> JSON? { drivers.first { $0["id"].str == id } }

    /// 手机上能添加的驱动：本机目录（App 沙盒里没有意义）与远程服务器（在「远程服务器」页添加）不列出。
    var addable: [JSON] {
        drivers.filter { !$0["hidden"].bool && !["local", "lemuni"].contains($0["group"].str) && $0["id"].str != "local" && $0["id"].str != "lemuni" }
    }
}

/// 存储管理（对照 Web StoragesView）。
struct StoragesView: View {
    @EnvironmentObject var model: AppModel
    @StateObject private var catalog = DriverCatalog.shared
    @State private var storages: [JSON] = []
    @State private var state = LoadState()
    @State private var adding = false
    @State private var editing: JSON?
    @State private var relogin: JSON?
    @State private var deleting: JSON?
    @State private var testing: Int64?

    var body: some View {
        List {
            ForEach(storages, id: \.self["id"].int) { s in
                Button { editing = s } label: { row(s) }
                    .buttonStyle(.plain)
                    .contextMenu { menu(s) }
                    .swipeActions {
                        Button(role: .destructive) { deleting = s } label: { Label(L("删除", "Delete"), systemImage: "trash") }
                        Button { test(s) } label: { Label(L("测试", "Test"), systemImage: "checkmark.circle") }.tint(.blue)
                    }
            }
        }
        .overlay {
            if let e = state.error, storages.isEmpty {
                EmptyStateView(symbol: "exclamationmark.triangle", title: L("无法读取存储", "Couldn't load storage"), detail: e)
            } else if !state.loading && storages.isEmpty {
                EmptyStateView(symbol: "externaldrive.badge.plus", title: L("还没有存储", "No storage yet"),
                               detail: L("添加网盘、对象存储或文件协议，统一在这里管理。", "Add cloud drives, object storage or file protocols and manage them here."),
                               action: (L("添加存储", "Add Storage"), { adding = true }))
            }
        }
        .navigationTitle(L("存储", "Storage"))
        .toolbar {
            ToolbarItem(placement: .primaryAction) {
                Button { adding = true } label: { Label(L("添加存储", "Add Storage"), systemImage: "plus") }
                    .keyboardShortcut("n", modifiers: .command)
            }
        }
        .refreshable { await load() }
        .task { await load() }
        .sheet(isPresented: $adding) {
            NavigationStack { DriverPicker { adding = false; Task { await load() } } }
        }
        .sheet(item: Binding(get: { editing.map { IdentifiedStorage(json: $0) } }, set: { editing = $0?.json })) { s in
            NavigationStack {
                if let d = catalog.driver(s.json["driver"].str) {
                    StorageEditor(driver: d, storage: s.json) { editing = nil; Task { await load() } }
                } else {
                    ProgressView().task { await catalog.load() }
                }
            }
        }
        .sheet(item: Binding(get: { relogin.map { IdentifiedStorage(json: $0) } }, set: { relogin = $0?.json })) { s in
            NavigationStack {
                LoginFlowView(storageID: s.json["id"].int64, driverID: nil, config: nil) { _, _ in
                    relogin = nil
                    Task { await load(); await model.refreshRoot() }
                }
            }
        }
        .confirmationDialog(L("删除存储「\(deleting?["name"].str ?? "")」？", "Delete storage “\(deleting?["name"].str ?? "")”?"),
                            isPresented: Binding(get: { deleting != nil }, set: { if !$0 { deleting = nil } }), titleVisibility: .visible) {
            Button(L("删除", "Delete"), role: .destructive) { delete() }
        } message: {
            Text(L("只删除 LemuniDrive 里的连接配置，不会删除存储里的文件。", "Only the connection in LemuniDrive is removed. Files in the storage are not deleted."))
        }
    }

    private func row(_ s: JSON) -> some View {
        HStack(spacing: 12) {
            Image(systemName: DriverSymbol.of(s["driver"].str)).font(.title3).foregroundStyle(Color.accentColor).frame(width: 30)
            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 6) {
                    Text(s["name"].str)
                    if s["read_only"].bool { Image(systemName: "lock").font(.caption).foregroundStyle(.secondary) }
                    if s["hidden_from_ai"].bool { Image(systemName: "eye.slash").font(.caption).foregroundStyle(.secondary) }
                }
                HStack(spacing: 6) {
                    Text(catalog.driver(s["driver"].str).map { bi($0, "name", "name_en") } ?? s["driver"].str)
                        .font(.caption).foregroundStyle(.secondary)
                    StorageStatusBadge(status: s["disabled"].bool ? "disabled" : s["status"].str)
                }
                if let e = s["error"].string, !e.isEmpty, !StorageStatus.needsLogin(s["status"].str) {
                    Text(e).font(.caption2).foregroundStyle(.red).lineLimit(2)
                }
            }
            Spacer(minLength: 0)
            if testing == s["id"].int64 { ProgressView() }
            if StorageStatus.needsLogin(s["status"].str) {
                Button(L("登录", "Sign In")) { relogin = s }.buttonStyle(.bordered).controlSize(.small)
            }
        }
        .contentShape(Rectangle())
    }

    @ViewBuilder private func menu(_ s: JSON) -> some View {
        Button { editing = s } label: { Label(L("编辑", "Edit"), systemImage: "pencil") }
        Button { test(s) } label: { Label(L("测试连接", "Test Connection"), systemImage: "checkmark.circle") }
        if let d = catalog.driver(s["driver"].str), !d["auth"]["modes"].array.isEmpty {
            Button { relogin = s } label: { Label(L("重新登录", "Sign In Again"), systemImage: "person.badge.key") }
        }
        Divider()
        Button(role: .destructive) { deleting = s } label: { Label(L("删除", "Delete"), systemImage: "trash") }
    }

    private func load() async {
        state.loading = true
        defer { state.loading = false }
        await catalog.load()
        do {
            storages = try await model.client.get("/storages").items
            state.error = nil
        } catch { state.error = errorText(error) }
    }

    private func test(_ s: JSON) {
        testing = s["id"].int64
        Task {
            defer { testing = nil }
            do {
                let r = try await model.client.post("/storages/\(s["id"].int)/test", timeout: 60)
                if r["ok"].isNull || r["ok"].bool {
                    model.show(L("连接正常", "Connection OK"))
                } else {
                    model.show(r["message"].string ?? r["error"].str, error: true)
                }
                await load()
            } catch { model.fail(error) }
        }
    }

    private func delete() {
        guard let s = deleting else { return }
        deleting = nil
        model.run {
            _ = try await model.client.delete("/storages/\(s["id"].int)")
            await load()
            await model.refreshRoot()
        }
    }
}

struct IdentifiedStorage: Identifiable {
    let json: JSON
    var id: Int64 { json["id"].int64 }
}

/// 选择驱动（添加存储第一步），按分组列出。
struct DriverPicker: View {
    var onDone: () -> Void
    @StateObject private var catalog = DriverCatalog.shared
    @Environment(\.dismiss) private var dismiss

    private let groups: [(String, String)] = [
        ("netdisk", L("网盘", "Cloud Drives")),
        ("object", L("对象存储", "Object Storage")),
        ("protocol", L("文件协议", "File Protocols")),
    ]

    var body: some View {
        List {
            ForEach(groups, id: \.0) { g, title in
                let ds = catalog.addable.filter { $0["group"].str == g }
                if !ds.isEmpty {
                    SwiftUI.Section(title) {
                        ForEach(ds, id: \.self["id"].str) { d in
                            NavigationLink {
                                StorageEditor(driver: d, storage: nil, onDone: onDone)
                            } label: {
                                Label(bi(d, "name", "name_en"), systemImage: DriverSymbol.of(d["id"].str))
                            }
                        }
                    }
                }
            }
            let other = catalog.addable.filter { d in !groups.contains { $0.0 == d["group"].str } }
            if !other.isEmpty {
                SwiftUI.Section(L("其他", "Other")) {
                    ForEach(other, id: \.self["id"].str) { d in
                        NavigationLink {
                            StorageEditor(driver: d, storage: nil, onDone: onDone)
                        } label: {
                            Label(bi(d, "name", "name_en"), systemImage: DriverSymbol.of(d["id"].str))
                        }
                    }
                }
            }
        }
        .overlay { if catalog.drivers.isEmpty { ProgressView() } }
        .navigationTitle(L("添加存储", "Add Storage"))
        .navigationBarTitleDisplayMode(.inline)
        .toolbar { ToolbarItem(placement: .cancellationAction) { Button(L("取消", "Cancel")) { dismiss() } } }
        .task { await catalog.load() }
    }
}


/// 存储表单（docs/desktop.md §6.1.1、docs/drivers.md §3.3）：字段按 /drivers 的声明通用渲染（不为某个驱动写死字段，spec §6），
/// 密钥字段只写不读。登录方式下拉右边同一行是登录按钮（文字随方式变化），按钮右边是登录状态；
/// from_auth 字段（Cookie、令牌、账号名等）一律不画输入框，由登录流程写入，粘贴类方式在登录步骤里粘贴。
struct StorageEditor: View {
    let driver: JSON
    let storage: JSON?
    var onDone: () -> Void

    @EnvironmentObject var model: AppModel
    @State private var name = ""
    @State private var values: [String: JSON] = [:]
    @State private var readOnly = false
    @State private var hiddenAI = false
    @State private var disabled = false
    @State private var showAdvanced = false
    /// 添加存储时完成的登录会话（保存时随 auth_session 提交）。
    @State private var authSession = ""
    /// 本次在表单里完成登录后的账号（AuthStep.account，可能为空串）；没登录过为 nil。
    @State private var sessionAccount: String?
    /// 本次登录完成时的登录方式（换了方式就不再算已登录）。
    @State private var sessionMode = ""
    @State private var loggingIn = false
    @State private var preparing = false
    @State private var saving = false
    @State private var errors: [String: DriverForm.FieldError] = [:]
    @State private var message: String?
    @State private var loaded = false
    /// 编辑时已保存的存储（改了登录方式并先保存后会更新）。
    @State private var current: JSON?

    /// iOS 有 WKWebView，内嵌官方登录页的方式（AuthInfo.webview_modes）照常显示。
    static let supportsWebView = true

    private var fields: [JSON] { driver["fields"].array }
    private var editing: Bool { storage != nil }
    private var hasAuth: Bool { !driver["auth"]["modes"].array.isEmpty }
    private var needsAuth: Bool { DriverForm.needsInteractiveAuth(driver, values) }
    private var mode: String { StorageLogin.currentMode(driver, values) }

    var body: some View {
        Form {
            SwiftUI.Section {
                HStack {
                    Image(systemName: DriverSymbol.of(driver["id"].str)).foregroundStyle(Color.accentColor)
                    Text(bi(driver, "name", "name_en")).font(.headline)
                }
                LabeledContent {
                    TextField(L("例如：工作网盘", "e.g. Work Drive"), text: $name)
                        .multilineTextAlignment(.trailing)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                } label: {
                    HStack(spacing: 4) {
                        Text(L("名称", "Name"))
                        InfoButton(L("出现在路径里：/名称/…。可用字母、数字、汉字、_ . -。", "Used in paths: /name/…. Letters, digits, Chinese characters, _ . - are allowed."))
                    }
                }
            }
            if hasAuth { loginSection }
            let basic = StorageLogin.formFields(driver, values).filter { !$0["advanced"].bool }
            let advanced = StorageLogin.formFields(driver, values).filter { $0["advanced"].bool }
            if !basic.isEmpty || !advanced.isEmpty {
                SwiftUI.Section {
                    ForEach(basic, id: \.self["key"].str) { f in field(f) }
                    if !advanced.isEmpty {
                        DisclosureGroup(L("高级", "Advanced"), isExpanded: $showAdvanced) {
                            ForEach(advanced, id: \.self["key"].str) { f in field(f) }
                        }
                    }
                }
            }
            SwiftUI.Section {
                Toggle(isOn: $readOnly) { labeled(L("只读", "Read-only"), L("禁止写入、删除，包括 AI。", "No writes or deletes, including by AI.")) }
                Toggle(isOn: $hiddenAI) { labeled(L("对 AI 隐藏", "Hide from AI"), L("MCP 完全看不到这个存储，优先于令牌授权。", "Invisible to MCP, regardless of token scope.")) }
                if editing {
                    Toggle(isOn: $disabled) { labeled(L("停用", "Disabled"), L("停用后不再访问这个存储，也不出现在文件列表里；配置保留，随时可以启用。", "A disabled storage is not accessed and is hidden from Files. Its settings are kept so you can enable it again.")) }
                }
            }
            if let message {
                SwiftUI.Section { Text(message).foregroundStyle(.red).font(.footnote) }
            }
        }
        .navigationTitle(editing ? storage!["name"].str : L("添加存储", "Add Storage"))
        .navigationBarTitleDisplayMode(.inline)
        .toolbar {
            if editing {
                ToolbarItem(placement: .cancellationAction) { Button(L("取消", "Cancel")) { onDone() } }
            }
            ToolbarItem(placement: .confirmationAction) {
                if saving { ProgressView() } else { Button(L("保存", "Save")) { save() } }
            }
        }
        .sheet(isPresented: $loggingIn) {
            NavigationStack {
                LoginFlowView(storageID: current?["id"].int64, driverID: editing ? nil : driver["id"].str,
                              config: editing ? pendingLoginConfig : DriverForm.authPrefill(fields, values)) { session, account in
                    loggingIn = false
                    sessionAccount = account
                    sessionMode = mode
                    if !editing { authSession = session } else { model.show(L("已登录", "Signed in")) }
                }
            }
        }
        .onAppear {
            guard !loaded else { return }
            loaded = true
            current = storage
            name = storage?["name"].str ?? ""
            values = DriverForm.initialValues(fields, config: storage?["config"] ?? .null)
            readOnly = storage?["read_only"].bool ?? false
            hiddenAI = storage?["hidden_from_ai"].bool ?? false
            disabled = storage?["disabled"].bool ?? false
        }
    }

    // MARK: 登录区

    /// 登录方式下拉 + 登录按钮 + 状态（同一行；手机放不下时状态换到下一行）。
    @ViewBuilder private var loginSection: some View {
        let mf = StorageLogin.modeField(driver)
        SwiftUI.Section {
            VStack(alignment: .leading, spacing: 8) {
                if let mf {
                    fieldLabel(bi(mf), bi(mf, "help", "help_en"), required: false)
                } else {
                    Text(L("登录", "Sign In")).font(.subheadline).foregroundStyle(.secondary)
                }
                ViewThatFits(in: .horizontal) {
                    HStack(spacing: 10) {
                        modePicker(mf)
                        loginButton
                        statusView.lineLimit(1)
                        Spacer(minLength: 0)
                    }
                    VStack(alignment: .leading, spacing: 8) {
                        HStack(spacing: 10) {
                            modePicker(mf)
                            loginButton
                            Spacer(minLength: 0)
                        }
                        statusView.lineLimit(2)
                    }
                }
            }
            .padding(.vertical, 2)
        } footer: {
            if !editing && sessionAccount != nil && needsAuth {
                Text(L("保存后生效", "Save to apply."))
            }
        }
    }

    @ViewBuilder private func modePicker(_ mf: JSON?) -> some View {
        if let mf {
            let key = mf["key"].str
            Picker(bi(mf), selection: Binding(get: { values[key]?.str ?? "" }, set: { v in
                // 换了登录方式：之前完成的登录作废（添加时的登录会话按原方式取得）
                if v != (values[key]?.str ?? "") { authSession = ""; sessionAccount = nil }
                values[key] = .string(v)
                message = nil
            })) {
                ForEach(StorageLogin.modeOptions(driver, webview: Self.supportsWebView), id: \.self["value"].str) { o in
                    Text(bi(o)).tag(o["value"].str)
                }
            }
            .labelsHidden()
            .pickerStyle(.menu)
            .fixedSize()
        }
    }

    @ViewBuilder private var loginButton: some View {
        if needsAuth {
            Button { beginLogin() } label: {
                if preparing {
                    ProgressView().controlSize(.small)
                } else {
                    Label(loginTitle, systemImage: loginSymbol).lineLimit(1)
                }
            }
            .buttonStyle(.borderedProminent)
            .controlSize(.small)
            .fixedSize()
            .disabled(preparing || saving)
        }
    }

    private var loginTitle: String {
        switch StorageLogin.action(driver, mode: mode) {
        case .qrcode: return L("扫码登录", "Scan QR Code")
        case .webview: return L("打开官方登录页", "Open Sign-in Page")
        case .pasteCookie: return L("粘贴 Cookie", "Paste Cookie")
        case .pasteToken: return L("粘贴令牌", "Paste Token")
        case .deviceCode: return L("设备码授权", "Device Code")
        case .authorize: return L("授权", "Authorize")
        case .none: return L("登录", "Sign In")
        }
    }

    /// 登录按钮图标（按 AuthInfo.mode_actions，缺省时按方式名推断）。
    private var loginSymbol: String {
        switch StorageLogin.action(driver, mode: mode) {
        case .qrcode: return "qrcode.viewfinder"
        case .webview: return "globe"
        case .pasteCookie: return "doc.on.clipboard"
        case .pasteToken: return "key"
        case .deviceCode: return "laptopcomputer.and.iphone"
        case .authorize, .none: return "person.badge.key"
        }
    }

    private var loginState: StorageLogin.State {
        // 在表单里登录后又换了登录方式：按新方式重新判断
        let acct = (sessionAccount != nil && sessionMode == mode) ? sessionAccount : nil
        return StorageLogin.state(driver, storage: current, values: values, sessionAccount: acct)
    }

    @ViewBuilder private var statusView: some View {
        if needsAuth {
            switch loginState {
            case .signedOut:
                Text(L("未登录", "Not signed in")).font(.subheadline).foregroundStyle(.secondary)
            case .signedIn(let account):
                Label {
                    Text(account.isEmpty ? L("已登录", "Signed in") : L("已登录：\(account)", "Signed in: \(account)"))
                        .truncationMode(.middle)
                } icon: {
                    Image(systemName: "checkmark.circle.fill").foregroundStyle(.green)
                }
                .font(.subheadline)
            case .needsLogin:
                Label(L("需要重新登录", "Sign-in required"), systemImage: "exclamationmark.circle.fill")
                    .font(.subheadline).foregroundStyle(.orange)
            }
        }
    }

    /// 开始登录。编辑已有存储且表单里换了登录方式时，把新方式随 login/start 一起提交（{"config": …}），不必先保存。
    private func beginLogin() {
        message = nil
        loggingIn = true
    }

    /// 编辑已有存储时登录要带上的未保存改动（换了登录方式时为 {mode_field: 新值}）。
    private var pendingLoginConfig: JSON? {
        guard editing, let s = current else { return nil }
        return StorageLogin.pendingModeChange(driver, storage: s, values: values)
    }

    // MARK: 字段

    private func labeled(_ title: String, _ info: String) -> some View {
        HStack(spacing: 4) {
            Text(title)
            InfoButton(info)
        }
    }

    private func binding(_ key: String) -> Binding<String> {
        Binding(get: { values[key]?.str ?? "" }, set: { values[key] = .string($0); errors[key] = nil })
    }

    @ViewBuilder private func field(_ f: JSON) -> some View {
        let key = f["key"].str
        let title = bi(f)
        let help = bi(f, "help", "help_en")
        let secretSet = editing && DriverForm.isSecretSet(current?["config"][key] ?? .null)
        let placeholder = secretSet ? L("已设置，留空保持不变", "Set. Leave blank to keep") : (f["placeholder"].string ?? "")
        VStack(alignment: .leading, spacing: 4) {
            switch f["type"].str {
            case "bool":
                // 「i」放在开关外面：放进开关的标签里时点击会被开关吃掉
                HStack {
                    fieldLabel(title, help, required: false)
                    Spacer()
                    Toggle(title, isOn: Binding(get: { values[key]?.bool ?? false }, set: { values[key] = .bool($0) })).labelsHidden()
                }
            case "select":
                HStack {
                    fieldLabel(title, help, required: f["required"].bool)
                    Spacer()
                    Picker(title, selection: Binding(get: { values[key]?.str ?? "" }, set: { values[key] = .string($0) })) {
                        ForEach(f["options"].array, id: \.self["value"].str) { o in Text(bi(o)).tag(o["value"].str) }
                    }
                    .labelsHidden()
                    .pickerStyle(.menu)
                }
            case "textarea":
                fieldLabel(title, help, required: f["required"].bool)
                TextEditor(text: binding(key))
                    .font(.system(.footnote, design: .monospaced))
                    .frame(minHeight: 90)
                    .textInputAutocapitalization(.never)
                    .autocorrectionDisabled()
            default:
                fieldLabel(title, help, required: f["required"].bool)
                if f["secret"].bool || f["type"].str == "password" {
                    SecureField(placeholder, text: binding(key))
                } else {
                    TextField(placeholder, text: binding(key))
                        .keyboardType(f["type"].str == "number" ? .numbersAndPunctuation : .default)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                }
            }
            if let e = errors[key] {
                Text(fieldErrorText(e)).font(.caption).foregroundStyle(.red)
            }
        }
    }

    /// 字段标题；有说明才显示「i」（docs/drivers.md §3.3：弹出内容不能为空）。
    private func fieldLabel(_ title: String, _ help: String, required: Bool) -> some View {
        HStack(spacing: 4) {
            Text(title + (required ? " *" : "")).font(.subheadline).foregroundStyle(.secondary)
            if !help.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty { InfoButton(help) }
        }
    }

    private func fieldErrorText(_ e: DriverForm.FieldError) -> String {
        switch e {
        case .required: return L("必填", "Required")
        case .number: return L("请输入数字", "Enter a number")
        case .reenter: return L("改了服务器地址，请重新输入", "The endpoint changed. Enter it again")
        }
    }

    private func save() {
        message = nil
        let n = name.trimmingCharacters(in: .whitespaces)
        guard DriverForm.validStorageName(n) else {
            message = L("名称只能用字母、数字、汉字、_ . -，最多 64 个字符", "Use letters, digits, Chinese characters, _ . - (up to 64)")
            return
        }
        let original = current?["config"] ?? .null
        let (config, errs) = DriverForm.build(fields, values, edit: editing, original: original,
                                              authorized: !authSession.isEmpty || editing)
        errors = errs
        if !errs.isEmpty {
            message = L("请检查标红的字段", "Check the highlighted fields")
            showAdvanced = true
            return
        }
        if !editing && needsAuth && authSession.isEmpty {
            message = L("请先登录", "Sign in first")
            return
        }
        var b: JSON = ["name": JSON(n), "config": config, "read_only": JSON(readOnly), "hidden_from_ai": JSON(hiddenAI), "disabled": JSON(disabled)]
        saving = true
        Task {
            defer { saving = false }
            do {
                if let s = current {
                    _ = try await model.client.patch("/storages/\(s["id"].int)", b)
                } else {
                    b["driver"] = JSON(driver["id"].str)
                    if !authSession.isEmpty { b["auth_session"] = JSON(authSession) }
                    _ = try await model.client.post("/storages", b, timeout: 60)
                }
                await model.refreshRoot()
                model.show(L("已保存", "Saved"))
                onDone()
            } catch {
                message = errorText(error)
            }
        }
    }
}
