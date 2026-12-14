import AppKit
import LemuniDriveKit

/// 应用级常量。
enum App {
    nonisolated(unsafe) static var selftest = false
    static weak var mainWindow: NSWindow?
    static weak var main: MainWindowController?

    /// 界面版本：打包时写进 Info.plist 的 LemuniDriveVersion（与内核同一个版本号，含 -dev 等后缀），开发时为 0.0.0-dev。
    static let version: String = {
        let info = Bundle.main.infoDictionary ?? [:]
        return (info["LemuniDriveVersion"] as? String) ?? (info["CFBundleShortVersionString"] as? String) ?? "0.0.0-dev"
    }()
    static let build: String = (Bundle.main.infoDictionary?["CFBundleVersion"] as? String) ?? "0"
    static let bundleID = "cn.lemonit.lemunidrive"
}

/// 界面自己的偏好（UserDefaults，desktop.md §4.2）。
enum Prefs {
    /// 自测时换成临时的偏好域，不碰用户的偏好。
    static var d = UserDefaults.standard
    static var lang: String { get { d.string(forKey: "lang") ?? "system" } set { d.set(newValue, forKey: "lang") } }
    /// 关窗行为：menubar / dock / quit（desktop.md §8）。
    static var closeAction: String { get { d.string(forKey: "close_action") ?? "menubar" } set { d.set(newValue, forKey: "close_action") } }
    static var quitNoticeShown: Bool { get { d.bool(forKey: "quit_notice_shown") } set { d.set(newValue, forKey: "quit_notice_shown") } }
    static var fileView: String { get { d.string(forKey: "file_view") ?? "list" } set { d.set(newValue, forKey: "file_view") } }
    static var showStatusItem: Bool { get { d.object(forKey: "status_item") as? Bool ?? true } set { d.set(newValue, forKey: "status_item") } }
    /// 访问链接上次选的有效期（秒）与是否自定义（spec §8.5「记住上次选择」）。
    static var linkExpiry: Int64 { get { Int64(d.integer(forKey: "link_expiry")) } set { d.set(Int(newValue), forKey: "link_expiry") } }
    static var linkExpiryCustom: Bool { get { d.bool(forKey: "link_expiry_custom") } set { d.set(newValue, forKey: "link_expiry_custom") } }
}

/// 一个观察者登记表：owner 释放后自动失效。
final class Signal<T> {
    private var subs: [(weak: Weak, fn: (T) -> Void)] = []
    struct Weak { weak var o: AnyObject? }

    // CI 的 Xcode 26.6（Swift 6.3.x）在 -Osize 下优化这个泛型类的析构时内联器（EarlyPerfInliner）崩溃（signal 11）；
    // 只对这一个析构关掉优化（它只是释放订阅数组，不影响性能），其余代码照常优化（同 Lemi 的 Signal）
    @_optimize(none)
    deinit {}
    func on(_ owner: AnyObject, _ fn: @escaping (T) -> Void) {
        subs.removeAll { $0.weak.o == nil }
        subs.append((Weak(o: owner), fn))
    }
    func emit(_ v: T) {
        subs.removeAll { $0.weak.o == nil }
        for s in subs { s.fn(v) }
    }
}

/// 全局状态：本机控制通道、握手结果、事件流、「管理服务器」模式、侧栏与菜单栏要用的汇总数据。
final class AppState {
    static let shared = AppState()

    var dataDir = DaemonPaths.dataDir()
    var corePath = DaemonPaths.corePath()
    private(set) var local: LemuniClient
    /// 「管理服务器」模式下当前管理的远程服务器（spec §11）。
    private(set) var managing: JSON?
    var hello: Hello?
    var info: JSON = .null
    var connected = false
    /// 握手结果要求重启守护进程（版本不同但兼容）：横条提示。
    var needsRestart = false
    /// 守护进程发现的客户端新版本（update.available 事件或 /client/update），主窗口顶部横条提示；用户点过「查看」后不再提示同一版本。
    var updateVersion: String?
    private var updateSeen: String?
    var rootEntries: [JSON] = []
    var running: [String: JSON] = [:]
    var server: JSON = .null
    var mounts: [JSON] = []
    var fpRoots: [JSON] = []
    var drivers: [JSON] = []
    let uploads = UploadManager()

    /// 事件（类型, 数据），主线程。
    let events = Signal<(String, JSON)>()
    /// 连接状态、管理模式、存储列表等汇总数据变化。
    let changed = Signal<Void>()

    private var stream: EventStream?

    private init() {
        local = LemuniClient(socketPath: DaemonPaths.socketPath(dataDir: dataDir), userAgent: "LemuniDrive-macOS/\(App.version)")
    }

