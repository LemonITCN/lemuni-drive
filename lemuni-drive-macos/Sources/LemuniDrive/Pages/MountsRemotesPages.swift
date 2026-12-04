import AppKit
import LemuniDriveKit

/// 挂载（对照 Web MountsView）：方式、挂载点（默认 ~/LemuniDrive/<名字>）、缓存模式、只读、释放缓存、失败重试；
/// 另有「系统级占位」一栏（File Provider 域，desktop.md §9.2）在这里新建与移除。
final class MountsPage: Page {
    private var table: DataTable!
    private var roots: DataTable!

    init() { super.init("mounts") }
    required init?(coder: NSCoder) { fatalError() }

    override var actions: [NSView] {
        [UI.iconButton("plus", tip: tr("mounts.add")) { [weak self] in self?.add() },
         UI.iconButton("arrow.clockwise", tip: tr("common.refresh")) { [weak self] in self?.reload() }]
    }

    override func build() {
        table = DataTable([
            Column(id: "name", title: tr("mounts.col_name"), width: 130, text: { $0["name"].str }, icon: { _ in sym("externaldrive.connected.to.line.below", size: 14) }),
            Column(id: "source", title: tr("mounts.col_source"), width: 150, secondary: true, text: { $0["source"].str }),
            Column(id: "mountpoint", title: tr("mounts.col_mountpoint"), width: 200, secondary: true,
                   text: { $0["mountpoint"].str.replacingOccurrences(of: NSHomeDirectory(), with: "~") }),
            Column(id: "backend", title: tr("mounts.col_backend"), width: 140, secondary: true,
                   text: { tr("mounts.backend." + ($0["backend"].string ?? $0["kind"].str)) + " · " + tr("mounts.cache." + $0["cache_mode"].str) }),
            Column(id: "state", title: tr("transfers.col_state"), width: 110, view: { m in
                let s = m["state"].string ?? m["status"].str
                let color: NSColor = s == "mounted" ? .systemGreen : (s == "error" ? .systemRed : .systemGray)
                let v = UI.status(tr("mounts.state." + s), color: color)
                v.toolTip = m["error"].string
                return v
            }),
            Column(id: "cache", title: tr("mounts.col_cache"), width: 110, align: .right, mono: true, secondary: true, text: { m in
                var t = Fmt.bytes(m["cache_used"].int64)
                if m["pending_uploads"].int > 0 { t += " · " + tr("mounts.pending", ["n": m["pending_uploads"].int]) }
                return t
            }, tint: { $0["failed_uploads"].int > 0 ? .systemRed : nil }),
        ], rowHeight: 28)
        table.onDoubleClick = { m in NSWorkspace.shared.open(URL(fileURLWithPath: m["mountpoint"].str)) }
        table.menuFor = { [weak self] sel in
            guard let self, let m = sel.first else { return nil }
            let menu = NSMenu()
            menu.addItem(NSMenuItem(tr("mounts.open"), symbol: "folder") { NSWorkspace.shared.open(URL(fileURLWithPath: m["mountpoint"].str)) })
            menu.addItem(NSMenuItem(tr("mounts.free"), symbol: "arrow.down.right.and.arrow.up.left") { self.run { _ = try await self.api.post("/mounts/\(m["id"].int)/free", [:]) } })
            menu.addItem(NSMenuItem(tr("mounts.retry"), symbol: "arrow.clockwise") { self.run { _ = try await self.api.post("/mounts/\(m["id"].int)/retry") } })
            if let w = m["webdav"].object["url"]?.string {
                menu.addItem(NSMenuItem(tr("mounts.copy_webdav"), symbol: "doc.on.doc") { Clipboard.copy(w) })
            }
            menu.addItem(.separator())
            menu.addItem(NSMenuItem(tr("mounts.remove"), symbol: "eject") { self.remove(m) })
            return menu
        }
        roots = DataTable([
            Column(id: "name", title: tr("fp.col_name"), width: 160, text: { FileProviderDomains.displayName(for: $0["path"].str) }, icon: { _ in sym("icloud", size: 14) }),
            Column(id: "path", title: tr("fp.col_path"), width: 220, secondary: true, text: { $0["path"].str }),
            Column(id: "items", title: tr("fp.col_items"), width: 110, align: .right, mono: true, secondary: true,
                   text: { tr("fp.items", ["n": $0["items"].int, "d": $0["tracked_dirs"].int]) }),
            Column(id: "scan", title: tr("fp.col_scan"), width: 160, secondary: true, text: { Fmt.date($0["last_scan_at"].date) }),
            Column(id: "domain", title: tr("fp.col_domain"), width: 180, mono: true, secondary: true, text: { $0["domain_id"].str }),
        ])
        roots.key = { $0["domain_id"].str }
        roots.menuFor = { [weak self] sel in
            guard let self, let r = sel.first else { return nil }
            let m = NSMenu()
            m.addItem(NSMenuItem(tr("storages.browse"), symbol: "folder") { App.delegate?.show(page: "files", path: r["path"].str) })
            m.addItem(NSMenuItem(tr("fp.remove"), symbol: "minus.circle") { self.removeRoot(r) })
            return m
        }
        roots.scroll.heightAnchor.constraint(equalToConstant: 150).isActive = true
        let fpHeader = UI.hstack([UI.label(tr("fp.title"), size: 13, weight: .semibold), InfoButton(tr("fp.info")), UI.spacer(),
                                  UI.button(tr("fp.add"), symbol: "plus") { [weak self] in self?.addRoot() }])
        let fpWrap = NSView()
        let fpStack = UI.vstack([fpHeader, roots.scroll], spacing: 8)
        roots.scroll.widthAnchor.constraint(equalTo: fpStack.widthAnchor).isActive = true
        fpHeader.widthAnchor.constraint(equalTo: fpStack.widthAnchor).isActive = true
        UI.pin(fpStack, in: fpWrap, insets: NSEdgeInsets(top: 10, left: 16, bottom: 12, right: 16))
        tableLayout(table, footer: fpWrap)
    }

