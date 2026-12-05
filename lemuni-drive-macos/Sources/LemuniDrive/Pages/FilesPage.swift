import AppKit
import LemuniDriveKit
import Quartz

/// 文件浏览（design.md §2–§7）：标签栏 + 一个或两个浏览窗格（分屏，NSSplitView）+ 右下角传输浮层。
/// 每个标签有自己的位置、前进后退历史、选择与滚动位置；关闭窗口或退出后重开恢复全部标签。
/// 点侧栏的某个存储：当前标签切到该存储上次打开的目录；⌘点击在新标签打开。
final class FilesPage: Page {
    /// 一个标签页：窗格（一个或两个）与有焦点的窗格。
    final class Tab {
        let id: String
        var panes: [PaneController]
        var focus: Int
        init(id: String = UUID().uuidString, panes: [PaneController], focus: Int = 0) { self.id = id; self.panes = panes; self.focus = focus }
        var focused: PaneController { panes[min(focus, panes.count - 1)] }
    }

    private(set) var tabs: [Tab] = []
    private(set) var active = 0
    private let tabBar = TabBarView()
    private let split = NSSplitView()
    private let toastView = Surface(fill: Tok.fg, stroke: nil, radius: 999)
    private let toastLabel = UI.label("", size: 12.5, weight: .medium, color: Tok.surface)
    private var toastTimer: Timer?
    private let float = TransferFloat()
    private var saveTimer: Timer?
    private var monitor: Any?

    init() { super.init("files") }
    required init?(coder: NSCoder) { fatalError() }


    var tab: Tab? { tabs.indices.contains(active) ? tabs[active] : nil }
    var pane: PaneController? { tab?.focused }
    var path: String { pane?.path ?? "/" }

    override var pageTitle: String { pane?.tabTitle ?? tr("nav.files") }
    override var subtitle: String { "" }
    override var actions: [NSView] { toolbarButtons }

    override var ready: Bool {
        get { tab.map { $0.panes.allSatisfy { $0.ready } } ?? false }
        set {}
    }

    private lazy var toolbarButtons: [NSView] = {
        let upload = NSPopUpButton(frame: .zero, pullsDown: true)
        upload.bezelStyle = .texturedRounded
        upload.addItem(withTitle: "")
        upload.lastItem?.image = sym("square.and.arrow.up", size: 13)
        upload.menu?.addItem(NSMenuItem(tr("files.upload_files")) { [weak self] in self?.pane?.chooseUpload(folders: false) })
        upload.menu?.addItem(NSMenuItem(tr("files.upload_folder")) { [weak self] in self?.pane?.chooseUpload(folders: true) })
        upload.toolTip = tr("files.upload")
        (upload.cell as? NSPopUpButtonCell)?.arrowPosition = .arrowAtBottom
        let share = UI.iconButton("link.badge.plus", tip: tr("sopen.menu_tip")) { [weak self] in
            let p = self?.pane?.path ?? "/"
            ShareOpen.present(suggestedTarget: p == "/" ? nil : p, in: self?.view.window)
        }
        return [UI.iconButton("folder.badge.plus", tip: tr("files.new_folder")) { [weak self] in self?.pane?.newFolder() }, upload, share]
    }()

    // MARK: 界面

