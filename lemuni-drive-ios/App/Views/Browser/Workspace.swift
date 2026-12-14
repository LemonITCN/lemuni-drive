import LemuniDriveKit
import LemuniDriveUI
import SwiftUI

// 主界面（docs/design.md §2、§4）。
// iPad：侧栏（存储卡片、活动、身份与设置）+ 一个或两个浏览窗格（⌘\ 左右分屏）+ 右下角传输浮层；
//       每个窗口（多窗口场景）各自记住两个窗格的位置、是否分屏与焦点。
// iPhone：标签栏（文件、传输、回收站、设置）；「文件」先列存储卡片，点进去回到该存储上次的目录。不做标签与分屏。

/// 侧栏「活动」分组的页面。
enum ActivityPage: String {
    case transfers, trash, shares

    var title: String {
        switch self {
        case .transfers: return Section.transfers.title
        case .trash: return Section.trash.title
        case .shares: return Section.shares.title
        }
    }
}

/// iPad 的一个窗口。
struct RegularRoot: View {
    var start: String = ""
    @EnvironmentObject var model: AppModel
    @ObservedObject private var appearance = AppearanceStore.shared
    @SceneStorage("ws.left") private var leftDir = ""
    @SceneStorage("ws.right") private var rightDir = ""
    @SceneStorage("ws.split") private var split = false
    @SceneStorage("ws.focusRight") private var focusRight = false
    @SceneStorage("ws.sidebar") private var sidebarShown = true
    @State private var activity: ActivityPage?
    @StateObject private var left = PaneModel(start: "")
    @StateObject private var right = PaneModel(start: "")
    @State private var restored = false
    @State private var settings: SettingsTarget?
    @State private var storageSheets = StorageSheets.State()

    struct SettingsTarget: Identifiable {
        let id = UUID()
        let section: Section?
    }

    private var focused: PaneModel { split && focusRight ? right : left }

    var body: some View {
        GeometryReader { g in
            let wide = g.size.width >= 900
            ZStack(alignment: .leading) {
                HStack(spacing: 0) {
                    if wide && sidebarShown {
                        sidebar.frame(width: CGFloat(Tokens.sidebarWidth))
                        Divider()
                    }
                    main(width: g.size.width)
                }
                // 竖屏 / 窄窗口：侧栏浮在上面，点外面收起
                if !wide && sidebarShown {
                    Color.black.opacity(0.25).ignoresSafeArea().onTapGesture { sidebarShown = false }
                    sidebar.frame(width: CGFloat(Tokens.sidebarWidth)).shadow(radius: 20).transition(.move(edge: .leading))
                }
            }
            .animation(.easeOut(duration: 0.2), value: sidebarShown)
            .onAppear {
                isWide = wide
                if !wide && !restored { sidebarShown = false }
            }
            .onChange(of: wide) { isWide = $0 }
        }
        .onAppear(perform: restore)
        .onChange(of: left.dir) { leftDir = $0 }
        .onChange(of: right.dir) { rightDir = $0 }
        .onChange(of: model.roots) { _ in ensureLocation() }
        .focusedSceneValue(\.paneCommands, paneCommands)
        .background(SceneTitle(title: activity.map(\.title) ?? focused.windowTitle))
        .onReceive(NotificationCenter.default.publisher(for: AppCommand.notification)) { n in
            if (n.object as? String) == AppCommand.settings.rawValue { settings = SettingsTarget(section: nil) }
            if (n.object as? String) == AppCommand.toggleSidebar.rawValue { sidebarShown.toggle() }
        }
        .sheet(item: $settings) { t in SettingsSheet(initial: t.section) }
        .modifier(StorageSheets(state: $storageSheets))
    }

    // MARK: 侧栏

