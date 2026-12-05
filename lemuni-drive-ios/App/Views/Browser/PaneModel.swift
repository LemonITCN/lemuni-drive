import Combine
import Foundation
import LemuniDriveKit
import LemuniDriveUI
import SwiftUI

/// 一个浏览窗格的状态（docs/design.md §3、§4、§6）：位置与前进后退历史、目录内容（缓存先显后刷）、
/// 本目录的视图 / 排序 / 卡片大小、列表列、搜索、选择。每个窗格独立；iPad 分屏时有两个。
@MainActor
final class PaneModel: ObservableObject {
    @Published private(set) var history: NavHistory
    @Published private(set) var entries: [JSON] = []
    @Published private(set) var cursor: String?
    @Published private(set) var phase: LoadPhase = .idle
    @Published var prefs: ViewPrefs
    @Published var layout: ColumnLayout
    @Published var query = ""
    @Published private(set) var searchResults: [JSON]?
    @Published private(set) var searching = false
    @Published var selection: Set<String> = []
    @Published var selecting = false
    @Published private(set) var quota: JSON = .null

    private var loadTask: Task<Void, Never>?
    private var slowTask: Task<Void, Never>?
    private var generation = 0
    private var cancellables: Set<AnyCancellable> = []

    private var model: AppModel { AppModel.shared }
    private var stores: BrowseStores { BrowseStores.shared }

    init(start: String) {
        let s = start.isEmpty ? "/" : start
        history = NavHistory(s)
        prefs = BrowseStores.shared.prefs(for: s)
        layout = BrowseStores.shared.layout("files")
        layout = stores.layout(layoutKind)
        NotificationCenter.default.publisher(for: .lemuniFSChanged)
            .receive(on: RunLoop.main)
            .sink { [weak self] n in
                guard let self else { return }
                let p = n.userInfo?["path"] as? String ?? "/"
                if p == self.dir || (p == "/" && Paths.components(self.dir).count <= 1) { self.load(background: true) }
            }
            .store(in: &cancellables)
        // 外观里的「显示隐藏文件 / 扩展名」变了要重画
        AppearanceStore.shared.objectWillChange.sink { [weak self] in self?.objectWillChange.send() }.store(in: &cancellables)
    }

    var dir: String { history.current }
    var storageName: String { Paths.components(dir).first ?? "" }
    var storageRoot: JSON? { model.roots.first { $0["name"].str == storageName } }
    var driver: String { storageRoot?["driver"].str ?? "" }
    var isBucketList: Bool { StorageKinds.isBucketList(dir: dir, driver: driver) && searchResults == nil }
    var hasLocation: Bool { !storageName.isEmpty }
    private var layoutKind: String { searchResults != nil ? "search" : (isBucketList ? "buckets" : "files") }

    var title: String {
        dir == "/" ? L("存储", "Storage") : Paths.base(dir)
    }

    /// 标签 / 窗口标题：「存储名 · 当前目录名」。
    var windowTitle: String {
        let c = Paths.components(dir)
        if c.count <= 1 { return c.first ?? "LemuniDrive" }
        return "\(c[0]) · \(c.last!)"
    }

    // MARK: 显示

    var shown: [JSON] {
        let a = AppearanceStore.shared.prefs
        let base = searchResults ?? entries
        return EntryListing.arrange(base, sort: prefs.sort, ascending: prefs.ascending, showHidden: a.showHidden)
    }

    var shownVMs: [EntryVM] {
        let ext = AppearanceStore.shared.prefs.showExtensions
        let buckets = isBucketList
        return shown.map { EntryVM($0, showExtensions: ext, isBucket: buckets && $0["is_dir"].bool) }
    }

    func display(focused: Bool, split: Bool?, compact: Bool, cutPaths: Set<String>) -> PaneDisplay {
        var foot = ""
        if !quota.isNull && searchResults == nil {
            let used = quota["used"].int64, total = quota["total"].int64
            if total > 0 { foot = L("已用 \(Fmt.bytes(used))，共 \(Fmt.bytes(total))", "\(Fmt.bytes(used)) of \(Fmt.bytes(total)) used") }
            else if used > 0 { foot = L("已用 \(Fmt.bytes(used))", "\(Fmt.bytes(used)) used") }
        }
        if let r = searchResults {
            foot = L("找到 \(r.count) 项", r.count == 1 ? "1 result" : "\(r.count) results")
        }
        return PaneDisplay(crumbs: Crumb.of(dir), dirTitle: title, canBack: history.canBack, canForward: history.canForward,
                           canUp: history.parent != nil, prefs: prefs, items: shownVMs, phase: phase, selection: selection,
                           selecting: selecting, cutPaths: cutPaths, layout: layout, buckets: isBucketList, searching: searching,
                           focused: focused, split: split, footnote: foot, compact: compact)
    }

    // MARK: 导航

    func go(_ target: String) {
        guard target != dir else { load(background: true); return }
        history.go(target)
        moved()
    }

    func back() { if history.goBack() != nil { moved() } }
    func forward() { if history.goForward() != nil { moved() } }
    func up() { if let p = history.parent { go(p) } }

    /// 打开某个存储：回到它上次的目录（按存储记住），不是根目录。
    func openStorage(_ name: String) {
        go(stores.lastLocations.last(storage: name))
    }

