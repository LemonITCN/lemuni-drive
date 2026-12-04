import AppKit
import LemuniDriveKit
import ServiceManagement

/// 设置（对照 Web SettingsView）：通用（客户端自己的：语言、关窗行为、登录时打开、后台服务开机自启、命令行工具）、
/// 内核设置（回收站天数、时区、本机目录白名单、本机默认 AI 权限、自动升级等）、对外服务（开关、监听 / 反向代理、初始化向导）。
final class SettingsPage: Page {
    private let tabs = NSSegmentedControl(labels: ["", "", ""], trackingMode: .selectOne, target: nil, action: nil)
    private let host = NSView()
    private var current = "general"
    private var settings: JSON = .null
    private var server: JSON = .null

    init() { super.init("settings") }
    required init?(coder: NSCoder) { fatalError() }

    override func build() {
        let ids = ["general", "core", "server"]
        for (i, k) in ids.enumerated() { tabs.setLabel(tr("settings.tab." + k), forSegment: i) }
        tabs.selectedSegment = 0
        tabs.onAction { [weak self] _ in self?.select(tab: ids[max(0, self?.tabs.selectedSegment ?? 0)]) }
        let top = NSView()
        tabs.translatesAutoresizingMaskIntoConstraints = false
        top.addSubview(tabs)
        NSLayoutConstraint.activate([tabs.centerXAnchor.constraint(equalTo: top.centerXAnchor), tabs.topAnchor.constraint(equalTo: top.topAnchor, constant: 12),
                                     tabs.bottomAnchor.constraint(equalTo: top.bottomAnchor, constant: -6)])
        let stack = UI.vstack([top, host], spacing: 0)
        for v in [top, host] { v.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true }
        host.setContentHuggingPriority(.init(1), for: .vertical)
        UI.pin(stack, in: view)
    }

    func select(tab: String) {
        current = tab
        tabs.selectedSegment = ["general", "core", "server"].firstIndex(of: tab) ?? 0
        if loaded { render() }
    }

    override func reload() {
        load { [weak self] in
            guard let self else { return }
            async let s = self.api.get("/settings")
            async let v = self.api.get("/server")
            self.settings = try await s
            self.server = try await v
            if !AppState.shared.isManaging { AppState.shared.server = self.server }
            self.render()
        }
    }

    private func render() {
        host.subviews.forEach { $0.removeFromSuperview() }
        let content: NSView
        switch current {
        case "core": content = coreTab()
        case "server": content = serverTab()
        default: content = generalTab()
        }
        UI.pin(UI.scroll(content, inset: 28), in: host)
    }

    private func section(_ title: String, _ rows: [(String, NSView)]) -> NSView {
        let g = UI.form(rows, labelWidth: 190)
        let t = UI.label(title, size: 13, weight: .semibold)
        return UI.vstack([t, g], spacing: 10)
    }

    // MARK: 通用（客户端自己的设置）

