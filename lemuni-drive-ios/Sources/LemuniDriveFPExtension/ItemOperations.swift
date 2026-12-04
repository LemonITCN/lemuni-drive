import FileProvider
#if LEMUNI_FP_MODULAR
import LemuniDriveFPKit
#endif
import UniformTypeIdentifiers

// 扩展的业务逻辑（docs/desktop.md §9.2）：取条目、按需下载、本地新建 / 修改 / 删除上传、冲突两份都保留。
// 全部是同步调用（经本机控制通道的阻塞 HTTP），由 FileProviderExtension 放到后台队列执行；单元测试直接调用。

public final class ItemOperations: @unchecked Sendable {
    public let backend: DomainBackend

    public init(backend: DomainBackend) {
        self.backend = backend
    }

    private var client: FPClient { backend.client }

    /// 内核条目包装成系统条目（带只读与保留状态）。
    public func wrap(_ it: FPItem) -> FileProviderItem {
        FileProviderItem(it, readOnly: backend.isReadOnly(path: it.path), pinned: backend.pins.isPinned(domain: backend.domainID, id: it.id))
    }

    // MARK: 条目

    public func item(for identifier: NSFileProviderItemIdentifier) throws -> FileProviderItem {
        guard let kid = IdentifierMap.kernel(fromSystem: identifier.rawValue) else {
            throw NSFileProviderError(.noSuchItem)
        }
        if kid == KernelID.root { return wrap(try backend.rootItem()) }
        return wrap(try client.item(root: backend.root(), id: kid))
    }

    /// 父目录标识 → 统一路径。
    func path(ofContainer identifier: NSFileProviderItemIdentifier) throws -> String {
        guard let kid = IdentifierMap.kernel(fromSystem: identifier.rawValue) else {
            // 系统回收站等：我们不支持把条目放进系统回收站（删除走内核回收站）
            throw CocoaError(.featureUnsupported)
        }
        return try backend.path(ofKernelID: kid)
    }

    // MARK: 按需下载

    /// 下载到 `directory` 下的临时文件。下载完再查一次条目核对内容版本：下载期间云端又变了就重下（最多 3 次），
    /// 保证返回的内容与返回的版本一致。
    public func fetchContents(for identifier: NSFileProviderItemIdentifier, into directory: URL, progress: Progress) throws -> (URL, FileProviderItem) {
        guard let kid = IdentifierMap.kernel(fromSystem: identifier.rawValue), kid != KernelID.root else {
            throw NSFileProviderError(.noSuchItem)
        }
        let root = try backend.root()
        var before = try client.item(root: root, id: kid)
        if before.isDir { throw CocoaError(.fileReadUnknown) }
        for attempt in 1...3 {
            let dst = directory.appendingPathComponent("fetch-\(UUID().uuidString)")
            progress.totalUnitCount = max(before.size, 1)
            let hooks = TransferHooks(onReceived: { got, total in
                if let total, total > 0 { progress.totalUnitCount = total }
                progress.completedUnitCount = got
            }, isCancelled: { progress.isCancelled })
            do {
                try client.download(path: before.path, to: dst, hooks: hooks)
            } catch {
                try? FileManager.default.removeItem(at: dst)
                throw error
            }
            let after = try client.item(root: root, id: kid)
            if after.contentVersion == before.contentVersion || attempt == 3 {
                progress.completedUnitCount = progress.totalUnitCount
                return (dst, wrap(after))
            }
            FPLog.shared.info("下载期间内容已变化，重新下载：\(after.path)")
            try? FileManager.default.removeItem(at: dst)
            before = after
        }
        throw CocoaError(.fileReadUnknown)
    }

    // MARK: 新建

    public struct WriteOutcome {
        public var item: FileProviderItem
        /// 系统应当重新下载内容（冲突时本地文件换成云端版本）。
        public var shouldFetchContent: Bool
        /// 产生了系统还不知道的新条目（冲突副本），需要通知系统枚举工作集。
        public var needsSignal: Bool
    }

