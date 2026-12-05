import Foundation
import LemuniDriveKit
import UIKit
import UniformTypeIdentifiers

/// 复制、剪切、粘贴与拖拽（docs/design.md §7）。
///
/// - 复制 / 剪切：系统剪贴板（UIPasteboard）里每个条目放一个 NSItemProvider：
///   1. 本 App 私有类型 cn.lemonit.lemunidrive.items（统一路径 + 是否剪切，只对本 App 可见），粘贴回本 App 时走 /fs/copy、/fs/move；
///   2. 文件的「延迟提供的文件」：别的 App（「文件」、备忘录、邮件……）真正粘贴时才下载到临时目录并交出文件（文件夹不提供）。
/// - 粘贴：有私有类型的按存储间复制 / 移动；否则读系统剪贴板里的文件（「文件」App 里拷贝的文件、截图等），作为上传任务。
/// - 拖拽（iPad）：拖出的条目用同一个 NSItemProvider；拖入时同样区分本 App 条目与外来文件。
enum FilePasteboard {
    static let itemsType = UTType(exportedAs: ClipboardItems.typeIdentifier, conformingTo: .data)

    /// 本 App 最近一次放到系统剪贴板的内容（剪切标记要靠它判断：系统剪贴板被别的 App 改过后作废）。
    @MainActor private static var last: (items: ClipboardItems, change: Int)?

    /// 本 App 最近一次写系统剪贴板后的 changeCount（回到前台的「剪贴板里有链接」提示不提示自己复制的内容）。
    @MainActor static var ownChangeCount = -1

    /// 剪切中（半透明显示）的条目。
    @MainActor static var cutPaths: Set<String> {
        guard let l = last, l.items.cut, l.change == UIPasteboard.general.changeCount else { return [] }
        return Set(l.items.paths)
    }

    @MainActor static func copy(_ entries: [JSON], cut: Bool) {
        guard !entries.isEmpty else { return }
        let items = ClipboardItems(paths: entries.map { $0["path"].str }, cut: cut)
        let providers = entries.map { provider(for: $0, cut: cut) }
        UIPasteboard.general.setItemProviders(providers, localOnly: false, expirationDate: Date().addingTimeInterval(24 * 3600))
        last = (items, UIPasteboard.general.changeCount)
        ownChangeCount = UIPasteboard.general.changeCount
        let n = entries.count
        AppModel.shared.show(cut ? L("已剪切 \(n) 项", n == 1 ? "Cut 1 item" : "Cut \(n) items")
                                 : L("已复制 \(n) 项", n == 1 ? "Copied 1 item" : "Copied \(n) items"))
        NotificationCenter.default.post(name: .lemuniClipboardChanged, object: nil)
    }

    /// 复制路径（⌥⌘C）：统一路径文本。
    @MainActor static func copyPaths(_ entries: [JSON]) {
        UIPasteboard.general.string = entries.map { $0["path"].str }.joined(separator: "\n")
        ownChangeCount = UIPasteboard.general.changeCount
        last = nil
        AppModel.shared.show(L("已复制路径", "Path copied"))
    }

    /// 一个条目的 NSItemProvider（剪贴板与拖拽共用）。
    @MainActor static func provider(for e: JSON, cut: Bool) -> NSItemProvider {
        let p = NSItemProvider()
        let path = e["path"].str
        let name = e["name"].str
        let size = e["size"].int64
        p.suggestedName = name
        let data = ClipboardItems(paths: [path], cut: cut).encoded()
        p.registerDataRepresentation(forTypeIdentifier: itemsType.identifier, visibility: .ownProcess) { done in
            done(data, nil)
            return nil
        }
        if !e["is_dir"].bool {
            let ext = (name as NSString).pathExtension
            let type = UTType(filenameExtension: ext) ?? .data
            p.registerFileRepresentation(forTypeIdentifier: type.identifier, fileOptions: [], visibility: .all) { done in
                let progress = Progress(totalUnitCount: max(1, size))
                let task = Task { @MainActor in
                    do {
                        let url = try await AppModel.shared.transfers.download(path: path, name: name, size: size)
                        progress.completedUnitCount = progress.totalUnitCount
                        done(url, false, nil)
                    } catch {
                        done(nil, false, error)
                    }
                }
                progress.cancellationHandler = { task.cancel() }
                return progress
            }
        }
        return p
    }

    /// 读出 NSItemProvider 里的本 App 条目（没有时为 nil）。
    static func loadItems(_ providers: [NSItemProvider]) async -> ClipboardItems? {
        var paths: [String] = []
        var cut = false
        for p in providers where p.hasItemConformingToTypeIdentifier(itemsType.identifier) {
            let d: Data? = await withCheckedContinuation { c in
                _ = p.loadDataRepresentation(forTypeIdentifier: itemsType.identifier) { d, _ in c.resume(returning: d) }
            }
            if let d, let i = ClipboardItems.decode(d) {
                paths += i.paths
                cut = cut || i.cut
            }
        }
        return paths.isEmpty ? nil : ClipboardItems(paths: paths, cut: cut)
    }

