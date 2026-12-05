import AppKit
import LemuniDriveKit

/// 打开别人分享的网盘链接（spec §8.4「界面」）：链接与提取码 → 分享信息与带勾选框的目录树（逐级按需加载、分页「加载更多」）
/// → 选目标位置（默认同网盘第一个可转存存储的上次转存目录）→「转存」后进传输浮层。
/// 目标与分享不是同一网盘时先转存到同网盘的中转存储再复制过去（内核完成），这里显示提示并选中转存储。
/// 各种错误（需要提取码、提取码错误、已失效、需要人工验证、不支持的网盘、没有可用的同网盘存储）都在内容区里显示，不弹二级对话框。
/// 全部联网经守护进程 /shares/*；提取码只在请求体里，不写日志。
final class ShareOpenSheet: SheetController, NSOutlineViewDataSource, NSOutlineViewDelegate, NSTextFieldDelegate {
    private let service: ShareService
    private let initialText: String
    private let suggestedTarget: String?

    // 输入
    private let linkField = UI.field("", width: nil)
    private let pwdField = UI.field("", width: nil)
    private var openButton: NSButton!
    private let linkPicker = UI.popup([])
    // 分享信息
    private let infoCard = Surface(fill: Tok.surface2, stroke: nil, radius: Tok.rCard)
    private let tile = NSImageView()
    private let shareTitle = UI.label("", size: 14, weight: .semibold, color: Tok.fg)
    private let shareMeta = UI.label("", size: 12, color: Tok.fg2)
    // 内容区：目录树或状态面板
    private let content = Surface(fill: Tok.surface, stroke: Tok.line, radius: Tok.rSmall)
    private let outline = ShareOutlineView()
    private let scroll = NSScrollView()
    private let panel = ShareStatePanel()
    // 选择
    private let allBox = NSButton(checkboxWithTitle: "", target: nil, action: nil)
    private let summaryLabel = UI.label("", size: 12, color: Tok.fg2)
    // 提示条（跨网盘中转 / 没有可转存的存储）
    private let hintBar = Surface(fill: Tok.warnSoft, stroke: nil, radius: Tok.rSmall)
    private let hintIcon = NSImageView()
    private let hintText = UI.label("", size: 12, color: Tok.fg, wrap: true)
    private let relayLabel = UI.label("", size: 12, color: Tok.fg2)
    private let relayPopup = UI.popup([])
    private var hintButton: NSButton!
    // 目标
    private let targetField = UI.field("", width: nil)
    private let conflictPopup = UI.popup([])
    private var targetRow: NSView!
    private var changeButton: NSButton!

    private var links: [JSON] = []
    private var parsedText = ""
    private var link: JSON = .null
    private var index: Int?
    private(set) var tree = ShareTree()
    private var result: JSON = .null
    private var canSaveTo: [String] = []
    private var target = ""
    private var problem: ShareProblem?
    private var generation = 0
    /// 打开分享时用的提取码（之后列子目录、转存都用同一个）。
    private var usedPassword = ""
    private var extras: [ObjectIdentifier: ShareExtraRow] = [:]
    /// 用户展开着的目录。
    private var expanded = Set<ObjectIdentifier>()
    private var restoring = false

    /// 根目录已显示（自测等待用）。
    private(set) var isLoaded = false

    init(text: String, suggestedTarget: String? = nil, service: ShareService? = nil) {
        self.service = service ?? LiveShareService(client: AppState.shared.api)
        self.initialText = text
        self.suggestedTarget = suggestedTarget
        super.init(title: tr("sopen.title"), ok: tr("sopen.save"))
        width = 700
    }
    required init?(coder: NSCoder) { fatalError() }

    private var provider: String { result["provider"].string ?? link["provider"].str }
    private var providerName: String {
        let n = result["provider_name"].string ?? link["provider_name"].str
        return n.isEmpty ? provider : n
    }

    // MARK: 界面