    private var sidebar: some View {
        SidebarContent(
            storages: model.storageCards,
            selectedStorage: activity == nil ? focused.storageName : nil,
            activities: [
                SidebarActivity(id: ActivityPage.transfers.rawValue, symbol: "arrow.up.arrow.down", title: Section.transfers.title,
                                badge: model.activeTaskCount > 0 ? "\(model.activeTaskCount)" : nil),
                SidebarActivity(id: ActivityPage.trash.rawValue, symbol: "trash", title: Section.trash.title),
            ] + (model.hasShareStorage ? [SidebarActivity(id: ActivityPage.shares.rawValue, symbol: "link", title: Section.shares.title)] : []),
            selectedActivity: activity?.rawValue,
            identity: L("本机所有者", "Device owner"),
            loading: model.roots.isEmpty,
            onStorage: { s in
                activity = nil
                focused.openStorage(s.name)
                if !isWide { sidebarShown = false }
            },
            onAdd: { storageSheets.adding = true },
            onActivity: { a in activity = ActivityPage(rawValue: a.id) },
            onSettings: { settings = SettingsTarget(section: nil) },
            decorate: { s, v in
                AnyView(v.contextMenu {
                    if split {
                        Button { left.openStorage(s.name); activity = nil } label: { Label(L("在左侧打开", "Open on the Left"), systemImage: "rectangle.lefthalf.filled") }
                        Button { right.openStorage(s.name); activity = nil } label: { Label(L("在右侧打开", "Open on the Right"), systemImage: "rectangle.righthalf.filled") }
                    }
                    OpenWindowButton(path: BrowseStores.shared.lastLocations.last(storage: s.name))
                    Divider()
                    StorageSheets.menu(for: s, state: $storageSheets, manage: { settings = SettingsTarget(section: $0) })
                })
            }
        )
    }

    @State private var isWide = true

    // MARK: 主区

    @ViewBuilder private func main(width: CGFloat) -> some View {
        ZStack(alignment: .bottomTrailing) {
            if let a = activity {
                NavigationStack {
                    Group {
                        switch a {
                        case .transfers: TransfersView()
                        case .trash: TrashView()
                        case .shares: MySharesPage()
                        }
                    }
                    .toolbar {
                        ToolbarItem(placement: .navigationBarLeading) {
                            Button { sidebarShown.toggle() } label: { Image(systemName: "sidebar.left") }
                                .accessibilityLabel(L("侧栏", "Sidebar"))
                        }
                    }
                }
            } else if !focused.hasLocation && model.roots.isEmpty {
                EmptyStateView(symbol: "externaldrive.badge.plus", title: L("还没有存储", "No storage yet"),
                               detail: L("添加网盘、对象存储、WebDAV / SFTP / SMB 等存储后，就能在这里浏览。", "Add a cloud drive, object storage, WebDAV, SFTP, SMB and more to browse it here."),
                               action: (L("添加存储", "Add Storage"), { storageSheets.adding = true }))
            } else {
                HStack(spacing: 0) {
                    paneView(left, isRight: false)
                    if split {
                        Divider()
                        paneView(right, isRight: true)
                    }
                }
            }
            if activity != .transfers && model.activeTaskCount > 0 {
                TransferFloat(count: model.activeTaskCount, fraction: model.overallFraction) { activity = .transfers }
                    .padding(16)
            }
        }
    }

    private func paneView(_ p: PaneModel, isRight: Bool) -> some View {
        BrowserPane(pane: p, focused: activity == nil && (!split || focusRight == isRight), split: split, compact: false,
                    onFocus: { if split { focusRight = isRight } },
                    onToggleSplit: toggleSplit,
                    onToggleSidebar: isRight ? nil : { sidebarShown.toggle() },
                    openInOther: split ? { path in (isRight ? left : right).go(path) } : nil)
    }

    private var paneCommands: PaneCommands {
        let p = focused
        return PaneCommands(setMode: { p.setMode($0) }, bigger: { p.bigger() }, smaller: { p.smaller() },
                            back: { p.back() }, forward: { p.forward() }, up: { p.up() }, refresh: { p.load(background: true) },
                            newFolder: { AppCommand.newFolder.post() }, upload: { AppCommand.upload.post() },
                            copyPath: { FilePasteboard.copyPaths(p.selectedEntries.isEmpty ? [["path": JSON(p.dir)]] : p.selectedEntries) },
                            toggleSplit: toggleSplit)
    }

