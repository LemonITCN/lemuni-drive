import LemuniDriveKit
import LemuniDriveUI
import SwiftUI
import UIKit
import UniformTypeIdentifiers

// 「打开分享链接」在 App 里的接线（docs/spec.md §8.4「界面」）：
//   入口：文件窗格「+」菜单、手机「存储」页工具栏、⌘⇧O、在文件窗格粘贴的文字是分享链接时、
//         回到前台时剪贴板里有链接的提示条（系统 PasteButton 读取，不弹「允许粘贴」）、
//         系统分享面板（Share Extension 把文字放进 App Group 后由这里接手）。
//   对话框：iPad sheet，iPhone 全屏 sheet；转存后关闭，任务进传输浮层 / 传输页。
// 提取码只在内存里；App Group 里转交的文字取出即删。

/// 一次打开请求（文字可以为空：空白对话框，等用户粘贴）。
struct ShareOpenRequest: Identifiable, Equatable {
    let id = UUID()
    var text: String
}

/// 当前窗口打开对话框的入口（经环境变量交给窗格与工具栏；⌘⇧O 经 focusedSceneValue）。
struct OpenShareAction {
    let run: (String) -> Void
    func callAsFunction(_ text: String = "") { run(text) }
}

private struct OpenShareKey: EnvironmentKey {
    static let defaultValue: OpenShareAction? = nil
}

private struct OpenShareFocusKey: FocusedValueKey { typealias Value = OpenShareAction }

extension EnvironmentValues {
    var openShare: OpenShareAction? {
        get { self[OpenShareKey.self] }
        set { self[OpenShareKey.self] = newValue }
    }
}

extension FocusedValues {
    var openShare: OpenShareAction? {
        get { self[OpenShareFocusKey.self] }
        set { self[OpenShareFocusKey.self] = newValue }
    }
}

extension Notification.Name {
    /// 转存任务已创建：手机切到「传输」标签。
    static let lemuniShowTransfers = Notification.Name("cn.lemonit.lemunidrive.show-transfers")
}

// MARK: - 窗口级：对话框、剪贴板提示、系统分享转交

struct ShareLinkHost: ViewModifier {
    @State private var request: ShareOpenRequest?
    @State private var clipboardBanner = false
    @Environment(\.horizontalSizeClass) private var hsize
    @Environment(\.scenePhase) private var phase
    @EnvironmentObject var model: AppModel

    func body(content: Content) -> some View {
        let action = OpenShareAction { text in
            clipboardBanner = false
            request = ShareOpenRequest(text: text)
        }
        content
            .environment(\.openShare, action)
            .focusedSceneValue(\.openShare, action)
            .overlay(alignment: .bottom) {
                if clipboardBanner && request == nil {
                    ClipboardLinkBanner(onDismiss: { clipboardBanner = false }) {
                        PasteButton(payloadType: String.self) { strings in
                            let text = strings.joined(separator: "\n")
                            Task { @MainActor in action(text) }
                        }
                        .labelStyle(.titleAndIcon)
                        .buttonBorderShape(.capsule)
                        .controlSize(.small)
                        .tint(.accentColor)
                    }
                    .frame(maxWidth: 460)
                    .padding(.horizontal, 12)
                    .padding(.bottom, hsize == .compact ? 60 : 20)
                    .transition(.move(edge: .bottom).combined(with: .opacity))
                }
            }
            .animation(.spring(duration: 0.3), value: clipboardBanner)
            .sheet(item: hsize == .compact ? .constant(nil) : $request) { r in
                ShareLinkScreen(initialText: r.text, compact: false)
            }
            .fullScreenCover(item: hsize == .compact ? $request : .constant(nil)) { r in
                ShareLinkScreen(initialText: r.text, compact: true)
            }
            .onOpenURL { url in
                // lemunidrive://share：系统分享面板转交（文字在 App Group 里，地址本身不带任何内容）
                if url.scheme == "lemunidrive", url.host == "share", let text = ShareHandoff.take() { action(text) }
            }
            .onChange(of: phase) { p in
                guard p == .active, model.booted else { return }
                activated(action)
            }
            .onChange(of: model.booted) { b in if b { activated(action) } }
    }

    /// 回到前台：先接手系统分享转交来的文字；没有时看剪贴板里有没有链接（只探测类型，不读取内容）。
    private func activated(_ action: OpenShareAction) {
        if request == nil, let text = ShareHandoff.take() {
            action(text)
            return
        }
        guard request == nil else { return }
        ClipboardProbe.check { found in if found { clipboardBanner = true } }
    }
}

/// 剪贴板探测：每次剪贴板变化只提示一次；用 detectPatterns 判断（不读内容，不触发系统「允许粘贴」提示）。
enum ClipboardProbe {
    private static let key = "clipboard.share.lastChangeCount"

    @MainActor static func check(_ done: @escaping (Bool) -> Void) {
        let pb = UIPasteboard.general
        let count = pb.changeCount
        guard pb.hasStrings || pb.hasURLs, UserDefaults.standard.integer(forKey: key) != count else { return done(false) }
        UserDefaults.standard.set(count, forKey: key)
        // 本 App 刚复制的东西（路径、直链）不提示
        if count == FilePasteboard.ownChangeCount { return done(false) }
        let web: PartialKeyPath<UIPasteboard.DetectedValues> = \.probableWebURL
        pb.detectPatterns(for: [web]) { r in
            let found = (try? r.get())?.contains(web) ?? false
            DispatchQueue.main.async { done(found) }
        }
    }
}

