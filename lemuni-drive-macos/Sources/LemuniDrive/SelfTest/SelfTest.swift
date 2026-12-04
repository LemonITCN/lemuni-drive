import AppKit
import LemuniDriveKit

/// --selftest <输出目录>（docs/desktop.md §11）：
/// 用临时数据目录拉起真实的内核守护进程（daemon --detach --data <临时目录>），经本机控制通道建示例数据
/// （local 驱动指向自测代码写出的固定示例文件树），依次打开每个页面与对话框，离屏渲染成 PNG：
/// 中文 / 英文各一套（<页>.<语言>.png），另出深色外观（<页>.<语言>.dark.png），写 report.json（每页是否成功、缺失的翻译键）。
/// 窗口绝不上屏（激活策略 .prohibited、窗口不 orderFront，用 bitmapImageRepForCachingDisplay 取图）；结束时停止临时守护进程并删除临时目录。
final class SelfTestDelegate: NSObject, NSApplicationDelegate {
    let outDir: String
    init(outDir: String) { self.outDir = outDir }
    func applicationDidFinishLaunching(_ notification: Notification) {
        Task { await SelfTest.run(outDir: outDir) }
    }
}

enum SelfTest {
    struct Shot { var name: String; var file: String; var ok: Bool; var error: String; var ms: Int }
    nonisolated(unsafe) static var shots: [Shot] = []
    static var out = URL(fileURLWithPath: ".")
    static var lang = "zh-CN"

    static func run(outDir: String) async {
        out = URL(fileURLWithPath: outDir)
        try? FileManager.default.createDirectory(at: out, withIntermediateDirectories: true)
        // Unix socket 路径上限 103 字节：临时目录放在短路径下
        var base = NSTemporaryDirectory()
        if base.utf8.count > 60 { base = "/tmp/" }
        let data = URL(fileURLWithPath: base).appendingPathComponent("lmdst." + String(UUID().uuidString.prefix(8)))
        try? FileManager.default.createDirectory(at: data, withIntermediateDirectories: true)
        let st = AppState.shared
        st.use(dataDir: data.path)
        var fatal = ""
        L10n.set("zh-CN")
        if st.corePath == nil {
            fatal = "找不到内核：请设置 LEMUNI_CORE，或在打包好的 LemuniDrive.app 里运行"
        } else {
            switch await Boot.connect() {
            case .ready: break
            case .blocked(_, let m, let d): fatal = m + " " + d
            }
        }
        if fatal.isEmpty {
            do {
                try await seed(data)
            } catch {
                fatal = "示例数据：" + errText(error)
            }
        }
        if fatal.isEmpty {
            st.connected = true
            for l in ["zh-CN", "en"] {
                lang = l
                L10n.set(l)
                await st.refreshSummary()
                await st.loadDrivers()
                await pages()
            }
            _ = try? await st.local.post("/daemon/stop")
            _ = await DaemonControl.waitGone(socket: st.socketPath, timeout: 10)
        }
        writeReport(fatal: fatal)
        try? FileManager.default.removeItem(at: data)
        let ok = fatal.isEmpty && shots.allSatisfy(\.ok) && L10n.missing().values.allSatisfy(\.isEmpty) && L10n.unknown.isEmpty
        print("selftest: \(shots.filter(\.ok).count)/\(shots.count) 张图，输出 \(out.path)" + (fatal.isEmpty ? "" : "，失败：\(fatal)"))
        exit(ok ? 0 : 1)
    }

    // MARK: 示例数据

    static func write(_ dir: URL, _ rel: String, _ content: Data) throws {
        let u = dir.appendingPathComponent(rel)
        try FileManager.default.createDirectory(at: u.deletingLastPathComponent(), withIntermediateDirectories: true)
        try content.write(to: u)
    }

    /// 固定内容的示例图片（渐变色块，不依赖外部文件）。
    static func png(_ hue: CGFloat) -> Data {
        let size = NSSize(width: 160, height: 120)
        let img = NSImage(size: size, flipped: false) { r in
            NSGradient(starting: NSColor(hue: hue, saturation: 0.55, brightness: 0.95, alpha: 1),
                       ending: NSColor(hue: hue + 0.1, saturation: 0.7, brightness: 0.6, alpha: 1))?.draw(in: r, angle: 35)
            return true
        }
        guard let tiff = img.tiffRepresentation, let rep = NSBitmapImageRep(data: tiff) else { return Data() }
        return rep.representation(using: .png, properties: [:]) ?? Data()
    }

