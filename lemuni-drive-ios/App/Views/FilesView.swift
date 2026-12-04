import LemuniDriveKit
import PhotosUI
import SwiftUI
import UniformTypeIdentifiers

/// 文件浏览（对照 Web views/files/*）：根目录显示存储与远程服务器及其状态，下面按目录逐级进入。
struct FilesBrowser: View {
    /// 起始位置：「/」为全部文件；iPad 侧栏选某个存储时为该存储的路径。
    var start: String = "/"
    @State private var path: [String] = []

    var body: some View {
        NavigationStack(path: $path) {
            FolderView(dir: start, stack: $path)
                .navigationDestination(for: String.self) { p in
                    FolderView(dir: p, stack: $path)
                }
        }
    }
}

/// 预览 / 分享 / 导出要用的本地文件。
struct LocalFile: Identifiable {
    let id = UUID()
    let url: URL
    let entry: JSON
}

enum FileSort: String, CaseIterable, Identifiable {
    case name, modified, size
    var id: String { rawValue }
    var title: String {
        switch self {
        case .name: return L("名称", "Name")
        case .modified: return L("修改时间", "Date Modified")
        case .size: return L("大小", "Size")
        }
    }
}

struct FolderView: View {
    let dir: String
    @Binding var stack: [String]

    @EnvironmentObject var model: AppModel
    @EnvironmentObject var transfers: LocalTransfers
    @Environment(\.editMode) private var editMode

    @State private var entries: [JSON] = []
    @State private var cursor: String?
    @State private var state = LoadState()
    @State private var query = ""
    @State private var searchResults: [JSON]?
    @State private var searching = false
    @AppStorage("files.sort") private var sort: FileSort = .name
    @AppStorage("files.ascending") private var ascending = true
    @AppStorage("files.foldersFirst") private var foldersFirst = true
    @State private var selection: Set<String> = []
    @State private var quota: JSON = .null

    // 弹出的面板
    @State private var newFolder = false
    @State private var renaming: JSON?
    @State private var newName = ""
    @State private var picking: PickAction?
    @State private var infoEntry: JSON?
    @State private var shareLinkPaths: [String]?
    @State private var deleting: [JSON]?
    @State private var preview: LocalFile?
    @State private var share: LocalFile?
    @State private var export: LocalFile?
    @State private var busyText: String?
    @State private var busyTask: Task<Void, Never>?
    @State private var photosShown = false
    @State private var photoItems: [PhotosPickerItem] = []
    @State private var importShown = false
    @State private var addStorage = false
    @State private var dropTargeted = false
    @State private var conflict: ConflictPrompt?

    struct PickAction: Identifiable {
        let id = UUID()
        let move: Bool
        let items: [JSON]
    }

    struct ConflictPrompt: Identifiable {
        let id = UUID()
        let move: Bool
        let item: JSON
        let dst: String
    }

    private var isRoot: Bool { dir == "/" }
    private var title: String { isRoot ? L("文件", "Files") : Paths.base(dir) }
    private var isEditing: Bool { editMode?.wrappedValue.isEditing == true }

    var shown: [JSON] {
        let base = searchResults ?? entries
        if isRoot && searchResults == nil { return base }
        return base.sorted { a, b in
            if foldersFirst && a["is_dir"].bool != b["is_dir"].bool { return a["is_dir"].bool }
            let r: Bool
            switch sort {
            case .name: r = a["name"].str.localizedStandardCompare(b["name"].str) == .orderedAscending
            case .modified: r = (a["mod_time"].date ?? .distantPast) < (b["mod_time"].date ?? .distantPast)
            case .size: r = a["size"].int64 < b["size"].int64
            }
            return ascending ? r : !r
        }
    }

