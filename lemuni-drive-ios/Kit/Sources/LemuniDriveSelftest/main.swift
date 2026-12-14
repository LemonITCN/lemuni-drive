// lemuni-ios-selftest：在 macOS 上用 ImageRenderer 把 iOS App 的关键界面离屏渲染成 PNG，供人工核对（不开模拟器）。
// 画的是 LemuniDriveUI 里与 App 同一批视图；深浅色、中英文各一套。
//
//   swift run lemuni-ios-selftest --selftest <输出目录>
#if os(macOS)
import AppKit
import LemuniDriveKit
import LemuniDriveUI
import SwiftUI

@MainActor
enum Selftest {
    static func run(out: URL) throws {
        try FileManager.default.createDirectory(at: out, withIntermediateDirectories: true)
        var written: [String] = []
        for english in [false, true] {
            KitText.english = english
            Fmt.locale = Locale(identifier: english ? "en" : "zh-Hans")
            let lang = english ? "en" : "zh"
            for dark in [false, true] {
                let mode = dark ? "dark" : "light"
                func save<V: View>(_ name: String, _ size: CGSize, accent: AccentChoice = .lime, density: Density = .comfortable, _ v: V) throws {
                    let view = v
                        .frame(width: size.width, height: size.height)
                        .environment(\.lmTheme, LMTheme(dark: dark, accent: accent, density: density))
                        .environment(\.lmStatic, true)
                        .environment(\.colorScheme, dark ? .dark : .light)
                    let r = ImageRenderer(content: view)
                    r.scale = 1.5
                    guard let img = r.nsImage, let tiff = img.tiffRepresentation, let rep = NSBitmapImageRep(data: tiff),
                          let png = rep.representation(using: .png, properties: [:]) else {
                        throw NSError(domain: "selftest", code: 1, userInfo: [NSLocalizedDescriptionKey: "渲染失败：\(name)"])
                    }
                    let file = out.appendingPathComponent("\(name)-\(mode)-\(lang).png")
                    try png.write(to: file)
                    written.append(file.lastPathComponent)
                }
                let ipad = CGSize(width: 1180, height: 820)
                try save("ipad-cards", ipad, Workspace(panes: [.cards(Sample.files, size: 150)], selected: "baidu"))
                try save("ipad-cards-small", ipad, accent: .ocean, Workspace(panes: [.cards(Sample.files, size: 100)], selected: "baidu"))
                try save("ipad-cards-large", ipad, accent: .coral, Workspace(panes: [.cards(Sample.files, size: 230)], selected: "baidu"))
                try save("ipad-list", ipad, Workspace(panes: [.list(Sample.files)], selected: "baidu"))
                try save("ipad-list-compact", ipad, accent: .indigo, density: .compact,
                         Workspace(panes: [.list(Sample.files, columns: [.name, .modified, .size, .kind, .path])], selected: "baidu"))
                try save("ipad-split", ipad, Workspace(panes: [.cards(Sample.files, size: 128), .list(Sample.photos, dir: "/nas/照片")], selected: "baidu"))
                try save("ipad-skeleton", ipad, Workspace(panes: [.skeleton(cards: true, slow: false), .skeleton(cards: false, slow: true)], selected: "baidu"))
                try save("ipad-buckets", ipad, Workspace(panes: [.buckets(cards: true), .buckets(cards: false)], selected: "tencent"))
                try save("ipad-states", ipad, Workspace(panes: [.empty, .failed], selected: "aliyun"))
                try save("iphone-cards", CGSize(width: 390, height: 844), PhoneScreen(list: false))
                try save("iphone-list", CGSize(width: 390, height: 844), accent: .graphite, PhoneScreen(list: true))
                try save("iphone-storages", CGSize(width: 390, height: 844), PhoneStorages())
                // 打开分享链接对话框的各个状态（iPad sheet 尺寸 + iPhone 全屏）
                let sheet = CGSize(width: 680, height: 760)
                let phone = CGSize(width: 390, height: 844)
                for (name, scene) in ShareScene.all {
                    try save("share-\(name)", sheet, ShareHost(model: ShareScene.model(scene), compact: false))
                }
                try save("share-phone-tree", phone, ShareHost(model: ShareScene.model(.selected), compact: true))
                try save("share-phone-cross", phone, accent: .ocean, ShareHost(model: ShareScene.model(.cross), compact: true))
                try save("share-phone-password", phone, ShareHost(model: ShareScene.model(.password(wrong: true)), compact: true))
                try save("share-clipboard-banner", CGSize(width: 390, height: 90), ClipboardBannerHost())
                // 删除确认框：网盘自带回收站、LemuniDrive 模拟的回收站（说明展开）、多个存储混合、回收站关闭
                for (name, scene) in DeleteScene.all {
                    try save("delete-\(name)", CGSize(width: 390, height: scene.height), scene.view)
                }
                // 访问链接（生成 / 导出）与「我的分享」
                let linkSheet = CGSize(width: 620, height: 860)
                for (name, scene) in LinkScene.all {
                    try save("link-\(name)", linkSheet, LinkHost(model: LinkScene.model(scene), compact: false))
                }
                try save("link-phone-result", phone, LinkHost(model: LinkScene.model(.privateResult), compact: true, phoneShare: true))
                try save("link-phone-export", phone, accent: .ocean, LinkHost(model: LinkScene.model(.exportDone), compact: true, phoneShare: true))
                try save("shares", CGSize(width: 820, height: 640), SharesHost(model: SharesScene.model(empty: false), compact: false))
                try save("shares-empty", CGSize(width: 820, height: 480), SharesHost(model: SharesScene.model(empty: true), compact: false))
                try save("shares-phone", phone, SharesHost(model: SharesScene.model(empty: false), compact: true))
                try save("appearance", CGSize(width: 720, height: 900), AppearanceHost(prefs: AppearancePrefs()))
                try save("appearance-phone", CGSize(width: 390, height: 1000), accent: .coral,
                         AppearanceHost(prefs: AppearancePrefs(accent: .coral, density: .compact, defaultView: .list, defaultCardSize: 120, showHidden: true, showExtensions: false)))
            }
        }
        print("已写入 \(written.count) 张：\(out.path)")
        for w in written { print("  " + w) }
    }
}

