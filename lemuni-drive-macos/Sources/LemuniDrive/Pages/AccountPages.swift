import AppKit
import LemuniDriveKit

/// 账号与授权（对照 Web admin/UsersView）：新建、停用、重置密码 / 两步验证、解锁、按存储授权（read / write / delete / manage + 子目录）。
final class UsersPage: Page {
    private var table: DataTable!

    init() { super.init("users") }
    required init?(coder: NSCoder) { fatalError() }

    override var actions: [NSView] {
        [UI.iconButton("person.badge.plus", tip: tr("users.add")) { [weak self] in self?.add() },
         UI.iconButton("arrow.clockwise", tip: tr("common.refresh")) { [weak self] in self?.reload() }]
    }

    override func build() {
        table = DataTable([
            Column(id: "username", title: tr("users.col_username"), width: 150, text: { $0["username"].str },
                   icon: { u in sym(u["is_admin"].bool ? "person.crop.circle.badge.checkmark" : "person.crop.circle", size: 14) }, sort: { .s($0["username"].str) }),
            Column(id: "display", title: tr("users.col_display"), width: 140, secondary: true, text: { $0["display_name"].str }),
            Column(id: "role", title: tr("users.col_role"), width: 90, secondary: true, text: { $0["is_admin"].bool ? tr("users.admin") : tr("users.member") }),
            Column(id: "totp", title: tr("users.col_totp"), width: 90, secondary: true, text: { $0["totp_enabled"].bool ? tr("users.totp_on") : tr("users.totp_off") },
                   tint: { $0["totp_enabled"].bool ? nil : .systemOrange }),
            Column(id: "state", title: tr("transfers.col_state"), width: 110, view: { u in
                if u["disabled"].bool { return UI.status(tr("users.disabled"), color: .systemGray) }
                if u["locked"].bool || u["locked_until"].date.map({ $0 > Date() }) == true { return UI.status(tr("users.locked"), color: .systemRed) }
                return UI.status(tr("users.active"), color: .systemGreen)
            }),
            Column(id: "last", title: tr("users.col_last"), width: 150, secondary: true, text: { Fmt.date(($0["last_login_at"].isNull ? $0["last_login"] : $0["last_login_at"]).date) }),
        ], rowHeight: 28)
        table.onDoubleClick = { [weak self] u in self?.grants(u) }
        table.menuFor = { [weak self] sel in
            guard let self, let u = sel.first else { return nil }
            let m = NSMenu()
            m.addItem(NSMenuItem(tr("users.grants"), symbol: "lock.shield") { self.grants(u) })
            m.addItem(NSMenuItem(u["disabled"].bool ? tr("users.enable") : tr("users.disable"), symbol: "person.crop.circle.badge.xmark") {
                self.run { _ = try await self.api.patch("/admin/users/\(u["id"].int)", ["disabled": JSON(!u["disabled"].bool)]) }
            })
            m.addItem(NSMenuItem(tr("users.reset_password"), symbol: "key") { self.resetPassword(u) })
            m.addItem(NSMenuItem(tr("users.reset_totp"), symbol: "lock.rotation") { self.confirmThen(tr("users.reset_totp_confirm"), "/admin/users/\(u["id"].int)/reset-totp") })
            m.addItem(NSMenuItem(tr("users.unlock"), symbol: "lock.open") { self.run { _ = try await self.api.post("/admin/users/\(u["id"].int)/unlock") } })
            m.addItem(.separator())
            m.addItem(NSMenuItem(tr("common.delete"), symbol: "trash") {
                Task {
                    guard await Dialog.confirm(tr("users.delete_title", ["name": u["username"].str]), ok: tr("common.delete"), danger: true, in: self.window) else { return }
                    self.run { _ = try await self.api.delete("/admin/users/\(u["id"].int)") }
                }
            })
            return m
        }
        tableLayout(table, header: UI.hstack([UI.secondary(tr("users.hint"), size: 12), InfoButton(tr("users.info")), UI.spacer()]))
    }