    private func generalTab() -> NSView {
        let lang = UI.popup([("system", tr("settings.lang_system")), ("zh-CN", "简体中文"), ("en", "English")], selected: Prefs.lang) { v in
            Prefs.lang = v
            Dialog.alert(tr("settings.lang_restart"), style: .informational)
        }
        let close = UI.popup([("menubar", tr("settings.close_menubar")), ("dock", tr("settings.close_dock")), ("quit", tr("settings.close_quit"))],
                             selected: Prefs.closeAction) { v in Prefs.closeAction = v; App.delegate?.statusItem?.refresh() }
        let status = UI.checkbox(tr("settings.status_item"), on: Prefs.showStatusItem) { on in Prefs.showStatusItem = on; App.delegate?.statusItem?.refresh() }
        let login = UI.checkbox(tr("settings.open_at_login"), on: LoginItem.enabled) { on in
            do { try LoginItem.set(on) } catch { Dialog.error(error) }
        }
        let service = UI.checkbox(tr("settings.daemon_autostart"), on: false)
        service.isEnabled = AppState.shared.corePath != nil && !AppState.shared.isManaging
        service.onAction { [weak self] _ in self?.toggleService(service.state == .on, service) }
        Task {
            guard let core = AppState.shared.corePath else { return }
            let (code, out) = await DaemonControl.run(core: core, args: ["service", "status"], dataDir: AppState.shared.dataDir)
            service.state = code == 0 && (out.contains("运行") || out.lowercased().contains("running") || out.contains("已安装") || out.lowercased().contains("installed")) && !out.contains("未安装") && !out.lowercased().contains("not installed") ? .on : .off
        }
        let cliPath = CLITool.installedPath()
        let cli = UI.button(cliPath == nil ? tr("settings.cli_install") : tr("settings.cli_reinstall")) { [weak self] in self?.installCLI() }
        let cliState = UI.secondary(cliPath.map { tr("settings.cli_installed", ["path": $0]) } ?? tr("settings.cli_none"), size: 12)
        return UI.vstack([
            section(tr("settings.sec_appearance"), [(tr("settings.language"), lang)]),
            UI.separator(),
            section(tr("settings.sec_window"), [
                (tr("settings.close_action"), labeled(close, info: tr("settings.close_info"))),
                ("", status), ("", login),
            ]),
            UI.separator(),
            section(tr("settings.sec_daemon"), [
                ("", labeled(service, info: tr("settings.daemon_autostart_info"))),
                (tr("settings.cli"), UI.vstack([UI.hstack([cli, InfoButton(tr("settings.cli_info"))]), cliState], spacing: 4)),
                (tr("settings.data_dir"), UI.hstack([UI.mono(AppState.shared.dataDir, size: 11.5),
                                                    UI.button(tr("about.reveal")) { NSWorkspace.shared.open(URL(fileURLWithPath: AppState.shared.dataDir)) }])),
            ]),
        ], spacing: 18)
    }

    private func toggleService(_ on: Bool, _ box: NSButton) {
        guard let core = AppState.shared.corePath else { return }
        Task {
            let (code, out) = await DaemonControl.run(core: core, args: on ? DaemonControl.serviceInstallArgs(extraSockets: AppState.shared.extraSockets) : ["service", "uninstall"],
                                                   dataDir: AppState.shared.dataDir)
            if code != 0 {
                box.state = on ? .off : .on
                Dialog.alert(tr("settings.daemon_autostart_failed"), out)
            }
        }
    }

    private func installCLI() {
        guard let core = AppState.shared.corePath else { Dialog.alert(tr("boot.nocore")); return }
        do {
            let p = try CLITool.install(core: core)
            var msg = tr("settings.cli_installed", ["path": p])
            if !CLITool.inPath(p) { msg += "\n" + tr("settings.cli_path_hint", ["dir": (p as NSString).deletingLastPathComponent]) }
            Dialog.alert(tr("settings.cli"), msg, style: .informational)
            render()
        } catch { Dialog.error(error) }
    }

    // MARK: 内核设置

