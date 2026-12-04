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
                LoginFlowView(storageID: s.json["id"].int64, driverID: nil, config: nil) { _ in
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

/// 存储表单：字段按 /drivers 的声明通用渲染（不为某个驱动写死字段，spec §6），密钥字段只写不读。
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
    @State private var authSession = ""
    @State private var loggingIn = false
    @State private var saving = false
    @State private var errors: [String: DriverForm.FieldError] = [:]
    @State private var message: String?
    @State private var loaded = false

    private var fields: [JSON] { driver["fields"].array }
    private var editing: Bool { storage != nil }
    private var needsAuth: Bool { DriverForm.needsInteractiveAuth(driver, values) }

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
            SwiftUI.Section {
                ForEach(visible(advanced: false), id: \.self["key"].str) { f in field(f) }
                if visible(advanced: true).count > 0 {
                    DisclosureGroup(L("高级", "Advanced"), isExpanded: $showAdvanced) {
                        ForEach(visible(advanced: true), id: \.self["key"].str) { f in field(f) }
                    }
                }
            }
            if needsAuth {
                SwiftUI.Section {
                    Button {
                        loggingIn = true
                    } label: {
                        HStack {
                            Label(editing ? L("重新登录", "Sign In Again") : L("登录", "Sign In"), systemImage: "person.badge.key")
                            Spacer()
                            if !authSession.isEmpty { Image(systemName: "checkmark.circle.fill").foregroundStyle(.green) }
                        }
                    }
                } footer: {
                    if !authSession.isEmpty { Text(L("已登录，保存后生效", "Signed in. Save to apply.")) }
                }
            }
            SwiftUI.Section {
                Toggle(isOn: $readOnly) { labeled(L("只读", "Read-only"), L("禁止写入、删除，包括 AI。", "No writes or deletes, including by AI.")) }
                Toggle(isOn: $hiddenAI) { labeled(L("对 AI 隐藏", "Hide from AI"), L("MCP 完全看不到这个存储，优先于令牌授权。", "Invisible to MCP, regardless of token scope.")) }
                if editing { Toggle(L("停用", "Disabled"), isOn: $disabled) }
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
                LoginFlowView(storageID: storage?["id"].int64, driverID: editing ? nil : driver["id"].str,
                              config: editing ? nil : DriverForm.authPrefill(fields, values)) { session in
                    loggingIn = false
                    if !editing { authSession = session } else { model.show(L("已重新登录", "Signed in")) }
                }
            }
        }
        .onAppear {
            guard !loaded else { return }
            loaded = true
            name = storage?["name"].str ?? ""
            values = DriverForm.initialValues(fields, config: storage?["config"] ?? .null)
            readOnly = storage?["read_only"].bool ?? false
            hiddenAI = storage?["hidden_from_ai"].bool ?? false
            disabled = storage?["disabled"].bool ?? false
        }
    }

    private func labeled(_ title: String, _ info: String) -> some View {
        HStack(spacing: 4) {
            Text(title)
            InfoButton(info)
        }
    }

    /// 可见字段；内嵌登录页这类登录方式在手机客户端上可用（docs/drivers.md §3.1），不做过滤。
    private func visible(advanced: Bool) -> [JSON] {
        // 登录得到的字段（Cookie、令牌等）在需要交互登录时由登录流程填写，不显示；不需要时（例如直接粘贴）照常显示
        DriverForm.visibleFields(fields, values).filter { $0["advanced"].bool == advanced && (!$0["from_auth"].bool || !needsAuth) }
    }

    private func binding(_ key: String) -> Binding<String> {
        Binding(get: { values[key]?.str ?? "" }, set: { values[key] = .string($0); errors[key] = nil })
    }

    @ViewBuilder private func field(_ f: JSON) -> some View {
        let key = f["key"].str
        let title = bi(f)
        let help = bi(f, "help", "help_en")
        let secretSet = editing && DriverForm.isSecretSet(storage?["config"][key] ?? .null)
        let placeholder = secretSet ? L("已设置，留空保持不变", "Set. Leave blank to keep") : (f["placeholder"].string ?? "")
        VStack(alignment: .leading, spacing: 4) {
            switch f["type"].str {
            case "bool":
                Toggle(isOn: Binding(get: { values[key]?.bool ?? false }, set: { values[key] = .bool($0) })) {
                    fieldLabel(title, help, required: false)
                }
            case "select":
                Picker(selection: Binding(get: { values[key]?.str ?? "" }, set: { values[key] = .string($0) })) {
                    ForEach(f["options"].array, id: \.self["value"].str) { o in Text(bi(o)).tag(o["value"].str) }
                } label: {
                    fieldLabel(title, help, required: f["required"].bool)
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

    private func fieldLabel(_ title: String, _ help: String, required: Bool) -> some View {
        HStack(spacing: 4) {
            Text(title + (required ? " *" : "")).font(.subheadline).foregroundStyle(.secondary)
            if !help.isEmpty { InfoButton(help) }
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
        let (config, errs) = DriverForm.build(fields, values, edit: editing, original: storage?["config"] ?? .null,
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
                if let s = storage {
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