    var body: some View {
        content
            .navigationTitle(title)
            .navigationBarTitleDisplayMode(isRoot ? .large : .inline)
            .searchable(text: $query, prompt: isRoot ? L("搜索全部存储", "Search all storage") : L("在此文件夹中搜索", "Search in this folder"))
            .onSubmit(of: .search) { runSearch() }
            .onChange(of: query) { q in if q.isEmpty { searchResults = nil } }
            .toolbar { toolbar }
            .refreshable { await load(reset: true) }
            .task { await load(reset: true) }
            .onReceive(NotificationCenter.default.publisher(for: .lemuniFSChanged)) { n in
                let p = n.userInfo?["path"] as? String ?? "/"
                if p == dir || (isRoot && Paths.components(p).count <= 1) { Task { await load(reset: true) } }
            }
            .onReceive(NotificationCenter.default.publisher(for: AppCommand.notification)) { handle(command: $0.object as? String) }
            .onDrop(of: [.item], isTargeted: $dropTargeted) { providers in
                guard !isRoot else { return false }
                importProviders(providers)
                return true
            }
            .overlay { if dropTargeted && !isRoot { dropOverlay } }
            .overlay { if let t = busyText { busyOverlay(t) } }
            .photosPicker(isPresented: $photosShown, selection: $photoItems, matching: nil, photoLibrary: .shared())
            .onChange(of: photoItems) { items in uploadPhotos(items) }
            .fileImporter(isPresented: $importShown, allowedContentTypes: [.item], allowsMultipleSelection: true) { r in importFiles(r) }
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
            .confirmationDialog(deleteTitle, isPresented: Binding(get: { deleting != nil }, set: { if !$0 { deleting = nil } }), titleVisibility: .visible) {
                Button(L("删除", "Delete"), role: .destructive) { delete() }
            } message: {
                Text(L("删除的项目会进入回收站，可以在回收站里还原。", "Deleted items go to the trash, where you can restore them."))
            }
            .confirmationDialog(L("目标位置已有同名项目", "An item with the same name already exists"),
                                isPresented: Binding(get: { conflict != nil }, set: { if !$0 { conflict = nil } }), titleVisibility: .visible,
                                presenting: conflict) { c in
                Button(L("保留两者", "Keep Both")) { transfer(c.item, to: c.dst, move: c.move, conflict: "rename") }
                Button(L("替换", "Replace"), role: .destructive) { transfer(c.item, to: c.dst, move: c.move, conflict: "overwrite") }
            }
            .sheet(item: $picking) { p in
                FolderPicker(title: p.move ? L("移动到", "Move To") : L("拷贝到", "Copy To"), start: dir) { target in
                    for e in p.items { transfer(e, to: Paths.join(target, e["name"].str), move: p.move, conflict: "error") }
                }
            }
            .sheet(item: Binding(get: { infoEntry.map { IdentifiedJSON(json: $0) } }, set: { infoEntry = $0?.json })) { e in
                NavigationStack { FileInfoView(entry: e.json) }
            }
            .sheet(item: Binding(get: { shareLinkPaths.map { IdentifiedPaths(paths: $0) } }, set: { shareLinkPaths = $0?.paths })) { p in
                NavigationStack { ShareLinkView(paths: p.paths) }
            }
            .sheet(item: $preview) { f in QuickLookView(url: f.url).ignoresSafeArea() }
            .sheet(item: $share) { f in ShareSheet(items: [f.url]) }
            .sheet(item: $export) { f in ExportPicker(urls: [f.url]) { ok in if ok { model.show(L("已存储", "Saved")) } } }
            .sheet(isPresented: $addStorage) { NavigationStack { DriverPicker { addStorage = false } } }
    }

    // MARK: 内容

    @ViewBuilder private var content: some View {
        if let e = state.error, entries.isEmpty {
            EmptyStateView(symbol: "exclamationmark.triangle", title: L("无法打开", "Couldn't open this folder"), detail: e,
                           action: (L("重试", "Retry"), { Task { await load(reset: true) } }))
        } else if !state.loading && shown.isEmpty {
            if searchResults != nil {
                EmptyStateView(symbol: "magnifyingglass", title: L("没有找到", "No results"))
            } else if isRoot {
                EmptyStateView(symbol: "externaldrive.badge.plus", title: L("还没有存储", "No storage yet"),
                               detail: L("添加网盘、对象存储、WebDAV / SFTP / SMB 等存储后，就能在这里浏览。", "Add a cloud drive, object storage, WebDAV, SFTP, SMB and more to browse it here."),
                               action: (L("添加存储", "Add Storage"), { addStorage = true }))
            } else {
                EmptyStateView(symbol: "folder", title: L("空文件夹", "Empty folder"),
                               detail: L("点右上角的「+」上传照片或文件。", "Tap + to upload photos or files."))
            }
        } else {
            List(selection: $selection) {
                if searching { HStack { ProgressView(); Text(L("正在搜索…", "Searching…")).foregroundStyle(.secondary) } }
                ForEach(shown, id: \.self["path"].str) { e in
                    row(e).tag(e["path"].str)
                }
                if cursor != nil && searchResults == nil {
                    HStack { Spacer(); ProgressView(); Spacer() }
                        .task { await load(reset: false) }
                }
                if !quota.isNull && !isRoot && searchResults == nil { quotaFooter }
            }
            .listStyle(.plain)
            .overlay { if state.loading && entries.isEmpty { ProgressView() } }
        }
    }