/// 系统分享面板（Share Extension）转交的文字：放在 App Group 的 UserDefaults 里，10 分钟内有效，取出即删。
enum ShareHandoff {
    static let textKey = "share.handoff.text"
    static let timeKey = "share.handoff.time"

    static func take() -> String? {
        guard let d = UserDefaults(suiteName: KernelEnvironment.appGroup) else { return nil }
        defer {
            d.removeObject(forKey: textKey)
            d.removeObject(forKey: timeKey)
        }
        guard let text = d.string(forKey: textKey), !text.isEmpty else { return nil }
        let t = d.double(forKey: timeKey)
        guard t > 0, Date().timeIntervalSince1970 - t < 600 else { return nil }
        return text
    }
}

// MARK: - 对话框

struct ShareLinkScreen: View {
    let initialText: String
    let compact: Bool
    @EnvironmentObject var app: AppModel
    @StateObject private var model = ShareDialogModel(service: ShareAPI(client: AppModel.shared.client))
    @ObservedObject private var catalog = DriverCatalog.shared
    @Environment(\.dismiss) private var dismiss
    @Environment(\.openURL) private var openURL
    @State private var picking = false
    @State private var adding: String?
    @State private var started = false

    var body: some View {
        ShareDialogView(model: model, actions: actions, compact: compact) {
            PasteButton(payloadType: String.self) { strings in
                let text = strings.joined(separator: "\n")
                Task { @MainActor in model.start(text: text) }
            }
            .labelStyle(.titleAndIcon)
            .buttonBorderShape(.capsule)
            .tint(.accentColor)
        }
        .interactiveDismissDisabled(model.saving)
        .onAppear {
            guard !started else { return }
            started = true
            model.storages = storages
            if !initialText.isEmpty { model.start(text: initialText) }
        }
        .onChange(of: app.roots) { _ in model.storages = storages }
        .sheet(isPresented: $picking) {
            FolderPicker(title: L("转存到这里", "Save Here"), start: model.target.isEmpty ? "/" : model.target) { model.setTarget($0) }
        }
        .sheet(item: Binding(get: { adding.map { IdentifiedPaths(paths: [$0]) } }, set: { adding = $0?.paths.first })) { p in
            NavigationStack {
                if let d = catalog.driver(p.paths[0]) {
                    StorageEditor(driver: d, storage: nil) { storageAdded() }
                } else {
                    DriverPicker { storageAdded() }
                }
            }
            .task { await catalog.load() }
        }
    }

    private var storages: [ShareStorage] {
        app.roots.map { r in
            let d = r["driver"].str
            return ShareStorage(name: r["name"].str, driver: d, driverName: catalog.driver(d).map { bi($0, "name", "name_en") } ?? d,
                                isRemote: r["kind"].str == "remote")
        }
    }

    private var actions: ShareDialogActions {
        var a = ShareDialogActions()
        a.close = { dismiss() }
        a.pickTarget = { picking = true }
        a.addStorage = { adding = $0 }
        a.openInBrowser = { s in if let u = URL(string: s), ["https", "http"].contains(u.scheme?.lowercased() ?? "") { openURL(u) } }
        a.saved = { task in
            let n = model.summary.items
            app.show(model.crossDrive ? L("已开始转存 \(n) 项（经本机中转）", "Saving \(n) items via this device")
                                      : L("已开始转存 \(n) 项", n == 1 ? "Saving 1 item" : "Saving \(n) items"))
            Task { await app.refreshTasks() }
            dismiss()
            if compact { NotificationCenter.default.post(name: .lemuniShowTransfers, object: task["id"].str) }
        }
        return a
    }

    private func storageAdded() {
        adding = nil
        Task {
            await app.refreshRoot()
            await app.refreshStorageMeta()
            model.storages = storages
            model.reopen()
        }
    }
}

// MARK: - 粘贴：文字是分享链接时打开对话框

enum SharePaste {
    /// 剪贴板里只有文字（没有文件、没有本 App 的条目）。
    @MainActor static var clipboardIsTextOnly: Bool {
        let types = UIPasteboard.general.types
        guard !types.isEmpty, UIPasteboard.general.hasStrings else { return false }
        return types.allSatisfy { id in
            guard let t = UTType(id) else { return false }
            if t.conforms(to: .fileURL) { return false }
            return t.conforms(to: .text) || t.conforms(to: .url)
        }
    }

    /// 用户按了粘贴（⌘V / 菜单「粘贴」）：文字里识别出分享链接时打开对话框并返回 true（先调 /shares/parse，不联网）。
    @MainActor static func tryOpen(_ open: OpenShareAction?) async -> Bool {
        guard let open, clipboardIsTextOnly, let text = UIPasteboard.general.string, ShareText.mayContainLink(text) else { return false }
        guard let links = try? await ShareAPI(client: AppModel.shared.client).parse(text), !links.isEmpty else { return false }
        open(text)
        return true
    }
}