    func use(dataDir: String) {
        self.dataDir = dataDir
        local = LemuniClient(socketPath: DaemonPaths.socketPath(dataDir: dataDir), userAgent: "LemuniDrive-macOS/\(App.version)")
    }

    var socketPath: String { local.socketPath }

    /// 守护进程另外监听的 socket：默认没有（File Provider 扩展直接连数据目录里的 daemon.sock，docs/desktop.md §9.2）；
    /// 只在开发时用 LEMUNI_EXTRA_SOCKET 指定。自测不加。
    var extraSockets: [String] {
        if App.selftest { return [] }
        return DaemonPaths.extraSocketOverride().map { [$0] } ?? []
    }

    /// 当前页面数据的来源：本机，或经 /remotes/{id}/proxy 转发的服务器。
    var api: LemuniClient {
        if let m = managing { return local.proxied(remote: m["id"].int64) }
        return local
    }

    var isManaging: Bool { managing != nil }

    func manage(_ remote: JSON?) {
        managing = remote
        changed.emit(())
    }

    func has(_ feature: String) -> Bool {
        guard let h = hello else { return true }
        return h.features.isEmpty || h.features.contains(feature)
    }

    /// 当前身份是否管理员（本机所有者一律是）。
    var isAdmin: Bool { info["user"]["is_admin"].bool || info["local_owner"].bool }
    var isLocalOwner: Bool { !isManaging && info["local_owner"].bool }

    // MARK: 事件流

    func startEvents() {
        stream?.stop()
        let s = EventStream(client: local, onEvent: { type, data in
            DispatchQueue.main.async { MainActor.assumeIsolated { AppState.shared.dispatch(type, data) } }
        }, onState: { up in
            DispatchQueue.main.async { MainActor.assumeIsolated { AppState.shared.setConnected(up) } }
        })
        stream = s
        s.start()
    }

    func stopEvents() {
        stream?.stop()
        stream = nil
    }

    private func setConnected(_ up: Bool) {
        let was = connected
        connected = up
        if up && !was {
            // 重连成功后全量刷新（desktop.md §3「断线」）
            Task { await refreshSummary() }
            App.main?.reloadCurrent()
        }
        if up != was { changed.emit(()) }
    }

    private func dispatch(_ type: String, _ data: JSON) {
        switch type {
        case "task.progress":
            let id = data["id"].str
            // 刚结束的任务：旧版守护进程的最后一条进度可能晚于 task.done 到达，忽略，否则浮层留下一条不动的条目
            if let at = finishedTasks[id], Date().timeIntervalSince(at) < 5 { return }
            let known = running[id] != nil && !(running[id]?["spec"].isNull ?? true)
            var t = running[id] ?? ["id": JSON(id)]
            for (k, v) in data.object { t[k] = v }
            running[id] = t
            // 进度事件只带数字，没有任务类型与源 / 目标：补取任务详情，标题才显示得出来
            if !known && data["spec"].isNull { Task { await fillTask(id) } }
        case "task.done":
            let id = data["id"].str
            running[id] = nil
            if finishedTasks.count > 500 { finishedTasks.removeAll() }
            finishedTasks[id] = Date()
            Task { await refreshRunning() }
        case "storage.status", "fs.changed":
            if type == "storage.status" || data["path"].str.split(separator: "/").count <= 1 {
                Task { await refreshRoot() }
            }
        case "mount.status":
            Task { await refreshMounts() }
        case "server.status":
            Task { await refreshServer() }
        case "fp.changed":
            FileProviderDomains.signal(domainID: data["domain_id"].str)
        case "update.available":
            if data["available"].bool, !data["latest"].str.isEmpty, updateSeen != data["latest"].str, managing == nil {
                updateVersion = data["latest"].str
                changed.emit(())
            }
        default: break
        }
        events.emit((type, data))
        if type.hasPrefix("task.") || type == "storage.status" || type == "mount.status" || type == "server.status" { changed.emit(()) }
    }

    // MARK: 客户端更新

    /// 记下 /client/update 的结果（有可以安装的新版本时横条提示）。
    func noteUpdate(_ u: JSON) {
        let v = (u["available"].bool && u["can_install"].bool) ? u["latest"].str : ""
        let next: String? = (v.isEmpty || v == updateSeen || managing != nil) ? nil : v
        if next != updateVersion {
            updateVersion = next
            changed.emit(())
        }
    }

    /// 用户已经看过这个版本的提示。
    func dismissUpdate() {
        updateSeen = updateVersion
        updateVersion = nil
        changed.emit(())
    }

    func refreshUpdate() async {
        if let u = try? await local.get("/client/update") { noteUpdate(u) }
    }

    // MARK: 汇总数据（侧栏、菜单栏）