    private func row(_ e: JSON) -> some View {
        let isDir = e["is_dir"].bool
        return Button {
            if isEditing { return }
            open(e)
        } label: {
            FileRow(entry: e, atRoot: isRoot && searchResults == nil)
        }
        .buttonStyle(.plain)
        .contextMenu { menu(for: [e]) }
        .swipeActions(edge: .trailing) {
            if !isRoot || searchResults != nil {
                Button(role: .destructive) { deleting = [e] } label: { Label(L("删除", "Delete"), systemImage: "trash") }
                Button { beginRename(e) } label: { Label(L("重命名", "Rename"), systemImage: "pencil") }.tint(.indigo)
            }
        }
        .swipeActions(edge: .leading) {
            if !isDir {
                Button { downloadThen(e) { share = $0 } } label: { Label(L("分享", "Share"), systemImage: "square.and.arrow.up") }.tint(.blue)
            }
        }
        // iPad：拖动条目到文件夹上即移动（拖出的是统一路径文本，同一 App 内识别）
        .draggable(e["path"].str)
        .dropDestination(for: String.self) { paths, _ in
            guard isDir, !isRoot || searchResults != nil else { return false }
            let target = e["path"].str
            let moving = paths.filter { $0.hasPrefix("/") && $0 != target && Paths.parent($0) != target && !target.hasPrefix($0 + "/") }
            guard !moving.isEmpty else { return false }
            for p in moving {
                transfer(["path": JSON(p), "name": JSON(Paths.base(p))], to: Paths.join(target, Paths.base(p)), move: true, conflict: "error")
            }
            return true
        }
    }

    @ViewBuilder private func menu(for items: [JSON]) -> some View {
        let single: JSON? = items.count == 1 ? items[0] : nil
        let isStorageRoot = Paths.components(single?["path"].str ?? "").count == 1
        if let e = single, !e["is_dir"].bool {
            Button { downloadThen(e) { preview = $0 } } label: { Label(L("预览", "Quick Look"), systemImage: "eye") }
            Button { downloadThen(e) { share = $0 } } label: { Label(L("分享…", "Share…"), systemImage: "square.and.arrow.up") }
            Button { downloadThen(e) { export = $0 } } label: { Label(L("存储到「文件」", "Save to Files"), systemImage: "folder.badge.plus") }
            let kind = FileKind.of(name: e["name"].str, isDir: false, mime: e["mime"].str)
            if kind == .image || kind == .video {
                Button { saveToPhotos(e, video: kind == .video) } label: { Label(L("存储到照片", "Save to Photos"), systemImage: "photo.on.rectangle") }
            }
            Divider()
        }
        if !isStorageRoot {
            if let e = single {
                Button { beginRename(e) } label: { Label(L("重命名", "Rename"), systemImage: "pencil") }
            }
            Button { picking = PickAction(move: false, items: items) } label: { Label(L("拷贝到…", "Copy To…"), systemImage: "doc.on.doc") }
            Button { picking = PickAction(move: true, items: items) } label: { Label(L("移动到…", "Move To…"), systemImage: "folder") }
        }
        if let e = single {
            Button { infoEntry = e } label: { Label(L("简介", "Get Info"), systemImage: "info.circle") }
            Button { Clipboard.copy(e["path"].str) } label: { Label(L("拷贝路径", "Copy Path"), systemImage: "link") }
        }
        if !isStorageRoot {
            Button { shareLinkPaths = items.map { $0["path"].str } } label: { Label(L("分享链接…", "Share Link…"), systemImage: "link.badge.plus") }
            Divider()
            Button(role: .destructive) { deleting = items } label: { Label(L("删除", "Delete"), systemImage: "trash") }
        }
    }

