import AppKit
import LemuniDriveKit

extension App {
    static weak var settings: SettingsWindowController?
}

/// 设置窗口（docs/desktop.md §6.1，「LemuniDrive → 设置…」⌘,）：顶部图标标签页（NSToolbar，偏好设置样式），
/// 依次为 通用、存储、挂载、远程服务器、Web 端、账号与授权、MCP 令牌、审计、高级、关于。
/// 「管」存储的功能都在这里，主窗口侧栏只放位置与文件。「管理服务器」模式下顶部显示服务器名与「返回本机」，各页数据经代理取得。
final class SettingsWindowController: NSWindowController, NSToolbarDelegate, NSWindowDelegate {
    /// 标签页与图标。
    static let symbols: [String: String] = [
        "general": "gearshape", "appearance": "paintpalette", "storages": "externaldrive", "mounts": "externaldrive.connected.to.line.below",
        "remotes": "server.rack", "server": "globe", "users": "person.2", "tokens": "key", "audit": "list.bullet.rectangle",
        "advanced": "slider.horizontal.3", "about": "info.circle",
    ]

    private(set) var pages: [String: Page] = [:]
    private(set) var current: Page?
    private(set) var tabs: [String] = []
    private let banners = NSStackView()
    private let actionsRow = NSStackView()
    private let actionsWrap = NSView()
    private let host = NSView()
    private let offscreen: Bool

    init(offscreen: Bool = false) {
        self.offscreen = offscreen
        let w = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 940, height: 620),
                         styleMask: [.titled, .closable, .miniaturizable, .resizable],
                         backing: .buffered, defer: offscreen)
        w.minSize = NSSize(width: 860, height: 520)
        w.toolbarStyle = .preference
        w.isReleasedWhenClosed = false
        super.init(window: w)
        w.delegate = self
        let root = NSView()
        banners.orientation = .vertical
        banners.spacing = 0
        actionsRow.orientation = .horizontal
        actionsRow.spacing = 6
        UI.pin(actionsRow, in: actionsWrap, insets: NSEdgeInsets(top: 10, left: 16, bottom: 6, right: 16))
        let stack = UI.vstack([banners, actionsWrap, host], spacing: 0)
        for v in [banners, actionsWrap, host] { v.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true }
        host.setContentHuggingPriority(.init(1), for: .vertical)
        UI.pin(stack, in: root)
        let vc = NSViewController()
        vc.view = root
        w.contentViewController = vc
        w.setContentSize(NSSize(width: 940, height: 620))
        if !offscreen {
            w.setFrameAutosaveName("LemuniDrive.settings")
            if !w.setFrameUsingName("LemuniDrive.settings") { w.center() }
        }
        App.settings = self
        rebuildTabs()
        refreshBanners()
        AppState.shared.changed.on(self) { [weak self] in self?.stateChanged() }
    }
    required init?(coder: NSCoder) { fatalError() }

    /// 当前身份能看到的标签页（与原来侧栏的显示条件一致）。
    static func visibleTabs() -> [String] {
        let st = AppState.shared
        let admin = st.isAdmin
        var t = ["general", "appearance", "storages"]
        if admin && st.has("mounts") { t.append("mounts") }
        if st.isLocalOwner || (!st.isManaging && admin) { t.append("remotes") }
        if admin { t.append("server") }
        if admin { t.append("users") }
        t.append("tokens")
        if admin { t += ["audit", "advanced"] }
        t.append("about")
        return t
    }

    private func rebuildTabs() {
        let t = Self.visibleTabs()
        guard t != tabs else { return }
        tabs = t
        let tb = NSToolbar(identifier: "LemuniDrive.settings." + (offscreen ? "offscreen." : "") + t.joined(separator: "."))
        tb.delegate = self
        tb.displayMode = .iconAndLabel
        tb.allowsUserCustomization = false
        window?.toolbar = tb
        if let c = current, t.contains(c.pageID) { tb.selectedItemIdentifier = .init(c.pageID) }
        else if current != nil { select("general") }
    }

    private func stateChanged() {
        rebuildTabs()
        refreshBanners()
    }

    // MARK: 页面

    func page(_ id: String) -> Page {
        if let p = pages[id] { return p }
        let p: Page
        switch id {
        case "appearance": p = AppearancePage()
        case "storages": p = StoragesPage()
        case "mounts": p = MountsPage()
        case "remotes": p = RemotesPage()
        case "users": p = UsersPage()
        case "tokens": p = TokensPage()
        case "audit": p = AuditPage()
        case "about": p = AboutPage()
        case "server", "advanced": p = SettingsPage(id)
        default: p = SettingsPage("general")
        }
        pages[id] = p
        return p
    }

    /// 切到某个标签页（不在当前身份可见范围内时退回「通用」）。
    func select(_ id: String) {
        let id = tabs.contains(id) ? id : "general"
        let p = page(id)
        if current !== p {
            current?.view.removeFromSuperview()
            current = p
            UI.pin(p.view, in: host)
        }
        // 不依赖 viewWillAppear：离屏自测时窗口不上屏
        if !p.loaded { p.loaded = true; p.reload() }
        window?.toolbar?.selectedItemIdentifier = .init(id)
        window?.title = p.pageTitle
        refreshActions(for: p)
    }

    /// 页面的工具按钮放在内容区顶部右侧（设置窗口的工具栏是标签页）。
    func refreshActions(for p: Page) {
        guard p === current else { return }
        let a = p.actions
        actionsRow.setViews([UI.spacer()] + a, in: .leading)
        actionsWrap.isHidden = a.isEmpty
    }

    /// 管理模式切换后，各页的数据来源变了：丢掉缓存的页面重新建。
    func resetPages() {
        let id = current?.pageID ?? "general"
        current?.view.removeFromSuperview()
        pages.removeAll()
        current = nil
        rebuildTabs()
        select(id)
        refreshBanners()
    }

    func refreshBanners() {
        var views: [NSView] = []
        if let m = AppState.shared.managing {
            views.append(Banner(symbol: "server.rack", text: tr("banner.managing", ["name": m["name"].str]), tint: .controlAccentColor, button: tr("banner.back_local")) {
                App.delegate?.stopManaging()
            })
        }
        banners.setViews(views, in: .top)
        for v in views { v.widthAnchor.constraint(equalTo: banners.widthAnchor).isActive = true }
    }

    // MARK: 工具栏（标签页）

    func toolbarDefaultItemIdentifiers(_ toolbar: NSToolbar) -> [NSToolbarItem.Identifier] { tabs.map { .init($0) } }
    func toolbarAllowedItemIdentifiers(_ toolbar: NSToolbar) -> [NSToolbarItem.Identifier] { toolbarDefaultItemIdentifiers(toolbar) }
    func toolbarSelectableItemIdentifiers(_ toolbar: NSToolbar) -> [NSToolbarItem.Identifier] { toolbarDefaultItemIdentifiers(toolbar) }

    func toolbar(_ toolbar: NSToolbar, itemForItemIdentifier id: NSToolbarItem.Identifier, willBeInsertedIntoToolbar flag: Bool) -> NSToolbarItem? {
        let it = NSToolbarItem(itemIdentifier: id)
        it.label = tr("nav." + id.rawValue)
        it.paletteLabel = it.label
        it.toolTip = it.label
        it.image = sym(Self.symbols[id.rawValue] ?? "gearshape", size: 17)
        it.target = self
        it.action = #selector(tabClicked(_:))
        return it
    }

    @objc private func tabClicked(_ sender: NSToolbarItem) { select(sender.itemIdentifier.rawValue) }
}