    private func coreTab() -> NSView {
        let s = settings
        let trash = UI.field(String(s["trash_retention_days"].int), width: 70)
        let tz = UI.field(s["timezone"].str, placeholder: TimeZone.current.identifier, width: 200)
        let conc = UI.field(String(max(1, s["task_concurrency"].int)), width: 70)
        let cache = UI.field(String(s["cache_max_size"].int64 / (1 << 30)), width: 70)
        let log = UI.popup([("debug", "debug"), ("info", "info"), ("warn", "warn"), ("error", "error")], selected: s["log_level"].string ?? "info")
        let updateCheck = UI.checkbox(tr("settings.update_check"), on: s["update_check"].bool)
        let autoUpdate = UI.checkbox(tr("settings.auto_update"), on: s["auto_update"].bool)
        let userStorages = UI.checkbox(tr("settings.allow_user_storages"), on: s["allow_user_storages"].bool)
        let roots = NSTextView()
        roots.font = .monospacedSystemFont(ofSize: 11.5, weight: .regular)
        roots.string = s["local_allowed_roots"].stringArray.joined(separator: "\n")
        roots.isRichText = false
        let rootsScroll = NSScrollView()
        rootsScroll.documentView = roots
        rootsScroll.borderType = .bezelBorder
        rootsScroll.hasVerticalScroller = true
        roots.autoresizingMask = [.width]
        rootsScroll.translatesAutoresizingMaskIntoConstraints = false
        rootsScroll.widthAnchor.constraint(equalToConstant: 340).isActive = true
        rootsScroll.heightAnchor.constraint(equalToConstant: 70).isActive = true
        let ai = UI.secondary(TokensPage.scopeText(s["ai_default_scope"]), size: 12)
        let aiEdit = UI.button(tr("common.edit")) { [weak self] in self?.editAIScope() }
        let save = UI.button(tr("common.save"), primary: true) { [weak self] in
            guard let self else { return }
            var b: JSON = [
                "trash_retention_days": JSON(Int(trash.stringValue) ?? 30), "timezone": JSON(tz.stringValue.trimmingCharacters(in: .whitespaces)),
                "task_concurrency": JSON(Int(conc.stringValue) ?? 4), "log_level": JSON(log.selectedValue),
                "update_check": JSON(updateCheck.state == .on), "auto_update": JSON(autoUpdate.state == .on),
                "allow_user_storages": JSON(userStorages.state == .on),
                "local_allowed_roots": JSON(roots.string.split(whereSeparator: \.isNewline).map { $0.trimmingCharacters(in: .whitespaces) }.filter { !$0.isEmpty }),
            ]
            if let g = Int64(cache.stringValue), g > 0 { b["cache_max_size"] = JSON(g << 30) }
            self.run { self.settings = try await self.api.patch("/settings", b) }
        }
        return UI.vstack([
            section(tr("settings.sec_files"), [
                (tr("settings.trash_days"), labeled(UI.hstack([trash, UI.secondary(tr("settings.days"))]), info: tr("settings.trash_info"))),
                (tr("settings.concurrency"), conc),
                (tr("settings.cache_max"), UI.hstack([cache, UI.secondary("GiB")])),
                (tr("settings.timezone"), labeled(tz, info: tr("settings.timezone_info"))),
            ]),
            UI.separator(),
            section(tr("settings.sec_security"), [
                (tr("settings.local_roots"), labeled(rootsScroll, info: tr("settings.local_roots_info"))),
                ("", userStorages),
                (tr("settings.ai_scope"), UI.hstack([ai, aiEdit, InfoButton(tr("settings.ai_scope_info"))])),
            ]),
            UI.separator(),
            section(tr("settings.sec_update"), [("", updateCheck), ("", labeled(autoUpdate, info: tr("settings.auto_update_info"))), (tr("settings.log_level"), log)]),
            UI.hstack([UI.spacer(), save]),
        ], spacing: 18)
    }

    private func editAIScope() {
        let scope = settings["ai_default_scope"]
        let s = GrantsSheet(title: tr("settings.ai_scope"), load: { scope["storages"].array }, save: { [weak self] items in
            var sc = scope
            sc["storages"] = .array(items)
            self?.settings = try await AppState.shared.api.patch("/settings", ["ai_default_scope": sc])
            self?.render()
        })
        s.present(in: window)
    }

    // MARK: 对外服务

