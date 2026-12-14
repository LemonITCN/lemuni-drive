import LemuniDriveKit
import LemuniDriveUI
import PhotosUI
import SwiftUI
import UniformTypeIdentifiers

/// 窗格要响应的菜单命令（iPad 外接键盘，经 focusedSceneValue 交给有焦点的窗格）。
struct PaneCommands {
    var setMode: (ViewMode) -> Void
    var bigger: () -> Void
    var smaller: () -> Void
    var back: () -> Void
    var forward: () -> Void
    var up: () -> Void
    var refresh: () -> Void
    var newFolder: () -> Void
    var upload: () -> Void
    var copyPath: () -> Void
    var toggleSplit: (() -> Void)?
}

private struct PaneCommandsKey: FocusedValueKey { typealias Value = PaneCommands }

extension FocusedValues {
    var paneCommands: PaneCommands? {
        get { self[PaneCommandsKey.self] }
        set { self[PaneCommandsKey.self] = newValue }
    }
}

/// 预览 / 分享 / 导出要用的本地文件。
struct LocalFile: Identifiable {
    let id = UUID()
    let url: URL
    let entry: JSON
}

/// 一个浏览窗格：LemuniDriveUI.PaneView（画）+ 这里的操作（上下文菜单、拖拽、复制粘贴、上传、各种面板）。
struct BrowserPane: View {
    @ObservedObject var pane: PaneModel
    var focused = true
    /// 分屏按钮：nil 不显示（手机）。
    var split: Bool?
    var compact = false
    var onFocus: () -> Void = {}
    var onToggleSplit: () -> Void = {}
    /// iPad：左窗格顶栏最前面的「侧栏」按钮。
    var onToggleSidebar: (() -> Void)?
    /// 分屏时「在另一侧打开」。
    var openInOther: ((String) -> Void)?

    @EnvironmentObject var model: AppModel
    @EnvironmentObject var transfers: LocalTransfers
    @ObservedObject private var thumbs = Thumbnails.shared
    @ObservedObject private var appearance = AppearanceStore.shared
    @Environment(\.openShare) private var openShare
    @Environment(\.openPlayer) private var openPlayer

    @State private var newFolder = false
    @State private var renaming: JSON?
    @State private var newName = ""
    @State private var picking: PickAction?
    @State private var infoEntry: JSON?
    @State private var shareLinkPaths: [String]?
    /// 访问链接对话框（对象存储：文件生成、目录导出）。
    @State private var publicLink: PublicLinkTarget?
    /// 删除确认框（取到 /fs/delete-info 后弹出）。
    @State private var deleting: DeleteRequest?
    @State private var preparingDelete = false
    @State private var preview: LocalFile?
    @State private var share: LocalFile?
    @State private var export: LocalFile?
    @State private var busyText: String?
    @State private var busyTask: Task<Void, Never>?
    @State private var photosShown = false
    @State private var photoItems: [PhotosPickerItem] = []
    @State private var importShown = false
    @State private var dropTargeted = false
    @State private var conflicts: [PasteOp] = []
    @State private var cutPaths: Set<String> = []

    /// 一次删除：要删的条目与确认框内容。
    struct DeleteRequest: Identifiable {
        let id = UUID()
        let items: [JSON]
        let plan: DeletePlan
    }

    struct PickAction: Identifiable {
        let id = UUID()
        let move: Bool
        let items: [JSON]
    }

