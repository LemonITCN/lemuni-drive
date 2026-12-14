import AppKit
import LemuniDriveKit
import Quartz

/// 一个浏览窗格（design.md §2–§7）：顶栏（面包屑、当前目录搜索、卡片 / 列表切换、卡片大小、分屏）+ 内容区 + 底部状态。
/// 每个窗格有自己的位置、前进后退历史、选择与滚动位置；视图、排序与卡片大小按「存储 + 目录」记住。
/// 打开目录时先显示缓存的上次内容并在顶栏显示细进度条，后台刷新后替换；没缓存过的显示骨架。
final class PaneController: NSViewController, NSCollectionViewDataSource, NSCollectionViewDelegate, NSMenuDelegate,
    QLPreviewPanelDataSource, QLPreviewPanelDelegate, NSMenuItemValidation {
    weak var host: FilesPage?
    private(set) var state: PaneState
    private(set) var entries: [JSON] = []
    private var raw: [JSON] = []
    private(set) var query = ""
    private var truncated = false
    private var quota: JSON = .null
    private var generation = 0
    /// 最近一次加载已结束（自测等待用）。
    private(set) var ready = false
    private(set) var dirView = DirView.defaults
    private var bucketMode = false
    private var restoredScroll = false
    private var previewURLs: [URL] = []
    private var flashTimer: Timer?
    private var slowTimer: Timer?
    private var showingCache = false
    private var footerError = ""

    private let rootView = PaneRootView()
    private let crumbs = NSStackView()
    let search = CapsuleSearch()
    private lazy var viewSeg: NSSegmentedControl = {
        let s = NSSegmentedControl(images: [sym("square.grid.2x2", size: 13)!, sym("list.bullet", size: 13)!], trackingMode: .selectOne, target: nil, action: nil)
        s.segmentStyle = .rounded
        s.controlSize = .regular
        s.onAction { [weak self] _ in self?.setView(s.selectedSegment == 0 ? "cards" : "list") }
        return s
    }()
    private let slider = NSSlider(value: 148, minValue: Double(Theme.cardMin), maxValue: Double(Theme.cardMax), target: nil, action: nil)
    private let splitButton = NSButton()
    private let progress = ThinProgress()
    private let focusLine = FocusLineView()
    private(set) var table: DataTable!
    let grid = GridView()
    private let gridScroll = NSScrollView()
    private let skeleton = SkeletonView()
    private let stateBox = PaneStateView()
    private let footer = UI.label("", size: 11.5, color: Tok.fg2)
    private let footerRight = UI.label("", size: 11.5, color: Tok.fg2)
    private var lastGridWidth: CGFloat = 0

    init(state: PaneState) {
        self.state = state
        super.init(nibName: nil, bundle: nil)
    }
    required init?(coder: NSCoder) { fatalError() }

    var api: LemuniClient { AppState.shared.api }
    var path: String { state.path }
    var window: NSWindow? { view.window ?? App.mainWindow }
    private var isRoot: Bool { state.path == "/" && query.isEmpty }
    var focused = false { didSet { refreshFocus() } }

    // MARK: 界面

    override func loadView() {
        view = rootView
        build()
    }

    private func build() {
        // 顶栏
        crumbs.orientation = .horizontal
        crumbs.spacing = 2
        crumbs.setHuggingPriority(.init(1), for: .horizontal)
        // 低于分栏的保持优先级：窗格窄时先截面包屑，不去挤侧栏
        crumbs.setClippingResistancePriority(.init(240), for: .horizontal)
        search.onSubmit = { [weak self] q in self?.runSearch(q) }
        // 窄窗格（分屏）里搜索框先缩短，面包屑尽量完整
        let sw = search.widthAnchor.constraint(equalToConstant: 200)
        sw.priority = .init(230)
        sw.isActive = true
        search.widthAnchor.constraint(greaterThanOrEqualToConstant: 110).isActive = true
        search.setContentCompressionResistancePriority(.init(230), for: .horizontal)
        slider.controlSize = .small
        slider.isContinuous = true
        slider.widthAnchor.constraint(equalToConstant: 96).isActive = true
        slider.onAction { [weak self] s in
            guard let self, let s = s as? NSSlider else { return }
            self.setCardSize(Int(s.doubleValue))
        }
        splitButton.bezelStyle = .texturedRounded
        splitButton.imagePosition = .imageOnly
        splitButton.onAction { [weak self] _ in self?.host?.toggleSplit(from: self) }
        let top = UI.hstack([crumbs, UI.spacer(), search, viewSeg, slider, splitButton], spacing: 8)
        let topWrap = NSView()
        UI.pin(top, in: topWrap, insets: NSEdgeInsets(top: 8, left: 12, bottom: 8, right: 12))

        // 列表视图
        table = DataTable([], rowHeight: Theme.rowHeight)
        table.key = { $0["path"].str }
        table.pinFirst = { $0["is_dir"].bool }
        table.table.style = .inset
        table.table.backgroundColor = .clear
        table.table.allowsColumnReordering = true
        table.table.allowsColumnResizing = true
        // 名称列自动吸收余量（fitColumns）；其他列的宽度用户拖过后记住
        table.table.columnAutoresizingStyle = .noColumnAutoresizing
        NotificationCenter.default.addObserver(self, selector: #selector(columnResized(_:)), name: NSTableView.columnDidResizeNotification, object: table.table)
        table.scroll.contentView.postsFrameChangedNotifications = true
        NotificationCenter.default.addObserver(self, selector: #selector(paneResized(_:)), name: NSView.frameDidChangeNotification, object: table.scroll.contentView)
        table.zebra = Tok.surface2.withAlphaComponent(0.7)
        table.table.usesAlternatingRowBackgroundColors = false
        table.onDoubleClick = { [weak self] e in self?.open(e) }
        table.onReturn = { [weak self] sel in if sel.count == 1 { self?.open(sel[0]) } }
        table.onSpace = { [weak self] _ in self?.quickLook() }
        table.onDelete = { [weak self] sel in self?.delete(sel) }
        table.onSelect = { [weak self] _ in self?.selectionChanged() }
        table.menuFor = { [weak self] sel in self?.contextMenu(sel) }
        table.dragWriter = { [weak self] e in self.flatMap { FileClipboard.dragItem(e, api: $0.api) } }
        table.dropValidate = { [weak self] info, target in self?.validateDrop(info, target) ?? [] }
        table.dropAccept = { [weak self] info, target in self?.acceptDrop(info, target) ?? false }
        table.onSort = { [weak self] k, asc in self?.sortChanged(k, asc) }
        table.table.registerForDraggedTypes(FileClipboard.dropTypes)
        let tdrop = ExternalDrop()
        tdrop.targetAt = { [weak self] pt in
            guard let self else { return nil }
            let r = self.table.table.row(at: pt)
            return r >= 0 && r < self.table.rows.count ? self.table.rows[r] : nil
        }
        tdrop.validate = { [weak self] info, t in self?.validateDrop(info, t) ?? [] }
        tdrop.accept = { [weak self] info, t in self?.acceptDrop(info, t) ?? false }
        table.table.externalDrop = tdrop
        table.table.setDraggingSourceOperationMask([.copy, .move], forLocal: true)
        table.table.setDraggingSourceOperationMask(.copy, forLocal: false)
        let hm = NSMenu()
        hm.delegate = self
        table.table.headerView?.menu = hm
        setColumns(bucket: false)

        // 卡片视图
        let layout = NSCollectionViewFlowLayout()
        layout.minimumInteritemSpacing = 12
        layout.minimumLineSpacing = 12
        layout.sectionInset = NSEdgeInsets(top: 14, left: 16, bottom: 16, right: 16)
        grid.collectionViewLayout = layout
        grid.isSelectable = true
        grid.allowsMultipleSelection = true
        grid.dataSource = self
        grid.delegate = self
        grid.backgroundColors = [.clear]
        grid.register(CardItem.self, forItemWithIdentifier: CardItem.id)
        grid.registerForDraggedTypes(FileClipboard.dropTypes)
        let gdrop = ExternalDrop()
        gdrop.targetAt = { [weak self] pt in
            guard let self, let ip = self.grid.indexPathForItem(at: pt), ip.item < self.table.rows.count else { return nil }
            return self.table.rows[ip.item]
        }
        gdrop.validate = { [weak self] info, t in self?.validateDrop(info, t) ?? [] }
        gdrop.accept = { [weak self] info, t in self?.acceptDrop(info, t) ?? false }
        grid.externalDrop = gdrop
        grid.setDraggingSourceOperationMask([.copy, .move], forLocal: true)
        grid.setDraggingSourceOperationMask(.copy, forLocal: false)
        grid.onKey = { [weak self] ev in self?.gridKey(ev) ?? false }
        grid.onZoom = { [weak self] d in guard let self else { return }; self.setCardSize(self.dirView.card + Int(d)) }
        let dbl = NSClickGestureRecognizer(target: self, action: #selector(gridDoubleClick(_:)))
        dbl.numberOfClicksRequired = 2
        dbl.delaysPrimaryMouseButtonEvents = false
        grid.addGestureRecognizer(dbl)
        let gm = NSMenu()
        gm.delegate = self
        grid.menu = gm
        gridScroll.documentView = grid
        gridScroll.hasVerticalScroller = true
        gridScroll.autohidesScrollers = true
        gridScroll.drawsBackground = false
        gridScroll.contentView.postsBoundsChangedNotifications = true
        NotificationCenter.default.addObserver(self, selector: #selector(scrolled), name: NSView.boundsDidChangeNotification, object: gridScroll.contentView)
        table.scroll.contentView.postsBoundsChangedNotifications = true
        NotificationCenter.default.addObserver(self, selector: #selector(scrolled), name: NSView.boundsDidChangeNotification, object: table.scroll.contentView)

        let area = NSView()
        UI.pin(table.scroll, in: area)
        UI.pin(gridScroll, in: area)
        UI.pin(skeleton, in: area)
        UI.pin(stateBox, in: area)
        skeleton.isHidden = true
        stateBox.isHidden = true
        skeleton.onCancel = { [weak self] in self?.cancelLoad() }

        let foot = UI.hstack([footer, UI.spacer(), footerRight], spacing: 10)
        let footWrap = NSView()
        UI.pin(foot, in: footWrap, insets: NSEdgeInsets(top: 5, left: 16, bottom: 6, right: 16))
        let sep = UI.separator()
        let stack = UI.vstack([topWrap, progress, area, sep, footWrap], spacing: 0)
        for v in stack.arrangedSubviews { v.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true }
        progress.heightAnchor.constraint(equalToConstant: 2).isActive = true
        progress.isHidden = true
        // 进度条不出现时也占着 2 像素：内容不跳动
        stack.detachesHiddenViews = false
        area.setContentHuggingPriority(.init(1), for: .vertical)
        area.setContentCompressionResistancePriority(.init(1), for: .vertical)
        UI.pin(stack, in: rootView)
        focusLine.translatesAutoresizingMaskIntoConstraints = false
        rootView.addSubview(focusLine)
        NSLayoutConstraint.activate([
            focusLine.topAnchor.constraint(equalTo: rootView.topAnchor),
            focusLine.leadingAnchor.constraint(equalTo: rootView.leadingAnchor),
            focusLine.trailingAnchor.constraint(equalTo: rootView.trailingAnchor),
            focusLine.heightAnchor.constraint(equalToConstant: 2),
        ])
        focusLine.isHidden = true
        localize()
        loadDirView()
        applyView()
        AppState.shared.events.on(self) { [weak self] type, data in
            guard let self, type == "fs.changed" else { return }
            let p = data["path"].str
            if self.query.isEmpty && (p == self.state.path || Paths.parent(p) == self.state.path) { self.reload(quiet: true) }
        }
        Theme.changed.on(self) { [weak self] in self?.themeChanged() }
    }

    func localize() {
        search.placeholder = tr("files.search_here")
        viewSeg.setToolTip(tr("files.view_cards") + "  ⌘1", forSegment: 0)
        viewSeg.setToolTip(tr("files.view_list") + "  ⌘2", forSegment: 1)
        viewSeg.setLabel("", forSegment: 0)
        viewSeg.cell?.setAccessibilityLabel(tr("files.view_mode"))
        slider.toolTip = tr("files.card_size")
        slider.setAccessibilityLabel(tr("files.card_size"))
        refreshSplitButton()
    }

    func refreshSplitButton() {
        let split = host?.isSplit(self) ?? false
        splitButton.image = sym(split ? "rectangle" : "rectangle.split.2x1", size: 14)
        splitButton.toolTip = (split ? tr("files.split_close") : tr("files.split_open")) + "  ⌘\\"
        splitButton.setAccessibilityLabel(splitButton.toolTip)
    }

    private func refreshFocus() {
        focusLine.isHidden = !(focused && (host?.isSplit(self) ?? false))
    }

    func refreshChrome() {
        refreshFocus()
        refreshSplitButton()
    }

    private func themeChanged() {
        table.table.rowHeight = Theme.rowHeight
        table.fontSize = Theme.compact ? 12 : 13
        (grid.collectionViewLayout as? NSCollectionViewFlowLayout)?.minimumInteritemSpacing = Theme.compact ? 8 : 12
        (grid.collectionViewLayout as? NSCollectionViewFlowLayout)?.minimumLineSpacing = Theme.compact ? 8 : 12
        applyEntries(raw, keepScroll: true)
        layoutGrid(force: true)
        Theme.redraw(view)
    }

    // MARK: 列表的列

    private func columns(bucket: Bool) -> [Column] {
        let name = Column(id: "name", title: tr("files.col_name"), width: 320, min: 160,
                          text: { Theme.displayName($0) }, icon: { Glyph.image(for: $0, size: Theme.compact ? 16 : 18) },
                          tint: { FileClipboard.cutPaths.contains($0["path"].str) ? Tok.fg3 : nil }, sort: { .s($0["name"].str) })
        if bucket {
            return [
                name,
                Column(id: "region", title: tr("files.col_region"), width: 160, secondary: true, text: { $0["region"].str }, sort: { .s($0["region"].str) }),
                Column(id: "storage_class", title: tr("files.col_storage_class"), width: 130, secondary: true, text: { $0["storage_class"].str },
                       sort: { .s($0["storage_class"].str) }),
                Column(id: "created", title: tr("files.col_created"), width: 170, secondary: true,
                       text: { Fmt.date($0["created"].date) }, sort: { .n($0["created"].date?.timeIntervalSince1970 ?? 0) }),
            ]
        }
        return [
            name,
            Column(id: "location", title: tr("files.col_location"), width: 220, secondary: true,
                   text: { Paths.parent($0["path"].str) }, sort: { .s($0["path"].str) }),
            Column(id: "modified", title: tr("files.col_modified"), width: 170, secondary: true,
                   text: { $0["kind"].isNull ? Fmt.date($0["mod_time"].date) : "—" }, sort: { .n($0["mod_time"].date?.timeIntervalSince1970 ?? 0) }),
            Column(id: "size", title: tr("files.col_size"), width: 90, align: .right, mono: true, secondary: true,
                   text: { $0["is_dir"].bool ? "—" : Fmt.bytes($0["size"].int64) }, sort: { .n($0["is_dir"].bool ? -1 : $0["size"].double) }),
            Column(id: "kind", title: tr("files.col_kind"), width: 150, secondary: true,
                   text: { Self.kindText($0) }, tint: { Self.statusTint($0) }, sort: { .s(Icons.kind($0)) }),
            Column(id: "hash", title: tr("files.col_hash"), width: 240, mono: true, secondary: true,
                   text: { e in let h = e["hashes"]; return ["md5", "sha1", "sha256"].lazy.map { h[$0].str }.first { !$0.isEmpty } ?? "" },
                   sort: { .s($0["hashes"]["md5"].str) }),
            Column(id: "storage_class", title: tr("files.col_storage_class"), width: 120, secondary: true,
                   text: { $0["extra"]["storage_class"].str }, sort: { .s($0["extra"]["storage_class"].str) }),
        ]
    }

    /// 可选的列（表头右键）与默认隐藏的列。
    private static let optionalColumns = ["modified", "size", "kind", "hash", "storage_class", "region", "created"]
    private static let hiddenByDefault: Set<String> = ["location", "hash", "storage_class"]

    private func setColumns(bucket: Bool) {
        bucketMode = bucket
        table.table.autosaveName = nil
        table.setColumns(columns(bucket: bucket))
        let hidden = Self.hiddenColumns(bucket: bucket)
        let widths = Prefs.d.dictionary(forKey: "list_column_widths") as? [String: Double] ?? [:]
        for c in table.table.tableColumns {
            c.isHidden = hidden.contains(c.identifier.rawValue)
            if let w = widths[c.identifier.rawValue], c.identifier.rawValue != "name" { c.width = max(c.minWidth, CGFloat(w)) }
        }
        fitColumns()
        table.setSort(dirView.sort == "name" || table.columns.contains { $0.id == dirView.sort } ? dirView.sort : "name", ascending: dirView.asc)
    }

    private static func hiddenColumns(bucket: Bool) -> Set<String> {
        let key = bucket ? "list_hidden_columns_bucket" : "list_hidden_columns"
        if let a = Prefs.d.stringArray(forKey: key) { return Set(a).union(bucket ? [] : ["location"]) }
        return bucket ? [] : hiddenByDefault
    }

    private func toggleColumn(_ id: String) {
        let key = bucketMode ? "list_hidden_columns_bucket" : "list_hidden_columns"
        var h = Self.hiddenColumns(bucket: bucketMode)
        if h.contains(id) { h.remove(id) } else { h.insert(id) }
        h.remove("location")
        Prefs.d.set(Array(h).sorted(), forKey: key)
        for c in table.table.tableColumns where c.identifier.rawValue != "location" { c.isHidden = h.contains(c.identifier.rawValue) }
        fitColumns()
        host?.columnsChanged(from: self)
    }

    /// 别的窗格改了显示的列：同步。
    func reapplyColumns() {
        let h = Self.hiddenColumns(bucket: bucketMode)
        for c in table.table.tableColumns where c.identifier.rawValue != "location" { c.isHidden = h.contains(c.identifier.rawValue) }
        fitColumns()
    }

    private var fitting = false

    /// 名称列占满其余列之外的宽度（窄窗格里先缩名称列，不出现横向滚动）。
    /// 名称列吸收余量；窗格太窄（分屏、窄窗口）时其他列按记住的宽度等比收窄到各自最小宽，
    /// 名称列不小于最小宽。收窄是临时的，不写进用户记住的列宽，窗格变宽后恢复。
    private func fitColumns() {
        guard !fitting, let name = table.table.tableColumn(withIdentifier: .init("name")) else { return }
        let clip = table.scroll.contentView.bounds.width
        guard clip > 80 else { return }
        let sp = table.table.intercellSpacing.width
        let saved = Prefs.d.dictionary(forKey: "list_column_widths") as? [String: Double] ?? [:]
        let others = table.table.tableColumns.filter { !$0.isHidden && $0 !== name }
        func pref(_ c: NSTableColumn) -> CGFloat {
            if let w = saved[c.identifier.rawValue] { return max(c.minWidth, CGFloat(w)) }
            return max(c.minWidth, table.columns.first { $0.id == c.identifier.rawValue }?.width ?? c.width)
        }
        let avail = clip - sp * CGFloat(others.count + 1) - 22
        let prefSum = others.reduce(CGFloat(0)) { $0 + pref($1) }
        let minSum = others.reduce(CGFloat(0)) { $0 + $1.minWidth }
        var widths: [CGFloat]
        if avail - prefSum >= name.minWidth || prefSum <= minSum {
            widths = others.map(pref)
        } else {
            // 需要从其他列挤出的宽度，按各列可收缩量等比分摊
            let need = min(prefSum - minSum, name.minWidth - (avail - prefSum))
            widths = others.map { c in
                let p = pref(c), room = p - c.minWidth
                return floor(p - need * room / (prefSum - minSum))
            }
        }
        let used = widths.reduce(0, +)
        let want = max(name.minWidth, floor(avail - used))
        fitting = true
        for (c, w) in zip(others, widths) where abs(c.width - w) > 0.5 { c.width = w }
        if abs(name.width - want) > 0.5 { name.width = want }
        fitting = false
    }

    @objc private func paneResized(_ n: Notification) { fitColumns() }

    @objc private func columnResized(_ n: Notification) {
        guard !fitting, let c = n.userInfo?["NSTableColumn"] as? NSTableColumn else { return }
        let id = c.identifier.rawValue
        if id != "name" {
            var widths = Prefs.d.dictionary(forKey: "list_column_widths") as? [String: Double] ?? [:]
            widths[id] = Double(c.width)
            Prefs.d.set(widths, forKey: "list_column_widths")
        }
        fitColumns()
    }

    private static func kindText(_ e: JSON) -> String {
        if e["kind"].isNull { return Icons.kind(e) }
        return CardView.meta(e)
    }

    private static func statusTint(_ e: JSON) -> NSColor? {
        switch e["status"].str {
        case "auth_expired", "needs_login": return Tok.warn
        case "error": return Tok.danger
        default: return nil
        }
    }

    // MARK: 视图、排序与卡片大小

    private func loadDirView() {
        dirView = ViewMemory.get(state.path)
        slider.doubleValue = Double(dirView.card)
    }

    private func saveDirView() {
        guard query.isEmpty else { return }
        ViewMemory.set(state.path, dirView)
    }

    var viewMode: String { dirView.view }

    func setView(_ v: String) {
        guard v == "cards" || v == "list" else { return }
        dirView.view = v
        saveDirView()
        applyView()
    }

    private func applyView() {
        let cards = dirView.view == "cards"
        viewSeg.selectedSegment = cards ? 0 : 1
        slider.isHidden = !cards || (view.bounds.width > 0 && view.bounds.width < 560)
        gridScroll.isHidden = !cards
        table.scroll.isHidden = cards
        skeleton.cards = cards
        skeleton.cardWidth = CGFloat(dirView.card)
        if cards { layoutGrid(force: true); grid.reloadData(); restoreSelectionInGrid() }
        else { table.table.reloadData(); fitColumns() }
    }

    func setCardSize(_ n: Int) {
        let v = Theme.clampCard(n)
        guard v != dirView.card else { return }
        dirView.card = v
        slider.doubleValue = Double(v)
        skeleton.cardWidth = CGFloat(v)
        layoutGrid(force: true)
        saveDirView()
    }

    func zoom(_ delta: Int) {
        if dirView.view != "cards" { setView("cards") }
        setCardSize(dirView.card + delta)
    }

    func setSort(_ key: String, asc: Bool) {
        table.setSort(key, ascending: asc)
        sortChanged(key, asc)
    }

    private func sortChanged(_ k: String, _ asc: Bool) {
        dirView.sort = k
        dirView.asc = asc
        saveDirView()
        grid.reloadData()
        restoreSelectionInGrid()
    }

    override func viewDidLayout() {
        super.viewDidLayout()
        layoutGrid(force: false)
        fitColumns()
        // 窄窗格（分屏）里收起卡片大小滑块，大小仍可用 ⌘+ / ⌘− 与捏合调整
        slider.isHidden = dirView.view != "cards" || view.bounds.width < 560
    }

    /// 网格自适应列数：按卡片大小算列数，再把余量平均分给每列。
    private func layoutGrid(force: Bool) {
        guard let layout = grid.collectionViewLayout as? NSCollectionViewFlowLayout else { return }
        let width = gridScroll.contentSize.width
        guard width > 40, force || abs(width - lastGridWidth) > 0.5 else { return }
        lastGridWidth = width
        let sp = layout.minimumInteritemSpacing
        let avail = width - layout.sectionInset.left - layout.sectionInset.right - 1
        let card = CGFloat(dirView.card)
        let cols = max(1, Int((avail + sp) / (card + sp)))
        let w = floor((avail - sp * CGFloat(cols - 1)) / CGFloat(cols))
        layout.itemSize = NSSize(width: w, height: CardView.height(for: w))
        layout.invalidateLayout()
    }

    // MARK: 导航与加载

    func navigate(_ p: String, record: Bool = true) {
        let np = p.isEmpty ? "/" : p
        if record && np != state.path {
            state.back.append(state.path)
            if state.back.count > 60 { state.back.removeFirst() }
            state.forward.removeAll()
        }
        started = true
        state.path = np
        state.selection = []
        state.scroll = 0
        restoredScroll = true
        query = ""
        search.reset()
        if np != "/" && !AppState.shared.isManaging { LastDir.set(np) }
        loadDirView()
        applyView()
        rebuildCrumbs()
        reload()
        host?.paneChanged(self)
    }

    /// 已经开始加载过（标签页第一次显示时才加载）。
    private(set) var started = false

    /// 第一次显示：按保存的状态加载（恢复的标签页不记历史）。
    func start() {
        guard !started else { return }
        started = true
        _ = view
        loadDirView()
        applyView()
        reload()
        host?.paneChanged(self)
    }

    var canGoBack: Bool { !state.back.isEmpty }
    var canGoForward: Bool { !state.forward.isEmpty }
    func goBack() { if let p = state.back.popLast() { state.forward.append(state.path); navigate(p, record: false) } }
    func goForward() { if let p = state.forward.popLast() { state.back.append(state.path); navigate(p, record: false) } }
    func goUp() { if state.path != "/" { navigate(Paths.parent(state.path)) } }

    private var cacheKey: String { api.prefix + "|" + state.path }

    /// 读取当前目录。有缓存时先显示缓存并在顶栏转细进度条；没有时显示骨架。quiet：后台刷新（事件触发），不动界面状态。
    func reload(quiet: Bool = false) {
        generation += 1
        let gen = generation
        let p = state.path, q = query
        ready = false
        footerError = ""
        slowTimer?.invalidate()
        if q.isEmpty, !quiet, let c = DirCache.shared.get(cacheKey) {
            showingCache = true
            applyEntries(c.entries, truncated: c.truncated)
            progress.start()
        } else if !quiet {
            showingCache = false
            showSkeleton()
        }
        rebuildCrumbs()
        Task { [weak self] in
            guard let self else { return }
            do {
                var all: [JSON] = []
                var more = false
                if q.isEmpty {
                    var cursor: String?
                    repeat {
                        let r = try await self.api.get("/fs/list", ["path": p, "cursor": cursor, "limit": "1000"], timeout: 60)
                        all += r.items
                        cursor = r["next_cursor"].string.flatMap { $0.isEmpty ? nil : $0 }
                    } while cursor != nil && all.count < 5000
                    more = cursor != nil
                } else {
                    let pat = q.contains("*") || q.contains("?") ? q : "*\(q)*"
                    let r = try await self.api.get("/fs/find", ["path": p, "name": pat, "limit": "1000"], timeout: 120)
                    all = r.items
                    more = !(r["next_cursor"].string ?? "").isEmpty
                }
                guard gen == self.generation else { return }
                if q.isEmpty { DirCache.shared.set(self.cacheKey, entries: all, truncated: more) }
                self.finishLoading()
                self.applyEntries(all, truncated: more, keepScroll: quiet || self.showingCache)
                self.ready = true
                if p != "/" && q.isEmpty {
                    let qt = (try? await self.api.get("/quota", ["path": p])) ?? .null
                    guard gen == self.generation else { return }
                    self.quota = qt
                    self.updateFooter()
                } else { self.quota = .null }
            } catch {
                guard gen == self.generation else { return }
                self.finishLoading()
                if quiet { self.ready = true; return }
                if self.showingCache {
                    self.footerError = tr("files.refresh_failed", ["error": errText(error)])
                    self.updateFooter()
                } else {
                    self.showError(error)
                }
                self.ready = true
            }
        }
        if !quiet && !showingCache {
            let t = Timer(timeInterval: App.selftest ? 3600 : 10, repeats: false) { [weak self] _ in
                MainActor.assumeIsolated {
                    guard let self, gen == self.generation, !self.ready else { return }
                    self.skeleton.slow()
                }
            }
            RunLoop.main.add(t, forMode: .common)
            slowTimer = t
        }
    }

    private func finishLoading() {
        slowTimer?.invalidate()
        progress.stop()
        skeleton.hide()
    }

    /// 骨架（第一次打开、没有缓存）。
    func showSkeleton() {
        stateBox.hide()
        skeleton.cards = dirView.view == "cards"
        skeleton.cardWidth = CGFloat(dirView.card)
        skeleton.rowHeight = Theme.rowHeight
        skeleton.show(dir: state.path == "/" ? tr("files.storages") : Paths.base(state.path))
        updateFooter()
    }

    /// 自测：显示「仍在读取」。
    func showSlowForTest() { skeleton.slow() }

    private func cancelLoad() {
        generation += 1
        finishLoading()
        ready = true
        stateBox.show(.cancelled, tr("files.reading_cancelled"), detail: state.path, action: (tr("common.retry"), { [weak self] in self?.reload() }))
    }

    private func showError(_ err: Error) {
        entries = []
        quota = .null
        table.setRows([])
        grid.reloadData()
        stateBox.show(.error, tr("files.load_failed_title"), detail: errText(err), action: (tr("common.retry"), { [weak self] in self?.reload() }))
        updateFooter()
    }

    /// 显示一批条目（过滤隐藏文件；账号型存储的第一层标成存储桶）。
    private func applyEntries(_ all: [JSON], truncated more: Bool? = nil, keepScroll: Bool = false) {
        raw = all
        AppState.shared.noteStorages(all)
        if let m = more { truncated = m }
        var list = Prefs.showHidden ? all : all.filter { !$0["name"].str.hasPrefix(".") }
        let bucket = isBucketList(list)
        if bucket {
            list = list.map { e in
                var e = e
                e["bucket"] = true
                e["region"] = e["extra"]["region"]
                e["storage_class"] = e["extra"]["storage_class"]
                e["created"] = e["extra"]["created"]
                return e
            }
        }
        if bucket != bucketMode { setColumns(bucket: bucket) }
        table.table.tableColumn(withIdentifier: .init("location"))?.isHidden = query.isEmpty
        fitColumns()
        entries = list
        let scrollY = currentScroll()
        table.setRows(list, keepSelection: true)
        if !state.selection.isEmpty && table.selected.isEmpty {
            let want = Set(state.selection)
            table.table.selectRowIndexes(IndexSet(table.rows.indices.filter { want.contains(table.key(table.rows[$0])) }), byExtendingSelection: false)
        }
        grid.reloadData()
        restoreSelectionInGrid()
        if list.isEmpty {
            if !query.isEmpty { stateBox.show(.search, tr("files.no_results"), detail: tr("files.no_results_detail", ["q": query])) }
            else if state.path == "/" {
                stateBox.show(.storage, tr("files.no_storages"), detail: tr("files.no_storages_detail"),
                              action: (tr("storages.add"), { App.delegate?.showSettings("storages") }))
            } else { stateBox.show(.folder, tr("files.empty_folder"), detail: tr("files.empty_hint")) }
        } else { stateBox.hide() }
        updateFooter()
        if restoredScroll == false && state.scroll > 0 {
            restoredScroll = true
            DispatchQueue.main.async { [weak self] in self?.scroll(to: self?.state.scroll ?? 0) }
        } else if keepScroll {
            scroll(to: scrollY)
        }
        host?.paneChanged(self)
    }

    private func isBucketList(_ list: [JSON]) -> Bool {
        let c = Paths.components(state.path)
        guard c.count == 1, query.isEmpty else { return false }
        if let root = AppState.shared.rootEntries.first(where: { $0["name"].str == c[0] }), root["driver"].str.hasSuffix("_account") { return true }
        return !list.isEmpty && list.allSatisfy { $0["is_dir"].bool && !$0["extra"]["region"].str.isEmpty }
    }

    /// 自测：直接显示一组条目（例如内核还没有账号型驱动时的存储桶列表）。
    func showFixture(path: String, entries list: [JSON]) {
        generation += 1
        state.path = path
        query = ""
        quota = .null
        rebuildCrumbs()
        finishLoading()
        applyEntries(list, truncated: false)
        ready = true
    }

    private func currentScroll() -> Double {
        Double((dirView.view == "cards" ? gridScroll : table.scroll).contentView.bounds.origin.y)
    }

    private func scroll(to y: Double) {
        let sv = dirView.view == "cards" ? gridScroll : table.scroll
        sv.contentView.scroll(to: NSPoint(x: 0, y: y))
        sv.reflectScrolledClipView(sv.contentView)
    }

    @objc private func scrolled() {
        state.scroll = currentScroll()
        host?.saveSoon()
    }

    // MARK: 面包屑

    private func rebuildCrumbs() {
        var views: [NSView] = []
        let comps = Paths.components(state.path)
        if comps.isEmpty {
            views.append(CrumbView(title: tr("files.storages"), image: sym("externaldrive", size: 12)?.tinted(Tok.fg2), last: true))
        }
        var items: [(String, String, NSImage?)] = []
        var p = ""
        for (i, c) in comps.enumerated() {
            p += "/" + c
            var img: NSImage?
            if i == 0 {
                let root = AppState.shared.rootEntries.first { $0["name"].str == c }
                img = Glyph.image(for: ["kind": JSON(root?["kind"].string ?? "storage"), "driver": root?["driver"] ?? .null], size: 16)
            }
            items.append((c, p, img))
        }
        // 层级太深时把中间几段收进「…」
        var shown = items
        var hidden: [(String, String, NSImage?)] = []
        if items.count > 4 {
            shown = [items[0]] + items.suffix(2)
            hidden = Array(items[1..<(items.count - 2)])
        }
        for (i, it) in shown.enumerated() {
            if i > 0 || !views.isEmpty { views.append(chevron()) }
            if i == 1 && !hidden.isEmpty {
                let more = CrumbView(title: "…", image: nil, last: false)
                more.onClick = { [weak self, weak more] _ in
                    guard let self, let more else { return }
                    let m = NSMenu()
                    for h in hidden { m.addItem(NSMenuItem(h.0, symbol: "folder") { [weak self] in self?.navigate(h.1) }) }
                    m.popUp(positioning: nil, at: NSPoint(x: 0, y: more.bounds.maxY + 4), in: more)
                }
                views.append(more)
                views.append(chevron())
            }
            let last = it.1 == shown.last?.1
            let cv = CrumbView(title: it.0, image: it.2, last: last)
            let target = it.1
            cv.onClick = { [weak self] _ in if target != self?.state.path || !(self?.query.isEmpty ?? true) { self?.navigate(target) } }
            views.append(cv)
        }
        if !query.isEmpty {
            views.append(chevron())
            views.append(CrumbView(title: tr("files.search_title", ["q": query]), image: sym("magnifyingglass", size: 11)?.tinted(Tok.fg2), last: true))
        }
        crumbs.setViews(views, in: .leading)
    }

    private func chevron() -> NSView {
        let iv = NSImageView(image: sym("chevron.right", size: 9, weight: .semibold) ?? NSImage())
        iv.contentTintColor = Tok.fg3
        return iv
    }

    // MARK: 搜索

    private func runSearch(_ q: String) {
        query = q
        rebuildCrumbs()
        reload()
        host?.paneChanged(self)
    }

    /// 按代码搜索（自测、菜单）。
    func searchFor(_ q: String) {
        search.field.stringValue = q
        runSearch(q)
    }

    func focusSearch() { view.window?.makeFirstResponder(search.field) }

    // MARK: 底部状态与提示

    private func updateFooter() {
        let n = entries.count, s = selection.count
        var t = skeleton.isHidden ? (s > 0 ? tr("files.count_selected", ["n": n, "s": s]) : tr("files.count", ["n": n])) : ""
        if truncated { t += " · " + tr("files.truncated") }
        if !footerError.isEmpty {
            footer.stringValue = footerError
            footer.textColor = Tok.warn
        } else {
            footer.stringValue = t
            footer.textColor = Tok.fg2
        }
        if !quota.isNull && quota["total"].int64 > 0 {
            footerRight.stringValue = tr("files.quota", ["used": Fmt.bytes(quota["used"].int64), "total": Fmt.bytes(quota["total"].int64)])
        } else { footerRight.stringValue = "" }
    }

    /// 提示条（复制路径、已开始复制等）。
    func flash(_ text: String) {
        guard !text.isEmpty else { return }
        host?.toast(text)
    }

    // MARK: 选择与打开

    var selection: [JSON] {
        if dirView.view == "cards" {
            return grid.selectionIndexPaths.map(\.item).sorted().compactMap { $0 < table.rows.count ? table.rows[$0] : nil }
        }
        return table.selected
    }

    private func selectionChanged() {
        state.selection = selection.map { $0["path"].str }
        updateFooter()
        host?.saveSoon()
    }

    private func restoreSelectionInGrid() {
        let want = Set(state.selection)
        guard !want.isEmpty else { return }
        let ips = Set(table.rows.indices.filter { want.contains(table.rows[$0]["path"].str) }.map { IndexPath(item: $0, section: 0) })
        grid.selectionIndexPaths = ips
    }

    func open(_ e: JSON) {
        if e["is_dir"].bool {
            if ["auth_expired", "needs_login"].contains(e["status"].str) {
                if e["kind"].str == "storage" { StoragesPage.open(name: e["name"].str, relogin: true, in: window) }
                else if !e["kind"].isNull { App.delegate?.showSettings(e["kind"].str == "remote" ? "remotes" : "storages") }
                return
            }
            navigate(e["path"].str)
        } else if PlayerWindowController.playable(e), !Dialog.suppressed {
            playOnline(e)
        } else {
            quickLook([e])
        }
    }

    // MARK: 文件操作

    func newFolder() {
        guard !isRoot else { App.delegate?.showSettings("storages"); return }
        Task {
            guard let name = await Dialog.prompt(tr("files.new_folder"), value: tr("files.untitled_folder"), ok: tr("common.create"), in: window),
                  !name.trimmingCharacters(in: .whitespaces).isEmpty else { return }
            do { _ = try await api.post("/fs/mkdir", ["path": JSON(Paths.join(state.path, name.trimmingCharacters(in: .whitespaces)))]); reload(quiet: true) }
            catch { Dialog.error(error, in: window) }
        }
    }

    func renameSelection() {
        guard let e = selection.first, selection.count == 1, e["kind"].isNull else { return }
        Task {
            guard let name = await Dialog.prompt(tr("files.rename"), value: e["name"].str, ok: tr("files.rename"), in: window),
                  !name.isEmpty, name != e["name"].str else { return }
            do { _ = try await api.post("/fs/rename", ["path": JSON(e["path"].str), "new_name": JSON(name)]); reload(quiet: true) }
            catch { Dialog.error(error, in: window) }
        }
    }

    func deleteSelection(permanent: Bool = false) { delete(selection, preferPurge: permanent) }

    /// 删除：先问内核每个条目进哪种回收站（/fs/delete-info），再弹确认框选「移到回收站」或「彻底删除」。
    private func delete(_ items: [JSON], preferPurge: Bool = false) {
        let list = items.filter { $0["kind"].isNull }
        guard !list.isEmpty else { return }
        Task {
            let info = (try? await api.post("/fs/delete-info", ["paths": .array(list.map { .string($0["path"].str) })])) ?? .null
            let sheet = DeleteSheet(items: list, info: info, preferPurge: preferPurge)
            sheet.onChoice = { [weak self] choice in
                guard let self else { return }
                Task {
                    do {
                        for e in list {
                            _ = try await self.api.post("/fs/delete", ["path": JSON(e["path"].str), "permanent": .bool(choice == .purge)])
                        }
                    } catch { Dialog.error(error, in: self.window) }
                    self.reload(quiet: true)
                }
            }
            sheet.present(in: window)
        }
    }

    func copyPath() {
        let ps = selection.map { $0["path"].str }
        Clipboard.copy(ps.isEmpty ? state.path : ps.joined(separator: "\n"))
        flash(tr("files.path_copied"))
    }

    /// 复制 / 移动到另一个目录（选目录）。
    func transfer(_ items: [JSON], move: Bool) {
        let list = items.filter { $0["kind"].isNull }
        guard !list.isEmpty else { return }
        let picker = RemotePicker(title: move ? tr("files.move_to") : tr("files.copy_to"), start: state.path, ok: move ? tr("files.move") : tr("files.copy"))
        picker.onPick = { [weak self] dir in self?.runTransfer(list, to: dir, move: move) }
        picker.present(in: window)
    }

    func runTransfer(_ list: [JSON], to dir: String, move: Bool) {
        Task {
            let n = await FileOps.transfer(list, to: dir, move: move, api: api, window: window)
            if n > 0 { flash(tr(move ? "files.move_started" : "files.copy_started", ["n": n])) }
            reload(quiet: true)
            host?.refreshOtherPane(than: self, path: dir)
        }
    }

    /// 下载到本机：本机模式用 download 传输任务（界面关掉也会继续）；管理服务器时任务会在服务器上运行，改为界面里流式下载。
    func download(_ items: [JSON]? = nil) {
        let list = (items ?? selection).filter { $0["kind"].isNull }
        guard !list.isEmpty else { return }
        let panel = NSOpenPanel()
        panel.canChooseDirectories = true
        panel.canChooseFiles = false
        panel.canCreateDirectories = true
        panel.prompt = tr("files.download_here")
        panel.directoryURL = FileManager.default.urls(for: .downloadsDirectory, in: .userDomainMask).first
        guard let w = window, !Dialog.suppressed else { return }
        panel.beginSheetModal(for: w) { [weak self] r in
            guard r == .OK, let dir = panel.url, let self else { return }
            Task { @MainActor in
                for e in list {
                    let dst = dir.appendingPathComponent(e["name"].str)
                    if !AppState.shared.isLocalOwner {
                        AppState.shared.uploads.downloadDetached(e, to: dst, api: self.api)
                    } else {
                        do {
                            _ = try await self.api.post("/tasks", ["kind": "download", "src": JSON(e["path"].str), "dst": JSON(dst.path), "conflict": "rename"])
                        } catch { Dialog.error(error, in: self.window); return }
                    }
                }
                self.flash(tr("files.download_started", ["n": list.count]))
            }
        }
    }

    func chooseUpload(folders: Bool) {
        guard !isRoot else { flash(tr("files.pick_storage_first")); return }
        let panel = NSOpenPanel()
        panel.canChooseDirectories = folders
        panel.canChooseFiles = !folders
        panel.allowsMultipleSelection = true
        panel.prompt = tr("files.upload")
        guard let w = window, !Dialog.suppressed else { return }
        panel.beginSheetModal(for: w) { [weak self] r in
            guard r == .OK, let self else { return }
            let urls = panel.urls
            Task { @MainActor in await self.upload(urls, into: self.state.path) }
        }
    }

    private func upload(_ urls: [URL], into dir: String) async {
        let n = await FileOps.upload(urls, to: dir, api: api, existing: dir == state.path ? raw : nil, window: window)
        if n > 0 { flash(tr("files.upload_started", ["n": n])) }
    }

    // MARK: 复制、剪切、粘贴（⌘C / ⌘X / ⌘V，经响应链从「编辑」菜单来）

    @objc func copy(_ sender: Any?) {
        let list = selection.filter { $0["kind"].isNull }
        guard !list.isEmpty else { return }
        FileClipboard.write(list, cut: false, api: api)
        host?.refreshCut()
        flash(tr("files.copied", ["n": list.count]))
    }

    @objc func cut(_ sender: Any?) {
        let list = selection.filter { $0["kind"].isNull }
        guard !list.isEmpty else { return }
        FileClipboard.write(list, cut: true, api: api)
        host?.refreshCut()
        flash(tr("files.cut_done", ["n": list.count]))
    }

    @objc func paste(_ sender: Any?) {
        // 剪贴板里没有文件而有文字、且是分享链接：打开「打开分享链接」（spec §8.4；先 /shares/parse，不联网）
        if ShareOpen.clipboardHasText {
            let here = isRoot ? nil : state.path
            Task {
                if await ShareOpen.handlePaste(suggestedTarget: here, in: window) { return }
                if isRoot { flash(tr("files.pick_storage_first")) }
            }
            return
        }
        guard !isRoot else { flash(tr("files.pick_storage_first")); return }
        let dir = state.path
        Task {
            let msg = await FileClipboard.paste(into: dir, api: api, existing: raw, window: window)
            host?.refreshCut()
            flash(msg)
            reload(quiet: true)
        }
    }

    @objc override func selectAll(_ sender: Any?) {
        if dirView.view == "cards" { grid.selectAll(sender) } else { table.table.selectAll(sender) }
    }

    func validateMenuItem(_ item: NSMenuItem) -> Bool {
        switch item.action {
        case #selector(copy(_:)), #selector(cut(_:)): return selection.contains { $0["kind"].isNull }
        case #selector(paste(_:)): return (!isRoot && FileClipboard.canPaste) || ShareOpen.clipboardHasText
        default: return true
        }
    }

    /// 剪切状态变化后重画（被剪切的条目半透明）。
    func refreshCut() {
        table.table.reloadData()
        for case let it as CardItem in grid.visibleItems() { it.card.dimmed = FileClipboard.cutPaths.contains(it.card.entry["path"].str) }
    }

    // MARK: 在线播放

    func playOnline(_ e: JSON) {
        PlayerWindowController.show(e, in: window) { [weak self] e in self?.download([e]) }
    }

    // MARK: Quick Look

    func quickLook(_ items: [JSON]? = nil) {
        let list = (items ?? selection).filter { !$0["is_dir"].bool }
        guard !list.isEmpty, !Dialog.suppressed else { return }
        let big = list.reduce(Int64(0)) { $0 + $1["size"].int64 }
        Task {
            if big > 512 * 1024 * 1024, !(await Dialog.confirm(tr("files.preview_big"), Fmt.bytes(big), ok: tr("files.quicklook"), in: window)) { return }
            progress.start()
            var urls: [URL] = []
            for e in list.prefix(20) {
                do { urls.append(try await PreviewCache.fetch(e, api: api)) } catch { Dialog.error(error, in: window); break }
            }
            progress.stop()
            guard !urls.isEmpty, let panel = QLPreviewPanel.shared() else { return }
            previewURLs = urls
            if panel.isVisible { panel.reloadData() } else { panel.makeKeyAndOrderFront(nil) }
        }
    }

    nonisolated override func acceptsPreviewPanelControl(_ panel: QLPreviewPanel!) -> Bool { true }
    nonisolated override func beginPreviewPanelControl(_ panel: QLPreviewPanel!) {
        MainActor.assumeIsolated { panel.dataSource = self; panel.delegate = self }
    }
    nonisolated override func endPreviewPanelControl(_ panel: QLPreviewPanel!) {
        MainActor.assumeIsolated { panel.dataSource = nil; panel.delegate = nil }
    }
    func numberOfPreviewItems(in panel: QLPreviewPanel!) -> Int { previewURLs.count }
    func previewPanel(_ panel: QLPreviewPanel!, previewItemAt index: Int) -> QLPreviewItem! { previewURLs[index] as NSURL }

    // MARK: 属性与分享

    func showInfo() {
        guard let e = selection.first else { return }
        InfoSheet(entry: e).present(in: window)
    }

    func share(_ items: [JSON]) {
        let list = items.filter { $0["kind"].isNull }
        guard !list.isEmpty else { return }
        ShareSheet(paths: list.map { $0["path"].str }).present(in: window)
    }

    /// 文件：「生成访问链接」；目录：「导出访问链接」（spec §8.5）。
    func publicLink(_ e: JSON) {
        if e["is_dir"].bool { ExportLinksSheet(entry: e).present(in: window) } else { PublicLinkSheet(entry: e).present(in: window) }
    }

    /// 分享与访问链接菜单项（spec §8.5 第 4 条）：按驱动声明的链接能力出现；
    /// 访问链接只对单个文件或单个目录可用。驱动表没有链接能力声明（旧版内核）时保持原来「分享…」总显示。
    func linkMenuItems(_ files: [JSON]) -> [NSMenuItem] {
        let st = AppState.shared
        let caps = files.map { st.linkCaps(for: $0) }
        var out: [NSMenuItem] = []
        if files.count == 1, let e = files.first, caps.first??.contains(LinkCap.publicLink) == true {
            let title = e["is_dir"].bool ? tr("plink.menu_export") : tr("plink.menu_create")
            out.append(NSMenuItem(title, symbol: e["is_dir"].bool ? "list.bullet.rectangle" : "link") { [weak self] in self?.publicLink(e) })
        }
        let legacy = caps.contains { $0 == nil }
        if legacy || caps.allSatisfy({ $0?.contains(LinkCap.share) == true }) {
            out.append(NSMenuItem(tr("files.share"), symbol: "square.and.arrow.up") { [weak self] in self?.share(files) })
        }
        return out
    }

    // MARK: 右键菜单

    func contextMenu(_ sel: [JSON]) -> NSMenu {
        let m = NSMenu()
        let files = sel.filter { $0["kind"].isNull }
        if sel.isEmpty {
            if !isRoot {
                m.addItem(NSMenuItem(tr("files.new_folder"), symbol: "folder.badge.plus") { [weak self] in self?.newFolder() })
                m.addItem(NSMenuItem(tr("files.upload_files"), symbol: "square.and.arrow.up") { [weak self] in self?.chooseUpload(folders: false) })
                m.addItem(NSMenuItem(tr("files.upload_folder"), symbol: "folder") { [weak self] in self?.chooseUpload(folders: true) })
                m.addItem(.separator())
                m.addItem(NSMenuItem(tr("menu.paste"), symbol: "doc.on.clipboard", enabled: FileClipboard.canPaste) { [weak self] in self?.paste(nil) })
                m.addItem(.separator())
            }
            let viewItem = NSMenuItem(title: tr("files.view_as"), action: nil, keyEquivalent: "")
            let vm = NSMenu()
            for (v, t) in [("cards", tr("files.view_cards")), ("list", tr("files.view_list"))] {
                let it = NSMenuItem(t) { [weak self] in self?.setView(v) }
                it.state = dirView.view == v ? .on : .off
                vm.addItem(it)
            }
            viewItem.submenu = vm
            m.addItem(viewItem)
            let sortItem = NSMenuItem(title: tr("files.sort_by"), action: nil, keyEquivalent: "")
            let sm = NSMenu()
            let keys: [(String, String)] = bucketMode
                ? [("name", tr("files.col_name")), ("region", tr("files.col_region")), ("created", tr("files.col_created"))]
                : [("name", tr("files.col_name")), ("modified", tr("files.col_modified")), ("size", tr("files.col_size")), ("kind", tr("files.col_kind"))]
            for (k, t) in keys {
                let it = NSMenuItem(t) { [weak self] in
                    guard let self else { return }
                    self.setSort(k, asc: self.dirView.sort == k ? !self.dirView.asc : k == "name")
                }
                it.state = dirView.sort == k ? .on : .off
                sm.addItem(it)
            }
            sortItem.submenu = sm
            m.addItem(sortItem)
            m.addItem(.separator())
            m.addItem(NSMenuItem(tr("common.refresh"), symbol: "arrow.clockwise") { [weak self] in self?.reload() })
            return m
        }
        if sel.count == 1 {
            let e = sel[0]
            m.addItem(NSMenuItem(e["is_dir"].bool ? tr("files.open") : tr("files.quicklook"), symbol: e["is_dir"].bool ? "folder" : "eye") { [weak self] in self?.open(e) })
            if e["is_dir"].bool {
                m.addItem(NSMenuItem(tr("files.open_new_tab"), symbol: "plus.square.on.square") { [weak self] in self?.host?.newTab(path: e["path"].str) })
                if host?.isSplit(self) == true {
                    m.addItem(NSMenuItem(tr("files.open_other_side"), symbol: "rectangle.split.2x1") { [weak self] in
                        guard let self else { return }
                        self.host?.openInOtherPane(than: self, path: e["path"].str)
                    })
                }
            }
            if !query.isEmpty {
                m.addItem(NSMenuItem(tr("files.show_in_folder"), symbol: "arrow.turn.up.left") { [weak self] in self?.navigate(Paths.parent(e["path"].str)) })
            }
            if !e["kind"].isNull {
                m.addItem(.separator())
                if e["kind"].str == "storage" {
                    m.addItem(NSMenuItem(tr("files.manage_storage"), symbol: "externaldrive") { App.delegate?.showSettings("storages") })
                } else {
                    m.addItem(NSMenuItem(tr("nav.remotes"), symbol: "server.rack") { App.delegate?.showSettings("remotes") })
                }
                m.addItem(NSMenuItem(tr("files.copy_path"), symbol: "link") { Clipboard.copy(e["path"].str) })
                return m
            }
        } else if files.allSatisfy({ !$0["is_dir"].bool }) {
            if files.count == 1, let e = files.first, PlayerWindowController.playable(e) {
                m.addItem(NSMenuItem(tr("player.play_online"), symbol: "play.circle") { [weak self] in self?.playOnline(e) })
            }
            m.addItem(NSMenuItem(tr("files.quicklook"), symbol: "eye") { [weak self] in self?.quickLook(sel) })
        }
        guard !files.isEmpty else { return m }
        m.addItem(.separator())
        m.addItem(NSMenuItem(tr("menu.copy"), symbol: "doc.on.doc") { [weak self] in self?.copy(nil) })
        m.addItem(NSMenuItem(tr("menu.cut"), symbol: "scissors") { [weak self] in self?.cut(nil) })
        m.addItem(NSMenuItem(tr("files.download") + "…", symbol: "arrow.down.circle") { [weak self] in self?.download(files) })
        m.addItem(NSMenuItem(tr("files.copy_to"), symbol: "doc.on.doc") { [weak self] in self?.transfer(files, move: false) })
        m.addItem(NSMenuItem(tr("files.move_to"), symbol: "arrow.right.doc.on.clipboard") { [weak self] in self?.transfer(files, move: true) })
        if files.count == 1 {
            m.addItem(NSMenuItem(tr("files.rename"), symbol: "pencil") { [weak self] in self?.renameSelection() })
        }
        m.addItem(.separator())
        m.addItem(NSMenuItem(tr("files.get_info"), symbol: "info.circle") { [weak self] in self?.showInfo() })
        for it in linkMenuItems(files) { m.addItem(it) }
        m.addItem(NSMenuItem(tr("files.copy_path"), symbol: "link") { [weak self] in self?.copyPath() })
        m.addItem(.separator())
        m.addItem(NSMenuItem(tr("files.delete"), symbol: "trash") { [weak self] in self?.delete(files) })
        return m
    }

    func menuNeedsUpdate(_ menu: NSMenu) {
        menu.removeAllItems()
        if menu === table.table.headerView?.menu {
            // 表头右键：选择显示哪些列
            let hidden = Self.hiddenColumns(bucket: bucketMode)
            for c in table.columns where Self.optionalColumns.contains(c.id) {
                let it = NSMenuItem(c.title) { [weak self] in self?.toggleColumn(c.id) }
                it.state = hidden.contains(c.id) ? .off : .on
                menu.addItem(it)
            }
            return
        }
        // 卡片视图：右键点在未选中的卡片上时以那一张为对象
        var sel = selection
        if let ev = NSApp.currentEvent {
            let pt = grid.convert(ev.locationInWindow, from: nil)
            if let ip = grid.indexPathForItem(at: pt), ip.item < table.rows.count {
                if !grid.selectionIndexPaths.contains(ip) { grid.selectionIndexPaths = [ip]; sel = [table.rows[ip.item]]; selectionChanged() }
            } else { sel = [] }
        }
        for it in contextMenu(sel).items { it.menu?.removeItem(it); menu.addItem(it) }
    }

    // MARK: 拖放

    /// 放到哪个目录：目标是目录时放进去，否则放在当前目录。
    private func dropDir(_ target: JSON?) -> String? {
        if let t = target {
            guard t["is_dir"].bool, t["kind"].isNull || t["kind"].str == "storage", !["auth_expired", "needs_login"].contains(t["status"].str) else { return nil }
            return t["path"].str
        }
        return isRoot || !query.isEmpty ? nil : state.path
    }

    private func validateDrop(_ info: NSDraggingInfo, _ target: JSON?) -> NSDragOperation {
        guard let dir = dropDir(target), dir != "/" else { return [] }
        let pb = info.draggingPasteboard
        if let (list, client, _) = FileClipboard.entries(pb) {
            guard client == api.prefix else { return [] }
            // 放回原目录、放进自己里面：不接受
            if list.allSatisfy({ Paths.parent($0["path"].str) == dir }) { return [] }
            if list.contains(where: { dir == $0["path"].str || dir.hasPrefix($0["path"].str + "/") }) { return [] }
            return NSEvent.modifierFlags.contains(.option) ? .move : .copy
        }
        // 本机文件，或别的程序（如微信聊天框）拖出的文件承诺
        guard !FileClipboard.localFiles(pb).isEmpty
            || pb.canReadObject(forClasses: [NSFilePromiseReceiver.self], options: nil) else {
            FileClipboard.logRejected(pb)
            return []
        }
        // 从别的程序拖入一律当复制上传，但回答的操作必须在对方允许的范围内，否则系统会作废这次拖放（微信只允许部分操作）
        let allowed = info.draggingSourceOperationMask
        return [NSDragOperation.copy, .generic, .move, .link].first { allowed.contains($0) } ?? .copy
    }

    private func acceptDrop(_ info: NSDraggingInfo, _ target: JSON?) -> Bool {
        guard let dir = dropDir(target), dir != "/" else { return false }
        let pb = info.draggingPasteboard
        if let (list, client, _) = FileClipboard.entries(pb) {
            guard client == api.prefix else { return false }
            runTransfer(list, to: dir, move: NSEvent.modifierFlags.contains(.option))
            return true
        }
        let urls = FileClipboard.localFiles(pb)
        FileClipboard.logDrop(urls.count, pb)
        if !urls.isEmpty {
            Task { await upload(urls, into: dir) }
            return true
        }
        let promises = (pb.readObjects(forClasses: [NSFilePromiseReceiver.self], options: nil) as? [NSFilePromiseReceiver]) ?? []
        guard !promises.isEmpty else { return false }
        Task {
            let got = await UploadStaging.receive(promises)
            if got.isEmpty { flash(tr("files.drop_receive_failed")); return }
            await upload(got, into: dir)
        }
        return true
    }

    // MARK: 卡片视图

    func collectionView(_ collectionView: NSCollectionView, numberOfItemsInSection section: Int) -> Int { table.rows.count }

    func collectionView(_ collectionView: NSCollectionView, itemForRepresentedObjectAt indexPath: IndexPath) -> NSCollectionViewItem {
        let it = collectionView.makeItem(withIdentifier: CardItem.id, for: indexPath) as! CardItem
        guard indexPath.item < table.rows.count else { return it }
        let e = table.rows[indexPath.item]
        let card = it.card
        card.localize()
        card.entry = e
        card.dimmed = FileClipboard.cutPaths.contains(e["path"].str)
        card.showActions = e["kind"].isNull
        card.thumb = nil
        if ThumbCache.eligible(e) {
            let k = ThumbCache.key(e)
            ThumbCache.shared.request(e, api: api) { [weak card] img in
                guard let card, ThumbCache.key(card.entry) == k else { return }
                card.thumb = img
            }
        }
        card.onDownload = { [weak self] in self?.download([e]) }
        card.onMore = { [weak self] anchor in
            guard let self else { return }
            let ip = IndexPath(item: indexPath.item, section: 0)
            if !self.grid.selectionIndexPaths.contains(ip) { self.grid.selectionIndexPaths = [ip]; self.selectionChanged() }
            self.contextMenu(self.selection).popUp(positioning: nil, at: NSPoint(x: 0, y: anchor.bounds.maxY + 4), in: anchor)
        }
        return it
    }

    func collectionView(_ collectionView: NSCollectionView, didSelectItemsAt indexPaths: Set<IndexPath>) { selectionChanged() }
    func collectionView(_ collectionView: NSCollectionView, didDeselectItemsAt indexPaths: Set<IndexPath>) { selectionChanged() }

    func collectionView(_ collectionView: NSCollectionView, pasteboardWriterForItemAt indexPath: IndexPath) -> NSPasteboardWriting? {
        indexPath.item < table.rows.count ? FileClipboard.dragItem(table.rows[indexPath.item], api: api) : nil
    }

    func collectionView(_ collectionView: NSCollectionView, validateDrop draggingInfo: NSDraggingInfo, proposedIndexPath: AutoreleasingUnsafeMutablePointer<NSIndexPath>,
                        dropOperation: UnsafeMutablePointer<NSCollectionView.DropOperation>) -> NSDragOperation {
        let ip = proposedIndexPath.pointee as IndexPath
        if dropOperation.pointee == .on, ip.item < table.rows.count {
            let r = validateDrop(draggingInfo, table.rows[ip.item])
            if r != [] { return r }
        }
        dropOperation.pointee = .before
        return validateDrop(draggingInfo, nil)
    }

    func collectionView(_ collectionView: NSCollectionView, acceptDrop draggingInfo: NSDraggingInfo, indexPath: IndexPath,
                        dropOperation: NSCollectionView.DropOperation) -> Bool {
        let t = dropOperation == .on && indexPath.item < table.rows.count ? table.rows[indexPath.item] : nil
        return acceptDrop(draggingInfo, t)
    }

    @objc private func gridDoubleClick(_ g: NSClickGestureRecognizer) {
        let pt = g.location(in: grid)
        if let ip = grid.indexPathForItem(at: pt), ip.item < table.rows.count { open(table.rows[ip.item]) }
    }

    private func gridKey(_ event: NSEvent) -> Bool {
        switch event.keyCode {
        case 49: quickLook(); return true
        case 36, 76: if selection.count == 1 { open(selection[0]) }; return true
        case 51 where event.modifierFlags.contains(.command): deleteSelection(permanent: event.modifierFlags.contains(.option)); return true
        default: return false
        }
    }

    /// 标签标题：「存储名 · 当前目录名」。
    var tabTitle: String {
        let c = Paths.components(state.path)
        guard let s = c.first else { return tr("files.storages") }
        return c.count == 1 ? s : s + " · " + c.last!
    }
}