// MARK: - 样例数据

enum Sample {
    static var storages: [StorageCardData] { [
        StorageCardData(name: KitText.t("百度网盘", "Baidu"), driver: "baidu", driverName: "百度网盘", status: "ok", used: 1_240_000_000_000, total: 2_200_000_000_000),
        StorageCardData(name: KitText.t("阿里云盘", "Aliyun"), driver: "aliyundrive", driverName: "阿里云盘", status: "auth_expired", used: 300_000_000_000, total: 1_000_000_000_000),
        StorageCardData(name: KitText.t("腾讯云", "Tencent"), driver: "cos_account", driverName: "腾讯云账号", status: "ok", buckets: 4),
        StorageCardData(name: "nas", driver: "webdav", driverName: "WebDAV", status: "ok", used: 3_100_000_000_000, total: 8_000_000_000_000),
        StorageCardData(name: KitText.t("办公室", "Office"), driver: "lemuni", driverName: "LemuniDrive", status: "ok", isRemote: true),
        StorageCardData(name: "backup", driver: "s3", driverName: "S3", status: "disabled"),
    ] }

    static func e(_ name: String, dir: Bool = false, size: Int64 = 0, days: Double = 1, dirPath: String = "/baidu/工作") -> EntryVM {
        let d = Date().addingTimeInterval(-days * 86400)
        return EntryVM(["path": JSON(Paths.join(dirPath, name)), "name": JSON(name), "is_dir": JSON(dir), "size": JSON(size),
                        "mod_time": JSON(JSONDate.format(d))])
    }

    static var files: [EntryVM] {
        [
            e(KitText.t("设计稿", "Designs"), dir: true, days: 2),
            e(KitText.t("合同扫描件", "Contracts"), dir: true, days: 9),
            e(KitText.t("照片备份", "Photo backup"), dir: true, days: 40),
            e(KitText.t("2026 年度预算.xlsx", "Budget 2026.xlsx"), size: 482_000, days: 0.2),
            e(KitText.t("产品路线图.pptx", "Roadmap.pptx"), size: 12_800_000, days: 3),
            e(KitText.t("服务协议（终版）.pdf", "Service agreement (final).pdf"), size: 2_300_000, days: 5),
            e(KitText.t("会议纪要.docx", "Meeting notes.docx"), size: 86_000, days: 6),
            e("source-backup.tar.gz", size: 1_820_000_000, days: 12),
            e("deploy.sh", size: 4_200, days: 15),
            e("README.md", size: 9_100, days: 20),
            e(KitText.t("发布会.mp4", "Launch event.mp4"), size: 734_000_000, days: 31),
            e("cover.png", size: 3_400_000, days: 33),
            e(KitText.t("录音 0412.m4a", "Recording 0412.m4a"), size: 18_000_000, days: 60),
            e("LemuniDrive.dmg", size: 48_000_000, days: 90),
        ]
    }

    static var photos: [EntryVM] {
        (1...16).map { i in e(String(format: "IMG_%04d.HEIC", 2400 + i), size: Int64(1_800_000 + i * 97_000), days: Double(i), dirPath: "/nas/照片") }
    }

