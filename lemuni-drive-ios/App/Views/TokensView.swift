import LemuniDriveKit
import SwiftUI

/// MCP 令牌（spec §13.3）：列表、新建（授权范围、有效期）、令牌只显示一次 + AI 客户端接入片段、改范围、吊销。
/// 手机上 AI 只能经「Web 端」的 /mcp 远程接入（没有 stdio），所以接入片段用 Web 端的地址。
struct TokensView: View {
    @EnvironmentObject var model: AppModel
    @State private var tokens: [JSON] = []
    @State private var state = LoadState()
    @State private var editing: TokenTarget?
    @State private var revoking: JSON?
    @State private var created: CreatedToken?

    struct TokenTarget: Identifiable {
        let id = UUID()
        let token: JSON?
    }

    struct CreatedToken: Identifiable {
        let id = UUID()
        let token: String
    }

    var body: some View {
        List {
            if !model.server["running"].bool {
                SwiftUI.Section {
                    Label(L("AI 客户端要经「Web 端」的 /mcp 接入，目前 Web 端没有运行。", "AI clients connect through /mcp on Web Access, which is not running."),
                          systemImage: "exclamationmark.circle")
                        .font(.footnote).foregroundStyle(.secondary)
                }
            }
            ForEach(tokens, id: \.self["id"].int) { t in
                VStack(alignment: .leading, spacing: 3) {
                    HStack {
                        Text(t["name"].str)
                        Spacer()
                        Text(t["prefix"].string.map { $0 + "…" } ?? "").font(.system(.caption, design: .monospaced)).foregroundStyle(.tertiary)
                    }
                    Text(Self.scopeText(t["scope"])).font(.caption).foregroundStyle(.secondary).lineLimit(2)
                    HStack(spacing: 8) {
                        if let e = t["expires_at"].date {
                            Text(L("到期 \(Fmt.date(e))", "Expires \(Fmt.date(e))"))
                        } else {
                            Text(L("永不过期", "Never expires"))
                        }
                        if let u = t["last_used_at"].date { Text(L("最后使用 \(Fmt.relative(u))", "Used \(Fmt.relative(u))")) }
                    }
                    .font(.caption2).foregroundStyle(.tertiary)
                }
                .contextMenu {
                    Button { editing = TokenTarget(token: t) } label: { Label(L("修改授权范围", "Edit Scope"), systemImage: "slider.horizontal.3") }
                    Divider()
                    Button(role: .destructive) { revoking = t } label: { Label(L("吊销", "Revoke"), systemImage: "xmark.circle") }
                }
                .swipeActions {
                    Button(role: .destructive) { revoking = t } label: { Label(L("吊销", "Revoke"), systemImage: "xmark.circle") }
                    Button { editing = TokenTarget(token: t) } label: { Label(L("修改", "Edit"), systemImage: "slider.horizontal.3") }.tint(.blue)
                }
            }
        }
        .overlay {
            if let e = state.error, tokens.isEmpty {
                EmptyStateView(symbol: "exclamationmark.triangle", title: L("无法读取", "Couldn't load"), detail: e)
            } else if !state.loading && tokens.isEmpty {
                EmptyStateView(symbol: "key", title: L("还没有令牌", "No tokens yet"),
                               detail: L("给 Claude Code、Cursor 等 AI 客户端创建令牌，按存储授权。", "Create tokens for AI clients such as Claude Code or Cursor, scoped per storage."),
                               action: (L("新建令牌", "New Token"), { editing = TokenTarget(token: nil) }))
            }
        }
        .navigationTitle(L("MCP 令牌", "MCP Tokens"))
        .toolbar {
            ToolbarItem(placement: .primaryAction) {
                Button { editing = TokenTarget(token: nil) } label: { Label(L("新建令牌", "New Token"), systemImage: "plus") }
            }
        }
        .refreshable { await load() }
        .task { await load() }
        .sheet(item: $editing) { t in
            NavigationStack {
                TokenEditor(token: t.token) { secret in
                    editing = nil
                    Task { await load() }
                    if let secret { DispatchQueue.main.asyncAfter(deadline: .now() + 0.4) { created = CreatedToken(token: secret) } }
                }
            }
        }
        .sheet(item: $created) { c in NavigationStack { TokenCreatedView(token: c.token) } }
        .confirmationDialog(L("吊销令牌「\(revoking?["name"].str ?? "")」？", "Revoke token “\(revoking?["name"].str ?? "")”?"),
                            isPresented: Binding(get: { revoking != nil }, set: { if !$0 { revoking = nil } }), titleVisibility: .visible) {
            Button(L("吊销", "Revoke"), role: .destructive) { revoke() }
        } message: {
            Text(L("使用这个令牌的 AI 客户端会立即失去访问权限。", "AI clients using this token lose access immediately."))
        }
    }