    var body: some View {
        PaneView(display: pane.display(focused: focused, split: split, compact: compact, cutPaths: cutPaths),
                 actions: actions, query: $pane.query) {
            trailing
        }
        .background(KeyResponder(active: focused && !compact, onCopy: { copySelection(cut: false) }, onCut: { copySelection(cut: true) },
                                 onPaste: { paste() }, onSelectAll: { pane.selectAll() },
                                 canCopy: { !pane.selection.isEmpty }))
        .safeAreaInset(edge: .bottom) { if pane.selecting && !pane.selection.isEmpty { selectionBar } }
        .onAppear { pane.start(); cutPaths = FilePasteboard.cutPaths }
        .onReceive(NotificationCenter.default.publisher(for: .lemuniClipboardChanged)) { _ in cutPaths = FilePasteboard.cutPaths }
        .onReceive(NotificationCenter.default.publisher(for: AppCommand.notification)) { n in
            guard focused, let c = (n.object as? String).flatMap(AppCommand.init(rawValue:)) else { return }
            switch c {
            case .newFolder where canWrite: newName = ""; newFolder = true
            case .upload where canWrite: importShown = true
            case .delete where canWrite: requestDelete(pane.selectedEntries)
            default: break
            }
        }
        .onDrop(of: [.item], isTargeted: $dropTargeted) { providers in
            guard pane.hasLocation, !pane.isBucketList else { return false }
            FilePasteboard.paste(into: pane.dir, providers: providers) { conflicts.append($0) }
            return true
        }
        .overlay { if dropTargeted && pane.hasLocation { dropOverlay } }
        .overlay { if let t = busyText { busyOverlay(t) } }
        .photosPicker(isPresented: $photosShown, selection: $photoItems, matching: nil, photoLibrary: .shared())
        .onChange(of: photoItems) { items in uploadPhotos(items) }
        .fileImporter(isPresented: $importShown, allowedContentTypes: [.item, .folder], allowsMultipleSelection: true) { r in importFiles(r) }
        .alert(L("新建文件夹", "New Folder"), isPresented: $newFolder) {
            TextField(L("名称", "Name"), text: $newName)
            Button(L("取消", "Cancel"), role: .cancel) {}
            Button(L("新建", "Create")) { createFolder() }
        }
        .alert(L("重命名", "Rename"), isPresented: Binding(get: { renaming != nil }, set: { if !$0 { renaming = nil } })) {
            TextField(L("名称", "Name"), text: $newName)
            Button(L("取消", "Cancel"), role: .cancel) {}
            Button(L("重命名", "Rename")) { rename() }
        }
        .sheet(item: $deleting) { r in
            DeleteConfirmView(plan: r.plan, onDelete: { permanent in deleting = nil; delete(r.items, permanent: permanent) },
                              onCancel: { deleting = nil })
                .deleteSheetSizing()
        }
        .confirmationDialog(conflictTitle, isPresented: Binding(get: { !conflicts.isEmpty }, set: { if !$0 { conflicts = [] } }),
                            titleVisibility: .visible) {
            Button(L("替换", "Replace"), role: .destructive) { resolve("overwrite", all: false) }
            Button(L("保留两者", "Keep Both")) { resolve("rename", all: false) }
            Button(L("跳过", "Skip")) { resolve("skip", all: false) }
            if conflicts.count > 1 {
                Button(L("其余 \(conflicts.count) 项都替换", "Replace All \(conflicts.count)"), role: .destructive) { resolve("overwrite", all: true) }
                Button(L("其余 \(conflicts.count) 项都保留两者", "Keep Both for All \(conflicts.count)")) { resolve("rename", all: true) }
            }
        }
        .sheet(item: $picking) { p in
            FolderPicker(title: p.move ? L("移动到", "Move To") : L("拷贝到", "Copy To"), start: pane.dir) { target in
                let ops = p.items.map { PasteOp(src: $0["path"].str, dst: Paths.join(target, $0["name"].str), move: p.move, conflict: "error") }
                Task { await FilePasteboard.run(ops) { conflicts.append($0) } }
            }
        }
        .sheet(item: Binding(get: { infoEntry.map { IdentifiedJSON(json: $0) } }, set: { infoEntry = $0?.json })) { e in
            NavigationStack { FileInfoView(entry: e.json) }
        }
        .sheet(item: Binding(get: { shareLinkPaths.map { IdentifiedPaths(paths: $0) } }, set: { shareLinkPaths = $0?.paths })) { p in
            NavigationStack { ShareLinkView(paths: p.paths) }
        }
        .sheet(item: $publicLink) { t in PublicLinkSheet(target: t, compact: compact) }
        .sheet(item: $preview) { f in QuickLookView(url: f.url).ignoresSafeArea() }
        .sheet(item: $share) { f in ShareSheet(items: [f.url]) }
        .sheet(item: $export) { f in ExportPicker(urls: [f.url]) { ok in if ok { model.show(L("已存储", "Saved")) } } }
    }

    // MARK: 动作