    private func serverTab() -> NSView {
        let s = server
        let running = s["running"].bool
        let stateText: String
        let color: NSColor
        if let e = s["error"].string, !e.isEmpty { stateText = e; color = .systemRed }
        else if running { stateText = tr("server.running", ["url": StatusItemController.serverURL(s)]); color = .systemGreen }
        else { stateText = tr("server.stopped"); color = .systemGray }
        let toggle = NSSwitch()
        toggle.state = s["enabled"].bool ? .on : .off
        toggle.isEnabled = s["can_toggle"].bool
        toggle.onAction { [weak self] _ in self?.setEnabled(toggle.state == .on, toggle) }
        let pinned = Set(s["pinned"].stringArray)
        let listen = UI.field(s["listen"].str, width: 220)
        let publicURL = UI.field(s["public_url"].str, placeholder: "https://drive.example.com", width: 300)
        let proxies = UI.field(s["trusted_proxies"].stringArray.joined(separator: ", "), placeholder: "127.0.0.1, 10.0.0.0/8", width: 300)
        let plain = UI.checkbox(tr("server.allow_plain"), on: s["allow_plain_http"].bool)
        let privateOnly = UI.checkbox(tr("server.private_only"), on: s["private_only"].bool)
        for (k, v) in [("listen", listen), ("public_url", publicURL), ("trusted_proxies", proxies)] as [(String, NSTextField)] where pinned.contains(k) { v.isEnabled = false }
        let save = UI.button(tr("common.save"), primary: true) { [weak self] in
            guard let self else { return }
            let b: JSON = ["listen": JSON(listen.stringValue.trimmingCharacters(in: .whitespaces)), "public_url": JSON(publicURL.stringValue.trimmingCharacters(in: .whitespaces)),
                           "trusted_proxies": JSON(proxies.stringValue.split(separator: ",").map { $0.trimmingCharacters(in: .whitespaces) }.filter { !$0.isEmpty }),
                           "allow_plain_http": JSON(plain.state == .on), "private_only": JSON(privateOnly.state == .on)]
            self.run { self.server = try await self.api.patch("/server", b); self.render() }
        }
        var views: [NSView] = [
            UI.hstack([UI.vstack([UI.label(tr("server.title"), size: 15, weight: .semibold), UI.status(stateText, color: color)], spacing: 4),
                       UI.spacer(), labeled(toggle, info: tr("server.info"))]),
        ]
        if s["needs_setup"].bool {
            let box = Banner(symbol: "person.badge.key", text: tr("server.needs_setup"), tint: .controlAccentColor, button: tr("setup.start")) { [weak self] in self?.setup() }
            views.append(box)
            box.widthAnchor.constraint(greaterThanOrEqualToConstant: 560).isActive = true
        }
        if s["allow_plain_http"].bool {
            let warn = Banner(symbol: "exclamationmark.shield", text: tr("server.plain_warning"), tint: .systemRed, button: nil) {}
            views.append(warn)
            warn.widthAnchor.constraint(greaterThanOrEqualToConstant: 560).isActive = true
        }
        views += [
            UI.separator(),
            section(tr("server.sec_listen"), [
                (tr("server.listen"), labeled(listen, info: tr("server.listen_info"))),
                (tr("server.public_url"), labeled(publicURL, info: tr("server.public_url_info"))),
                (tr("server.trusted_proxies"), labeled(proxies, info: tr("server.proxies_info"))),
                ("", labeled(plain, info: tr("server.plain_info"))),
                ("", privateOnly),
            ]),
            UI.hstack([UI.spacer(), save]),
        ]
        if !pinned.isEmpty { views.insert(UI.secondary(tr("server.pinned", ["keys": pinned.sorted().joined(separator: ", ")]), size: 11.5), at: views.count - 1) }
        return UI.vstack(views, spacing: 16)
    }

    private func setEnabled(_ on: Bool, _ sw: NSSwitch) {
        if on && server["needs_setup"].bool {
            sw.state = .off
            setup()
            return
        }
        Task {
            do {
                server = try await AppState.shared.local.patch("/server", ["enabled": JSON(on)])
                AppState.shared.server = server
                AppState.shared.changed.emit(())
                render()
            } catch {
                sw.state = on ? .off : .on
                Dialog.error(error, in: window)
            }
        }
    }

    /// 初始化向导：建管理员 → 绑定两步验证（二维码）→ 恢复码 → 打开对外服务。
    func setup() {
        let w = SetupWizard()
        w.onFinished = { [weak self] in
            guard let self else { return }
            Task {
                self.server = (try? await AppState.shared.local.patch("/server", ["enabled": true])) ?? self.server
                await AppState.shared.refreshServer()
                self.render()
            }
        }
        w.present(in: window)
    }
}

/// 对外服务初始化（spec §10.3 的图形版）：经本机控制通道 POST /setup 直接拿到两步验证密钥，
/// 扫码后 POST /setup/confirm 得到恢复码。
final class SetupWizard: SheetController {
    enum Step { case account, totp, codes }
    var step = Step.account
    private let username = UI.field("admin", width: 240)
    private let password = UI.secure("", width: 240)
    private let password2 = UI.secure("", width: 240)
    private let code = UI.field("", placeholder: "123456", width: 120)
    private var userID: Int64 = 0
    private var secret = ""
    private var uri = ""
    private var codes: [String] = []
    var onFinished: (() -> Void)?

