import AppKit
import os
import LemuniDriveKit
import UniformTypeIdentifiers

// 复制、粘贴与拖拽（design.md §7）：
//   存储 → 存储：粘贴 / 拖放时调 /fs/copy（剪切或按住 ⌥ 拖为 /fs/move），跨存储或大文件由内核转为传输任务；
//   存储 → 访达：剪贴板里每项是 NSPasteboardItem，public.file-url 由 dataProvider 延迟提供——访达真正粘贴时才下载到临时目录；
//              访达的粘贴不接受文件承诺，只能先下到临时目录再由访达复制过去（拖出才能直接写到目标位置）。
//              复制时限定本机（不进通用剪贴板）并标记 org.nspasteboard.ConcealedType：否则通用剪贴板、
//              输入法 / 剪贴板历史等程序一复制就来读 file-url，下载在复制时就开始了（2026-12 实测微信输入法会读）。
//              拖出到访达用 NSFilePromiseProvider（放下时才下载）；
//   访达 → 存储：读剪贴板 / 拖入的文件 URL，本机所有者建 upload 传输任务（文件夹递归），管理服务器时改为界面里流式上传；
//   同名时询问「替换 / 保留两者 / 跳过」，可勾选「对其余项同样处理」。

enum FileClipboard {
    /// 剪贴板与拖拽里的 LemuniDrive 条目（JSON：entry、client、cut）。
    nonisolated static let entryType = NSPasteboard.PasteboardType("cn.lemonit.lemunidrive.entry")
    /// nspasteboard.org 约定：剪贴板历史、输入法等后台读取剪贴板的程序看到它就不读内容。
    nonisolated static let concealedType = NSPasteboard.PasteboardType("org.nspasteboard.ConcealedType")
    /// 剪切后尚未粘贴的条目（界面里半透明显示）。
    static var cutPaths: Set<String> = []
    private static var cutChange = -1
    private static let provider = LazyFileProvider()
    /// 正在为访达准备文件（下载到临时目录）时的提示文字；空串表示结束。
    static let preparing = Signal<String>()

    static func payload(_ e: JSON, client: String, cut: Bool) -> String {
        (["entry": e, "client": JSON(client), "cut": JSON(cut)] as JSON).text()
    }

    /// ⌘C / ⌘X：写入系统剪贴板。
    static func write(_ entries: [JSON], cut: Bool, api: LemuniClient, to pb: NSPasteboard = .general) {
        let list = entries.filter { $0["kind"].isNull }
        guard !list.isEmpty else { return }
        pb.prepareForNewContents(with: .currentHostOnly)
        var items: [NSPasteboardItem] = []
        for e in list {
            let it = NSPasteboardItem()
            it.setString(payload(e, client: api.prefix, cut: cut), forType: entryType)
            it.setString(e["path"].str, forType: .string)
            it.setString("", forType: concealedType)
            // 剪切的条目不给访达：访达那边只能复制，源不会被删除，容易让人以为已经移走
            if !cut { it.setDataProvider(provider, forTypes: [.fileURL]) }
            items.append(it)
        }
        pb.writeObjects(items)
        cutPaths = cut ? Set(list.map { $0["path"].str }) : []
        cutChange = pb.changeCount
    }

    /// 剪贴板里有 LemuniDrive 条目或本机文件。只看类型，不读数据（读 file-url 会触发延迟下载）。
    static var canPaste: Bool {
        let types = NSPasteboard.general.types ?? []
        return types.contains(entryType) || types.contains(.fileURL)
    }

    /// 剪贴板 / 拖拽里的 LemuniDrive 条目。
    static func entries(_ pb: NSPasteboard) -> (entries: [JSON], client: String, cut: Bool)? {
        let raw = (pb.pasteboardItems ?? []).compactMap { $0.string(forType: entryType) }.map { JSON.parse($0) }
        guard let first = raw.first else { return nil }
        return (raw.map { $0["entry"] }, first["client"].str, first["cut"].bool)
    }

