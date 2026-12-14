import AppKit
import LemuniDriveKit

/// 页面基类：内容区里的一页。工具栏右侧的按钮由页面提供（actions），搜索框按 searchable 显示。
class Page: NSViewController {
    let pageID: String
    let stateView = StateView()
    var loaded = false
    /// 最近一次加载是否完成（自测用来等页面就绪）。
    var ready = false
    private var hasData = false

    init(_ id: String) {
        pageID = id
        super.init(nibName: nil, bundle: nil)
    }
    required init?(coder: NSCoder) { fatalError() }

    var pageTitle: String { tr("nav." + pageID) }
    var subtitle: String { "" }
    var actions: [NSView] { [] }
    var searchable: Bool { false }
    func search(_ q: String) {}
    var api: LemuniClient { AppState.shared.api }
    var window: NSWindow? { view.window ?? App.mainWindow }

    override func loadView() {
        let v = NSView()
        view = v
        build()
        UI.pin(stateView, in: v)
        stateView.isHidden = true
    }

    /// 子类构建界面。
    func build() {}
    /// 子类加载数据。
    func reload() {}

    /// 页面的 actions 变了（例如驱动列表加载完）：让所在窗口（主窗口或设置窗口）重新放工具按钮。
    func actionsChanged() {
        if App.main?.current === self { App.main?.refreshToolbar() }
        App.settings?.refreshActions(for: self)
    }

    override func viewWillAppear() {
        super.viewWillAppear()
        if !loaded { loaded = true; reload() }
    }

    /// 包一层 do / catch：失败时在列表区域就地显示错误与重试。
    func load(_ fn: @escaping () async throws -> Void) {
        ready = false
        if !hasData { stateView.loading() }
        Task {
            do {
                try await fn()
                if stateView.isLoading { stateView.hide() }
                hasData = true
                ready = true
            } catch {
                stateView.error(error) { self.reload() }
                ready = true
            }
        }
    }

    /// 操作类调用：失败时弹提示，成功后刷新。
    func run(_ fn: @escaping () async throws -> Void, refresh: Bool = true) {
        Task {
            do {
                try await fn()
                if refresh { reload() }
            } catch {
                Dialog.error(error, in: window)
            }
        }
    }

    /// 标准的「工具栏 + 表格」布局：上方可选的筛选条，下方表格。
    func tableLayout(_ table: DataTable, header: NSView? = nil, footer: NSView? = nil) {
        var views: [NSView] = []
        if let h = header {
            let wrap = NSView()
            UI.pin(h, in: wrap, insets: NSEdgeInsets(top: 10, left: 16, bottom: 8, right: 16))
            views.append(wrap)
        }
        views.append(table.scroll)
        if let f = footer {
            let wrap = NSView()
            UI.pin(f, in: wrap, insets: NSEdgeInsets(top: 6, left: 16, bottom: 8, right: 16))
            views.append(UI.separator())
            views.append(wrap)
        }
        let stack = UI.vstack(views, spacing: 0, align: .leading)
        for v in views { v.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true }
        table.scroll.setContentHuggingPriority(.init(1), for: .vertical)
        UI.pin(stack, in: view)
    }

    /// 页面数据为空时的空状态。
    func showEmpty(_ rows: [JSON], symbol: String, text: String, detail: String = "", action: (String, () -> Void)? = nil) {
        if rows.isEmpty { stateView.empty(symbol, text, detail: detail, action: action) } else { stateView.hide() }
    }
}

/// 主窗口（desktop.md §6.1）：左侧边栏 + 右侧内容（顶部横条 + 页面），统一标题栏工具栏。
/// 主窗口只用来「用」存储：文件、传输、回收站、定时任务；存储、挂载、远程服务器等管理页都在设置窗口里（SettingsWindowController）。
final class MainWindowController: NSWindowController, NSWindowDelegate, NSToolbarDelegate {
    let split = NSSplitViewController()
    let sidebar = SidebarController()
    let content = ContentController()
    private(set) var pages: [String: Page] = [:]
    private(set) var current: Page?
    private let actionsHost = NSStackView()
    private weak var navSeg: NSSegmentedControl?
    var onCloseRequest: (() -> Void)?