    init() {
        super.init(title: tr("setup.title"), ok: tr("common.continue"))
        width = 520
    }
    required init?(coder: NSCoder) { fatalError() }

    override func build() {
        render()
        onOK = { [weak self] in await self?.next() ?? true }
    }

    /// 自测用：直接显示某一步（假数据）。
    func show(step s: Step, secret: String = "", uri: String = "", codes: [String] = []) {
        step = s
        self.secret = secret
        self.uri = uri
        self.codes = codes
        render()
    }

    private func render() {
        body.arrangedSubviews.forEach { $0.removeFromSuperview() }
        let steps = [tr("setup.step_account"), tr("setup.step_totp"), tr("setup.step_codes")]
        let idx = step == .account ? 0 : (step == .totp ? 1 : 2)
        let bar = UI.hstack(steps.enumerated().map { i, t in
            UI.label("\(i + 1). " + t, size: 12, weight: i == idx ? .semibold : .regular, color: i == idx ? .labelColor : .tertiaryLabelColor)
        }, spacing: 18)
        body.addArrangedSubview(bar)
        switch step {
        case .account:
            body.addArrangedSubview(UI.label(tr("setup.account_hint"), size: 12, color: .secondaryLabelColor, wrap: true))
            body.addArrangedSubview(UI.form([(tr("users.col_username"), username), (tr("remotes.password"), labeled(password, info: tr("users.password_rule"))),
                                             (tr("me.repeat_password"), password2)], labelWidth: 100))
            okButton.title = tr("common.continue")
        case .totp:
            body.addArrangedSubview(UI.label(tr("setup.totp_hint"), size: 12, color: .secondaryLabelColor, wrap: true))
            let qr = NSImageView(image: QR.image(uri, size: 180) ?? NSImage())
            qr.widthAnchor.constraint(equalToConstant: 196).isActive = true
            qr.heightAnchor.constraint(equalToConstant: 196).isActive = true
            let key = UI.mono(secret.chunked(4), size: 12)
            let right = UI.vstack([UI.secondary(tr("setup.secret"), size: 11), key,
                                   UI.button(tr("common.copy"), symbol: "doc.on.doc") { [weak self] in Clipboard.copy(self?.secret ?? "") },
                                   UI.vstack([UI.secondary(tr("remotes.code"), size: 11), code], spacing: 4)], spacing: 8)
            body.addArrangedSubview(UI.hstack([qr, right], spacing: 18, align: .top))
            okButton.title = tr("setup.verify")
        case .codes:
            body.addArrangedSubview(UI.label(tr("setup.codes_hint"), size: 12, color: .secondaryLabelColor, wrap: true))
            let c = CodeBlock(codes.joined(separator: "\n"), height: 140)
            body.addArrangedSubview(c)
            c.widthAnchor.constraint(equalTo: body.widthAnchor).isActive = true
            okButton.title = tr("setup.finish")
            cancelButton.isHidden = true
        }
        for v in body.arrangedSubviews { (v as? NSTextField)?.preferredMaxLayoutWidth = width - 40 }
    }

    private func next() async -> Bool {
        let api = AppState.shared.local
        do {
            switch step {
            case .account:
                guard password.stringValue == password2.stringValue else { showError(tr("me.password_mismatch")); return false }
                let r = try await api.post("/setup", ["username": JSON(username.stringValue.trimmingCharacters(in: .whitespaces)), "password": JSON(password.stringValue)])
                userID = r["user_id"].int64
                secret = r["secret"].str
                uri = r["otpauth_uri"].str
                step = .totp
                render()
                return false
            case .totp:
                let r = try await api.post("/setup/confirm", ["user_id": JSON(userID), "code": JSON(code.stringValue.trimmingCharacters(in: .whitespaces))])
                codes = r["recovery_codes"].stringArray
                step = .codes
                render()
                return false
            case .codes:
                onFinished?()
                return true
            }
        } catch {
            showError(errText(error))
            return false
        }
    }
}