    /// 剪贴板 / 拖拽里的本机文件（没有 LemuniDrive 条目时才读，避免触发自己的延迟下载）。
    static func localFiles(_ pb: NSPasteboard) -> [URL] {
        if (pb.types ?? []).contains(entryType) { return [] }
        if let list = pb.readObjects(forClasses: [NSURL.self], options: [.urlReadingFileURLsOnly: true]) as? [URL], !list.isEmpty { return list }
        // 有的程序给的 file-url 标准读法读不出（如带 file:///.file/id= 引用），逐项按原始字符串解析
        var out: [URL] = []
        for it in pb.pasteboardItems ?? [] {
            guard let raw = it.string(forType: .fileURL), let u = URL(string: raw), u.isFileURL else { continue }
            out.append(u.standardizedFileURL)
        }
        if !out.isEmpty { return out }
        // 老式文件名列表
        if let names = pb.propertyList(forType: filenamesType) as? [String] {
            return names.map { URL(fileURLWithPath: $0) }
        }
        return []
    }

    nonisolated static let filenamesType = NSPasteboard.PasteboardType("NSFilenamesPboardType")

    /// 拖入能接受的外部类型：本机文件、老式文件名列表、文件承诺。
    static var dropTypes: [NSPasteboard.PasteboardType] {
        [.fileURL, entryType, filenamesType] + NSFilePromiseReceiver.readableDraggedTypes.map { NSPasteboard.PasteboardType($0) }
    }

    /// 拖入被拒时记下拖拽数据里有哪些类型（只记类型名，不记内容），排查别的程序拖出的格式用。
    static func logRejected(_ pb: NSPasteboard) {
        let types = (pb.pasteboardItems ?? []).map { ($0.types.map(\.rawValue)).joined(separator: ",") }
        dropLog.notice("drop rejected, item types: \(types.joined(separator: " | "), privacy: .public)")
    }
    static func logDrop(_ files: Int, _ pb: NSPasteboard) {
        let types = (pb.pasteboardItems ?? []).map { ($0.types.map(\.rawValue)).joined(separator: ",") }
        dropLog.notice("drop accepted, files: \(files), item types: \(types.joined(separator: " | "), privacy: .public)")
    }
    private static let dropLog = Logger(subsystem: "cn.lemonit.lemunidrive", category: "drop")

    /// ⌘V：粘贴到统一路径目录 dir。返回给提示条的文字（为空表示没有可粘贴的）。
    static func paste(into dir: String, api: LemuniClient, existing: [JSON]?, window: NSWindow?, from pb: NSPasteboard = .general) async -> String {
        if let (list, client, cut) = entries(pb) {
            guard client == api.prefix else { return tr("files.paste_other_source") }
            let r = await FileOps.transfer(list, to: dir, move: cut, api: api, existing: existing, window: window)
            if cut && pb.changeCount == cutChange {
                cutPaths = []
                pb.clearContents()
            }
            return r == 0 ? "" : tr(cut ? "files.move_started" : "files.copy_started", ["n": r])
        }
        let urls = localFiles(pb)
        guard !urls.isEmpty else { return "" }
        let n = await FileOps.upload(urls, to: dir, api: api, existing: existing, window: window)
        return n == 0 ? "" : tr("files.upload_started", ["n": n])
    }

    /// 拖出：文件承诺（拖到访达放下时才下载）+ LemuniDrive 条目（拖到另一个窗格时复制 / 移动）。
    static func dragItem(_ e: JSON, api: LemuniClient) -> NSPasteboardWriting? {
        guard e["kind"].isNull else { return nil }
        let type = e["is_dir"].bool ? UTType.folder.identifier : (UTType(filenameExtension: (e["name"].str as NSString).pathExtension) ?? .data).identifier
        let p = EntryPromise(fileType: type, delegate: PromiseDelegate.shared)
        p.userInfo = ["entry": e.text(), "client": api.prefix]
        p.payload = payload(e, client: api.prefix, cut: false)
        return p
    }

