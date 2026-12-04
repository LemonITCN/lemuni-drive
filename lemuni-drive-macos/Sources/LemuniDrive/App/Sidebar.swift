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

    init(id: String, title: String, symbol: String = "", group: Bool = false) {
        self.id = id; self.title = title; self.symbol = symbol; self.isGroup = group
    }
}

/// 侧栏（desktop.md §6.1）：位置（全部文件、各存储与远程服务器）、文件、存储、管理四组，底部是当前身份。
final class SidebarController: NSViewController, NSOutlineViewDataSource, NSOutlineViewDelegate {
    let outline = NSOutlineView()
    private var groups: [SideItem] = []
    var onSelect: ((String, String?) -> Void)?
    private var suppress = false
    private var selectedKey = "files:/"
    private let footer = NSStackView()

    override func loadView() {
        let v = NSView()
        outline.headerView = nil
        outline.style = .sourceList
        outline.floatsGroupRows = false
        outline.rowSizeStyle = .default
        outline.indentationPerLevel = 0
        outline.dataSource = self
        outline.delegate = self
        let col = NSTableColumn(identifier: .init("main"))
        outline.addTableColumn(col)
        outline.outlineTableColumn = col
        let sv = NSScrollView()
        sv.documentView = outline
        sv.hasVerticalScroller = true
        sv.autohidesScrollers = true
        sv.drawsBackground = false
        footer.orientation = .horizontal
        footer.spacing = 6
        footer.edgeInsets = NSEdgeInsets(top: 8, left: 14, bottom: 10, right: 10)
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

    private func build() -> [SideItem] {
        let st = AppState.shared
        let admin = st.isAdmin
        let locations = SideItem(id: "g.locations", title: tr("side.locations"), group: true)
        let all = SideItem(id: "files", title: tr("side.all_files"), symbol: "square.grid.2x2")
        all.path = "/"
        locations.children = [all]
        for e in st.rootEntries {
            let isRemote = e["kind"].str == "remote"
            let it = SideItem(id: "files", title: e["name"].str, symbol: isRemote ? "server.rack" : Icons.driver(e["driver"].str))
            it.path = e["path"].str
            let status = e["status"].str
            if status == "auth_expired" { it.attention = true; it.tint = .systemOrange }
            else if status == "error" { it.attention = true; it.tint = .systemRed }
            else if status == "disabled" { it.tint = .tertiaryLabelColor }
            locations.children.append(it)
        }
        let files = SideItem(id: "g.files", title: tr("side.files"), group: true)
        let transfers = SideItem(id: "transfers", title: tr("nav.transfers"), symbol: "arrow.up.arrow.down")
        let n = st.running.count + st.uploads.active.count
        transfers.badge = n > 0 ? String(n) : ""
        files.children = [transfers, SideItem(id: "trash", title: tr("nav.trash"), symbol: "trash")]
        if st.has("jobs") { files.children.append(SideItem(id: "jobs", title: tr("nav.jobs"), symbol: "calendar.badge.clock")) }
        let storage = SideItem(id: "g.storage", title: tr("side.storage"), group: true)
        storage.children = [SideItem(id: "storages", title: tr("nav.storages"), symbol: "externaldrive")]
        if admin && st.has("mounts") { storage.children.append(SideItem(id: "mounts", title: tr("nav.mounts"), symbol: "externaldrive.connected.to.line.below")) }
        if st.isLocalOwner || (!st.isManaging && admin) { storage.children.append(SideItem(id: "remotes", title: tr("nav.remotes"), symbol: "server.rack")) }
        let manage = SideItem(id: "g.admin", title: tr("side.admin"), group: true)
        if admin { manage.children.append(SideItem(id: "users", title: tr("nav.users"), symbol: "person.2")) }
        manage.children.append(SideItem(id: "tokens", title: tr("nav.tokens"), symbol: "key"))
        if admin {
            manage.children.append(SideItem(id: "audit", title: tr("nav.audit"), symbol: "list.bullet.rectangle"))
            manage.children.append(SideItem(id: "settings", title: tr("nav.settings"), symbol: "gearshape"))
        }
        manage.children.append(SideItem(id: "about", title: tr("nav.about"), symbol: "info.circle"))
        return [locations, files, storage, manage]
    }

    func reload() {
        guard isViewLoaded else { return }
        groups = build()
        suppress = true
        outline.reloadData()
        for g in groups { outline.expandItem(g) }
        restoreSelection()
        suppress = false
        refreshFooter()
    }

    private func key(_ it: SideItem) -> String { it.id == "files" ? "files:" + (it.path ?? "/") : it.id }

    func select(id: String, path: String?) {
        if id == "files" {
            // 文件页：选中路径所在的位置（存储 / 远程服务器），否则「全部文件」
            let top = path.map { Paths.components($0).first.map { "/" + $0 } ?? "/" } ?? "/"
            selectedKey = "files:" + top
            if !groups.flatMap(\.children).contains(where: { key($0) == selectedKey }) { selectedKey = "files:/" }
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
            views = [icon, UI.label(m["name"].str, size: 12, weight: .medium), UI.spacer(),
                     UI.button(tr("banner.back_local")) { App.delegate?.stopManaging() }]
            (views.last as? NSButton)?.controlSize = .small
        } else {
            let icon = NSImageView(image: sym("person.crop.circle", size: 14) ?? NSImage())
            icon.contentTintColor = .secondaryLabelColor
            let who = st.info["local_owner"].bool ? tr("side.local_owner") : st.info["user"]["username"].str
            views = [icon, UI.label(who, size: 12, color: .secondaryLabelColor), UI.spacer()]
        }
        footer.setViews(views, in: .leading)
    }

    // MARK: 数据源

    func outlineView(_ outlineView: NSOutlineView, numberOfChildrenOfItem item: Any?) -> Int {
        (item as? SideItem)?.children.count ?? groups.count
    }
    func outlineView(_ outlineView: NSOutlineView, child index: Int, ofItem item: Any?) -> Any {
        (item as? SideItem)?.children[index] ?? groups[index]
    }
    func outlineView(_ outlineView: NSOutlineView, isItemExpandable item: Any) -> Bool { (item as? SideItem)?.isGroup ?? false }
    func outlineView(_ outlineView: NSOutlineView, isGroupItem item: Any) -> Bool { (item as? SideItem)?.isGroup ?? false }
    func outlineView(_ outlineView: NSOutlineView, shouldSelectItem item: Any) -> Bool { !((item as? SideItem)?.isGroup ?? true) }
    func outlineView(_ outlineView: NSOutlineView, shouldShowOutlineCellForItem item: Any) -> Bool { false }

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
        let tf = UI.label(it.title, size: 13)
        c.imageView = iv
        c.textField = tf
        var views: [NSView] = [iv, tf, UI.spacer()]
        if it.attention {
            let w = NSImageView(image: sym("exclamationmark.circle.fill", size: 12) ?? NSImage())
            w.contentTintColor = it.tint
            w.toolTip = tr("files.needs_login")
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