    private func toggleSplit() {
        if split {
            // 关闭分屏：保留有焦点的那一侧
            if focusRight { left.go(right.dir) }
            split = false
            focusRight = false
        } else {
            // 打开分屏：右侧打开当前位置的副本（或上次右侧的位置）
            if !right.hasLocation { right.go(left.dir) }
            split = true
            focusRight = true
        }
    }

    private func restore() {
        guard !restored else { return }
        restored = true
        let l = !start.isEmpty ? start : leftDir
        if !l.isEmpty { left.go(l) }
        if !rightDir.isEmpty { right.go(rightDir) }
        ensureLocation()
    }

    /// 没有位置（第一次打开）或位置所在的存储已经不在了：打开第一个存储上次的目录。
    private func ensureLocation() {
        let names = Set(model.roots.map { $0["name"].str })
        guard !names.isEmpty else { return }
        if !left.hasLocation || !names.contains(left.storageName), let first = model.roots.first {
            left.openStorage(first["name"].str)
        }
        if split && (!right.hasLocation || !names.contains(right.storageName)) { right.go(left.dir) }
    }
}

/// 「在新窗口中打开」（iPad 多窗口）。
struct OpenWindowButton: View {
    let path: String
    @Environment(\.openWindow) private var openWindow
    @Environment(\.supportsMultipleWindows) private var multi

    var body: some View {
        if multi {
            Button { openWindow(value: path) } label: { Label(L("在新窗口中打开", "Open in New Window"), systemImage: "macwindow.badge.plus") }
        }
    }
}

/// 窗口标题（iPad 多窗口切换时显示「存储名 · 当前目录名」）。
struct SceneTitle: UIViewRepresentable {
    let title: String
    func makeUIView(context: Context) -> UIView {
        let v = UIView()
        v.isUserInteractionEnabled = false
        return v
    }
    func updateUIView(_ v: UIView, context: Context) {
        let t = title
        DispatchQueue.main.async { v.window?.windowScene?.title = t }
    }
}

// MARK: - 存储卡片的菜单与面板（添加、编辑、重新登录）

struct StorageSheets: ViewModifier {
    struct State {
        var adding = false
        var editing: JSON?
        var relogin: JSON?
    }

    @Binding var state: State
    @EnvironmentObject var model: AppModel
    @ObservedObject private var catalog = DriverCatalog.shared

    func body(content: Content) -> some View {
        content
            .sheet(isPresented: $state.adding) {
                NavigationStack { DriverPicker { state.adding = false; Task { await model.refreshRoot(); await model.refreshStorageMeta() } } }
            }
            .sheet(item: Binding(get: { state.editing.map { IdentifiedStorage(json: $0) } }, set: { state.editing = $0?.json })) { s in
                NavigationStack {
                    if let d = catalog.driver(s.json["driver"].str) {
                        StorageEditor(driver: d, storage: s.json) { state.editing = nil; Task { await model.refreshRoot() } }
                    } else {
                        ProgressView().task { await catalog.load() }
                    }
                }
            }
            .sheet(item: Binding(get: { state.relogin.map { IdentifiedStorage(json: $0) } }, set: { state.relogin = $0?.json })) { s in
                NavigationStack {
                    LoginFlowView(storageID: s.json["id"].int64, driverID: nil, config: nil) { _, _ in
                        state.relogin = nil
                        Task { await model.refreshRoot(); await model.refreshStorageMeta() }
                    }
                }
            }
    }

    /// 存储卡片的长按菜单：重新登录 / 编辑 / 在设置中管理。
    @MainActor @ViewBuilder
    static func menu(for s: StorageCardData, state: Binding<State>, manage: @escaping (Section) -> Void) -> some View {
        if s.isRemote {
            Button { manage(.remotes) } label: { Label(L("在设置中管理", "Manage in Settings"), systemImage: "gearshape") }
        } else {
            Button {
                Task {
                    if let r = try? await AppModel.shared.client.get("/storages"),
                       let st = r.items.first(where: { $0["name"].str == s.name && $0["remote_id"].int64 == 0 }) {
                        await DriverCatalog.shared.load()
                        let d = DriverCatalog.shared.driver(st["driver"].str)
                        if StorageStatus.needsLogin(s.status), let d, !d["auth"]["modes"].array.isEmpty {
                            state.wrappedValue.relogin = st
                        } else {
                            state.wrappedValue.editing = st
                        }
                    }
                }
            } label: {
                if StorageStatus.needsLogin(s.status) {
                    Label(L("重新登录", "Sign In Again"), systemImage: "person.badge.key")
                } else {
                    Label(L("编辑", "Edit"), systemImage: "pencil")
                }
            }
            Button { manage(.storages) } label: { Label(L("在设置中管理", "Manage in Settings"), systemImage: "gearshape") }
        }
    }
}