    override func build() {
        // 第一行：链接、提取码、打开
        linkField.placeholderString = tr("sopen.link_ph")
        linkField.delegate = self
        linkField.target = self
        linkField.action = #selector(fieldReturn)
        pwdField.placeholderString = tr("sopen.password_ph")
        pwdField.target = self
        pwdField.action = #selector(fieldReturn)
        openButton = UI.button(tr("sopen.open")) { [weak self] in self?.open() }
        linkField.setContentHuggingPriority(.init(1), for: .horizontal)
        linkField.widthAnchor.constraint(greaterThanOrEqualToConstant: 360).isActive = true
        pwdField.widthAnchor.constraint(equalToConstant: 110).isActive = true
        pwdField.setContentHuggingPriority(.required, for: .horizontal)
        let inputRow = UI.hstack([linkField, pwdField, openButton], spacing: 8)
        linkPicker.onAction { [weak self] _ in
            guard let self else { return }
            self.index = self.linkPicker.indexOfSelectedItem
            self.open()
        }
        linkPicker.isHidden = true

        // 分享信息卡片
        tile.translatesAutoresizingMaskIntoConstraints = false
        tile.widthAnchor.constraint(equalToConstant: 36).isActive = true
        tile.heightAnchor.constraint(equalToConstant: 36).isActive = true
        shareMeta.lineBreakMode = .byTruncatingTail
        let texts = UI.vstack([shareTitle, shareMeta], spacing: 3)
        let cardRow = UI.hstack([tile, texts, UI.spacer()], spacing: 12)
        UI.pin(cardRow, in: infoCard, insets: NSEdgeInsets(top: 10, left: 12, bottom: 10, right: 12))
        infoCard.isHidden = true

        // 目录树
        let cols: [(String, String, CGFloat)] = [("name", tr("files.col_name"), 400), ("size", tr("files.col_size"), 96), ("mod", tr("files.col_modified"), 130)]
        for (id, title, w) in cols {
            let c = NSTableColumn(identifier: NSUserInterfaceItemIdentifier(id))
            c.title = title
            c.width = w
            c.minWidth = id == "name" ? 200 : 70
            if id == "size" { c.headerCell.alignment = .right }
            outline.addTableColumn(c)
            if id == "name" { outline.outlineTableColumn = c }
        }
        outline.columnAutoresizingStyle = .firstColumnOnlyAutoresizingStyle
        outline.rowHeight = 26
        outline.intercellSpacing = NSSize(width: 6, height: 0)
        outline.style = .plain
        outline.backgroundColor = .clear
        outline.indentationPerLevel = 16
        outline.allowsMultipleSelection = false
        outline.dataSource = self
        outline.delegate = self
        outline.target = self
        outline.doubleAction = #selector(doubleClicked)
        // 整表重载后恢复展开状态（自己记录展开的目录，不依赖系统按条目对象保留）
        outline.afterReload = { [weak self] in self?.restoreExpanded() }
        panel.onVisibility = { [weak self] shown in self?.scroll.isHidden = shown }
        scroll.isHidden = !panel.isHidden
        scroll.documentView = outline
        scroll.hasVerticalScroller = true
        scroll.autohidesScrollers = true
        scroll.drawsBackground = false
        scroll.borderType = .noBorder
        UI.pin(scroll, in: content, insets: NSEdgeInsets(top: 1, left: 1, bottom: 1, right: 1))
        UI.pin(panel, in: content, insets: NSEdgeInsets(top: 1, left: 1, bottom: 1, right: 1))
        content.translatesAutoresizingMaskIntoConstraints = false
        content.heightAnchor.constraint(equalToConstant: 300).isActive = true

        // 选择行
        allBox.title = tr("sopen.select_all")
        allBox.allowsMixedState = true
        allBox.onAction { [weak self] _ in
            guard let self else { return }
            self.tree.setAll(!self.tree.allSelected)
            self.selectionChanged()
        }
        let selRow = UI.hstack([allBox, UI.spacer(), summaryLabel], spacing: 8)

        // 提示条
        hintIcon.image = sym("arrow.triangle.branch", size: 14, weight: .medium)
        hintIcon.contentTintColor = Tok.warn
        hintText.preferredMaxLayoutWidth = width - 40 - 220
        hintText.setContentCompressionResistancePriority(.init(250), for: .horizontal)
        relayLabel.stringValue = tr("sopen.relay")
        relayPopup.onAction { [weak self] _ in self?.updateHint() }
        hintButton = UI.button(tr("sopen.add_storage")) { [weak self] in self?.addStorage() }
        hintButton.controlSize = .small
        let hintRow = UI.hstack([hintIcon, hintText, UI.spacer(), relayLabel, relayPopup, hintButton], spacing: 8, align: .centerY)
        UI.pin(hintRow, in: hintBar, insets: NSEdgeInsets(top: 8, left: 12, bottom: 8, right: 12))
        hintBar.isHidden = true

        // 目标与冲突
        targetField.isEditable = false
        targetField.isSelectable = true
        targetField.placeholderString = tr("sopen.target_none")
        targetField.setContentHuggingPriority(.init(1), for: .horizontal)
        changeButton = UI.button(tr("sopen.change_target")) { [weak self] in self?.pickTarget() }
        let targetLine = UI.hstack([targetField, changeButton], spacing: 8)
        for (v, t) in [("rename", tr("sopen.conflict_rename")), ("skip", tr("sopen.conflict_skip")), ("overwrite", tr("sopen.conflict_overwrite")), ("error", tr("sopen.conflict_error"))] {
            conflictPopup.addItem(withTitle: t)
            conflictPopup.lastItem?.representedObject = v
        }
        let form = UI.form([(tr("sopen.save_to"), targetLine), (tr("sopen.conflict"), conflictPopup)], labelWidth: 72)
        targetLine.widthAnchor.constraint(equalToConstant: width - 40 - 72 - 12).isActive = true
        targetRow = form

        for v in [inputRow, linkPicker, infoCard, content, selRow, hintBar, form] as [NSView] {
            body.addArrangedSubview(v)
            if v !== linkPicker && v !== form { v.widthAnchor.constraint(equalTo: body.widthAnchor).isActive = true }
        }
        body.setCustomSpacing(8, after: inputRow)
        body.setCustomSpacing(8, after: content)

        onOK = { [weak self] in await self?.save() ?? true }
        linkField.stringValue = initialText.trimmingCharacters(in: .whitespacesAndNewlines)
        pwdField.stringValue = ShareText.password(in: initialText) ?? ""
        updateSelection()
        if linkField.stringValue.isEmpty {
            panel.show(symbol: "link", title: tr("sopen.empty_title"), detail: tr("sopen.supported"))
            updateEnabled()
        } else {
            open()
        }
    }