    override func reload() {
        load { [weak self] in
            guard let self else { return }
            let r = try await AppState.shared.isManaging ? self.api.get("/mounts") : AppState.shared.local.get("/mounts")
            self.table.setRows(r.items)
            if !AppState.shared.isManaging {
                AppState.shared.mounts = r.items
                let fp = (try? await AppState.shared.local.get("/fp/roots"))?.items ?? []
                AppState.shared.fpRoots = fp
                self.roots.setRows(fp)
            }
            if r.items.isEmpty {
                self.stateView.hide()
                self.table.scroll.isHidden = false
            }
            self.emptyHint(r.items.isEmpty)
        }
    }

    private var hint: NSView?
    private func emptyHint(_ empty: Bool) {
        hint?.removeFromSuperview()
        guard empty else { return }
        let v = StateView()
        v.empty("externaldrive.connected.to.line.below", tr("mounts.empty"), detail: tr("mounts.empty_detail"), action: (tr("mounts.add"), { [weak self] in self?.add() }))
        v.translatesAutoresizingMaskIntoConstraints = false
        guard let parent = table.scroll.superview else { return }
        parent.addSubview(v, positioned: .above, relativeTo: table.scroll)
        NSLayoutConstraint.activate([
            v.leadingAnchor.constraint(equalTo: table.scroll.leadingAnchor), v.trailingAnchor.constraint(equalTo: table.scroll.trailingAnchor),
            v.topAnchor.constraint(equalTo: table.scroll.topAnchor, constant: 30), v.bottomAnchor.constraint(equalTo: table.scroll.bottomAnchor),
        ])
        hint = v
    }

    func add() {
        let e = MountEditor()
        e.onSaved = { [weak self] in self?.reload() }
        e.present(in: window)
    }

    private func remove(_ m: JSON) {
        Task {
            var detail = tr("mounts.remove_detail")
            if m["pending_uploads"].int > 0 { detail += "\n" + tr("mounts.remove_pending", ["n": m["pending_uploads"].int]) }
            guard await Dialog.confirm(tr("mounts.remove_title", ["name": m["name"].str]), detail, ok: tr("mounts.remove"), danger: m["pending_uploads"].int > 0, in: window) else { return }
            run { _ = try await self.api.delete("/mounts/\(m["id"].int)") }
        }
    }

