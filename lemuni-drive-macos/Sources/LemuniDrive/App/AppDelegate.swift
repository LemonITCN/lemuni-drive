import AppKit
import LemuniDriveKit

extension App {
    static weak var delegate: AppDelegate?
}

/// 应用生命周期（desktop.md §3、§7、§8）：确保守护进程在运行 → 握手 → 主窗口、菜单栏、事件流。
/// 界面退出时守护进程照常运行；「退出并停止后台服务」单独一项。
final class AppDelegate: NSObject, NSApplicationDelegate {
    var main: MainWindowController?
    private var blockedWindow: NSWindow?
    var statusItem: StatusItemController?
    private var terminating = false

    func applicationDidFinishLaunching(_ notification: Notification) {
        App.delegate = self
        L10n.set(L10n.resolve(Prefs.lang))
        Theme.apply()
        NSApp.mainMenu = MainMenu.build()
        Task.detached(priority: .background) { @MainActor in
            PreviewCache.purge()
            FileClipboard.purgeTemp()
            UploadStaging.purge()
        }
        Task { await handle(await Boot.connect()) }
    }

    /// 握手结果：进入主界面，或整窗说明。
    func handle(_ r: BootResult) async {
        switch r {
        case .ready:
            blockedWindow?.close()
            blockedWindow = nil
            await enter()
        case .blocked(let kind, let message, let detail):
            showBlocked(kind: kind, message: message, detail: detail)
        }
    }

    private func showBlocked(kind: String, message: String, detail: String) {
        main?.window?.orderOut(nil)
        let vc = BlockedController(kind: kind, message: message, detail: detail)
        let w = blockedWindow ?? NSWindow(contentViewController: vc)
        w.contentViewController = vc
        w.title = "LemuniDrive"
        w.styleMask = [.titled, .closable, .miniaturizable]
        w.isReleasedWhenClosed = false
        w.center()
        w.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
        blockedWindow = w
    }

    private func enter() async {
        let st = AppState.shared
        st.startEvents()
        // 第一次调用 /fp/* 会启动守护进程里的占位同步服务（desktop.md §12）；顺便与系统里的 File Provider 域对账
        if let roots = try? await st.local.get("/fp/roots") {
            st.fpRoots = roots.items
            let orphans = await FileProviderDomains.reconcile(roots: roots.items)
            if !orphans.isEmpty { askOrphanDomains(orphans) }
        }
        await st.refreshSummary()
        await st.refreshUpdate()
        if main == nil {
            let w = MainWindowController()
            w.onCloseRequest = { [weak self] in self?.handleClose() }
            main = w
            w.show("files")
        } else {
            main?.resetPages()
        }
        main?.showWindow(nil)
        NSApp.activate(ignoringOtherApps: true)
        statusItem = statusItem ?? StatusItemController()
        statusItem?.refresh()
        main?.refreshChrome()
    }

    private func askOrphanDomains(_ ids: [String]) {
        Task {
            let ok = await Dialog.confirm(tr("fp.orphans_title"), tr("fp.orphans_message", ["n": ids.count]), ok: tr("fp.orphans_remove"))
            guard ok else { return }
            for id in ids { try? await FileProviderDomains.remove(domainID: id, path: "") }
        }
    }

    func restartDaemon() async {
        AppState.shared.needsRestart = false
        await handle(await Boot.restartDaemon())
    }

    // MARK: 管理服务器模式

    func startManaging(_ remote: JSON) {
        AppState.shared.manage(remote)
        Task {
            AppState.shared.info = (try? await AppState.shared.api.get("/info")) ?? .null
            await AppState.shared.refreshRoot()
            main?.resetPages()
            main?.refreshChrome()
            App.settings?.resetPages()
        }
    }

    func stopManaging() {
        AppState.shared.manage(nil)
        Task {
            AppState.shared.info = (try? await AppState.shared.local.get("/info")) ?? .null
            await AppState.shared.refreshRoot()
            main?.resetPages()
            main?.refreshChrome()
            App.settings?.resetPages()
        }
    }

