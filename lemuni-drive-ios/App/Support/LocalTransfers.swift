import Foundation
import LemuniDriveKit

/// App 里发起的上传（照片、文件导入、拖入）与下载（预览、分享、存储到「文件」）：
/// 经 /fs/content 或断点续传接口流式进行，进度显示在「传输」页；内核里的传输任务（复制、移动等）另见 AppModel.tasks。
@MainActor
final class LocalTransfers: ObservableObject {
    enum Kind: String { case upload, download }
    enum State: String { case running, done, failed, cancelled }

    final class Item: ObservableObject, Identifiable {
        let id = UUID()
        let kind: Kind
        let name: String
        /// 统一命名空间路径（上传为目标，下载为来源）。
        let path: String
        @Published var done: Int64 = 0
        @Published var total: Int64 = -1
        @Published var state: State = .running
        @Published var error: String?
        @Published var localURL: URL?
        let started = Date()
        /// 取消正在进行的传输。
        var onCancel: (() -> Void)?

        init(kind: Kind, name: String, path: String, total: Int64) {
            self.kind = kind
            self.name = name
            self.path = path
            self.total = total
        }

        var fraction: Double? { total > 0 ? min(1, Double(done) / Double(total)) : nil }
        var speed: Double {
            let t = Date().timeIntervalSince(started)
            return t > 0.5 ? Double(done) / t : 0
        }
    }

    @Published private(set) var items: [Item] = []

    var activeCount: Int { items.filter { $0.state == .running }.count }

    /// 断点续传的门槛：更大的文件分段上传，中断后从已传位置继续。
    static let resumableThreshold: Int64 = 32 * 1024 * 1024

    private var client: LemuniClient { AppModel.shared.client }

    /// 上传本机文件（已复制到 App 临时目录）到目录 dir；同名时自动改名。完成后删除临时文件。
    @discardableResult
    func upload(file: URL, name: String, to dir: String, removeAfter: Bool = true) -> Item {
        let size = (try? FileManager.default.attributesOfItem(atPath: file.path)[.size] as? NSNumber)?.int64Value ?? -1
        let dst = Paths.join(dir, name)
        let item = Item(kind: .upload, name: name, path: dst, total: size)
        items.insert(item, at: 0)
        let client = self.client
        let task = Task {
            do {
                let progress: ProgressHandler = { done, total in
                    Task { @MainActor in
                        item.done = done
                        if total > 0 { item.total = total }
                    }
                }
                if size > Self.resumableThreshold {
                    _ = try await client.resumableUpload(file: file, to: dst, conflict: "rename", progress: progress)
                } else {
                    _ = try await client.upload(file: file, to: dst, conflict: "rename", progress: progress)
                }
                item.done = max(item.done, size)
                item.state = .done
                AppModel.shared.notifyChanged(dir)
            } catch {
                item.state = Task.isCancelled || (error as? ChannelError) == .cancelled ? .cancelled : .failed
                item.error = errorText(error)
            }
            if removeAfter { try? FileManager.default.removeItem(at: file) }
            self.objectWillChange.send()
        }
        item.onCancel = { task.cancel() }
        return item
    }

    /// 上传本机文件或文件夹（文件夹递归：先建目录再逐个上传）。来自「文件」App 拖入、系统剪贴板粘贴。
    func uploadItem(at url: URL, name: String, to dir: String) {
        var isDir: ObjCBool = false
        guard FileManager.default.fileExists(atPath: url.path, isDirectory: &isDir) else { return }
        if !isDir.boolValue {
            upload(file: url, name: name, to: dir)
            return
        }
        let client = self.client
        Task {
            let target = Paths.join(dir, name)
            do {
                _ = try await client.post("/fs/mkdir", ["path": JSON(target)])
            } catch let e as APIError where e.status == 409 {
                // 已存在：往里面上传
            } catch {
                AppModel.shared.fail(error)
                return
            }
            let kids = (try? FileManager.default.contentsOfDirectory(at: url, includingPropertiesForKeys: [.isDirectoryKey])) ?? []
            for k in kids { self.uploadItem(at: k, name: k.lastPathComponent, to: target) }
            AppModel.shared.notifyChanged(dir)
        }
    }

    /// 下载到 App 临时目录（预览、分享、存储到「文件」用）。返回本地文件。
    func download(path: String, name: String, size: Int64) async throws -> URL {
        let item = Item(kind: .download, name: name, path: path, total: size)
        items.insert(item, at: 0)
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent("Downloads/\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        let dst = dir.appendingPathComponent(name.isEmpty ? "file" : name)
        let client = self.client
        let t = Task { () -> Result<URL, Error> in
            do {
                try await client.download(path: path, to: dst) { done, total in
                    Task { @MainActor in
                        item.done = done
                        if total > 0 { item.total = total }
                    }
                }
                return .success(dst)
            } catch {
                return .failure(error)
            }
        }
        item.onCancel = { t.cancel() }
        let r = await withTaskCancellationHandler { await t.value } onCancel: { t.cancel() }
        switch r {
        case .success(let u):
            item.state = .done
            item.localURL = u
            item.done = max(item.done, item.total)
            objectWillChange.send()
            return u
        case .failure(let e):
            item.state = (e as? ChannelError) == .cancelled || e is CancellationError ? .cancelled : .failed
            item.error = errorText(e)
            objectWillChange.send()
            throw e
        }
    }

    func cancel(_ item: Item) {
        item.onCancel?()
    }

    func cancelAll(reason: String) {
        for i in items where i.state == .running {
            i.onCancel?()
            i.error = reason
        }
    }

    func clearFinished() {
        items.removeAll { $0.state != .running }
    }
}