    /// 根据条目里记下的数据来源找回通道（本机或当前管理的服务器）。
    static func client(for prefix: String) -> LemuniClient? {
        let st = AppState.shared
        if st.api.prefix == prefix { return st.api }
        if st.local.prefix == prefix { return st.local }
        return nil
    }

    /// 临时目录：访达粘贴时下载到这里再交给访达复制（一天后清理）。
    static var tempRoot: URL {
        URL(fileURLWithPath: NSTemporaryDirectory()).appendingPathComponent(App.bundleID + ".clipboard")
    }

    static func purgeTemp() {
        let fm = FileManager.default
        guard let list = try? fm.contentsOfDirectory(at: tempRoot, includingPropertiesForKeys: [.contentModificationDateKey]) else { return }
        for u in list {
            let d = (try? u.resourceValues(forKeys: [.contentModificationDateKey]).contentModificationDate) ?? Date()
            if Date().timeIntervalSince(d) > 86400 { try? fm.removeItem(at: u) }
        }
    }

    /// 把条目下载到临时目录，返回本机地址。访达在同步等这份数据，所以在主线程里等待；
    /// 下载本身在后台进行（不依赖主线程的任务队列，嵌套的事件循环里也能完成），期间照常处理界面事件并显示进度。
    static func materialize(_ payload: JSON) -> URL? {
        let e = payload["entry"]
        guard let api = client(for: payload["client"].str), !e["name"].str.isEmpty else { return nil }
        let dst = tempRoot.appendingPathComponent(UUID().uuidString).appendingPathComponent(e["name"].str)
        try? FileManager.default.createDirectory(at: dst.deletingLastPathComponent(), withIntermediateDirectories: true)
        let st = FetchState()
        Task.detached {
            do { try await fetchTree(e, to: dst, api: api, st: st); st.finish(ok: true) } catch { st.finish(ok: false) }
        }
        let deadline = Date().addingTimeInterval(6 * 3600)
        var last = Date.distantPast
        while !st.isDone && Date() < deadline {
            if Date().timeIntervalSince(last) > 0.25 {
                last = Date()
                let (d, t) = st.progress
                preparing.emit(tr("files.preparing_paste") + (t > 0 ? "  " + Fmt.bytes(d) + " / " + Fmt.bytes(t) : ""))
            }
            _ = RunLoop.current.run(mode: .default, before: Date(timeIntervalSinceNow: 0.05))
        }
        preparing.emit("")
        return st.isOK ? dst : nil
    }

    /// 下载文件或整个目录到 dst（后台执行，进度记在 st 里）。
    nonisolated static func fetchTree(_ e: JSON, to dst: URL, api: LemuniClient, st: FetchState) async throws {
        if !e["is_dir"].bool {
            st.addTotal(max(0, e["size"].int64))
            let base = st.progress.0
            try await api.download(path: e["path"].str, to: dst) { n, _ in st.setDone(base + n) }
            return
        }
        try FileManager.default.createDirectory(at: dst, withIntermediateDirectories: true)
        var cursor: String?
        repeat {
            let page = try await api.get("/fs/list", ["path": e["path"].str, "cursor": cursor, "limit": "1000"], timeout: 60)
            for child in page.items {
                try await fetchTree(child, to: dst.appendingPathComponent(child["name"].str), api: api, st: st)
            }
            cursor = page["next_cursor"].string.flatMap { $0.isEmpty ? nil : $0 }
        } while cursor != nil
    }
}

