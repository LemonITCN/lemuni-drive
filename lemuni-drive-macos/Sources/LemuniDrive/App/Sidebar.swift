import AppKit
import LemuniDriveKit

/// 侧栏条目。
final class SideItem: NSObject {
    let id: String
    let title: String
    let symbol: String
    var children: [SideItem] = []
    var isGroup = false
    /// 文件页条目：统一路径。
    var path: String?
    var badge = ""
    var tint: NSColor?
    var attention = false
    /// 根目录条目（存储 / 远程服务器）原始数据：右键菜单用。
    var entry: JSON = .null
    /// 远程服务器：可以展开为它的存储。
    var expandable = false

    init(id: String, title: String, symbol: String = "", group: Bool = false) {
        self.id = id; self.title = title; self.symbol = symbol; self.isGroup = group
    }
}

/// 侧栏（docs/desktop.md §6.1）：
///   位置：全部文件、每个存储（状态；需要重新登录醒目标记；右键 重新登录 / 编辑 / 在设置中管理）、每个远程服务器（展开为它的存储），末尾「添加存储…」；
///   文件：传输、回收站、定时任务；
///   底部：当前身份与齿轮（打开设置窗口）。存储、挂载、远程服务器等管理页都在设置窗口里，不占侧栏。
final class SidebarController: NSViewController, NSOutlineViewDataSource, NSOutlineViewDelegate, NSMenuDelegate {
    let outline = NSOutlineView()
    private var groups: [SideItem] = []
    var onSelect: ((String, String?) -> Void)?
    private var suppress = false
    private var selectedKey = "files:/"
    private let footer = NSStackView()
    /// 远程服务器展开后的存储（按远程服务器路径缓存）。
    private var remoteKids: [String: [JSON]] = [:]
    private var expanded: Set<String> = []

    override func loadView() {
        let v = NSView()
        outline.headerView = nil
        outline.style = .sourceList
        outline.floatsGroupRows = false
        outline.rowSizeStyle = .default
        outline.indentationPerLevel = 12
        outline.dataSource = self
        outline.delegate = self
        let col = NSTableColumn(identifier: .init("main"))
        outline.addTableColumn(col)
        outline.outlineTableColumn = col
        let menu = NSMenu()
        menu.delegate = self
        outline.menu = menu
        let sv = NSScrollView()
        sv.documentView = outline
        sv.hasVerticalScroller = true
        sv.autohidesScrollers = true
        sv.drawsBackground = false
        footer.orientation = .horizontal
        footer.spacing = 6
        footer.edgeInsets = NSEdgeInsets(top: 6, left: 14, bottom: 8, right: 8)
        let stack = UI.vstack([sv, UI.separator(), footer], spacing: 0)
        for x in [sv, footer] as [NSView] { x.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true }
        sv.setContentHuggingPriority(.init(1), for: .vertical)
        stack.translatesAutoresizingMaskIntoConstraints = false
        v.addSubview(stack)
        NSLayoutConstraint.activate([
            stack.leadingAnchor.constraint(equalTo: v.leadingAnchor),
            stack.trailingAnchor.constraint(equalTo: v.trailingAnchor),
            stack.topAnchor.constraint(equalTo: v.safeAreaLayoutGuide.topAnchor),
            stack.bottomAnchor.constraint(equalTo: v.bottomAnchor),
        ])
        view = v
        reload()
    }

    private func entryItem(_ e: JSON) -> SideItem {
        let isRemote = e["kind"].str == "remote"
        let it = SideItem(id: "files", title: e["name"].str, symbol: isRemote ? "server.rack" : Icons.driver(e["driver"].str))
        it.path = e["path"].str
        it.entry = e
        let status = e["status"].str
        if status == "auth_expired" || status == "needs_login" { it.attention = true; it.tint = .systemOrange }
        else if status == "error" { it.attention = true; it.tint = .systemRed }
        else if status == "disabled" { it.tint = .tertiaryLabelColor }
        return it
    }