    private func addRoot() {
        let p = RemotePicker(title: tr("fp.add"), start: "/", ok: tr("fp.add"), allowRoot: true, api: AppState.shared.local)
        p.onPick = { [weak self] path in
            self?.run {
                let r = try await AppState.shared.local.post("/fp/roots", ["path": JSON(path)])
                try await FileProviderDomains.add(domainID: r["domain_id"].str, path: r["path"].str)
            }
        }
        p.present(in: window)
    }

    private func removeRoot(_ r: JSON) {
        Task {
            guard await Dialog.confirm(tr("fp.remove_title", ["name": FileProviderDomains.displayName(for: r["path"].str)]), tr("fp.remove_detail"), ok: tr("fp.remove"), in: window) else { return }
            run {
                try? await FileProviderDomains.remove(domainID: r["domain_id"].str, path: r["path"].str)
                _ = try await AppState.shared.local.delete("/fp/roots", ["root": r["path"].str])
            }
        }
    }
}

/// 新建挂载。
final class MountEditor: SheetController {
    private let source = UI.field("/", width: 260)
    private let name = UI.field("", width: 200)
    private let mountpoint = UI.field("", width: 260)
    private let backend = UI.popup([("", "")])
    private let cache = UI.popup([("full", ""), ("writes", ""), ("off", "")])
    private let readOnly = UI.checkbox("", on: false)
    var onSaved: (() -> Void)?

    init() {
        super.init(title: tr("mounts.add"), ok: tr("mounts.mount"))
        width = 540
    }
    required init?(coder: NSCoder) { fatalError() }

    override func build() {
        for (i, k) in ["full", "writes", "off"].enumerated() { cache.item(at: i)?.title = tr("mounts.cache." + k) }
        readOnly.title = tr("storages.read_only")
        name.placeholderString = tr("mounts.name_ph")
        let pickSrc = UI.button("", symbol: "folder") { [weak self] in
            guard let self else { return }
            let p = RemotePicker(title: tr("mounts.col_source"), start: self.source.stringValue, ok: tr("common.choose"), allowRoot: true)
            p.onPick = { [weak self] v in self?.source.stringValue = v; self?.suggest() }
            p.present(in: self.view.window)
        }
        let pickMP = UI.button("", symbol: "folder") { [weak self] in self?.chooseMountpoint() }
        NotificationCenter.default.addObserver(forName: NSControl.textDidChangeNotification, object: name, queue: .main) { [weak self] _ in
            MainActor.assumeIsolated { self?.suggest(keepName: true) }
        }
        body.addArrangedSubview(UI.form([
            (tr("mounts.col_source"), UI.hstack([source, pickSrc])),
            (tr("mounts.col_name"), name),
            (tr("mounts.col_mountpoint"), UI.hstack([mountpoint, pickMP])),
            (tr("mounts.col_backend"), labeled(backend, info: tr("mounts.backend_info"))),
            (tr("mounts.col_cache_mode"), labeled(cache, info: tr("mounts.cache_info"))),
            ("", readOnly),
        ], labelWidth: 110))
        suggest()
        Task {
            backend.removeAllItems()
            let r = (try? await AppState.shared.api.get("/mounts/backends"))?.items ?? []
            for b in r {
                backend.addItem(withTitle: tr("mounts.backend." + b["kind"].str) + (b["available"].bool ? "" : " — " + tr("mounts.unavailable")))
                backend.lastItem?.representedObject = b["kind"].str
                backend.lastItem?.isEnabled = b["available"].bool
                backend.lastItem?.toolTip = b["reason"].string
                if b["default"].bool { backend.select(backend.lastItem) }
            }
            backend.autoenablesItems = false
        }
        onOK = { [weak self] in await self?.save() ?? true }
    }

