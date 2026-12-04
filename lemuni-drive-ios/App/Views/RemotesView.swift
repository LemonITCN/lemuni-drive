import LemuniDriveKit
import SwiftUI

/// 远程服务器（spec §11，对照 Web RemotesView）：添加（地址、账号、密码、两步验证码；明文 http 二次确认）、重新登录、删除。
/// 添加后服务器上该账号可见的存储出现在「文件」根目录的 /<服务器名>/ 下。
struct RemotesView: View {
    @EnvironmentObject var model: AppModel
    @State private var remotes: [JSON] = []
    @State private var state = LoadState()
    @State private var adding = false
    @State private var relogin: JSON?
    @State private var deleting: JSON?

    var body: some View {
        List {
            ForEach(remotes, id: \.self["id"].int) { r in
                HStack(spacing: 12) {
                    Image(systemName: "server.rack").font(.title3).foregroundStyle(Color.accentColor).frame(width: 30)
                    VStack(alignment: .leading, spacing: 2) {
                        Text(r["name"].str)
                        Text("\(r["username"].str) @ \(r["url"].str)").font(.caption).foregroundStyle(.secondary).lineLimit(1)
                        if let e = r["error"].string, !e.isEmpty { Text(e).font(.caption2).foregroundStyle(.red).lineLimit(2) }
                    }
                    Spacer(minLength: 0)
                    StorageStatusBadge(status: r["status"].str)
                }
                .contextMenu {
                    Button { relogin = r } label: { Label(L("重新登录", "Sign In Again"), systemImage: "person.badge.key") }
                    Button { Clipboard.copy(r["url"].str) } label: { Label(L("拷贝地址", "Copy URL"), systemImage: "link") }
                    Divider()
                    Button(role: .destructive) { deleting = r } label: { Label(L("删除", "Delete"), systemImage: "trash") }
                }
                .swipeActions {
                    Button(role: .destructive) { deleting = r } label: { Label(L("删除", "Delete"), systemImage: "trash") }
                    Button { relogin = r } label: { Label(L("登录", "Sign In"), systemImage: "person.badge.key") }.tint(.blue)
                }
            }
        }
        .overlay {
            if let e = state.error, remotes.isEmpty {
                EmptyStateView(symbol: "exclamationmark.triangle", title: L("无法读取", "Couldn't load"), detail: e)
            } else if !state.loading && remotes.isEmpty {
                EmptyStateView(symbol: "server.rack", title: L("还没有远程服务器", "No servers yet"),
                               detail: L("添加一台 LemuniDrive 服务器，经它使用上面的全部存储。", "Add a LemuniDrive server to use all of its storage through it."),
                               action: (L("添加服务器", "Add Server"), { adding = true }))
            }
        }
        .navigationTitle(L("远程服务器", "Servers"))
        .toolbar {
            ToolbarItem(placement: .primaryAction) {
                Button { adding = true } label: { Label(L("添加服务器", "Add Server"), systemImage: "plus") }
            }
        }
        .refreshable { await load() }
        .task { await load() }
        .sheet(isPresented: $adding) { NavigationStack { RemoteEditor(remote: nil) { adding = false; Task { await load(); await model.refreshRoot() } } } }
        .sheet(item: Binding(get: { relogin.map { IdentifiedStorage(json: $0) } }, set: { relogin = $0?.json })) { r in
            NavigationStack { RemoteEditor(remote: r.json) { relogin = nil; Task { await load(); await model.refreshRoot() } } }
        }
        .confirmationDialog(L("删除服务器「\(deleting?["name"].str ?? "")」？", "Delete server “\(deleting?["name"].str ?? "")”?"),
                            isPresented: Binding(get: { deleting != nil }, set: { if !$0 { deleting = nil } }), titleVisibility: .visible) {
            Button(L("删除", "Delete"), role: .destructive) { delete() }
        } message: {
            Text(L("只删除本机上的连接与设备令牌，服务器上的数据不受影响。", "Only the connection and device token on this device are removed. Nothing on the server changes."))
        }
    }

    private func load() async {
        state.loading = true
        defer { state.loading = false }
        do {
            remotes = try await model.client.get("/remotes").items
            state.error = nil
        } catch { state.error = errorText(error) }
    }

    private func delete() {
        guard let r = deleting else { return }
        deleting = nil
        model.run {
            _ = try await model.client.delete("/remotes/\(r["id"].int)")
            await load()
            await model.refreshRoot()
        }
    }
}

