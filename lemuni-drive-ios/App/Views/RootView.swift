import LemuniDriveKit
import SwiftUI

/// 页面。主界面只用来「用」存储（文件、传输、回收站）；「管」存储的功能都收进设置（docs/desktop.md §6.1，手机端同理）。
/// 手机上不提供挂载、定时任务、账号与审计。
enum Section: String, CaseIterable, Identifiable, Hashable {
    case files, transfers, trash
    // 设置里的分页
    case general, storages, remotes, server, tokens, advanced, about

    var id: String { rawValue }

    /// 主界面的页面（⌘1～⌘3）。
    static let mainOrder: [Section] = [.files, .transfers, .trash]
    /// 设置里的分页，顺序同桌面端设置窗口（docs/desktop.md §6.1）。
    static let settingsOrder: [Section] = [.general, .storages, .remotes, .server, .tokens, .advanced, .about]

    var title: String {
        switch self {
        case .files: return L("文件", "Files")
        case .transfers: return L("传输", "Transfers")
        case .trash: return L("回收站", "Trash")
        case .general: return L("通用", "General")
        case .storages: return L("存储", "Storage")
        case .remotes: return L("远程服务器", "Servers")
        case .server: return L("对外服务", "Web Access")
        case .tokens: return L("MCP 令牌与 AI 接入", "MCP Tokens & AI")
        case .advanced: return L("高级", "Advanced")
        case .about: return L("关于", "About")
        }
    }

    var symbol: String {
        switch self {
        case .files: return "folder"
        case .transfers: return "arrow.up.arrow.down"
        case .trash: return "trash"
        case .general: return "gearshape"
        case .storages: return "externaldrive"
        case .remotes: return "server.rack"
        case .server: return "globe"
        case .tokens: return "key"
        case .advanced: return "slider.horizontal.3"
        case .about: return "info.circle"
        }
    }
}

struct RootView: View {
    @EnvironmentObject var model: AppModel
    @Environment(\.horizontalSizeClass) private var hsize

    var body: some View {
        Group {
            if model.booted {
                if hsize == .compact { CompactRoot() } else { RegularRoot() }
            } else {
                BootView()
            }
        }
        .overlay(alignment: .top) {
            if let t = model.toast {
                ToastView(toast: t)
                    .transition(.move(edge: .top).combined(with: .opacity))
                    .onTapGesture { model.toast = nil }
            }
        }
        .animation(.spring(duration: 0.3), value: model.toast)
    }
}

/// 启动中 / 启动失败。
struct BootView: View {
    @EnvironmentObject var model: AppModel

    var body: some View {
        VStack(spacing: 14) {
            Image(systemName: "externaldrive.connected.to.line.below")
                .font(.system(size: 40, weight: .light))
                .foregroundStyle(.secondary)
            if let e = model.bootError {
                Text(L("内核没有启动", "The core did not start")).font(.headline)
                Text(e).font(.footnote).foregroundStyle(.secondary).multilineTextAlignment(.center).textSelection(.enabled)
                Button(L("重试", "Retry")) { model.boot() }.buttonStyle(.borderedProminent)
            } else {
                ProgressView()
                Text(L("正在启动…", "Starting…")).font(.subheadline).foregroundStyle(.secondary)
            }
        }
        .padding(32)
    }
}

@ViewBuilder
func sectionView(_ s: Section) -> some View {
    switch s {
    case .files: FilesBrowser()
    case .transfers: TransfersView()
    case .trash: TrashView()
    case .general: SettingsView(part: .general)
    case .storages: StoragesView()
    case .remotes: RemotesView()
    case .server: ServerView()
    case .tokens: TokensView()
    case .advanced: SettingsView(part: .advanced)
    case .about: AboutView()
    }
}

/// 设置首页：管理存储、远程服务器、对外服务、MCP 令牌，以及本机与内核设置。
struct SettingsHome: View {
    @EnvironmentObject var model: AppModel

    var body: some View {
        List {
            SwiftUI.Section {
                link(.general)
            }
            SwiftUI.Section {
                link(.storages)
                link(.remotes)
            }
            SwiftUI.Section {
                link(.server)
                link(.tokens)
            }
            SwiftUI.Section {
                link(.advanced)
                link(.about)
            }
        }
        .navigationTitle(L("设置", "Settings"))
        .navigationDestination(for: Section.self) { s in sectionView(s) }
    }

