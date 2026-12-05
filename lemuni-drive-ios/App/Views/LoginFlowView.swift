import Combine
import LemuniDriveKit
import SwiftUI

/// 交互授权（docs/drivers.md §3）：扫码、设备码、粘贴 Cookie / 令牌、内嵌官方登录页。按步骤渲染，按 poll_after 轮询。
/// 手机上扫码登录的二维码可以保存到相册或分享到另一台设备上扫；网盘的官方登录页（webview）通常更方便。
struct LoginFlowView: View {
    let storageID: Int64?
    let driverID: String?
    /// 添加时：要预填的配置；编辑已有存储时：表单里尚未保存的改动（没有时为 nil）。
    let config: JSON?
    /// 登录成功：会话 ID 与账号显示名（AuthStep.account，驱动给不出时为空串）。
    var onDone: (String, String) -> Void

    @EnvironmentObject var model: AppModel
    @Environment(\.dismiss) private var dismiss
    @Environment(\.openURL) private var openURL
    @State private var session = ""
    @State private var step: JSON = .null
    @State private var error: String?
    @State private var loading = false
    @State private var generation = 0
    @State private var inputs: [String: String] = [:]
    @State private var webview: WebViewSpec?
    @State private var submitting = false
    @State private var now = Date()
    @State private var qrShare: QRShareItem?

    struct QRShareItem: Identifiable {
        let id = UUID()
        let image: UIImage
    }

    private let clock = Timer.publish(every: 1, on: .main, in: .common).autoconnect()

    var body: some View {
        Form {
            if loading && step.isNull {
                SwiftUI.Section { HStack { Spacer(); ProgressView(); Spacer() } }
            }
            if let error {
                SwiftUI.Section {
                    Label(error, systemImage: "exclamationmark.triangle").foregroundStyle(.red)
                    Button(L("重新开始", "Start Again")) { start() }
                }
            }
            if !step.isNull { stepView }
        }
        .navigationTitle(L("登录", "Sign In"))
        .navigationBarTitleDisplayMode(.inline)
        .toolbar { ToolbarItem(placement: .cancellationAction) { Button(L("取消", "Cancel")) { stop(); dismiss() } } }
        .onAppear { if step.isNull && !loading { start() } }
        .onDisappear { stop() }
        .onReceive(clock) { now = $0 }
        .fullScreenCover(item: Binding(get: { webview.map { IdentifiedSpec(spec: $0) } }, set: { webview = $0?.spec })) { s in
            NavigationStack {
                WebLoginView(spec: s.spec, onSuccess: { cookies, result, url in
                    webview = nil
                    submitWebView(cookies: cookies, result: result, url: url)
                }, onFailure: { msg in
                    webview = nil
                    error = msg
                })
                .ignoresSafeArea(edges: .bottom)
                .navigationTitle(L("登录", "Sign In"))
                .navigationBarTitleDisplayMode(.inline)
                .toolbar {
                    ToolbarItem(placement: .cancellationAction) { Button(L("取消", "Cancel")) { webview = nil } }
                }
            }
        }
        .sheet(item: $qrShare) { q in ShareSheet(items: [q.image]) }
    }

