import LemuniDriveKit
import LemuniDriveUI
import SwiftUI

/// 页面。主界面只用来「用」存储（文件、传输、回收站）；「管」存储的功能都收进设置（docs/desktop.md §6.1，手机端同理）。
/// 手机上不提供挂载、定时任务、账号与审计。
enum Section: String, CaseIterable, Identifiable, Hashable {
    case files, transfers, trash
    /// 我的分享（各网盘的原生分享，docs/spec.md §8.5）：iPad 在侧栏「活动」，手机在设置首页。
    case shares
    // 设置里的分页
    case general, appearance, storages, remotes, server, tokens, advanced, about

    var id: String { rawValue }

    /// 设置里的分页，顺序同桌面端设置窗口（docs/desktop.md §6.1）。
    static let settingsOrder: [Section] = [.general, .appearance, .storages, .remotes, .server, .tokens, .advanced, .about]

    var title: String {
        switch self {
        case .files: return L("文件", "Files")
        case .transfers: return L("传输", "Transfers")
        case .trash: return L("回收站", "Trash")
        case .shares: return L("我的分享", "My Shares")
        case .general: return L("通用", "General")
        case .appearance: return L("外观", "Appearance")
        case .storages: return L("存储", "Storage")
        case .remotes: return L("远程服务器", "Servers")
        case .server: return L("Web 端", "Web Access")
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
        case .shares: return "link"
        case .general: return "gearshape"
        case .appearance: return "paintpalette"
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
    /// 新窗口打开的位置（iPad 多窗口：存储卡片「在新窗口中打开」）；空为恢复上次。
    var start: String = ""
    @EnvironmentObject var model: AppModel
    @Environment(\.horizontalSizeClass) private var hsize

    var body: some View {
        Group {
            if model.booted {
                if hsize == .compact { CompactRoot() } else { RegularRoot(start: start) }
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
        .modifier(ShareLinkHost())
        .modifier(PlayerHost())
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
    case .files: PhoneFiles()
    case .transfers: TransfersView()
    case .trash: TrashView()
    case .shares: MySharesPage()
    case .general: SettingsView(part: .general)
    case .appearance: AppearanceView()
    case .storages: StoragesView()
    case .remotes: RemotesView()
    case .server: ServerView()
    case .tokens: TokensView()
    case .advanced: SettingsView(part: .advanced)
    case .about: AboutView()
    }
}

/// 设置首页：管理存储、远程服务器、Web 端、MCP 令牌，以及本机与内核设置。
struct SettingsHome: View {
    /// 手机：首页最上面放「我的分享」（iPad 在侧栏「活动」里）。
    var showsShares = false
    @EnvironmentObject var model: AppModel

    var body: some View {
        List {
            if showsShares && model.hasShareStorage {
                SwiftUI.Section { link(.shares) }
            }
            SwiftUI.Section {
                link(.general)
                link(.appearance)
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