    static func scopeText(_ s: JSON) -> String {
        var parts = s["storages"].array.map { "\($0["path"].str) \(Perm.of($0["perm"]).title)" }
        if s["manage"].bool { parts.append(L("可管理存储", "Can manage storage")) }
        if s["purge"].bool { parts.append(L("可永久删除", "Can delete permanently")) }
        return parts.isEmpty ? L("无访问权限", "No access") : parts.joined(separator: "，")
    }

    private func load() async {
        state.loading = true
        defer { state.loading = false }
        do {
            tokens = try await model.client.get("/me/tokens").items
            state.error = nil
        } catch { state.error = errorText(error) }
    }

    private func revoke() {
        guard let t = revoking else { return }
        revoking = nil
        model.run {
            _ = try await model.client.delete("/me/tokens/\(t["id"].int)")
            await load()
        }
    }
}

struct GrantRow: Identifiable, Equatable {
    let id = UUID()
    var path: String
    var perm: Perm
}

struct TokenEditor: View {
    let token: JSON?
    /// 新建成功时带回令牌明文（只显示一次）。
    var onDone: (String?) -> Void
    @EnvironmentObject var model: AppModel
    @Environment(\.dismiss) private var dismiss
    @State private var name = "Claude Code"
    @State private var note = ""
    @State private var expiry = 90
    @State private var manage = false
    @State private var purge = false
    @State private var grants: [GrantRow] = [GrantRow(path: "/", perm: .write)]
    @State private var working = false
    @State private var message: String?
    @State private var loaded = false

    var body: some View {
        Form {
            SwiftUI.Section {
                LabeledContent(L("名称", "Name")) { TextField("", text: $name).multilineTextAlignment(.trailing) }
                LabeledContent(L("备注", "Note")) { TextField(L("可选", "Optional"), text: $note).multilineTextAlignment(.trailing) }
                if token == nil {
                    Picker(L("有效期", "Expires"), selection: $expiry) {
                        Text(L("30 天", "30 days")).tag(30)
                        Text(L("90 天", "90 days")).tag(90)
                        Text(L("1 年", "1 year")).tag(365)
                        Text(L("永不过期", "Never")).tag(0)
                    }
                }
            }
            SwiftUI.Section {
                ForEach($grants) { $g in
                    VStack(alignment: .leading, spacing: 6) {
                        TextField("/", text: $g.path).font(.system(.body, design: .monospaced))
                            .textInputAutocapitalization(.never).autocorrectionDisabled()
                        Picker(L("权限", "Permission"), selection: $g.perm) {
                            ForEach(Perm.allCases) { Text($0.title).tag($0) }
                        }
                    }
                }
                .onDelete { grants.remove(atOffsets: $0) }
                Button { grants.append(GrantRow(path: "/", perm: .read)) } label: { Label(L("添加路径", "Add Path"), systemImage: "plus") }
            } header: {
                Text(L("可访问的存储", "Storage Access"))
            } footer: {
                Text(L("路径可以是 /（全部）、某个存储或其中的目录。实际权限不会超过本账号的授权；对 AI 隐藏的存储永远不可见。",
                       "A path can be / (everything), a storage or a folder in it. Access never exceeds your own; storage hidden from AI is never visible."))
            }
            SwiftUI.Section {
                Toggle(isOn: $manage) {
                    HStack(spacing: 4) { Text(L("可管理存储", "Manage storage")); InfoButton(L("允许 AI 添加、修改、删除存储与定时任务。", "Lets AI add, change and remove storage and jobs.")) }
                }
                Toggle(isOn: $purge) {
                    HStack(spacing: 4) { Text(L("可永久删除", "Delete permanently")); InfoButton(L("默认 AI 删除的文件都进回收站。", "By default, files AI deletes go to the trash.")) }
                }
            }
            if let message { SwiftUI.Section { Text(message).foregroundStyle(.red).font(.footnote) } }
        }
        .navigationTitle(token == nil ? L("新建令牌", "New Token") : L("修改令牌", "Edit Token"))
        .navigationBarTitleDisplayMode(.inline)
        .toolbar {
            ToolbarItem(placement: .cancellationAction) { Button(L("取消", "Cancel")) { dismiss() } }
            ToolbarItem(placement: .confirmationAction) {
                if working { ProgressView() } else { Button(token == nil ? L("创建", "Create") : L("保存", "Save")) { save() } }
            }
        }
        .onAppear {
            guard !loaded, let t = token else { return }
            loaded = true
            name = t["name"].str
            note = t["note"].str
            manage = t["scope"]["manage"].bool
            purge = t["scope"]["purge"].bool
            grants = t["scope"]["storages"].array.map { GrantRow(path: $0["path"].str, perm: Perm.of($0["perm"])) }
        }
    }