    private var actions: PaneActions {
        var a = PaneActions()
        a.back = { pane.back() }
        a.forward = { pane.forward() }
        a.up = { pane.up() }
        a.crumb = { pane.go($0) }
        a.open = { open($0.json) }
        a.toggleSelect = { pane.toggle($0.path) }
        a.more = nil
        a.setMode = { pane.setMode($0) }
        a.setSort = { pane.setSort($0) }
        a.setCardSize = { pane.setCardSize($0, commit: $1) }
        a.setLayout = { pane.setLayout($0) }
        a.toggleSplit = onToggleSplit
        a.toggleSidebar = onToggleSidebar
        a.retry = { pane.load(background: false) }
        a.cancelLoad = { pane.cancelLoad() }
        a.search = { pane.search() }
        a.focus = onFocus
        a.thumbnail = { thumbs.image(for: $0.json) }
        let lastPath = pane.shown.last?["path"].str
        a.decorate = { e, v in
            AnyView(
                v.contextMenu { menu(for: menuTargets(e.json)) }
                    .onDrag { FilePasteboard.provider(for: e.json, cut: false) }
                    .onDrop(of: [.item], isTargeted: nil) { providers in
                        guard e.isDir else { return false }
                        FilePasteboard.paste(into: e.path, providers: providers) { conflicts.append($0) }
                        return true
                    }
                    .onAppear { if e.path == lastPath { pane.loadMore() } }
            )
        }
        return a
    }

    /// 长按的是已选中的条目之一时，菜单作用于全部选中项。
    private func menuTargets(_ e: JSON) -> [JSON] {
        if pane.selection.contains(e["path"].str) && pane.selection.count > 1 { return pane.selectedEntries }
        return [e]
    }

    var commands: PaneCommands {
        PaneCommands(setMode: { pane.setMode($0) }, bigger: { pane.bigger() }, smaller: { pane.smaller() },
                     back: { pane.back() }, forward: { pane.forward() }, up: { pane.up() },
                     refresh: { pane.load(background: true) },
                     newFolder: { if canWrite { newName = ""; newFolder = true } },
                     upload: { if canWrite { importShown = true } },
                     copyPath: { FilePasteboard.copyPaths(pane.selectedEntries.isEmpty ? [["path": JSON(pane.dir)]] : pane.selectedEntries) },
                     toggleSplit: split == nil ? nil : onToggleSplit)
    }

    private var canWrite: Bool { pane.hasLocation && !pane.isBucketList }

    // MARK: 顶栏右侧

    @ViewBuilder private var trailing: some View {
        if pane.selecting {
            IconButton("checklist", label: L("全选", "Select All")) { pane.selectAll() }
            Button(L("完成", "Done")) { pane.selecting = false; pane.selection = [] }
                .font(.system(size: 14, weight: .semibold))
                .buttonStyle(.plain)
                .foregroundStyle(Color.accentColor)
                .padding(.horizontal, 4)
        } else {
            Menu {
                if canWrite {
                    Button { newName = ""; newFolder = true } label: { Label(L("新建文件夹", "New Folder"), systemImage: "folder.badge.plus") }
                    Button { photosShown = true } label: { Label(L("上传照片或视频", "Upload Photos or Videos"), systemImage: "photo.on.rectangle") }
                    Button { importShown = true } label: { Label(L("上传文件", "Upload Files"), systemImage: "doc.badge.plus") }
                    Divider()
                    Button { paste() } label: { Label(L("粘贴", "Paste"), systemImage: "doc.on.clipboard") }
                }
                Button { openShare?() } label: { Label(L("打开分享链接…", "Open Share Link…"), systemImage: "link.badge.plus") }
                if compact {
                    Divider()
                    Menu {
                        ForEach([96.0, 120, 150, 190, 240], id: \.self) { s in
                            Button { pane.setCardSize(s, commit: true) } label: {
                                if Int(pane.prefs.cardSize) == Int(s) { Label(sizeName(s), systemImage: "checkmark") } else { Text(sizeName(s)) }
                            }
                        }
                    } label: { Label(L("卡片大小", "Card Size"), systemImage: "square.resize") }
                }
                sortMenu
                Button { pane.load(background: true) } label: { Label(L("刷新", "Refresh"), systemImage: "arrow.clockwise") }
            } label: {
                LMIcon("plus", size: 15).frame(width: 32, height: 32).contentShape(Rectangle())
            }
            .accessibilityLabel(L("添加与更多", "Add & More"))
            IconButton("checkmark.circle", label: L("选择", "Select")) { pane.selecting = true }
        }
    }