    @ToolbarContentBuilder private var toolbar: some ToolbarContent {
        ToolbarItemGroup(placement: .primaryAction) {
            if !isRoot {
                Menu {
                    Button { newName = ""; newFolder = true } label: { Label(L("新建文件夹", "New Folder"), systemImage: "folder.badge.plus") }
                    Button { photosShown = true } label: { Label(L("上传照片或视频", "Upload Photos or Videos"), systemImage: "photo.on.rectangle") }
                    Button { importShown = true } label: { Label(L("上传文件", "Upload Files"), systemImage: "doc.badge.plus") }
                } label: {
                    Label(L("添加", "Add"), systemImage: "plus")
                }
            } else {
                Button { addStorage = true } label: { Label(L("添加存储", "Add Storage"), systemImage: "plus") }
            }
            Menu {
                Picker(L("排序", "Sort By"), selection: $sort) {
                    ForEach(FileSort.allCases) { Text($0.title).tag($0) }
                }
                Toggle(L("升序", "Ascending"), isOn: $ascending)
                Toggle(L("文件夹在前", "Folders First"), isOn: $foldersFirst)
            } label: {
                Label(L("排序", "Sort"), systemImage: "arrow.up.arrow.down")
            }
            if !isRoot { EditButton() }
        }
        ToolbarItemGroup(placement: .bottomBar) {
            if isEditing && !selection.isEmpty {
                let items = shown.filter { selection.contains($0["path"].str) }
                Button { picking = PickAction(move: true, items: items) } label: { Label(L("移动", "Move"), systemImage: "folder") }
                Spacer()
                Button { picking = PickAction(move: false, items: items) } label: { Label(L("拷贝", "Copy"), systemImage: "doc.on.doc") }
                Spacer()
                Button { shareLinkPaths = items.map { $0["path"].str } } label: { Label(L("分享链接", "Share Link"), systemImage: "link.badge.plus") }
                Spacer()
                Button(role: .destructive) { deleting = items } label: { Label(L("删除", "Delete"), systemImage: "trash") }
            }
        }
    }

    private var quotaFooter: some View {
        let used = quota["used"].int64, total = quota["total"].int64
        return HStack {
            Spacer()
            Text(total > 0 ? L("已用 \(Fmt.bytes(used))，共 \(Fmt.bytes(total))", "\(Fmt.bytes(used)) of \(Fmt.bytes(total)) used")
                           : L("已用 \(Fmt.bytes(used))", "\(Fmt.bytes(used)) used"))
                .font(.footnote).foregroundStyle(.secondary)
            Spacer()
        }
        .listRowSeparator(.hidden)
    }