    /// 挂载点默认 ~/LemuniDrive/<名字>（spec §9.1）。
    private func suggest(keepName: Bool = false) {
        if !keepName { name.stringValue = Paths.base(source.stringValue) == "/" ? "LemuniDrive" : Paths.base(source.stringValue) }
        mountpoint.stringValue = NSHomeDirectory() + "/LemuniDrive/" + (name.stringValue.isEmpty ? "LemuniDrive" : name.stringValue)
    }

    private func chooseMountpoint() {
        guard let w = view.window, !Dialog.suppressed else { return }
        let p = NSOpenPanel()
        p.canChooseDirectories = true
        p.canChooseFiles = false
        p.canCreateDirectories = true
        p.prompt = tr("common.choose")
        p.beginSheetModal(for: w) { [weak self] r in if r == .OK, let u = p.url { self?.mountpoint.stringValue = u.path } }
    }

    private func save() async -> Bool {
        let b: JSON = ["source": JSON(source.stringValue), "name": JSON(name.stringValue), "mountpoint": JSON(mountpoint.stringValue),
                       "backend": JSON(backend.selectedValue), "cache_mode": JSON(cache.selectedValue), "read_only": JSON(readOnly.state == .on)]
        do {
            _ = try await AppState.shared.api.post("/mounts", b, timeout: 60)
            onSaved?()
            return true
        } catch {
            showError(errText(error))
            return false
        }
    }
}

/// 远程服务器（对照 Web RemotesView）：添加（地址、账号、密码、两步验证码；明文 http 二次确认）、重新登录、删除、进入「管理服务器」模式。
final class RemotesPage: Page {
    private var table: DataTable!

    init() { super.init("remotes") }
    required init?(coder: NSCoder) { fatalError() }

    override var actions: [NSView] {
        [UI.iconButton("plus", tip: tr("remotes.add")) { [weak self] in self?.add() },
         UI.iconButton("arrow.clockwise", tip: tr("common.refresh")) { [weak self] in self?.reload() }]
    }

    override func build() {
        table = DataTable([
            Column(id: "name", title: tr("remotes.col_name"), width: 160, text: { $0["name"].str }, icon: { _ in sym("server.rack", size: 14) }, sort: { .s($0["name"].str) }),
            Column(id: "url", title: tr("remotes.col_url"), width: 240, secondary: true, text: { $0["url"].str }),
            Column(id: "user", title: tr("remotes.col_user"), width: 130, secondary: true, text: { $0["username"].str + ($0["is_admin"].bool ? " · " + tr("users.admin") : "") }),
            Column(id: "status", title: tr("storages.col_status"), width: 160, view: { r in
                let ok = r["status"].str == "ok"
                let v = UI.status(ok ? tr("storages.status_ok") : (r["status"].str == "auth_expired" ? tr("files.needs_login") : (r["status_message"].string ?? r["status"].str)),
                                  color: ok ? .systemGreen : .systemOrange)
                v.toolTip = r["status_message"].string
                return v
            }),
            Column(id: "version", title: tr("remotes.col_version"), width: 100, secondary: true, text: { $0["server_version"].str }),
        ], rowHeight: 28)
        table.onDoubleClick = { r in App.delegate?.show(page: "files", path: "/" + r["name"].str) }
        table.menuFor = { [weak self] sel in
            guard let self, let r = sel.first else { return nil }
            let m = NSMenu()
            m.addItem(NSMenuItem(tr("storages.browse"), symbol: "folder") { App.delegate?.show(page: "files", path: "/" + r["name"].str) })
            m.addItem(NSMenuItem(tr("remotes.manage"), symbol: "slider.horizontal.3", enabled: r["is_admin"].bool) { App.delegate?.startManaging(r) })
            m.addItem(NSMenuItem(tr("remotes.relogin"), symbol: "person.badge.key") { self.relogin(r) })
            m.addItem(.separator())
            m.addItem(NSMenuItem(tr("common.delete"), symbol: "trash") { self.remove(r) })
            return m
        }
        let manage = UI.button(tr("remotes.manage"), symbol: "slider.horizontal.3") { [weak self] in
            guard let r = self?.table.selected.first else { return }
            if r["is_admin"].bool { App.delegate?.startManaging(r) } else { Dialog.alert(tr("remotes.not_admin")) }
        }
        tableLayout(table, header: UI.hstack([UI.secondary(tr("remotes.hint"), size: 12), InfoButton(tr("remotes.info")), UI.spacer(), manage]))
    }

