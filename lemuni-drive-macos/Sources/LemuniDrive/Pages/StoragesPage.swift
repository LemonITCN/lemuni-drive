import AppKit
import CoreImage
import LemuniDriveKit

/// 存储管理与扫码登录（对照 Web StoragesView）：驱动表单按 /drivers 的字段声明通用渲染（不为某个驱动写死字段），
/// 密钥字段只写不读，测试连接，扫码登录（二维码用 CoreImage 的 CIQRCodeGenerator 生成），状态与重新登录。
final class StoragesPage: Page {
    private var table: DataTable!

    init() { super.init("storages") }
    required init?(coder: NSCoder) { fatalError() }

    override var actions: [NSView] {
        let add = NSPopUpButton(frame: .zero, pullsDown: true)
        add.bezelStyle = .texturedRounded
        add.addItem(withTitle: "")
        add.lastItem?.image = sym("plus", size: 13)
        add.toolTip = tr("storages.add")
        (add.cell as? NSPopUpButtonCell)?.arrowPosition = .arrowAtBottom
        let groups = ["netdisk", "object", "protocol", "local"]
        let drivers = AppState.shared.drivers.filter { !$0["hidden"].bool && $0["group"].str != "lemuni" }
        for g in groups {
            let ds = drivers.filter { $0["group"].str == g }
            if ds.isEmpty { continue }
            if add.numberOfItems > 1 { add.menu?.addItem(.separator()) }
            let h = NSMenuItem(title: tr("drivers.group." + g), action: nil, keyEquivalent: "")
            h.isEnabled = false
            add.menu?.addItem(h)
            for d in ds {
                add.menu?.addItem(NSMenuItem(bi(d, "name", "name_en"), symbol: Icons.driver(d["id"].str)) { [weak self] in self?.edit(nil, driver: d) })
            }
        }
        return [add, UI.iconButton("arrow.clockwise", tip: tr("common.refresh")) { [weak self] in self?.reload() }]
    }

    override func build() {
        table = DataTable([
            Column(id: "name", title: tr("storages.col_name"), width: 180, text: { $0["name"].str }, icon: { sym(Icons.driver($0["driver"].str), size: 14) },
                   sort: { .s($0["name"].str) }),
            Column(id: "driver", title: tr("storages.col_driver"), width: 140, secondary: true, text: { Self.driverName($0["driver"].str) }, sort: { .s($0["driver"].str) }),
            Column(id: "status", title: tr("storages.col_status"), width: 200, view: { Self.statusView($0) }),
            Column(id: "flags", title: tr("storages.col_flags"), width: 200, secondary: true, text: { s in
                var f: [String] = []
                if s["read_only"].bool { f.append(tr("storages.read_only")) }
                if s["hidden_from_ai"].bool { f.append(tr("storages.hidden_ai")) }
                if s["remote_id"].int > 0 { f.append(tr("storages.from_remote")) }
                return f.joined(separator: " · ")
            }),
            Column(id: "perm", title: tr("storages.col_perm"), width: 80, secondary: true, text: { tr("perm." + ($0["my_perm"].string ?? "none")) }),
        ], rowHeight: 28)
        table.onDoubleClick = { [weak self] s in self?.edit(s) }
        table.onDelete = { [weak self] sel in if let s = sel.first { self?.remove(s) } }
        table.menuFor = { [weak self] sel in
            guard let self, let s = sel.first else { return nil }
            let m = NSMenu()
            m.addItem(NSMenuItem(tr("storages.browse"), symbol: "folder") { App.delegate?.show(page: "files", path: "/" + s["name"].str) })
            m.addItem(NSMenuItem(tr("common.edit"), symbol: "pencil") { self.edit(s) })
            m.addItem(NSMenuItem(tr("storages.test"), symbol: "checkmark.circle") { self.test(s) })
            if let d = Self.driver(s["driver"].str), !d["auth"]["modes"].array.isEmpty {
                m.addItem(NSMenuItem(tr("storages.relogin"), symbol: "qrcode") { self.login(s) })
            }
            m.addItem(.separator())
            m.addItem(NSMenuItem(tr("common.delete"), symbol: "trash") { self.remove(s) })
            return m
        }
        tableLayout(table)
    }