    static func seed(_ data: URL) async throws {
        let api = AppState.shared.local
        let ws = data.appendingPathComponent("sample/workspace")
        let ar = data.appendingPathComponent("sample/archive")
        let text = { (s: String) in Data(s.utf8) }
        try write(ws, "README.md", text("# LemuniDrive\n\nSelf-test sample workspace.\n"))
        try write(ws, "Documents/Q4 Report.md", text("# Q4 Report\n\n| Item | Value |\n|---|---|\n| Revenue | 1,280,000 |\n"))
        try write(ws, "Documents/Meeting Notes.txt", text("2026-12-01 weekly sync\n- storage migration\n- MCP tokens\n"))
        try write(ws, "Documents/Budget 2027.csv", text("month,amount\n2027-01,12000\n2027-02,13500\n"))
        try write(ws, "Documents/old-notes.txt", text("old notes\n"))
        try write(ws, "Photos/Harbor.png", png(0.55))
        try write(ws, "Photos/Sunset.png", png(0.05))
        try write(ws, "Photos/Forest.png", png(0.3))
        try write(ws, "Photos/draft.png", png(0.8))
        try write(ws, "Code/main.go", text("package main\n\nfunc main() {}\n"))
        try write(ws, "Code/build.sh", text("#!/bin/sh\necho build\n"))
        try write(ws, "Installer.zip", Data(repeating: 0x5A, count: 2_400_000))
        try write(ws, "Presentation.key", Data(repeating: 0x11, count: 860_000))
        try write(ar, "2025/summary.pdf", Data(repeating: 0x25, count: 120_000))
        _ = try await api.patch("/settings", ["local_allowed_roots": JSON([data.appendingPathComponent("sample").path])])
        _ = try await api.post("/storages", ["name": "Workspace", "driver": "local", "config": ["root": JSON(ws.path)]])
        _ = try await api.post("/storages", ["name": "Archive", "driver": "local", "config": ["root": JSON(ar.path)], "read_only": false])
        _ = try await api.post("/fs/delete", ["path": "/Workspace/Documents/old-notes.txt"])
        _ = try await api.post("/fs/delete", ["path": "/Workspace/Photos/draft.png"])
        let t = try await api.post("/tasks", ["kind": "copy", "src": "/Workspace/Documents", "dst": "/Archive/Documents", "conflict": "overwrite"])
        _ = try? await api.get("/tasks/\(t["id"].str)/wait", ["timeout": "10"], timeout: 20)
        _ = try? await api.post("/tasks", ["kind": "copy", "src": "/Workspace/Missing", "dst": "/Archive/Missing"])
        _ = try await api.post("/jobs", ["name": "Nightly backup", "kind": "backup", "src": "/Workspace/Documents", "dst": "/Archive/Backups",
                                         "interval": 86400, "keep_count": 7, "enabled": true])
        _ = try await api.post("/jobs", ["name": "Photo sync", "kind": "sync", "src": "/Workspace/Photos", "dst": "/Archive/Photos",
                                         "cron": "0 2 * * *", "mirror": true, "enabled": true])
        _ = try await api.post("/admin/users", ["username": "alice", "display_name": "Alice", "password": "Selftest-Strong-Pass-1"])
        let bob = try await api.post("/admin/users", ["username": "bob", "display_name": "Bob", "password": "Selftest-Strong-Pass-2"])
        _ = try? await api.put("/admin/users/\(bob["id"].int)/grants", ["items": [["path": "/Workspace", "perm": "write"], ["path": "/Archive/2025", "perm": "read"]]])
        _ = try await api.post("/me/tokens", ["name": "Claude Code", "scope": ["storages": [["path": "/", "perm": "write"]], "host_paths": [], "manage": false, "purge": false]])
        _ = try await api.post("/me/tokens", ["name": "Cursor", "scope": ["storages": [["path": "/Workspace", "perm": "read"]], "host_paths": [], "manage": true, "purge": false]])
        let root = try await api.post("/fp/roots", ["path": "/Workspace"])
        AppState.shared.fpRoots = [root]
        // 一个进行中的上传（界面里的传输；不真正传输，只用于画进度）
        let j = LocalJob(kind: "upload", name: "Holiday Video.mov", remote: "/Workspace/Videos", local: NSHomeDirectory() + "/Movies/Holiday Video.mov")
        j.total = 734_003_200
        j.done = 281_018_368
        j.files = 1
        AppState.shared.uploads.inject(j)
    }

    // MARK: 取图