    @ViewBuilder private var stepView: some View {
        let kind = step["kind"].str
        let message = step["message"].str
        switch kind {
        case "qrcode":
            SwiftUI.Section {
                VStack(spacing: 12) {
                    if let img = qrImage {
                        Image(uiImage: img).interpolation(.none).resizable().scaledToFit()
                            .frame(maxWidth: 240, maxHeight: 240)
                            .padding(12).background(Color.white, in: RoundedRectangle(cornerRadius: 12))
                    }
                    Text(statusText).font(.subheadline).foregroundStyle(.secondary).multilineTextAlignment(.center)
                    if let left = secondsLeft { Text(L("\(left) 秒后过期", "Expires in \(left)s")).font(.caption).foregroundStyle(.tertiary) }
                }
                .frame(maxWidth: .infinity)
                .padding(.vertical, 8)
                if let img = qrImage {
                    Button { qrShare = QRShareItem(image: img) } label: { Label(L("分享或存储二维码", "Share or Save QR Code"), systemImage: "square.and.arrow.up") }
                }
                if let u = URL(string: step["qr_content"].str), u.scheme?.hasPrefix("http") == true {
                    Button { openURL(u) } label: { Label(L("在浏览器或网盘 App 中打开", "Open in Browser or App"), systemImage: "arrow.up.forward.app") }
                }
                Button(L("刷新二维码", "Refresh QR Code")) { start() }
            } footer: {
                Text(L("用网盘 App 扫码。二维码在本机上时，可以存到相册后在网盘 App 里从相册识别，或在另一台设备上打开。",
                       "Scan with the drive's app. If the code is on this device, save it to Photos and pick it from the app, or open it on another device."))
            }
        case "url":
            SwiftUI.Section {
                if !step["user_code"].str.isEmpty {
                    ValueRow(title: L("验证码", "Code"), value: step["user_code"].str, mono: true)
                    Button { Clipboard.copy(step["user_code"].str) } label: { Label(L("复制验证码", "Copy Code"), systemImage: "doc.on.doc") }
                }
                if let u = URL(string: step["url"].str) {
                    Button { openURL(u) } label: { Label(L("打开授权页面", "Open Authorization Page"), systemImage: "safari") }
                }
                Text(statusText).font(.footnote).foregroundStyle(.secondary)
            }
        case "input":
            if let u = URL(string: step["url"].str), u.scheme?.hasPrefix("http") == true {
                SwiftUI.Section {
                    Button { openURL(u) } label: { Label(L("打开授权页", "Open Authorization Page"), systemImage: "safari") }
                }
            }
            SwiftUI.Section {
                ForEach(step["fields"].array, id: \.self["key"].str) { f in
                    VStack(alignment: .leading, spacing: 4) {
                        HStack(spacing: 4) {
                            Text(bi(f)).font(.subheadline).foregroundStyle(.secondary)
                            let help = bi(f, "help", "help_en")
                            if !help.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty { InfoButton(help) }
                        }
                        if f["type"].str == "textarea" {
                            TextEditor(text: inputBinding(f["key"].str)).frame(minHeight: 90).font(.system(.footnote, design: .monospaced))
                                .textInputAutocapitalization(.never).autocorrectionDisabled()
                        } else if f["secret"].bool || f["type"].str == "password" {
                            SecureField(f["placeholder"].str, text: inputBinding(f["key"].str))
                        } else {
                            TextField(f["placeholder"].str, text: inputBinding(f["key"].str))
                                .textInputAutocapitalization(.never).autocorrectionDisabled()
                        }
                    }
                }
                Button { submitInputs() } label: {
                    HStack { Text(L("提交", "Submit")); if submitting { Spacer(); ProgressView() } }
                }
                .disabled(submitting)
            } footer: {
                if !message.isEmpty { Text(message).foregroundStyle(.red) }
            }
        case "webview":
            SwiftUI.Section {
                Label(L("在网盘的官方页面里登录（账号密码、短信、扫码或第三方账号都可以），完成后自动返回。",
                        "Sign in on the drive's official page (password, SMS, QR code or a third-party account). You'll come back here automatically."),
                      systemImage: "lock.shield")
                    .font(.subheadline)
                Button { openWebView() } label: {
                    HStack { Text(L("打开登录页", "Open Sign-in Page")); if submitting { Spacer(); ProgressView() } }
                }
                .disabled(submitting)
            } footer: {
                if !message.isEmpty { Text(message) }
            }
        case "done":
            SwiftUI.Section {
                let account = step["account"].str
                Label(account.isEmpty ? L("登录成功", "Signed in") : L("已登录：\(account)", "Signed in: \(account)"),
                      systemImage: "checkmark.circle.fill").foregroundStyle(.green)
            }
        case "expired":
            SwiftUI.Section {
                Label(L("已过期", "Expired"), systemImage: "clock.badge.exclamationmark")
                Button(L("重新开始", "Start Again")) { start() }
            }
        default:
            SwiftUI.Section {
                Label(message.isEmpty ? L("登录失败", "Sign-in failed") : message, systemImage: "xmark.octagon").foregroundStyle(.red)
                Button(L("重新开始", "Start Again")) { start() }
            }
        }
    }