    init(offscreen: Bool = false) {
        let w = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 1180, height: 740),
                         styleMask: [.titled, .closable, .miniaturizable, .resizable, .fullSizeContentView],
                         backing: .buffered, defer: offscreen)
        w.minSize = NSSize(width: 900, height: 560)
        w.title = "LemuniDrive"
        w.toolbarStyle = .unified
        w.isReleasedWhenClosed = false
        super.init(window: w)
        w.delegate = self
        let sideItem = NSSplitViewItem(sidebarWithViewController: sidebar)
        sideItem.minimumThickness = 220
        sideItem.maximumThickness = 340
        // 侧栏保持自己的宽度：内容区变窄（分屏）时不挤侧栏
        sideItem.holdingPriority = .init(260)
        sideItem.canCollapse = true
        let contentItem = NSSplitViewItem(viewController: content)
        contentItem.minimumThickness = 560
        split.addSplitViewItem(sideItem)
        split.addSplitViewItem(contentItem)
        split.splitView.autosaveName = offscreen ? nil : "LemuniDrive.split.v2"
        w.contentViewController = split
        w.setContentSize(NSSize(width: 1180, height: 740))
        // 侧栏宽 248（design.md §2）；用户拖过后按自动保存的宽度
        if offscreen || UserDefaults.standard.object(forKey: "NSSplitView Subview Frames LemuniDrive.split.v2") == nil {
            split.splitView.setPosition(248, ofDividerAt: 0)
        }
        let tb = NSToolbar(identifier: offscreen ? "LemuniDrive.toolbar.offscreen" : "LemuniDrive.toolbar")
        tb.delegate = self
        tb.displayMode = .iconOnly
        tb.allowsUserCustomization = false
        w.toolbar = tb
        actionsHost.orientation = .horizontal
        actionsHost.spacing = 6
        if !offscreen {
            w.setFrameAutosaveName("LemuniDrive.main")
            if !w.setFrameUsingName("LemuniDrive.main") { w.center() }
        }
        sidebar.onOpen = { [weak self] path, newTab in
            guard let self else { return }
            let fp = self.page("files") as! FilesPage
            if self.current !== fp { self.show("files") }
            fp.openStorage(path, newTab: newTab)
        }
        sidebar.onPage = { [weak self] id in self?.show(id) }
        App.main = self
        App.mainWindow = w
        AppState.shared.changed.on(self) { [weak self] in self?.refreshChrome() }
    }
    required init?(coder: NSCoder) { fatalError() }

    // MARK: 页面

    func page(_ id: String) -> Page {
        if let p = pages[id] { return p }
        let p: Page
        switch id {
        case "transfers": p = TransfersPage()
        case "trash": p = TrashPage()
        case "jobs": p = JobsPage()
        case "shares": p = MySharesPage()
        default: p = FilesPage()
        }
        pages[id] = p
        return p
    }

    static let pageIDs: Set<String> = ["files", "transfers", "shares", "trash", "jobs"]

    /// 切到某页；文件页可以带路径。管理页（存储、挂载等）转到设置窗口。
    func show(_ id: String, path: String? = nil) {
        guard Self.pageIDs.contains(id) else { App.delegate?.showSettings(id); return }
        let p = page(id)
        if current !== p {
            current = p
            content.host(p)
        }
        // 不依赖 viewWillAppear：离屏自测时窗口不上屏，视图不会收到出现通知
        if !p.loaded { p.loaded = true; p.reload() }
        if let fp = p as? FilesPage, let path { fp.navigate(path) }
        if let fp = p as? FilesPage { sidebar.select(path: fp.path) } else { sidebar.select(page: id) }
        refreshToolbar()
    }

    func reloadCurrent() { current?.reload() }

    /// 管理模式切换后，各页的数据来源变了：丢掉缓存的页面重新建。
    func resetPages() {
        let id = current?.pageID ?? "files"
        pages.removeAll()
        current = nil
        show(id)
    }

    func refreshToolbar() {
        guard let p = current else { return }
        window?.title = p.pageTitle
        window?.subtitle = p.subtitle
        actionsHost.setViews(p.actions, in: .leading)
        let pane = (p as? FilesPage)?.pane
        navSeg?.isEnabled = pane != nil
        navSeg?.setEnabled(pane?.canGoBack ?? false, forSegment: 0)
        navSeg?.setEnabled(pane?.canGoForward ?? false, forSegment: 1)
    }

    func refreshChrome() {
        sidebar.reload()
        content.refreshBanners()
    }

    func focusSearch() { (current as? FilesPage)?.focusSearch() }

    // MARK: 工具栏

    private static let actionsID = NSToolbarItem.Identifier("actions")
    private static let navID = NSToolbarItem.Identifier("nav")

    func toolbarDefaultItemIdentifiers(_ toolbar: NSToolbar) -> [NSToolbarItem.Identifier] {
        [.toggleSidebar, .sidebarTrackingSeparator, Self.navID, .flexibleSpace, Self.actionsID]
    }
    func toolbarAllowedItemIdentifiers(_ toolbar: NSToolbar) -> [NSToolbarItem.Identifier] { toolbarDefaultItemIdentifiers(toolbar) }

    func toolbar(_ toolbar: NSToolbar, itemForItemIdentifier id: NSToolbarItem.Identifier, willBeInsertedIntoToolbar flag: Bool) -> NSToolbarItem? {
        switch id {
        case Self.actionsID:
            let it = NSToolbarItem(itemIdentifier: id)
            it.view = actionsHost
            it.label = ""
            return it
        case Self.navID:
            let it = NSToolbarItem(itemIdentifier: id)
            let seg = NSSegmentedControl(images: [sym("chevron.left", size: 13)!, sym("chevron.right", size: 13)!], trackingMode: .momentary, target: nil, action: nil)
            seg.segmentStyle = .separated
            seg.setToolTip(tr("files.back"), forSegment: 0)
            seg.setToolTip(tr("files.forward"), forSegment: 1)
            seg.onAction { [weak self] s in
                guard let f = (self?.current as? FilesPage)?.pane, let seg = s as? NSSegmentedControl else { return }
                seg.selectedSegment == 0 ? f.goBack() : f.goForward()
            }
            navSeg = seg
            it.view = seg
            it.label = tr("files.back")
            return it
        default:
            return nil
        }
    }

    // MARK: 关窗

    func windowShouldClose(_ sender: NSWindow) -> Bool {
        if let f = onCloseRequest { f(); return false }
        return true
    }
}