    override func viewDidAppear() {
        super.viewDidAppear()
        view.window?.makeFirstResponder(linkField.stringValue.isEmpty ? linkField : nil)
    }

    @objc private func fieldReturn() { open() }

    func controlTextDidChange(_ obj: Notification) {
        // 改了链接：下次「打开」重新识别
        if (obj.object as? NSTextField) === linkField {
            parsedText = ""
            index = nil
            pwdField.stringValue = ShareText.password(in: linkField.stringValue) ?? pwdField.stringValue
        }
    }

    // MARK: 打开（识别 + 根目录）

    func open() {
        generation += 1
        let gen = generation
        let text = linkField.stringValue.trimmingCharacters(in: .whitespacesAndNewlines)
        showError("")
        guard !text.isEmpty else {
            panel.show(symbol: "link", title: tr("sopen.empty_title"), detail: tr("sopen.supported"))
            return
        }
        reset()
        panel.showLoading(tr("sopen.opening"))
        updateEnabled()
        let pwd = pwdField.stringValue.trimmingCharacters(in: .whitespaces)
        Task {
            do {
                if parsedText != text || links.isEmpty {
                    let r = try await service.parse(text: text)
                    guard gen == generation else { return }
                    links = r["links"].array
                    parsedText = text
                    fillPicker()
                }
                guard !links.isEmpty else {
                    panel.show(symbol: "link.badge.plus", title: tr("sopen.not_link_title"), detail: tr("sopen.not_link"))
                    return
                }
                let i = index ?? links.firstIndex(where: { $0["supported"].bool }) ?? 0
                index = i
                if linkPicker.numberOfItems > i { linkPicker.selectItem(at: i) }
                link = links[i]
                guard link["supported"].bool else {
                    showProblem(.unsupported(link["provider_name"].string ?? link["provider"].str))
                    return
                }
                usedPassword = pwd
                let r = try await service.inspect(ShareInspectRequest(text: text, password: pwd, index: links.count > 1 ? i : nil, depth: 1))
                guard gen == generation else { return }
                loaded(r)
            } catch {
                guard gen == generation else { return }
                showProblem(ShareProblem.classify(error, passwordSent: !pwd.isEmpty || link["has_password"].bool))
            }
        }
    }

    private func reset() {
        result = .null
        tree = ShareTree()
        extras = [:]
        expanded = []
        canSaveTo = []
        isLoaded = false
        problem = nil
        infoCard.isHidden = true
        outline.reloadData()
        updateSelection()
        updateHint()
    }

    private func fillPicker() {
        linkPicker.removeAllItems()
        for l in links {
            var u = l["url"].str
            if let r = u.range(of: "://") { u = String(u[r.upperBound...]) }
            let name = l["provider_name"].string ?? l["provider"].str
            linkPicker.addItem(withTitle: name + "  ·  " + u + (l["supported"].bool ? "" : "  (" + tr("sopen.unsupported_short") + ")"))
        }
        linkPicker.isHidden = links.count <= 1
    }

    private func loaded(_ r: JSON) {
        result = r
        let rootPath = r["path"].string.flatMap { $0.isEmpty ? nil : $0 } ?? "/"
        tree = ShareTree(rootPath: rootPath)
        tree.append(r["entries"].array, to: tree.root, next: r["next_cursor"].string)
        canSaveTo = r["can_save_to"].stringArray
        fillInfo()
        relayPopup.removeAllItems()
        for s in canSaveTo { relayPopup.addItem(withTitle: s); relayPopup.lastItem?.representedObject = s }
        target = defaultTarget()
        targetField.stringValue = target
        isLoaded = true
        outline.reloadData()
        if (tree.root.children ?? []).isEmpty {
            panel.show(symbol: "tray", title: tr("sopen.empty_share"), detail: "")
        } else {
            panel.hide()
        }
        updateSelection()
        updateHint()
    }

    private func fillInfo() {
        let info = result["info"]
        let p = provider
        tile.image = NSImage(size: NSSize(width: 36, height: 36), flipped: true) { r in
            Glyph.storageTile(in: r, driver: p)
            return true
        }
        let title = info["title"].str
        shareTitle.stringValue = title.isEmpty ? providerName : title
        var meta: [String] = []
        if let o = info["owner"].string, !o.isEmpty { meta.append(tr("sopen.owner", ["name": o])) }
        if let e = info["expires"].date { meta.append(tr("sopen.expires", ["t": Fmt.date(e)])) } else { meta.append(tr("sopen.never_expires")) }
        if info["file_count"].int64 >= 0 && !info["file_count"].isNull { meta.append(tr("sopen.files", ["n": info["file_count"].int64])) }
        if info["total_size"].int64 >= 0 && !info["total_size"].isNull { meta.append(Fmt.bytes(info["total_size"].int64)) }
        let via = result["opened_via"].str
        if via == "anonymous" { meta.append(tr("sopen.via_anonymous")) } else if !via.isEmpty { meta.append(tr("sopen.via", ["name": via])) }
        shareMeta.stringValue = meta.joined(separator: "  ·  ")
        shareMeta.toolTip = providerName + "\n" + (result["link"].string ?? link["url"].str)
        infoCard.isHidden = false
    }