    private var qrImage: UIImage? {
        if let s = step["qr_image"].string, let img = QRCode.dataURLImage(s) { return img }
        let c = step["qr_content"].str
        return c.isEmpty ? nil : QRCode.image(c)
    }

    private var statusText: String {
        let m = step["message"].str
        if !m.isEmpty { return m }
        switch step["status"].str {
        case "scanned": return L("已扫码，请在手机上确认", "Scanned. Confirm on your phone.")
        case "confirmed": return L("已确认，正在完成登录…", "Confirmed. Finishing…")
        default: return L("等待扫码…", "Waiting for scan…")
        }
    }

    private var secondsLeft: Int? {
        guard let d = step["expires_at"].date else { return nil }
        let s = Int(d.timeIntervalSince(now))
        return s > 0 ? s : nil
    }

    private func inputBinding(_ key: String) -> Binding<String> {
        Binding(get: { inputs[key] ?? "" }, set: { inputs[key] = $0 })
    }

    private var pollPath: String { storageID.map { "/storages/\($0)/login/poll" } ?? "/storages/login/poll" }

    /// 声明本客户端能显示内嵌登录页（docs/drivers.md §3.1）。
    private let caps: [(String, String)] = [("X-Lemuni-Client-Caps", "webview")]

    private func stop() { generation += 1 }

    private func start() {
        stop()
        let gen = generation
        error = nil
        step = .null
        loading = true
        Task {
            defer { loading = false }
            do {
                let r: JSON
                if let id = storageID {
                    // 编辑时表单里尚未保存的改动（例如换了登录方式）随请求提交，内核按它开始登录
                    let body: JSON = config.map { ["config": $0] } ?? [:]
                    r = try await model.client.post("/storages/\(id)/login/start", body, headers: caps, timeout: 60)
                } else {
                    r = try await model.client.post("/storages/login/start", ["driver": JSON(driverID ?? ""), "config": config ?? [:]], headers: caps, timeout: 60)
                }
                guard gen == generation else { return }
                session = r["session"].str
                apply(r["step"], gen: gen)
            } catch {
                guard gen == generation else { return }
                self.error = errorText(error)
            }
        }
    }

    private func apply(_ s: JSON, gen: Int) {
        step = s
        switch s["kind"].str {
        case "done":
            stop()
            let account = s["account"].str
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.6) { onDone(session, account) }
        case "qrcode", "url":
            schedulePoll(gen, after: DriverForm.pollDelay(s["poll_after"]))
        case "webview":
            if webview == nil, let spec = WebViewSpec(s["webview"]) { webview = spec }
        default:
            break
        }
    }

    private func schedulePoll(_ gen: Int, after: TimeInterval) {
        DispatchQueue.main.asyncAfter(deadline: .now() + after) { poll(gen) }
    }

    private func poll(_ gen: Int, body: JSON? = nil) {
        guard gen == generation, !session.isEmpty else { return }
        Task {
            do {
                let r = try await model.client.post(pollPath, body ?? ["session": JSON(session), "inputs": [:]], headers: caps, timeout: 60)
                guard gen == generation else { return }
                submitting = false
                apply(r["step"].isNull ? r : r["step"], gen: gen)
            } catch let e as APIError where ["unavailable", "rate_limited"].contains(e.code) {
                // 网络或限流：会话保留，稍后再试
                guard gen == generation else { return }
                submitting = false
                if body == nil { schedulePoll(gen, after: 3) } else { error = e.localizedDescription }
            } catch {
                guard gen == generation else { return }
                submitting = false
                self.error = errorText(error)
            }
        }
    }

    private func submitInputs() {
        submitting = true
        poll(generation, body: ["session": JSON(session), "inputs": .object(inputs.mapValues { .string($0) })])
    }

    private func openWebView() {
        if let spec = WebViewSpec(step["webview"]) { webview = spec }
    }

    private func submitWebView(cookies: [WebCookie], result: String?, url: String?) {
        submitting = true
        poll(generation, body: WebLogin.pollBody(session: session, cookies: cookies, result: result, url: url))
    }
}

struct IdentifiedSpec: Identifiable {
    let spec: WebViewSpec
    var id: String { spec.url }
}