    // MARK: 窗口

    @objc func showMainWindow(_ sender: Any?) {
        if NSApp.activationPolicy() != .regular { NSApp.setActivationPolicy(.regular) }
        if let b = blockedWindow, b.isVisible { b.makeKeyAndOrderFront(nil) } else { main?.showWindow(nil) }
        NSApp.activate(ignoringOtherApps: true)
    }

    /// 打开某页：文件、传输、回收站、定时任务在主窗口；其余（存储、挂载、远程服务器、设置、关于等）在设置窗口。
    func show(page: String, path: String? = nil) {
        guard MainWindowController.pageIDs.contains(page) else { showSettings(page); return }
        showMainWindow(nil)
        main?.show(page, path: path)
    }

    /// 设置窗口（⌘,）：tab 为标签页 ID（"settings" 即「通用」）。
    var settingsWindow: SettingsWindowController?

    func showSettings(_ tab: String = "general") {
        if NSApp.activationPolicy() != .regular { NSApp.setActivationPolicy(.regular) }
        let w = settingsWindow ?? SettingsWindowController()
        settingsWindow = w
        w.select(tab == "settings" ? "general" : tab)
        w.showWindow(nil)
        NSApp.activate(ignoringOtherApps: true)
    }

    /// 关窗（desktop.md §8）：默认保留在菜单栏；守护进程无论如何都继续运行。
    func handleClose() {
        guard let w = main?.window else { return }
        switch Prefs.closeAction {
        case "quit":
            if !Prefs.quitNoticeShown {
                Prefs.quitNoticeShown = true
                let a = NSAlert()
                a.messageText = tr("close.quit_notice_title")
                a.informativeText = tr("close.quit_notice")
                a.runModal()
            }
            NSApp.terminate(nil)
        case "dock":
            w.orderOut(nil)
        default:
            w.orderOut(nil)
            statusItem?.refresh()
            NSApp.setActivationPolicy(.accessory)
        }
    }

    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        if !flag { showMainWindow(nil) }
        return true
    }

    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool { false }

    func applicationWillTerminate(_ notification: Notification) {
        (main?.page("files") as? FilesPage)?.save()
        AppState.shared.stopEvents()
    }

    // MARK: 退出

    /// 「退出并停止后台服务」：有进行中的传输、未上传完的缓存、Web 端开着时先列出并确认（desktop.md §8）。
    @objc func quitAndStopDaemon(_ sender: Any?) {
        Task {
            let st = AppState.shared
            await st.refreshSummary()
            var pending: [String] = []
            if !st.running.isEmpty { pending.append(tr("quit.pending_tasks", ["n": st.running.count])) }
            let uploads = st.mounts.reduce(0) { $0 + $1["pending_uploads"].int }
            if uploads > 0 { pending.append(tr("quit.pending_uploads", ["n": uploads])) }
            if st.server["running"].bool { pending.append(tr("quit.server_on")) }
            let msg = ([tr("quit.stop_message")] + pending).joined(separator: "\n")
            guard await Dialog.confirm(tr("quit.stop_title"), msg, ok: tr("menu.quit_stop"), danger: !pending.isEmpty) else { return }
            _ = try? await st.local.post("/daemon/stop")
            NSApp.terminate(nil)
        }
    }

    @objc func openConsoleLog() {
        let p = DaemonPaths.consoleLog(dataDir: AppState.shared.dataDir)
        if FileManager.default.fileExists(atPath: p) {
            NSWorkspace.shared.open(URL(fileURLWithPath: p))
        } else {
            NSWorkspace.shared.open(URL(fileURLWithPath: DaemonPaths.logsDir(dataDir: AppState.shared.dataDir)))
        }
    }

    @objc func openSettings(_ sender: Any?) { showSettings() }
    @objc func openAbout(_ sender: Any?) { showSettings("about") }
    @objc func openHelp(_ sender: Any?) {
        if let u = URL(string: "https://github.com/LemonITCN/lemuni-drive") { NSWorkspace.shared.open(u) }
    }
}