    static func driver(_ id: String) -> JSON? { AppState.shared.drivers.first { $0["id"].str == id } }
    static func driverName(_ id: String) -> String { driver(id).map { bi($0, "name", "name_en") } ?? id }

    static func statusView(_ s: JSON) -> NSView {
        let st = s["status"].str
        let (text, color): (String, NSColor) = {
            switch st {
            case "ok": return (tr("storages.status_ok"), .systemGreen)
            case "auth_expired": return (tr("files.needs_login"), .systemOrange)
            case "disabled": return (tr("files.status_disabled"), .systemGray)
            default: return (s["status_message"].string ?? tr("files.status_error"), .systemRed)
            }
        }()
        let v = UI.status(text, color: color)
        v.toolTip = s["status_message"].string
        return v
    }

    override func reload() {
        load { [weak self] in
            guard let self else { return }
            if AppState.shared.drivers.isEmpty { await AppState.shared.loadDrivers() }
            let r = try await self.api.get("/storages")
            self.table.setRows(r.items)
            App.main?.refreshToolbar()
            self.showEmpty(r.items, symbol: "externaldrive.badge.plus", text: tr("files.no_storages"), detail: tr("files.no_storages_detail"))
        }
    }

    func edit(_ s: JSON?, driver: JSON? = nil) {
        guard let d = driver ?? Self.driver(s?["driver"].str ?? "") else { return }
        let e = StorageEditor(driver: d, storage: s)
        e.onSaved = { [weak self] in
            self?.reload()
            Task { await AppState.shared.refreshRoot() }
        }
        e.present(in: window)
    }

    private func test(_ s: JSON) {
        Task {
            do {
                let r = try await api.post("/storages/\(s["id"].int)/test", timeout: 60)
                Dialog.alert(tr("storages.test_ok"), r["message"].str, style: .informational, in: window)
            } catch { Dialog.error(error, title: tr("storages.test_failed"), in: window) }
            reload()
        }
    }

    func login(_ s: JSON) {
        let dlg = LoginDialog(storageID: s["id"].int64, driver: nil, config: nil)
        dlg.onDone = { [weak self] _ in self?.reload(); Task { await AppState.shared.refreshRoot() } }
        dlg.present(in: window)
    }

    private func remove(_ s: JSON) {
        Task {
            guard await Dialog.confirm(tr("storages.delete_title", ["name": s["name"].str]), tr("storages.delete_detail"), ok: tr("common.delete"), danger: true, in: window) else { return }
            run {
                _ = try await self.api.delete("/storages/\(s["id"].int)")
                await AppState.shared.refreshRoot()
            }
        }
    }
}

extension AppState {
    func loadDrivers() async {
        if let r = try? await api.get("/drivers") { drivers = r.items }
    }
}

// MARK: - 驱动表单

/// 按 DriverInfo.Fields 通用渲染的表单（text / password / number / bool / select / textarea / path），show_if 联动，
/// 高级字段折叠，帮助文字进「i」气泡。存储编辑与扫码登录的 input 步骤共用。
final class DriverFormView: NSStackView {
    let fields: [JSON]
    var values: [String: JSON]
    private let original: JSON
    private let editing: Bool
    private var controls: [String: NSView] = [:]
    private var rows: [String: NSGridRow] = [:]
    private let grid: NSGridView
    private let advGrid: NSGridView
    private let advToggle = NSButton()
    private var showAdvanced = false
    private let hideFromAuth: Bool
    var onChange: (() -> Void)?