    public func create(template: NSFileProviderItem, contents: URL?, progress: Progress) throws -> WriteOutcome {
        let name = template.filename
        guard UnifiedPath.isValidName(name) else { throw CocoaError(.fileWriteInvalidFileName) }
        let parent = try path(ofContainer: template.parentItemIdentifier)
        let path = UnifiedPath.join(parent, name)
        let root = try backend.root()
        let isDir = Self.isFolder(template)

        if isDir {
            do {
                try client.mkdir(path: path)
            } catch let e as APIError where e.code == "already_exists" {
                // 同名目录已存在：合并进去（系统随后会枚举它的内容）
            }
            return WriteOutcome(item: wrap(try client.item(root: root, path: path)), shouldFetchContent: false, needsSignal: false)
        }

        let file = try contents ?? emptyFile()
        defer { if contents == nil { try? FileManager.default.removeItem(at: file) } }
        let mod = Self.modificationDate(template)
        do {
            let it = try upload(root: root, path: path, file: file, condition: .ifAbsent, modTime: mod, progress: progress)
            return WriteOutcome(item: wrap(it), shouldFetchContent: false, needsSignal: false)
        } catch let e as APIError where e.code == "conflict" || e.code == "already_exists" {
            // 云端已有同名文件：本地这份以冲突副本名保存，两份都保留；返回副本条目（系统把本地文件改成副本名）
            var detail = e.conflict
            if detail?.current == nil, let cur = try? client.item(root: root, path: path) { detail = ConflictDetail(current: cur) }
            switch ConflictPlan.plan(for: detail, path: path, device: backend.deviceName,
                                     now: backend.now(), chinese: backend.chinese) {
            case let .keepBoth(copyPath, _):
                let it = try upload(root: root, path: copyPath, file: file, condition: .ifAbsent, modTime: mod, progress: progress)
                FPLog.shared.info("新建冲突，另存为 \(copyPath)")
                return WriteOutcome(item: wrap(it), shouldFetchContent: false, needsSignal: true)
            case let .recreate(p):
                let it = try upload(root: root, path: p, file: file, condition: .ifAbsent, modTime: mod, progress: progress)
                return WriteOutcome(item: wrap(it), shouldFetchContent: false, needsSignal: false)
            case .fail:
                throw e
            }
        }
    }

    // MARK: 修改

    public func modify(item: NSFileProviderItem, baseVersion: NSFileProviderItemVersion, changedFields: NSFileProviderItemFields,
                       contents: URL?, progress: Progress) throws -> WriteOutcome {
        guard let kid = IdentifierMap.kernel(fromSystem: item.itemIdentifier.rawValue), kid != KernelID.root else {
            // 根容器自身的属性变化（例如最后使用时间）不需要同步
            return WriteOutcome(item: wrap(try backend.rootItem()), shouldFetchContent: false, needsSignal: false)
        }
        let root = try backend.root()
        let mod = Self.modificationDate(item)
        let wantsContent = changedFields.contains(.contents) && contents != nil

        // 云端当前状态；不存在（在别处被删除）时，有内容修改就按原名重建，否则报告条目不存在
        var current: FPItem
        do {
            current = try client.item(root: root, id: kid)
        } catch let e as APIError where e.status == 404 {
            guard wantsContent, let contents else { throw NSFileProviderError(.noSuchItem) }
            let parent = try path(ofContainer: item.parentItemIdentifier)
            let p = UnifiedPath.join(parent, item.filename)
            let it = try upload(root: root, path: p, file: contents, condition: .ifAbsent, modTime: mod, progress: progress)
            FPLog.shared.info("云端已删除，按原名重建：\(p)")
            return WriteOutcome(item: wrap(it), shouldFetchContent: false, needsSignal: true)
        }

        // 改名 / 移动
        if changedFields.contains(.filename) || changedFields.contains(.parentItemIdentifier) {
            let newName = item.filename
            guard UnifiedPath.isValidName(newName) else { throw CocoaError(.fileWriteInvalidFileName) }
            let newParent = try path(ofContainer: item.parentItemIdentifier)
            let oldParent = UnifiedPath.parent(current.path)
            let target = UnifiedPath.join(newParent, newName)
            if target != current.path {
                if newParent == oldParent {
                    try client.rename(path: current.path, newName: newName)
                } else {
                    try client.move(src: current.path, dst: target)
                }
                current = try client.item(root: root, path: target)
            }
        }

        // 内容
        if wantsContent, let contents {
            let base = SyncCodec.version(from: baseVersion.contentVersion)
            do {
                let it = try upload(root: root, path: current.path, file: contents, condition: base.isEmpty ? .none : .ifVersion(base),
                                    modTime: mod, progress: progress)
                return WriteOutcome(item: wrap(it), shouldFetchContent: false, needsSignal: false)
            } catch let e as APIError where e.code == "conflict" {
                switch ConflictPlan.plan(for: e.conflict, path: current.path, device: backend.deviceName, now: backend.now(),
                                         chinese: backend.chinese) {
                case let .keepBoth(copyPath, cloud):
                    // 本地修改另存为冲突副本；系统里的原文件换成云端版本
                    _ = try upload(root: root, path: copyPath, file: contents, condition: .ifAbsent, modTime: mod, progress: progress)
                    FPLog.shared.info("修改冲突，本地版本另存为 \(copyPath)")
                    return WriteOutcome(item: wrap(cloud), shouldFetchContent: true, needsSignal: true)
                case let .recreate(p):
                    let it = try upload(root: root, path: p, file: contents, condition: .ifAbsent, modTime: mod, progress: progress)
                    return WriteOutcome(item: wrap(it), shouldFetchContent: false, needsSignal: true)
                case .fail:
                    throw e
                }
            }
        }
        // 其余字段（标签、最后使用时间、扩展属性等）只保存在本机，不同步
        return WriteOutcome(item: wrap(current), shouldFetchContent: false, needsSignal: false)
    }