    static var buckets: [EntryVM] {
        let rows: [(String, String, String, Double)] = [
            ("media-1250000000", "ap-guangzhou", "STANDARD", 400),
            ("logs-archive-1250000000", "ap-shanghai", "ARCHIVE", 800),
            ("static-site-1250000000", "ap-hongkong", "STANDARD_IA", 120),
            ("backup-1250000000", "na-siliconvalley", "STANDARD", 30),
        ]
        return rows.map { n, r, c, days in
            EntryVM(["path": JSON("/tencent/" + n), "name": JSON(n), "is_dir": true,
                     "extra": ["region": JSON(r), "storage_class": JSON(c), "created": JSON(JSONDate.format(Date().addingTimeInterval(-days * 86400)))]],
                    isBucket: true)
        }
    }

    static var activities: [SidebarActivity] {
        [SidebarActivity(id: "transfers", symbol: "arrow.up.arrow.down", title: KitText.t("传输", "Transfers"), badge: "3"),
         SidebarActivity(id: "trash", symbol: "trash", title: KitText.t("回收站", "Trash"))]
    }
}

// MARK: - 场景

enum PaneScene {
    case cards([EntryVM], size: Double)
    case list([EntryVM], dir: String = "/baidu/工作", columns: [ListColumn]? = nil)
    case skeleton(cards: Bool, slow: Bool)
    case buckets(cards: Bool)
    case empty
    case failed
}

struct ScenePane: View {
    let scene: PaneScene
    let split: Bool?
    let focused: Bool
    var compact = false
    @State private var q = ""

    var body: some View {
        PaneView(display: display, actions: PaneActions(), query: $q) {
            IconButton("plus", label: "Add") {}
            IconButton("checkmark.circle", label: "Select") {}
        }
    }

    var display: PaneDisplay {
        let files = KitText.t("工作", "Work")
        let base = PaneDisplay(crumbs: [Crumb(title: KitText.t("百度网盘", "Baidu"), path: "/baidu"), Crumb(title: files, path: "/baidu/工作")],
                               dirTitle: files, canBack: true, prefs: ViewPrefs(), items: [], phase: .idle, layout: .files,
                               focused: focused, split: split, compact: compact)
        var d = base
        switch scene {
        case .cards(let items, let size):
            d.items = items
            d.prefs = ViewPrefs(mode: .cards, cardSize: size)
            d.selection = [items[3].path]
            d.cutPaths = [items[8].path]
            d.footnote = KitText.t("已用 1.24 TB，共 2.20 TB", "1.24 TB of 2.20 TB used")
        case .list(let items, let dir, let cols):
            d.items = items
            d.crumbs = Crumb.of(dir)
            d.prefs = ViewPrefs(mode: .list, sort: .modified, ascending: false)
            if let cols { d.layout = ColumnLayout(visible: cols, widths: [:]) }
            d.selection = [items[1].path, items[2].path]
            d.selecting = true
            d.phase = .refreshing
        case .skeleton(let cards, let slow):
            d.prefs = ViewPrefs(mode: cards ? .cards : .list)
            d.phase = .skeleton(slow: slow)
        case .buckets(let cards):
            d.items = Sample.buckets
            d.crumbs = [Crumb(title: KitText.t("腾讯云", "Tencent"), path: "/tencent")]
            d.dirTitle = KitText.t("腾讯云", "Tencent")
            d.prefs = ViewPrefs(mode: cards ? .cards : .list, cardSize: 180)
            d.layout = .buckets
            d.buckets = true
        case .empty:
            d.crumbs = [Crumb(title: "nas", path: "/nas"), Crumb(title: KitText.t("新建文件夹", "New Folder"), path: "/nas/x")]
        case .failed:
            d.crumbs = [Crumb(title: KitText.t("阿里云盘", "Aliyun"), path: "/aliyun")]
            d.phase = .failed(KitText.t("登录已过期，请在设置里重新登录「阿里云盘」。", "Your sign-in has expired. Sign in to “Aliyun” again in Settings."))
        }
        return d
    }
}

struct Workspace: View {
    let panes: [PaneScene]
    let selected: String
    @Environment(\.lmTheme) private var t