    override func reload() {
        load { [weak self] in
            guard let self else { return }
            let r = try await AppState.shared.local.get("/remotes")
            self.table.setRows(r.items)
            self.showEmpty(r.items, symbol: "server.rack", text: tr("remotes.empty"), detail: tr("remotes.empty_detail"),
                           action: (tr("remotes.add"), { [weak self] in self?.add() }))
        }
    }

    func add() {
        let s = RemoteEditor(remote: nil)
        s.onSaved = { [weak self] in self?.reload(); Task { await AppState.shared.refreshRoot() } }
        s.present(in: window)
    }

    private func relogin(_ r: JSON) {
        let s = RemoteEditor(remote: r)
        s.onSaved = { [weak self] in self?.reload(); Task { await AppState.shared.refreshRoot() } }
        s.present(in: window)
    }

    private func remove(_ r: JSON) {
        Task {
            guard await Dialog.confirm(tr("remotes.delete_title", ["name": r["name"].str]), tr("remotes.delete_detail"), ok: tr("common.delete"), danger: true, in: window) else { return }
            run {
                _ = try await AppState.shared.local.delete("/remotes/\(r["id"].int)")
                await AppState.shared.refreshRoot()
            }
        }
    }
}

/// 添加远程服务器 / 重新登录（含两步验证码）。
final class RemoteEditor: SheetController {
    private let remote: JSON?
    private let name = UI.field("", width: 260)
    private let url = UI.field("", placeholder: "https://", width: 260)
    private let username = UI.field("", width: 260)
    private let password = UI.secure("", width: 260)
    private let code = UI.field("", placeholder: "123456", width: 120)
    var onSaved: (() -> Void)?

    init(remote: JSON?) {
        self.remote = remote
        super.init(title: remote == nil ? tr("remotes.add") : tr("remotes.relogin_title", ["name": remote!["name"].str]),
                   ok: remote == nil ? tr("remotes.add_ok") : tr("remotes.login"))
    }
    required init?(coder: NSCoder) { fatalError() }

    override func build() {
        var rows: [(String, NSView)] = []
        if remote == nil {
            name.placeholderString = tr("remotes.name_ph")
            rows += [(tr("remotes.col_name"), labeled(name, info: tr("remotes.name_info"))), (tr("remotes.col_url"), url), (tr("remotes.col_user"), username)]
        } else {
            rows.append((tr("remotes.col_url"), UI.label(remote!["url"].str)))
            rows.append((tr("remotes.col_user"), UI.label(remote!["username"].str)))
        }
        rows += [(tr("remotes.password"), password), (tr("remotes.code"), labeled(code, info: tr("remotes.code_info")))]
        body.addArrangedSubview(UI.form(rows, labelWidth: 110))
        onOK = { [weak self] in await self?.save() ?? true }
    }

    private func save() async -> Bool {
        let api = AppState.shared.local
        do {
            if let r = remote {
                _ = try await api.post("/remotes/\(r["id"].int)/login", ["password": JSON(password.stringValue), "code": JSON(code.stringValue)], timeout: 60)
            } else {
                let u = url.stringValue.trimmingCharacters(in: .whitespaces)
                var b: JSON = ["name": JSON(name.stringValue.trimmingCharacters(in: .whitespaces)), "url": JSON(u),
                               "username": JSON(username.stringValue), "password": JSON(password.stringValue), "code": JSON(code.stringValue)]
                if u.lowercased().hasPrefix("http://") {
                    // 明文 http 只允许回环与私有网段，并需二次确认（spec §11）
                    guard await Dialog.confirm(tr("remotes.plain_title"), tr("remotes.plain_detail"), ok: tr("remotes.plain_ok"), danger: true, in: view.window) else { return false }
                    b["confirm_plain_http"] = true
                }
                _ = try await api.post("/remotes", b, timeout: 60)
            }
            onSaved?()
            return true
        } catch {
            showError(errText(error))
            return false
        }
    }
}