    override func reload() {
        load { [weak self] in
            guard let self else { return }
            let r = try await self.api.get("/admin/users")
            self.table.setRows(r.items)
            self.showEmpty(r.items, symbol: "person.2", text: tr("users.empty"), detail: tr("users.empty_detail"),
                           action: (tr("users.add"), { [weak self] in self?.add() }))
        }
    }

    private func add() {
        let s = UserEditor()
        s.onSaved = { [weak self] in self?.reload() }
        s.present(in: window)
    }

    private func grants(_ u: JSON) {
        let s = GrantsSheet(title: tr("users.grants_title", ["name": u["username"].str]), load: {
            try await AppState.shared.api.get("/admin/users/\(u["id"].int)/grants").items
        }, save: { items in
            _ = try await AppState.shared.api.put("/admin/users/\(u["id"].int)/grants", ["items": .array(items)])
        })
        s.present(in: window)
    }

    private func resetPassword(_ u: JSON) {
        Task {
            guard let p = await Dialog.prompt(tr("users.reset_password"), tr("users.password_rule"), ok: tr("common.save"), secure: true, in: window), !p.isEmpty else { return }
            run { _ = try await self.api.post("/admin/users/\(u["id"].int)/reset-password", ["password": JSON(p)]) }
        }
    }

    private func confirmThen(_ msg: String, _ path: String) {
        Task {
            guard await Dialog.confirm(msg, ok: tr("common.ok"), in: window) else { return }
            run { _ = try await self.api.post(path) }
        }
    }
}

final class UserEditor: SheetController {
    private let username = UI.field()
    private let display = UI.field()
    private let password = UI.secure()
    private let admin = UI.checkbox("", on: false)
    private let canAdd = UI.checkbox("", on: true)
    var onSaved: (() -> Void)?

    init() { super.init(title: tr("users.add"), ok: tr("common.create")) }
    required init?(coder: NSCoder) { fatalError() }

    override func build() {
        admin.title = tr("users.make_admin")
        canAdd.title = tr("users.can_add_storage")
        body.addArrangedSubview(UI.form([
            (tr("users.col_username"), username), (tr("users.col_display"), display),
            (tr("remotes.password"), labeled(password, info: tr("users.password_rule"))), ("", admin), ("", canAdd),
        ], labelWidth: 100))
        onOK = { [weak self] in
            guard let self else { return true }
            do {
                _ = try await AppState.shared.api.post("/admin/users", ["username": JSON(self.username.stringValue), "display_name": JSON(self.display.stringValue),
                                                                        "password": JSON(self.password.stringValue), "is_admin": JSON(self.admin.state == .on),
                                                                        "can_add_storage": JSON(self.canAdd.state == .on)])
                self.onSaved?()
                return true
            } catch { self.showError(errText(error)); return false }
        }
    }
}

/// 授权编辑（账号授权、令牌的存储授权、本机默认 AI 权限共用）：路径 + 权限，多行。
final class GrantsSheet: SheetController {
    private let loader: () async throws -> [JSON]
    private let saver: ([JSON]) async throws -> Void
    private let rowsStack = NSStackView()
    private var rows: [(NSTextField, NSPopUpButton, NSView)] = []
    let perms = ["read", "write", "delete", "manage"]

    init(title: String, load: @escaping () async throws -> [JSON], save: @escaping ([JSON]) async throws -> Void) {
        loader = load
        saver = save
        super.init(title: title, ok: tr("common.save"))
        width = 520
    }
    required init?(coder: NSCoder) { fatalError() }

    override func build() {
        rowsStack.orientation = .vertical
        rowsStack.alignment = .leading
        rowsStack.spacing = 6
        body.addArrangedSubview(labeled(UI.secondary(tr("grants.hint"), size: 12), info: tr("grants.info")))
        body.addArrangedSubview(rowsStack)
        body.addArrangedSubview(UI.button(tr("grants.add"), symbol: "plus") { [weak self] in self?.addRow(path: "/", perm: "read") })
        onOK = { [weak self] in
            guard let self else { return true }
            let items: [JSON] = self.rows.map { ["path": JSON($0.0.stringValue.trimmingCharacters(in: .whitespaces)), "perm": JSON($0.1.selectedValue)] }
                .filter { $0["path"].str.hasPrefix("/") }
            do { try await self.saver(items); return true } catch { self.showError(errText(error)); return false }
        }
        Task {
            do { for g in try await loader() { addRow(path: g["path"].str, perm: Self.permName(g["perm"])) } } catch { showError(errText(error)) }
        }
    }