    private var dropOverlay: some View {
        RoundedRectangle(cornerRadius: 12)
            .strokeBorder(Color.accentColor, style: StrokeStyle(lineWidth: 2, dash: [6]))
            .background(Color.accentColor.opacity(0.06))
            .overlay(Label(L("松开即上传到此文件夹", "Drop to upload here"), systemImage: "arrow.down.doc").font(.headline))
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

    private var deleteTitle: String {
        guard let d = deleting else { return "" }
        return d.count == 1 ? L("删除「\(d[0]["name"].str)」？", "Delete “\(d[0]["name"].str)”?") : L("删除 \(d.count) 个项目？", "Delete \(d.count) items?")
    }

    // MARK: 数据

    private func load(reset: Bool) async {
        if reset {
            cursor = nil
        } else if cursor == nil {
            return
        }
        state.loading = true
        defer { state.loading = false }
        do {
            let r = try await model.client.get("/fs/list", ["path": dir, "limit": "500", "cursor": reset ? nil : cursor], timeout: 60)
            if reset { entries = r.items } else { entries += r.items }
            let next = r["next_cursor"].str
            cursor = next.isEmpty ? nil : next
            state.error = nil
            if isRoot { model.roots = entries }
            if reset && !isRoot { quota = (try? await model.client.get("/quota", ["path": dir])) ?? .null }
        } catch {
            if (error as? ChannelError) == .cancelled || error is CancellationError { return }
            state.error = errorText(error)
            if !entries.isEmpty { model.fail(error) }
        }
    }

    private func runSearch() {
        let q = query.trimmingCharacters(in: .whitespaces)
        guard !q.isEmpty else { searchResults = nil; return }
        searching = true
        Task {
            defer { searching = false }
            do {
                let pattern = q.contains("*") || q.contains("?") ? q : "*\(q)*"
                let r = try await model.client.get("/fs/find", ["path": dir, "name": pattern, "limit": "500"], timeout: 120)
                searchResults = r.items
            } catch { model.fail(error) }
        }
    }

    private func handle(command: String?) {
        guard let c = command.flatMap(AppCommand.init(rawValue:)), stack.last ?? "/" == dir else { return }
        switch c {
        case .newFolder where !isRoot: newName = ""; newFolder = true
        case .upload where !isRoot: importShown = true
        case .refresh: Task { await load(reset: true) }
        case .goUp: if !stack.isEmpty { stack.removeLast() }
        default: break
        }
    }

    // MARK: 操作

    private func open(_ e: JSON) {
        if e["is_dir"].bool || e["kind"].str == "storage" || e["kind"].str == "remote" {
            stack.append(e["path"].str)
        } else {
            downloadThen(e) { preview = $0 }
        }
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
        model.run {
            _ = try await model.client.post("/fs/mkdir", ["path": JSON(Paths.join(dir, n))])
            await load(reset: true)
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
            await load(reset: true)
        }
    }

    private func delete() {
        guard let items = deleting else { return }
        deleting = nil
        selection = []
        model.run {
            for e in items { _ = try await model.client.post("/fs/delete", ["path": JSON(e["path"].str)], timeout: 120) }
            model.show(items.count == 1 ? L("已移到回收站", "Moved to Trash") : L("\(items.count) 个项目已移到回收站", "\(items.count) items moved to Trash"))
            await load(reset: true)
        }
    }

    /// 复制 / 移动（跨存储或大文件时内核转成传输任务，spec §8.1）。
    private func transfer(_ e: JSON, to dst: String, move: Bool, conflict: String) {
        Task {
            do {
                let r = try await model.client.post(move ? "/fs/move" : "/fs/copy",
                                                    ["src": JSON(e["path"].str), "dst": JSON(dst), "conflict": JSON(conflict)], timeout: 120)
                if r["task"].isNull {
                    model.show(move ? L("已移动", "Moved") : L("已拷贝", "Copied"))
                } else {
                    model.show(L("已加入传输", "Added to Transfers"))
                    await model.refreshTasks()
                }
                await load(reset: true)
                model.notifyChanged(Paths.parent(dst))
            } catch let err as APIError where err.status == 409 && conflict == "error" {
                self.conflict = ConflictPrompt(move: move, item: e, dst: dst)
            } catch {
                model.fail(error)
            }
        }
    }

    // MARK: 上传

    private func uploadPhotos(_ items: [PhotosPickerItem]) {
        guard !items.isEmpty else { return }
        photoItems = []
        let target = dir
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
                    transfers.upload(file: copy, name: u.lastPathComponent, to: dir)
                } catch { model.fail(error) }
            }
            if !urls.isEmpty { model.show(L("已开始上传", "Upload started")) }
        }
    }

    private func importProviders(_ providers: [NSItemProvider]) {
        let target = dir
        let textTypes: Set<String> = [UTType.plainText.identifier, UTType.utf8PlainText.identifier, UTType.text.identifier]
        for p in providers {
            // 只带文本的拖放（例如本 App 里拖出的路径）不当作文件上传
            if p.registeredTypeIdentifiers.allSatisfy({ textTypes.contains($0) }) { continue }
            let type = p.registeredTypeIdentifiers.first { UTType($0)?.conforms(to: .data) == true || UTType($0)?.conforms(to: .item) == true } ?? UTType.data.identifier
            _ = p.loadFileRepresentation(forTypeIdentifier: type) { url, error in
                guard let url else {
                    if let error { Task { @MainActor in model.fail(error) } }
                    return
                }
                // 回调返回后系统会删除这个临时文件：先复制
                guard let copy = try? PickedFile.copyIn(url, suggested: p.suggestedName) else { return }
                Task { @MainActor in transfers.upload(file: copy, name: copy.lastPathComponent, to: target) }
            }
        }
    }
}

struct IdentifiedJSON: Identifiable {
    let json: JSON
    var id: String { json["path"].str }
}

struct IdentifiedPaths: Identifiable {
    let paths: [String]
    var id: String { paths.joined(separator: "\n") }
}

/// 从照片 / 文件导入的文件：复制进 App 临时目录（上传完成后删除）。
struct PickedFile: Transferable {
    let url: URL

    static var transferRepresentation: some TransferRepresentation {
        FileRepresentation(contentType: .item) { f in SentTransferredFile(f.url) } importing: { received in
            PickedFile(url: try copyIn(received.file))
        }
    }