    var body: some View {
        HStack(spacing: 0) {
            SidebarContent(storages: Sample.storages, selectedStorage: Sample.storages.first { $0.driver == (selected == "tencent" ? "cos_account" : (selected == "aliyun" ? "aliyundrive" : "baidu")) }?.name,
                           activities: Sample.activities, selectedActivity: nil, identity: KitText.t("本机所有者", "Device owner"),
                           onStorage: { _ in }, onAdd: {}, onActivity: { _ in }, onSettings: {})
                .frame(width: CGFloat(Tokens.sidebarWidth))
            Rectangle().fill(t.line).frame(width: 1)
            HStack(spacing: 0) {
                ForEach(Array(panes.enumerated()), id: \.offset) { i, p in
                    if i > 0 { Rectangle().fill(t.line).frame(width: 1) }
                    ScenePane(scene: p, split: panes.count > 1, focused: i == 0)
                }
            }
            .overlay(alignment: .bottomTrailing) {
                TransferFloat(count: 3, fraction: 0.42) {}.padding(16)
            }
        }
        .background(t.win)
    }
}

struct PhoneScreen: View {
    let list: Bool
    @Environment(\.lmTheme) private var t
    var body: some View {
        VStack(spacing: 0) {
            HStack {
                LMIcon("chevron.left", size: 17).foregroundStyle(t.accent)
                Text(KitText.t("存储", "Storage")).font(.system(size: 17)).foregroundStyle(t.accent)
                Spacer()
            }
            .padding(.horizontal, 12)
            .frame(height: 44)
            .padding(.top, 47)
            .background(t.surface)
            ScenePane(scene: list ? .list(Sample.files) : .cards(Sample.files, size: 110), split: nil, focused: true, compact: true)
            TabBarMock()
        }
        .background(t.surface)
    }
}

struct PhoneStorages: View {
    @Environment(\.lmTheme) private var t
    var body: some View {
        VStack(spacing: 0) {
            Text(KitText.t("存储", "Storage")).font(.system(size: 30, weight: .bold)).foregroundStyle(t.fg)
                .frame(maxWidth: .infinity, alignment: .leading).padding(.horizontal, 16).padding(.top, 60).padding(.bottom, 8)
            SidebarContent(storages: Sample.storages, selectedStorage: nil, activities: [], selectedActivity: nil,
                           identity: KitText.t("本机所有者", "Device owner"), footer: false,
                           onStorage: { _ in }, onAdd: {}, onActivity: { _ in }, onSettings: {})
            TabBarMock()
        }
        .background(t.side)
    }
}

struct TabBarMock: View {
    @Environment(\.lmTheme) private var t
    var body: some View {
        HStack {
            ForEach([("folder.fill", KitText.t("文件", "Files"), true), ("arrow.up.arrow.down", KitText.t("传输", "Transfers"), false),
                     ("trash", KitText.t("回收站", "Trash"), false), ("gearshape", KitText.t("设置", "Settings"), false)], id: \.1) { s, title, on in
                VStack(spacing: 3) {
                    LMIcon(s, size: 20)
                    Text(title).font(.system(size: 10))
                }
                .foregroundStyle(on ? t.accent : t.fg3)
                .frame(maxWidth: .infinity)
            }
        }
        .frame(height: 50)
        .padding(.bottom, 30)
        .background(t.surface)
        .overlay(alignment: .top) { Rectangle().fill(t.line).frame(height: 1) }
    }
}

struct AppearanceHost: View {
    @State var prefs: AppearancePrefs
    var body: some View { AppearancePanel(prefs: $prefs) }
}

// MARK: - 分享链接对话框

enum ShareScene: Equatable {
    case empty, loading, tree, selected, cross, readOnly, password(wrong: Bool), unavailable, unsupported, verification, noStorage

    static var all: [(String, ShareScene)] {
        [("empty", .empty), ("loading", .loading), ("tree", .tree), ("selected", .selected), ("cross", .cross), ("readonly", .readOnly),
         ("password", .password(wrong: false)), ("password-wrong", .password(wrong: true)), ("unavailable", .unavailable),
         ("unsupported", .unsupported), ("verification", .verification), ("nostorage", .noStorage)]
    }

    static let text = "链接: https://pan.baidu.com/s/1AbCdEfGhIjKlMn 提取码: 7k2q 复制这段内容后打开百度网盘手机App，操作更方便哦"

    static func n(_ path: String, dir: Bool = false, size: Int64 = 0, days: Double = 3) -> ShareNode {
        ShareNode(path: path, name: Paths.base(path), isDir: dir, size: size, modified: Date().addingTimeInterval(-days * 86400))
    }