    private func link(_ s: Section) -> some View {
        NavigationLink(value: s) {
            HStack {
                Label(s.title, systemImage: s.symbol)
                Spacer()
                switch s {
                case .storages where model.needsLoginCount > 0:
                    Image(systemName: "exclamationmark.circle.fill").foregroundStyle(.orange).imageScale(.small)
                case .server where model.server["running"].bool:
                    Circle().fill(.green).frame(width: 7, height: 7)
                default:
                    EmptyView()
                }
            }
        }
    }
}

/// 设置面板（iPad 上点侧栏底部齿轮弹出）：可直接定位到某个分页。
struct SettingsSheet: View {
    var initial: Section?
    @Environment(\.dismiss) private var dismiss
    @State private var path: [Section] = []

    var body: some View {
        NavigationStack(path: $path) {
            SettingsHome()
                .toolbar {
                    ToolbarItem(placement: .confirmationAction) { Button(L("完成", "Done")) { dismiss() } }
                }
        }
        .onAppear { if let initial, path.isEmpty { path = [initial] } }
    }
}

/// 侧栏选中项：页面，或某个存储 / 远程服务器的位置。
enum SidebarItem: Hashable {
    case section(Section)
    case location(String)
}

/// iPad / 大屏：侧栏（位置、文件）+ 内容；管理功能在底部齿轮打开的设置里。
struct RegularRoot: View {
    @EnvironmentObject var model: AppModel
    @StateObject private var catalog = DriverCatalog.shared
    @State private var selection: SidebarItem? = .section(.files)
    @State private var storages: [JSON] = []
    @State private var settings: SettingsTarget?
    @State private var adding = false
    @State private var editing: JSON?
    @State private var relogin: JSON?

    struct SettingsTarget: Identifiable {
        let id = UUID()
        let section: Section?
    }

    var body: some View {
        NavigationSplitView {
            List(selection: $selection) {
                SwiftUI.Section(L("位置", "Locations")) {
                    row(.section(.files), title: L("全部文件", "All Files"), symbol: "square.grid.2x2")
                    ForEach(model.roots, id: \.self["path"].str) { r in location(r) }
                    Button { adding = true } label: {
                        Label(L("添加存储…", "Add Storage…"), systemImage: "plus").foregroundStyle(.secondary)
                    }
                }
                SwiftUI.Section(L("文件", "Files")) {
                    row(.section(.transfers), title: Section.transfers.title, symbol: Section.transfers.symbol) {
                        if model.activeTaskCount > 0 {
                            Text("\(model.activeTaskCount)").font(.caption.monospacedDigit()).foregroundStyle(.secondary)
                        }
                    }
                    row(.section(.trash), title: Section.trash.title, symbol: Section.trash.symbol)
                }
            }
            .navigationTitle("LemuniDrive")
            .navigationSplitViewColumnWidth(min: 220, ideal: 260, max: 320)
            .safeAreaInset(edge: .bottom) { footer }
            .task { await loadStorages() }
            .onChange(of: model.roots) { _ in Task { await loadStorages() } }
        } detail: {
            switch selection {
            case .section(let s) where s == .files:
                FilesBrowser().id("/")
            case .location(let p):
                FilesBrowser(start: p).id(p)
            case .section(let s):
                NavigationStack { sectionView(s) }.id(s)
            case nil:
                EmptyStateView(symbol: "sidebar.left", title: L("选择左侧的位置", "Choose a location on the left"))
            }
        }
        .onReceive(NotificationCenter.default.publisher(for: AppCommand.notification)) { n in
            guard let raw = n.object as? String else { return }
            if raw == AppCommand.settings.rawValue { settings = SettingsTarget(section: nil); return }
            guard raw.hasPrefix("section"), let i = Int(raw.dropFirst(7)), i >= 1, i <= Section.mainOrder.count else { return }
            selection = .section(Section.mainOrder[i - 1])
        }
        .sheet(item: $settings) { t in SettingsSheet(initial: t.section) }
        .sheet(isPresented: $adding) {
            NavigationStack { DriverPicker { adding = false; Task { await model.refreshRoot() } } }
        }
        .sheet(item: Binding(get: { editing.map { IdentifiedStorage(json: $0) } }, set: { editing = $0?.json })) { s in
            NavigationStack {
                if let d = catalog.driver(s.json["driver"].str) {
                    StorageEditor(driver: d, storage: s.json) { editing = nil; Task { await model.refreshRoot() } }
                } else {
                    ProgressView().task { await catalog.load() }
                }
            }
        }
        .sheet(item: Binding(get: { relogin.map { IdentifiedStorage(json: $0) } }, set: { relogin = $0?.json })) { s in
            NavigationStack {
                LoginFlowView(storageID: s.json["id"].int64, driverID: nil, config: nil) { _, _ in
                    relogin = nil
                    Task { await model.refreshRoot() }
                }
            }
        }
    }