    private func build() -> [SideItem] {
        let st = AppState.shared
        let locations = SideItem(id: "g.locations", title: tr("side.locations"), group: true)
        let all = SideItem(id: "files", title: tr("side.all_files"), symbol: "square.grid.2x2")
        all.path = "/"
        locations.children = [all]
        for e in st.rootEntries {
            let it = entryItem(e)
            if e["kind"].str == "remote" {
                it.expandable = true
                it.children = (remoteKids[e["path"].str] ?? []).map(entryItem)
            }
            locations.children.append(it)
        }
        let add = SideItem(id: "add_storage", title: tr("side.add_storage"), symbol: "plus.circle")
        add.tint = .secondaryLabelColor
        locations.children.append(add)
        let files = SideItem(id: "g.files", title: tr("side.files"), group: true)
        let transfers = SideItem(id: "transfers", title: tr("nav.transfers"), symbol: "arrow.up.arrow.down")
        let n = st.running.count + st.uploads.active.count
        transfers.badge = n > 0 ? String(n) : ""
        files.children = [transfers, SideItem(id: "trash", title: tr("nav.trash"), symbol: "trash")]
        if st.has("jobs") { files.children.append(SideItem(id: "jobs", title: tr("nav.jobs"), symbol: "calendar.badge.clock")) }
        return [locations, files]
    }

    func reload() {
        guard isViewLoaded else { return }
        groups = build()
        suppress = true
        outline.reloadData()
        for g in groups { outline.expandItem(g) }
        for g in groups { for c in g.children where c.expandable && expanded.contains(c.path ?? "") { outline.expandItem(c) } }
        restoreSelection()
        suppress = false
        refreshFooter()
    }

    private func key(_ it: SideItem) -> String { it.id == "files" ? "files:" + (it.path ?? "/") : it.id }

    private func allItems() -> [SideItem] { groups.flatMap { $0.children + $0.children.flatMap(\.children) } }

    func select(id: String, path: String?) {
        if id == "files" {
            // 文件页：选中路径所在的位置（远程服务器下的存储 / 存储 / 远程服务器），否则「全部文件」
            let comps = path.map { Paths.components($0) } ?? []
            let candidates = [comps.count >= 2 ? "/" + comps[0] + "/" + comps[1] : nil, comps.first.map { "/" + $0 }].compactMap { $0 }
            let keys = Set(allItems().map(key))
            selectedKey = candidates.map { "files:" + $0 }.first(where: keys.contains) ?? "files:/"
        } else {
            selectedKey = id
        }
        suppress = true
        restoreSelection()
        suppress = false
    }

    private func restoreSelection() {
        for r in 0..<outline.numberOfRows {
            if let it = outline.item(atRow: r) as? SideItem, !it.isGroup, key(it) == selectedKey {
                outline.selectRowIndexes(IndexSet(integer: r), byExtendingSelection: false)
                return
            }
        }
        outline.deselectAll(nil)
    }

    private func refreshFooter() {
        let st = AppState.shared
        var views: [NSView] = []
        if let m = st.managing {
            let icon = NSImageView(image: sym("server.rack", size: 13) ?? NSImage())
            icon.contentTintColor = .controlAccentColor
            let back = UI.button(tr("banner.back_local")) { App.delegate?.stopManaging() }
            back.controlSize = .small
            views = [icon, UI.label(m["name"].str, size: 12, weight: .medium), UI.spacer(), back]
        } else {
            let icon = NSImageView(image: sym("person.crop.circle", size: 14) ?? NSImage())
            icon.contentTintColor = .secondaryLabelColor
            let who = st.info["local_owner"].bool ? tr("side.local_owner") : st.info["user"]["username"].str
            let name = UI.label(who, size: 12, color: .secondaryLabelColor)
            name.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
            views = [icon, name, UI.spacer()]
        }
        let gear = NSButton(image: sym("gearshape", size: 14) ?? NSImage(), target: nil, action: nil)
        gear.isBordered = false
        gear.bezelStyle = .inline
        gear.contentTintColor = .secondaryLabelColor
        gear.toolTip = tr("menu.settings").replacingOccurrences(of: "…", with: "")
        gear.setAccessibilityLabel(gear.toolTip)
        gear.onAction { _ in App.delegate?.showSettings() }
        views.append(gear)
        footer.setViews(views, in: .leading)
    }

    // MARK: 「添加存储…」