    override func build() {
        let bg = Backdrop(Tok.surface)
        UI.pin(bg, in: view)
        split.isVertical = true
        split.dividerStyle = .thin
        tabBar.onSelect = { [weak self] i in self?.selectTab(i) }
        tabBar.onClose = { [weak self] i in self?.closeTab(i) }
        tabBar.onMove = { [weak self] a, b in self?.moveTab(a, b) }
        tabBar.onNew = { [weak self] in self?.newTab() }
        tabBar.localize()
        let stack = UI.vstack([tabBar, split], spacing: 0)
        for v in stack.arrangedSubviews { v.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true }
        tabBar.heightAnchor.constraint(equalToConstant: 38).isActive = true
        split.setContentHuggingPriority(.init(1), for: .vertical)
        UI.pin(stack, in: view)

        // 提示条（底部居中）
        toastView.translatesAutoresizingMaskIntoConstraints = false
        UI.pin(toastLabel, in: toastView, insets: NSEdgeInsets(top: 7, left: 16, bottom: 7, right: 16))
        view.addSubview(toastView)
        NSLayoutConstraint.activate([
            toastView.centerXAnchor.constraint(equalTo: view.centerXAnchor),
            toastView.bottomAnchor.constraint(equalTo: view.bottomAnchor, constant: -44),
            toastView.widthAnchor.constraint(lessThanOrEqualTo: view.widthAnchor, constant: -80),
        ])
        toastView.isHidden = true
        // 传输浮层（右下角）
        float.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(float)
        NSLayoutConstraint.activate([
            float.trailingAnchor.constraint(equalTo: view.trailingAnchor, constant: -16),
            float.bottomAnchor.constraint(equalTo: view.bottomAnchor, constant: -40),
            float.widthAnchor.constraint(equalToConstant: 280),
        ])
        float.onClick = { _ in App.main?.show("transfers") }
        // 鼠标按在哪个窗格，哪个窗格获得焦点
        monitor = NSEvent.addLocalMonitorForEvents(matching: [.leftMouseDown, .rightMouseDown]) { [weak self] ev in
            self?.focusPane(at: ev)
            return ev
        }
        FileClipboard.preparing.on(self) { [weak self] text in
            if text.isEmpty { self?.hideToast() } else { self?.toast(text, sticky: true) }
        }
    }

    private func focusPane(at ev: NSEvent) {
        guard ev.window === view.window, let t = tab else { return }
        for (i, p) in t.panes.enumerated() {
            let pt = p.view.convert(ev.locationInWindow, from: nil)
            if p.view.bounds.contains(pt) && i != t.focus { setFocus(i) }
        }
    }

    private func setFocus(_ i: Int) {
        guard let t = tab else { return }
        t.focus = i
        for (j, p) in t.panes.enumerated() { p.focused = j == i }
        App.main?.refreshToolbar()
        App.main?.sidebar.select(path: t.focused.path)
        saveSoon()
    }

    // MARK: 加载与恢复

    override func reload() {
        loaded = true
        if tabs.isEmpty { restore(); return }
        pane?.reload()
    }

    private func makePane(_ s: PaneState) -> PaneController {
        let p = PaneController(state: s)
        p.host = self
        addChild(p)
        return p
    }

    /// 恢复上次的标签页；管理服务器模式或没有保存时开一个标签。
    private func restore() {
        if !AppState.shared.isManaging, !App.selftest, let saved = TabStore.load() {
            tabs = saved.tabs.map { t in Tab(id: t.id, panes: t.panes.prefix(2).map(makePane), focus: t.focus) }
            active = saved.active
        } else {
            tabs = [Tab(panes: [makePane(PaneState(path: Self.defaultPath()))])]
            active = 0
        }
        showTab()
    }

    /// 新标签的默认位置：第一个存储上次打开的目录，没有存储时为根。
    static func defaultPath() -> String {
        let roots = AppState.shared.rootEntries
        guard let first = roots.first(where: { $0["kind"].str == "storage" }) ?? roots.first else { return "/" }
        return LastDir.target(storagePath: first["path"].str)
    }

    private func showTab() {
        guard let t = tab else { return }
        for v in split.arrangedSubviews { v.removeFromSuperview() }
        for p in t.panes {
            split.addArrangedSubview(p.view)
            p.start()
        }
        split.adjustSubviews()
        if t.panes.count == 2 {
            view.layoutSubtreeIfNeeded()
            split.setPosition(floor(split.bounds.width / 2), ofDividerAt: 0)
        }
        for (j, p) in t.panes.enumerated() { p.focused = j == t.focus; p.refreshChrome() }
        refreshTabBar()
        App.main?.refreshToolbar()
        App.main?.sidebar.select(path: t.focused.path)
        if view.window?.firstResponder === view.window || view.window?.firstResponder == nil {
            view.window?.makeFirstResponder(t.focused.viewMode == "cards" ? t.focused.grid : t.focused.table.table)
        }
    }