/// 内容区：顶部横条（后台服务停止 / 需要重启 / 管理服务器模式）+ 当前页。
final class ContentController: NSViewController {
    private let banners = NSStackView()
    private let host = NSView()
    private var hosted: NSViewController?

    override func loadView() {
        let v = NSView()
        banners.orientation = .vertical
        banners.spacing = 0
        let stack = UI.vstack([banners, host], spacing: 0)
        banners.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true
        host.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true
        host.setContentHuggingPriority(.init(1), for: .vertical)
        stack.translatesAutoresizingMaskIntoConstraints = false
        v.addSubview(stack)
        NSLayoutConstraint.activate([
            stack.leadingAnchor.constraint(equalTo: v.leadingAnchor),
            stack.trailingAnchor.constraint(equalTo: v.trailingAnchor),
            stack.topAnchor.constraint(equalTo: v.safeAreaLayoutGuide.topAnchor),
            stack.bottomAnchor.constraint(equalTo: v.bottomAnchor),
        ])
        view = v
        refreshBanners()
    }

    func host(_ vc: NSViewController) {
        hosted?.view.removeFromSuperview()
        hosted?.removeFromParent()
        addChild(vc)
        UI.pin(vc.view, in: host)
        hosted = vc
    }

    func refreshBanners() {
        let st = AppState.shared
        var views: [NSView] = []
        if !st.connected && st.hello != nil && !App.selftest {
            views.append(Banner(symbol: "bolt.horizontal.circle", text: tr("banner.stopped"), tint: .systemRed, button: tr("banner.start")) {
                Task {
                    if case .blocked(_, let m, let d) = await Boot.connect() { Dialog.alert(m, d) } else { AppState.shared.startEvents() }
                }
            })
        }
        if st.needsRestart {
            views.append(Banner(symbol: "arrow.clockwise.circle", text: tr("banner.restart"), tint: .systemOrange, button: tr("banner.update_view")) {
                // 更新只有一个入口：「关于」里的更新一节（重启后台服务也在那里）
                App.delegate?.showSettings("about")
            })
        }
        if let m = st.managing {
            views.append(Banner(symbol: "server.rack", text: tr("banner.managing", ["name": m["name"].str]), tint: .controlAccentColor, button: tr("banner.back_local")) {
                App.delegate?.stopManaging()
            })
        }
        if let v = st.updateVersion, !st.needsRestart, !App.selftest {
            views.append(Banner(symbol: "arrow.down.circle", text: tr("banner.update", ["v": v]), tint: .controlAccentColor, button: tr("banner.update_view")) {
                AppState.shared.dismissUpdate()
                UpdateSheet.open(check: false, in: App.mainWindow)
            })
        }
        banners.setViews(views, in: .top)
        for v in views { v.widthAnchor.constraint(equalTo: banners.widthAnchor).isActive = true }
    }
}

