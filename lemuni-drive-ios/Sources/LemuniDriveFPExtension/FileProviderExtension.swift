import FileProvider
#if LEMUNI_FP_MODULAR
import LemuniDriveFPKit
#endif

// File Provider 扩展主类（NSFileProviderReplicatedExtension，iOS 16 / macOS 13 起；docs/desktop.md §9.2）。
// 复制自 lemuni-drive-macos/FileProvider/Sources/Extension，改动：类改为 open，后端由扩展目标经 makeBackend 注入
// （iOS 上扩展经 KernelCoordinator 调用内核：App 持有内核时走 socket，否则在扩展进程里自己启动内核）。
//
// 扩展目标里的子类带 @objc(LemuniDriveFileProviderExtension)，Info.plist 的 NSExtensionPrincipalClass 写这个名字。

/// Finder 右键菜单里的自定义操作（Info.plist 的 NSExtensionFileProviderActions）。
public enum FPActions {
    /// 始终保留在此设备上。
    public static let keepDownloaded = "cn.lemonit.lemunidrive.action.keep-downloaded"
    /// 释放空间（取消保留并移除本地副本，只留占位）。
    public static let freeUpSpace = "cn.lemonit.lemunidrive.action.free-up-space"
}

open class FileProviderExtension: NSObject, NSFileProviderReplicatedExtension, NSFileProviderCustomAction, @unchecked Sendable {
    public let domain: NSFileProviderDomain
    public let ops: ItemOperations
    private let queue = DispatchQueue(label: "cn.lemonit.lemunidrive.fp.ops", qos: .userInitiated, attributes: .concurrent)

    /// 按域创建后端；扩展目标在初始化时设置。没有设置时按桌面端的方式连本机控制通道。
    nonisolated(unsafe) public static var makeBackend: ((NSFileProviderDomain) -> DomainBackend)?

    public required init(domain: NSFileProviderDomain) {
        self.domain = domain
        let backend: DomainBackend
        if let make = Self.makeBackend {
            backend = make(domain)
        } else {
            let transport = UnixSocketTransport(socketPath: { FPEnvironment.resolveSocket() })
            backend = DomainBackend(domainID: domain.identifier.rawValue, client: FPClient(transport: transport), pins: PinStore.shared())
        }
        ops = ItemOperations(backend: backend)
        super.init()
        FPLog.shared.info("扩展启动：域 \(domain.identifier.rawValue)")
    }

    /// 测试用：注入后端。
    public init(domain: NSFileProviderDomain, backend: DomainBackend) {
        self.domain = domain
        ops = ItemOperations(backend: backend)
        super.init()
    }

    open func invalidate() {
        FPLog.shared.info("扩展失效：域 \(domain.identifier.rawValue)")
    }

    private var manager: NSFileProviderManager? { NSFileProviderManager(for: domain) }

    /// 产生了系统还不知道的新条目时，让系统马上取工作集变更。
    private func signalWorkingSet() {
        manager?.signalEnumerator(for: .workingSet) { error in
            if let error { FPLog.shared.error("通知系统枚举失败：\(error)") }
        }
    }

    // MARK: 条目

    public func item(for identifier: NSFileProviderItemIdentifier, request: NSFileProviderRequest,
                     completionHandler: @escaping (NSFileProviderItem?, Error?) -> Void) -> Progress {
        let progress = Progress(totalUnitCount: 1)
        let done = UncheckedBox(completionHandler)
        queue.async { [ops] in
            do {
                let it = try ops.item(for: identifier)
                progress.completedUnitCount = 1
                done.value(it, nil)
            } catch {
                done.value(nil, FPErrors.ns(error))
            }
        }
        return progress
    }

    // MARK: 按需下载

    public func fetchContents(for itemIdentifier: NSFileProviderItemIdentifier, version requestedVersion: NSFileProviderItemVersion?,
                              request: NSFileProviderRequest,
                              completionHandler: @escaping (URL?, NSFileProviderItem?, Error?) -> Void) -> Progress {
        let progress = Progress(totalUnitCount: 100)
        let done = UncheckedBox(completionHandler)
        let dir = (try? manager?.temporaryDirectoryURL()) ?? FileManager.default.temporaryDirectory
        queue.async { [ops] in
            do {
                let (url, item) = try ops.fetchContents(for: itemIdentifier, into: dir, progress: progress)
                done.value(url, item, nil)
            } catch {
                FPLog.shared.error("下载失败（\(itemIdentifier.rawValue)）：\(error)")
                done.value(nil, nil, FPErrors.ns(error))
            }
        }
        return progress
    }

    // MARK: 本地修改

    public func createItem(basedOn itemTemplate: NSFileProviderItem, fields: NSFileProviderItemFields, contents url: URL?,
                           options: NSFileProviderCreateItemOptions = [], request: NSFileProviderRequest,
                           completionHandler: @escaping (NSFileProviderItem?, NSFileProviderItemFields, Bool, Error?) -> Void) -> Progress {
        let progress = Progress(totalUnitCount: 100)
        let done = UncheckedBox(completionHandler)
        let template = UncheckedBox(itemTemplate)
        queue.async { [ops, weak self] in
            do {
                let out = try ops.create(template: template.value, contents: url, progress: progress)
                done.value(out.item, [], out.shouldFetchContent, nil)
                if out.needsSignal { self?.signalWorkingSet() }
            } catch {
                FPLog.shared.error("新建失败（\(template.value.filename)）：\(error)")
                done.value(nil, [], false, FPErrors.ns(error))
            }
        }
        return progress
    }