    @MainActor static func model(_ scene: ShareScene) -> ShareDialogModel {
        let m = ShareDialogModel(service: nil, memory: ShareTargetMemory(defaults: nil))
        m.storages = [ShareStorage(name: KitText.t("百度网盘", "Baidu"), driver: "baidu", driverName: "百度网盘"),
                      ShareStorage(name: KitText.t("百度网盘-工作", "Baidu-Work"), driver: "baidu", driverName: "百度网盘"),
                      ShareStorage(name: KitText.t("阿里云盘", "Aliyun"), driver: "aliyundrive", driverName: "阿里云盘"),
                      ShareStorage(name: "nas", driver: "webdav", driverName: "WebDAV")]
        if case .empty = scene { return m }
        m.text = text
        m.password = "7k2q"
        m.autoPassword = "7k2q"
        m.links = [ShareLink(provider: "baidu", providerName: KitText.t("百度网盘", "Baidu Netdisk"), supported: true,
                             url: "https://pan.baidu.com/s/1AbCdEfGhIjKlMn", id: "1AbCdEfGhIjKlMn", hasPassword: true)]
        m.provider = "baidu"
        m.providerName = KitText.t("百度网盘", "Baidu Netdisk")
        m.linkURL = "https://pan.baidu.com/s/1AbCdEfGhIjKlMn"
        switch scene {
        case .loading:
            m.phase = .opening
        case .password(let wrong):
            if !wrong { m.password = ""; m.autoPassword = "" } else { m.password = "1234"; m.autoPassword = "" }
            m.phase = .needsPassword(wrong: wrong, message: wrong ? KitText.t("提取码错误，请检查后重试。", "The access code is wrong. Check it and try again.") : "")
        case .unavailable:
            m.phase = .unavailable(message: KitText.t("此链接分享内容可能因为涉及侵权、色情、反动、低俗等信息，无法访问！", "This share has been cancelled or has expired."))
        case .unsupported:
            m.links = [ShareLink(provider: "lanzou", providerName: KitText.t("蓝奏云", "Lanzou Cloud"), supported: false, url: "https://wwi.lanzoui.com/iAbc123")]
            m.text = "https://wwi.lanzoui.com/iAbc123 密码:8fj2"
            m.provider = "lanzou"
            m.providerName = KitText.t("蓝奏云", "Lanzou Cloud")
            m.linkURL = "https://wwi.lanzoui.com/iAbc123"
            m.password = "8fj2"
            m.autoPassword = "8fj2"
            m.phase = .unsupported(name: m.providerName)
        case .verification:
            m.phase = .verification(message: KitText.t("百度网盘要求完成安全验证。", "Baidu asks for a security check."), url: m.linkURL)
        case .noStorage:
            m.links = [ShareLink(provider: "quark", providerName: KitText.t("夸克网盘", "Quark"), supported: true, url: "https://pan.quark.cn/s/3f9a0c1b2d4e")]
            m.provider = "quark"
            m.providerName = KitText.t("夸克网盘", "Quark")
            m.linkURL = "https://pan.quark.cn/s/3f9a0c1b2d4e"
            m.text = "「我用夸克网盘分享了「课程资料」」链接：https://pan.quark.cn/s/3f9a0c1b2d4e"
            m.password = ""
            m.autoPassword = ""
            m.phase = .noStorage(provider: "quark", name: m.providerName, message: "")
        case .tree, .selected, .cross, .readOnly:
            fillTree(m, scene)
        case .empty:
            break
        }
        return m
    }

    @MainActor static func fillTree(_ m: ShareDialogModel, _ scene: ShareScene) {
        let course = KitText.t("/2026 春季课程", "/Spring 2026 Course")
        let video = course + KitText.t("/课程视频", "/Videos")
        m.info = ShareInfo(title: KitText.t("2026 春季课程全套资料", "Spring 2026 course materials"), owner: KitText.t("林小雨", "Lin Xiaoyu"),
                           created: Date().addingTimeInterval(-2 * 86400), expires: Date().addingTimeInterval(5 * 86400), fileCount: 86, totalSize: 23_400_000_000)
        m.openedVia = scene == .readOnly ? "anonymous" : KitText.t("百度网盘", "Baidu")
        m.canSaveTo = scene == .readOnly ? [] : [KitText.t("百度网盘", "Baidu"), KitText.t("百度网盘-工作", "Baidu-Work")]
        var t = ShareTree(root: "/")
        t.receive(dir: "/", entries: [n(course, dir: true, days: 2), n(KitText.t("/参考书籍", "/Reference books"), dir: true, days: 9),
                                       n(KitText.t("/课程大纲.pdf", "/Syllabus.pdf"), size: 2_400_000), n(KitText.t("/讲义合集.zip", "/Handouts.zip"), size: 386_000_000, days: 5)],
                  next: "", append: false)
        t.receive(dir: course, entries: [n(video, dir: true), n(course + KitText.t("/第一讲 导论.pptx", "/Lecture 1 Introduction.pptx"), size: 18_200_000),
                                         n(course + KitText.t("/第二讲 方法.pptx", "/Lecture 2 Methods.pptx"), size: 22_600_000),
                                         n(course + KitText.t("/作业要求.docx", "/Assignments.docx"), size: 84_000),
                                         n(course + "/dataset.csv", size: 5_300_000)], next: "c2", append: false)
        t.expanded = [course, video]
        t.loading = [video]
        if scene == .selected || scene == .cross {
            t.toggle(course + KitText.t("/第一讲 导论.pptx", "/Lecture 1 Introduction.pptx"))
            t.toggle(course + KitText.t("/第二讲 方法.pptx", "/Lecture 2 Methods.pptx"))
            t.toggle(KitText.t("/讲义合集.zip", "/Handouts.zip"))
            t.toggle(KitText.t("/参考书籍", "/Reference books"))
        }
        m.tree = t
        m.phase = .ready
        m.chooseDefaultTarget()
        if scene == .tree || scene == .selected {
            m.target = "/" + KitText.t("百度网盘", "Baidu") + KitText.t("/转存/课程", "/Saved/Course")
        }
        if scene == .cross {
            m.setTarget("/" + KitText.t("阿里云盘", "Aliyun") + KitText.t("/学习资料", "/Study"))
        }
    }
}