    private func showProblem(_ p: ShareProblem) {
        problem = p
        isLoaded = false
        outline.reloadData()
        let name = providerName
        switch p {
        case .passwordRequired:
            panel.show(symbol: "lock", title: tr("sopen.pw_required_title"), detail: tr("sopen.pw_required"),
                       actions: [(tr("sopen.open"), { [weak self] in self?.open() })])
            view.window?.makeFirstResponder(pwdField)
        case .passwordWrong:
            panel.show(symbol: "lock.trianglebadge.exclamationmark", title: tr("sopen.pw_wrong_title"), detail: tr("sopen.pw_wrong"), tint: Tok.danger,
                       actions: [(tr("common.retry"), { [weak self] in self?.open() })])
            view.window?.makeFirstResponder(pwdField)
        case .unavailable(let m):
            panel.show(symbol: "xmark.circle", title: tr("sopen.unavailable_title"), detail: m.isEmpty ? tr("sopen.unavailable") : m, tint: Tok.danger)
        case .verification(let m):
            let url = link["url"].str
            panel.show(symbol: "hand.raised", title: tr("sopen.verify_title"), detail: (m.isEmpty ? "" : m + "\n") + tr("sopen.verify"), tint: Tok.warn,
                       actions: [(tr("sopen.open_browser"), { if let u = URL(string: url) { NSWorkspace.shared.open(u) } }),
                                 (tr("common.retry"), { [weak self] in self?.open() })])
        case .unsupported(let n):
            panel.show(symbol: "questionmark.folder", title: tr("sopen.unsupported_title", ["name": n]), detail: tr("sopen.supported"))
        case .noStorage:
            panel.show(symbol: "externaldrive.badge.plus", title: tr("sopen.no_storage_title", ["name": name]), detail: tr("sopen.no_storage", ["name": name]),
                       actions: [(tr("sopen.add_named", ["name": name]), { [weak self] in self?.addStorage() })])
        case .rateLimited(let m):
            panel.show(symbol: "clock", title: tr("sopen.rate_title"), detail: m.isEmpty ? tr("sopen.rate") : m, tint: Tok.warn,
                       actions: [(tr("common.retry"), { [weak self] in self?.open() })])
        case .authExpired(let m):
            panel.show(symbol: "person.crop.circle.badge.exclamationmark", title: tr("sopen.auth_title"), detail: m.isEmpty ? tr("sopen.auth") : m, tint: Tok.warn,
                       actions: [(tr("common.retry"), { [weak self] in self?.open() })])
        case .other(let m):
            panel.show(symbol: "exclamationmark.triangle", title: tr("sopen.failed_title"), detail: m, tint: Tok.warn,
                       actions: [(tr("common.retry"), { [weak self] in self?.open() })])
        }
        updateSelection()
        updateHint()
    }

    // MARK: 子目录（按需加载、分页）

    private func load(_ node: ShareNode) {
        guard !node.loading, problem == nil, result.isObject else { return }
        node.loading = true
        node.error = nil
        refreshItem(node)
        let text = parsedText
        let i = links.count > 1 ? index : nil
        let gen = generation
        Task {
            do {
                let r = try await service.inspect(ShareInspectRequest(text: text, password: usedPassword, index: i, path: node.path,
                                                                      cursor: node.next, depth: 1))
                guard gen == generation else { return }
                node.loading = false
                if node.children == nil { node.children = [] }
                tree.append(r["entries"].array, to: node, next: r["next_cursor"].string)
            } catch {
                guard gen == generation else { return }
                node.loading = false
                node.error = errText(error)
            }
            refreshItem(node)
            updateSelection()
            updateHint()
        }
    }

    private func refreshItem(_ node: ShareNode) {
        if node === tree.root { outline.reloadData(); return }
        outline.reloadItem(node, reloadChildren: true)
        restoreExpanded()
    }

    private func restoreExpanded() {
        guard !restoring, !expanded.isEmpty else { return }
        restoring = true
        defer { restoring = false }
        // 自上而下展开：父目录先展开，子目录的行才存在
        var queue: [ShareNode] = tree.root.children ?? []
        while !queue.isEmpty {
            let n = queue.removeFirst()
            guard n.isDir, expanded.contains(ObjectIdentifier(n)) else { continue }
            if !outline.isItemExpanded(n) { outline.expandItem(n) }
            queue += n.children ?? []
        }
    }