extension String {
    /// 每 n 个字符加一个空格（两步验证密钥便于抄写）。
    func chunked(_ n: Int) -> String {
        var out = ""
        for (i, c) in enumerated() { if i > 0 && i % n == 0 { out += " " }; out.append(c) }
        return out
    }
}

/// 登录时打开 LemuniDrive（SMAppService.mainApp，只负责界面；守护进程开机自启用 service install）。
enum LoginItem {
    static var enabled: Bool { SMAppService.mainApp.status == .enabled }
    static func set(_ on: Bool) throws {
        if on { try SMAppService.mainApp.register() } else { try SMAppService.mainApp.unregister() }
    }
}

/// 命令行工具：软链 lemuni-drive → 包里的 lemuni-drive-core（/usr/local/bin 不可写时用 ~/.local/bin，不提权，desktop.md §5）。
enum CLITool {
    static let candidates = ["/usr/local/bin/lemuni-drive", NSHomeDirectory() + "/.local/bin/lemuni-drive"]

    static func installedPath() -> String? {
        candidates.first { (try? FileManager.default.destinationOfSymbolicLink(atPath: $0)) != nil || FileManager.default.isExecutableFile(atPath: $0) }
    }

    static func install(core: String) throws -> String {
        let fm = FileManager.default
        for p in candidates {
            let dir = (p as NSString).deletingLastPathComponent
            if p.hasPrefix(NSHomeDirectory()) { try? fm.createDirectory(atPath: dir, withIntermediateDirectories: true) }
            guard fm.isWritableFile(atPath: dir) else { continue }
            if (try? fm.destinationOfSymbolicLink(atPath: p)) != nil || fm.fileExists(atPath: p) { try fm.removeItem(atPath: p) }
            try fm.createSymbolicLink(atPath: p, withDestinationPath: core)
            return p
        }
        throw NSError(domain: "LemuniDrive", code: 1, userInfo: [NSLocalizedDescriptionKey: tr("settings.cli_failed")])
    }

    static func inPath(_ p: String) -> Bool {
        let dir = (p as NSString).deletingLastPathComponent
        let path = ProcessInfo.processInfo.environment["PATH"] ?? ""
        return path.split(separator: ":").contains { String($0) == dir } || dir == "/usr/local/bin"
    }
}

/// 关于与更新（对照 Web AboutView）：界面版本与守护进程版本、数据目录、日志、检查更新。
final class AboutPage: Page {
    private let updateBox = NSStackView()

    init() { super.init("about") }
    required init?(coder: NSCoder) { fatalError() }

    override func build() {}

    override func reload() {
        load { [weak self] in
            guard let self else { return }
            let update = (try? await AppState.shared.local.get("/update")) ?? .null
            self.render(update)
        }
    }

