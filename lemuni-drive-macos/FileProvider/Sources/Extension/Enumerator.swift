import FileProvider
#if LEMUNI_FP_MODULAR
import LemuniDriveFPKit
#endif

// 枚举器（docs/desktop.md §9.2「枚举」）：
// - 目录（含根）：enumerateItems → GET /fp/list 翻页；第一页的 anchor 记为该目录的当前锚点。
// - 工作集：enumerateItems 为空（工作集由系统列过的目录组成，内核据此跟踪），enumerateChanges → GET /fp/changes。
// 复制式（replicated）扩展里系统只用工作集的变更枚举做增量；目录枚举器的变更枚举只回「没有变化」。

public final class FileProviderEnumerator: NSObject, NSFileProviderEnumerator, @unchecked Sendable {
    public enum Kind: Equatable, Sendable {
        case directory(kernelID: String)
        case workingSet
    }

    public let kind: Kind
    let ops: ItemOperations
    private let queue: DispatchQueue
    private let lock = NSLock()
    private var cancelled = false
    /// 目录第一页给出的锚点。
    private var firstPageAnchor: String?

    public init(kind: Kind, ops: ItemOperations, queue: DispatchQueue = DispatchQueue(label: "cn.lemonit.lemunidrive.fp.enum", qos: .userInitiated)) {
        self.kind = kind
        self.ops = ops
        self.queue = queue
    }

    private var backend: DomainBackend { ops.backend }
    private var isCancelled: Bool {
        lock.lock()
        defer { lock.unlock() }
        return cancelled
    }

    public func invalidate() {
        lock.lock()
        cancelled = true
        lock.unlock()
    }

    // MARK: 列目录

    public func enumerateItems(for observer: NSFileProviderEnumerationObserver, startingAt page: NSFileProviderPage) {
        let obs = UncheckedBox(observer)
        let pageData = page.rawValue
        queue.async { [self] in
            switch kind {
            case .workingSet:
                obs.value.finishEnumerating(upTo: nil)
            case let .directory(kid):
                do {
                    let root = try backend.root()
                    let cursor = SyncCodec.cursor(from: pageData)
                    let res = try backend.client.list(root: root, id: kid, cursor: cursor, limit: backend.client.pageSize)
                    if isCancelled { return }
                    if cursor == nil, let a = res.anchor {
                        lock.lock()
                        firstPageAnchor = a
                        lock.unlock()
                    }
                    obs.value.didEnumerate(res.items.map(ops.wrap))
                    obs.value.finishEnumerating(upTo: res.nextCursor.map { NSFileProviderPage(SyncCodec.pageData(cursor: $0)) })
                } catch {
                    FPLog.shared.error("列目录失败（\(kid)）：\(error)")
                    obs.value.finishEnumeratingWithError(FPErrors.ns(error))
                }
            }
        }
    }

    // MARK: 增量

    public func enumerateChanges(for observer: NSFileProviderChangeObserver, from syncAnchor: NSFileProviderSyncAnchor) {
        let obs = UncheckedBox(observer)
        let anchorData = syncAnchor.rawValue
        queue.async { [self] in
            guard case .workingSet = kind else {
                obs.value.finishEnumeratingChanges(upTo: NSFileProviderSyncAnchor(anchorData), moreComing: false)
                return
            }
            guard let anchor = SyncCodec.anchor(from: anchorData) else {
                obs.value.finishEnumeratingWithError(NSFileProviderError(.syncAnchorExpired))
                return
            }
            do {
                let root = try backend.root()
                let batch = ChangeBatch.from(try backend.client.changes(root: root, anchor: anchor, limit: backend.client.pageSize))
                if isCancelled { return }
                var updates = batch.updates.map(ops.wrap)
                // 改了保留状态的条目（只在本机）一起报告，系统据此读取新的 contentPolicy
                let dirty = backend.pins.takeDirty(domain: backend.domainID)
                var failed: [String] = []
                let known = Set(batch.updates.map(\.id))
                for id in dirty where !known.contains(id) {
                    do {
                        updates.append(id == KernelID.root ? ops.wrap(try backend.rootItem()) : ops.wrap(try backend.client.item(root: root, id: id)))
                    } catch let e as APIError where e.status == 404 {
                        continue
                    } catch {
                        failed.append(id)
                    }
                }
                backend.pins.restoreDirty(domain: backend.domainID, ids: failed)
                let deletedKernel = batch.deletions.compactMap { IdentifierMap.kernel(fromSystem: $0) }
                backend.pins.forget(domain: backend.domainID, ids: deletedKernel)
                if !updates.isEmpty { obs.value.didUpdate(updates) }
                if !batch.deletions.isEmpty { obs.value.didDeleteItems(withIdentifiers: batch.deletions.map { NSFileProviderItemIdentifier($0) }) }
                obs.value.finishEnumeratingChanges(upTo: NSFileProviderSyncAnchor(SyncCodec.anchorData(batch.anchor)), moreComing: batch.more)
            } catch {
                FPLog.shared.error("取变更失败：\(error)")
                obs.value.finishEnumeratingWithError(FPErrors.ns(error))
            }
        }
    }

    public func currentSyncAnchor(completionHandler: @escaping (NSFileProviderSyncAnchor?) -> Void) {
        let done = UncheckedBox(completionHandler)
        queue.async { [self] in
            switch kind {
            case .directory:
                lock.lock()
                let a = firstPageAnchor
                lock.unlock()
                if let a {
                    done.value(NSFileProviderSyncAnchor(SyncCodec.anchorData(a)))
                    return
                }
                fallthrough
            case .workingSet:
                do {
                    let res = try backend.client.changes(root: try backend.root(), anchor: nil)
                    done.value(NSFileProviderSyncAnchor(SyncCodec.anchorData(res.anchor)))
                } catch {
                    FPLog.shared.error("取当前锚点失败：\(error)")
                    done.value(nil)
                }
            }
        }
    }
}

/// 把系统给的非 Sendable 对象（观察者、回调）带进后台队列。系统允许在任意线程回调它们。
struct UncheckedBox<T>: @unchecked Sendable {
    let value: T
    init(_ value: T) { self.value = value }
}