    private func extra(for node: ShareNode) -> ShareExtraRow? {
        let kind: ShareExtraRow.Kind
        if node.loading { kind = .loading } else if node.error != nil { kind = .error } else if node.next != nil { kind = .more } else { return nil }
        let key = ObjectIdentifier(node)
        if let e = extras[key], e.kind == kind { return e }
        let e = ShareExtraRow(node: node, kind: kind)
        extras[key] = e
        return e
    }

    private func kids(_ item: Any?) -> [AnyObject] {
        guard isLoaded || item != nil else { return [] }
        let node = (item as? ShareNode) ?? tree.root
        var out: [AnyObject] = node.children ?? []
        if let e = extra(for: node) { out.append(e) }
        return out
    }

    func outlineView(_ outlineView: NSOutlineView, numberOfChildrenOfItem item: Any?) -> Int { kids(item).count }
    func outlineView(_ outlineView: NSOutlineView, child index: Int, ofItem item: Any?) -> Any { kids(item)[index] }
    func outlineView(_ outlineView: NSOutlineView, isItemExpandable item: Any) -> Bool { (item as? ShareNode)?.isDir ?? false }

    func outlineViewItemWillExpand(_ notification: Notification) {
        guard let n = notification.userInfo?["NSObject"] as? ShareNode, n.children == nil, !n.loading else { return }
        // 展开动作结束后再加载（展开过程中重载这一项会把它收起）
        DispatchQueue.main.async { [weak self] in self?.load(n) }
    }

    func outlineViewItemDidExpand(_ notification: Notification) {
        if let n = notification.userInfo?["NSObject"] as? ShareNode { expanded.insert(ObjectIdentifier(n)) }
    }

    func outlineViewItemDidCollapse(_ notification: Notification) {
        guard !restoring, let n = notification.userInfo?["NSObject"] as? ShareNode else { return }
        expanded.remove(ObjectIdentifier(n))
    }

    func outlineView(_ outlineView: NSOutlineView, shouldSelectItem item: Any) -> Bool { item is ShareNode }

    @objc private func doubleClicked() {
        guard let n = outline.item(atRow: outline.clickedRow) as? ShareNode, n.isDir else { return }
        if outline.isItemExpanded(n) { outline.collapseItem(n) } else { outline.expandItem(n) }
    }

    func outlineView(_ outlineView: NSOutlineView, viewFor tableColumn: NSTableColumn?, item: Any) -> NSView? {
        let col = tableColumn?.identifier.rawValue ?? "name"
        if let e = item as? ShareExtraRow {
            guard col == "name" else { return nil }
            let v = ShareExtraCell()
            v.configure(e) { [weak self] in if let n = e.node { self?.load(n) } }
            return v
        }
        guard let n = item as? ShareNode else { return nil }
        switch col {
        case "name":
            let v = (outlineView.makeView(withIdentifier: ShareNameCell.id, owner: nil) as? ShareNameCell) ?? ShareNameCell()
            v.configure(n, state: tree.state(n)) { [weak self] in
                guard let self else { return }
                self.tree.set(n, on: self.tree.state(n) != .on)
                self.selectionChanged()
            }
            return v
        case "size":
            let l = UI.label(n.isDir ? "—" : Fmt.bytes(n.size), size: 12, color: Tok.fg2)
            l.alignment = .right
            l.font = .monospacedDigitSystemFont(ofSize: 12, weight: .regular)
            return wrap(l)
        default:
            let l = UI.label(n.entry["mod_time"].date.map { Self.dateFormat.string(from: $0) } ?? "—", size: 12, color: Tok.fg2)
            l.font = .monospacedDigitSystemFont(ofSize: 12, weight: .regular)
            return wrap(l)
        }
    }

    /// 修改日期列用紧凑写法（两种语言一致，列不会被截断）。
    private static let dateFormat: DateFormatter = {
        let f = DateFormatter()
        f.locale = Locale(identifier: "en_US_POSIX")
        f.dateFormat = "yyyy-MM-dd HH:mm"
        return f
    }()

    private func wrap(_ l: NSTextField) -> NSView {
        let v = NSTableCellView()
        l.translatesAutoresizingMaskIntoConstraints = false
        v.addSubview(l)
        NSLayoutConstraint.activate([
            l.leadingAnchor.constraint(equalTo: v.leadingAnchor),
            l.trailingAnchor.constraint(equalTo: v.trailingAnchor, constant: -4),
            l.centerYAnchor.constraint(equalTo: v.centerYAnchor),
        ])
        return v
    }

    // MARK: 选择

    private func selectionChanged() {
        for row in 0..<outline.numberOfRows {
            if let n = outline.item(atRow: row) as? ShareNode, let c = outline.view(atColumn: 0, row: row, makeIfNecessary: false) as? ShareNameCell {
                c.setState(tree.state(n))
            }
        }
        updateSelection()
        updateHint()
    }