    private func refreshTabBar() {
        tabBar.titles = tabs.map { $0.focused.tabTitle }
        tabBar.active = active
    }

    /// 窗格的位置或内容变了：更新标签标题、窗口标题、侧栏选中，稍后保存。
    func paneChanged(_ p: PaneController) {
        guard let i = tabs.firstIndex(where: { $0.panes.contains { $0 === p } }) else { return }
        if tabBar.titles.indices.contains(i) && tabBar.titles[i] != tabs[i].focused.tabTitle { refreshTabBar() }
        if i == active && tabs[i].focused === p {
            App.main?.refreshToolbar()
            App.main?.sidebar.select(path: p.path)
        }
        saveSoon()
    }

    func saveSoon() {
        guard !AppState.shared.isManaging, !App.selftest else { return }
        saveTimer?.invalidate()
        let t = Timer(timeInterval: 0.6, repeats: false) { [weak self] _ in MainActor.assumeIsolated { self?.save() } }
        RunLoop.main.add(t, forMode: .common)
        saveTimer = t
    }

    func save() {
        guard !AppState.shared.isManaging, !App.selftest, !tabs.isEmpty else { return }
        TabStore.save(tabs.map { TabState(id: $0.id, panes: $0.panes.map(\.state), focus: $0.focus) }, active: active)
    }

    // MARK: 标签页

    func newTab(path: String? = nil) {
        let p = path ?? pane?.path ?? Self.defaultPath()
        tabs.insert(Tab(panes: [makePane(PaneState(path: p))]), at: min(active + 1, tabs.count))
        active = min(active + 1, tabs.count - 1)
        showTab()
        saveSoon()
    }

    func selectTab(_ i: Int) {
        guard tabs.indices.contains(i), i != active else { return }
        active = i
        showTab()
        saveSoon()
    }

    /// 关闭标签；只剩一个时返回 false（交给窗口关闭）。
    @discardableResult
    func closeTab(_ i: Int? = nil) -> Bool {
        let idx = i ?? active
        guard tabs.count > 1, tabs.indices.contains(idx) else { return false }
        for p in tabs[idx].panes { p.view.removeFromSuperview(); p.removeFromParent() }
        tabs.remove(at: idx)
        if active >= tabs.count { active = tabs.count - 1 } else if idx < active { active -= 1 }
        showTab()
        saveSoon()
        return true
    }

    func moveTab(_ from: Int, _ to: Int) {
        guard tabs.indices.contains(from), tabs.indices.contains(to), from != to else { return }
        let cur = tabs[active]
        let t = tabs.remove(at: from)
        tabs.insert(t, at: to)
        active = tabs.firstIndex { $0 === cur } ?? 0
        tabBar.active = active
        saveSoon()
    }

    func nextTab(_ d: Int) {
        guard tabs.count > 1 else { return }
        selectTab((active + d + tabs.count) % tabs.count)
    }

    // MARK: 分屏

    func isSplit(_ p: PaneController?) -> Bool {
        guard let p else { return (tab?.panes.count ?? 0) > 1 }
        return tabs.first { $0.panes.contains { $0 === p } }.map { $0.panes.count > 1 } ?? false
    }

    /// ⌘\：左右分屏（新窗格打开当前位置），再按一次关闭没有焦点的那一侧。
    func toggleSplit(from p: PaneController? = nil) {
        guard let t = tab else { return }
        if t.panes.count > 1 {
            let keep = p.flatMap { x in t.panes.firstIndex { $0 === x } } ?? t.focus
            let drop = t.panes[1 - keep]
            drop.view.removeFromSuperview()
            drop.removeFromParent()
            t.panes = [t.panes[keep]]
            t.focus = 0
        } else {
            let src = t.focused.state
            t.panes.append(makePane(PaneState(path: src.path)))
            t.focus = 1
        }
        showTab()
        saveSoon()
    }