    /// 外来文件：复制到 App 临时目录后返回（文件名, 本机地址）。文件夹也可以（「文件」App 拖入的文件夹）。
    static func loadFiles(_ providers: [NSItemProvider]) async -> [(String, URL)] {
        var out: [(String, URL)] = []
        let textOnly: Set<String> = [UTType.plainText.identifier, UTType.utf8PlainText.identifier, UTType.text.identifier, UTType.url.identifier]
        for p in providers {
            if p.hasItemConformingToTypeIdentifier(itemsType.identifier) { continue }
            if p.registeredTypeIdentifiers.allSatisfy({ textOnly.contains($0) }) { continue }
            let type = p.registeredTypeIdentifiers.first { id in
                guard let t = UTType(id) else { return false }
                return t.conforms(to: .folder) || t.conforms(to: .data) || t.conforms(to: .package)
            } ?? UTType.data.identifier
            let suggested = p.suggestedName
            let url: URL? = await withCheckedContinuation { c in
                _ = p.loadFileRepresentation(forTypeIdentifier: type) { url, _ in
                    // 回调返回后系统会删除这个临时文件：先复制
                    c.resume(returning: url.flatMap { try? PickedFile.copyIn($0, suggested: suggested) })
                }
            }
            if let url { out.append((url.lastPathComponent, url)) }
        }
        return out
    }

    /// 粘贴到目录 dir：本 App 条目按存储间复制 / 移动，外来文件上传。
    @MainActor static func paste(into dir: String, providers: [NSItemProvider]? = nil, onConflict: @escaping (PasteOp) -> Void) {
        let ps = providers ?? UIPasteboard.general.itemProviders
        guard !ps.isEmpty else {
            AppModel.shared.show(L("剪贴板里没有文件", "There are no files on the clipboard"), error: true)
            return
        }
        Task { @MainActor in
            if var items = await loadItems(ps) {
                // 剪切：只认本 App 最近一次放进去、且系统剪贴板没被改过的
                if providers == nil { items.cut = !cutPaths.isEmpty && items.cut }
                let plan = PastePlan.make(items, into: dir)
                if plan.ops.isEmpty {
                    AppModel.shared.show(L("不能粘贴到这里", "Can't paste here"), error: true)
                    return
                }
                await run(plan.ops, onConflict: onConflict)
                if items.cut && providers == nil {
                    last = nil
                    UIPasteboard.general.items = []
                    NotificationCenter.default.post(name: .lemuniClipboardChanged, object: nil)
                }
                return
            }
            let files = await loadFiles(ps)
            guard !files.isEmpty else {
                AppModel.shared.show(L("剪贴板里没有文件", "There are no files on the clipboard"), error: true)
                return
            }
            for (name, url) in files { AppModel.shared.transfers.uploadItem(at: url, name: name, to: dir) }
            AppModel.shared.show(L("已开始上传 \(files.count) 项", files.count == 1 ? "Uploading 1 item" : "Uploading \(files.count) items"))
        }
    }

    /// 执行复制 / 移动（跨存储或大文件内核自动转传输任务，spec §8.1）。同名冲突交给界面询问。
    @MainActor static func run(_ ops: [PasteOp], onConflict: @escaping (PasteOp) -> Void) async {
        var queued = 0, done = 0
        for op in ops {
            do {
                let r = try await perform(op)
                if r["task"].isNull { done += 1 } else { queued += 1 }
            } catch let e as APIError where e.status == 409 && op.conflict == "error" {
                onConflict(op)
            } catch {
                AppModel.shared.fail(error)
            }
        }
        let move = ops.first?.move ?? false
        if queued > 0 {
            AppModel.shared.show(move ? L("已开始移动 \(queued + done) 项", "Moving \(queued + done) items")
                                      : L("已开始复制 \(queued + done) 项", "Copying \(queued + done) items"))
            await AppModel.shared.refreshTasks()
        } else if done > 0 {
            AppModel.shared.show(move ? L("已移动 \(done) 项", "Moved \(done) items") : L("已复制 \(done) 项", "Copied \(done) items"))
        }
        var dirs = Set(ops.map { Paths.parent($0.dst) })
        if move { dirs.formUnion(ops.map { Paths.parent($0.src) }) }
        for d in dirs { AppModel.shared.notifyChanged(d) }
    }

    @MainActor static func perform(_ op: PasteOp) async throws -> JSON {
        try await AppModel.shared.client.post(op.move ? "/fs/move" : "/fs/copy",
                                              ["src": JSON(op.src), "dst": JSON(op.dst), "conflict": JSON(op.conflict)], timeout: 120)
    }
}

extension Notification.Name {
    static let lemuniClipboardChanged = Notification.Name("cn.lemonit.lemunidrive.clipboard-changed")
}