    private func sizeName(_ s: Double) -> String {
        switch s {
        case ..<100: return L("最小", "Smallest")
        case ..<130: return L("小", "Small")
        case ..<170: return L("中", "Medium")
        case ..<200: return L("大", "Large")
        default: return L("最大", "Largest")
        }
    }

    private var sortMenu: some View {
        Menu {
            ForEach([SortKey.name, .modified, .size, .kind], id: \.self) { k in
                Button { pane.setSort(k) } label: {
                    let title = ListColumn(rawValue: k.rawValue)?.title ?? k.rawValue
                    if pane.prefs.sort == k {
                        Label(title, systemImage: pane.prefs.ascending ? "chevron.up" : "chevron.down")
                    } else {
                        Text(title)
                    }
                }
            }
        } label: { Label(L("排序方式", "Sort By"), systemImage: "arrow.up.arrow.down") }
    }

    private var selectionBar: some View {
        let items = pane.selectedEntries
        let fixed = pane.isBucketList
        return HStack {
            barButton("doc.on.doc", L("复制", "Copy")) { copySelection(cut: false) }
            if !fixed {
                Spacer()
                barButton("scissors", L("剪切", "Cut")) { copySelection(cut: true) }
                Spacer()
                barButton("folder", L("移动到", "Move To")) { picking = PickAction(move: true, items: items) }
                Spacer()
                if linkCaps(items).share {
                    barButton("link.badge.plus", L("分享链接", "Share Link")) { shareLinkPaths = items.map { $0["path"].str } }
                    Spacer()
                }
                barButton("trash", L("删除", "Delete"), destructive: true) { requestDelete(items) }
            }
        }
        .padding(.horizontal, 24)
        .frame(height: 52)
        .background(.bar)
    }