    static func permName(_ j: JSON) -> String {
        if case .number(let n) = j { return ["none", "read", "write", "delete", "manage"][max(0, min(4, Int(n)))] }
        return j.str
    }

    /// 当前各行（路径以 / 开头的才算）。
    func items() -> [JSON] {
        rows.map { ["path": JSON($0.0.stringValue.trimmingCharacters(in: .whitespaces)), "perm": JSON($0.1.selectedValue)] as JSON }
            .filter { $0["path"].str.hasPrefix("/") }
    }

    func addRow(path: String, perm: String) {
        let f = UI.field(path, width: 280)
        let p = UI.popup(perms.map { ($0, tr("perm." + $0)) }, selected: perm)
        var holder: NSView!
        let del = UI.button("", symbol: "minus.circle", style: .inline) { [weak self] in
            guard let self, let i = self.rows.firstIndex(where: { $0.2 === holder }) else { return }
            self.rows[i].2.removeFromSuperview()
            self.rows.remove(at: i)
        }
        del.isBordered = false
        let pick = UI.button("", symbol: "folder", style: .inline) { [weak self] in
            let pk = RemotePicker(title: tr("picker.choose_folder"), start: f.stringValue, ok: tr("common.choose"), allowRoot: true)
            pk.onPick = { f.stringValue = $0 }
            pk.present(in: self?.view.window)
        }
        pick.isBordered = false
        holder = UI.hstack([f, pick, p, del])
        rows.append((f, p, holder))
        rowsStack.addArrangedSubview(holder)
    }
}

/// 个人与 MCP 令牌（对照 Web views/me）：令牌新建（只显示一次）、授权范围、吊销；AI 客户端接入配置一键复制。
/// 网络账号另有改密码、恢复码、登录设备（本机所有者不需要密码）。
final class TokensPage: Page {
    private var table: DataTable!
    private var sessions: DataTable!
    private let accountBox = NSStackView()

    init() { super.init("tokens") }
    required init?(coder: NSCoder) { fatalError() }

    override var actions: [NSView] {
        [UI.iconButton("plus", tip: tr("tokens.add")) { [weak self] in self?.add() },
         UI.iconButton("arrow.clockwise", tip: tr("common.refresh")) { [weak self] in self?.reload() }]
    }