    init(fields: [JSON], config: JSON = .null, editing: Bool = false, hideFromAuth: Bool = true) {
        self.fields = fields
        self.original = config
        self.editing = editing
        self.hideFromAuth = hideFromAuth
        values = DriverForm.initialValues(fields, config: config)
        grid = NSGridView()
        advGrid = NSGridView()
        super.init(frame: .zero)
        orientation = .vertical
        alignment = .leading
        spacing = 10
        for g in [grid, advGrid] {
            g.rowSpacing = 9
            g.columnSpacing = 10
            g.rowAlignment = .firstBaseline
        }
        for f in fields {
            if hideFromAuth && f["from_auth"].bool && !f["secret"].bool && f["advanced"].bool && !editing { continue }
            let (label, control) = make(f)
            let g = f["advanced"].bool ? advGrid : grid
            rows[f["key"].str] = g.addRow(with: [label, control])
        }
        for g in [grid, advGrid] where g.numberOfColumns > 0 {
            g.column(at: 0).xPlacement = .trailing
            g.column(at: 0).width = 130
        }
        addArrangedSubview(grid)
        if advGrid.numberOfRows > 0 {
            advToggle.setButtonType(.pushOnPushOff)
            advToggle.bezelStyle = .disclosure
            advToggle.title = ""
            advToggle.state = .off
            advToggle.onAction { [weak self] _ in self?.showAdvanced.toggle(); self?.refresh() }
            addArrangedSubview(UI.hstack([advToggle, UI.secondary(tr("storages.advanced"), size: 12)], spacing: 4))
            addArrangedSubview(advGrid)
        }
        refresh()
    }
    required init?(coder: NSCoder) { fatalError() }

    private func make(_ f: JSON) -> (NSView, NSView) {
        let key = f["key"].str
        let req = f["required"].bool ? " *" : ""
        let l = UI.label(bi(f) + req + (L10n.isZh ? "：" : ":"), color: .secondaryLabelColor)
        l.alignment = .right
        let help = L10n.isZh ? f["help"].str : (f["help_en"].string ?? f["help"].str)
        var control: NSView
        let v = values[key] ?? .null
        switch f["type"].str {
        case "bool":
            let c = UI.checkbox("", on: v.bool) { [weak self] on in self?.values[key] = .bool(on); self?.changed() }
            control = c
        case "select":
            let p = UI.popup(f["options"].array.map { ($0["value"].str, bi($0)) }, selected: v.str) { [weak self] val in self?.values[key] = .string(val); self?.changed() }
            control = p
        case "textarea":
            let tv = NSTextView()
            tv.font = .monospacedSystemFont(ofSize: 11, weight: .regular)
            tv.string = f["secret"].bool ? "" : v.str
            tv.isRichText = false
            tv.isAutomaticQuoteSubstitutionEnabled = false
            let sv = NSScrollView()
            sv.documentView = tv
            sv.hasVerticalScroller = true
            sv.borderType = .bezelBorder
            tv.autoresizingMask = [.width]
            sv.translatesAutoresizingMaskIntoConstraints = false
            sv.widthAnchor.constraint(equalToConstant: 300).isActive = true
            sv.heightAnchor.constraint(equalToConstant: 70).isActive = true
            NotificationCenter.default.addObserver(forName: NSText.didChangeNotification, object: tv, queue: .main) { [weak self] _ in
                MainActor.assumeIsolated { self?.values[key] = .string(tv.string) }
            }
            control = sv
        default:
            let secret = f["secret"].bool || f["type"].str == "password"
            let tf: NSTextField = secret ? NSSecureTextField(string: "") : NSTextField(string: v.isNull ? "" : v.str)
            tf.widthAnchor.constraint(equalToConstant: 300).isActive = true
            var ph = f["placeholder"].str
            if secret && DriverForm.isSecretSet(original[key]) { ph = tr("storages.secret_set") }
            tf.placeholderString = ph
            tf.onAction { _ in }
            NotificationCenter.default.addObserver(forName: NSControl.textDidChangeNotification, object: tf, queue: .main) { [weak self] _ in
                MainActor.assumeIsolated { self?.values[key] = .string(tf.stringValue) }
            }
            control = tf
        }
        controls[key] = control
        if !help.isEmpty { control = UI.hstack([control, InfoButton(help)], spacing: 4, align: .firstBaseline) }
        return (l, control)
    }

    private func changed() {
        refresh()
        onChange?()
    }

    /// 按 show_if 显示 / 隐藏行。
    func refresh() {
        for f in fields {
            guard let r = rows[f["key"].str] else { continue }
            r.isHidden = !DriverForm.visible(f, values: values, fields: fields)
        }
        advGrid.isHidden = !showAdvanced
    }