    static func copyIn(_ src: URL, suggested: String? = nil) throws -> URL {
        let scoped = src.startAccessingSecurityScopedResource()
        defer { if scoped { src.stopAccessingSecurityScopedResource() } }
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent("Uploads/\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        var name = src.lastPathComponent
        if let s = suggested, !s.isEmpty, !src.pathExtension.isEmpty, (s as NSString).pathExtension.isEmpty {
            name = s + "." + src.pathExtension
        }
        let dst = dir.appendingPathComponent(name)
        try FileManager.default.copyItem(at: src, to: dst)
        return dst
    }
}

/// 一行条目。
struct FileRow: View {
    let entry: JSON
    let atRoot: Bool

    var body: some View {
        HStack(spacing: 12) {
            icon
                .frame(width: 30, height: 30)
            VStack(alignment: .leading, spacing: 2) {
                Text(entry["name"].str).lineLimit(1).truncationMode(.middle)
                HStack(spacing: 6) {
                    Text(subtitle).font(.caption).foregroundStyle(.secondary).lineLimit(1)
                    if atRoot { StorageStatusBadge(status: entry["status"].str) }
                }
            }
            Spacer(minLength: 0)
            if entry["is_dir"].bool || atRoot {
                Image(systemName: "chevron.right").font(.caption.weight(.semibold)).foregroundStyle(.tertiary)
            }
        }
        .contentShape(Rectangle())
        .padding(.vertical, 2)
    }

    @ViewBuilder private var icon: some View {
        if atRoot {
            let remote = entry["kind"].str == "remote"
            Image(systemName: remote ? "server.rack" : DriverSymbol.of(entry["driver"].str))
                .font(.title3)
                .foregroundStyle(Color.accentColor)
        } else {
            let k = FileKind.of(name: entry["name"].str, isDir: entry["is_dir"].bool, mime: entry["mime"].str)
            Image(systemName: k.symbol)
                .font(.title3)
                .foregroundStyle(k == .folder ? Color.accentColor : Color.secondary)
        }
    }

    private var subtitle: String {
        if atRoot {
            let remote = entry["kind"].str == "remote"
            return remote ? L("远程服务器", "Server") : entry["driver"].str
        }
        var parts: [String] = []
        if !entry["is_dir"].bool { parts.append(Fmt.bytes(entry["size"].int64)) }
        if let d = entry["mod_time"].date { parts.append(Fmt.date(d)) }
        return parts.joined(separator: " · ")
    }
}

/// 选择目标文件夹（复制 / 移动）。
struct FolderPicker: View {
    let title: String
    let start: String
    let onPick: (String) -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var path: [String] = []

    var body: some View {
        NavigationStack(path: $path) {
            FolderPickerLevel(dir: "/", path: $path)
                .navigationDestination(for: String.self) { FolderPickerLevel(dir: $0, path: $path) }
                .toolbar {
                    ToolbarItem(placement: .cancellationAction) { Button(L("取消", "Cancel")) { dismiss() } }
                }
                .safeAreaInset(edge: .bottom) { pickBar }
        }
        .onAppear {
            // 从当前所在目录开始
            var acc = ""
            path = Paths.components(start).map { acc += "/" + $0; return acc }
        }
    }

    private var pickBar: some View {
        let current = path.last ?? "/"
        return VStack(spacing: 6) {
            Text(current).font(.caption).foregroundStyle(.secondary).lineLimit(1).truncationMode(.head)
            Button {
                onPick(current)
                dismiss()
            } label: {
                Text(title).frame(maxWidth: .infinity)
            }
            .buttonStyle(.borderedProminent)
            .disabled(current == "/")
        }
        .padding()
        .background(.bar)
    }
}

struct FolderPickerLevel: View {
    let dir: String
    @Binding var path: [String]
    @EnvironmentObject var model: AppModel
    @State private var dirs: [JSON] = []
    @State private var error: String?

    var body: some View {
        List(dirs, id: \.self["path"].str) { e in
            NavigationLink(value: e["path"].str) {
                Label(e["name"].str, systemImage: dir == "/" ? DriverSymbol.of(e["driver"].str) : "folder")
            }
        }
        .overlay {
            if let error { EmptyStateView(symbol: "exclamationmark.triangle", title: error) }
        }
        .navigationTitle(dir == "/" ? L("位置", "Locations") : Paths.base(dir))
        .navigationBarTitleDisplayMode(.inline)
        .task {
            do {
                let r = try await model.client.get("/fs/list", ["path": dir, "limit": "1000"], timeout: 60)
                dirs = r.items.filter { $0["is_dir"].bool || dir == "/" }
            } catch { self.error = errorText(error) }
        }
    }
}