struct ShareHost: View {
    @StateObject var model: ShareDialogModel
    let compact: Bool
    @Environment(\.lmTheme) private var t

    init(model: ShareDialogModel, compact: Bool) {
        _model = StateObject(wrappedValue: model)
        self.compact = compact
    }

    var body: some View {
        ShareDialogView(model: model, actions: ShareDialogActions(), compact: compact) { PasteMock() }
            .padding(.top, compact ? 47 : 0)
            .background(t.surface)
    }
}

/// 离屏渲染画不出系统 PasteButton：画一个外观相近的。
struct PasteMock: View {
    @Environment(\.lmTheme) private var t
    var body: some View {
        HStack(spacing: 5) {
            LMIcon("doc.on.clipboard", size: 12)
            Text(KitText.t("粘贴", "Paste")).font(.system(size: 13, weight: .semibold))
        }
        .foregroundStyle(.white)
        .padding(.horizontal, 12)
        .frame(height: 34)
        .background(t.accent, in: Capsule())
    }
}

struct ClipboardBannerHost: View {
    @Environment(\.lmTheme) private var t
    var body: some View {
        ClipboardLinkBanner(onDismiss: {}) { PasteMock() }
            .padding(12)
            .background(t.win)
    }
}

/// 删除确认框的样例状态（数据是自测用的假返回，相当于 /fs/delete-info 的几种典型结果）。
enum DeleteScene {
    struct Scene {
        var plan: DeletePlan
        var infoShown = false
        var height: CGFloat
        var view: some View { Host(scene: self) }
    }

    /// 模拟 sheet 底色，内容靠上。
    struct Host: View {
        let scene: Scene
        @Environment(\.lmTheme) private var t
        var body: some View {
            DeleteConfirmView(plan: scene.plan, infoShown: scene.infoShown, onDelete: { _ in }, onCancel: {})
                .frame(maxHeight: .infinity, alignment: .top)
                .background(t.win)
        }
    }

    static func info(_ mode: TrashMode, days: Int = 30, purge: Bool = true, _ items: [(String, TrashMode)]) -> DeleteInfo {
        DeleteInfo(mode: mode, days: days, canPurge: purge, items: items.map { DeleteInfoItem(path: $0.0, mode: $0.1, days: days, canPurge: purge) })
    }

    static var all: [(String, Scene)] {
        let doc = KitText.t("服务协议（终版）.pdf", "Service agreement (final).pdf")
        return [
            ("native", Scene(plan: DeletePlan(names: [doc], info: info(.native, [("/baidu/" + doc, .native)])), height: 330)),
            ("emulated", Scene(plan: DeletePlan(names: [doc], info: info(.emulated, [("/oss/" + doc, .emulated)])), infoShown: true, height: 440)),
            ("emulated-closed", Scene(plan: DeletePlan(names: [doc], info: info(.emulated, [("/oss/" + doc, .emulated)])), height: 330)),
            ("mixed", Scene(plan: DeletePlan(names: ["a", "b", "c", "d", "e"], info: info(.mixed, days: 14, [
                ("/baidu/a", .native), ("/oss/b", .emulated), ("/backup/c", .emulated), ("/cos/d", .emulated), ("/r2/e", .emulated),
            ])), infoShown: true, height: 440)),
            ("off", Scene(plan: DeletePlan(names: [doc], info: info(.off, days: 0, [("/nas/" + doc, .off)])), height: 300)),
            ("unknown", Scene(plan: DeletePlan(names: ["a", "b", "c"], info: nil), height: 330)),
        ]
    }
}


// MARK: - 访问链接与我的分享