    func mark(_ errors: [String: DriverForm.FieldError]) {
        for (k, c) in controls {
            let bad = errors[k] != nil
            (c as? NSTextField)?.layer?.borderWidth = 0
            if bad { c.window?.makeFirstResponder(c) }
        }
    }
}

/// 新建 / 编辑存储。
final class StorageEditor: SheetController {
    private let driver: JSON
    private let storage: JSON?
    private let name = UI.field("", width: 300)
    private var form: DriverFormView!
    private let readOnly = UI.checkbox("", on: false)
    private let hiddenAI = UI.checkbox("", on: false)
    private let disabled = UI.checkbox("", on: false)
    private var authSession = ""
    private let loginButton = NSButton()
    private let authState = UI.label("", size: 12, color: .systemGreen)
    var onSaved: (() -> Void)?

    init(driver: JSON, storage: JSON?) {
        self.driver = driver
        self.storage = storage
        super.init(title: storage == nil ? tr("storages.add_title", ["driver": bi(driver, "name", "name_en")]) : tr("storages.edit_title", ["name": storage!["name"].str]),
                   ok: tr("common.save"))
        width = 560
    }
    required init?(coder: NSCoder) { fatalError() }

    override func build() {
        name.stringValue = storage?["name"].str ?? ""
        name.placeholderString = tr("storages.name_ph")
        readOnly.title = tr("storages.read_only")
        hiddenAI.title = tr("storages.hidden_ai")
        disabled.title = tr("storages.disabled")
        readOnly.state = storage?["read_only"].bool == true ? .on : .off
        hiddenAI.state = storage?["hidden_from_ai"].bool == true ? .on : .off
        disabled.state = storage?["disabled"].bool == true ? .on : .off
        let header = UI.hstack([NSImageView(image: sym(Icons.driver(driver["id"].str), size: 22) ?? NSImage()),
                                UI.label(bi(driver, "name", "name_en"), size: 13, weight: .medium)], spacing: 8)
        body.addArrangedSubview(header)
        body.addArrangedSubview(UI.form([(tr("storages.col_name"), labeled(name, info: tr("storages.name_info")))], labelWidth: 130))
        form = DriverFormView(fields: driver["fields"].array, config: storage?["config"] ?? .null, editing: storage != nil)
        form.onChange = { [weak self] in self?.updateAuth() }
        body.addArrangedSubview(form)
        loginButton.bezelStyle = .rounded
        loginButton.image = sym("qrcode", size: 13)
        loginButton.imagePosition = .imageLeading
        loginButton.onAction { [weak self] _ in self?.login() }
        body.addArrangedSubview(UI.hstack([UI.spacer(), loginButton, authState]))
        (body.arrangedSubviews.last as? NSStackView)?.widthAnchor.constraint(equalToConstant: 0).isActive = false
        body.addArrangedSubview(UI.separator())
        body.addArrangedSubview(UI.vstack([labeled(readOnly, info: tr("storages.read_only_info")), labeled(hiddenAI, info: tr("storages.hidden_ai_info")), disabled], spacing: 6))
        for v in body.arrangedSubviews where v is NSBox { v.widthAnchor.constraint(equalTo: body.widthAnchor).isActive = true }
        updateAuth()
        onOK = { [weak self] in await self?.save() ?? true }
    }

    private var needsAuth: Bool { DriverForm.needsInteractiveAuth(driver, form.values) }

    private func updateAuth() {
        loginButton.isHidden = !needsAuth
        // 内嵌官方登录页（webview_modes，桌面客户端支持）显示「登录」，扫码类显示「扫码登录」
        let web = DriverForm.isWebViewMode(driver, form.values)
        loginButton.image = sym(web ? "globe" : "qrcode", size: 13)
        loginButton.title = storage != nil ? tr("storages.relogin") : (web ? tr("weblogin.login") : tr("storages.scan_login"))
        authState.stringValue = authSession.isEmpty ? "" : tr("storages.authorized")
    }

    private func login() {
        let cfg = DriverForm.authPrefill(driver["fields"].array, form.values)
        let dlg = LoginDialog(storageID: storage?["id"].int64, driver: storage == nil ? driver["id"].str : nil, config: storage == nil ? cfg : nil)
        dlg.onDone = { [weak self] session in
            guard let self else { return }
            if self.storage == nil { self.authSession = session }
            self.authState.stringValue = tr("storages.authorized")
        }
        dlg.present(in: view.window)
    }