struct RemoteEditor: View {
    let remote: JSON?
    var onDone: () -> Void
    @EnvironmentObject var model: AppModel
    @Environment(\.dismiss) private var dismiss
    @State private var name = ""
    @State private var url = ""
    @State private var username = ""
    @State private var password = ""
    @State private var code = ""
    @State private var working = false
    @State private var message: String?
    @State private var confirmPlain = false
    @State private var scanning = false

    var body: some View {
        Form {
            if let r = remote {
                SwiftUI.Section {
                    ValueRow(title: L("地址", "URL"), value: r["url"].str)
                    ValueRow(title: L("用户名", "Username"), value: r["username"].str)
                }
            } else {
                SwiftUI.Section {
                    LabeledContent(L("名称", "Name")) {
                        TextField(L("例如：家里的 NAS", "e.g. Home NAS"), text: $name).multilineTextAlignment(.trailing)
                    }
                    HStack {
                        TextField("https://", text: $url)
                            .keyboardType(.URL).textInputAutocapitalization(.never).autocorrectionDisabled()
                        Button { scanning = true } label: { Image(systemName: "qrcode.viewfinder") }
                            .buttonStyle(.borderless)
                            .accessibilityLabel(L("扫描二维码", "Scan QR Code"))
                    }
                    TextField(L("用户名", "Username"), text: $username).textInputAutocapitalization(.never).autocorrectionDisabled()
                } footer: {
                    Text(L("名称出现在「文件」根目录里，不能和存储重名。", "The name appears at the top level of Files and must differ from storage names."))
                }
            }
            SwiftUI.Section {
                SecureField(L("密码", "Password"), text: $password)
                TextField(L("两步验证码", "Two-factor code"), text: $code).keyboardType(.numberPad).textContentType(.oneTimeCode)
            } footer: {
                Text(L("服务器的账号必须绑定两步验证。登录成功后保存的是设备令牌，不保存密码。", "Server accounts require two-factor authentication. A device token is stored, not your password."))
            }
            if let message { SwiftUI.Section { Text(message).foregroundStyle(.red).font(.footnote) } }
        }
        .navigationTitle(remote == nil ? L("添加服务器", "Add Server") : L("重新登录", "Sign In Again"))
        .navigationBarTitleDisplayMode(.inline)
        .toolbar {
            ToolbarItem(placement: .cancellationAction) { Button(L("取消", "Cancel")) { dismiss() } }
            ToolbarItem(placement: .confirmationAction) {
                if working { ProgressView() } else { Button(remote == nil ? L("添加", "Add") : L("登录", "Sign In")) { save(plainConfirmed: false) } }
            }
        }
        .confirmationDialog(L("使用明文 http 连接？", "Use an unencrypted http connection?"), isPresented: $confirmPlain, titleVisibility: .visible) {
            Button(L("仍然连接", "Connect Anyway"), role: .destructive) { save(plainConfirmed: true) }
        } message: {
            Text(L("密码与数据会以明文在局域网里传输。只在可信的家庭或办公网络里这样做。", "Your password and data will travel unencrypted on the local network. Only do this on a trusted network."))
        }
        .sheet(isPresented: $scanning) {
            NavigationStack {
                QRScannerView { s in
                    url = s.trimmingCharacters(in: .whitespacesAndNewlines)
                    scanning = false
                }
                .ignoresSafeArea()
                .navigationTitle(L("扫描服务器地址", "Scan Server URL"))
                .navigationBarTitleDisplayMode(.inline)
                .toolbar { ToolbarItem(placement: .cancellationAction) { Button(L("取消", "Cancel")) { scanning = false } } }
            }
        }
    }

    private func save(plainConfirmed: Bool) {
        message = nil
        if remote == nil {
            switch RemoteURL.check(url) {
            case .invalid:
                message = L("请填写 https:// 地址（明文 http 只允许局域网地址）", "Enter an https:// URL (plain http is only allowed for local network addresses)")
                return
            case .needsConfirm where !plainConfirmed:
                confirmPlain = true
                return
            default:
                break
            }
        }
        working = true
        Task {
            defer { working = false }
            do {
                if let r = remote {
                    _ = try await model.client.post("/remotes/\(r["id"].int)/login", ["password": JSON(password), "code": JSON(code)], timeout: 60)
                } else {
                    var b: JSON = ["name": JSON(name.trimmingCharacters(in: .whitespaces)), "url": JSON(url.trimmingCharacters(in: .whitespaces)),
                                   "username": JSON(username), "password": JSON(password), "code": JSON(code)]
                    if plainConfirmed { b["confirm_plain_http"] = true }
                    _ = try await model.client.post("/remotes", b, timeout: 60)
                }
                password = ""
                model.show(L("已登录", "Signed in"))
                onDone()
            } catch {
                message = errorText(error)
            }
        }
    }
}