    override func build() {
        table = DataTable([
            Column(id: "name", title: tr("tokens.col_name"), width: 170, text: { $0["name"].str }, icon: { _ in sym("key", size: 13) }, sort: { .s($0["name"].str) }),
            Column(id: "prefix", title: tr("tokens.col_prefix"), width: 110, mono: true, secondary: true, text: { $0["token_hint"].string ?? $0["prefix"].str }),
            Column(id: "scope", title: tr("tokens.col_scope"), width: 220, secondary: true, text: { Self.scopeText($0["scope"]) }),
            Column(id: "expires", title: tr("tokens.col_expires"), width: 140, secondary: true,
                   text: { ($0["expires"].isNull ? $0["expires_at"] : $0["expires"]).date.map { Fmt.date($0) } ?? tr("tokens.never") },
                   tint: { $0["expired"].bool ? .systemRed : nil }),
            Column(id: "used", title: tr("tokens.col_used"), width: 150, secondary: true,
                   text: { t in t["last_used"].date.map { Fmt.date($0) + (t["last_used_ip"].string.map { " · " + $0 } ?? "") } ?? tr("tokens.unused") }),
        ])
        table.onDelete = { [weak self] sel in if let t = sel.first { self?.revoke(t) } }
        table.menuFor = { [weak self] sel in
            guard let self, let t = sel.first else { return nil }
            let m = NSMenu()
            m.addItem(NSMenuItem(tr("tokens.edit_scope"), symbol: "lock.shield") { self.editScope(t) })
            m.addItem(NSMenuItem(tr("tokens.snippets"), symbol: "chevron.left.forwardslash.chevron.right") { TokenCreatedSheet(token: "", item: t).present(in: self.window) })
            m.addItem(.separator())
            m.addItem(NSMenuItem(tr("tokens.revoke"), symbol: "xmark.circle") { self.revoke(t) })
            return m
        }
        sessions = DataTable([
            Column(id: "client", title: tr("me.col_client"), width: 200, text: { ($0["client"].string ?? $0["kind"].str) + ($0["current"].bool ? " · " + tr("me.current") : "") }),
            Column(id: "ip", title: "IP", width: 120, mono: true, secondary: true, text: { $0["ip"].str }),
            Column(id: "seen", title: tr("me.col_seen"), width: 160, secondary: true, text: { Fmt.date(($0["last_seen"].isNull ? $0["created"] : $0["last_seen"]).date) }),
        ])
        sessions.menuFor = { [weak self] sel in
            guard let self, let s = sel.first else { return nil }
            let m = NSMenu()
            m.addItem(NSMenuItem(tr("me.revoke_session"), symbol: "xmark.circle") { self.run { _ = try await self.api.delete("/me/sessions/\(LemuniClient.encode(s["id"].str))") } })
            return m
        }
        sessions.scroll.heightAnchor.constraint(equalToConstant: 130).isActive = true
        accountBox.orientation = .vertical
        accountBox.alignment = .leading
        accountBox.spacing = 8
        let header = UI.hstack([UI.label(tr("tokens.title"), size: 13, weight: .semibold), InfoButton(tr("tokens.info")), UI.spacer(),
                                UI.button(tr("tokens.add"), symbol: "plus") { [weak self] in self?.add() }])
        tableLayout(table, header: header, footer: accountBox)
    }

    static func scopeText(_ s: JSON) -> String {
        var parts = s["storages"].array.map { "\($0["path"].str) \(tr("perm." + GrantsSheet.permName($0["perm"])))" }
        if s["manage"].bool { parts.append(tr("tokens.scope_manage")) }
        if s["purge"].bool { parts.append(tr("tokens.scope_purge")) }
        if !s["host_paths"].array.isEmpty { parts.append(tr("tokens.host_paths", ["n": s["host_paths"].array.count])) }
        return parts.isEmpty ? tr("tokens.no_access") : parts.joined(separator: ", ")
    }

    override func reload() {
        load { [weak self] in
            guard let self else { return }
            let r = try await self.api.get("/me/tokens")
            self.table.setRows(r.items)
            self.showEmpty(r.items, symbol: "key", text: tr("tokens.empty"), detail: tr("tokens.empty_detail"), action: (tr("tokens.add"), { [weak self] in self?.add() }))
            let me = (try? await self.api.get("/me")) ?? .null
            await self.fillAccount(me)
        }
    }

    private func fillAccount(_ me: JSON) async {
        accountBox.arrangedSubviews.forEach { $0.removeFromSuperview() }
        let head = UI.hstack([UI.label(tr("me.title"), size: 13, weight: .semibold), UI.spacer()])
        accountBox.addArrangedSubview(head)
        head.widthAnchor.constraint(equalTo: accountBox.widthAnchor).isActive = true
        if me["local_owner"].bool {
            accountBox.addArrangedSubview(labeled(UI.secondary(tr("me.local_owner"), size: 12), info: tr("me.local_owner_info")))
            return
        }
        let name = me["display_name"].string.flatMap { $0.isEmpty ? nil : $0 } ?? me["username"].str
        accountBox.addArrangedSubview(UI.hstack([
            UI.label(name + "  (" + me["username"].str + ")", size: 12),
            UI.secondary(me["totp_enabled"].bool ? tr("me.totp_on", ["n": me["recovery_left"].int]) : tr("users.totp_off"), size: 12),
            UI.spacer(),
            UI.button(tr("me.change_password")) { [weak self] in self?.changePassword() },
            UI.button(tr("me.recovery_codes")) { [weak self] in self?.regenerateCodes() },
        ]))
        accountBox.addArrangedSubview(UI.secondary(tr("me.sessions"), size: 12))
        accountBox.addArrangedSubview(sessions.scroll)
        sessions.scroll.widthAnchor.constraint(equalTo: accountBox.widthAnchor).isActive = true
        sessions.setRows((try? await api.get("/me/sessions"))?.items ?? [])
    }

