import AppKit
import LemuniDriveKit
import Quartz
import UniformTypeIdentifiers

/// 文件浏览（desktop.md §6.2「文件浏览」，对照 Web views/files）：路径栏、列表 / 图标视图、排序、多选、
/// 拖进上传（文件与文件夹，大文件断点续传）、拖到 Finder 下载、右键菜单、Quick Look、搜索、属性、分享。
/// 根目录列出存储与远程服务器及其状态（需要重新登录的醒目标记）。
final class FilesPage: Page, NSFilePromiseProviderDelegate, QLPreviewPanelDataSource, QLPreviewPanelDelegate,
    NSCollectionViewDataSource, NSCollectionViewDelegate, NSMenuDelegate {
    private(set) var path = "/"
    private var back: [String] = []
    private var forward: [String] = []
    private var entries: [JSON] = []
    private var query = ""
    private var truncated = false
    private var quota: JSON = .null
    private var generation = 0

    private var table: DataTable!
    private let grid = NSCollectionView()
    private let gridScroll = NSScrollView()
    private let pathBar = NSPathControl()
    private let footer = UI.label("", size: 11, color: .secondaryLabelColor)
    private let footerRight = UI.label("", size: 11, color: .secondaryLabelColor)
    private let spinner = NSProgressIndicator()
    private var flashTimer: Timer?
    private var previewURLs: [URL] = []
    private lazy var viewSeg: NSSegmentedControl = {
        let s = NSSegmentedControl(images: [sym("list.bullet", size: 13)!, sym("square.grid.2x2", size: 13)!], trackingMode: .selectOne, target: nil, action: nil)
        s.setToolTip(tr("files.as_list"), forSegment: 0)
        s.setToolTip(tr("files.as_icons"), forSegment: 1)
        s.selectedSegment = Prefs.fileView == "icons" ? 1 : 0
        s.onAction { [weak self] _ in self?.setViewMode(s.selectedSegment == 1 ? "icons" : "list") }
        return s
    }()
    private lazy var toolbarButtons: [NSView] = {
        let upload = NSPopUpButton(frame: .zero, pullsDown: true)
        upload.bezelStyle = .texturedRounded
        upload.addItem(withTitle: "")
        upload.lastItem?.image = sym("square.and.arrow.up", size: 13)
        upload.menu?.addItem(NSMenuItem(tr("files.upload_files")) { [weak self] in self?.chooseUpload(folders: false) })
        upload.menu?.addItem(NSMenuItem(tr("files.upload_folder")) { [weak self] in self?.chooseUpload(folders: true) })
        upload.toolTip = tr("files.upload")
        (upload.cell as? NSPopUpButtonCell)?.arrowPosition = .arrowAtBottom
        return [UI.iconButton("folder.badge.plus", tip: tr("files.new_folder")) { [weak self] in self?.newFolder() }, upload, viewSeg]
    }()

    init() { super.init("files") }
    required init?(coder: NSCoder) { fatalError() }

    override var pageTitle: String {
        if !query.isEmpty { return tr("files.search_title", ["q": query]) }
        if path == "/" { return tr("side.all_files") }
        return Paths.base(path)
    }
    override var subtitle: String { query.isEmpty ? (path == "/" ? "" : path) : path }
    override var actions: [NSView] { toolbarButtons }
    override var searchable: Bool { true }

    // MARK: 界面

    override func build() {
        table = DataTable([
            Column(id: "name", title: tr("files.col_name"), width: 360, min: 160,
                   text: { $0["name"].str }, icon: { Icons.file($0, size: 16) }, sort: { .s($0["name"].str) }),
            Column(id: "location", title: tr("files.col_location"), width: 220, secondary: true,
                   text: { Paths.parent($0["path"].str) }, sort: { .s($0["path"].str) }),
            Column(id: "modified", title: tr("files.col_modified"), width: 170, secondary: true,
                   text: { $0["kind"].isNull ? Fmt.date($0["mod_time"].date) : "—" }, sort: { .n($0["mod_time"].date?.timeIntervalSince1970 ?? 0) }),
            Column(id: "size", title: tr("files.col_size"), width: 90, align: .right, mono: true, secondary: true,
                   text: { $0["is_dir"].bool ? "—" : Fmt.bytes($0["size"].int64) }, sort: { .n($0["is_dir"].bool ? -1 : $0["size"].double) }),
            Column(id: "kind", title: tr("files.col_kind"), width: 150, secondary: true,
                   text: { e in Self.kindText(e) }, tint: { e in Self.statusTint(e) }, sort: { .s(Icons.kind($0)) }),
        ])
        table.key = { $0["path"].str }
        table.pinFirst = { $0["is_dir"].bool }
        table.table.sortDescriptors = [NSSortDescriptor(key: "name", ascending: true)]
        table.table.autosaveName = "LemuniDrive.files"
        table.table.autosaveTableColumns = !App.selftest
        table.onDoubleClick = { [weak self] e in self?.open(e) }
        table.onReturn = { [weak self] sel in if sel.count == 1 { self?.open(sel[0]) } }
        table.onSpace = { [weak self] _ in self?.quickLook() }
        table.onDelete = { [weak self] sel in self?.delete(sel) }
        table.onSelect = { [weak self] _ in self?.updateFooter() }
        table.menuFor = { [weak self] sel in self?.contextMenu(sel) }
        table.dragWriter = { [weak self] e in self?.promise(e) }
        table.dropValidate = { [weak self] info, target in self?.validateDrop(info, target) ?? [] }
        table.dropAccept = { [weak self] info, target in self?.acceptDrop(info, target) ?? false }
        table.table.registerForDraggedTypes([.fileURL])
        table.table.setDraggingSourceOperationMask(.copy, forLocal: false)
        table.table.tableColumn(withIdentifier: .init("location"))?.isHidden = true

        let layout = NSCollectionViewFlowLayout()
        layout.itemSize = NSSize(width: 104, height: 100)
        layout.minimumInteritemSpacing = 6
        layout.minimumLineSpacing = 8
        layout.sectionInset = NSEdgeInsets(top: 12, left: 14, bottom: 12, right: 14)
        grid.collectionViewLayout = layout
        grid.isSelectable = true
        grid.allowsMultipleSelection = true
        grid.dataSource = self
        grid.delegate = self
        grid.backgroundColors = [.clear]
        grid.register(FileGridItem.self, forItemWithIdentifier: FileGridItem.id)
        grid.registerForDraggedTypes([.fileURL])
        grid.setDraggingSourceOperationMask(.copy, forLocal: false)
        let dbl = NSClickGestureRecognizer(target: self, action: #selector(gridDoubleClick(_:)))
        dbl.numberOfClicksRequired = 2
        dbl.delaysPrimaryMouseButtonEvents = false
        grid.addGestureRecognizer(dbl)
        let gm = NSMenu()
        gm.delegate = self
        grid.menu = gm
        gridScroll.documentView = grid
        gridScroll.hasVerticalScroller = true
        gridScroll.drawsBackground = false

        pathBar.pathStyle = .standard
        pathBar.controlSize = .small
        pathBar.focusRingType = .none
        pathBar.target = self
        pathBar.action = #selector(pathClicked)
        spinner.style = .spinning
        spinner.controlSize = .small
        spinner.isDisplayedWhenStopped = false

        let bottom = UI.hstack([pathBar, UI.spacer(), spinner, footer, footerRight], spacing: 10)
        pathBar.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        let area = NSView()
        UI.pin(table.scroll, in: area)
        UI.pin(gridScroll, in: area)
        let wrap = NSView()
        UI.pin(bottom, in: wrap, insets: NSEdgeInsets(top: 4, left: 12, bottom: 5, right: 14))
        let stack = UI.vstack([area, UI.separator(), wrap], spacing: 0)
        for v in stack.arrangedSubviews { v.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true }
        area.setContentHuggingPriority(.init(1), for: .vertical)
        UI.pin(stack, in: view)
        applyViewMode()
        AppState.shared.events.on(self) { [weak self] type, data in
            guard let self, type == "fs.changed" else { return }
            let p = data["path"].str
            if self.query.isEmpty && (p == self.path || Paths.parent(p) == self.path) { self.refreshQuietly() }
        }
    }

    private static func kindText(_ e: JSON) -> String {
        if e["kind"].isNull { return Icons.kind(e) }
        switch e["status"].str {
        case "auth_expired": return tr("files.needs_login")
        case "error": return tr("files.status_error")
        case "disabled": return tr("files.status_disabled")
        default:
            if e["kind"].str == "remote" { return tr("files.kind_remote") }
            let d = AppState.shared.drivers.first { $0["id"].str == e["driver"].str }
            return d.map { bi($0, "name", "name_en") } ?? e["driver"].str
        }
    }

    private static func statusTint(_ e: JSON) -> NSColor? {
        switch e["status"].str {
        case "auth_expired": return .systemOrange
        case "error": return .systemRed
        default: return nil
        }
    }

    func setViewMode(_ m: String) {
        Prefs.fileView = m
        viewSeg.selectedSegment = m == "icons" ? 1 : 0
        applyViewMode()
    }

    private func applyViewMode() {
        let icons = Prefs.fileView == "icons"
        gridScroll.isHidden = !icons
        table.scroll.isHidden = icons
        if icons { grid.reloadData() }
    }

    // MARK: 导航与加载

    func navigate(_ p: String, record: Bool = true) {
        let np = p.isEmpty ? "/" : p
        if record && np != path { back.append(path); forward.removeAll() }
        path = np
        query = ""
        if let s = App.main?.window?.toolbar?.items.first(where: { $0 is NSSearchToolbarItem }) as? NSSearchToolbarItem { s.searchField.stringValue = "" }
        if isViewLoaded { reload() }
        App.main?.refreshToolbar()
        App.main?.sidebar.select(id: "files", path: path)
    }

    func goBack() { if let p = back.popLast() { forward.append(path); navigate(p, record: false) } }
    func goForward() { if let p = forward.popLast() { back.append(path); navigate(p, record: false) } }
    func goUp() { if path != "/" { navigate(Paths.parent(path)) } }

    override func reload() {
        loaded = true
        generation += 1
        let gen = generation
        let p = path, q = query
        spinner.startAnimation(nil)
        if entries.isEmpty { stateView.loading() }
        load { [weak self] in
            guard let self else { return }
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
            self.entries = all
            self.truncated = more
            self.showEntries()
            self.spinner.stopAnimation(nil)
            if p != "/" && q.isEmpty {
                self.quota = (try? await self.api.get("/quota", ["path": p])) ?? .null
                self.updateFooter()
            } else { self.quota = .null }
        }
        // 失败时也停下转圈
        Task { [weak self] in
            while let s = self, !s.ready { try? await Task.sleep(nanoseconds: 100_000_000) }
            self?.spinner.stopAnimation(nil)
        }
    }

    /// 后台刷新（事件触发）：不显示加载状态。
    private func refreshQuietly() {
        let p = path
        Task {
            guard let r = try? await api.get("/fs/list", ["path": p, "limit": "1000"], timeout: 60), p == path, query.isEmpty else { return }
            if r["next_cursor"].str.isEmpty { entries = r.items; showEntries() }
        }
    }

    private func showEntries() {
        table.table.tableColumn(withIdentifier: .init("location"))?.isHidden = query.isEmpty
        table.setRows(entries)
        grid.reloadData()
        if entries.isEmpty {
            if !query.isEmpty { stateView.empty("magnifyingglass", tr("files.no_results")) }
            else if path == "/" {
                stateView.empty("externaldrive.badge.plus", tr("files.no_storages"), detail: tr("files.no_storages_detail"),
                                action: (tr("storages.add"), { App.delegate?.show(page: "storages") }))
            } else { stateView.empty("folder", tr("files.empty_folder"), detail: tr("files.drop_hint")) }
        } else { stateView.hide() }
        pathBar.pathItems = pathItems()
        updateFooter()
        App.main?.refreshToolbar()
    }

    private func pathItems() -> [NSPathControlItem] {
        var items: [NSPathControlItem] = []
        let root = NSPathControlItem()
        root.title = tr("side.all_files")
        root.image = sym("square.grid.2x2", size: 11)
        items.append(root)
        var p = ""
        for (i, c) in Paths.components(path).enumerated() {
            p += "/" + c
            let it = NSPathControlItem()
            it.title = c
            it.image = i == 0 ? (sym(Icons.driver(AppState.shared.rootEntries.first { $0["name"].str == c }?["driver"].str ?? ""), size: 11)) : Icons.file(["is_dir": true], size: 14)
            items.append(it)
        }
        return items
    }

    @objc private func pathClicked() {
        guard let clicked = pathBar.clickedPathItem, let i = pathBar.pathItems.firstIndex(of: clicked) else { return }
        let comps = Paths.components(path).prefix(i)
        navigate(comps.isEmpty ? "/" : "/" + comps.joined(separator: "/"))
    }

    private func updateFooter() {
        let n = entries.count, s = selection.count
        var t = s > 0 ? tr("files.count_selected", ["n": n, "s": s]) : tr("files.count", ["n": n])
        if truncated { t += " · " + tr("files.truncated") }
        footer.stringValue = t
        if !quota.isNull && quota["total"].int64 > 0 {
            footerRight.stringValue = tr("files.quota", ["used": Fmt.bytes(quota["used"].int64), "total": Fmt.bytes(quota["total"].int64)])
        } else { footerRight.stringValue = "" }
    }

    override func search(_ q: String) {
        query = q.trimmingCharacters(in: .whitespaces)
        reload()
        App.main?.refreshToolbar()
    }

    /// 文字提示（复制路径、转为传输任务等），几秒后恢复。
    func flash(_ text: String) {
        footer.stringValue = text
        flashTimer?.invalidate()
        flashTimer = Timer.scheduledTimer(withTimeInterval: 3, repeats: false) { [weak self] _ in MainActor.assumeIsolated { self?.updateFooter() } }
    }

    // MARK: 选择与打开

    var selection: [JSON] {
        if Prefs.fileView == "icons" { return grid.selectionIndexPaths.map(\.item).sorted().compactMap { $0 < table.rows.count ? table.rows[$0] : nil } }
        return table.selected
    }

    private var isRoot: Bool { path == "/" && query.isEmpty }

    func open(_ e: JSON) {
        if e["is_dir"].bool {
            if e["status"].str == "auth_expired" {
                // 需要重新登录的存储：直接打开它的登录；远程服务器到设置的远程服务器页重新登录
                if e["kind"].str == "storage" { StoragesPage.open(name: e["name"].str, relogin: true, in: window) }
                else { App.delegate?.showSettings(e["kind"].str == "remote" ? "remotes" : "storages") }
                return
            }
            navigate(e["path"].str)
        } else {
            quickLook([e])
        }
    }

    // MARK: 文件操作

    func newFolder() {
        guard !isRoot else { App.delegate?.show(page: "storages"); return }
        Task {
            guard let name = await Dialog.prompt(tr("files.new_folder"), value: tr("files.untitled_folder"), ok: tr("common.create"), in: window),
                  !name.trimmingCharacters(in: .whitespaces).isEmpty else { return }
            run { _ = try await self.api.post("/fs/mkdir", ["path": JSON(Paths.join(self.path, name.trimmingCharacters(in: .whitespaces)))]) }
        }
    }

    func renameSelection() {
        guard let e = selection.first, selection.count == 1, e["kind"].isNull else { return }
        Task {
            guard let name = await Dialog.prompt(tr("files.rename"), value: e["name"].str, ok: tr("files.rename"), in: window),
                  !name.isEmpty, name != e["name"].str else { return }
            run { _ = try await self.api.post("/fs/rename", ["path": JSON(e["path"].str), "new_name": JSON(name)]) }
        }
    }

    func deleteSelection() { delete(selection) }

    private func delete(_ items: [JSON]) {
        let list = items.filter { $0["kind"].isNull }
        guard !list.isEmpty else { return }
        Task {
            let msg = list.count == 1 ? tr("files.delete_one", ["name": list[0]["name"].str]) : tr("files.delete_many", ["n": list.count])
            guard await Dialog.confirm(msg, tr("files.delete_detail"), ok: tr("files.delete"), in: window) else { return }
            run {
                for e in list { _ = try await self.api.post("/fs/delete", ["path": JSON(e["path"].str)]) }
            }
        }
    }

    func copyPath() {
        let ps = selection.map { $0["path"].str }
        Clipboard.copy(ps.isEmpty ? path : ps.joined(separator: "\n"))
        flash(tr("files.path_copied"))
    }

    /// 复制 / 移动到另一个目录（跨存储时内核自动转为传输任务）。
    func transfer(_ items: [JSON], move: Bool) {
        let list = items.filter { $0["kind"].isNull }
        guard !list.isEmpty else { return }
        let picker = RemotePicker(title: move ? tr("files.move_to") : tr("files.copy_to"), start: path, ok: move ? tr("files.move") : tr("files.copy"))
        picker.onPick = { [weak self] dir in self?.doTransfer(list, to: dir, move: move, conflict: "error") }
        picker.present(in: window)
    }

    private func doTransfer(_ list: [JSON], to dir: String, move: Bool, conflict: String) {
        Task {
            var tasks = 0
            for e in list {
                let body: JSON = ["src": JSON(e["path"].str), "dst": JSON(Paths.join(dir, e["name"].str)), "conflict": JSON(conflict)]
                do {
                    let r = try await api.post(move ? "/fs/move" : "/fs/copy", body, timeout: 120)
                    if !r["task"].isNull { tasks += 1 }
                } catch let err as APIError where err.code == "exists" || err.status == 409 {
                    let i = await Dialog.choose(tr("files.exists_title", ["name": e["name"].str]), tr("files.exists_detail"),
                                                buttons: [tr("files.keep_both"), tr("files.replace"), tr("common.cancel")], in: window)
                    if i == 0 || i == 1 {
                        let b2: JSON = ["src": JSON(e["path"].str), "dst": JSON(Paths.join(dir, e["name"].str)), "conflict": JSON(i == 0 ? "rename" : "overwrite")]
                        do { if !(try await api.post(move ? "/fs/move" : "/fs/copy", b2, timeout: 120))["task"].isNull { tasks += 1 } } catch { Dialog.error(error, in: window) }
                    }
                } catch {
                    Dialog.error(error, in: window)
                    break
                }
            }
            if tasks > 0 { flash(tr("files.became_task", ["n": tasks])) }
            reload()
        }
    }

    /// 下载到本机：本机模式用 download 传输任务（界面关掉也会继续）；管理服务器时任务会在服务器上运行，改为界面里流式下载。
    func downloadSelection() {
        let list = selection.filter { $0["kind"].isNull }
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
                    if AppState.shared.isManaging {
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
            Task { @MainActor in await self.startUpload(urls, into: self.path) }
        }
    }

    /// 上传前检查重名（只看当前目录已有的条目）：替换 / 保留两者 / 取消。
    private func startUpload(_ urls: [URL], into dir: String) async {
        var conflict = "error"
        if dir == path {
            let names = Set(entries.map { $0["name"].str })
            let dup = urls.filter { names.contains($0.lastPathComponent) }
            if !dup.isEmpty {
                let i = await Dialog.choose(tr("files.exists_title", ["name": dup[0].lastPathComponent]),
                                            dup.count > 1 ? tr("files.exists_many", ["n": dup.count]) : tr("files.exists_detail"),
                                            buttons: [tr("files.keep_both"), tr("files.replace"), tr("common.cancel")], in: window)
                if i == 0 { conflict = "rename" } else if i == 1 { conflict = "overwrite" } else { return }
            }
        }
        AppState.shared.uploads.upload(urls, to: dir, conflict: conflict, api: api) { [weak self] in self?.refreshQuietly() }
        flash(tr("files.upload_started", ["n": urls.count]))
    }

    // MARK: Quick Look

    func quickLook(_ items: [JSON]? = nil) {
        let list = (items ?? selection).filter { !$0["is_dir"].bool }
        guard !list.isEmpty, !Dialog.suppressed else { return }
        let big = list.reduce(Int64(0)) { $0 + $1["size"].int64 }
        Task {
            if big > 512 * 1024 * 1024, !(await Dialog.confirm(tr("files.preview_big"), Fmt.bytes(big), ok: tr("files.quicklook"), in: window)) { return }
            spinner.startAnimation(nil)
            footer.stringValue = tr("files.preparing_preview")
            var urls: [URL] = []
            for e in list.prefix(20) {
                do { urls.append(try await PreviewCache.fetch(e, api: api)) } catch { Dialog.error(error, in: window); break }
            }
            spinner.stopAnimation(nil)
            updateFooter()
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

    // MARK: 右键菜单

    private func contextMenu(_ sel: [JSON]) -> NSMenu {
        let m = NSMenu()
        let files = sel.filter { $0["kind"].isNull }
        if sel.isEmpty {
            if !isRoot {
                m.addItem(NSMenuItem(tr("files.new_folder"), symbol: "folder.badge.plus") { [weak self] in self?.newFolder() })
                m.addItem(NSMenuItem(tr("files.upload_files"), symbol: "square.and.arrow.up") { [weak self] in self?.chooseUpload(folders: false) })
                m.addItem(NSMenuItem(tr("files.upload_folder"), symbol: "folder") { [weak self] in self?.chooseUpload(folders: true) })
                m.addItem(.separator())
            }
            m.addItem(NSMenuItem(tr("common.refresh"), symbol: "arrow.clockwise") { [weak self] in self?.reload() })
            return m
        }
        if sel.count == 1 {
            let e = sel[0]
            m.addItem(NSMenuItem(e["is_dir"].bool ? tr("files.open") : tr("files.quicklook"), symbol: e["is_dir"].bool ? "folder" : "eye") { [weak self] in self?.open(e) })
            if !query.isEmpty {
                m.addItem(NSMenuItem(tr("files.show_in_folder"), symbol: "arrow.turn.up.left") { [weak self] in self?.navigate(Paths.parent(e["path"].str)) })
            }
            if !e["kind"].isNull {
                m.addItem(.separator())
                if e["kind"].str == "storage" {
                    m.addItem(NSMenuItem(tr("files.manage_storage"), symbol: "externaldrive") { App.delegate?.show(page: "storages") })
                } else {
                    m.addItem(NSMenuItem(tr("nav.remotes"), symbol: "server.rack") { App.delegate?.show(page: "remotes") })
                }
                m.addItem(NSMenuItem(tr("files.copy_path"), symbol: "link") { Clipboard.copy(e["path"].str) })
                return m
            }
        } else if files.allSatisfy({ !$0["is_dir"].bool }) {
            m.addItem(NSMenuItem(tr("files.quicklook"), symbol: "eye") { [weak self] in self?.quickLook(sel) })
        }
        guard !files.isEmpty else { return m }
        m.addItem(.separator())
        m.addItem(NSMenuItem(tr("files.download") + "…", symbol: "arrow.down.circle") { [weak self] in self?.downloadSelection() })
        m.addItem(NSMenuItem(tr("files.copy_to"), symbol: "doc.on.doc") { [weak self] in self?.transfer(files, move: false) })
        m.addItem(NSMenuItem(tr("files.move_to"), symbol: "arrow.right.doc.on.clipboard") { [weak self] in self?.transfer(files, move: true) })
        if files.count == 1 {
            m.addItem(NSMenuItem(tr("files.rename"), symbol: "pencil") { [weak self] in self?.renameSelection() })
        }
        m.addItem(.separator())
        m.addItem(NSMenuItem(tr("files.get_info"), symbol: "info.circle") { [weak self] in self?.showInfo() })
        m.addItem(NSMenuItem(tr("files.share"), symbol: "square.and.arrow.up") { [weak self] in self?.share(files) })
        m.addItem(NSMenuItem(tr("files.copy_path"), symbol: "link") { [weak self] in self?.copyPath() })
        m.addItem(.separator())
        let del = NSMenuItem(tr("files.delete"), symbol: "trash") { [weak self] in self?.delete(files) }
        m.addItem(del)
        return m
    }

    func menuNeedsUpdate(_ menu: NSMenu) {
        // 图标视图的右键菜单：右键点在未选中的项上时以那一项为对象
        menu.removeAllItems()
        var sel = selection
        if let ev = NSApp.currentEvent {
            let pt = grid.convert(ev.locationInWindow, from: nil)
            if let ip = grid.indexPathForItem(at: pt), ip.item < table.rows.count {
                if !grid.selectionIndexPaths.contains(ip) { grid.selectionIndexPaths = [ip]; sel = [table.rows[ip.item]] }
            } else { sel = [] }
        }
        for it in contextMenu(sel).items { it.menu?.removeItem(it); menu.addItem(it) }
    }

    // MARK: 拖放

    /// 拖到 Finder：文件承诺（Finder 放下时才流式下载）。
    private func promise(_ e: JSON) -> NSPasteboardWriting? {
        guard e["kind"].isNull else { return nil }
        let type = e["is_dir"].bool ? UTType.folder.identifier : (UTType(filenameExtension: (e["name"].str as NSString).pathExtension) ?? .data).identifier
        let p = NSFilePromiseProvider(fileType: type, delegate: self)
        p.userInfo = ["entry": e.text(), "client": api.prefix]
        return p
    }

    func filePromiseProvider(_ provider: NSFilePromiseProvider, fileNameForType fileType: String) -> String {
        let e = JSON.parse((provider.userInfo as? [String: String])?["entry"] ?? "")
        return e["name"].str
    }

    func filePromiseProvider(_ provider: NSFilePromiseProvider, writePromiseTo url: URL, completionHandler: @escaping (Error?) -> Void) {
        let e = JSON.parse((provider.userInfo as? [String: String])?["entry"] ?? "")
        let client = api
        nonisolated(unsafe) let done = completionHandler
        Task { @MainActor in
            do {
                try await AppState.shared.uploads.download(e, to: url, api: client)
                done(nil)
            } catch { done(error) }
        }
    }

    private func validateDrop(_ info: NSDraggingInfo, _ target: JSON?) -> NSDragOperation {
        if info.draggingSource is NSTableView || info.draggingSource is NSCollectionView { return [] }
        guard info.draggingPasteboard.canReadObject(forClasses: [NSURL.self], options: [.urlReadingFileURLsOnly: true]) else { return [] }
        if let t = target { return t["is_dir"].bool && t["status"].str != "auth_expired" ? .copy : [] }
        return isRoot || !query.isEmpty ? [] : .copy
    }

    private func acceptDrop(_ info: NSDraggingInfo, _ target: JSON?) -> Bool {
        guard let urls = info.draggingPasteboard.readObjects(forClasses: [NSURL.self], options: [.urlReadingFileURLsOnly: true]) as? [URL], !urls.isEmpty else { return false }
        let dir = target.map { $0["path"].str } ?? path
        if dir == "/" { return false }
        Task { await startUpload(urls, into: dir) }
        return true
    }

    // MARK: 图标视图

    func collectionView(_ collectionView: NSCollectionView, numberOfItemsInSection section: Int) -> Int { table.rows.count }

    func collectionView(_ collectionView: NSCollectionView, itemForRepresentedObjectAt indexPath: IndexPath) -> NSCollectionViewItem {
        let it = collectionView.makeItem(withIdentifier: FileGridItem.id, for: indexPath) as! FileGridItem
        if indexPath.item < table.rows.count { it.configure(table.rows[indexPath.item]) }
        return it
    }

    func collectionView(_ collectionView: NSCollectionView, didSelectItemsAt indexPaths: Set<IndexPath>) { updateFooter() }
    func collectionView(_ collectionView: NSCollectionView, didDeselectItemsAt indexPaths: Set<IndexPath>) { updateFooter() }

    func collectionView(_ collectionView: NSCollectionView, pasteboardWriterForItemAt indexPath: IndexPath) -> NSPasteboardWriting? {
        indexPath.item < table.rows.count ? promise(table.rows[indexPath.item]) : nil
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

    override func keyDown(with event: NSEvent) {
        if Prefs.fileView == "icons" {
            switch event.keyCode {
            case 49: quickLook(); return
            case 36, 76: if selection.count == 1 { open(selection[0]) }; return
            case 51 where event.modifierFlags.contains(.command): deleteSelection(); return
            default: break
            }
        }
        super.keyDown(with: event)
    }
}

/// 图标视图里的一项：大图标 + 两行名字。
final class FileGridItem: NSCollectionViewItem {
    static let id = NSUserInterfaceItemIdentifier("FileGridItem")
    private let box = NSBox()
    private let icon = NSImageView()
    private let name = NSTextField(wrappingLabelWithString: "")

    override func loadView() {
        let v = NSView()
        box.boxType = .custom
        box.borderWidth = 0
        box.cornerRadius = 6
        box.fillColor = .clear
        box.titlePosition = .noTitle
        UI.pin(box, in: v)
        icon.imageScaling = .scaleProportionallyUpOrDown
        name.alignment = .center
        name.font = .systemFont(ofSize: 11.5)
        name.maximumNumberOfLines = 2
        name.lineBreakMode = .byTruncatingMiddle
        name.cell?.truncatesLastVisibleLine = true
        for x in [icon, name] as [NSView] { x.translatesAutoresizingMaskIntoConstraints = false; v.addSubview(x) }
        NSLayoutConstraint.activate([
            icon.topAnchor.constraint(equalTo: v.topAnchor, constant: 6),
            icon.centerXAnchor.constraint(equalTo: v.centerXAnchor),
            icon.widthAnchor.constraint(equalToConstant: 52),
            icon.heightAnchor.constraint(equalToConstant: 52),
            name.topAnchor.constraint(equalTo: icon.bottomAnchor, constant: 4),
            name.leadingAnchor.constraint(equalTo: v.leadingAnchor, constant: 4),
            name.trailingAnchor.constraint(equalTo: v.trailingAnchor, constant: -4),
        ])
        view = v
        imageView = icon
        textField = name
    }

    func configure(_ e: JSON) {
        icon.image = Icons.file(e, size: 52)
        icon.contentTintColor = e["kind"].isNull ? nil : .controlAccentColor
        name.stringValue = e["name"].str
        name.textColor = e["status"].str == "auth_expired" ? .systemOrange : .labelColor
        view.setAccessibilityLabel(e["name"].str)
    }

    override var isSelected: Bool {
        didSet { box.fillColor = isSelected ? NSColor.selectedContentBackgroundColor.withAlphaComponent(0.25) : .clear }
    }
}

/// Quick Look 预览用的本机缓存：~/Library/Caches/cn.lemonit.lemunidrive/preview/（按路径 + 版本区分，启动时清理旧文件）。
enum PreviewCache {
    static var dir: URL {
        let base = FileManager.default.urls(for: .cachesDirectory, in: .userDomainMask).first ?? URL(fileURLWithPath: NSTemporaryDirectory())
        return base.appendingPathComponent(App.bundleID).appendingPathComponent("preview")
    }

    static func fetch(_ e: JSON, api: LemuniClient) async throws -> URL {
        let key = String(format: "%08x", (e["path"].str + e["mod_time"].str + e["size"].str).hashValue & 0xffffffff)
        let folder = dir.appendingPathComponent(key)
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