    private func updateSelection() {
        let st = tree.state(tree.root)
        allBox.state = st == .on ? .on : st == .mixed ? .mixed : .off
        allBox.isEnabled = isLoaded
        let s = tree.summary()
        let info = result["info"]
        if !isLoaded {
            summaryLabel.stringValue = ""
        } else if s.items == 0 {
            summaryLabel.stringValue = tr("sopen.none_selected")
        } else if tree.allSelected {
            let total = info["total_size"].isNull ? -1 : info["total_size"].int64
            let size = total >= 0 ? Fmt.bytes(total) : (s.exact ? Fmt.bytes(s.size) : tr("sopen.at_least", ["size": Fmt.bytes(s.size)]))
            let count = info["file_count"].isNull ? -1 : info["file_count"].int64
            summaryLabel.stringValue = count >= 0 ? tr("sopen.all_selected_n", ["n": count, "size": size]) : tr("sopen.all_selected", ["size": size])
        } else {
            let size = s.exact ? Fmt.bytes(s.size) : tr("sopen.at_least", ["size": Fmt.bytes(s.size)])
            summaryLabel.stringValue = tr("sopen.selected", ["n": s.items, "size": size])
        }
        updateEnabled()
    }

    /// 选中内容的大小（全选时优先用分享信息里的总大小）。
    private var selectedBytes: (Int64, Bool) {
        let s = tree.summary()
        if tree.allSelected, !result["info"]["total_size"].isNull, result["info"]["total_size"].int64 >= 0 { return (result["info"]["total_size"].int64, true) }
        return (s.size, s.exact)
    }

    // MARK: 目标与中转

    private var isCross: Bool {
        let s = storageName(of: target)
        return !s.isEmpty && !canSaveTo.isEmpty && !canSaveTo.contains(s)
    }

    private func defaultTarget() -> String {
        if let s = suggestedTarget, canSaveTo.contains(storageName(of: s)) { return s }
        guard let first = canSaveTo.first else { return "" }
        return ShareTargets.last(first) ?? "/" + first
    }

    func setTarget(_ p: String) {
        target = p
        targetField.stringValue = p
        updateHint()
        updateEnabled()
    }

    private func pickTarget() {
        let picker = RemotePicker(title: tr("sopen.pick_target"), start: target.isEmpty ? "/" : target, ok: tr("common.choose"))
        picker.onPick = { [weak self] p in self?.setTarget(p) }
        picker.present(in: view.window)
    }

    private func updateHint() {
        let noSave = isLoaded && canSaveTo.isEmpty
        let cross = isLoaded && isCross
        hintBar.isHidden = !(noSave || cross)
        guard noSave || cross else { return }
        if noSave {
            hintIcon.image = sym("externaldrive.badge.plus", size: 14, weight: .medium)
            hintText.stringValue = tr("sopen.need_storage", ["name": providerName])
            relayLabel.isHidden = true
            relayPopup.isHidden = true
            hintButton.isHidden = false
            hintButton.title = tr("sopen.add_named", ["name": providerName])
        } else {
            hintIcon.image = sym("arrow.triangle.branch", size: 14, weight: .medium)
            let (bytes, exact) = selectedBytes
            var text = tr("sopen.cross", ["name": providerName])
            if tree.summary().items > 0 { text += tr(exact ? "sopen.traffic" : "sopen.traffic_min", ["size": Fmt.bytes(bytes)]) }
            hintText.stringValue = text
            relayLabel.isHidden = false
            relayPopup.isHidden = false
            hintButton.isHidden = true
        }
    }

    private func updateEnabled() {
        let s = storageName(of: target)
        changeButton.isEnabled = isLoaded
        conflictPopup.isEnabled = isLoaded
        okButton.isEnabled = isLoaded && !canSaveTo.isEmpty && !s.isEmpty && tree.summary().items > 0
    }

    // MARK: 转存

    private func save() async -> Bool {
        guard isLoaded else { return false }
        let paths = tree.selectedPaths()
        let req = ShareSaveRequest(text: parsedText, password: usedPassword, index: links.count > 1 ? index : nil,
                                   paths: paths, all: tree.allSelected, target: target, conflict: conflictPopup.selectedValue,
                                   via: isCross ? relayPopup.selectedValue : nil)
        do {
            let r = try await service.save(req)
            ShareTargets.remember(target)
            ShareOpen.started(r["task"], items: tree.allSelected ? -1 : paths.count)
            return true
        } catch {
            showError(errText(error))
            return false
        }
    }

    private func addStorage() {
        let text = linkField.stringValue
        let p = provider
        close()
        ShareOpen.addStorage(driver: p) { ShareOpen.present(text: text) }
    }

    // MARK: 自测用

    /// 展开分享内某个已加载的目录并等它加载完。
    func expand(_ path: String) async {
        guard let n = tree.find(path) else { return }
        if n.children == nil { load(n) }
        for _ in 0..<100 where n.loading { try? await Task.sleep(nanoseconds: 50_000_000) }
        outline.expandItem(n)
    }

    func check(_ paths: [String]) {
        for p in paths { if let n = tree.find(p) { tree.set(n, on: true) } }
        selectionChanged()
    }
}

/// 整表重载后回调（恢复展开状态）。
final class ShareOutlineView: NSOutlineView {
    var afterReload: (() -> Void)?
    override func reloadData() {
        super.reloadData()
        afterReload?()
    }
}