    func add() {
        let s = TokenEditor(token: nil)
        s.onSaved = { [weak self] in self?.reload() }
        s.present(in: window)
    }

    private func editScope(_ t: JSON) {
        let s = TokenEditor(token: t)
        s.onSaved = { [weak self] in self?.reload() }
        s.present(in: window)
    }

    private func revoke(_ t: JSON) {
        Task {
            guard await Dialog.confirm(tr("tokens.revoke_title", ["name": t["name"].str]), tr("tokens.revoke_detail"), ok: tr("tokens.revoke"), danger: true, in: window) else { return }
            run { _ = try await self.api.delete("/me/tokens/\(t["id"].int)") }
        }
    }

    private func changePassword() {
        let s = PasswordSheet()
        s.present(in: window)
    }

    private func regenerateCodes() {
        Task {
            guard await Dialog.confirm(tr("me.recovery_codes"), tr("me.recovery_confirm"), ok: tr("me.regenerate"), in: window) else { return }
            do {
                let r = try await api.post("/me/recovery-codes")
                RecoveryCodesSheet(codes: r["recovery_codes"].stringArray).present(in: window)
            } catch { Dialog.error(error, in: window) }
        }
    }
}

/// 新建令牌 / 修改授权范围。
final class TokenEditor: SheetController {
    private let token: JSON?
    private let name = UI.field()
    private let note = UI.field()
    private let expiry = UI.popup([("30", ""), ("90", ""), ("365", ""), ("never", "")], selected: "90")
    private let manage = UI.checkbox("", on: false)
    private let purge = UI.checkbox("", on: false)
    private var grants: GrantsSheet!
    var onSaved: (() -> Void)?

    init(token: JSON?) {
        self.token = token
        super.init(title: token == nil ? tr("tokens.add") : tr("tokens.edit_scope"), ok: token == nil ? tr("common.create") : tr("common.save"))
        width = 560
    }
    required init?(coder: NSCoder) { fatalError() }

    override func build() {
        for (i, k) in ["tokens.exp_30", "tokens.exp_90", "tokens.exp_365", "tokens.never"].enumerated() { expiry.item(at: i)?.title = tr(k) }
        manage.title = tr("tokens.manage")
        purge.title = tr("tokens.purge")
        name.stringValue = token?["name"].str ?? "Claude Code"
        note.stringValue = token?["note"].str ?? ""
        let scope = token?["scope"] ?? ["storages": [["path": "/", "perm": "write"]]]
        manage.state = scope["manage"].bool ? .on : .off
        purge.state = scope["purge"].bool ? .on : .off
        var rows: [(String, NSView)] = [(tr("tokens.col_name"), name), (tr("tokens.note"), note)]
        if token == nil { rows.append((tr("tokens.col_expires"), expiry)) }
        rows.append(("", labeled(manage, info: tr("tokens.manage_info"))))
        rows.append(("", labeled(purge, info: tr("tokens.purge_info"))))
        body.addArrangedSubview(UI.form(rows, labelWidth: 90))
        body.addArrangedSubview(UI.label(tr("tokens.storages"), size: 12, weight: .medium))
        // 复用授权编辑的行（不作为独立 sheet 显示）
        grants = GrantsSheet(title: "", load: { scope["storages"].array }, save: { _ in })
        _ = grants.view
        grants.okButton.isHidden = true
        grants.cancelButton.isHidden = true
        let gv = grants.body
        gv.removeFromSuperview()
        body.addArrangedSubview(gv)
        onOK = { [weak self] in await self?.save() ?? true }
    }