    /// 在另一侧窗格打开目录（分屏时）。
    func openInOtherPane(than p: PaneController, path: String) {
        guard let t = tab, t.panes.count == 2, let i = t.panes.firstIndex(where: { $0 === p }) else { return }
        t.panes[1 - i].navigate(path)
    }

    /// 复制 / 移动后刷新显示目标目录的其他窗格。
    func refreshOtherPane(than p: PaneController, path: String) {
        for t in tabs { for q in t.panes where q !== p && q.started && q.path == path { q.reload(quiet: true) } }
    }

    func columnsChanged(from p: PaneController) {
        for t in tabs { for q in t.panes where q !== p && q.isViewLoaded { q.reapplyColumns() } }
    }

    func refreshCut() {
        for t in tabs { for q in t.panes where q.isViewLoaded { q.refreshCut() } }
    }

    // MARK: 导航（侧栏、菜单）

    func navigate(_ p: String) {
        if tabs.isEmpty { restore() }
        pane?.navigate(p)
    }

    /// 侧栏点存储：上次打开的目录；newTab 时在新标签打开。
    func openStorage(_ storagePath: String, newTab: Bool) {
        let target = LastDir.target(storagePath: storagePath)
        if newTab { self.newTab(path: target) } else { navigate(target) }
    }

    func focusSearch() { pane?.focusSearch() }

    // MARK: 提示条

    func toast(_ text: String, sticky: Bool = false) {
        toastLabel.stringValue = text
        toastView.isHidden = false
        toastTimer?.invalidate()
        guard !sticky else { return }
        let t = Timer(timeInterval: 3, repeats: false) { [weak self] _ in MainActor.assumeIsolated { self?.hideToast() } }
        RunLoop.main.add(t, forMode: .common)
        toastTimer = t
    }

    func hideToast() { toastView.isHidden = true }
}

/// 右下角的传输浮层：有进行中的传输时显示数量、总进度与速度，点开进入「传输」。
final class TransferFloat: HoverSurface {
    private let icon = NSImageView()
    private let title = UI.label("", size: 12.5, weight: .medium, color: Tok.fg)
    private let detail = UI.label("", size: 11.5, color: Tok.fg2)
    private let bar = Meter()
    private var timer: Timer?

    init() {
        super.init(fill: Tok.surface, stroke: Tok.line, radius: Tok.rCard)
        shadowed = true
        inset = 0
        icon.image = sym("arrow.up.arrow.down", size: 13, weight: .semibold)
        icon.contentTintColor = Tok.accent
        let texts = UI.vstack([title, detail], spacing: 1)
        let row = UI.hstack([icon, texts, UI.spacer()], spacing: 10)
        let col = UI.vstack([row, bar], spacing: 8)
        row.widthAnchor.constraint(equalTo: col.widthAnchor).isActive = true
        bar.widthAnchor.constraint(equalTo: col.widthAnchor).isActive = true
        bar.heightAnchor.constraint(equalToConstant: 4).isActive = true
        UI.pin(col, in: self, insets: NSEdgeInsets(top: 10, left: 12, bottom: 10, right: 12))
        isHidden = true
        AppState.shared.changed.on(self) { [weak self] in self?.schedule() }
        AppState.shared.uploads.changed.on(self) { [weak self] _ in self?.schedule() }
        AppState.shared.events.on(self) { [weak self] type, _ in if type.hasPrefix("task.") { self?.schedule() } }
    }
    required init?(coder: NSCoder) { fatalError() }