    static func snapshot(_ view: NSView, _ name: String, window: NSWindow? = nil) async {
        for dark in [false, true] {
            let t0 = Date()
            let file = "\(name).\(lang)\(dark ? ".dark" : "").png"
            let appearance = NSAppearance(named: dark ? .darkAqua : .aqua)
            window?.appearance = appearance
            view.appearance = appearance
            NSApp.appearance = appearance
            await settle(120)
            refresh(view)
            view.layoutSubtreeIfNeeded()
            view.displayIfNeeded()
            guard view.bounds.width > 0, view.bounds.height > 0, let rep = view.bitmapImageRepForCachingDisplay(in: view.bounds) else {
                shots.append(Shot(name: name, file: "", ok: false, error: "empty view", ms: 0)); continue
            }
            view.cacheDisplay(in: view.bounds, to: rep)
            // 叠在窗口背景色上（对话框与整窗说明的视图本身不画背景，透明处在深色下会变成白底）
            let flat = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: rep.pixelsWide, pixelsHigh: rep.pixelsHigh, bitsPerSample: 8,
                                        samplesPerPixel: 4, hasAlpha: true, isPlanar: false, colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0)
            if let flat {
                flat.size = rep.size
                NSGraphicsContext.saveGraphicsState()
                NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: flat)
                (appearance ?? NSAppearance.currentDrawing()).performAsCurrentDrawingAppearance {
                    NSColor.windowBackgroundColor.setFill()
                    NSRect(origin: .zero, size: rep.size).fill()
                }
                rep.draw(in: NSRect(origin: .zero, size: rep.size), from: .zero, operation: .sourceOver, fraction: 1, respectFlipped: true, hints: nil)
                NSGraphicsContext.restoreGraphicsState()
            }
            do {
                guard let png = (flat ?? rep).representation(using: .png, properties: [:]) else { throw NSError(domain: "png", code: 1) }
                try png.write(to: out.appendingPathComponent(file))
                shots.append(Shot(name: name, file: file, ok: true, error: "", ms: Int(Date().timeIntervalSince(t0) * 1000)))
            } catch {
                shots.append(Shot(name: name, file: "", ok: false, error: error.localizedDescription, ms: 0))
            }
        }
    }

    /// 外观切换后让表格等重新取色（层缓存的内容不会自己更新）。
    static func refresh(_ v: NSView) {
        v.needsDisplay = true
        v.needsLayout = true
        if let t = v as? NSTableView { t.reloadData() }
        if let c = v as? NSCollectionView { c.reloadData() }
        if let o = v as? NSOutlineView { o.reloadData() }
        for s in v.subviews { refresh(s) }
    }

    static func settle(_ ms: UInt64 = 300) async { try? await Task.sleep(nanoseconds: ms * 1_000_000) }

    static func wait(_ timeout: Double = 15, _ cond: () -> Bool) async -> Bool {
        let end = Date().addingTimeInterval(timeout)
        while Date() < end {
            if cond() { return true }
            try? await Task.sleep(nanoseconds: 60_000_000)
        }
        return cond()
    }

    static func fail(_ name: String, _ err: String) { shots.append(Shot(name: name, file: "", ok: false, error: err, ms: 0)) }

    // MARK: 页面

    static func pages() async {
        let w = MainWindowController(offscreen: true)
        guard let win = w.window else { return }
        win.setContentSize(NSSize(width: 1180, height: 740))
        _ = win.contentView
        // 整个窗口（含标题栏工具栏）：取主题框架视图
        let frame = win.contentView?.superview ?? win.contentView!
        Prefs.d.set("list", forKey: "file_view")

        func page(_ id: String, path: String? = nil, name: String) async {
            w.show(id, path: path)
            let p = w.page(id)
            _ = p.view
            if !(await wait { p.ready }) { fail(name, "timeout") ; return }
            await settle(350)
            win.layoutIfNeeded()
            await snapshot(frame, name, window: win)
        }

        await page("files", path: "/", name: "01-files-root")
        await page("files", path: "/Workspace", name: "02-files-list")
        if let f = w.page("files") as? FilesPage {
            f.setViewMode("icons")
            await settle(300)
            await snapshot(frame, "03-files-icons", window: win)
            f.setViewMode("list")
            f.navigate("/Workspace/Photos")
            _ = await wait { f.ready }
            await settle(200)
            f.search("o")
            _ = await wait { f.ready }
            await settle(400)
            await snapshot(frame, "04-files-search", window: win)
            f.navigate("/Workspace")
            _ = await wait { f.ready }
            if let e = (try? await AppState.shared.local.get("/fs/stat", ["path": "/Workspace/Documents/Q4 Report.md"])) {
                await sheet(InfoSheet(entry: e), "05-file-info")
            }
            await sheet(ShareSheet(paths: ["/Workspace/Documents/Q4 Report.md"]), "05b-share")
            await sheet(RemotePicker(title: tr("files.copy_to"), start: "/Archive", ok: tr("files.copy")), "05c-folder-picker", wait: 900)
        }
        await page("transfers", name: "06-transfers")
        await page("trash", name: "07-trash")
        await page("jobs", name: "08-jobs")
        if let j = (try? await AppState.shared.local.get("/jobs"))?.items.first {
            await sheet(JobEditor(job: j), "08b-job-editor")
            await sheet(JobRunsSheet(job: j), "08c-job-runs", wait: 600)
        }
        await page("storages", name: "09-storages")
        if let s3 = AppState.shared.drivers.first(where: { $0["id"].str == "s3" }) {
            await sheet(StorageEditor(driver: s3, storage: nil), "09b-storage-s3")
        } else { fail("09b-storage-s3", "no s3 driver") }
        if let bd = AppState.shared.drivers.first(where: { $0["id"].str == "baidu" }) {
            await sheet(StorageEditor(driver: bd, storage: nil), "09c-storage-baidu")
        }
        let login = LoginDialog(storageID: nil, driver: "baidu", config: nil)
        login.fixedStep = ["kind": "qrcode", "qr_content": "https://lemuni-drive.invalid/selftest-login", "status": "waiting",
                           "expires_at": JSON(JSONDate.format(Date().addingTimeInterval(118)))]
        await sheet(login, "09d-login-qrcode")
        let urlStep = LoginDialog(storageID: nil, driver: "baidu", config: nil)
        urlStep.fixedStep = ["kind": "url", "url": "https://openapi.baidu.com/device", "user_code": "K7Q2-M9XD",
                             "message": JSON(tr("storages.open_url_hint")), "expires_at": JSON(JSONDate.format(Date().addingTimeInterval(540)))]
        await sheet(urlStep, "09e-login-device-code")
        await page("mounts", name: "10-mounts")
        await sheet(MountEditor(), "10b-mount-editor", wait: 600)
        await page("remotes", name: "11-remotes")
        await sheet(RemoteEditor(remote: nil), "11b-remote-add")
        await page("users", name: "12-users")
        if let bob = (try? await AppState.shared.local.get("/admin/users"))?.items.first(where: { $0["username"].str == "bob" }) {
            await sheet(GrantsSheet(title: tr("users.grants_title", ["name": "bob"]), load: {
                try await AppState.shared.local.get("/admin/users/\(bob["id"].int)/grants").items
            }, save: { _ in }), "12b-grants", wait: 600)
        }
        await page("tokens", name: "13-tokens")
        await sheet(TokenEditor(token: nil), "13b-token-new", wait: 500)
        if let t = (try? await AppState.shared.local.get("/me/tokens"))?.items.first {
            await sheet(TokenCreatedSheet(token: "lmd_SELFTESTxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx", item: t), "13c-token-created")
        }
        await page("audit", name: "14-audit")
        await page("settings", name: "15-settings-general")
        if let s = w.page("settings") as? SettingsPage {
            s.select(tab: "core")
            await settle(500)
            await snapshot(frame, "15b-settings-core", window: win)
            s.select(tab: "server")
            await settle(500)
            await snapshot(frame, "15c-settings-server", window: win)
            s.select(tab: "general")
        }
        let wiz = SetupWizard()
        await sheet(wiz, "15d-setup-account")
        wiz.show(step: .totp, secret: "JBSWY3DPEHPK3PXPJBSWY3DP", uri: "otpauth://totp/LemuniDrive:admin?secret=JBSWY3DPEHPK3PXPJBSWY3DP&issuer=LemuniDrive")
        await sheet(wiz, "15e-setup-totp", reuse: true)
        wiz.show(step: .codes, codes: (1...10).map { String(format: "selft-%05d", $0 * 7919 % 100000) })
        await sheet(wiz, "15f-setup-codes", reuse: true)
        await page("about", name: "16-about")
        await menuPreview()
        await blocked()
        // 管理服务器模式的横条（不真正连接服务器：只画外观）
        AppState.shared.manage(["id": 999, "name": "nas-home", "url": "https://nas.example.com"])
        w.content.refreshBanners()
        w.sidebar.reload()
        await settle(200)
        await snapshot(frame, "19-managing-banner", window: win)
        AppState.shared.manage(nil)
        win.close()
    }

    private static var sheetWindows: [ObjectIdentifier: NSWindow] = [:]

    /// 对话框：放进一个不上屏的窗口取图。
    static func sheet(_ vc: SheetController, _ name: String, wait ms: UInt64 = 350, reuse: Bool = false) async {
        let w: NSWindow
        if reuse, let old = sheetWindows[ObjectIdentifier(vc)] { w = old } else {
            w = NSWindow(contentViewController: vc)
            w.styleMask = [.titled]
            sheetWindows[ObjectIdentifier(vc)] = w
        }
        _ = vc.view
        vc.view.layoutSubtreeIfNeeded()
        w.setContentSize(vc.view.fittingSize)
        await settle(ms)
        vc.view.layoutSubtreeIfNeeded()
        w.setContentSize(vc.view.fittingSize)
        await snapshot(vc.view, name, window: w)
    }

    /// 菜单栏菜单的预览：菜单本身不能离屏绘制，按同一份 NSMenu 画成列表。
    static func menuPreview() async {
        let sc = StatusItemController()
        let menu = NSMenu()
        sc.fill(menu)
        let v = MenuPreview(menu: menu)
        let w = NSWindow(contentRect: NSRect(origin: .zero, size: v.fittingSize), styleMask: [.borderless], backing: .buffered, defer: true)
        w.contentView = v
        await snapshot(v, "17-menubar", window: w)
    }

    static func blocked() async {
        let vc = BlockedController(kind: "upgrade_daemon", message: tr("boot.upgrade_daemon", ["version": "0.1.0"]), detail: "/usr/local/bin/lemuni-drive")
        let w = NSWindow(contentViewController: vc)
        w.styleMask = [.titled, .closable]
        w.setContentSize(NSSize(width: 720, height: 460))
        await snapshot(w.contentView!, "18-handshake-blocked", window: w)
    }

    // MARK: 报告

    static func writeReport(fatal: String) {
        var pages: [JSON] = []
        for s in shots { pages.append(["name": JSON(s.name), "file": JSON(s.file), "ok": JSON(s.ok), "error": JSON(s.error), "ms": JSON(s.ms)]) }
        let missing = L10n.missing()
        let r: JSON = [
            "app": "LemuniDrive", "version": JSON(App.version), "platform": "macos",
            "ok": JSON(fatal.isEmpty && shots.allSatisfy(\.ok) && missing.values.allSatisfy(\.isEmpty) && L10n.unknown.isEmpty),
            "fatal": JSON(fatal), "pages": .array(pages),
            "missing_keys": ["zh-CN": JSON(missing["zh-CN"] ?? []), "en": JSON(missing["en"] ?? [])],
            "unknown_keys": JSON(L10n.unknown.sorted()),
        ]
        try? r.data(pretty: true).write(to: out.appendingPathComponent("report.json"))
    }
}