    private func render(_ update: JSON) {
        view.subviews.filter { $0 !== stateView }.forEach { $0.removeFromSuperview() }
        let st = AppState.shared
        let h = st.hello?.raw ?? .null
        let icon = NSImageView(image: NSApp.applicationIconImage ?? NSImage())
        icon.widthAnchor.constraint(equalToConstant: 72).isActive = true
        icon.heightAnchor.constraint(equalToConstant: 72).isActive = true
        let head = UI.hstack([icon, UI.vstack([UI.label("LemuniDrive", size: 22, weight: .semibold),
                                               UI.secondary(tr("about.tagline"), size: 12)], spacing: 4)], spacing: 14)
        let core = h["executable"].string ?? st.corePath ?? "—"
        let rows: [(String, NSView)] = [
            (tr("about.client_version"), UI.mono("\(App.version) (\(App.build))", size: 12)),
            (tr("about.daemon_version"), UI.mono(h["version"].str + (h["commit"].string.map { "  " + $0.prefix(12) } ?? "") + "  · " + tr("about.protocol", ["n": h["protocol"].int]), size: 12)),
            (tr("about.daemon"), UI.mono("\(core)\nPID \(h["pid"].int) · \(h["os"].str)/\(h["arch"].str) · " + tr("about.started", ["t": Fmt.date(h["started_at"].date)]), size: 11.5)),
            (tr("about.daemon_kind"), UI.label(h["bundled_core"].bool ? tr("about.bundled") : tr("about.external"), size: 12)),
            (tr("settings.data_dir"), UI.hstack([UI.mono(st.dataDir, size: 11.5), UI.button(tr("about.reveal")) { NSWorkspace.shared.open(URL(fileURLWithPath: st.dataDir)) }])),
            (tr("about.logs"), UI.hstack([UI.button(tr("about.open_logs")) { NSWorkspace.shared.open(URL(fileURLWithPath: DaemonPaths.logsDir(dataDir: st.dataDir))) },
                                         UI.button(tr("boot.view_log")) { App.delegate?.openConsoleLog() }])),
        ]
        updateBox.orientation = .vertical
        updateBox.alignment = .leading
        updateBox.spacing = 8
        fillUpdate(update)
        let restart = UI.button(tr("about.restart_daemon")) { Task { await App.delegate?.restartDaemon() } }
        restart.isEnabled = h["bundled_core"].bool
        let content = UI.vstack([head, UI.separator(), UI.form(rows, labelWidth: 150), UI.separator(),
                                 UI.label(tr("about.update"), size: 13, weight: .semibold), updateBox, UI.separator(),
                                 UI.hstack([restart, InfoButton(tr("about.restart_info")), UI.spacer(),
                                            UI.button(tr("menu.quit_stop")) { App.delegate?.quitAndStopDaemon(nil) }])], spacing: 16)
        for v in content.arrangedSubviews where v is NSBox { v.widthAnchor.constraint(equalTo: content.widthAnchor).isActive = true }
        content.widthAnchor.constraint(greaterThanOrEqualToConstant: 620).isActive = true
        let sv = UI.scroll(content, inset: 32)
        view.addSubview(sv, positioned: .below, relativeTo: stateView)
        sv.translatesAutoresizingMaskIntoConstraints = false
        NSLayoutConstraint.activate([sv.leadingAnchor.constraint(equalTo: view.leadingAnchor), sv.trailingAnchor.constraint(equalTo: view.trailingAnchor),
                                     sv.topAnchor.constraint(equalTo: view.topAnchor), sv.bottomAnchor.constraint(equalTo: view.bottomAnchor)])
        stateView.hide()
    }

    /// 客户端整包升级在内核里还没有实现（desktop.md §10 只出了设计）：这里显示最新版本，并给出下载页。
    private func fillUpdate(_ u: JSON) {
        updateBox.arrangedSubviews.forEach { $0.removeFromSuperview() }
        var line: String
        if let e = u["error"].string, !e.isEmpty { line = e }
        else if u["available"].bool { line = tr("about.update_available", ["v": u["latest"].str]) }
        else if !u["checked_at"].isNull { line = tr("about.up_to_date", ["t": Fmt.date(u["checked_at"].date)]) }
        else { line = tr("about.not_checked") }
        let check = UI.button(tr("about.check")) { [weak self] in
            Task {
                do { self?.fillUpdate(try await AppState.shared.local.post("/update", timeout: 60)) } catch { Dialog.error(error, in: self?.window) }
            }
        }
        var row: [NSView] = [UI.label(line, size: 12), UI.spacer(), check]
        if u["available"].bool {
            row.append(UI.button(tr("about.download"), primary: true) {
                NSWorkspace.shared.open(URL(string: u["url"].string ?? "https://github.com/LemonITCN/lemuni-drive/releases/latest")!)
            })
        }
        updateBox.addArrangedSubview(UI.hstack(row))
        updateBox.addArrangedSubview(labeled(UI.secondary(tr("about.update_hint"), size: 11.5), info: tr("about.update_info")))
        if let n = u["notes"].string, !n.isEmpty, u["available"].bool {
            let t = UI.label(n, size: 11.5, color: .secondaryLabelColor, wrap: true)
            t.preferredMaxLayoutWidth = 560
            updateBox.addArrangedSubview(t)
        }
    }
}