    private func barButton(_ symbol: String, _ title: String, destructive: Bool = false, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            VStack(spacing: 2) {
                Image(systemName: symbol).font(.system(size: 16))
                Text(title).font(.system(size: 10))
            }
            .foregroundStyle(destructive ? Color.red : Color.accentColor)
        }
        .buttonStyle(.plain)
    }

    // MARK: 上下文菜单

    @ViewBuilder private func menu(for items: [JSON]) -> some View {
        let single: JSON? = items.count == 1 ? items[0] : nil
        let fixed = pane.isBucketList
        let caps = linkCaps(items)
        if let e = single {
            if e["is_dir"].bool {
                Button { open(e) } label: { Label(L("打开", "Open"), systemImage: "folder") }
                if let openInOther {
                    Button { openInOther(e["path"].str) } label: { Label(L("在另一侧打开", "Open in Other Pane"), systemImage: "rectangle.split.2x1") }
                }
            } else {
                if OnlinePlayback.supports(e), openPlayer != nil {
                    Button { play(e) } label: { Label(L("在线播放", "Play Online"), systemImage: "play.circle") }
                }
                Button { downloadThen(e) { preview = $0 } } label: { Label(L("预览", "Quick Look"), systemImage: "eye") }
                Button { downloadThen(e) { share = $0 } } label: { Label(L("分享…", "Share…"), systemImage: "square.and.arrow.up") }
                Button { downloadThen(e) { export = $0 } } label: { Label(L("存储到「文件」", "Save to Files"), systemImage: "folder.badge.plus") }
                let kind = FileKind.of(name: e["name"].str, isDir: false, mime: e["mime"].str)
                if kind == .image || kind == .video {
                    Button { saveToPhotos(e, video: kind == .video) } label: { Label(L("存储到照片", "Save to Photos"), systemImage: "photo.on.rectangle") }
                }
            }
            Divider()
        }
        Button { FilePasteboard.copy(items, cut: false) } label: { Label(L("复制", "Copy"), systemImage: "doc.on.doc") }
        if !fixed {
            Button { FilePasteboard.copy(items, cut: true) } label: { Label(L("剪切", "Cut"), systemImage: "scissors") }
        }
        Button { FilePasteboard.copyPaths(items) } label: { Label(L("复制路径", "Copy Path"), systemImage: "link") }
        if !fixed {
            Divider()
            if let e = single {
                Button { beginRename(e) } label: { Label(L("重命名", "Rename"), systemImage: "pencil") }
            }
            Button { picking = PickAction(move: false, items: items) } label: { Label(L("拷贝到…", "Copy To…"), systemImage: "doc.on.doc") }
            Button { picking = PickAction(move: true, items: items) } label: { Label(L("移动到…", "Move To…"), systemImage: "folder") }
            if caps.share {
                Button { shareLinkPaths = items.map { $0["path"].str } } label: { Label(L("分享链接…", "Share Link…"), systemImage: "link.badge.plus") }
            }
        }
        // 访问链接（驱动声明 public_link 时；多选时不出现）：文件「生成访问链接…」，目录「导出访问链接…」
        if caps.publicLink, let e = single, e["kind"].str != "remote" {
            if e["is_dir"].bool {
                Button { publicLink = PublicLinkTarget(path: e["path"].str, exporting: true) } label: {
                    Label(L("导出访问链接…", "Export Access Links…"), systemImage: "list.bullet.rectangle")
                }
            } else {
                Button { publicLink = PublicLinkTarget(path: e["path"].str, exporting: false) } label: {
                    Label(L("生成访问链接…", "Create Access Link…"), systemImage: "link.circle")
                }
            }
        }
        if let e = single {
            Button { infoEntry = e } label: { Label(L("简介", "Get Info"), systemImage: "info.circle") }
        }
        if !fixed {
            Divider()
            Button(role: .destructive) { requestDelete(items) } label: { Label(L("删除", "Delete"), systemImage: "trash") }
        }
    }

    /// 条目所在存储的链接能力（同一目录下的条目属于同一个存储，取第一项）。
    private func linkCaps(_ items: [JSON]) -> LinkCaps {
        guard let p = items.first?["path"].str else { return .none }
        return model.linkCaps(for: p)
    }

    // MARK: 覆盖层

    private var dropOverlay: some View {
        RoundedRectangle(cornerRadius: 12)
            .strokeBorder(Color.accentColor, style: StrokeStyle(lineWidth: 2, dash: [6]))
            .background(Color.accentColor.opacity(0.06))
            .overlay(Label(L("松开即复制或上传到此文件夹", "Drop to copy or upload here"), systemImage: "arrow.down.doc").font(.headline))
            .padding(8)
            .allowsHitTesting(false)
    }

    private func busyOverlay(_ text: String) -> some View {
        VStack(spacing: 12) {
            ProgressView()
            Text(text).font(.subheadline)
            Button(L("取消", "Cancel")) { busyTask?.cancel(); busyText = nil }
        }
        .padding(24)
        .background(.regularMaterial, in: RoundedRectangle(cornerRadius: 14))
    }

    private var conflictTitle: String {
        guard let c = conflicts.first else { return "" }
        let n = Paths.base(c.dst)
        return L("「\(n)」在目标位置已存在", "“\(n)” already exists in the destination")
    }

    // MARK: 操作

    private func open(_ e: JSON) {
        if e["is_dir"].bool || e["kind"].str == "storage" || e["kind"].str == "remote" {
            pane.go(e["path"].str)
        } else if OnlinePlayback.supports(e), openPlayer != nil {
            play(e)
        } else {
            downloadThen(e) { preview = $0 }
        }
    }

    /// 在线播放音视频（不先下载）；不能在线播放时播放页里的「下载」走原来的下载后预览。
    private func play(_ e: JSON) {
        openPlayer?(e) { downloadThen(e) { preview = $0 } }
    }

    private func copySelection(cut: Bool) {
        let items = pane.selectedEntries
        guard !items.isEmpty else { return }
        FilePasteboard.copy(items, cut: cut && !pane.isBucketList)
    }

    /// 粘贴：剪贴板里是分享链接文字时打开「打开分享链接」对话框（先调 /shares/parse，不联网），否则按文件粘贴。
    private func paste() {
        Task { @MainActor in
            if await SharePaste.tryOpen(openShare) { return }
            guard canWrite else { return }
            FilePasteboard.paste(into: pane.dir) { conflicts.append($0) }
        }
    }

    private func resolve(_ how: String, all: Bool) {
        guard !conflicts.isEmpty else { return }
        let take = all ? conflicts : [conflicts[0]]
        conflicts.removeFirst(take.count)
        guard how != "skip" else { return }
        let ops = take.map { PasteOp(src: $0.src, dst: $0.dst, move: $0.move, conflict: how) }
        Task { await FilePasteboard.run(ops) { conflicts.append($0) } }
    }

    /// 下载到临时目录后执行 then（预览 / 分享 / 导出）。
    private func downloadThen(_ e: JSON, then: @escaping (LocalFile) -> Void) {
        busyText = L("正在下载「\(e["name"].str)」…", "Downloading “\(e["name"].str)”…")
        busyTask = Task {
            defer { busyText = nil }
            do {
                let url = try await transfers.download(path: e["path"].str, name: e["name"].str, size: e["size"].int64)
                if !Task.isCancelled { then(LocalFile(url: url, entry: e)) }
            } catch { model.fail(error) }
        }
    }

    private func saveToPhotos(_ e: JSON, video: Bool) {
        downloadThen(e) { f in
            model.run {
                try await PhotoSaver.save(f.url, isVideo: video)
                model.show(L("已存储到照片", "Saved to Photos"))
            }
        }
    }

    private func createFolder() {
        let n = newName.trimmingCharacters(in: .whitespacesAndNewlines)
        guard Paths.validName(n) else { model.show(L("名称不可用", "That name can't be used"), error: true); return }
        let dir = pane.dir
        model.run {
            _ = try await model.client.post("/fs/mkdir", ["path": JSON(Paths.join(dir, n))])
            model.notifyChanged(dir)
        }
    }

    private func beginRename(_ e: JSON) {
        newName = e["name"].str
        renaming = e
    }

    private func rename() {
        guard let e = renaming else { return }
        let n = newName.trimmingCharacters(in: .whitespacesAndNewlines)
        renaming = nil
        guard Paths.validName(n), n != e["name"].str else { return }
        model.run {
            _ = try await model.client.post("/fs/rename", ["path": JSON(e["path"].str), "new_name": JSON(n)])
            model.notifyChanged(Paths.parent(e["path"].str))
        }
    }

    /// 点了「删除」：先取删除说明（失败时照样给两个按钮），再弹确认框。
    private func requestDelete(_ items: [JSON]) {
        guard !items.isEmpty, !preparingDelete, deleting == nil, !pane.isBucketList else { return }
        preparingDelete = true
        let client = model.client
        Task { @MainActor in
            defer { preparingDelete = false }
            let info = await DeleteInfo.fetch(client, paths: items.map { $0["path"].str })
            deleting = DeleteRequest(items: items, plan: DeletePlan(names: items.map { $0["name"].str }, info: info))
        }
    }

    /// 逐个调 /fs/delete；多项时显示进度（可取消），单个失败不影响其余条目。
    private func delete(_ items: [JSON], permanent: Bool) {
        pane.selection = []
        let client = model.client
        let total = items.count
        let verb = permanent ? L("正在彻底删除", "Deleting permanently") : L("正在移到回收站", "Moving to Trash")
        if total > 1 { busyText = "\(verb) 0/\(total)…" }
        busyTask = Task { @MainActor in
            let out = await DeleteRunner.run(paths: items.map { $0["path"].str }, permanent: permanent, delete: { path, perm in
                _ = try await client.post("/fs/delete", ["path": JSON(path), "permanent": JSON(perm)], timeout: 120)
            }, message: { errorText($0) }, progress: { n in if total > 1 && n < total { busyText = "\(verb) \(n)/\(total)…" } })
            busyText = nil
            let s = out.summary(permanent: permanent)
            model.show(s.text, error: s.error)
            for d in Set(items.map { Paths.parent($0["path"].str) }) { model.notifyChanged(d) }
        }
    }

    // MARK: 上传

    private func uploadPhotos(_ items: [PhotosPickerItem]) {
        guard !items.isEmpty else { return }
        photoItems = []
        let target = pane.dir
        Task {
            for it in items {
                do {
                    guard let f = try await it.loadTransferable(type: PickedFile.self) else { continue }
                    transfers.upload(file: f.url, name: f.url.lastPathComponent, to: target)
                } catch { model.fail(error) }
            }
            model.show(L("已开始上传", "Upload started"))
        }
    }

    private func importFiles(_ r: Result<[URL], Error>) {
        switch r {
        case .failure(let e): model.fail(e)
        case .success(let urls):
            for u in urls {
                do {
                    let copy = try PickedFile.copyIn(u)
                    transfers.uploadItem(at: copy, name: u.lastPathComponent, to: pane.dir)
                } catch { model.fail(error) }
            }
            if !urls.isEmpty { model.show(L("已开始上传", "Upload started")) }
        }
    }
}
