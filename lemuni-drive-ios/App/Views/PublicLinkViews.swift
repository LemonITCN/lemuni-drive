import LemuniDriveKit
import LemuniDriveUI
import SwiftUI

// 访问链接（对象存储）与「我的分享」（docs/spec.md §8.5 第 4 条）的 App 侧：
// 菜单入口按驱动的链接能力决定；对话框与列表画在 LemuniDriveUI 里，这里负责复制、系统分享、存储到「文件」、确认框。

extension AppModel {
    /// 统一路径所在存储的链接能力（远程服务器下的存储按远程那边的驱动 ID 查本机驱动表）。
    func linkCaps(for path: String) -> LinkCaps {
        LinkCapsResolver.caps(for: path, roots: roots, remoteStorages: remoteStorages, drivers: DriverCatalog.shared.drivers)
    }

    /// 「我的分享」入口：本机有声明了原生分享的存储。
    var hasShareStorage: Bool {
        LinkCapsResolver.hasShareStorage(roots: roots, drivers: DriverCatalog.shared.drivers)
    }

    /// 读各远程服务器下的存储列表（取远程驱动 ID，决定菜单入口；失败不提示，菜单按旧行为）。
    func refreshRemoteStorages() async {
        var out: [String: [JSON]] = [:]
        for r in roots where r["kind"].str == "remote" {
            let name = r["name"].str
            if let l = try? await client.get("/fs/list", ["path": "/" + name, "limit": "1000"], timeout: 20) {
                out[name] = l.items
            } else if let old = remoteStorages[name] {
                out[name] = old
            }
        }
        remoteStorages = out
    }
}

/// 要打开的访问链接对话框。
struct PublicLinkTarget: Identifiable {
    let id = UUID()
    let path: String
    let exporting: Bool
}

/// 「生成访问链接」/「导出访问链接」的 sheet。
struct PublicLinkSheet: View {
    let target: PublicLinkTarget
    var compact: Bool
    @EnvironmentObject var model: AppModel
    @Environment(\.dismiss) private var dismiss
    @StateObject private var dialog: PublicLinkDialogModel
    @State private var shareItems: ShareItems?
    @State private var exportURL: IdentifiedURL?

    struct ShareItems: Identifiable {
        let id = UUID()
        let items: [Any]
    }

    struct IdentifiedURL: Identifiable {
        let id = UUID()
        let url: URL
    }

    init(target: PublicLinkTarget, compact: Bool) {
        self.target = target
        self.compact = compact
        _dialog = StateObject(wrappedValue: PublicLinkDialogModel(path: target.path, exporting: target.exporting,
                                                                  service: PublicLinkAPI(client: AppModel.shared.client)))
    }

    var body: some View {
        PublicLinkDialogView(model: dialog, actions: actions, compact: compact)
            .sheet(item: $shareItems) { s in ShareSheet(items: s.items) }
            .sheet(item: $exportURL) { f in
                ExportPicker(urls: [f.url]) { ok in if ok { model.show(L("已存储", "Saved")) } }
            }
    }

    private var actions: PublicLinkActions {
        var a = PublicLinkActions()
        a.close = { dismiss() }
        a.copy = { Clipboard.copy($0) }
        // 「分享到…」：手机上走系统分享面板（iPad 也可用）
        a.share = { s in shareItems = ShareItems(items: [URL(string: s) ?? s]) }
        a.shareFile = { url in shareItems = ShareItems(items: [url]) }
        a.saveFile = { url in exportURL = IdentifiedURL(url: url) }
        return a
    }
}

/// 「我的分享」页面：iPad 侧栏「活动」、手机「设置」首页进入。
struct MySharesPage: View {
    @EnvironmentObject var model: AppModel
    @Environment(\.horizontalSizeClass) private var hsize
    @StateObject private var shares = MySharesModel(service: MySharesAPI(client: AppModel.shared.client))
    @State private var cancelling: ShareItem?

    var body: some View {
        MySharesView(model: shares, actions: actions, compact: hsize == .compact)
            .refreshable { await shares.load() }
            .task { if !shares.loaded { await shares.load() } }
            .navigationTitle(Section.shares.title)
            .toolbar {
                ToolbarItem(placement: .primaryAction) {
                    if shares.loading {
                        ProgressView()
                    } else {
                        Button { Task { await shares.load() } } label: { Label(L("刷新", "Refresh"), systemImage: "arrow.clockwise") }
                    }
                }
            }
            .confirmationDialog(cancelTitle, isPresented: Binding(get: { cancelling != nil }, set: { if !$0 { cancelling = nil } }),
                                titleVisibility: .visible) {
                Button(L("取消分享", "Cancel Share"), role: .destructive) {
                    guard let item = cancelling else { return }
                    cancelling = nil
                    Task {
                        if let err = await shares.cancel(item) {
                            model.show(err, error: true)
                        } else {
                            model.show(L("已取消分享", "Share cancelled"))
                        }
                    }
                }
                Button(L("保留", "Keep"), role: .cancel) { cancelling = nil }
            } message: {
                Text(L("取消后别人就打不开这个链接了。", "People with the link won't be able to open it anymore."))
            }
    }

    private var cancelTitle: String {
        guard let c = cancelling else { return "" }
        return L("取消分享「\(c.name)」？", "Cancel sharing “\(c.name)”?")
    }

    private var actions: MySharesActions {
        var a = MySharesActions()
        a.copy = { Clipboard.copy($0.copyText) }
        a.cancel = { cancelling = $0 }
        a.retry = { Task { await shares.load() } }
        return a
    }
}