/// 树里的附加行：加载中 / 加载失败（重试）/ 加载更多。
final class ShareExtraRow {
    enum Kind { case loading, more, error }
    weak var node: ShareNode?
    let kind: Kind
    init(node: ShareNode, kind: Kind) { self.node = node; self.kind = kind }
}

/// 名称列：勾选框 + 图标 + 名称。
final class ShareNameCell: NSTableCellView {
    static let id = NSUserInterfaceItemIdentifier("share.name")
    private let box = NSButton(checkboxWithTitle: "", target: nil, action: nil)
    private let icon = NSImageView()
    private let label = UI.label("", size: 13, color: Tok.fg)
    private var toggle: (() -> Void)?

    init() {
        super.init(frame: .zero)
        identifier = Self.id
        box.allowsMixedState = true
        box.onAction { [weak self] _ in self?.toggle?() }
        icon.translatesAutoresizingMaskIntoConstraints = false
        icon.widthAnchor.constraint(equalToConstant: 18).isActive = true
        icon.heightAnchor.constraint(equalToConstant: 18).isActive = true
        let row = UI.hstack([box, icon, label], spacing: 6)
        row.translatesAutoresizingMaskIntoConstraints = false
        addSubview(row)
        NSLayoutConstraint.activate([
            row.leadingAnchor.constraint(equalTo: leadingAnchor),
            row.trailingAnchor.constraint(lessThanOrEqualTo: trailingAnchor),
            row.centerYAnchor.constraint(equalTo: centerYAnchor),
        ])
        label.setContentCompressionResistancePriority(.init(200), for: .horizontal)
    }
    required init?(coder: NSCoder) { fatalError() }

    func configure(_ n: ShareNode, state: ShareCheck, toggle: @escaping () -> Void) {
        self.toggle = toggle
        // 分享里的名字是外部数据：去掉控制字符再显示
        let name = String(n.name.unicodeScalars.filter { !CharacterSet.controlCharacters.contains($0) })
        label.stringValue = name
        label.toolTip = name
        icon.image = Glyph.image(for: ["name": JSON(name), "is_dir": JSON(n.isDir)], size: 18)
        box.setAccessibilityLabel(name)
        setState(state)
    }

    func setState(_ s: ShareCheck) {
        box.state = s == .on ? .on : s == .mixed ? .mixed : .off
    }
}

/// 附加行的单元格。
final class ShareExtraCell: NSTableCellView {
    func configure(_ e: ShareExtraRow, action: @escaping () -> Void) {
        let v: NSView
        switch e.kind {
        case .loading:
            let sp = NSProgressIndicator()
            sp.style = .spinning
            sp.controlSize = .small
            sp.startAnimation(nil)
            v = UI.hstack([sp, UI.label(tr("sopen.loading_dir"), size: 12, color: Tok.fg2)], spacing: 6)
        case .more:
            let b = UI.button(tr("sopen.load_more"), symbol: "chevron.down", style: .inline, action)
            b.controlSize = .small
            v = b
        case .error:
            let l = UI.label(e.node?.error ?? "", size: 12, color: Tok.danger)
            let b = UI.button(tr("common.retry"), style: .inline, action)
            b.controlSize = .small
            v = UI.hstack([l, b], spacing: 8)
        }
        v.translatesAutoresizingMaskIntoConstraints = false
        addSubview(v)
        NSLayoutConstraint.activate([
            v.leadingAnchor.constraint(equalTo: leadingAnchor, constant: 24),
            v.trailingAnchor.constraint(lessThanOrEqualTo: trailingAnchor),
            v.centerYAnchor.constraint(equalTo: centerYAnchor),
        ])
    }
}

/// 内容区里的状态面板：加载中、空、各种错误与对应操作。
final class ShareStatePanel: Surface {
    private let spinner = NSProgressIndicator()
    private let icon = NSImageView()
    private let title = UI.label("", size: 14, weight: .semibold, color: Tok.fg)
    private let detail = UI.label("", size: 12.5, color: Tok.fg2, wrap: true)
    private let buttons = NSStackView()
    private let stack: NSStackView
    /// 显示 / 隐藏时回调（对话框据此隐藏目录树，避免表头透出来）。
    var onVisibility: ((Bool) -> Void)?
    override var isHidden: Bool { didSet { if oldValue != isHidden { onVisibility?(!isHidden) } } }

    init() {
        stack = UI.vstack([], spacing: 10, align: .centerX)
        super.init(fill: Tok.surface, stroke: nil, radius: Tok.rSmall)
        spinner.style = .spinning
        spinner.controlSize = .regular
        title.alignment = .center
        detail.alignment = .center
        detail.preferredMaxLayoutWidth = 440
        buttons.orientation = .horizontal
        buttons.spacing = 8
        stack.setViews([spinner, icon, title, detail, buttons], in: .center)
        stack.setCustomSpacing(4, after: title)
        stack.setCustomSpacing(14, after: detail)
        stack.translatesAutoresizingMaskIntoConstraints = false
        addSubview(stack)
        NSLayoutConstraint.activate([
            stack.centerXAnchor.constraint(equalTo: centerXAnchor),
            stack.centerYAnchor.constraint(equalTo: centerYAnchor),
            stack.widthAnchor.constraint(lessThanOrEqualTo: widthAnchor, constant: -48),
        ])
    }
    required init?(coder: NSCoder) { fatalError() }

