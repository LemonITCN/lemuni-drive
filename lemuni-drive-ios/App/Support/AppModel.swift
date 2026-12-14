import Combine
import Foundation
import LemuniDriveKit
import SwiftUI
import UIKit

extension Notification.Name {
    /// 某个目录有变化（事件 fs.changed / storage.status，或本端刚做了写操作）。userInfo["path"] 为目录路径。
    static let lemuniFSChanged = Notification.Name("cn.lemonit.lemunidrive.fs-changed")
}

/// 全局状态：内核（经 KernelCoordinator）、接口客户端、事件流、传输列表、Web 端状态。
///
/// 生命周期（spec §14.3、README「内核在哪个进程」）：
///   - 进入前台：解除挂起并接手内核（扩展持有时请它让出），重新订阅事件流；
///   - 进入后台：申请后台时间，等进行中的上传下载与请求结束（最多约 25 秒），然后停止事件流并让出内核
///     （关闭数据库与文件锁；iOS 会终止挂起时仍持有共享容器文件锁的进程）。之后「文件」App 由扩展自己启动内核。
@MainActor
final class AppModel: ObservableObject {
    static let shared = AppModel()

    let coordinator: KernelCoordinator
    let client: LemuniClient
    let transfers = LocalTransfers()

    @Published var booted = false
    @Published var bootError: String?
    @Published var info: JSON = .null
    @Published var roots: [JSON] = []
    /// 各存储的容量（/quota）与账号型存储的桶数，侧栏卡片用；键为存储名。
    @Published var quotas: [String: JSON] = [:]
    @Published var bucketCounts: [String: Int] = [:]
    /// 远程服务器名 → 服务器上的存储条目（/<服务器> 的列表，含远程驱动 ID；决定文件菜单里的链接入口）。
    @Published var remoteStorages: [String: [JSON]] = [:]
    @Published var tasks: [JSON] = []
    @Published var server: JSON = .null
    @Published var eventsConnected = false
    @Published var role: KernelCoordinator.Role = .none
    /// 顶部提示（操作结果 / 错误），几秒后消失。
    @Published var toast: Toast?

    struct Toast: Identifiable, Equatable {
        let id = UUID()
        var text: String
        var isError: Bool
    }

    /// 在线播放进行中（正在播放或缓冲，含画中画与后台音频）：此时进入后台不让出内核，否则本机播放端口随内核停掉。
    /// 播放停下时若已在后台，再走正常的让出流程。
    var mediaPlaying = false {
        didSet {
            if oldValue && !mediaPlaying && UIApplication.shared.applicationState == .background { enterBackground() }
        }
    }

    private var events: EventStream?
    private var backgroundTask: UIBackgroundTaskIdentifier = .invalid
    private var suspended = false
    private var cancellables: Set<AnyCancellable> = []

    private init() {
        coordinator = KernelEnvironment.makeCoordinator(label: "app", prefersHost: true)
        client = LemuniClient(channel: coordinator)
        KitText.english = !Lang.chinese
        Fmt.locale = Locale(identifier: Lang.chinese ? "zh-Hans" : "en")
        coordinator.onRoleChange = { [weak self] r in
            Task { @MainActor in self?.role = r }
        }
        transfers.objectWillChange.sink { [weak self] in self?.objectWillChange.send() }.store(in: &cancellables)
    }

    var version: String {
        let i = Bundle.main.infoDictionary
        return (i?["CFBundleShortVersionString"] as? String) ?? "0.0.0"
    }
    var build: String { (Bundle.main.infoDictionary?["CFBundleVersion"] as? String) ?? "0" }
    var coreVersion: String { LMDEngine.shared.version }

    var activeTaskCount: Int { tasks.filter(TaskState.isActive).count + transfers.activeCount }
    /// 进行中的传输的总进度（传输浮层用；没有可算的总量时为 nil）。
    var overallFraction: Double? {
        var done = 0.0, total = 0.0
        for t in tasks where TaskState.isActive(t) && t["bytes_total"].double > 0 {
            done += t["bytes_done"].double
            total += t["bytes_total"].double
        }
        for i in transfers.items where i.state == .running && i.total > 0 {
            done += Double(i.done)
            total += Double(i.total)
        }
        return total > 0 ? min(1, done / total) : nil
    }
    var needsLoginCount: Int { roots.filter { StorageStatus.needsLogin($0["status"].str) }.count }

    // MARK: 启动

    func boot() {
        bootError = nil
        let c = coordinator
        Task.detached(priority: .userInitiated) {
            do {
                try c.ensure(timeout: 15)
                await MainActor.run { self.afterBoot() }
            } catch {
                await MainActor.run {
                    self.bootError = errorText(error)
                    self.booted = false
                }
            }
        }
    }

    private func afterBoot() {
        booted = true
        startEvents()
        Task {
            await refreshInfo()
            await refreshRoot()
            await refreshTasks()
            await refreshServer()
            await refreshStorageMeta()
            await FilesAppIntegration.shared.reconcile()
        }
    }

    func refreshInfo() async {
        if let i = try? await client.get("/info") { info = i }
    }