    private func save() async -> Bool {
        let n = name.stringValue.trimmingCharacters(in: .whitespaces)
        guard DriverForm.validStorageName(n) else { showError(tr("storages.bad_name")); return false }
        let (config, errors) = DriverForm.build(driver["fields"].array, form.values, edit: storage != nil, original: storage?["config"] ?? .null,
                                                authorized: !authSession.isEmpty || storage != nil)
        if !errors.isEmpty {
            let f = driver["fields"].array.first { errors[$0["key"].str] != nil }
            let label = f.map { bi($0) } ?? ""
            showError(tr("storages.field_error." + (errors.values.first?.rawValue ?? "required"), ["field": label]))
            return false
        }
        if storage == nil && needsAuth && authSession.isEmpty {
            showError(tr("storages.need_scan"))
            return false
        }
        var b: JSON = ["name": JSON(n), "config": config, "read_only": JSON(readOnly.state == .on),
                       "hidden_from_ai": JSON(hiddenAI.state == .on), "disabled": JSON(disabled.state == .on)]
        do {
            if let s = storage {
                _ = try await AppState.shared.api.patch("/storages/\(s["id"].int)", b)
            } else {
                b["driver"] = JSON(driver["id"].str)
                if !authSession.isEmpty { b["auth_session"] = JSON(authSession) }
                _ = try await AppState.shared.api.post("/storages", b, timeout: 60)
            }
            onSaved?()
            return true
        } catch {
            showError(errText(error))
            return false
        }
    }
}

// MARK: - 扫码登录

/// 交互授权（扫码 / 设备码 / 验证码 / 内嵌官方登录页，vfs.Authenticator）：按 AuthStep 渲染，按 poll_after 轮询（对照 Web StorageLoginDialog）。
/// kind=webview 时打开 WebLoginWindow（docs/drivers.md §3.2），判定成功后把 Cookie 等经 /login/poll 一次提交；
/// 请求都带 X-Lemuni-Client-Caps: webview（LemuniClient 统一加，经 /remotes/{id}/proxy 时同样转发给服务器）。
final class LoginDialog: SheetController {
    private let storageID: Int64?
    private let driverID: String?
    private let config: JSON?
    private var session = ""
    private var step: JSON = .null
    private var generation = 0
    private var inputForm: DriverFormView?
    private let content = NSStackView()
    private var clock: Timer?
    private let countdown = UI.secondary("")
    var onDone: ((String) -> Void)?
    /// 自测：直接给定步骤，不调用接口。
    var fixedStep: JSON?
    /// 内嵌官方登录页窗口（kind=webview）。
    private var webWindow: WebLoginWindow?
    /// 本会话是否已自动打开过登录页（之后由用户点按钮重新打开）。
    private var webOpened = false
    /// webview 步骤的状态行：waiting / submitting / cancelled / retry。
    private var webState = "waiting"
    /// 网络或限流导致提交失败时保留的提交内容（只在内存里，关闭对话框即丢弃），用于「重新提交」。
    private var pendingWebInputs: JSON?
    private var webError = ""

    init(storageID: Int64?, driver: String?, config: JSON?) {
        self.storageID = storageID
        self.driverID = driver
        self.config = config
        super.init(title: tr("storages.login_title"), ok: tr("storages.refresh_qr"), cancel: tr("common.close"))
        width = 400
    }
    required init?(coder: NSCoder) { fatalError() }

    override func build() {
        content.orientation = .vertical
        content.alignment = .centerX
        content.spacing = 10
        body.addArrangedSubview(content)
        content.widthAnchor.constraint(equalTo: body.widthAnchor).isActive = true
        content.heightAnchor.constraint(greaterThanOrEqualToConstant: 240).isActive = true
        onOK = { [weak self] in
            guard let self else { return true }
            if self.step["kind"].str == "input" { await self.submitInputs(); return false }
            if self.step["kind"].str == "webview" {
                if let inputs = self.pendingWebInputs { self.submitWeb(inputs) } else { self.openWebLogin() }
                return false
            }
            self.start()
            return false
        }
        onClose = { [weak self] in self?.stop() }
        if let s = fixedStep { apply(s, gen: generation) } else { start() }
    }