    private func showAddMenu(row: Int) {
        let m = StoragesPage.addMenu { d in
            let e = StorageEditor(driver: d, storage: nil)
            e.onSaved = {
                Task { await AppState.shared.refreshRoot() }
                (App.settings?.page("storages") as? StoragesPage)?.reload()
            }
            e.present(in: App.mainWindow)
        }
        let r = row >= 0 ? outline.rect(ofRow: row) : .zero
        m.popUp(positioning: nil, at: NSPoint(x: r.minX + 24, y: r.maxY), in: outline)
    }

    // MARK: 右键菜单

    func menuNeedsUpdate(_ menu: NSMenu) {
        menu.removeAllItems()
        guard outline.clickedRow >= 0, let it = outline.item(atRow: outline.clickedRow) as? SideItem else { return }
        let e = it.entry
        let win = App.mainWindow
        switch e["kind"].str {
        case "storage":
            let name = e["name"].str
            let d = StoragesPage.driver(e["driver"].str)
            // 远程服务器下的存储由服务器管理：只给浏览
            let remoteChild = (it.path.map { Paths.components($0).count } ?? 0) > 1
            if !remoteChild {
                if d.map({ !$0["auth"]["modes"].array.isEmpty }) ?? false {
                    menu.addItem(NSMenuItem(tr("storages.relogin"), symbol: "person.badge.key") { StoragesPage.open(name: name, relogin: true, in: win) })
                }
                menu.addItem(NSMenuItem(tr("common.edit") + "…", symbol: "pencil") { StoragesPage.open(name: name, relogin: false, in: win) })
                menu.addItem(.separator())
                menu.addItem(NSMenuItem(tr("side.manage_in_settings"), symbol: "gearshape") { App.delegate?.showSettings("storages") })
            }
            menu.addItem(NSMenuItem(tr("files.copy_path"), symbol: "link") { Clipboard.copy(e["path"].str) })
        case "remote":
            menu.addItem(NSMenuItem(tr("side.manage_in_settings"), symbol: "gearshape") { App.delegate?.showSettings("remotes") })
            menu.addItem(NSMenuItem(tr("files.copy_path"), symbol: "link") { Clipboard.copy(e["path"].str) })
        default:
            if it.id == "add_storage" { menu.addItem(NSMenuItem(tr("side.manage_in_settings"), symbol: "gearshape") { App.delegate?.showSettings("storages") }) }
        }
    }

    // MARK: 数据源

    func outlineView(_ outlineView: NSOutlineView, numberOfChildrenOfItem item: Any?) -> Int {
        (item as? SideItem)?.children.count ?? groups.count
    }
    func outlineView(_ outlineView: NSOutlineView, child index: Int, ofItem item: Any?) -> Any {
        (item as? SideItem)?.children[index] ?? groups[index]
    }
    func outlineView(_ outlineView: NSOutlineView, isItemExpandable item: Any) -> Bool {
        guard let it = item as? SideItem else { return false }
        return it.isGroup || it.expandable
    }
    func outlineView(_ outlineView: NSOutlineView, isGroupItem item: Any) -> Bool { (item as? SideItem)?.isGroup ?? false }
    func outlineView(_ outlineView: NSOutlineView, shouldSelectItem item: Any) -> Bool { !((item as? SideItem)?.isGroup ?? true) }
    func outlineView(_ outlineView: NSOutlineView, shouldShowOutlineCellForItem item: Any) -> Bool { (item as? SideItem)?.expandable ?? false }

    func outlineViewItemWillExpand(_ notification: Notification) {
        guard let it = notification.userInfo?["NSObject"] as? SideItem, it.expandable, let p = it.path else { return }
        expanded.insert(p)
        guard remoteKids[p] == nil else { return }
        remoteKids[p] = []
        Task {
            if let r = try? await AppState.shared.api.get("/fs/list", ["path": p]) {
                remoteKids[p] = r.items.filter { $0["is_dir"].bool }
                reload()
            }
        }
    }

    func outlineViewItemDidCollapse(_ notification: Notification) {
        guard let it = notification.userInfo?["NSObject"] as? SideItem, let p = it.path else { return }
        expanded.remove(p)
    }