/// 后台下载的进度与结果（线程安全）。
nonisolated final class FetchState: @unchecked Sendable {
    private let lock = NSLock()
    private var done = false, ok = false
    private var bytes: Int64 = 0, total: Int64 = 0

    func finish(ok: Bool) { lock.lock(); done = true; self.ok = ok; lock.unlock() }
    func addTotal(_ n: Int64) { lock.lock(); total += n; lock.unlock() }
    func setDone(_ n: Int64) { lock.lock(); bytes = n; lock.unlock() }
    var isDone: Bool { lock.lock(); defer { lock.unlock() }; return done }
    var isOK: Bool { lock.lock(); defer { lock.unlock() }; return ok }
    var progress: (Int64, Int64) { lock.lock(); defer { lock.unlock() }; return (bytes, total) }
}

/// 剪贴板里 public.file-url 的延迟提供者：访达（或其他应用）真正读取时才下载。
nonisolated final class LazyFileProvider: NSObject, NSPasteboardItemDataProvider {
    nonisolated func pasteboard(_ pasteboard: NSPasteboard?, item: NSPasteboardItem, provideDataForType type: NSPasteboard.PasteboardType) {
        guard type == .fileURL else { return }
        let p = JSON.parse(item.string(forType: FileClipboard.entryType) ?? "")
        let url = MainActor.assumeIsolated { FileClipboard.materialize(p) }
        if let url { item.setData(url.dataRepresentation, forType: .fileURL) }
    }
    nonisolated func pasteboardFinishedWithDataProvider(_ pasteboard: NSPasteboard) {}
}

/// 拖出的文件承诺，另带 LemuniDrive 条目（拖到本程序的窗格里时按统一路径复制 / 移动）。
nonisolated final class EntryPromise: NSFilePromiseProvider {
    nonisolated(unsafe) var payload = ""

    nonisolated override func writableTypes(for pasteboard: NSPasteboard) -> [NSPasteboard.PasteboardType] {
        super.writableTypes(for: pasteboard) + [FileClipboard.entryType]
    }

    nonisolated override func pasteboardPropertyList(forType type: NSPasteboard.PasteboardType) -> Any? {
        if type == FileClipboard.entryType { return payload }
        return super.pasteboardPropertyList(forType: type)
    }
}

/// 拖到访达：放下时才流式下载。
final class PromiseDelegate: NSObject, NSFilePromiseProviderDelegate {
    static let shared = PromiseDelegate()

    func filePromiseProvider(_ provider: NSFilePromiseProvider, fileNameForType fileType: String) -> String {
        JSON.parse((provider.userInfo as? [String: String])?["entry"] ?? "")["name"].str
    }

    func filePromiseProvider(_ provider: NSFilePromiseProvider, writePromiseTo url: URL, completionHandler: @escaping (Error?) -> Void) {
        let info = provider.userInfo as? [String: String] ?? [:]
        let e = JSON.parse(info["entry"] ?? "")
        let client = FileClipboard.client(for: info["client"] ?? "") ?? AppState.shared.api
        nonisolated(unsafe) let done = completionHandler
        Task { @MainActor in
            do {
                try await AppState.shared.uploads.download(e, to: url, api: client)
                done(nil)
            } catch { done(error) }
        }
    }
}

/// 同名冲突的询问（design.md §7）。
enum ConflictPrompt {
    /// 返回 (策略, 对其余项同样处理)；策略为 overwrite / rename / skip，取消时为 nil。
    static func ask(_ name: String, remaining: Int, window: NSWindow?) async -> (String, Bool)? {
        if Dialog.suppressed { return nil }
        let a = NSAlert()
        a.messageText = tr("files.exists_title", ["name": name])
        a.informativeText = tr("files.exists_detail")
        a.addButton(withTitle: tr("files.replace"))
        a.addButton(withTitle: tr("files.keep_both"))
        let skip = a.addButton(withTitle: tr("conflict.skip"))
        skip.keyEquivalent = "\u{1b}"
        if remaining > 0 {
            a.showsSuppressionButton = true
            a.suppressionButton?.title = tr("files.apply_all", ["n": remaining])
        }
        let r = await Dialog.runAlert(a, window)
        let all = a.suppressionButton?.state == .on
        switch r {
        case .alertFirstButtonReturn: return ("overwrite", all)
        case .alertSecondButtonReturn: return ("rename", all)
        default: return ("skip", all)
        }
    }
}