    private func stop() {
        generation += 1
        clock?.invalidate()
        clock = nil
        closeWebLogin()
        pendingWebInputs = nil
    }

    func start() {
        stop()
        // 新会话：webview 步骤重新自动打开登录页
        webOpened = false
        webState = "waiting"
        let gen = generation
        render(loading: true)
        Task {
            do {
                let api = AppState.shared.api
                let r: JSON
                if let id = storageID { r = try await api.post("/storages/\(id)/login/start", timeout: 60) }
                else { r = try await api.post("/storages/login/start", ["driver": JSON(driverID ?? ""), "config": config ?? [:]], timeout: 60) }
                guard gen == generation else { return }
                session = r["session"].str
                apply(r["step"], gen: gen)
            } catch {
                guard gen == generation else { return }
                render(error: errText(error))
            }
        }
    }

    private func apply(_ s: JSON, gen: Int) {
        if s["kind"].str != "webview" { closeWebLogin() } else if step["kind"].str != "webview" { webOpened = false; webState = "waiting" }
        step = s
        render()
        let kind = s["kind"].str
        if kind == "done" {
            stop()
            onDone?(session)
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.8) { [weak self] in self?.close() }
            return
        }
        if kind == "webview" && fixedStep == nil && !webOpened {
            openWebLogin()
            return
        }
        if kind == "qrcode" || kind == "url" {
            clock?.invalidate()
            clock = Timer.scheduledTimer(withTimeInterval: 1, repeats: true) { [weak self] _ in MainActor.assumeIsolated { self?.tick() } }
            if fixedStep == nil {
                DispatchQueue.main.asyncAfter(deadline: .now() + DriverForm.pollDelay(s["poll_after"])) { [weak self] in self?.poll(gen) }
            }
        }
    }

    private func poll(_ gen: Int, inputs: [String: String]? = nil) {
        guard gen == generation, !session.isEmpty else { return }
        Task {
            do {
                let api = AppState.shared.api
                var b: JSON = ["session": JSON(session), "inputs": [:]]
                if let i = inputs { b["inputs"] = .object(i.mapValues { .string($0) }) }
                let path = storageID.map { "/storages/\($0)/login/poll" } ?? "/storages/login/poll"
                let r = try await api.post(path, b, timeout: 60)
                guard gen == generation else { return }
                apply(r["step"].isNull ? r : r["step"], gen: gen)
            } catch is ChannelError {
                guard gen == generation else { return }
                // 通道抖动时继续轮询
                DispatchQueue.main.asyncAfter(deadline: .now() + 3) { self.poll(gen) }
            } catch {
                guard gen == generation else { return }
                render(error: errText(error))
            }
        }
    }

    // MARK: 内嵌官方登录页

    private func openWebLogin() {
        closeWebLogin()
        let spec = WebLogin.Spec(step: step)
        guard spec.isValid else { render(error: tr("weblogin.invalid")); return }
        webOpened = true
        webState = "waiting"
        pendingWebInputs = nil
        render()
        let gen = generation
        let w = WebLoginWindow(spec: spec)
        w.onFinish = { [weak self] outcome in
            guard let self, gen == self.generation else { return }
            self.webWindow = nil
            switch outcome {
            case .success(let cookies, let result, let url):
                self.submitWeb(WebLogin.pollInputs(cookies: cookies, result: result, url: url))
            case .cancelled:
                self.webState = "cancelled"
                self.render()
            case .timedOut:
                self.webState = "timeout"
                self.render()
            }
        }
        webWindow = w
        w.start()
    }

    private func closeWebLogin() {
        let w = webWindow
        webWindow = nil
        w?.onFinish = nil
        w?.cancel()
    }

    /// 一次提交登录页取到的凭据（不按 poll_after 轮询：没有 webview_* 键的 poll 不会推进）。
    private func submitWeb(_ inputs: JSON) {
        let gen = generation
        guard !session.isEmpty else { return }
        pendingWebInputs = nil
        webState = "submitting"
        render()
        Task {
            do {
                let path = storageID.map { "/storages/\($0)/login/poll" } ?? "/storages/login/poll"
                let r = try await AppState.shared.api.post(path, ["session": JSON(session), "inputs": inputs], timeout: 90)
                guard gen == generation else { return }
                let next = r["step"].isNull ? r : r["step"]
                if next["kind"].str == "webview" {
                    // 服务器没有接受这次提交（仍停在登录页）：显示原因，由用户重新打开登录页
                    webState = "incomplete"
                    webError = next["message"].string ?? ""
                    step = next
                    render()
                    return
                }
                apply(next, gen: gen)
            } catch {
                guard gen == generation else { return }
                if WebLogin.isRetryable(error) {
                    // 网络或限流：会话保留，凭据留在内存里可以重新提交
                    pendingWebInputs = inputs
                    webState = "retry"
                    webError = errText(error)
                    render()
                } else {
                    render(error: errText(error))
                }
            }
        }
    }

    private func submitInputs() async {
        guard let f = inputForm else { return }
        var d: [String: String] = [:]
        for (k, v) in f.values { d[k] = v.str }
        poll(generation, inputs: d)
    }

    private func tick() {
        guard let exp = step["expires_at"].date else { countdown.stringValue = ""; return }
        let s = max(0, Int(exp.timeIntervalSinceNow))
        countdown.stringValue = tr("storages.expires_in", ["s": s])
    }

    private func render(loading: Bool = false, error: String? = nil) {
        content.subviews.forEach { $0.removeFromSuperview() }
        var views: [NSView] = []
        okButton.title = tr("storages.refresh_qr")
        okButton.isHidden = false
        if loading {
            let sp = NSProgressIndicator()
            sp.style = .spinning
            sp.startAnimation(nil)
            views = [sp]
        } else if let e = error {
            views = [icon("exclamationmark.triangle", .systemOrange), msg(e)]
        } else {
            switch step["kind"].str {
            case "qrcode":
                let img = NSImageView(image: QR.image(step["qr_content"].str, image: step["qr_image"].str, size: 200) ?? NSImage())
                img.widthAnchor.constraint(equalToConstant: 200).isActive = true
                img.heightAnchor.constraint(equalToConstant: 200).isActive = true
                let scanned = step["status"].str == "scanned"
                let status = UI.label(scanned ? tr("storages.scanned") : tr("storages.scan_hint"), size: 13, weight: .medium, color: scanned ? .systemGreen : .labelColor)
                views = [img, status]
                if let m = step["message"].string, !m.isEmpty { views.append(msg(m)) }
                tick()
                views.append(countdown)
            case "url":
                views = [icon("link.circle", .controlAccentColor), msg(step["message"].string ?? tr("storages.open_url_hint"))]
                if let c = step["user_code"].string, !c.isEmpty {
                    let code = UI.label(c, size: 22, weight: .semibold)
                    code.font = .monospacedSystemFont(ofSize: 22, weight: .semibold)
                    views.append(UI.hstack([code, UI.button("", symbol: "doc.on.doc") { Clipboard.copy(c) }]))
                }
                if let u = step["url"].string, let url = URL(string: u), ["http", "https"].contains(url.scheme ?? "") {
                    views.append(UI.button(tr("storages.open_url"), symbol: "arrow.up.right.square") { NSWorkspace.shared.open(url) })
                }
                tick()
                views.append(countdown)
            case "input":
                let f = DriverFormView(fields: step["fields"].array, hideFromAuth: false)
                inputForm = f
                if let m = step["message"].string, !m.isEmpty { views.append(msg(m)) }
                views.append(f)
                okButton.title = tr("common.continue")
            case "webview":
                views = webViews()
            case "done":
                views = [icon("checkmark.circle", .systemGreen), UI.label(tr("storages.login_ok"), size: 13, weight: .medium)]
                okButton.isHidden = true
            default:
                views = [icon("exclamationmark.triangle", .systemOrange),
                         msg(step["kind"].str == "expired" ? tr("storages.qr_expired") : (step["message"].string ?? tr("storages.login_failed")))]
                if WebLogin.Spec(step: step).url != nil || webOpened { okButton.title = tr("weblogin.restart") }
            }
        }
        for v in views { content.addArrangedSubview(v) }
    }

    /// kind=webview：说明、当前状态，按钮「打开登录页」/「重新提交」。
    private func webViews() -> [NSView] {
        var views: [NSView] = [icon("globe", .controlAccentColor)]
        if let m = step["message"].string, !m.isEmpty { views.append(msg(m)) } else { views.append(msg(tr("weblogin.hint"))) }
        if let h = WebLogin.Spec(step: step).url.map({ WebLogin.displayHost($0) }), !h.isEmpty {
            let host = UI.label(h, size: 12, color: .secondaryLabelColor)
            host.font = .monospacedSystemFont(ofSize: 11.5, weight: .regular)
            views.append(UI.hstack([NSImageView(image: sym("lock.fill", size: 10) ?? NSImage()), host], spacing: 4))
        }
        okButton.title = tr("weblogin.open")
        switch webState {
        case "submitting":
            let sp = NSProgressIndicator()
            sp.style = .spinning
            sp.controlSize = .small
            sp.startAnimation(nil)
            views.append(UI.hstack([sp, UI.label(tr("weblogin.verifying"), size: 12.5)], spacing: 6))
            okButton.isHidden = true
        case "retry":
            views.append(status(webError.isEmpty ? tr("weblogin.retry_hint") : webError + "\n" + tr("weblogin.retry_hint"), .systemOrange))
            okButton.title = tr("weblogin.resubmit")
        case "cancelled":
            views.append(status(tr("weblogin.cancelled"), .secondaryLabelColor))
        case "timeout":
            views.append(status(tr("weblogin.timeout"), .systemOrange))
        case "incomplete":
            views.append(status(webError.isEmpty ? tr("weblogin.incomplete") : webError, .systemOrange))
        default:
            if webWindow != nil {
                views.append(UI.label(tr("weblogin.waiting"), size: 12.5, color: .secondaryLabelColor))
            }
        }
        tick()
        views.append(countdown)
        return views
    }

    private func status(_ text: String, _ c: NSColor) -> NSView {
        let l = UI.label(text, size: 12.5, color: c, wrap: true)
        l.alignment = .center
        l.preferredMaxLayoutWidth = width - 60
        return l
    }

    private func icon(_ s: String, _ c: NSColor) -> NSView {
        let i = NSImageView(image: sym(s, size: 38, weight: .light) ?? NSImage())
        i.contentTintColor = c
        return i
    }

    private func msg(_ s: String) -> NSView {
        let l = UI.label(s, size: 12.5, color: .secondaryLabelColor, wrap: true)
        l.alignment = .center
        l.preferredMaxLayoutWidth = width - 60
        return l
    }
}

