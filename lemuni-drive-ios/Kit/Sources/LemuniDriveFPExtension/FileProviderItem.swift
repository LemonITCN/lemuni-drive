import FileProvider
#if LEMUNI_FP_MODULAR
import LemuniDriveFPKit
#endif
import UniformTypeIdentifiers

// 内核条目 → NSFileProviderItem（docs/desktop.md §9.2「条目」）。

public final class FileProviderItem: NSObject, NSFileProviderItem, @unchecked Sendable {
    public let base: FPItem
    public let readOnly: Bool
    public let pinned: Bool

    public init(_ base: FPItem, readOnly: Bool, pinned: Bool) {
        self.base = base
        self.readOnly = readOnly
        self.pinned = pinned
    }

    private var isRoot: Bool { base.id == KernelID.root }

    public var itemIdentifier: NSFileProviderItemIdentifier {
        NSFileProviderItemIdentifier(IdentifierMap.system(fromKernel: base.id))
    }

    public var parentItemIdentifier: NSFileProviderItemIdentifier {
        isRoot ? .rootContainer : NSFileProviderItemIdentifier(IdentifierMap.system(fromKernel: base.parentID))
    }

    public var filename: String { base.name }

    public var contentType: UTType { Self.contentType(name: base.name, isDir: base.isDir, mime: base.mime) }

    public var documentSize: NSNumber? { base.isDir ? nil : NSNumber(value: base.size) }

    public var contentModificationDate: Date? { base.modTime }

    public var itemVersion: NSFileProviderItemVersion {
        NSFileProviderItemVersion(contentVersion: SyncCodec.versionData(base.contentVersion),
                                  metadataVersion: SyncCodec.versionData(base.metadataVersion))
    }

    public var capabilities: NSFileProviderItemCapabilities {
        Self.capabilities(ItemCapabilities.policy(isDir: base.isDir, readOnly: readOnly, isRoot: isRoot))
    }

    /// 「始终保留在此 Mac 上」= 立即下载并且不驱逐；其余继承父目录（根默认按需下载、可驱逐）。
    /// iOS 没有「立即下载并保留」策略（downloadEagerlyAndKeepDownloaded 只在 macOS 上可用），一律继承。
    public var contentPolicy: NSFileProviderContentPolicy {
        #if os(macOS)
        return pinned ? .downloadEagerlyAndKeepDownloaded : .inherited
        #else
        return .inherited
        #endif
    }

    /// 给 Finder 自定义操作的启用条件用（Info.plist 的 NSExtensionFileProviderActionActivationRule）。
    public var userInfo: [AnyHashable: Any]? { ["pinned": pinned] }

    // MARK: 映射

    public static func contentType(name: String, isDir: Bool, mime: String?) -> UTType {
        if isDir { return .folder }
        let ext = (name as NSString).pathExtension
        if !ext.isEmpty, let t = UTType(filenameExtension: ext) { return t }
        if let mime, !mime.isEmpty, let t = UTType(mimeType: mime) { return t }
        return .data
    }

    public static func capabilities(_ c: ItemCapabilities) -> NSFileProviderItemCapabilities {
        var out: NSFileProviderItemCapabilities = []
        if c.contains(.reading) { out.insert(.allowsReading) }
        if c.contains(.writing) { out.insert(.allowsWriting) }
        if c.contains(.reparenting) { out.insert(.allowsReparenting) }
        if c.contains(.renaming) { out.insert(.allowsRenaming) }
        if c.contains(.deleting) { out.insert(.allowsDeleting) }
        if c.contains(.contentEnumerating) { out.insert(.allowsContentEnumerating) }
        if c.contains(.addingSubItems) { out.insert(.allowsAddingSubItems) }
        return out
    }
}