enum LinkScene: CaseIterable {
    case loading, failed, privateReady, privateResult, publicResult, unknownCDN, s3Custom, unsignedPrivate, exportReady, exportDone

    static var all: [(String, LinkScene)] {
        [("loading", .loading), ("failed", .failed), ("private", .privateReady), ("private-result", .privateResult),
         ("public-result", .publicResult), ("unknown-cdn", .unknownCDN), ("s3-custom", .s3Custom), ("unsigned-private", .unsignedPrivate),
         ("export", .exportReady), ("export-done", .exportDone)]
    }

    static var cosDomains: [LinkDomain] {
        [LinkDomain(host: "media-1250000000.cos.ap-guangzhou.myqcloud.com", kind: "default", signable: true, isDefault: true),
         LinkDomain(host: "media-1250000000.cos.accelerate.myqcloud.com", kind: "accelerate", signable: true),
         LinkDomain(host: "files.example.com", kind: "custom_origin", signable: true),
         LinkDomain(host: "cdn.example.com", kind: "cdn", signable: false,
                    note: "只能生成公开地址；私有读的存储桶经 CDN 访问需要在 CDN 控制台开启回源鉴权",
                    noteEN: "Only public links. Private buckets need origin authentication enabled in the CDN console.")]
    }

    @MainActor static func model(_ scene: LinkScene) -> PublicLinkDialogModel {
        let exporting = scene == .exportReady || scene == .exportDone
        let path = exporting ? "/tencent/media-1250000000/" + KitText.t("发布会素材", "Launch assets")
                             : "/tencent/media-1250000000/" + KitText.t("发布会素材/主视觉 4K.png", "Launch assets/Key visual 4K.png")
        let m = PublicLinkDialogModel(path: path, exporting: exporting, service: nil, memory: ExpiryMemory(defaults: nil))
        let warnCDN = ["密钥没有 CDN 读权限（cdn:DescribeDomains），未列出 CDN 加速域名"]
        let warnCDNEN = ["The key can't read CDN domains (cdn:DescribeDomains); CDN domains aren't listed"]
        let soon = Date().addingTimeInterval(3600)
        switch scene {
        case .loading:
            break
        case .failed:
            m.phase = .failed(KitText.t("签名失败：密钥没有这个存储桶的读权限", "Signing failed: the key can't read this bucket"))
        case .privateReady:
            m.apply(PublicLinkInfo(isPublic: false, publicSource: "bucket_acl", domains: cosDomains))
        case .privateResult:
            m.apply(PublicLinkInfo(isPublic: false, publicSource: "bucket_acl", domains: cosDomains))
            m.download = true
            m.result = PublicLinkResult(url: "https://media-1250000000.cos.ap-guangzhou.myqcloud.com/%E5%8F%91%E5%B8%83%E4%BC%9A/key-visual-4k.png?q-sign-algorithm=sha1&q-ak=AKID****&q-sign-time=1765700000%3B1765703600&q-key-time=1765700000%3B1765703600&q-header-list=&q-url-param-list=response-content-disposition&q-signature=3f1c0e7d9b", signed: true, expires: soon, isPublic: false)
        case .publicResult:
            m.apply(PublicLinkInfo(isPublic: true, publicSource: "object_acl", domains: cosDomains))
            m.selectDomain("files.example.com")
            m.result = PublicLinkResult(url: "https://files.example.com/%E5%8F%91%E5%B8%83%E4%BC%9A/key-visual-4k.png", signed: false, isPublic: true)
        case .unknownCDN:
            m.apply(PublicLinkInfo(isPublic: nil, domains: cosDomains, warnings: warnCDN + ["对象 ACL 与存储桶权限不一致：经 CDN / 自定义域名访问时以存储桶权限为准"],
                                   warningsEN: warnCDNEN + ["Object ACL differs from the bucket; CDN and custom domains follow the bucket permission"]))
            m.selectDomain("cdn.example.com")
        case .s3Custom:
            m.apply(PublicLinkInfo(isPublic: false, domains: [LinkDomain(host: "backup.s3.us-west-2.amazonaws.com", kind: "default", signable: true, isDefault: true),
                                                              LinkDomain(host: "dl.example.org", kind: "manual", signable: false)],
                                   maxExpiresSeconds: 604_800))
            m.expiry = ExpirySetting(preset: nil, customValue: "10", customUnit: .day)
        case .unsignedPrivate:
            m.apply(PublicLinkInfo(isPublic: false, domains: cosDomains))
            m.setSigned(false)
            m.result = PublicLinkResult(url: "https://media-1250000000.cos.ap-guangzhou.myqcloud.com/%E5%8F%91%E5%B8%83%E4%BC%9A/key-visual-4k.png", signed: false, isPublic: false)
        case .exportReady:
            m.apply(PublicLinkInfo(isPublic: false, domains: cosDomains, warnings: warnCDN, warningsEN: warnCDNEN))
            m.format = .csv
        case .exportDone:
            m.apply(PublicLinkInfo(isPublic: false, domains: cosDomains))
            m.selectPreset(604_800)
            m.exportResult = LinkExportResult(file: URL(fileURLWithPath: "/tmp/" + KitText.t("发布会素材", "Launch assets") + "-links.txt"), count: 100000, truncated: true)
        }
        return m
    }
}