    private func save() async -> Bool {
        let storages = grants.items()
        let scope: JSON = ["storages": .array(storages), "host_paths": token?["scope"]["host_paths"] ?? [], "manage": JSON(manage.state == .on), "purge": JSON(purge.state == .on)]
        do {
            let api = AppState.shared.api
            if let t = token {
                _ = try await api.patch("/me/tokens/\(t["id"].int)", ["name": JSON(name.stringValue), "note": JSON(note.stringValue), "scope": scope])
                onSaved?()
                return true
            }
            var b: JSON = ["name": JSON(name.stringValue), "note": JSON(note.stringValue), "scope": scope]
            if expiry.selectedValue == "never" { b["never_expire"] = true } else {
                b["expires_at"] = JSON(JSONDate.format(Date().addingTimeInterval(Double(Int(expiry.selectedValue) ?? 90) * 86400)))
            }
            let r = try await api.post("/me/tokens", b)
            onSaved?()
            let w = view.window?.sheetParent
            DispatchQueue.main.async { TokenCreatedSheet(token: r["token"].str, item: r["item"]).present(in: w) }
            return true
        } catch {
            showError(errText(error))
            return false
        }
    }
}

/// 令牌创建结果（只显示一次）+ AI 客户端接入配置片段（Claude Code、Cursor、Codex、Claude Desktop、VS Code），一键复制。
final class TokenCreatedSheet: SheetController {
    private let token: String
    private let item: JSON
    private let mode = NSSegmentedControl(labels: ["", ""], trackingMode: .selectOne, target: nil, action: nil)
    private let client = NSSegmentedControl(labels: [], trackingMode: .selectOne, target: nil, action: nil)
    private let whereLabel = UI.secondary("", size: 11.5)
    private let code = CodeBlock("", height: 150)
    private var snippets: [MCPSnippet] = []

    init(token: String, item: JSON) {
        self.token = token
        self.item = item
        super.init(title: token.isEmpty ? tr("tokens.snippets") : tr("tokens.created_title"), ok: tr("common.done"))
        width = 620
        cancelButton.isHidden = true
    }
    required init?(coder: NSCoder) { fatalError() }

    override func build() {
        if !token.isEmpty {
            let warn = UI.hstack([NSImageView(image: sym("exclamationmark.triangle.fill", size: 13) ?? NSImage()), UI.label(tr("tokens.once"), size: 12, weight: .medium)])
            (warn.arrangedSubviews.first as? NSImageView)?.contentTintColor = .systemOrange
            body.addArrangedSubview(warn)
            let t = CodeBlock(token, height: 34)
            body.addArrangedSubview(t)
            t.widthAnchor.constraint(equalTo: body.widthAnchor).isActive = true
        }
        mode.setLabel(tr("tokens.mode_local"), forSegment: 0)
        mode.setLabel(tr("tokens.mode_remote"), forSegment: 1)
        mode.selectedSegment = 0
        let srv = AppState.shared.server
        mode.setEnabled(srv["running"].bool || !(srv["public_url"].string ?? "").isEmpty, forSegment: 1)
        mode.onAction { [weak self] _ in self?.regen() }
        client.onAction { [weak self] _ in self?.show() }
        body.addArrangedSubview(UI.hstack([UI.label(tr("tokens.connect"), size: 12, weight: .medium), mode, InfoButton(tr("tokens.connect_info")), UI.spacer()]))
        body.addArrangedSubview(client)
        body.addArrangedSubview(whereLabel)
        body.addArrangedSubview(code)
        code.widthAnchor.constraint(equalTo: body.widthAnchor).isActive = true
        regen()
    }

    private func regen() {
        let st = AppState.shared
        let tok = token.isEmpty ? "<" + tr("tokens.placeholder") + ">" : token
        if mode.selectedSegment == 1 {
            snippets = MCPSnippets.make(exe: "", token: tok, url: StatusItemController.serverURL(st.server).trimmingCharacters(in: CharacterSet(charactersIn: "/")) + "/mcp")
        } else {
            // 本机 stdio：命令行工具装过时用软链，否则直接写包里的内核路径
            let exe = CLITool.installedPath() ?? st.corePath ?? "lemuni-drive"
            let defaultDir = DaemonPaths.dataDir(env: [:])
            snippets = MCPSnippets.make(exe: exe, dataDir: st.dataDir == defaultDir ? nil : st.dataDir, token: tok)
        }
        client.segmentCount = snippets.count
        for (i, s) in snippets.enumerated() { client.setLabel(s.client, forSegment: i); client.setWidth(0, forSegment: i) }
        client.selectedSegment = 0
        show()
    }