/// 内容区顶部的横条。
final class Banner: NSBox {
    init(symbol: String, text: String, tint: NSColor, button: String?, _ fn: @escaping () -> Void) {
        super.init(frame: .zero)
        boxType = .custom
        borderWidth = 0
        fillColor = tint.withAlphaComponent(0.13)
        titlePosition = .noTitle
        contentViewMargins = .zero
        let icon = NSImageView(image: sym(symbol, size: 14) ?? NSImage())
        icon.contentTintColor = tint
        var views: [NSView] = [icon, UI.label(text, size: 12.5), UI.spacer()]
        if let b = button {
            let btn = UI.button(b, fn)
            btn.controlSize = .small
            views.append(btn)
        }
        let row = UI.hstack(views, spacing: 8)
        UI.pin(row, in: contentView!, insets: NSEdgeInsets(top: 7, left: 16, bottom: 7, right: 16))
    }
    required init?(coder: NSCoder) { fatalError() }
}

/// 握手失败、后台服务起不来等情况下的整窗说明（desktop.md §3、§4.3）。
final class BlockedController: NSViewController {
    let kind: String, message: String, detail: String

    init(kind: String, message: String, detail: String) {
        self.kind = kind; self.message = message; self.detail = detail
        super.init(nibName: nil, bundle: nil)
    }
    required init?(coder: NSCoder) { fatalError() }

    override func loadView() {
        let v = NSView()
        let icon = NSImageView(image: sym(kind.hasPrefix("upgrade") ? "arrow.up.circle" : "exclamationmark.triangle", size: 44, weight: .light) ?? NSImage())
        icon.contentTintColor = kind.hasPrefix("upgrade") ? .controlAccentColor : .systemOrange
        let title = UI.label(tr("boot.title." + kind), size: 18, weight: .semibold)
        let msg = UI.label(message, size: 13, color: .secondaryLabelColor, wrap: true)
        msg.alignment = .center
        msg.preferredMaxLayoutWidth = 460
        var views: [NSView] = [icon, title, msg]
        if !detail.isEmpty {
            let d = UI.mono(detail, size: 11)
            d.textColor = .tertiaryLabelColor
            d.preferredMaxLayoutWidth = 460
            d.alignment = .center
            views.append(d)
        }
        var buttons: [NSView] = []
        let app = App.delegate
        switch kind {
        case "unresponsive":
            buttons.append(UI.button(tr("boot.force_restart"), primary: true) { Task { await app?.handle(await Boot.forceRestart()) } })
        case "stopped", "failed":
            buttons.append(UI.button(tr("banner.start"), primary: true) { Task { await app?.handle(await Boot.connect()) } })
        case "upgrade_daemon":
            buttons.append(UI.button(tr("boot.use_bundled"), primary: true) { Task { await app?.handle(await Boot.restartDaemon()) } })
        default: break
        }
        buttons.append(UI.button(tr("boot.view_log")) { App.delegate?.openConsoleLog() })
        buttons.append(UI.button(tr("menu.quit")) { NSApp.terminate(nil) })
        views.append(UI.hstack(buttons, spacing: 8))
        let stack = UI.vstack(views, spacing: 12, align: .centerX)
        stack.setCustomSpacing(18, after: msg)
        stack.translatesAutoresizingMaskIntoConstraints = false
        v.addSubview(stack)
        NSLayoutConstraint.activate([
            stack.centerXAnchor.constraint(equalTo: v.centerXAnchor),
            stack.centerYAnchor.constraint(equalTo: v.centerYAnchor),
            v.widthAnchor.constraint(greaterThanOrEqualToConstant: 640),
            v.heightAnchor.constraint(greaterThanOrEqualToConstant: 420),
        ])
        view = v
    }
}