    private func moved() {
        selection = []
        selecting = false
        query = ""
        searchResults = nil
        prefs = stores.prefs(for: dir)
        layout = stores.layout(layoutKind)
        if hasLocation { stores.lastLocations.remember(dir) }
        load(background: false)
    }

    /// 窗格出现时：第一次读取。
    func start() {
        if hasLocation { stores.lastLocations.remember(dir) }
        if entries.isEmpty && phase == .idle { load(background: false) }
    }

    // MARK: 偏好

    func setMode(_ m: ViewMode) { prefs.mode = m; savePrefs() }

    func setSort(_ k: SortKey) {
        if prefs.sort == k { prefs.ascending.toggle() } else { prefs.sort = k; prefs.ascending = k == .name || k == .kind }
        savePrefs()
    }

    func setCardSize(_ v: Double, commit: Bool) {
        prefs.cardSize = CardSize.clamp(v)
        if commit { savePrefs() }
    }

    func bigger() { setCardSize(CardSize.bigger(prefs.cardSize), commit: true) }
    func smaller() { setCardSize(CardSize.smaller(prefs.cardSize), commit: true) }

    func setLayout(_ l: ColumnLayout) {
        layout = l
        stores.setLayout(l, kind: layoutKind)
    }

    private func savePrefs() { if hasLocation { stores.viewPrefs.set(prefs, for: dir) } }

    // MARK: 读取

    /// 读目录：缓存过的先立即显示，同时后台刷新；没缓存时骨架，超过 10 秒提示网盘慢。
    func load(background: Bool) {
        guard hasLocation else { entries = []; phase = .idle; return }
        loadTask?.cancel()
        slowTask?.cancel()
        generation += 1
        let gen = generation
        let target = dir
        if !background || entries.isEmpty {
            if let c = stores.cache.get(target) {
                entries = c.items
                cursor = c.cursor
                phase = .refreshing
            } else {
                entries = []
                cursor = nil
                quota = .null
                phase = .skeleton(slow: false)
                slowTask = Task { [weak self] in
                    try? await Task.sleep(nanoseconds: UInt64(LoadPhase.slowAfter * 1_000_000_000))
                    guard let self, !Task.isCancelled, gen == self.generation, case .skeleton = self.phase else { return }
                    self.phase = .skeleton(slow: true)
                }
            }
        } else {
            phase = .refreshing
        }
        let client = model.client
        loadTask = Task { [weak self] in
            do {
                let r = try await client.get("/fs/list", ["path": target, "limit": "500"], timeout: 90)
                guard let self, gen == self.generation else { return }
                let next = r["next_cursor"].str
                self.entries = r.items
                self.cursor = next.isEmpty ? nil : next
                self.phase = .idle
                self.slowTask?.cancel()
                self.stores.cache.put(target, items: r.items, cursor: self.cursor)
                self.pruneSelection()
                if Paths.components(target).count >= 1, !StorageKinds.isBucketList(dir: target, driver: self.driver) {
                    let q = (try? await client.get("/quota", ["path": target], timeout: 20)) ?? .null
                    if gen == self.generation { self.quota = q }
                }
            } catch {
                guard let self, gen == self.generation else { return }
                self.slowTask?.cancel()
                if (error as? ChannelError) == .cancelled || error is CancellationError {
                    if case .skeleton = self.phase { self.phase = .failed(L("已取消读取", "Cancelled")) } else { self.phase = .idle }
                    return
                }
                self.phase = .failed(errorText(error))
            }
        }
    }

    /// 取消正在进行的读取（超过 10 秒时的「取消」）。
    func cancelLoad() {
        loadTask?.cancel()
        slowTask?.cancel()
    }

    /// 列表到底时读下一页。
    func loadMore() {
        guard let c = cursor, searchResults == nil, phase == .idle else { return }
        let gen = generation
        let target = dir
        let client = model.client
        phase = .refreshing
        Task { [weak self] in
            defer { if let self, gen == self.generation, self.phase == .refreshing { self.phase = .idle } }
            guard let r = try? await client.get("/fs/list", ["path": target, "limit": "500", "cursor": c], timeout: 90) else { return }
            guard let self, gen == self.generation else { return }
            self.entries += r.items
            let next = r["next_cursor"].str
            self.cursor = next.isEmpty ? nil : next
            self.stores.cache.put(target, items: self.entries, cursor: self.cursor)
        }
    }

    func search() {
        let q = query.trimmingCharacters(in: .whitespaces)
        guard !q.isEmpty else {
            searchResults = nil
            layout = stores.layout(layoutKind)
            return
        }
        searching = true
        let target = dir
        let client = model.client
        Task { [weak self] in
            defer { self?.searching = false }
            do {
                let pattern = q.contains("*") || q.contains("?") ? q : "*\(q)*"
                let r = try await client.get("/fs/find", ["path": target, "name": pattern, "limit": "500"], timeout: 120)
                guard let self, self.dir == target else { return }
                self.searchResults = r.items
                self.layout = self.stores.layout(self.layoutKind)
            } catch { self?.model.fail(error) }
        }
    }

    // MARK: 选择

    func toggle(_ path: String) {
        if selection.contains(path) { selection.remove(path) } else { selection.insert(path) }
    }

    func selectAll() {
        selecting = true
        selection = Set(shown.map { $0["path"].str })
    }

    var selectedEntries: [JSON] { shown.filter { selection.contains($0["path"].str) } }

    private func pruneSelection() {
        let all = Set(shown.map { $0["path"].str })
        selection = selection.intersection(all)
    }
}