    private func show() {
        let i = max(0, client.selectedSegment)
        guard i < snippets.count else { return }
        let s = snippets[i]
        whereLabel.stringValue = (L10n.isZh ? s.whereZh : s.whereEn)
        code.text = s.text
    }
}

final class PasswordSheet: SheetController {
    private let current = UI.secure()
    private let new1 = UI.secure()
    private let new2 = UI.secure()

    init() { super.init(title: tr("me.change_password"), ok: tr("common.save")) }
    required init?(coder: NSCoder) { fatalError() }

    override func build() {
        body.addArrangedSubview(UI.form([(tr("me.current_password"), current), (tr("me.new_password"), labeled(new1, info: tr("users.password_rule"))),
                                         (tr("me.repeat_password"), new2)], labelWidth: 110))
        onOK = { [weak self] in
            guard let self else { return true }
            guard self.new1.stringValue == self.new2.stringValue else { self.showError(tr("me.password_mismatch")); return false }
            do {
                _ = try await AppState.shared.api.patch("/me", ["current_password": JSON(self.current.stringValue), "new_password": JSON(self.new1.stringValue)])
                return true
            } catch { self.showError(errText(error)); return false }
        }
    }
}

final class RecoveryCodesSheet: SheetController {
    private let codes: [String]
    init(codes: [String]) {
        self.codes = codes
        super.init(title: tr("me.recovery_codes"), ok: tr("common.done"))
        cancelButton.isHidden = true
    }
    required init?(coder: NSCoder) { fatalError() }
    override func build() {
        body.addArrangedSubview(UI.label(tr("setup.codes_hint"), size: 12, color: .secondaryLabelColor, wrap: true))
        let c = CodeBlock(codes.joined(separator: "\n"), height: 130)
        body.addArrangedSubview(c)
        c.widthAnchor.constraint(equalTo: body.widthAnchor).isActive = true
    }
}

/// 审计（对照 Web admin/AuditView）：检索、筛选、导出 CSV（防公式注入由内核做）。
final class AuditPage: Page {
    private var table: DataTable!
    private let text = NSSearchField()
    private let source = UI.popup([("", ""), ("local", "local"), ("web", "web"), ("client", "client"), ("mcp", "mcp"), ("job", "job")])
    private let result = UI.popup([("", ""), ("ok", ""), ("failed", "")])
    private var cursor: String?
    private var rows: [JSON] = []
    private let more = NSButton()

    init() { super.init("audit") }
    required init?(coder: NSCoder) { fatalError() }

    override var actions: [NSView] {
        [UI.iconButton("square.and.arrow.down", tip: tr("audit.export")) { [weak self] in self?.export() },
         UI.iconButton("arrow.clockwise", tip: tr("common.refresh")) { [weak self] in self?.reload() }]
    }

    override func build() {
        source.item(at: 0)?.title = tr("audit.all_sources")
        result.item(at: 0)?.title = tr("audit.all_results"); result.item(at: 1)?.title = tr("audit.ok"); result.item(at: 2)?.title = tr("audit.failed")
        text.placeholderString = tr("audit.search_ph")
        text.sendsWholeSearchString = true
        text.widthAnchor.constraint(equalToConstant: 240).isActive = true
        text.onAction { [weak self] _ in self?.reload() }
        source.onAction { [weak self] _ in self?.reload() }
        result.onAction { [weak self] _ in self?.reload() }
        table = DataTable([
            Column(id: "time", title: tr("audit.col_time"), width: 150, secondary: true, text: { Fmt.date(($0["time"].isNull ? $0["at"] : $0["time"]).date) }),
            Column(id: "user", title: tr("audit.col_user"), width: 100, text: { $0["user"].string ?? $0["username"].str }),
            Column(id: "source", title: tr("audit.col_source"), width: 70, secondary: true, text: { $0["source"].str }),
            Column(id: "action", title: tr("audit.col_action"), width: 130, mono: true, text: { $0["action"].str }),
            Column(id: "path", title: tr("audit.col_path"), width: 260, secondary: true,
                   text: { a in a["path"].str + (a["path2"].string.map { "  →  " + $0 } ?? "") }),
            Column(id: "result", title: tr("audit.col_result"), width: 80,
                   text: { $0["ok"].bool || $0["result"].str == "ok" ? tr("audit.ok") : tr("audit.failed") },
                   tint: { $0["ok"].bool || $0["result"].str == "ok" ? .secondaryLabelColor : .systemRed }),
            Column(id: "ip", title: "IP", width: 110, mono: true, secondary: true, text: { $0["ip"].str }),
        ])
        table.menuFor = { sel in
            guard let a = sel.first else { return nil }
            let m = NSMenu()
            m.addItem(NSMenuItem(tr("audit.copy_detail"), symbol: "doc.on.doc") { Clipboard.copy(a.text(pretty: true)) })
            if let e = a["error"].string, !e.isEmpty { m.addItem(NSMenuItem(e, enabled: false) {}) }
            return m
        }
        more.title = tr("audit.more")
        more.bezelStyle = .rounded
        more.controlSize = .small
        more.onAction { [weak self] _ in self?.loadMore() }
        tableLayout(table, header: UI.hstack([text, source, result, UI.spacer(), more]))
    }