    func refreshSummary() async {
        async let a: Void = refreshRoot()
        async let b: Void = refreshRunning()
        async let c: Void = refreshServer()
        async let d: Void = refreshMounts()
        _ = await (a, b, c, d)
        if let i = try? await api.get("/info") { info = i }
        if drivers.isEmpty { await loadDrivers() }
        changed.emit(())
    }

    func refreshRoot() async {
        if let r = try? await api.get("/fs/list", ["path": "/"]) {
            rootEntries = r.items
            changed.emit(())
        }
    }

    /// 进度事件里新出现的任务：取完整详情（类型、源、目标）合进 running。
    private func fillTask(_ id: String) async {
        guard let full = try? await local.get("/tasks/\(id)") else { return }
        guard var t = running[id] else { return }
        if full["state"].str != "running" && full["state"].str != "queued" {
            running[id] = nil
            changed.emit(())
            return
        }
        for (k, v) in full.object where t[k].isNull { t[k] = v }
        running[id] = t
        changed.emit(())
    }

    /// 刚结束的任务与结束时间（挡住 5 秒内晚到的进度事件；重试沿用同一 ID，所以只挡一小段时间）。
    private var finishedTasks: [String: Date] = [:]

    func refreshRunning() async {
        guard let r = try? await local.get("/tasks", ["limit": "200"]) else { return }
        var m: [String: JSON] = [:]
        for t in r.items where t["state"].str == "running" || t["state"].str == "queued" { m[t["id"].str] = t }
        running = m
        changed.emit(())
    }

    func refreshServer() async {
        if let s = try? await local.get("/server") { server = s; changed.emit(()) }
    }

    func refreshMounts() async {
        if let m = try? await local.get("/mounts") { mounts = m.items; changed.emit(()) }
    }

    // MARK: 链接能力（spec §8.5）

    /// 远程服务器下的存储（"服务器名/存储名"）→ 远程那边的驱动 ID：列远程服务器目录或 stat 时记下。
    private var remoteDrivers: [String: String] = [:]
    private var remotePending: Set<String> = []

    /// 记下一页条目里远程服务器下存储的驱动（列 /<服务器> 时条目带 driver）。
    func noteStorages(_ list: [JSON]) {
        for e in list where e["kind"].str == "storage" && e["storage"].str.contains("/") && !e["driver"].str.isEmpty {
            remoteDrivers[e["storage"].str] = e["driver"].str
        }
    }

    /// 统一路径所属存储名：本机存储为第一段；远程服务器下为「服务器名/存储名」。
    func storageKey(forPath path: String) -> String {
        let c = Paths.components(path)
        guard let first = c.first else { return "" }
        if rootEntries.contains(where: { $0["name"].str == first && $0["kind"].str == "remote" }), c.count >= 2 { return first + "/" + c[1] }
        return first
    }

    /// 存储的驱动 ID；远程服务器下的存储不知道时去 stat 一次（结果到了下次打开菜单就有）。
    func driverID(forStorage name: String) -> String? {
        if let r = rootEntries.first(where: { $0["kind"].str == "storage" && $0["name"].str == name }) { return r["driver"].str }
        if let d = remoteDrivers[name] { return d }
        if name.contains("/"), !remotePending.contains(name) {
            remotePending.insert(name)
            let client = api
            Task {
                if let e = try? await client.get("/fs/stat", ["path": "/" + name]), !e["driver"].str.isEmpty { self.remoteDrivers[name] = e["driver"].str }
                self.remotePending.remove(name)
            }
        }
        return nil
    }

    /// 条目所属存储的链接能力；驱动表没有 links 声明（旧版内核）时为 nil（保持原来「分享…」总显示的行为）。
    func linkCaps(for entry: JSON) -> Set<String>? {
        guard LinkCap.declared(in: drivers) else { return nil }
        let name = entry["storage"].string.flatMap { $0.isEmpty ? nil : $0 } ?? storageKey(forPath: entry["path"].str)
        guard let d = driverID(forStorage: name) else { return [] }
        return LinkCap.caps(driver: d, drivers: drivers) ?? []
    }

    /// 是否有声明了原生分享的本机存储（「我的分享」入口；GET /shares 只遍历本机存储）。
    var hasShareStorage: Bool {
        guard LinkCap.declared(in: drivers) else { return false }
        return rootEntries.contains { $0["kind"].str == "storage" && (LinkCap.caps(driver: $0["driver"].str, drivers: drivers) ?? []).contains(LinkCap.share) }
    }

    /// 需要重新登录的存储数量（菜单栏状态行）。
    var authExpiredCount: Int {
        rootEntries.filter { ["auth_expired", "needs_login"].contains($0["status"].str) }.count
    }
}