// MARK: - iPhone

/// 手机：标签栏（文件、传输、回收站、设置）。
struct CompactRoot: View {
    @EnvironmentObject var model: AppModel
    @State private var tab: Section = .files

    var body: some View {
        TabView(selection: $tab) {
            PhoneFiles()
                .tabItem { Label(Section.files.title, systemImage: "folder") }
                .tag(Section.files)
            NavigationStack { TransfersView() }
                .tabItem { Label(Section.transfers.title, systemImage: "arrow.up.arrow.down") }
                .badge(model.activeTaskCount)
                .tag(Section.transfers)
            NavigationStack { TrashView() }
                .tabItem { Label(Section.trash.title, systemImage: "trash") }
                .tag(Section.trash)
            NavigationStack { SettingsHome(showsShares: true) }
                .tabItem { Label(L("设置", "Settings"), systemImage: "gearshape") }
                .badge(model.needsLoginCount > 0 ? "!" : nil)
                .tag(Section.general)
        }
        .onReceive(NotificationCenter.default.publisher(for: .lemuniShowTransfers)) { _ in tab = .transfers }
    }
}

/// 手机「文件」：存储卡片列表 → 点进去回到该存储上次的目录（切到别的标签再回来，位置不变）。
struct PhoneFiles: View {
    @EnvironmentObject var model: AppModel
    @SceneStorage("phone.storage") private var opened = ""
    @State private var path: [String] = []
    @State private var sheets = StorageSheets.State()
    @Environment(\.openShare) private var openShare

    var body: some View {
        NavigationStack(path: $path) {
            SidebarContent(storages: model.storageCards, selectedStorage: nil, activities: [], selectedActivity: nil,
                           identity: L("本机所有者", "Device owner"), loading: model.roots.isEmpty, footer: false,
                           onStorage: { s in path = [s.name] }, onAdd: { sheets.adding = true },
                           onActivity: { _ in }, onSettings: { AppCommand.settings.post() },
                           decorate: { s, v in AnyView(v.contextMenu { StorageSheets.menu(for: s, state: $sheets, manage: { _ in }) }) })
                .navigationTitle(L("存储", "Storage"))
                .refreshable { await model.refreshRoot(); await model.refreshStorageMeta() }
                .navigationDestination(for: String.self) { name in PhoneBrowser(storage: name) }
                .toolbar {
                    ToolbarItemGroup(placement: .primaryAction) {
                        Button { openShare?() } label: { Label(L("打开分享链接", "Open Share Link"), systemImage: "link.badge.plus") }
                        Button { sheets.adding = true } label: { Label(L("添加存储", "Add Storage"), systemImage: "plus") }
                    }
                }
        }
        .onChange(of: path) { opened = $0.last ?? "" }
        .onAppear { if path.isEmpty && !opened.isEmpty { path = [opened] } }
        .modifier(StorageSheets(state: $sheets))
    }
}

struct PhoneBrowser: View {
    let storage: String
    @StateObject private var pane: PaneModel

    init(storage: String) {
        self.storage = storage
        _pane = StateObject(wrappedValue: PaneModel(start: BrowseStores.shared.lastLocations.last(storage: storage)))
    }

    var body: some View {
        BrowserPane(pane: pane, compact: true)
            .navigationTitle(storage)
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItemGroup(placement: .navigationBarTrailing) {
                    if pane.history.parent != nil {
                        Button { pane.up() } label: { Image(systemName: "arrow.up") }
                            .accessibilityLabel(L("上一级", "Enclosing Folder"))
                    }
                }
            }
    }
}