enum FileOps {
    /// 复制 / 移动条目到目录 dir（统一路径）；返回已开始的项数（含转为传输任务的）。
    static func transfer(_ items: [JSON], to dir: String, move: Bool, api: LemuniClient, existing: [JSON]? = nil, window: NSWindow?) async -> Int {
        let list = items.filter { $0["kind"].isNull && !$0["path"].str.isEmpty }
        guard !list.isEmpty, dir != "/" else { return 0 }
        var policy: String?
        var started = 0
        for (i, e) in list.enumerated() {
            let src = e["path"].str
            // 不能放进自己或自己的子目录；移动到原目录什么也不做
            if dir == src || dir.hasPrefix(src + "/") { continue }
            let sameDir = Paths.parent(src) == dir
            if sameDir && move { continue }
            var conflict = sameDir ? "rename" : (policy ?? "error")
            while true {
                let body: JSON = ["src": JSON(src), "dst": JSON(Paths.join(dir, e["name"].str)), "conflict": JSON(conflict)]
                do {
                    _ = try await api.post(move ? "/fs/move" : "/fs/copy", body, timeout: 120)
                    started += 1
                } catch let err as APIError where err.code == "exists" || err.status == 409 {
                    guard conflict == "error", let (choice, all) = await ConflictPrompt.ask(e["name"].str, remaining: list.count - i - 1, window: window) else { return started }
                    if all { policy = choice }
                    if choice == "skip" { break }
                    conflict = choice
                    continue
                } catch {
                    Dialog.error(error, in: window)
                    return started
                }
                break
            }
        }
        return started
    }

    /// 把本机文件 / 文件夹上传到目录 dir；返回已开始的项数。
    /// 本机所有者建 upload 传输任务（界面关掉也会继续）；管理服务器时任务会跑在服务器上读不到这台电脑的文件，改为界面里流式上传。
    static func upload(_ urls: [URL], to dir: String, api: LemuniClient, existing: [JSON]? = nil, window: NSWindow?) async -> Int {
        guard !urls.isEmpty, dir != "/" else { return 0 }
        var names = Set((existing ?? []).map { $0["name"].str })
        if existing == nil, let r = try? await api.get("/fs/list", ["path": dir, "limit": "1000"], timeout: 30) {
            names = Set(r.items.map { $0["name"].str })
        }
        let st = AppState.shared
        let viaTask = st.isLocalOwner
        var policy: String?
        var started = 0
        for (i, u) in urls.enumerated() {
            var conflict = "error"
            if names.contains(u.lastPathComponent) {
                if let p = policy { conflict = p } else {
                    guard let (choice, all) = await ConflictPrompt.ask(u.lastPathComponent, remaining: urls.count - i - 1, window: window) else { return started }
                    if all { policy = choice }
                    conflict = choice
                }
                if conflict == "skip" { continue }
            }
            let staged = UploadStaging.isStaged(u)
            if viaTask {
                do {
                    // 守护进程读不到的位置（微信等程序的数据目录）由界面先克隆到暂存区，传完由任务删掉暂存
                    let src: URL
                    do {
                        src = staged ? u : try await UploadStaging.readableByDaemon(u, api: api)
                    } catch where UploadStaging.isPermissionDenied(error) {
                        await UploadStaging.explainNoAccess(u.lastPathComponent, window: window)
                        return started
                    }
                    let tmp = UploadStaging.isStaged(src)
                    var body: JSON = ["kind": "upload", "src": JSON(src.path), "dst": JSON(Paths.join(dir, u.lastPathComponent)), "conflict": JSON(conflict)]
                    if tmp { body["delete_source"] = JSON(true) }
                    _ = try await api.post("/tasks", body)
                } catch {
                    Dialog.error(error, in: window)
                    return started
                }
            } else {
                st.uploads.upload([u], to: dir, conflict: conflict, api: api,
                                  done: staged ? { UploadStaging.discard(u) } : nil)
            }
            started += 1
        }
        return started
    }
}