    // MARK: 删除

    /// 删除进内核回收站（spec §8.3）。条目已经不在时视为成功。
    public func delete(identifier: NSFileProviderItemIdentifier, recursive: Bool) throws {
        guard let kid = IdentifierMap.kernel(fromSystem: identifier.rawValue), kid != KernelID.root else {
            throw CocoaError(.fileWriteNoPermission)
        }
        let root = try backend.root()
        let current: FPItem
        do {
            current = try client.item(root: root, id: kid)
        } catch let e as APIError where e.status == 404 {
            backend.pins.forget(domain: backend.domainID, ids: [kid])
            return
        }
        if current.isDir && !recursive {
            let page = try client.list(root: root, id: kid, cursor: nil, limit: 1)
            if !page.items.isEmpty { throw NSFileProviderError(.directoryNotEmpty) }
        }
        do {
            try client.delete(path: current.path)
        } catch let e as APIError where e.status == 404 {
        }
        backend.pins.forget(domain: backend.domainID, ids: [kid])
    }

    // MARK: 工具

    private func upload(root: String, path: String, file: URL, condition: WriteCondition, modTime: Date?, progress: Progress) throws -> FPItem {
        let size = ((try? FileManager.default.attributesOfItem(atPath: file.path))?[.size] as? NSNumber)?.int64Value ?? 0
        progress.totalUnitCount = max(size, 1)
        progress.completedUnitCount = 0
        let hooks = TransferHooks(onSent: { progress.completedUnitCount = $0 }, isCancelled: { progress.isCancelled })
        return try client.write(root: root, path: path, from: file, condition: condition, modTime: modTime, hooks: hooks)
    }

    private func emptyFile() throws -> URL {
        let u = FileManager.default.temporaryDirectory.appendingPathComponent("empty-\(UUID().uuidString)")
        guard FileManager.default.createFile(atPath: u.path, contents: Data()) else { throw CocoaError(.fileWriteUnknown) }
        return u
    }

    static func isFolder(_ item: NSFileProviderItem) -> Bool {
        guard let t = item.contentType else { return false }
        return t.conforms(to: .folder) || t.conforms(to: .directory)
    }

    static func modificationDate(_ item: NSFileProviderItem) -> Date? {
        guard let d = item.contentModificationDate else { return nil }
        return d
    }
}
