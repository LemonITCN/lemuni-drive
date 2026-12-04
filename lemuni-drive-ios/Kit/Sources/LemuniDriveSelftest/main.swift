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
