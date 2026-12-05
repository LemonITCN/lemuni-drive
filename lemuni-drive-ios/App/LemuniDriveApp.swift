import LemuniDriveKit
import LemuniDriveUI
import SwiftUI

@main
struct LemuniDriveApp: App {
    @StateObject private var model = AppModel.shared
    @StateObject private var appearance = AppearanceStore.shared
    @Environment(\.scenePhase) private var phase

    var body: some Scene {
        // 每个窗口一个场景（iPad 多窗口）；值是新窗口要打开的位置（存储卡片「在新窗口中打开」），空为恢复该窗口上次的状态
        WindowGroup(for: String.self) { $start in
            RootView(start: start ?? "")
                .environmentObject(model)
                .environmentObject(model.transfers)
                .environmentObject(FilesAppIntegration.shared)
                .lmThemed(appearance.prefs)
                .onAppear { if !model.booted && model.bootError == nil { model.boot() } }
        }
        .onChange(of: phase) { model.sceneChanged($0) }
        .commands { AppCommands() }
    }
}

/// 键盘快捷键（iPad 外接键盘，按住 ⌘ 可以看到列表）。窗格相关的经 focusedSceneValue 交给当前窗口有焦点的窗格；
/// 拷贝 / 剪切 / 粘贴 / 全选走系统「编辑」菜单与响应链（见 KeyResponder）。
enum AppCommand: String {
    case newFolder, upload, refresh, settings, toggleSidebar, delete

    static let notification = Notification.Name("cn.lemonit.lemunidrive.command")

    func post() { NotificationCenter.default.post(name: Self.notification, object: rawValue) }
}

struct AppCommands: Commands {
    @FocusedValue(\.paneCommands) private var pane
    @FocusedValue(\.openShare) private var openShare

    var body: some Commands {
        CommandGroup(after: .newItem) {
            Button(L("新建文件夹", "New Folder")) { AppCommand.newFolder.post() }.keyboardShortcut("n", modifiers: [.command, .shift])
            Button(L("上传文件…", "Upload Files…")) { AppCommand.upload.post() }.keyboardShortcut("u", modifiers: .command)
            Button(L("打开分享链接…", "Open Share Link…")) { openShare?() }.keyboardShortcut("o", modifiers: [.command, .shift]).disabled(openShare == nil)
        }
        CommandGroup(after: .pasteboard) {
            Button(L("复制路径", "Copy Path")) { pane?.copyPath() }.keyboardShortcut("c", modifiers: [.command, .option]).disabled(pane == nil)
            // 删除选中的条目（⌘⌫，与「文件」App 一致）：同样先弹删除确认框
            Button(L("删除", "Delete")) { AppCommand.delete.post() }.keyboardShortcut(.delete, modifiers: .command).disabled(pane == nil)
        }
        CommandGroup(before: .sidebar) {
            Button(L("卡片", "as Cards")) { pane?.setMode(.cards) }.keyboardShortcut("1", modifiers: .command).disabled(pane == nil)
            Button(L("列表", "as List")) { pane?.setMode(.list) }.keyboardShortcut("2", modifiers: .command).disabled(pane == nil)
            Button(L("放大卡片", "Bigger Cards")) { pane?.bigger() }.keyboardShortcut("=", modifiers: .command).disabled(pane == nil)
            Button(L("缩小卡片", "Smaller Cards")) { pane?.smaller() }.keyboardShortcut("-", modifiers: .command).disabled(pane == nil)
            Divider()
            Button(L("左右分屏", "Split View")) { pane?.toggleSplit?() }.keyboardShortcut("\\", modifiers: .command).disabled(pane?.toggleSplit == nil)
            Button(L("显示 / 隐藏侧栏", "Show / Hide Sidebar")) { AppCommand.toggleSidebar.post() }.keyboardShortcut("s", modifiers: [.command, .control])
            Divider()
        }
        CommandMenu(L("前往", "Go")) {
            Button(L("后退", "Back")) { pane?.back() }.keyboardShortcut("[", modifiers: .command).disabled(pane == nil)
            Button(L("前进", "Forward")) { pane?.forward() }.keyboardShortcut("]", modifiers: .command).disabled(pane == nil)
            Button(L("上一级", "Enclosing Folder")) { pane?.up() }.keyboardShortcut(.upArrow, modifiers: .command).disabled(pane == nil)
            Button(L("刷新", "Refresh")) {
                if let pane { pane.refresh() } else { AppCommand.refresh.post() }
            }.keyboardShortcut("r", modifiers: .command)
            Divider()
            Button(L("设置…", "Settings…")) { AppCommand.settings.post() }.keyboardShortcut(",", modifiers: .command)
        }
    }
}