    func refreshRoot() async {
        if let r = try? await client.get("/fs/list", ["path": "/", "limit": "1000"]) { roots = r.items }
    }

    /// 刚结束的任务与结束时间（挡住 5 秒内晚到的进度事件；重试沿用同一 ID，所以只挡一小段时间）。
    private var finishedTasks: [String: Date] = [:]

    func refreshTasks() async {
        if let r = try? await client.get("/tasks", ["limit": "300"]) { tasks = r.items }
    }

    func refreshServer() async {
        if let s = try? await client.get("/server") { server = s }
    }

    // MARK: 事件

    private func startEvents() {
        events?.stop()
        let es = EventStream(channel: coordinator, onEvent: { type, data in
            Task { @MainActor in AppModel.shared.handle(type, data) }
        }, onState: { on in
            Task { @MainActor in AppModel.shared.eventsConnected = on }
        })
        events = es
        es.start()
    }

    private func handle(_ type: String, _ data: JSON) {
        switch type {
        case "task.progress", "task.updated":
            let id = data["id"].str
            // 刚结束的任务：旧版守护进程的最后一条进度可能晚于 task.done 到达，忽略，否则任务又显示成进行中
            if let at = finishedTasks[id], Date().timeIntervalSince(at) < 5 { return }
            if let i = tasks.firstIndex(where: { $0["id"].str == id }) {
                for (k, v) in data.object { tasks[i][k] = v }
            } else {
                Task { await refreshTasks() }
            }
        case "task.done":
            if finishedTasks.count > 500 { finishedTasks.removeAll() }
            finishedTasks[data["id"].str] = Date()
            Task { await refreshTasks() }
            let dst = data["spec"]["dst"].str
            if !dst.isEmpty { notifyChanged(Paths.parent(dst)) }
        case "storage.status":
            Task {
                await refreshRoot()
                await refreshStorageMeta()
            }
            notifyChanged("/")
        case "fs.changed":
            let p = data["path"].str
            notifyChanged(p.isEmpty ? "/" : p)
            if Paths.components(p).count <= 1 { Task { await refreshRoot() } }
        case "fp.changed":
            FilesAppIntegration.shared.signal(domainID: data["domain_id"].str)
        case "server.status":
            Task { await refreshServer() }
        default:
            break
        }
    }

    func notifyChanged(_ dir: String) {
        BrowseStores.shared.cache.invalidate(dir)
        NotificationCenter.default.post(name: .lemuniFSChanged, object: nil, userInfo: ["path": dir])
    }

    // MARK: 前后台

    func sceneChanged(_ phase: ScenePhase) {
        switch phase {
        case .active:
            endBackgroundTask()
            guard suspended else { return }
            suspended = false
            let c = coordinator
            Task.detached {
                c.resume()
                await MainActor.run {
                    if self.booted { self.afterBoot() } else { self.boot() }
                }
            }
        case .background:
            enterBackground()
        default:
            break
        }
    }

    private func enterBackground() {
        guard !suspended, booted, !mediaPlaying, backgroundTask == .invalid else { return }
        backgroundTask = UIApplication.shared.beginBackgroundTask(withName: "LemuniDrive.release-core") { [weak self] in
            // 时间到：不再等，立即让出
            Task { @MainActor in self?.releaseCore() }
        }
        Task {
            // 进行中的上传下载与请求做完再让出（最多约 25 秒，系统一般给 30 秒）
            let deadline = Date().addingTimeInterval(25)
            while Date() < deadline && (transfers.activeCount > 0 || coordinator.busy) && !mediaPlaying {
                try? await Task.sleep(nanoseconds: 300_000_000)
                if UIApplication.shared.applicationState == .active { return }
            }
            if UIApplication.shared.applicationState != .active && !mediaPlaying { releaseCore() } else { endBackgroundTask() }
        }
    }

    private func releaseCore() {
        guard !suspended else { endBackgroundTask(); return }
        suspended = true
        transfers.cancelAll(reason: L("应用进入后台，传输已暂停", "Paused because the app went to the background"))
        events?.stop()
        events = nil
        eventsConnected = false
        let c = coordinator
        Task.detached {
            c.suspend()
            await MainActor.run { self.endBackgroundTask() }
        }
    }

    private func endBackgroundTask() {
        if backgroundTask != .invalid {
            UIApplication.shared.endBackgroundTask(backgroundTask)
            backgroundTask = .invalid
        }
    }

    // MARK: 提示

    func show(_ text: String, error: Bool = false) {
        let t = Toast(text: text, isError: error)
        toast = t
        DispatchQueue.main.asyncAfter(deadline: .now() + (error ? 5 : 2.5)) { [weak self] in
            if self?.toast == t { self?.toast = nil }
        }
    }

    func fail(_ error: Error) {
        if error is CancellationError || (error as? ChannelError) == .cancelled { return }
        show(errorText(error), error: true)
    }

    /// 执行一个操作，失败时提示。
    func run(_ op: @escaping () async throws -> Void) {
        Task {
            do { try await op() } catch { fail(error) }
        }
    }
}