/// 菜单预览视图（只用于自测出图）。
final class MenuPreview: NSView {
    init(menu: NSMenu) {
        super.init(frame: .zero)
        let box = NSBox()
        box.boxType = .custom
        box.cornerRadius = 8
        box.borderColor = .separatorColor
        box.borderWidth = 1
        box.fillColor = .windowBackgroundColor
        box.titlePosition = .noTitle
        var rows: [NSView] = []
        for it in menu.items {
            if it.isSeparatorItem { rows.append(UI.separator()); continue }
            let title = UI.label(it.title, size: 13, color: it.isEnabled || it.action != nil ? .labelColor : .secondaryLabelColor)
            var views: [NSView] = []
            let check = NSImageView(image: (it.state == .on ? sym("checkmark", size: 11) : nil) ?? NSImage())
            check.widthAnchor.constraint(equalToConstant: 14).isActive = true
            views.append(check)
            let icon = NSImageView(image: it.image ?? NSImage())
            icon.widthAnchor.constraint(equalToConstant: 18).isActive = true
            views += [icon, title, UI.spacer()]
            if !it.keyEquivalent.isEmpty { views.append(UI.secondary("⌘" + it.keyEquivalent.uppercased(), size: 12)) }
            rows.append(UI.hstack(views, spacing: 6))
        }
        let stack = UI.vstack(rows, spacing: 6)
        for r in rows { r.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true }
        UI.pin(stack, in: box.contentView!, insets: NSEdgeInsets(top: 8, left: 6, bottom: 8, right: 14))
        UI.pin(box, in: self, insets: NSEdgeInsets(top: 10, left: 10, bottom: 10, right: 10))
        widthAnchor.constraint(equalToConstant: 360).isActive = true
    }
    required init?(coder: NSCoder) { fatalError() }
}

extension UploadManager {
    /// 自测：放进一项不真正传输的界面传输。
    func inject(_ j: LocalJob) { setJobs([j] + jobs) }
}