    /// 侧栏底部：当前身份与设置。
    private var footer: some View {
        HStack(spacing: 10) {
            Image(systemName: "person.crop.circle").foregroundStyle(.secondary)
            Text(L("本机所有者", "Device owner")).font(.subheadline).foregroundStyle(.secondary).lineLimit(1)
            Spacer()
            Button { settings = SettingsTarget(section: nil) } label: {
                Image(systemName: "gearshape").imageScale(.large)
            }
            .buttonStyle(.borderless)
            .accessibilityLabel(L("设置", "Settings"))
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 10)
        .background(.bar)
    }

    private func row(_ item: SidebarItem, title: String, symbol: String) -> some View {
        row(item, title: title, symbol: symbol) { EmptyView() }
    }

    private func row<Trailing: View>(_ item: SidebarItem, title: String, symbol: String, @ViewBuilder trailing: () -> Trailing) -> some View {
        NavigationLink(value: item) {
            HStack {
                Label(title, systemImage: symbol)
                Spacer()
                trailing()
            }
        }
    }

    /// 一个存储或远程服务器；需要重新登录的醒目标记，长按：重新登录 / 编辑 / 在设置中管理。
    private func location(_ r: JSON) -> some View {
        let remote = r["kind"].str == "remote"
        let status = r["status"].str
        let storage = storages.first { $0["name"].str == r["name"].str && $0["remote_id"].int64 == 0 }
        return row(.location(r["path"].str), title: r["name"].str,
                   symbol: remote ? "server.rack" : DriverSymbol.of(r["driver"].str)) {
            if StorageStatus.needsLogin(status) {
                Image(systemName: "exclamationmark.circle.fill").foregroundStyle(.orange).imageScale(.small)
                    .accessibilityLabel(L("需要重新登录", "Sign-in required"))
            } else if StorageStatus.isError(status) || status == "disabled" {
                Circle().fill(status == "disabled" ? Color.secondary : Color.red).frame(width: 7, height: 7)
            }
        }
        .contextMenu {
            if remote {
                Button { settings = SettingsTarget(section: .remotes) } label: {
                    Label(L("在设置中管理", "Manage in Settings"), systemImage: "gearshape")
                }
            } else {
                if let s = storage, let d = catalog.driver(s["driver"].str), !d["auth"]["modes"].array.isEmpty {
                    Button { relogin = s } label: { Label(L("重新登录", "Sign In Again"), systemImage: "person.badge.key") }
                }
                if let s = storage {
                    Button { editing = s } label: { Label(L("编辑", "Edit"), systemImage: "pencil") }
                }
                Button { settings = SettingsTarget(section: .storages) } label: {
                    Label(L("在设置中管理", "Manage in Settings"), systemImage: "gearshape")
                }
            }
        }
    }

    private func loadStorages() async {
        await catalog.load()
        if let r = try? await model.client.get("/storages") { storages = r.items }
    }
}

/// 手机：标签栏（文件、传输、回收站、设置）。
struct CompactRoot: View {
    @EnvironmentObject var model: AppModel
    @State private var tab: Section = .files

    var body: some View {
        TabView(selection: $tab) {
            FilesBrowser()
                .tabItem { Label(Section.files.title, systemImage: "folder") }
                .tag(Section.files)
            NavigationStack { TransfersView() }
                .tabItem { Label(Section.transfers.title, systemImage: "arrow.up.arrow.down") }
                .badge(model.activeTaskCount)
                .tag(Section.transfers)
            NavigationStack { TrashView() }
                .tabItem { Label(Section.trash.title, systemImage: "trash") }
                .tag(Section.trash)
            NavigationStack { SettingsHome() }
                .tabItem { Label(L("设置", "Settings"), systemImage: "gearshape") }
                .badge(model.needsLoginCount > 0 ? "!" : nil)
                .tag(Section.general)
        }
    }
}