/// 上传暂存区：拖入 / 粘贴 / 选取的文件只有界面进程得到了系统授权（用户的操作），
/// 后台守护进程是另一个进程，读不到微信等程序的数据目录（~/Library/Containers/… 等，系统报「没有权限」）。
/// 这类文件由界面克隆到数据目录下的暂存区（同一卷上是 APFS 克隆，不占额外空间），上传任务传完删除；
/// 拖入的「文件承诺」（聊天程序拖出的文件常是这种）也先收到这里。
enum UploadStaging {
    static var root: URL {
        URL(fileURLWithPath: AppState.shared.dataDir).appendingPathComponent("upload-staging")
    }

    static func isStaged(_ u: URL) -> Bool {
        u.standardizedFileURL.path.hasPrefix(root.standardizedFileURL.path + "/")
    }

    /// 新建一个暂存子目录。
    static func newDir() throws -> URL {
        let d = root.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: d, withIntermediateDirectories: true)
        return d
    }

    /// 守护进程能读到 u 时原样返回；读不到时克隆进暂存区，返回暂存里的地址。
    static func readableByDaemon(_ u: URL, api: LemuniClient) async throws -> URL {
        var isDir: ObjCBool = false
        guard FileManager.default.fileExists(atPath: u.path, isDirectory: &isDir) else { return u }
        let probe = isDir.boolValue ? u.path : u.deletingLastPathComponent().path
        if (try? await api.get("/host/list", ["path": probe, "limit": "1"], timeout: 15)) != nil { return u }
        let dir = try newDir()
        let dst = dir.appendingPathComponent(u.lastPathComponent)
        do {
            try await Task.detached(priority: .userInitiated) { try FileManager.default.copyItem(at: u, to: dst) }.value
        } catch {
            try? FileManager.default.removeItem(at: dir)
            throw error
        }
        return dst
    }

    /// 读文件被系统拒绝（macOS 的「访问其他 App 的数据」等隐私保护）。
    static func isPermissionDenied(_ error: Error) -> Bool {
        let e = error as NSError
        if e.domain == NSCocoaErrorDomain && [NSFileReadNoPermissionError, NSFileWriteNoPermissionError].contains(e.code) { return true }
        if let u = e.userInfo[NSUnderlyingErrorKey] as? NSError, u.domain == NSPOSIXErrorDomain, [Int(EPERM), Int(EACCES)].contains(u.code) { return true }
        return e.domain == NSPOSIXErrorDomain && [Int(EPERM), Int(EACCES)].contains(e.code)
    }

    /// 说明要开「完全磁盘访问权限」，并可直接打开系统设置那一页。
    static func explainNoAccess(_ name: String, window: NSWindow?) async {
        if Dialog.suppressed { return }
        let a = NSAlert()
        a.messageText = tr("upload.no_access_title", ["name": name])
        a.informativeText = tr("upload.no_access_body")
        a.alertStyle = .warning
        a.addButton(withTitle: tr("upload.open_settings"))
        a.addButton(withTitle: tr("common.cancel"))
        if await Dialog.runAlert(a, window) == .alertFirstButtonReturn,
           let url = URL(string: "x-apple.systempreferences:com.apple.preference.security?Privacy_AllFiles") {
            NSWorkspace.shared.open(url)
        }
    }

    /// 删掉一个暂存的文件 / 文件夹（同一子目录里可能还有别的在传，空子目录留给 purge）。
    static func discard(_ u: URL) {
        guard isStaged(u) else { return }
        try? FileManager.default.removeItem(at: u)
    }

    /// 启动时清理：已经传完（里面没有文件了）的子目录，以及放了 7 天以上的（失败任务留着重试用）。
    static func purge() {
        let fm = FileManager.default
        guard let list = try? fm.contentsOfDirectory(at: root, includingPropertiesForKeys: [.creationDateKey]) else { return }
        for d in list {
            let created = (try? d.resourceValues(forKeys: [.creationDateKey]).creationDate) ?? Date()
            if Date().timeIntervalSince(created) > 7 * 86400 || !hasFiles(d) { try? fm.removeItem(at: d) }
        }
    }

    private static func hasFiles(_ d: URL) -> Bool {
        guard let en = FileManager.default.enumerator(at: d, includingPropertiesForKeys: [.isDirectoryKey]) else { return false }
        while let u = en.nextObject() as? URL {
            if (try? u.resourceValues(forKeys: [.isDirectoryKey]).isDirectory) != true { return true }
        }
        return false
    }

    /// 收下拖入的文件承诺（发出方把文件写进暂存区），返回收到的文件。
    static func receive(_ receivers: [NSFilePromiseReceiver]) async -> [URL] {
        guard !receivers.isEmpty, let dir = try? newDir() else { return [] }
        let queue = OperationQueue()
        queue.qualityOfService = .userInitiated
        var urls: [URL] = []
        for r in receivers {
            let got: [URL] = await withCheckedContinuation { cont in
                var list: [URL] = []
                let lock = NSLock()
                let n = max(r.fileNames.count, 1)
                var left = n
                r.receivePromisedFiles(atDestination: dir, options: [:], operationQueue: queue) { url, err in
                    lock.lock()
                    if err == nil { list.append(url) }
                    left -= 1
                    let last = left == 0
                    lock.unlock()
                    if last { cont.resume(returning: list) }
                }
            }
            urls += got
        }
        if urls.isEmpty { try? FileManager.default.removeItem(at: dir) }
        return urls
    }
}

