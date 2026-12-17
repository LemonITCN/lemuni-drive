import AppKit
import LemuniDriveKit

/// 系统菜单栏（desktop.md §6.3）：LemuniDrive、文件、编辑、显示、前往、窗口、帮助。快捷键遵循 Finder。
enum MainMenu {
    private static var page: FilesPage? { App.main?.current as? FilesPage }
    private static var files: PaneController? { page?.pane }
    /// 焦点在文本框里时不抢编辑快捷键（例如 ⌘⌫）。
    private static var editingText: Bool { NSApp.keyWindow?.firstResponder is NSText }

    static func build() -> NSMenu {
        let bar = NSMenu()
        let app = NSApp.delegate as? AppDelegate

        let appMenu = NSMenu(title: "LemuniDrive")
        appMenu.addItem(NSMenuItem(tr("menu.about")) { app?.showSettings("about") })
        appMenu.addItem(.separator())
        appMenu.addItem(NSMenuItem(tr("menu.settings"), key: ",") { app?.showSettings() })
        appMenu.addItem(.separator())
        appMenu.addItem(withTitle: tr("menu.hide"), action: #selector(NSApplication.hide(_:)), keyEquivalent: "h")
        let others = appMenu.addItem(withTitle: tr("menu.hide_others"), action: #selector(NSApplication.hideOtherApplications(_:)), keyEquivalent: "h")
        others.keyEquivalentModifierMask = [.command, .option]
        appMenu.addItem(withTitle: tr("menu.show_all"), action: #selector(NSApplication.unhideAllApplications(_:)), keyEquivalent: "")
        appMenu.addItem(.separator())
        appMenu.addItem(withTitle: tr("menu.quit"), action: #selector(NSApplication.terminate(_:)), keyEquivalent: "q")
        let qs = NSMenuItem(title: tr("menu.quit_stop"), action: #selector(AppDelegate.quitAndStopDaemon(_:)), keyEquivalent: "q")
        qs.keyEquivalentModifierMask = [.command, .option]
        qs.target = app
        appMenu.addItem(qs)
        add(appMenu, to: bar)

        let file = NSMenu(title: tr("menu.file"))
        file.addItem(NSMenuItem(tr("files.new_tab"), key: "t") {
            if page == nil { app?.show(page: "files") }
            page?.newTab()
        })
        file.addItem(NSMenuItem(tr("files.new_folder"), key: "n", mods: [.command, .shift]) { files?.newFolder() })
        file.addItem(NSMenuItem(tr("files.upload_files"), key: "u") { files?.chooseUpload(folders: false) })
        file.addItem(NSMenuItem(tr("files.upload_folder"), key: "u", mods: [.command, .shift]) { files?.chooseUpload(folders: true) })
        file.addItem(NSMenuItem(tr("files.download"), key: "d", mods: [.command, .option]) { files?.download() })
        file.addItem(NSMenuItem(tr("sopen.menu"), key: "o", mods: [.command, .shift]) {
            ShareOpen.present(suggestedTarget: files.flatMap { $0.path == "/" ? nil : $0.path })
        })
        file.addItem(.separator())
        file.addItem(NSMenuItem(tr("files.quicklook"), key: "y") { files?.quickLook() })
        file.addItem(NSMenuItem(tr("files.get_info"), key: "i") { files?.showInfo() })
        file.addItem(NSMenuItem(tr("files.rename")) { files?.renameSelection() })
        file.addItem(NSMenuItem(tr("files.delete"), key: "\u{8}") { if !editingText { files?.deleteSelection() } })
        // 与访达「立即删除」相同的快捷键：打开同一个确认框，默认按钮是「彻底删除」
        file.addItem(NSMenuItem(tr("files.delete_now"), key: "\u{8}", mods: [.command, .option]) { if !editingText { files?.deleteSelection(permanent: true) } })
        file.addItem(.separator())
        file.addItem(NSMenuItem(tr("files.close_tab"), key: "w") {
            // 主窗口有多个标签时关标签，否则关窗口
            let key = NSApp.keyWindow
            if key === App.mainWindow, let p = page, p.closeTab() { return }
            key?.performClose(nil)
        })
        let cw = file.addItem(withTitle: tr("menu.close_window"), action: #selector(NSWindow.performClose(_:)), keyEquivalent: "w")
        cw.keyEquivalentModifierMask = [.command, .shift]
        add(file, to: bar)

        let edit = NSMenu(title: tr("menu.edit"))
        edit.addItem(withTitle: tr("menu.undo"), action: Selector(("undo:")), keyEquivalent: "z")
        let redo = edit.addItem(withTitle: tr("menu.redo"), action: Selector(("redo:")), keyEquivalent: "z")
        redo.keyEquivalentModifierMask = [.command, .shift]
        edit.addItem(.separator())
        edit.addItem(withTitle: tr("menu.cut"), action: #selector(NSText.cut(_:)), keyEquivalent: "x")
        edit.addItem(withTitle: tr("menu.copy"), action: #selector(NSText.copy(_:)), keyEquivalent: "c")
        edit.addItem(withTitle: tr("menu.paste"), action: #selector(NSText.paste(_:)), keyEquivalent: "v")
        edit.addItem(withTitle: tr("menu.select_all"), action: #selector(NSText.selectAll(_:)), keyEquivalent: "a")
        edit.addItem(.separator())
        edit.addItem(NSMenuItem(tr("files.copy_path"), key: "c", mods: [.command, .option]) { files?.copyPath() })
        edit.addItem(NSMenuItem(tr("menu.find"), key: "f") { App.main?.focusSearch() })
        add(edit, to: bar)

        let view = NSMenu(title: tr("menu.view"))
        view.addItem(NSMenuItem(tr("files.view_cards"), key: "1") { files?.setView("cards") })
        view.addItem(NSMenuItem(tr("files.view_list"), key: "2") { files?.setView("list") })
        view.addItem(.separator())
        view.addItem(NSMenuItem(tr("files.zoom_in"), key: "=") { files?.zoom(16) })
        view.addItem(NSMenuItem(tr("files.zoom_out"), key: "-") { files?.zoom(-16) })
        view.addItem(.separator())
        view.addItem(NSMenuItem(tr("files.split_toggle"), key: "\\") { page?.toggleSplit() })
        view.addItem(NSMenuItem(tr("files.toggle_hidden"), key: ".", mods: [.command, .shift]) {
            Prefs.showHidden.toggle()
            Theme.apply()
        })
        view.addItem(.separator())
        view.addItem(NSMenuItem(tr("common.refresh"), key: "r") { App.main?.reloadCurrent() })
        let sb = view.addItem(withTitle: tr("menu.toggle_sidebar"), action: #selector(NSSplitViewController.toggleSidebar(_:)), keyEquivalent: "s")
        sb.keyEquivalentModifierMask = [.command, .control]
        add(view, to: bar)

        let go = NSMenu(title: tr("menu.go"))
        go.addItem(NSMenuItem(tr("files.back"), key: "[") { files?.goBack() })
        go.addItem(NSMenuItem(tr("files.forward"), key: "]") { files?.goForward() })
        go.addItem(NSMenuItem(tr("files.up"), key: String(Character(UnicodeScalar(NSUpArrowFunctionKey)!))) { files?.goUp() })
        go.addItem(.separator())
        go.addItem(NSMenuItem(tr("nav.transfers"), key: "l", mods: [.command, .option]) { app?.show(page: "transfers") })
        go.addItem(NSMenuItem(tr("nav.trash")) { app?.show(page: "trash") })
        go.addItem(NSMenuItem(tr("nav.jobs")) { app?.show(page: "jobs") })
        add(go, to: bar)

        let win = NSMenu(title: tr("menu.window"))
        win.addItem(withTitle: tr("menu.minimize"), action: #selector(NSWindow.performMiniaturize(_:)), keyEquivalent: "m")
        win.addItem(withTitle: tr("menu.zoom"), action: #selector(NSWindow.performZoom(_:)), keyEquivalent: "")
        win.addItem(.separator())
        win.addItem(NSMenuItem(tr("files.prev_tab"), key: "{") { page?.nextTab(-1) })
        win.addItem(NSMenuItem(tr("files.next_tab"), key: "}") { page?.nextTab(1) })
        win.addItem(.separator())
        win.addItem(NSMenuItem(tr("menu.main_window"), key: "0") { app?.showMainWindow(nil) })
        win.addItem(withTitle: tr("menu.front"), action: #selector(NSApplication.arrangeInFront(_:)), keyEquivalent: "")
        add(win, to: bar)
        NSApp.windowsMenu = win

        let help = NSMenu(title: tr("menu.help"))
        help.addItem(NSMenuItem(tr("menu.help_site")) { app?.openHelp(nil) })
        help.addItem(NSMenuItem(tr("boot.view_log")) { app?.openConsoleLog() })
        add(help, to: bar)
        NSApp.helpMenu = help
        return bar
    }

    private static func add(_ m: NSMenu, to bar: NSMenu) {
        let it = NSMenuItem(title: m.title, action: nil, keyEquivalent: "")
        it.submenu = m
        bar.addItem(it)
    }
}

/// 菜单栏图标（desktop.md §7）：状态行、最近传输、挂载点与占位目录、Web 端、打开 / 设置 / 退出。
final class StatusItemController: NSObject, NSMenuDelegate {
    private var item: NSStatusItem?
    private var lastSymbol = ""

    override init() {
        super.init()
        AppState.shared.changed.on(self) { [weak self] in self?.refresh() }
        AppState.shared.uploads.changed.on(self) { [weak self] _ in self?.refreshIcon() }
    }

    func refresh() {
        if !Prefs.showStatusItem && Prefs.closeAction != "menubar" {
            if let it = item { NSStatusBar.system.removeStatusItem(it); item = nil }
            return
        }
        if item == nil {
            let it = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
            let menu = NSMenu()
            menu.delegate = self
            it.menu = menu
            it.button?.setAccessibilityLabel("LemuniDrive")
            item = it
            lastSymbol = ""
        }
        refreshIcon()
    }

    /// 图标变体：空闲 / 传输中 / 需要处理。模板图随菜单栏深浅变色。
    private func refreshIcon() {
        guard let b = item?.button else { return }
        let st = AppState.shared
        let s: String
        if !st.connected || st.authExpiredCount > 0 { s = "exclamationmark.triangle" }
        else if !st.running.isEmpty || !st.uploads.active.isEmpty { s = "arrow.up.arrow.down.circle" }
        else { s = "externaldrive.connected.to.line.below" }
        if s == lastSymbol { return }
        lastSymbol = s
        let img = sym(s, size: 15)
        img?.isTemplate = true
        b.image = img
    }

    func menuNeedsUpdate(_ menu: NSMenu) {
        fill(menu)
        // 打开菜单时刷新一次（desktop.md §7 数据来源）
        Task {
            await AppState.shared.refreshRunning()
            await AppState.shared.refreshMounts()
        }
    }

    /// 填充菜单（自测也用它生成菜单预览）。
    func fill(_ menu: NSMenu) {
        menu.removeAllItems()
        let st = AppState.shared
        let app = App.delegate
        menu.addItem(NSMenuItem(Self.statusLine(), symbol: st.connected ? "checkmark.circle" : "exclamationmark.triangle") {
            app?.show(page: st.authExpiredCount > 0 ? "storages" : "transfers")
        })
        // 最近传输（最多 5 项）
        let recent = Array((st.uploads.active.map(\.json) + st.running.values.sorted { $0["id"].str > $1["id"].str }).prefix(5))
        if !recent.isEmpty {
            menu.addItem(.separator())
            menu.addItem(menuHeader(tr("tray.recent")))
            for t in recent {
                let total = t["bytes_total"].double, done = t["bytes_done"].double
                let pct = total > 0 ? " \(Int(done / total * 100))%" : ""
                menu.addItem(NSMenuItem(TaskText.title(t) + pct, symbol: TaskText.symbol(t)) { app?.show(page: "transfers") })
            }
        }
        // 挂载点与占位目录
        let mounted = st.mounts.filter { $0["state"].str == "mounted" }
        if !mounted.isEmpty || !st.fpRoots.isEmpty {
            menu.addItem(.separator())
            menu.addItem(menuHeader(tr("tray.locations")))
            for m in mounted {
                let mp = m["mountpoint"].str
                menu.addItem(NSMenuItem(m["name"].string ?? Paths.base(mp), symbol: "externaldrive.connected.to.line.below") {
                    NSWorkspace.shared.open(URL(fileURLWithPath: mp))
                })
            }
            for r in st.fpRoots {
                menu.addItem(NSMenuItem(FileProviderDomains.displayName(for: r["path"].str), symbol: "icloud") {
                    app?.show(page: "files", path: r["path"].str)
                })
            }
        }
        // 暂停全部传输：内核还没有暂停（spec §8.2 暂停为二期），按 desktop.md §7 先隐藏
        // Web 端
        menu.addItem(.separator())
        let on = st.server["enabled"].bool
        let srv = NSMenuItem(tr("tray.server"), symbol: "globe") {
            Task {
                if !on && st.server["needs_setup"].bool { app?.showSettings("server"); return }
                do { _ = try await st.local.patch("/server", ["enabled": JSON(!on)]); await st.refreshServer() } catch { Dialog.error(error) }
            }
        }
        srv.state = on ? .on : .off
        menu.addItem(srv)
        if st.server["running"].bool {
            let url = Self.serverURL(st.server)
            menu.addItem(NSMenuItem(tr("tray.copy_url") + "  " + url, symbol: "doc.on.doc") { Clipboard.copy(url) })
        }
        menu.addItem(.separator())
        menu.addItem(NSMenuItem(tr("tray.open")) { app?.showMainWindow(nil) })
        menu.addItem(NSMenuItem(tr("menu.settings"), key: ",") { app?.showSettings() })
        menu.addItem(.separator())
        menu.addItem(NSMenuItem(tr("menu.quit"), key: "q") { NSApp.terminate(nil) })
        menu.addItem(NSMenuItem(tr("menu.quit_stop")) { app?.quitAndStopDaemon(nil) })
    }

    static func statusLine() -> String {
        let st = AppState.shared
        if !st.connected && !App.selftest { return tr("tray.stopped") }
        if st.authExpiredCount > 0 { return tr("tray.needs_login", ["n": st.authExpiredCount]) }
        let active = st.running.values.map { $0 } + st.uploads.active.map(\.json)
        if !active.isEmpty {
            let speed = active.reduce(0.0) { $0 + $1["speed"].double }
            return tr("tray.transferring", ["n": active.count, "speed": Fmt.speed(speed)]).trimmingCharacters(in: CharacterSet(charactersIn: "，, "))
        }
        return tr("tray.idle")
    }

    static func serverURL(_ s: JSON) -> String {
        if let p = s["public_url"].string, !p.isEmpty { return p }
        return "http://" + s["listen"].str
    }
}

/// 传输任务的显示文字（传输页与菜单栏共用）。
enum TaskText {
    static func title(_ t: JSON) -> String {
        let sp = t["spec"]
        let src = Paths.base(sp["src"].str), dst = sp["dst"].str
        switch sp["kind"].str {
        case "upload": return tr("task.upload", ["name": src])
        case "download": return tr("task.download", ["name": src])
        case "delete": return tr("task.delete", ["name": src])
        case "move": return tr("task.move", ["name": src, "dst": dst])
        case "sync": return tr("task.sync", ["name": src, "dst": dst])
        case "fetch_url": return tr("task.fetch", ["name": dst])
        case "share_save": return tr("task.share_save", ["dst": dst.isEmpty ? sp["target"].str : dst])
        default: return tr("task.copy", ["name": src, "dst": dst])
        }
    }

    /// 目标所在的存储与目录（下载是本机目录；删除没有目标）。
    static func destination(_ t: JSON) -> String {
        let sp = t["spec"], dst = sp["dst"].str
        let dir: String
        switch sp["kind"].str {
        case "delete": return ""
        case "download": return (Paths.parent(dst) as NSString).abbreviatingWithTildeInPath
        case "upload" where t["local"].bool: dir = dst // 界面里的上传记的就是目录
        case "sync": dir = dst
        case "share_save": dir = dst.isEmpty ? sp["target"].str : dst
        default: dir = Paths.parent(dst)
        }
        return Paths.components(dir).joined(separator: " / ")
    }

    static func symbol(_ t: JSON) -> String {
        switch t["spec"]["kind"].str {
        case "upload": return "arrow.up.circle"
        case "download": return "arrow.down.circle"
        case "delete": return "trash.circle"
        case "move": return "arrow.right.circle"
        case "sync": return "arrow.triangle.2.circlepath.circle"
        case "share_save": return "tray.and.arrow.down"
        default: return "doc.on.doc"
        }
    }

    static func state(_ t: JSON) -> String { tr("task.state." + (t["state"].string ?? "queued")) }
}

/// 菜单里的小标题（NSMenuItem.sectionHeader 要 macOS 14，这里用不可点的项代替）。
func menuHeader(_ title: String) -> NSMenuItem {
    let it = NSMenuItem(title: title, action: nil, keyEquivalent: "")
    it.isEnabled = false
    it.attributedTitle = NSAttributedString(string: title, attributes: [.font: NSFont.systemFont(ofSize: 11, weight: .semibold), .foregroundColor: NSColor.secondaryLabelColor])
    return it
}