/// 二维码：CoreImage 的 CIQRCodeGenerator（qr_content）；驱动直接给图片时用 qr_image（data: URL）。
enum QR {
    static func image(_ content: String, image: String = "", size: CGFloat) -> NSImage? {
        if content.isEmpty, image.hasPrefix("data:"), let comma = image.firstIndex(of: ","),
           let d = Data(base64Encoded: String(image[image.index(after: comma)...])), let img = NSImage(data: d) {
            return img
        }
        guard !content.isEmpty, let f = CIFilter(name: "CIQRCodeGenerator") else { return nil }
        f.setValue(Data(content.utf8), forKey: "inputMessage")
        f.setValue("M", forKey: "inputCorrectionLevel")
        guard let out = f.outputImage else { return nil }
        let scale = floor(size * 2 / out.extent.width)
        let scaled = out.transformed(by: CGAffineTransform(scaleX: scale, y: scale))
        let rep = NSCIImageRep(ciImage: scaled)
        let img = NSImage(size: NSSize(width: size, height: size))
        img.addRepresentation(rep)
        // 白底黑码（深色外观下也要能扫）
        let final = NSImage(size: NSSize(width: size + 16, height: size + 16), flipped: false) { r in
            NSColor.white.setFill()
            NSBezierPath(roundedRect: r, xRadius: 6, yRadius: 6).fill()
            let ctx = NSGraphicsContext.current
            ctx?.imageInterpolation = .none
            img.draw(in: r.insetBy(dx: 8, dy: 8))
            return true
        }
        return final
    }
}