    func showLoading(_ text: String) {
        isHidden = false
        spinner.isHidden = false
        spinner.startAnimation(nil)
        icon.isHidden = true
        title.isHidden = true
        detail.isHidden = false
        detail.stringValue = text
        buttons.setViews([], in: .center)
        buttons.isHidden = true
    }

    func show(symbol: String, title t: String, detail d: String, tint: NSColor = Tok.fg3, actions: [(String, () -> Void)] = []) {
        isHidden = false
        spinner.stopAnimation(nil)
        spinner.isHidden = true
        icon.isHidden = false
        icon.image = sym(symbol, size: 30, weight: .light)
        icon.contentTintColor = tint
        title.isHidden = false
        title.stringValue = t
        detail.isHidden = d.isEmpty
        detail.stringValue = d
        let bs = actions.enumerated().map { i, a in
            let b = UI.button(a.0, a.1)
            if i == 0 && actions.count > 1 { b.bezelStyle = .rounded }
            return b
        }
        buttons.setViews(bs, in: .center)
        buttons.isHidden = bs.isEmpty
    }

    func hide() {
        spinner.stopAnimation(nil)
        isHidden = true
    }
}

/// 每个存储上次转存到的目录（界面偏好）。
enum ShareTargets {
    private static let key = "share_targets_v1"

    static func last(_ storage: String) -> String? {
        guard let p = (Prefs.d.dictionary(forKey: key) as? [String: String])?[storage], storageName(of: p) == storage else { return nil }
        return p
    }

    static func remember(_ path: String) {
        let s = storageName(of: path)
        guard !s.isEmpty else { return }
        var m = (Prefs.d.dictionary(forKey: key) as? [String: String]) ?? [:]
        m[s] = path
        Prefs.d.set(m, forKey: key)
    }
}

/// 入口：菜单 / 工具栏（⌘⇧O）与文件窗格里粘贴分享链接。
enum ShareOpen {
    /// 打开对话框。text 为空时尝试用剪贴板里的分享链接预填。
    static func present(text: String? = nil, suggestedTarget: String? = nil, in window: NSWindow? = nil) {
        if Dialog.suppressed { return }
        let w = window ?? App.mainWindow
        if let t = text, !t.isEmpty {
            ShareOpenSheet(text: t, suggestedTarget: suggestedTarget).present(in: w)
            return
        }
        let clip = NSPasteboard.general.string(forType: .string) ?? ""
        guard ShareText.mayContainLink(clip) else {
            ShareOpenSheet(text: "", suggestedTarget: suggestedTarget).present(in: w)
            return
        }
        Task {
            let links = ((try? await LiveShareService(client: AppState.shared.api).parse(text: clip))?["links"].array) ?? []
            ShareOpenSheet(text: links.isEmpty ? "" : clip, suggestedTarget: suggestedTarget).present(in: w)
        }
    }

    /// 文件窗格 ⌘V：剪贴板里没有文件而有文字、且文字里有分享链接时打开对话框。返回是否已处理。
    static func handlePaste(_ pb: NSPasteboard = .general, suggestedTarget: String?, in window: NSWindow?) async -> Bool {
        let types = pb.types ?? []
        if types.contains(FileClipboard.entryType) || types.contains(.fileURL) { return false }
        guard let text = pb.string(forType: .string), ShareText.mayContainLink(text) else { return false }
        guard let r = try? await LiveShareService(client: AppState.shared.api).parse(text: text), !r["links"].array.isEmpty else { return false }
        present(text: text, suggestedTarget: suggestedTarget, in: window)
        return true
    }

    /// 剪贴板里有文字（且没有文件）：⌘V 菜单项此时也可用。
    static var clipboardHasText: Bool {
        let types = NSPasteboard.general.types ?? []
        return types.contains(.string) && !types.contains(FileClipboard.entryType) && !types.contains(.fileURL)
    }

    /// 转存任务已创建：放进进行中的任务（传输浮层立即显示），在文件页给提示，否则打开传输页。
    static func started(_ task: JSON, items: Int) {
        let st = AppState.shared
        let id = task["id"].str
        if !id.isEmpty {
            st.running[id] = task
            st.changed.emit(())
        }
        if let f = App.main?.current as? FilesPage {
            f.toast(items < 0 ? tr("sopen.started_all") : tr("sopen.started", ["n": items]))
        } else {
            App.delegate?.show(page: "transfers")
        }
    }

    /// 引导添加该网盘的存储；保存后回调（重新打开分享对话框）。
    static func addStorage(driver id: String, then: @escaping () -> Void) {
        Task {
            if AppState.shared.drivers.isEmpty { await AppState.shared.loadDrivers() }
            guard let d = StoragesPage.driver(id) else { App.delegate?.showSettings("storages"); return }
            let e = StorageEditor(driver: d, storage: nil)
            e.onSaved = {
                Task { await AppState.shared.refreshRoot() }
                then()
            }
            e.present(in: App.mainWindow)
        }
    }
}