    private func save() {
        message = nil
        let storages = grants.filter { !$0.path.trimmingCharacters(in: .whitespaces).isEmpty }
            .map { JSON(["path": JSON($0.path.trimmingCharacters(in: .whitespaces)), "perm": JSON($0.perm.rawValue)] as [String: JSON]) }
        let scope: JSON = ["storages": .array(storages), "host_paths": token?["scope"]["host_paths"] ?? [], "manage": JSON(manage), "purge": JSON(purge)]
        working = true
        Task {
            defer { working = false }
            do {
                if let t = token {
                    _ = try await model.client.patch("/me/tokens/\(t["id"].int)", ["name": JSON(name), "note": JSON(note), "scope": scope])
                    onDone(nil)
                } else {
                    var b: JSON = ["name": JSON(name), "note": JSON(note), "scope": scope]
                    if expiry == 0 { b["never_expire"] = true } else {
                        b["expires_at"] = JSON(JSONDate.format(Date().addingTimeInterval(Double(expiry) * 86_400)))
                    }
                    let r = try await model.client.post("/me/tokens", b)
                    onDone(r["token"].str)
                }
            } catch {
                message = errorText(error)
            }
        }
    }
}

extension JSON {
    init(_ o: [String: JSON]) { self = .object(o) }
}

/// 令牌只显示一次 + 接入片段（远程 HTTP，经 Web 端的 /mcp）。
struct TokenCreatedView: View {
    let token: String
    @EnvironmentObject var model: AppModel
    @Environment(\.dismiss) private var dismiss
    @State private var client = 0

    private var mcpURL: String {
        let s = model.server
        if let p = s["public_url"].string, !p.isEmpty { return p.trimmingCharacters(in: CharacterSet(charactersIn: "/")) + "/mcp" }
        let listen = s["listen"].str.isEmpty ? "127.0.0.1:7800" : s["listen"].str
        return "http://\(listen)/mcp"
    }

    var body: some View {
        let snippets = MCPSnippets.make(exe: "", token: token, url: mcpURL)
        Form {
            SwiftUI.Section {
                Label(L("令牌只显示这一次，请现在复制保存。", "This token is shown only once. Copy it now."), systemImage: "exclamationmark.triangle.fill")
                    .foregroundStyle(.orange)
                CodeBlock(text: token)
            }
            SwiftUI.Section {
                Picker(L("客户端", "Client"), selection: $client) {
                    ForEach(snippets.indices, id: \.self) { Text(snippets[$0].client).tag($0) }
                }
                if snippets.indices.contains(client) {
                    let s = snippets[client]
                    Text(Lang.chinese ? s.whereZh : s.whereEn).font(.footnote).foregroundStyle(.secondary)
                    CodeBlock(text: s.text)
                }
            } header: {
                Text(L("接入配置", "Client Setup"))
            } footer: {
                Text(L("地址取自「Web 端」的公开地址；手机上的 Web 端只在 LemuniDrive 位于前台时可访问。",
                       "The URL comes from Web Access. On a phone, Web Access is reachable only while LemuniDrive is in the foreground."))
            }
        }
        .navigationTitle(L("令牌已创建", "Token Created"))
        .navigationBarTitleDisplayMode(.inline)
        .toolbar { ToolbarItem(placement: .confirmationAction) { Button(L("完成", "Done")) { dismiss() } } }
        .interactiveDismissDisabled()
    }
}