    private func schedule() {
        guard timer == nil else { return }
        let t = Timer(timeInterval: 0.4, repeats: false) { [weak self] _ in MainActor.assumeIsolated { self?.timer = nil; self?.refresh() } }
        RunLoop.main.add(t, forMode: .common)
        timer = t
    }

    func refresh() {
        let st = AppState.shared
        let active = Array(st.running.values) + st.uploads.active.map(\.json)
        isHidden = active.isEmpty
        guard !active.isEmpty else { return }
        let total = active.reduce(0.0) { $0 + $1["bytes_total"].double }
        let done = active.reduce(0.0) { $0 + $1["bytes_done"].double }
        let speed = active.reduce(0.0) { $0 + $1["speed"].double }
        title.stringValue = active.count == 1 ? TaskText.title(active[0]) : tr("files.float_title", ["n": active.count])
        let pct = total > 0 ? Int(done / total * 100) : 0
        detail.stringValue = [total > 0 ? "\(pct)%" : "", Fmt.speed(speed)].filter { !$0.isEmpty }.joined(separator: " · ")
        bar.value = total > 0 ? done / total : 0
        setAccessibilityLabel(title.stringValue + " " + detail.stringValue)
        toolTip = tr("nav.transfers")
    }

    override func draw(_ dirtyRect: NSRect) {
        fill = hovering ? Tok.surface2 : Tok.surface
        super.draw(dirtyRect)
    }
}

/// 细进度条（容量条、传输浮层）。
final class Meter: NSView {
    var value: Double = 0 { didSet { needsDisplay = true } }
    var color: NSColor? { didSet { needsDisplay = true } }
    override func draw(_ dirtyRect: NSRect) {
        let r = bounds
        Tok.line.setFill()
        NSBezierPath(roundedRect: r, xRadius: r.height / 2, yRadius: r.height / 2).fill()
        let v = max(0, min(1, value))
        guard v > 0 else { return }
        (color ?? (v > 0.9 ? Tok.warn : Tok.accent)).setFill()
        NSBezierPath(roundedRect: NSRect(x: r.minX, y: r.minY, width: max(r.height, r.width * v), height: r.height), xRadius: r.height / 2, yRadius: r.height / 2).fill()
    }
}

/// Quick Look 预览用的本机缓存：~/Library/Caches/cn.lemonit.lemunidrive/preview/（按路径 + 版本区分，启动时清理旧文件）。
enum PreviewCache {
    static var dir: URL {
        let base = FileManager.default.urls(for: .cachesDirectory, in: .userDomainMask).first ?? URL(fileURLWithPath: NSTemporaryDirectory())
        return base.appendingPathComponent(App.bundleID).appendingPathComponent(App.selftest ? "preview-selftest" : "preview")
    }

    static func fetch(_ e: JSON, api: LemuniClient) async throws -> URL {
        var h: UInt64 = 1469598103934665603
        for b in (e["path"].str + e["mod_time"].str + e["size"].str).utf8 { h = (h ^ UInt64(b)) &* 1099511628211 }
        let folder = dir.appendingPathComponent(String(format: "%016llx", h))
        let file = folder.appendingPathComponent(e["name"].str)
        if FileManager.default.fileExists(atPath: file.path) { return file }
        try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
        try await api.download(path: e["path"].str, to: file)
        return file
    }

    static func purge(olderThan days: Double = 1) {
        let fm = FileManager.default
        guard let list = try? fm.contentsOfDirectory(at: dir, includingPropertiesForKeys: [.contentModificationDateKey]) else { return }
        for u in list {
            let d = (try? u.resourceValues(forKeys: [.contentModificationDateKey]).contentModificationDate) ?? Date()
            if Date().timeIntervalSince(d) > days * 86400 { try? fm.removeItem(at: u) }
        }
    }
}

extension UploadManager {
    /// 不等待结果的下载（管理服务器模式下「下载到本机」）。
    func downloadDetached(_ e: JSON, to url: URL, api: LemuniClient) {
        Task { try? await download(e, to: url, api: api) }
    }
}