    private var query: [String: String?] {
        ["q": text.stringValue.isEmpty ? nil : text.stringValue, "source": source.selectedValue.isEmpty ? nil : source.selectedValue,
         "result": result.selectedValue.isEmpty ? nil : result.selectedValue, "limit": "200"]
    }

    override func reload() {
        load { [weak self] in
            guard let self else { return }
            let r = try await self.api.get("/admin/audit", self.query)
            self.rows = r.items
            self.cursor = r["next_cursor"].string.flatMap { $0.isEmpty ? nil : $0 }
            self.more.isHidden = self.cursor == nil
            self.table.setRows(self.rows, keepSelection: false)
            self.showEmpty(self.rows, symbol: "list.bullet.rectangle", text: tr("audit.empty"))
        }
    }

    private func loadMore() {
        guard let c = cursor else { return }
        run({
            var q = self.query
            q["cursor"] = c
            let r = try await self.api.get("/admin/audit", q)
            self.rows += r.items
            self.cursor = r["next_cursor"].string.flatMap { $0.isEmpty ? nil : $0 }
            self.more.isHidden = self.cursor == nil
            self.table.setRows(self.rows)
        }, refresh: false)
    }

    /// 导出 CSV：流式写到用户选的文件。
    private func export() {
        guard let w = window, !Dialog.suppressed else { return }
        let p = NSSavePanel()
        p.nameFieldStringValue = "lemuni-drive-audit.csv"
        p.allowedContentTypes = [.commaSeparatedText]
        p.beginSheetModal(for: w) { [weak self] r in
            guard r == .OK, let url = p.url, let self else { return }
            let target = self.api.target("/admin/audit/export.csv", self.query.filter { $0.key != "limit" })
            let client = self.api
            Task { @MainActor in
                do {
                    FileManager.default.createFile(atPath: url.path, contents: nil)
                    let fh = try FileHandle(forWritingTo: url)
                    defer { try? fh.close() }
                    nonisolated(unsafe) var errBody = Data()
                    nonisolated(unsafe) var ok = true
                    let head = try await client.stream("GET", target, headers: [("Accept", "text/csv")], timeout: 300, onHead: { h in ok = (200..<300).contains(h.status) }) { chunk in
                        if ok { try fh.write(contentsOf: chunk) } else { errBody.append(chunk) }
                        return true
                    }
                    if !ok { _ = try LemuniClient.decodePublic(head, errBody) }
                    NSWorkspace.shared.activateFileViewerSelecting([url])
                } catch { Dialog.error(error, in: self.window) }
            }
        }
    }
}

extension LemuniClient {
    static func decodePublic(_ head: HTTPResponseHead, _ data: Data) throws -> JSON {
        let j = (try? JSON.parse(data)) ?? .null
        if (200..<300).contains(head.status) { return j }
        throw APIError(status: head.status, code: j["error"]["code"].str, message: j["error"]["message"].str, detail: j["error"]["detail"])
    }
}

import UniformTypeIdentifiers
