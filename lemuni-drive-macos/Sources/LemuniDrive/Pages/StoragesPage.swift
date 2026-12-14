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
        for it in Self.addMenu({ [weak self] d in self?.edit(nil, driver: d) }).items { it.menu?.removeItem(it); add.menu?.addItem(it) }
        return [add, UI.iconButton("arrow.clockwise", tip: tr("common.refresh")) { [weak self] in self?.reload() }]
    }

    /// 「添加存储」的驱动菜单（按网盘 / 对象存储 / 协议 / 本机分组；设置窗口的存储页与主窗口侧栏共用）。
    static func addMenu(_ pick: @escaping (JSON) -> Void) -> NSMenu {
        let m = NSMenu()
        let groups = ["netdisk", "object", "protocol", "local"]
        let drivers = AppState.shared.drivers.filter { !$0["hidden"].bool && $0["group"].str != "lemuni" }
        for g in groups {
            let ds = drivers.filter { $0["group"].str == g }
            if ds.isEmpty { continue }
            if m.numberOfItems > 0 { m.addItem(.separator()) }
            m.addItem(menuHeader(tr("drivers.group." + g)))
            for d in ds {
                m.addItem(NSMenuItem(bi(d, "name", "name_en"), symbol: Icons.driver(d["id"].str)) { pick(d) })
            }
        }
        return m
    }

    /// 按名字找到存储再编辑 / 重新登录（主窗口侧栏的右键菜单用：根目录列表里没有存储 ID 与配置）。
    static func open(name: String, relogin: Bool, in window: NSWindow?) {
        Task {
            do {
                if AppState.shared.drivers.isEmpty { await AppState.shared.loadDrivers() }
                let r = try await AppState.shared.api.get("/storages")
                guard let s = r.items.first(where: { $0["name"].str.lowercased() == name.lowercased() }), let d = driver(s["driver"].str) else { return }
                let refresh = { Task { await AppState.shared.refreshRoot() }; (App.settings?.page("storages") as? StoragesPage)?.reload() }
                if relogin && !d["auth"]["modes"].array.isEmpty {
                    let dlg = LoginDialog(storageID: s["id"].int64, driver: nil, config: nil)
                    dlg.onDone = { _, _ in refresh() }
                    dlg.present(in: window)
                } else {
                    let e = StorageEditor(driver: d, storage: s)
                    e.onSaved = { refresh() }
                    e.present(in: window)
                }
            } catch { Dialog.error(error, in: window) }
        }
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
            self.actionsChanged()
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
        dlg.onDone = { [weak self] _, _ in self?.reload(); Task { await AppState.shared.refreshRoot() } }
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
/// 高级字段折叠，帮助文字进「i」气泡（没有说明的字段不显示「i」）。存储编辑与登录步骤（input）共用。
/// 存储编辑时 from_auth 字段（Cookie、令牌、账号名等）一律不画成输入框，由登录流程写入（docs/drivers.md §3.3）；
/// 登录按钮与状态放在登录方式下拉的同一行（docs/desktop.md §6.1.1），驱动只有一种登录方式时单独占一行。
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
    private let controlWidth: CGFloat
    private var loginRow: NSGridRow?
    var onChange: (() -> Void)?

    /// - Parameters:
    ///   - hideFromAuth: 存储编辑为 true（不画 from_auth 字段）；登录步骤里的输入表单为 false（粘贴 Cookie / 令牌就在这里）。
    ///   - login: 登录按钮与状态（key 为登录方式字段；为空串时单独一行「登录」）。
    ///   - vertical: 标签在输入框上方（登录步骤里的输入表单：对话框窄，标签常常较长）。
    init(fields: [JSON], config: JSON = .null, editing: Bool = false, hideFromAuth: Bool = true,
         labelWidth: CGFloat = 130, controlWidth: CGFloat = 300, vertical: Bool = false, login: (key: String, view: NSView)? = nil) {
        self.fields = fields
        self.original = config
        self.editing = editing
        self.controlWidth = controlWidth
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
        let shown = hideFromAuth ? DriverForm.formFields(fields) : fields
        for f in shown {
            let key = f["key"].str
            let (label, control) = make(f, accessory: login?.key == key && !key.isEmpty ? login?.view : nil, vertical: vertical)
            let g = f["advanced"].bool ? advGrid : grid
            rows[key] = g.addRow(with: vertical ? [UI.vstack([label, control], spacing: 5)] : [label, control])
        }
        if let login, login.key.isEmpty || rows[login.key] == nil {
            let l = UI.label(tr("storages.login_row") + (L10n.isZh ? "：" : ":"), color: .secondaryLabelColor)
            l.alignment = .right
            loginRow = grid.addRow(with: [l, login.view])
        }
        for g in [grid, advGrid] where g.numberOfColumns > 1 {
            g.column(at: 0).xPlacement = .trailing
            g.column(at: 0).width = labelWidth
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

    /// 自测：展开高级选项。
    func expandAdvanced() {
        showAdvanced = true
        advToggle.state = .on
        refresh()
    }

    private func make(_ f: JSON, accessory: NSView?, vertical: Bool = false) -> (NSView, NSView) {
        let key = f["key"].str
        let req = f["required"].bool && f["type"].str != "select" ? " *" : ""
        let l = UI.label(bi(f) + req + (vertical ? "" : (L10n.isZh ? "：" : ":")), color: .secondaryLabelColor)
        l.alignment = vertical ? .left : .right
        let help = DriverForm.help(f, english: !L10n.isZh)
        var control: NSView
        let v = values[key] ?? .null
        switch f["type"].str {
        case "bool":
            let c = UI.checkbox("", on: v.bool) { [weak self] on in self?.values[key] = .bool(on); self?.changed() }
            control = c
        case "select":
            let p = UI.popup(f["options"].array.map { ($0["value"].str, bi($0)) }, selected: v.str) { [weak self] val in self?.values[key] = .string(val); self?.changed() }
            if accessory != nil {
                // 登录方式下拉后面还要放登录按钮与状态：限制宽度，过长的选项名截断显示
                (p.cell as? NSPopUpButtonCell)?.lineBreakMode = .byTruncatingTail
                p.widthAnchor.constraint(equalToConstant: 250).isActive = true
            }
            control = p
        case "textarea":
            let tv = NSTextView()
            tv.font = .monospacedSystemFont(ofSize: 11, weight: .regular)
            tv.string = f["secret"].bool ? "" : v.str
            tv.isRichText = false
            tv.isAutomaticQuoteSubstitutionEnabled = false
            tv.isAutomaticDashSubstitutionEnabled = false
            tv.isAutomaticTextReplacementEnabled = false
            let sv = NSScrollView()
            sv.documentView = tv
            sv.hasVerticalScroller = true
            sv.borderType = .bezelBorder
            tv.autoresizingMask = [.width]
            sv.translatesAutoresizingMaskIntoConstraints = false
            sv.widthAnchor.constraint(equalToConstant: controlWidth).isActive = true
            sv.heightAnchor.constraint(equalToConstant: 70).isActive = true
            if !f["placeholder"].str.isEmpty { tv.setAccessibilityPlaceholderValue(f["placeholder"].str) }
            NotificationCenter.default.addObserver(forName: NSText.didChangeNotification, object: tv, queue: .main) { [weak self] _ in
                MainActor.assumeIsolated { self?.values[key] = .string(tv.string) }
            }
            control = sv
        default:
            let secret = f["secret"].bool || f["type"].str == "password"
            let tf: NSTextField = secret ? NSSecureTextField(string: "") : NSTextField(string: v.isNull ? "" : v.str)
            tf.widthAnchor.constraint(equalToConstant: controlWidth).isActive = true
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
        var parts: [NSView] = [control]
        if !help.isEmpty { parts.append(InfoButton(help)) }
        if let a = accessory { parts.append(a) }
        if parts.count > 1 { control = UI.hstack(parts, spacing: accessory == nil ? 4 : 8, align: .centerY) }
        return (l, control)
    }

    private func changed() {
        refresh()
        onChange?()
    }

    /// 自测与程序设置字段值（同用户操作：联动显示并通知）。
    func set(_ key: String, _ value: JSON) {
        values[key] = value
        if let p = controls[key] as? NSPopUpButton { p.select(value: value.str) }
        else if let c = controls[key] as? NSButton { c.state = value.bool ? .on : .off }
        else if let t = controls[key] as? NSTextField { t.stringValue = value.str }
        changed()
    }

    /// 按 show_if 显示 / 隐藏行。
    func refresh() {
        for f in fields {
            guard let r = rows[f["key"].str] else { continue }
            r.isHidden = !DriverForm.visible(f, values: values, fields: fields)
        }
        advGrid.isHidden = !showAdvanced
    }

    /// 单独一行的「登录」是否显示（不需要交互登录的方式下隐藏）。
    func setLoginRowHidden(_ hidden: Bool) { loginRow?.isHidden = hidden }

    func mark(_ errors: [String: DriverForm.FieldError]) {
        for (k, c) in controls {
            let bad = errors[k] != nil
            (c as? NSTextField)?.layer?.borderWidth = 0
            if bad { c.window?.makeFirstResponder(c) }
        }
    }
}

/// 登录状态：未登录 / 已登录：<账号> / 需要重新登录（docs/desktop.md §6.1.1）。
final class LoginStateView: NSStackView {
    enum State: Equatable { case none, loggedIn(String), expired }
    private let dot = NSImageView()
    private let text = UI.label("", size: 12)
    private(set) var state = State.none

    init() {
        super.init(frame: .zero)
        orientation = .horizontal
        spacing = 5
        alignment = .centerY
        dot.image = sym("circle.fill", size: 7)
        alignment = .firstBaseline
        // 账号名可能很长（邮箱、手机号 + 昵称）：最多两行，按字符换行，不截断
        text.cell?.wraps = true
        text.cell?.isScrollable = false
        text.lineBreakMode = .byCharWrapping
        text.maximumNumberOfLines = 3
        text.preferredMaxLayoutWidth = 250
        text.setContentCompressionResistancePriority(.defaultHigh, for: .horizontal)
        text.widthAnchor.constraint(lessThanOrEqualToConstant: 250).isActive = true
        setViews([dot, text], in: .leading)
        set(.none)
    }
    required init?(coder: NSCoder) { fatalError() }

    func set(_ s: State) {
        state = s
        switch s {
        case .none:
            dot.contentTintColor = .tertiaryLabelColor
            text.stringValue = tr("storages.state_none")
            text.textColor = .secondaryLabelColor
        case .loggedIn(let account):
            dot.contentTintColor = .systemGreen
            text.stringValue = account.isEmpty ? tr("storages.state_ok") : tr("storages.state_ok_account", ["account": account])
            text.textColor = .labelColor
        case .expired:
            dot.contentTintColor = .systemOrange
            text.stringValue = tr("files.needs_login")
            text.textColor = .systemOrange
        }
        text.toolTip = text.stringValue
        setAccessibilityLabel(text.stringValue)
    }
}

/// 新建 / 编辑存储。
final class StorageEditor: SheetController {
    private let driver: JSON
    private let storage: JSON?
    private let name = UI.field("", width: nil)
    private(set) var form: DriverFormView!
    private let readOnly = UI.checkbox("", on: false)
    private let hiddenAI = UI.checkbox("", on: false)
    private let disabled = UI.checkbox("", on: false)
    /// 新建时登录完成的会话（保存时作为 auth_session 提交）与它对应的登录方式。
    private var authSession = ""
    private var authMode = ""
    /// 登录结果里的账号显示名（AuthStep.account）。
    private var account = ""
    /// 编辑时本对话框里已经重新登录过。
    private var relogged = false
    /// 编辑时已保存的登录方式。
    private var savedMode = ""
    private let loginButton = NSButton()
    private let loginState = LoginStateView()
    private var loginBox: NSStackView!
    var onSaved: (() -> Void)?
    /// 打开后直接开始登录（侧栏「重新登录」）。
    var autoLogin = false

    init(driver: JSON, storage: JSON?) {
        self.driver = driver
        self.storage = storage
        super.init(title: storage == nil ? tr("storages.add_title", ["driver": bi(driver, "name", "name_en")]) : tr("storages.edit_title", ["name": storage!["name"].str]),
                   ok: tr("common.save"))
        width = 720
    }
    required init?(coder: NSCoder) { fatalError() }

    private var modeField: String { driver["auth"]["mode_field"].str }
    private var hasAuth: Bool { !driver["auth"]["modes"].array.isEmpty }

    override func build() {
        name.widthAnchor.constraint(equalToConstant: 300).isActive = true
        name.stringValue = storage?["name"].str ?? ""
        // 中文驱动名（百度网盘、阿里云盘…）本身就是合法的存储名，直接拿来做示例；英文名常含空格，用通用示例
        let dn = bi(driver, "name", "name_en")
        name.placeholderString = L10n.isZh && DriverForm.validStorageName(dn) ? tr("storages.name_ph_driver", ["name": dn]) : tr("storages.name_ph")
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
        loginButton.bezelStyle = .rounded
        loginButton.imagePosition = .imageLeading
        loginButton.onAction { [weak self] _ in self?.login() }
        // 登录状态放在按钮下面：账号名长时有整列的宽度可以换行，不被截断
        loginBox = UI.vstack([loginButton, loginState], spacing: 5)
        if let s = storage { savedMode = DriverForm.currentMode(driver, DriverForm.initialValues(driver["fields"].array, config: s["config"])) }
        form = DriverFormView(fields: driver["fields"].array, config: storage?["config"] ?? .null, editing: storage != nil,
                              login: hasAuth ? (key: modeField, view: loginBox) : nil)
        form.onChange = { [weak self] in self?.updateAuth() }
        body.addArrangedSubview(form)
        body.addArrangedSubview(UI.separator())
        body.addArrangedSubview(UI.vstack([labeled(readOnly, info: tr("storages.read_only_info")), labeled(hiddenAI, info: tr("storages.hidden_ai_info")), disabled], spacing: 6))
        for v in body.arrangedSubviews where v is NSBox { v.widthAnchor.constraint(equalTo: body.widthAnchor).isActive = true }
        updateAuth()
        onOK = { [weak self] in await self?.save() ?? true }
        if autoLogin && needsAuth && !App.selftest { DispatchQueue.main.async { [weak self] in self?.login() } }
    }

    private var needsAuth: Bool { DriverForm.needsInteractiveAuth(driver, form.values) }
    private var mode: String { DriverForm.currentMode(driver, form.values) }

    private func updateAuth() {
        let needs = needsAuth
        loginBox.isHidden = !needs
        form.setLoginRowHidden(!needs)
        let kind = DriverForm.loginKind(driver, mode: mode)
        loginButton.title = tr("storages.login." + kind.rawValue)
        loginButton.image = sym(Self.symbol(kind), size: 13)
        if storage == nil {
            if !authSession.isEmpty && authMode != mode { authSession = ""; account = "" }
            loginState.set(authSession.isEmpty ? .none : .loggedIn(account))
        } else if relogged {
            loginState.set(.loggedIn(account.isEmpty ? DriverForm.savedAccount(driver, config: storage?["config"] ?? .null) : account))
        } else if mode != savedMode {
            loginState.set(.none)
        } else if ["auth_expired", "needs_login"].contains(storage?["status"].str ?? "") {
            loginState.set(.expired)
        } else {
            loginState.set(.loggedIn(DriverForm.savedAccount(driver, config: storage?["config"] ?? .null)))
        }
    }

    static func symbol(_ k: DriverForm.LoginKind) -> String {
        switch k {
        case .qrcode: return "qrcode"
        case .webview: return "globe"
        case .cookie, .token: return "doc.on.clipboard"
        case .device: return "number.square"
        case .authorize: return "person.badge.key"
        case .none: return "checkmark.circle"
        }
    }

    /// 自测：模拟登录完成（不调用接口）。
    func simulateLogin(account: String) {
        if storage == nil { authSession = "selftest"; authMode = mode } else { relogged = true }
        self.account = account
        updateAuth()
    }

    private func login() {
        if let s = storage {
            // 编辑时改了登录方式或登录前要填的字段：先保存这些改动，登录按已保存的配置进行（登录结果直接写入这个存储）
            let (config, errors) = DriverForm.build(driver["fields"].array, form.values, edit: true, original: s["config"], authorized: true)
            let pre = DriverForm.authPrefill(driver["fields"].array, form.values).object.keys
            let changed = config.object.filter { pre.contains($0.key) }
            if !changed.isEmpty {
                if let k = errors.keys.first(where: { pre.contains($0) }) {
                    let f = driver["fields"].array.first { $0["key"].str == k }
                    showError(tr("storages.field_error." + (errors[k]?.rawValue ?? "required"), ["field": f.map { bi($0) } ?? k]))
                    return
                }
                // 新内核：login/start 直接带上未保存的改动（换了登录方式也不必先保存）；旧内核先保存这些改动再登录
                if DriverForm.hasModeActions(driver) {
                    openLogin(startConfig: .object(changed))
                    return
                }
                Task {
                    do {
                        _ = try await AppState.shared.api.patch("/storages/\(s["id"].int)", ["config": .object(changed)])
                        savedMode = mode
                        openLogin()
                    } catch { showError(errText(error)) }
                }
                return
            }
        }
        openLogin()
    }

    private func openLogin(startConfig: JSON? = nil) {
        errorLabel.isHidden = true
        let cfg = DriverForm.authPrefill(driver["fields"].array, form.values)
        let dlg = LoginDialog(storageID: storage?["id"].int64, driver: storage == nil ? driver["id"].str : nil, config: storage == nil ? cfg : startConfig)
        let m = mode
        dlg.onDone = { [weak self] session, account in
            guard let self else { return }
            if self.storage == nil { self.authSession = session; self.authMode = m } else { self.relogged = true; self.onSaved?() }
            self.account = account
            self.updateAuth()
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
        if needsAuth && ((storage == nil && authSession.isEmpty) || (storage != nil && mode != savedMode && !relogged)) {
            showError(tr("storages.need_login", ["button": loginButton.title]))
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
    /// 登录完成：(会话, 账号显示名 AuthStep.account，可能为空)。
    var onDone: ((String, String) -> Void)?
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
        width = 480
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
                if let id = storageID {
                    // 编辑时表单里尚未保存的改动（例如换了登录方式）随 login/start 一起提交
                    if let c = config, !c.object.isEmpty { r = try await api.post("/storages/\(id)/login/start", ["config": c], timeout: 60) }
                    else { r = try await api.post("/storages/\(id)/login/start", timeout: 60) }
                }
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
            onDone?(session, s["account"].str)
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
                let f = DriverFormView(fields: step["fields"].array, hideFromAuth: false, controlWidth: 396, vertical: true)
                inputForm = f
                if let m = step["message"].string, !m.isEmpty { views.append(msg(m)) }
                // OAuth 授权码等：先在系统浏览器里打开授权页，再把结果粘贴到下面（docs/desktop.md §6.2）
                if let u = step["url"].string, let url = URL(string: u), ["http", "https"].contains(url.scheme ?? "") {
                    views.append(UI.button(tr("storages.open_auth_page"), symbol: "arrow.up.right.square") { NSWorkspace.shared.open(url) })
                }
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
