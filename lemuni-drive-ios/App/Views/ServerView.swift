import LemuniDriveKit
import SwiftUI

/// Web 端（spec §10）：开关、状态、监听与反向代理设置、首次初始化（管理员 + 两步验证 + 恢复码）。
/// 手机上内核跟着 App 走：只有 App 在前台时 Web 端可访问，进入后台后停止监听。
struct ServerView: View {
    @EnvironmentObject var model: AppModel
    @State private var listen = ""
    @State private var publicURL = ""
    @State private var proxies = ""
    @State private var plain = false
    @State private var privateOnly = true
    @State private var loaded = false
    @State private var working = false
    @State private var setup = false

    private var s: JSON { model.server }

    var body: some View {
        Form {
            SwiftUI.Section {
                Toggle(isOn: Binding(get: { s["enabled"].bool }, set: { setEnabled($0) })) {
                    VStack(alignment: .leading, spacing: 2) {
                        Text(L("Web 端", "Web Access"))
                        Text(stateText).font(.caption).foregroundStyle(stateColor)
                    }
                }
                .disabled(working || (!s["can_toggle"].isNull && !s["can_toggle"].bool))
                if s["running"].bool, let u = url {
                    Link(destination: u) { Label(u.absoluteString, systemImage: "safari") }
                    Button { Clipboard.copy(u.absoluteString) } label: { Label(L("拷贝地址", "Copy URL"), systemImage: "doc.on.doc") }
                }
            } footer: {
                Text(L("打开后在监听地址上提供 Web 界面、/api 与 /mcp。手机上只在 LemuniDrive 位于前台时可访问。",
                       "Serves the web interface, /api and /mcp on the listen address. On a phone it's reachable only while LemuniDrive is in the foreground."))
            }
            if s["needs_setup"].bool {
                SwiftUI.Section {
                    Label(L("第一次打开前要先创建管理员账号并绑定两步验证。", "Create an administrator with two-factor authentication before first use."),
                          systemImage: "person.badge.key")
                    Button(L("开始设置", "Set Up")) { setup = true }
                }
            }
            if s["allow_plain_http"].bool {
                SwiftUI.Section {
                    Label(L("已允许明文 HTTP：密码与数据在网络上不加密。", "Plain HTTP is allowed: passwords and data are not encrypted on the network."),
                          systemImage: "exclamationmark.shield.fill")
                        .foregroundStyle(.red)
                }
            }
            SwiftUI.Section {
                field(L("监听地址", "Listen"), $listen, "127.0.0.1:7800", key: "listen",
                      info: L("默认只监听本机。监听局域网地址（如 0.0.0.0:7800）时必须配置反向代理，或允许明文 HTTP。",
                              "Loopback by default. Listening on a LAN address (e.g. 0.0.0.0:7800) requires a reverse proxy or allowing plain HTTP."))
                field(L("公开地址", "Public URL"), $publicURL, "https://drive.example.com", key: "public_url",
                      info: L("反向代理对外的 https 地址，生成链接与 MCP 接入配置时使用。", "The HTTPS address of your reverse proxy, used for links and MCP setup."))
                field(L("可信代理", "Trusted proxies"), $proxies, "10.0.0.0/8", key: "trusted_proxies",
                      info: L("只信任这些地址传来的 X-Forwarded-*，用逗号分隔。", "X-Forwarded-* headers are trusted only from these addresses, comma separated."))
                Toggle(L("允许明文 HTTP", "Allow plain HTTP"), isOn: $plain)
                if plain { Toggle(L("只允许私有网段来源", "Private networks only"), isOn: $privateOnly) }
                Button(L("保存", "Save")) { save() }.disabled(working)
            } header: {
                Text(L("监听", "Listening"))
            } footer: {
                if !s["pinned"].stringArray.isEmpty {
                    Text(L("由配置文件固定、不能在这里修改：", "Fixed by the config file: ") + s["pinned"].stringArray.sorted().joined(separator: ", "))
                }
            }
        }
        .navigationTitle(L("Web 端", "Web Access"))
        .task {
            await model.refreshServer()
            fill()
        }
        .refreshable { await model.refreshServer(); fill() }
        .sheet(isPresented: $setup) {
            NavigationStack {
                SetupWizard {
                    setup = false
                    setEnabled(true)
                }
            }
        }
    }

    private var url: URL? {
        if let p = s["public_url"].string, !p.isEmpty { return URL(string: p) }
        let l = s["listen"].str
        return l.isEmpty ? nil : URL(string: "http://\(l.replacingOccurrences(of: "0.0.0.0", with: "127.0.0.1"))")
    }

    private var stateText: String {
        if let e = s["error"].string, !e.isEmpty { return e }
        return s["running"].bool ? L("运行中", "Running") : L("已停止", "Stopped")
    }

    private var stateColor: Color {
        if let e = s["error"].string, !e.isEmpty { return .red }
        return s["running"].bool ? .green : .secondary
    }

    private func field(_ title: String, _ text: Binding<String>, _ placeholder: String, key: String, info: String) -> some View {
        VStack(alignment: .leading, spacing: 4) {
            HStack(spacing: 4) {
                Text(title).font(.subheadline).foregroundStyle(.secondary)
                InfoButton(info)
            }
            TextField(placeholder, text: text)
                .textInputAutocapitalization(.never).autocorrectionDisabled().keyboardType(.URL)
                .disabled(s["pinned"].stringArray.contains(key))
        }
    }