    public func modifyItem(_ item: NSFileProviderItem, baseVersion version: NSFileProviderItemVersion, changedFields: NSFileProviderItemFields,
                           contents newContents: URL?, options: NSFileProviderModifyItemOptions = [], request: NSFileProviderRequest,
                           completionHandler: @escaping (NSFileProviderItem?, NSFileProviderItemFields, Bool, Error?) -> Void) -> Progress {
        let progress = Progress(totalUnitCount: 100)
        let done = UncheckedBox(completionHandler)
        let boxed = UncheckedBox((item, version))
        queue.async { [ops, weak self] in
            do {
                let out = try ops.modify(item: boxed.value.0, baseVersion: boxed.value.1, changedFields: changedFields,
                                         contents: newContents, progress: progress)
                done.value(out.item, [], out.shouldFetchContent, nil)
                if out.needsSignal { self?.signalWorkingSet() }
            } catch {
                FPLog.shared.error("修改失败（\(boxed.value.0.itemIdentifier.rawValue)）：\(error)")
                done.value(nil, [], false, FPErrors.ns(error))
            }
        }
        return progress
    }

    public func deleteItem(identifier: NSFileProviderItemIdentifier, baseVersion version: NSFileProviderItemVersion,
                           options: NSFileProviderDeleteItemOptions = [], request: NSFileProviderRequest,
                           completionHandler: @escaping (Error?) -> Void) -> Progress {
        let progress = Progress(totalUnitCount: 1)
        let done = UncheckedBox(completionHandler)
        let recursive = options.contains(.recursive)
        queue.async { [ops] in
            do {
                try ops.delete(identifier: identifier, recursive: recursive)
                progress.completedUnitCount = 1
                done.value(nil)
            } catch {
                FPLog.shared.error("删除失败（\(identifier.rawValue)）：\(error)")
                done.value(FPErrors.ns(error))
            }
        }
        return progress
    }

    // MARK: 枚举

    public func enumerator(for containerItemIdentifier: NSFileProviderItemIdentifier, request: NSFileProviderRequest) throws -> NSFileProviderEnumerator {
        switch containerItemIdentifier {
        case .workingSet:
            return FileProviderEnumerator(kind: .workingSet, ops: ops)
        case .trashContainer:
            throw NSFileProviderError(.noSuchItem)
        default:
            guard let kid = IdentifierMap.kernel(fromSystem: containerItemIdentifier.rawValue) else {
                throw NSFileProviderError(.noSuchItem)
            }
            return FileProviderEnumerator(kind: .directory(kernelID: kid), ops: ops)
        }
    }

    public func materializedItemsDidChange(completionHandler: @escaping () -> Void) {
        completionHandler()
    }

    // MARK: 保留 / 释放空间

    public func performAction(identifier actionIdentifier: NSFileProviderExtensionActionIdentifier,
                              onItemsWithIdentifiers itemIdentifiers: [NSFileProviderItemIdentifier],
                              completionHandler: @escaping (Error?) -> Void) -> Progress {
        let progress = Progress(totalUnitCount: Int64(itemIdentifiers.count))
        let done = UncheckedBox(completionHandler)
        let kernelIDs = itemIdentifiers.compactMap { IdentifierMap.kernel(fromSystem: $0.rawValue) }
        let backend = ops.backend
        switch actionIdentifier.rawValue {
        case FPActions.keepDownloaded:
            backend.pins.setPinned(domain: backend.domainID, ids: kernelIDs, pinned: true)
            signalWorkingSet()
            progress.completedUnitCount = progress.totalUnitCount
            done.value(nil)
        case FPActions.freeUpSpace:
            backend.pins.setPinned(domain: backend.domainID, ids: kernelIDs, pinned: false)
            signalWorkingSet()
            guard let manager else {
                done.value(nil)
                return progress
            }
            let group = DispatchGroup()
            let firstError = UncheckedBox(NSLockedBox<Error?>(nil))
            for id in itemIdentifiers {
                group.enter()
                manager.evictItem(identifier: id) { error in
                    // 正在使用或还没上传完的文件驱逐不了，系统会说明原因；其余照常释放
                    if let error {
                        firstError.value.setIfNil(error)
                        FPLog.shared.error("释放空间失败（\(id.rawValue)）：\(error)")
                    }
                    progress.completedUnitCount += 1
                    group.leave()
                }
            }
            group.notify(queue: queue) { done.value(firstError.value.get()) }
        default:
            done.value(CocoaError(.featureUnsupported))
        }
        return progress
    }
}

/// 加锁的小容器（回调里收集第一个错误）。
final class NSLockedBox<T>: @unchecked Sendable {
    private let lock = NSLock()
    private var v: T
    init(_ v: T) { self.v = v }
    func get() -> T {
        lock.lock()
        defer { lock.unlock() }
        return v
    }
    func setIfNil<U>(_ x: U) where T == U? {
        lock.lock()
        defer { lock.unlock() }
        if v == nil { v = x }
    }
}
