import LemuniDriveKit
import SwiftUI

/// 页面（与 Web / 桌面端的导航对应，手机上不提供挂载、定时任务、账号与审计）。
enum Section: String, CaseIterable, Identifiable, Hashable {
    case files, transfers, trash, storages, remotes, tokens, server, settings, about

    var id: String { rawValue }

    static let mainOrder: [Section] = [.files, .transfers, .trash, .storages, .remotes, .tokens, .server, .settings]

    var title: String {
        switch self {
        case .files: return L("文件", "Files")
        case .transfers: return L("传输", "Transfers")
        case .trash: return L("回收站", "Trash")
        case .storages: return L("存储", "Storage")
        case .remotes: return L("远程服务器", "Servers")
        case .tokens: return L("MCP 令牌", "MCP Tokens")
        case .server: return L("对外服务", "Web Access")
        case .settings: return L("设置", "Settings")
        case .about: return L("关于", "About")
        }
    }

    var symbol: String {
        switch self {
        case .files: return "folder"
        case .transfers: return "arrow.up.arrow.down"
        case .trash: return "trash"
        case .storages: return "externaldrive"
        case .remotes: return "server.rack"
        case .tokens: return "key"
        case .server: return "globe"
        case .settings: return "gearshape"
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
    case .storages: StoragesView()
    case .remotes: RemotesView()
    case .tokens: TokensView()
    case .server: ServerView()
    case .settings: SettingsView()
    case .about: AboutView()
    }
}

/// iPad / 大屏：侧栏 + 内容（NavigationSplitView）。
struct RegularRoot: View {
    @EnvironmentObject var model: AppModel
    @State private var selection: Section? = .files

    var body: some View {
        NavigationSplitView {
            List(selection: $selection) {
                SwiftUI.Section(L("文件", "Files")) {
                    row(.files)
                    row(.transfers)
                    row(.trash)
                }
                SwiftUI.Section(L("存储", "Storage")) {
                    row(.storages)
                    row(.remotes)
                }
                SwiftUI.Section(L("开放", "Access")) {
                    row(.tokens)
                    row(.server)
                }
                SwiftUI.Section {
                    row(.settings)
                    row(.about)
                }
            }
            .navigationTitle("LemuniDrive")
            .navigationSplitViewColumnWidth(min: 200, ideal: 240, max: 300)
        } detail: {
            if let s = selection {
                if s == .files {
                    FilesBrowser().id(s)
                } else {
                    NavigationStack { sectionView(s) }.id(s)
                }
            } else {
                EmptyStateView(symbol: "sidebar.left", title: L("选择左侧的页面", "Choose a page on the left"))
            }
        }
        .onReceive(NotificationCenter.default.publisher(for: AppCommand.notification)) { n in
            guard let raw = n.object as? String, raw.hasPrefix("section"), let i = Int(raw.dropFirst(7)), i >= 1, i <= Section.mainOrder.count else { return }
            selection = Section.mainOrder[i - 1]
        }
    }

    private func row(_ s: Section) -> some View {
        NavigationLink(value: s) {
            HStack {
                Label(s.title, systemImage: s.symbol)
                Spacer()
                badge(s)
            }
        }
    }

    @ViewBuilder private func badge(_ s: Section) -> some View {
        switch s {
        case .transfers where model.activeTaskCount > 0:
            Text("\(model.activeTaskCount)").font(.caption.monospacedDigit()).foregroundStyle(.secondary)
        case .storages where model.needsLoginCount > 0:
            Image(systemName: "exclamationmark.circle.fill").foregroundStyle(.orange).imageScale(.small)
        case .server where model.server["running"].bool:
            Circle().fill(.green).frame(width: 7, height: 7)
        default:
            EmptyView()
        }
    }
}

/// 手机：标签栏（文件、传输、存储、更多）。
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
            NavigationStack { StoragesView() }
                .tabItem { Label(Section.storages.title, systemImage: "externaldrive") }
                .badge(model.needsLoginCount > 0 ? "!" : nil)
                .tag(Section.storages)
            NavigationStack { MoreView() }
                .tabItem { Label(L("更多", "More"), systemImage: "ellipsis.circle") }
                .tag(Section.settings)
        }
    }
}

struct MoreView: View {
    @EnvironmentObject var model: AppModel

    var body: some View {
        List {
            SwiftUI.Section {
                link(.trash)
                link(.remotes)
            }
            SwiftUI.Section {
                link(.tokens)
                NavigationLink {
                    ServerView()
                } label: {
                    HStack {
                        Label(Section.server.title, systemImage: Section.server.symbol)
                        Spacer()
                        if model.server["running"].bool { Circle().fill(.green).frame(width: 7, height: 7) }
                    }
                }
            }
            SwiftUI.Section {
                link(.settings)
                link(.about)
            }
        }
        .navigationTitle(L("更多", "More"))
    }

    private func link(_ s: Section) -> some View {
        NavigationLink {
            sectionView(s)
        } label: {
            Label(s.title, systemImage: s.symbol)
        }
    }
}