    private func fill() {
        listen = s["listen"].str
        publicURL = s["public_url"].str
        proxies = s["trusted_proxies"].stringArray.joined(separator: ", ")
        plain = s["allow_plain_http"].bool
        privateOnly = s["private_only"].isNull ? true : s["private_only"].bool
        loaded = true
    }

    private func setEnabled(_ on: Bool) {
        if on && s["needs_setup"].bool {
            setup = true
            return
        }
        working = true
        Task {
            defer { working = false }
            do {
                model.server = try await model.client.patch("/server", ["enabled": JSON(on)])
            } catch { model.fail(error) }
        }
    }

    private func save() {
        working = true
        Task {
            defer { working = false }
            do {
                let b: JSON = ["listen": JSON(listen.trimmingCharacters(in: .whitespaces)), "public_url": JSON(publicURL.trimmingCharacters(in: .whitespaces)),
                               "trusted_proxies": JSON(proxies.split(separator: ",").map { $0.trimmingCharacters(in: .whitespaces) }.filter { !$0.isEmpty }),
                               "allow_plain_http": JSON(plain), "private_only": JSON(privateOnly)]
                model.server = try await model.client.patch("/server", b)
                fill()
                model.show(L("已保存", "Saved"))
            } catch { model.fail(error) }
        }
    }
}

/// Web 端初始化（spec §10.3）：本机调用 POST /setup 直接拿到两步验证密钥，扫码后 /setup/confirm 得到恢复码。
struct SetupWizard: View {
    var onFinished: () -> Void
    @EnvironmentObject var model: AppModel
    @Environment(\.dismiss) private var dismiss
    @Environment(\.openURL) private var openURL
    @State private var step = 0
    @State private var username = "admin"
    @State private var password = ""
    @State private var password2 = ""
    @State private var code = ""
    @State private var userID: Int64 = 0
    @State private var secret = ""
    @State private var uri = ""
    @State private var codes: [String] = []
    @State private var working = false
    @State private var message: String?

    var body: some View {
        Form {
            switch step {
            case 0:
                SwiftUI.Section {
                    TextField(L("用户名", "Username"), text: $username).textInputAutocapitalization(.never).autocorrectionDisabled()
                    SecureField(L("密码（至少 10 位）", "Password (10+ characters)"), text: $password).textContentType(.newPassword)
                    SecureField(L("再输入一次", "Repeat password"), text: $password2).textContentType(.newPassword)
                } header: {
                    Text(L("1. 管理员账号", "1. Administrator"))
                } footer: {
                    Text(L("管理员就是你在网络上的身份。", "The administrator is your identity on the network."))
                }
            case 1:
                SwiftUI.Section {
                    if let img = QRCode.image(uri) {
                        Image(uiImage: img).interpolation(.none).resizable().scaledToFit().frame(maxWidth: 220)
                            .padding(10).background(Color.white, in: RoundedRectangle(cornerRadius: 10))
                            .frame(maxWidth: .infinity)
                    }
                    if let u = URL(string: uri) {
                        Button { openURL(u) } label: { Label(L("添加到本机的验证器 App", "Add to an Authenticator on This Device"), systemImage: "key.viewfinder") }
                    }
                    CodeBlock(text: secret)
                    TextField(L("6 位验证码", "6-digit code"), text: $code).keyboardType(.numberPad).textContentType(.oneTimeCode)
                } header: {
                    Text(L("2. 绑定两步验证", "2. Two-factor authentication"))
                } footer: {
                    Text(L("用验证器 App 扫码或输入密钥，然后填写它显示的验证码。", "Scan the code or enter the key in an authenticator app, then enter the code it shows."))
                }
            default:
                SwiftUI.Section {
                    CodeBlock(text: codes.joined(separator: "\n"))
                } header: {
                    Text(L("3. 恢复码", "3. Recovery codes"))
                } footer: {
                    Text(L("每个恢复码只能用一次，手机丢失时用它登录。请保存在安全的地方。", "Each code works once if you lose your authenticator. Keep them somewhere safe."))
                }
            }
            if let message { SwiftUI.Section { Text(message).foregroundStyle(.red).font(.footnote) } }
        }
        .navigationTitle(L("初始化 Web 端", "Set Up Web Access"))
        .navigationBarTitleDisplayMode(.inline)
        .interactiveDismissDisabled(step > 0)
        .toolbar {
            if step < 2 { ToolbarItem(placement: .cancellationAction) { Button(L("取消", "Cancel")) { dismiss() } } }
            ToolbarItem(placement: .confirmationAction) {
                if working { ProgressView() } else {
                    Button(step == 2 ? L("完成", "Done") : L("继续", "Continue")) { next() }
                }
            }
        }
    }

    private func next() {
        message = nil
        if step == 2 {
            onFinished()
            return
        }
        working = true
        Task {
            defer { working = false }
            do {
                if step == 0 {
                    guard password == password2 else { message = L("两次输入的密码不一致", "The passwords don't match"); return }
                    let r = try await model.client.post("/setup", ["username": JSON(username.trimmingCharacters(in: .whitespaces)), "password": JSON(password)])
                    userID = r["user_id"].int64
                    secret = r["secret"].str
                    uri = r["otpauth_uri"].str
                    password = ""
                    password2 = ""
                    step = 1
                } else {
                    let r = try await model.client.post("/setup/confirm", ["user_id": JSON(userID), "code": JSON(code.trimmingCharacters(in: .whitespaces))])
                    codes = r["recovery_codes"].stringArray
                    step = 2
                }
            } catch {
                message = errorText(error)
            }
        }
    }
}