    func outlineView(_ outlineView: NSOutlineView, viewFor tableColumn: NSTableColumn?, item: Any) -> NSView? {
        guard let it = item as? SideItem else { return nil }
        if it.isGroup {
            let c = NSTableCellView()
            let l = UI.label(it.title, size: 11, weight: .semibold, color: .secondaryLabelColor)
            c.textField = l
            UI.pin(l, in: c, insets: NSEdgeInsets(top: 4, left: 2, bottom: 2, right: 2))
            return c
        }
        let c = NSTableCellView()
        let iv = NSImageView(image: sym(it.symbol, size: 14) ?? NSImage())
        iv.contentTintColor = it.tint ?? .controlAccentColor
        let tf = UI.label(it.title, size: 13, color: it.id == "add_storage" ? .secondaryLabelColor : .labelColor)
        c.imageView = iv
        c.textField = tf
        var views: [NSView] = [iv, tf, UI.spacer()]
        if it.attention {
            let w = NSImageView(image: sym("exclamationmark.circle.fill", size: 12) ?? NSImage())
            w.contentTintColor = it.tint
            w.toolTip = it.tint == .systemOrange ? tr("files.needs_login") : (it.entry["status_message"].string ?? tr("files.status_error"))
            views.append(w)
        }
        if !it.badge.isEmpty {
            let b = UI.label(it.badge, size: 11, weight: .medium, color: .secondaryLabelColor)
            views.append(b)
        }
        let row = UI.hstack(views, spacing: 6)
        iv.widthAnchor.constraint(equalToConstant: 18).isActive = true
        UI.pin(row, in: c, insets: NSEdgeInsets(top: 0, left: 2, bottom: 0, right: 6))
        c.setAccessibilityLabel(it.title)
        return c
    }

    func outlineViewSelectionDidChange(_ notification: Notification) {
        guard !suppress, let it = outline.item(atRow: outline.selectedRow) as? SideItem else { return }
        if it.id == "add_storage" {
            // 不是一个页面：弹出驱动菜单，选中状态回到原来的位置
            let row = outline.selectedRow
            suppress = true
            restoreSelection()
            suppress = false
            DispatchQueue.main.async { [weak self] in self?.showAddMenu(row: row) }
            return
        }
        selectedKey = key(it)
        onSelect?(it.id, it.path)
    }
}

/// 图标：存储按驱动分组，文件按类型（系统图标，与 Finder 一致）。
enum Icons {
    static func driver(_ id: String) -> String {
        switch id {
        case "baidu", "aliyundrive": return "cloud"
        case "s3", "oss", "cos": return "shippingbox"
        case "webdav", "sftp", "ftp", "smb": return "network"
        case "local": return "internaldrive"
        case "lemuni": return "server.rack"
        default: return "externaldrive"
        }
    }

    private static var cache: [String: NSImage] = [:]

    /// 文件 / 目录图标：用系统按扩展名给的图标（与 Finder 一致）。
    static func file(_ e: JSON, size: CGFloat = 16) -> NSImage {
        if e["kind"].str == "storage" || e["kind"].str == "remote" {
            let s = e["kind"].str == "remote" ? "server.rack" : driver(e["driver"].str)
            return sym(s, size: size * 0.8) ?? NSImage()
        }
        let ext = e["is_dir"].bool ? "/dir" : (e["name"].str as NSString).pathExtension.lowercased()
        let k = "\(ext)@\(size)"
        if let i = cache[k] { return i }
        let img: NSImage
        if e["is_dir"].bool {
            img = NSWorkspace.shared.icon(for: .folder)
        } else if let t = UTType(filenameExtension: ext) {
            img = NSWorkspace.shared.icon(for: t)
        } else {
            img = NSWorkspace.shared.icon(for: .data)
        }
        let copy = img.copy() as! NSImage
        copy.size = NSSize(width: size, height: size)
        cache[k] = copy
        return copy
    }

    /// 文件种类说明（「种类」列）。
    static func kind(_ e: JSON) -> String {
        if e["kind"].str == "storage" { return tr("files.kind_storage") }
        if e["kind"].str == "remote" { return tr("files.kind_remote") }
        if e["is_dir"].bool { return tr("files.kind_folder") }
        let ext = (e["name"].str as NSString).pathExtension
        if let t = UTType(filenameExtension: ext), let d = t.localizedDescription { return d }
        return ext.isEmpty ? tr("files.kind_file") : ext.uppercased()
    }
}

import UniformTypeIdentifiers
