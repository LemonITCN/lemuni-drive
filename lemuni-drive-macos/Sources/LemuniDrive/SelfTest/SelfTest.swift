import AppKit
import LemuniDriveKit
import WebKit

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
        // 偏好用临时的域：不碰用户的偏好（标签页、外观等）
        let suite = "cn.lemonit.lemunidrive.selftest"
        UserDefaults().removePersistentDomain(forName: suite)
        if let d = UserDefaults(suiteName: suite) { Prefs.d = d }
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
        try? FileManager.default.removeItem(at: PreviewCache.dir)
        UserDefaults().removePersistentDomain(forName: suite)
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
        try write(ws, "Contract.pdf", Data(repeating: 0x25, count: 340_000))
        try write(ws, "Song.mp3", Data(repeating: 0x33, count: 4_200_000))
        try write(ws, ".hidden-config", text("secret=1\n"))
        try FileManager.default.createDirectory(at: ws.appendingPathComponent("Empty"), withIntermediateDirectories: true)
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

        func page(_ id: String, path: String? = nil, name: String) async {
            w.show(id, path: path)
            let p = w.page(id)
            _ = p.view
            if !(await wait { p.ready }) { fail(name, "timeout") ; return }
            await settle(350)
            win.layoutIfNeeded()
            await snapshot(frame, name, window: win)
        }

        Prefs.defaultView = "cards"
        ViewMemory.reset()
        await page("files", path: "/Workspace", name: "01-files-cards")
        if let f = w.page("files") as? FilesPage, let pane = f.pane {
            func shot(_ name: String, _ ms: UInt64 = 300) async {
                _ = await wait { f.ready }
                await settle(ms)
                win.layoutIfNeeded()
                await snapshot(frame, name, window: win)
            }
            pane.setView("list")
            await shot("02-files-list")
            pane.setView("cards")
            pane.setCardSize(96)
            await shot("03-files-cards-small")
            pane.setCardSize(232)
            await shot("03b-files-cards-large")
            pane.navigate("/Workspace/Photos")
            _ = await wait { f.ready }
            pane.setCardSize(176)
            _ = await wait(20) { ThumbCache.shared.idle }
            await shot("03c-files-photos", 500)
            pane.navigate("/Workspace")
            _ = await wait { f.ready }
            pane.setCardSize(148)
            pane.setView("list")
            pane.searchFor("o")
            await shot("04-files-search", 400)
            pane.navigate("/Workspace/Empty")
            await shot("04b-files-empty")
            pane.navigate("/Workspace/No Such Folder")
            await shot("04c-files-error")
            // 加载骨架（卡片 / 列表）与「仍在读取」
            pane.navigate("/Workspace")
            _ = await wait { f.ready }
            pane.setView("cards")
            pane.showSkeleton()
            await settle(150)
            await snapshot(frame, "04d-skeleton-cards", window: win)
            pane.setView("list")
            pane.showSkeleton()
            pane.showSlowForTest()
            await settle(150)
            await snapshot(frame, "04e-skeleton-list-slow", window: win)
            pane.setView("cards")
            pane.reload()
            _ = await wait { f.ready }
            // 两个标签 + 左右分屏（左卡片、右列表）
            f.newTab(path: "/Archive/Documents")
            _ = await wait { f.ready }
            f.selectTab(0)
            f.toggleSplit()
            if let right = f.pane {
                right.navigate("/Archive")
                _ = await wait { f.ready }
                right.setView("list")
            }
            await shot("04f-files-split-tabs", 400)
            f.toggleSplit()
            let p2 = f.pane ?? pane
            // 账号型存储：第一层是存储桶（内核还没有账号型驱动时用固定数据画）
            let account: JSON = ["name": "Tencent Cloud", "path": "/Tencent Cloud", "kind": "storage", "driver": "cos_account", "status": "ok", "is_dir": true]
            let roots = AppState.shared.rootEntries
            AppState.shared.rootEntries = roots + [account]
            w.sidebar.setInfo("/Tencent Cloud", ["buckets": 4])
            w.sidebar.reload(force: true)
            let rows: [(String, String, String, String)] = [
                ("media-assets-1250000000", "ap-guangzhou", "STANDARD", "2024-03-18T09:12:00Z"),
                ("backup-cold-1250000000", "ap-shanghai", "ARCHIVE", "2023-11-02T16:40:00Z"),
                ("logs-1250000000", "ap-beijing", "STANDARD_IA", "2025-06-21T02:05:00Z"),
                ("web-static-1250000000", "ap-hongkong", "STANDARD", "2026-01-09T11:30:00Z"),
            ]
            var buckets: [JSON] = []
            for r in rows {
                var e: JSON = ["is_dir": true, "size": 0]
                e["name"] = JSON(r.0)
                e["path"] = JSON("/Tencent Cloud/" + r.0)
                var x: JSON = [:]
                x["region"] = JSON(r.1)
                x["storage_class"] = JSON(r.2)
                x["created"] = JSON(r.3)
                e["extra"] = x
                buckets.append(e)
            }
            p2.setView("cards")
            p2.showFixture(path: "/Tencent Cloud", entries: buckets)
            w.sidebar.select(path: "/Tencent Cloud")
            await settle(300)
            await snapshot(frame, "04g-files-buckets", window: win)
            p2.setView("list")
            await settle(200)
            await snapshot(frame, "04h-files-buckets-list", window: win)
            AppState.shared.rootEntries = roots
            w.sidebar.reload(force: true)
            // 用户自定义外观：海蓝 + 紧凑 + 不显示扩展名
            Prefs.accent = .ocean
            Prefs.density = "compact"
            Prefs.showExtensions = false
            Theme.apply()
            p2.navigate("/Workspace/Documents")
            p2.setView("list")
            await shot("04i-files-custom-compact", 400)
            p2.setView("cards")
            await shot("04j-files-custom-cards", 300)
            Prefs.accent = .lime
            Prefs.density = "comfortable"
            Prefs.showExtensions = true
            Theme.apply()
            p2.navigate("/Workspace")
            _ = await wait { f.ready }
            if let e = (try? await AppState.shared.local.get("/fs/stat", ["path": "/Workspace/Documents/Q4 Report.md"])) {
                await sheet(InfoSheet(entry: e), "05-file-info")
            }
            await sheet(ShareSheet(paths: ["/Workspace/Documents/Q4 Report.md"]), "05b-share")
            await sheet(RemotePicker(title: tr("files.copy_to"), start: "/Archive", ok: tr("files.copy")), "05c-folder-picker", wait: 900)
            await deleteDialogs()
        }
        await clipboardCheck()
        await shareDialogs()
        await linkTests(w: w, frame: frame)
        await updateDialogs()
        await page("transfers", name: "06-transfers")
        await page("trash", name: "07-trash")
        await page("jobs", name: "08-jobs")
        if let j = (try? await AppState.shared.local.get("/jobs"))?.items.first {
            await sheet(JobEditor(job: j), "08b-job-editor")
            await sheet(JobRunsSheet(job: j), "08c-job-runs", wait: 600)
        }
        // 设置窗口（docs/desktop.md §6.1）：存储、挂载、远程服务器等管理页都在这里
        let sw = SettingsWindowController(offscreen: true)
        guard let swin = sw.window else { return }
        swin.setContentSize(NSSize(width: 940, height: 620))
        let sframe = swin.contentView?.superview ?? swin.contentView!
        func tab(_ id: String, name: String) async {
            sw.select(id)
            let p = sw.page(id)
            _ = p.view
            if !(await wait { p.ready }) { fail(name, "timeout"); return }
            await settle(350)
            swin.layoutIfNeeded()
            await snapshot(sframe, name, window: swin)
        }
        await tab("storages", name: "09-settings-storages")
        await storageForms()
        await tab("mounts", name: "10-settings-mounts")
        await sheet(MountEditor(), "10b-mount-editor", wait: 600)
        await tab("remotes", name: "11-settings-remotes")
        await sheet(RemoteEditor(remote: nil), "11b-remote-add")
        await tab("users", name: "12-settings-users")
        if let bob = (try? await AppState.shared.local.get("/admin/users"))?.items.first(where: { $0["username"].str == "bob" }) {
            await sheet(GrantsSheet(title: tr("users.grants_title", ["name": "bob"]), load: {
                try await AppState.shared.local.get("/admin/users/\(bob["id"].int)/grants").items
            }, save: { _ in }), "12b-grants", wait: 600)
        }
        await tab("tokens", name: "13-settings-tokens")
        await sheet(TokenEditor(token: nil), "13b-token-new", wait: 500)
        if let t = (try? await AppState.shared.local.get("/me/tokens"))?.items.first {
            await sheet(TokenCreatedSheet(token: "lmd_SELFTESTxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx", item: t), "13c-token-created")
        }
        await tab("audit", name: "14-settings-audit")
        await tab("general", name: "15-settings-general")
        await tab("appearance", name: "15a-settings-appearance")
        await tab("advanced", name: "15b-settings-advanced")
        await tab("server", name: "15c-settings-server")
        let wiz = SetupWizard()
        await sheet(wiz, "15d-setup-account")
        wiz.show(step: .totp, secret: "JBSWY3DPEHPK3PXPJBSWY3DP", uri: "otpauth://totp/LemuniDrive:admin?secret=JBSWY3DPEHPK3PXPJBSWY3DP&issuer=LemuniDrive")
        await sheet(wiz, "15e-setup-totp", reuse: true)
        wiz.show(step: .codes, codes: (1...10).map { String(format: "selft-%05d", $0 * 7919 % 100000) })
        await sheet(wiz, "15f-setup-codes", reuse: true)
        await tab("about", name: "16-settings-about")
        await menuPreview()
        await blocked()
        // 管理服务器模式的横条（不真正连接服务器：只画外观）
        AppState.shared.manage(["id": 999, "name": "nas-home", "url": "https://nas.example.com"])
        w.content.refreshBanners()
        w.sidebar.reload()
        await settle(200)
        await snapshot(frame, "19-managing-banner", window: win)
        sw.refreshBanners()
        await settle(200)
        await snapshot(sframe, "19b-settings-managing", window: swin)
        AppState.shared.manage(nil)
        sw.refreshBanners()
        swin.close()
        win.close()
    }

    /// 复制粘贴（design.md §7），不出图只记结果：
    ///   存储 → 访达：私有剪贴板里的条目带 LemuniDrive 类型，读 public.file-url 时才下载（文件与文件夹）；
    ///   存储 → 存储：粘贴走 /fs/copy，目标里出现副本。用私有剪贴板，不碰用户的剪贴板。
    static func clipboardCheck() async {
        let name = "07z-clipboard"
        let api = AppState.shared.local
        let pb = NSPasteboard(name: .init("cn.lemonit.lemunidrive.selftest." + UUID().uuidString))
        defer { pb.releaseGlobally() }
        guard let f = try? await api.get("/fs/stat", ["path": "/Workspace/Documents/Budget 2027.csv"]),
              let d = try? await api.get("/fs/stat", ["path": "/Workspace/Code"]) else { fail(name, "stat failed"); return }
        FileClipboard.write([f, d], cut: false, api: api, to: pb)
        guard let got = FileClipboard.entries(pb), got.entries.map({ $0["path"].str }) == [f["path"].str, d["path"].str], !got.cut else {
            fail(name, "entry type missing"); return
        }
        guard (pb.types ?? []).contains(.fileURL) else { fail(name, "file-url not promised"); return }
        let urls = (pb.readObjects(forClasses: [NSURL.self], options: [.urlReadingFileURLsOnly: true]) as? [URL]) ?? []
        guard urls.count == 2,
              let csv = try? String(contentsOf: urls[0], encoding: .utf8), csv.hasPrefix("month,amount"),
              FileManager.default.fileExists(atPath: urls[1].appendingPathComponent("main.go").path) else {
            fail(name, "lazy files not provided: \(urls.map(\.path))"); return
        }
        for u in urls { try? FileManager.default.removeItem(at: u.deletingLastPathComponent()) }
        let n = await FileOps.transfer([f], to: "/Archive", move: false, api: api, window: nil)
        // 跨存储的复制由内核转为传输任务：等它完成
        var copied = false
        for _ in 0..<100 where n == 1 && !copied {
            copied = (try? await api.get("/fs/stat", ["path": "/Archive/Budget 2027.csv"])) != nil
            if !copied { await settle(100) }
        }
        guard copied else { fail(name, "fs/copy paste failed (started \(n))"); return }
        _ = try? await api.post("/fs/delete", ["path": "/Archive/Budget 2027.csv"])
        // 访达 → 存储：剪贴板里的本机文件作为 upload 传输任务上传
        let local = URL(fileURLWithPath: NSTemporaryDirectory()).appendingPathComponent("lmd-paste-\(UUID().uuidString.prefix(8)).txt")
        try? Data("pasted from Finder\n".utf8).write(to: local)
        defer { try? FileManager.default.removeItem(at: local) }
        pb.clearContents()
        pb.writeObjects([local as NSURL])
        let msg = await FileClipboard.paste(into: "/Archive", api: api, existing: nil, window: nil, from: pb)
        var uploaded = false
        for _ in 0..<100 where !msg.isEmpty && !uploaded {
            uploaded = (try? await api.get("/fs/stat", ["path": "/Archive/" + local.lastPathComponent])) != nil
            if !uploaded { await settle(100) }
        }
        guard uploaded else { fail(name, "upload paste failed: \(msg)"); return }
        _ = try? await api.post("/fs/delete", ["path": JSON("/Archive/" + local.lastPathComponent)])
        shots.append(Shot(name: name, file: "", ok: true, error: "", ms: 0))
    }

    private static var sheetWindows: [ObjectIdentifier: NSWindow] = [:]

    /// 对话框：放进一个不上屏的窗口取图。
    /// 删除确认框：内核实际返回（自测存储是本机目录 → 模拟回收站）、网盘自带回收站、混合、回收站关闭、彻底删除为默认。
    static func deleteDialogs() async {
        let one: [JSON] = [["name": "Q4 Report.md", "path": "/Workspace/Documents/Q4 Report.md"]]
        let real = (try? await AppState.shared.local.post("/fs/delete-info", ["paths": ["/Workspace/Documents/Q4 Report.md"]])) ?? .null
        if real["mode"].str != "emulated" {
            fail("05d-delete-emulated", "delete-info 返回 \(real.text())")
        }
        await sheet(DeleteSheet(items: one, info: real), "05d-delete-emulated")
        let emu = DeleteSheet.emulatedText(storages: ["Workspace"], days: 30, mixed: false)
        await infoShot(emu, "05e-delete-emulated-info")
        let native: JSON = ["mode": "native", "days": 30, "can_purge": true, "items": [["path": "/百度网盘/a.mp4", "mode": "native"]]]
        await sheet(DeleteSheet(items: [["name": "a.mp4", "path": "/百度网盘/a.mp4"]], info: native), "05f-delete-native")
        let many: [JSON] = [["name": "a.mp4", "path": "/百度网盘/a.mp4"], ["name": "b.zip", "path": "/VRTalk腾讯云COS/bucket/b.zip"]]
        let mixed: JSON = ["mode": "mixed", "days": 30, "can_purge": true, "items": [["path": "/百度网盘/a.mp4", "mode": "native"], ["path": "/VRTalk腾讯云COS/bucket/b.zip", "mode": "emulated"]]]
        await sheet(DeleteSheet(items: many, info: mixed), "05g-delete-mixed")
        await infoShot(DeleteSheet.emulatedText(storages: ["VRTalk腾讯云COS"], days: 30, mixed: true), "05h-delete-mixed-info")
        let off: JSON = ["mode": "off", "days": 0, "can_purge": true, "items": [["path": "/Workspace/a", "mode": "off"]]]
        await sheet(DeleteSheet(items: one, info: off), "05i-delete-off")
        await sheet(DeleteSheet(items: one, info: native, preferPurge: true), "05j-delete-prefer-purge")
    }

    /// 「i」气泡内容（与点按钮时弹出的是同一个视图）。
    static func infoShot(_ text: String, _ name: String) async {
        let v = InfoButton.content(text)
        let w = NSWindow(contentRect: NSRect(origin: .zero, size: v.frame.size), styleMask: [.borderless], backing: .buffered, defer: true)
        w.contentView = v
        await snapshot(v, name, window: w)
    }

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

    /// 存储表单（docs/desktop.md §6.1.1）：百度 / 阿里云盘 / 夸克在每种登录方式下各一张，S3 一张，已登录状态一张；
    /// 登录对话框的各步骤；「i」气泡的内容。另把所有驱动的字段说明缺失情况写进 report.json（drivers_audit）。
    static func storageForms() async {
        let drivers = AppState.shared.drivers
        if let s3 = drivers.first(where: { $0["id"].str == "s3" }) {
            await sheet(StorageEditor(driver: s3, storage: nil), "09b-storage-s3")
        } else { fail("09b-storage-s3", "no s3 driver") }
        for id in ["baidu", "aliyundrive", "quark"] {
            guard let d = drivers.first(where: { $0["id"].str == id }) else { fail("09c-storage-" + id, "no driver"); continue }
            let mf = d["auth"]["mode_field"].str
            let modes = d["fields"].array.first { $0["key"].str == mf }?["options"].array.map { $0["value"].str } ?? [""]
            let e = StorageEditor(driver: d, storage: nil)
            _ = e.view
            for (i, m) in modes.enumerated() {
                if !mf.isEmpty { e.form.set(mf, .string(m)) }
                await sheet(e, "09c-storage-\(id)-\(m.isEmpty ? "default" : m)", reuse: i > 0)
            }
            if id == "baidu" {
                if !mf.isEmpty { e.form.set(mf, .string(modes.first ?? "")) }
                e.simulateLogin(account: "lemuni_demo_account_with_a_rather_long_name@example.com")
                await sheet(e, "09c-storage-baidu-signed-in", reuse: true)
                // 已有存储登录过期：状态显示「需要重新登录」
                let expired: JSON = ["id": 0, "name": "baidu", "driver": "baidu", "status": "auth_expired",
                                     "config": ["login_mode": JSON(modes.first ?? ""), "cookie": ["set": true], "root_path": "/"]]
                await sheet(StorageEditor(driver: d, storage: expired), "09c-storage-baidu-expired")
            }
        }
        // 内核给了 auth.mode_actions：登录按钮文字与图标按它（这里用固定数据，内核还没有该键时也能看到效果）
        if var d = drivers.first(where: { $0["id"].str == "baidu" }) {
            let mf = d["auth"]["mode_field"].str
            let modes = d["fields"].array.first { $0["key"].str == mf }?["options"].array.map { $0["value"].str } ?? []
            var actions: [String: JSON] = [:]
            for (i, m) in modes.enumerated() { actions[m] = JSON(["paste_token", "webview", "qrcode", "paste_cookie"][i % 4]) }
            var auth = d["auth"]
            auth["mode_actions"] = .object(actions)
            d["auth"] = auth
            let e = StorageEditor(driver: d, storage: nil)
            _ = e.view
            if let first = modes.first, !mf.isEmpty { e.form.set(mf, .string(first)) }
            await sheet(e, "09n-storage-mode-actions")
        }
        // 编辑已有存储（本机目录）
        if let st = (try? await AppState.shared.local.get("/storages"))?.items.first(where: { $0["name"].str == "Workspace" }),
           let d = drivers.first(where: { $0["id"].str == st["driver"].str }) {
            await sheet(StorageEditor(driver: d, storage: st), "09j-storage-edit-local")
        }
        let login = LoginDialog(storageID: nil, driver: "baidu", config: nil)
        login.fixedStep = ["kind": "qrcode", "qr_content": "https://lemuni-drive.invalid/selftest-login", "status": "waiting",
                           "expires_at": JSON(JSONDate.format(Date().addingTimeInterval(118)))]
        await sheet(login, "09d-login-qrcode")
        let urlStep = LoginDialog(storageID: nil, driver: "baidu", config: nil)
        urlStep.fixedStep = ["kind": "url", "url": "https://openapi.baidu.com/device", "user_code": "K7Q2-M9XD",
                             "message": JSON(tr("storages.open_url_hint")), "expires_at": JSON(JSONDate.format(Date().addingTimeInterval(540)))]
        await sheet(urlStep, "09e-login-device-code")
        // 粘贴 Cookie：粘贴框在登录步骤（input）里
        let paste = LoginDialog(storageID: nil, driver: "baidu", config: nil)
        paste.fixedStep = ["kind": "input", "message": JSON(L10n.isZh ? "粘贴已登录百度网盘的浏览器 Cookie" : "Paste the cookie of a browser signed in to Baidu Netdisk"),
                           "fields": [["key": "cookie", "label": "百度网盘 Cookie", "label_en": "Baidu Netdisk cookie", "type": "textarea", "secret": true, "required": true,
                                       "help": "在已登录 pan.baidu.com 的浏览器里打开开发者工具（网络面板），复制任一网盘请求的请求头 Cookie 整段粘贴。",
                                       "help_en": "Paste the whole Cookie request header from a browser signed in to pan.baidu.com."]]]
        await sheet(paste, "09k-login-paste-cookie")
        // OAuth 授权码：input 步骤带 url 时显示「打开授权页」
        let code = LoginDialog(storageID: nil, driver: "onedrive", config: nil)
        code.fixedStep = ["kind": "input", "url": "https://login.example.com/oauth2/authorize?client_id=selftest",
                          "message": JSON(L10n.isZh ? "在浏览器里完成授权后，把地址栏里的完整地址粘贴到下面" : "After authorizing in the browser, paste the full address from the address bar below"),
                          "fields": [["key": "code", "label": "授权结果", "label_en": "Authorization result", "type": "text", "required": true,
                                      "help": "授权完成后浏览器跳转到的完整地址，或其中 code= 后面的值。", "help_en": "The full redirect address, or the value after code=."]]]
        await sheet(code, "09l-login-auth-code")
        let webStep: JSON = ["kind": "webview", "message": JSON(tr("weblogin.hint")),
                             "webview": ["url": "https://passport.example.com/login?tpl=netdisk",
                                         "success_cookies": [["domain": "example.com", "name": "SID"]], "cookie_domains": ["example.com"],
                                         "timeout_sec": 900],
                             "expires_at": JSON(JSONDate.format(Date().addingTimeInterval(895)))]
        let webDlg = LoginDialog(storageID: nil, driver: "baidu", config: nil)
        webDlg.fixedStep = webStep
        await sheet(webDlg, "09f-login-webview")
        await webLogin(webStep)
        // 「i」气泡的内容（与点按钮时弹出的是同一个视图）
        if let f = drivers.first(where: { $0["id"].str == "baidu" })?["fields"].array.first(where: { $0["key"].str == "login_mode" }) {
            let v = InfoButton.content(DriverForm.help(f, english: !L10n.isZh))
            let w = NSWindow(contentRect: NSRect(origin: .zero, size: v.frame.size), styleMask: [.borderless], backing: .buffered, defer: true)
            w.contentView = v
            if v.subviews.first.map({ $0.frame.width < 100 || $0.frame.height < 14 }) ?? true { fail("09m-info-popover", "popover content too small") }
            await snapshot(v, "09m-info-popover", window: w)
        }
        driversAudit = drivers.map { d in
            let fields = d["fields"].array
            let noHelp = fields.filter { $0["help"].str.isEmpty || $0["help_en"].str.isEmpty }.map { $0["key"].str }
            let hasAuth = !d["auth"]["modes"].array.isEmpty
            let accountDeclared = !d["account_field"].str.isEmpty
            return ["id": d["id"], "fields_without_help": JSON(noHelp), "interactive_login": JSON(hasAuth),
                    "account_field": d["account_field"], "from_auth_fields": JSON(fields.filter { $0["from_auth"].bool }.map { $0["key"].str }),
                    "account_field_missing": JSON(hasAuth && !accountDeclared)]
        }
    }

    nonisolated(unsafe) static var driversAudit: [JSON] = []

    /// 登录窗口：WKWebView 的网页内容由网页进程绘制，cacheDisplay 取不到；用 takeSnapshot（取不到时 createPDF）取网页内容，
    /// 盖一张同位置的图片后再按普通视图取图。窗口不上屏。
    static func webLogin(_ step: JSON) async {
        let name = "09g-weblogin-window"
        let w = WebLoginWindow(spec: WebLogin.Spec(step: step))
        w.fixtureHTML = fakeLoginPage()
        guard let win = w.window, let root = win.contentView else { fail(name, "no window"); return }
        win.setContentSize(NSSize(width: 980, height: 660))
        w.start(show: false)
        if !(await wait(15) { w.loaded }) { fail(name, "page not loaded"); w.cancel(); return }
        root.layoutSubtreeIfNeeded()
        await settle(400)
        var img: NSImage? = await withCheckedContinuation { (c: CheckedContinuation<NSImage?, Never>) in
            w.webView.takeSnapshot(with: nil) { image, _ in c.resume(returning: image) }
        }
        if img == nil || img!.size.width < 10 {
            img = await withCheckedContinuation { (c: CheckedContinuation<NSImage?, Never>) in
                w.webView.createPDF(configuration: WKPDFConfiguration()) { r in
                    if case .success(let d) = r { c.resume(returning: NSImage(data: d)) } else { c.resume(returning: nil) }
                }
            }
        }
        guard let shot = img else { fail(name, "web snapshot failed"); w.cancel(); return }
        let cover = NSImageView(frame: w.webView.frame)
        cover.image = shot
        cover.imageScaling = .scaleAxesIndependently
        cover.autoresizingMask = [.width, .height]
        root.addSubview(cover, positioned: .above, relativeTo: w.webView)
        await snapshot(root, name, window: win)
        cover.removeFromSuperview()
        w.cancel()
    }

    /// 自测用的本地假登录页（固定内容，不引用任何外部资源）。
    static func fakeLoginPage() -> String {
        let zh = L10n.isZh
        let t = { (a: String, b: String) in zh ? a : b }
        return """
        <!doctype html><html><head><meta charset="utf-8"><title>Example</title><style>
        body{margin:0;font:14px -apple-system,system-ui,sans-serif;background:#f3f5f8;color:#1d2129}
        .top{height:56px;background:#fff;border-bottom:1px solid #e5e6eb;display:flex;align-items:center;padding:0 28px;font-weight:600;font-size:17px;color:#2f6fed}
        .card{width:360px;margin:56px auto;background:#fff;border-radius:10px;box-shadow:0 2px 14px rgba(0,0,0,.07);padding:28px 32px}
        .tabs{display:flex;gap:22px;margin-bottom:22px;font-size:15px}.tabs span{padding-bottom:6px}.tabs .on{color:#2f6fed;border-bottom:2px solid #2f6fed}
        input{display:block;width:100%;box-sizing:border-box;height:40px;margin:0 0 14px;border:1px solid #dcdfe6;border-radius:6px;padding:0 12px;font-size:14px;background:#fff}
        button{width:100%;height:40px;border:0;border-radius:6px;background:#2f6fed;color:#fff;font-size:15px}
        .alt{margin-top:22px;display:flex;justify-content:center;gap:18px;color:#86909c;font-size:13px}
        .dot{width:30px;height:30px;border-radius:15px;background:#e8f0fe;display:inline-block}
        </style></head><body><div class="top">Example Cloud</div><div class="card">
        <div class="tabs"><span class="on">\(t("账号登录", "Password"))</span><span>\(t("短信登录", "SMS"))</span><span>\(t("扫码登录", "QR code"))</span></div>
        <input placeholder="\(t("手机号 / 用户名 / 邮箱", "Phone / user name / email"))">
        <input type="password" placeholder="\(t("密码", "Password"))">
        <button>\(t("登录", "Sign In"))</button>
        <div class="alt"><span class="dot"></span><span class="dot"></span><span class="dot"></span></div>
        </div></body></html>
        """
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
            "drivers_audit": .array(driversAudit),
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