/// 从别的程序（访达、微信等）拖进来的文件：表格与卡片视图自己接整个拖放过程，不走 NSTableView / NSCollectionView 的代理流程
/// （2026-12-08 实测：代理流程判定接受后，松手时没有回调 acceptDrop，拖了没反应）。程序内部条目的拖放仍走代理流程。
final class ExternalDrop {
    /// 鼠标所在位置（视图坐标）对应的条目；nil 表示空白处（放到当前目录）。
    var targetAt: ((NSPoint) -> JSON?)?
    var validate: ((NSDraggingInfo, JSON?) -> NSDragOperation)?
    var accept: ((NSDraggingInfo, JSON?) -> Bool)?

    static let log = Logger(subsystem: "cn.lemonit.lemunidrive", category: "drop")

    /// 拖拽里没有 LemuniDrive 自己的条目，就是外部拖入。
    static func isExternal(_ info: NSDraggingInfo) -> Bool {
        !(info.draggingPasteboard.types ?? []).contains(FileClipboard.entryType)
    }

    func operation(_ info: NSDraggingInfo, in view: NSView, stage: String) -> NSDragOperation {
        let pt = view.convert(info.draggingLocation, from: nil)
        let target = targetAt?(pt)
        var op = validate?(info, target) ?? []
        if op == [], target != nil { op = validate?(info, nil) ?? [] }
        Self.log.notice("external drag \(stage, privacy: .public): mask=\(info.draggingSourceOperationMask.rawValue) op=\(op.rawValue)")
        return op
    }

    func perform(_ info: NSDraggingInfo, in view: NSView) -> Bool {
        let pt = view.convert(info.draggingLocation, from: nil)
        let target = targetAt?(pt)
        var ok = false
        if let t = target, validate?(info, t) != [] { ok = accept?(info, t) ?? false }
        if !ok { ok = accept?(info, nil) ?? false }
        Self.log.notice("external drag perform: ok=\(ok)")
        return ok
    }
}
