import LemuniDriveKit
import SwiftUI

@main
struct LemuniDriveApp: App {
    @StateObject private var model = AppModel.shared
    @Environment(\.scenePhase) private var phase

    var body: some Scene {
        WindowGroup {
            RootView()
                .environmentObject(model)
                .environmentObject(model.transfers)
                .environmentObject(FilesAppIntegration.shared)
                .onAppear { if !model.booted && model.bootError == nil { model.boot() } }
        }
        .onChange(of: phase) { model.sceneChanged($0) }
        .commands { AppCommands() }
    }
}

/// 键盘快捷键（iPad 外接键盘，按住 ⌘ 可以看到列表）：菜单命令经通知交给当前页面处理。
enum AppCommand: String {
    case newFolder, upload, refresh, search, goUp, settings
    case section1, section2, section3

    static let notification = Notification.Name("cn.lemonit.lemunidrive.command")

    func post() { NotificationCenter.default.post(name: Self.notification, object: rawValue) }
}

struct AppCommands: Commands {
    var body: some Commands {
        CommandGroup(after: .newItem) {
            Button(L("新建文件夹", "New Folder")) { AppCommand.newFolder.post() }.keyboardShortcut("n", modifiers: [.command, .shift])
            Button(L("上传文件…", "Upload Files…")) { AppCommand.upload.post() }.keyboardShortcut("u", modifiers: .command)
        }
        CommandMenu(L("前往", "Go")) {
            Button(L("上一级", "Enclosing Folder")) { AppCommand.goUp.post() }.keyboardShortcut(.upArrow, modifiers: .command)
            Button(L("刷新", "Refresh")) { AppCommand.refresh.post() }.keyboardShortcut("r", modifiers: .command)
            Button(L("搜索", "Search")) { AppCommand.search.post() }.keyboardShortcut("f", modifiers: .command)
            Divider()
            ForEach(Array(Section.mainOrder.enumerated()), id: \.offset) { i, s in
                Button(s.title) { AppCommand(rawValue: "section\(i + 1)")?.post() }
                    .keyboardShortcut(KeyEquivalent(Character(String(i + 1))), modifiers: .command)
            }
            Divider()
            Button(L("设置…", "Settings…")) { AppCommand.settings.post() }.keyboardShortcut(",", modifiers: .command)
        }
    }
}