struct LinkHost: View {
    @StateObject var model: PublicLinkDialogModel
    let compact: Bool
    var phoneShare = false
    @Environment(\.lmTheme) private var t

    init(model: PublicLinkDialogModel, compact: Bool, phoneShare: Bool = false) {
        _model = StateObject(wrappedValue: model)
        self.compact = compact
        self.phoneShare = phoneShare
    }

    var body: some View {
        var a = PublicLinkActions()
        if phoneShare { a.share = { _ in } }
        return PublicLinkDialogView(model: model, actions: a, compact: compact)
            .padding(.top, compact ? 47 : 0)
            .background(t.surface)
    }
}

enum SharesScene {
    @MainActor static func model(empty: Bool) -> MySharesModel {
        let m = MySharesModel(service: nil)
        m.loaded = true
        if empty { return m }
        let now = Date()
        let baidu = KitText.t("百度网盘", "Baidu")
        let ali = KitText.t("阿里云盘", "Aliyun")
        m.items = [
            ShareItem(shareID: "1", url: "https://pan.baidu.com/s/1AbCdEfGhIjKlMn", password: "7k2q",
                      paths: ["/" + KitText.t("工作/2026 年度预算.xlsx", "Work/Budget 2026.xlsx")], expires: now.addingTimeInterval(6 * 86400),
                      created: now.addingTimeInterval(-86400), storage: baidu),
            ShareItem(shareID: "2", url: "https://www.alipan.com/s/x9Kq2mVn", paths: ["/" + KitText.t("照片/旅行", "Photos/Trip"), "/b", "/c"],
                      created: now.addingTimeInterval(-3 * 86400), storage: ali),
            ShareItem(shareID: "3", url: "https://pan.baidu.com/s/1ZyXwVuTsRqPoN", password: "m3p9",
                      paths: ["/" + KitText.t("设计稿", "Designs")], expires: now.addingTimeInterval(-2 * 86400),
                      created: now.addingTimeInterval(-9 * 86400), storage: baidu),
            ShareItem(shareID: "4", url: "https://115.com/s/sw3abc", password: "a1b2",
                      paths: ["/" + KitText.t("课程/第一讲.mp4", "Course/Lecture 1.mp4")], expires: now.addingTimeInterval(29 * 86400),
                      created: now.addingTimeInterval(-12 * 86400), storage: "115"),
        ]
        m.errors = [ShareListError(storage: KitText.t("夸克网盘", "Quark"), code: "auth_expired",
                                   message: KitText.t("登录已过期，请重新登录", "Sign-in expired. Sign in again."))]
        return m
    }
}

struct SharesHost: View {
    @StateObject var model: MySharesModel
    let compact: Bool
    @Environment(\.lmTheme) private var t

    init(model: MySharesModel, compact: Bool) {
        _model = StateObject(wrappedValue: model)
        self.compact = compact
    }

    var body: some View {
        VStack(spacing: 0) {
            Text(KitText.t("我的分享", "My Shares"))
                .font(.system(size: compact ? 17 : 20, weight: .semibold))
                .foregroundStyle(t.fg)
                .frame(maxWidth: .infinity, alignment: compact ? .center : .leading)
                .padding(.horizontal, 16)
                .frame(height: 52)
                .padding(.top, compact ? 47 : 0)
                .background(t.surface)
            Rectangle().fill(t.line).frame(height: 1)
            MySharesView(model: model, actions: MySharesActions(), compact: compact)
        }
        .background(t.win)
    }
}

let args = CommandLine.arguments
guard let i = args.firstIndex(of: "--selftest"), i + 1 < args.count else {
    FileHandle.standardError.write(Data("用法：lemuni-ios-selftest --selftest <输出目录>\n".utf8))
    exit(2)
}
let out = URL(fileURLWithPath: args[i + 1])
MainActor.assumeIsolated {
    _ = NSApplication.shared
    do { try Selftest.run(out: out) } catch {
        FileHandle.standardError.write(Data("\(error.localizedDescription)\n".utf8))
        exit(1)
    }
}
#else
print("lemuni-ios-selftest 只在 macOS 上运行")
#endif
