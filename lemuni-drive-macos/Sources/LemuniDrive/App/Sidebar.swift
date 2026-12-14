import AppKit
import LemuniDriveKit
import UniformTypeIdentifiers

/// 侧栏（design.md §2，宽 248）：
///   「存储」——每个存储一张小卡片：品牌色方块（两字以内缩写或驱动图标）、名称、容量条（有容量时）或「N 个存储桶」（账号型）、
///   状态徽标（需要重新登录 = warn）；末尾「添加存储」虚线按钮。每个远程服务器也是一张卡片。
///   「活动」——传输（进行中数量徽标）、我的分享（有声明原生分享的存储时）、回收站、定时任务。
///   底部：身份 + 齿轮（设置）。没有「全部文件」。
final class SidebarController: NSViewController {
    /// 打开存储（统一路径，是否新标签）。
    var onOpen: ((String, Bool) -> Void)?
    /// 打开主窗口里的页面（transfers / trash / jobs）。
    var onPage: ((String) -> Void)?
    private let list = NSStackView()
    private let footer = NSStackView()
    private var selectedStorage = ""
    private var selectedPage = ""
    /// 每个存储的容量或存储桶数（按统一路径缓存）。
    private var info: [String: JSON] = [:]
    private var pending: Set<String> = []

    override func loadView() {
        let v = Backdrop(Tok.side)
        list.orientation = .vertical
        list.alignment = .leading
        list.spacing = 4
        list.edgeInsets = NSEdgeInsets(top: 6, left: 12, bottom: 12, right: 12)
        let doc = FlippedView()
        doc.translatesAutoresizingMaskIntoConstraints = false
        list.translatesAutoresizingMaskIntoConstraints = false
        doc.addSubview(list)
        let sv = NSScrollView()
        sv.documentView = doc
        sv.hasVerticalScroller = true
        sv.autohidesScrollers = true
        sv.drawsBackground = false
        NSLayoutConstraint.activate([
            doc.leadingAnchor.constraint(equalTo: sv.contentView.leadingAnchor),
            doc.trailingAnchor.constraint(equalTo: sv.contentView.trailingAnchor),
            doc.topAnchor.constraint(equalTo: sv.contentView.topAnchor),
            list.leadingAnchor.constraint(equalTo: doc.leadingAnchor),
            list.trailingAnchor.constraint(equalTo: doc.trailingAnchor),
            list.topAnchor.constraint(equalTo: doc.topAnchor),
            list.bottomAnchor.constraint(equalTo: doc.bottomAnchor),
        ])
        footer.orientation = .horizontal
        footer.spacing = 6
        footer.edgeInsets = NSEdgeInsets(top: 8, left: 16, bottom: 10, right: 10)
        let line = Backdrop(Tok.line)
        line.heightAnchor.constraint(equalToConstant: 1).isActive = true
        let stack = UI.vstack([sv, line, footer], spacing: 0)
        for x in [sv, line, footer] as [NSView] { x.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true }
        sv.setContentHuggingPriority(.init(1), for: .vertical)
        stack.translatesAutoresizingMaskIntoConstraints = false
        v.addSubview(stack)
        NSLayoutConstraint.activate([
            stack.leadingAnchor.constraint(equalTo: v.leadingAnchor),
            stack.trailingAnchor.constraint(equalTo: v.trailingAnchor),
            stack.topAnchor.constraint(equalTo: v.safeAreaLayoutGuide.topAnchor),
            stack.bottomAnchor.constraint(equalTo: v.bottomAnchor),
        ])
        view = v
        Theme.changed.on(self) { [weak self] in self?.reload(force: true) }
        AppState.shared.events.on(self) { [weak self] type, data in
            guard let self, type == "storage.status" else { return }
            self.info[data["path"].string ?? ("/" + data["name"].str)] = nil
        }
        reload()
    }

    // MARK: 内容

    private var signature = ""

    /// 重建侧栏；内容（存储、徽标数、身份）没变时不重建（任务进度事件很频繁）。
    func reload(force: Bool = false) {
        guard isViewLoaded else { return }
        let st = AppState.shared
        let sig = [st.rootEntries.map { $0.text() }.joined(), String(st.running.count + st.uploads.active.count), String(st.has("jobs")), String(st.hasShareStorage),
                   st.managing?.text() ?? "", st.info.text(), Prefs.density, L10n.lang].joined(separator: "|")
        if !force && sig == signature { return }
        signature = sig
        var views: [NSView] = [section(tr("side.storages"))]
        for e in st.rootEntries {
            let c = StorageCard(entry: e, info: info[e["path"].str] ?? .null)
            c.selected = e["path"].str == selectedStorage
            let p = e["path"].str
            c.onClick = { [weak self] ev in self?.onOpen?(p, ev.modifierFlags.contains(.command)) }
            c.onRightClick = { [weak self] _ in self?.menu(for: e) }
            views.append(c)
            fetchInfo(e)
        }
        let add = AddStorageButton()
        add.onClick = { [weak self, weak add] _ in if let add { self?.showAddMenu(add) } }
        add.onRightClick = { _ in
            let m = NSMenu()
            m.addItem(NSMenuItem(tr("side.manage_in_settings"), symbol: "gearshape") { App.delegate?.showSettings("storages") })
            return m
        }
        views.append(add)
        views.append(section(tr("side.activity")))
        let n = st.running.count + st.uploads.active.count
        views.append(activity("transfers", tr("nav.transfers"), "arrow.up.arrow.down", badge: n))
        if st.hasShareStorage { views.append(activity("shares", tr("nav.shares"), "link", badge: 0)) }
        views.append(activity("trash", tr("nav.trash"), "trash", badge: 0))
        if st.has("jobs") { views.append(activity("jobs", tr("nav.jobs"), "calendar.badge.clock", badge: 0)) }
        list.setViews(views, in: .top)
        for v in views { v.widthAnchor.constraint(equalTo: list.widthAnchor, constant: -24).isActive = true }
        list.setCustomSpacing(10, after: add)
        refreshFooter()
    }

    private func section(_ t: String) -> NSView {
        let l = UI.label(t, size: 11, weight: .semibold, color: Tok.fg3)
        let w = NSView()
        UI.pin(l, in: w, insets: NSEdgeInsets(top: 10, left: 6, bottom: 4, right: 4))
        return w
    }

    private func activity(_ id: String, _ title: String, _ symbol: String, badge: Int) -> NSView {
        let r = ActivityRow(title: title, symbol: symbol, badge: badge)
        r.pageID = id
        r.selected = selectedPage == id
        r.onClick = { [weak self] _ in self?.onPage?(id) }
        return r
    }

    /// 侧栏选中（主窗口的当前页与焦点窗格的位置）。
    func select(path: String) {
        let c = Paths.components(path)
        let roots = AppState.shared.rootEntries.map { $0["path"].str }
        var key = ""
        if c.count >= 2, roots.contains("/" + c[0] + "/" + c[1]) { key = "/" + c[0] + "/" + c[1] }
        else if let f = c.first { key = "/" + f }
        let changed = key != selectedStorage || !selectedPage.isEmpty
        selectedStorage = key
        selectedPage = ""
        if changed { applySelection() }
    }

    func select(page: String) {
        let changed = selectedPage != page || !selectedStorage.isEmpty
        selectedPage = page
        selectedStorage = ""
        if changed { applySelection() }
    }

    private func applySelection() {
        for v in list.arrangedSubviews {
            if let c = v as? StorageCard { c.selected = c.entry["path"].str == selectedStorage }
            if let r = v as? ActivityRow { r.selected = r.pageID == selectedPage }
        }
    }

    /// 自测：直接给某个存储的容量 / 桶数。
    func setInfo(_ path: String, _ j: JSON) { info[path] = j }

    /// 容量（/quota）与账号型存储的桶数（第一层目录数），每个存储取一次。
    private func fetchInfo(_ e: JSON) {
        let p = e["path"].str
        guard e["kind"].str == "storage", info[p] == nil, !pending.contains(p), e["status"].str == "ok" || e["status"].str.isEmpty else { return }
        pending.insert(p)
        let account = e["driver"].str.hasSuffix("_account")
        Task {
            let api = AppState.shared.api
            var j: JSON = [:]
            if account {
                if let r = try? await api.get("/fs/list", ["path": p, "limit": "1000"], timeout: 30) { j["buckets"] = JSON(r.items.filter { $0["is_dir"].bool }.count) }
            } else if let q = try? await api.get("/quota", ["path": p], timeout: 15) {
                j = q
            }
            pending.remove(p)
            info[p] = j
            for case let c as StorageCard in list.arrangedSubviews where c.entry["path"].str == p { c.info = j }
        }
    }

    private func refreshFooter() {
        let st = AppState.shared
        var views: [NSView] = []
        if let m = st.managing {
            let icon = NSImageView(image: sym("server.rack", size: 13) ?? NSImage())
            icon.contentTintColor = Tok.accent
            let back = UI.button(tr("banner.back_local")) { App.delegate?.stopManaging() }
            back.controlSize = .small
            views = [icon, UI.label(m["name"].str, size: 12, weight: .medium, color: Tok.fg), UI.spacer(), back]
        } else {
            let who = st.info["local_owner"].bool ? tr("side.local_owner") : st.info["user"]["username"].str
            let avatar = Avatar(text: who)
            let name = UI.label(who, size: 12.5, weight: .medium, color: Tok.fg)
            name.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
            views = [avatar, name, UI.spacer()]
        }
        let gear = NSButton(image: sym("gearshape", size: 14) ?? NSImage(), target: nil, action: nil)
        gear.isBordered = false
        gear.bezelStyle = .inline
        gear.contentTintColor = Tok.fg2
        gear.toolTip = tr("menu.settings").replacingOccurrences(of: "…", with: "")
        gear.setAccessibilityLabel(gear.toolTip)
        gear.onAction { _ in App.delegate?.showSettings() }
        views.append(gear)
        footer.setViews(views, in: .leading)
    }

    // MARK: 「添加存储」

    private func showAddMenu(_ anchor: NSView) {
        let m = StoragesPage.addMenu { d in
            let e = StorageEditor(driver: d, storage: nil)
            e.onSaved = {
                Task { await AppState.shared.refreshRoot() }
                (App.settings?.page("storages") as? StoragesPage)?.reload()
            }
            e.present(in: App.mainWindow)
        }
        m.popUp(positioning: nil, at: NSPoint(x: 0, y: anchor.bounds.maxY + 4), in: anchor)
    }

    // MARK: 右键菜单

    private func menu(for e: JSON) -> NSMenu {
        let menu = NSMenu()
        let win = App.mainWindow
        let p = e["path"].str
        menu.addItem(NSMenuItem(tr("files.open_new_tab"), symbol: "plus.square.on.square") { [weak self] in self?.onOpen?(p, true) })
        menu.addItem(.separator())
        switch e["kind"].str {
        case "storage":
            let name = e["name"].str
            let d = StoragesPage.driver(e["driver"].str)
            // 远程服务器下的存储由服务器管理：只给浏览
            if Paths.components(p).count <= 1 {
                if d.map({ !$0["auth"]["modes"].array.isEmpty }) ?? false {
                    menu.addItem(NSMenuItem(tr("storages.relogin"), symbol: "person.badge.key") { StoragesPage.open(name: name, relogin: true, in: win) })
                }
                menu.addItem(NSMenuItem(tr("common.edit") + "…", symbol: "pencil") { StoragesPage.open(name: name, relogin: false, in: win) })
                menu.addItem(.separator())
                menu.addItem(NSMenuItem(tr("side.manage_in_settings"), symbol: "gearshape") { App.delegate?.showSettings("storages") })
            }
        case "remote":
            menu.addItem(NSMenuItem(tr("side.manage_in_settings"), symbol: "gearshape") { App.delegate?.showSettings("remotes") })
        default: break
        }
        menu.addItem(NSMenuItem(tr("files.copy_path"), symbol: "link") { Clipboard.copy(p) })
        return menu
    }
}

/// 侧栏的一张存储卡片。
final class StorageCard: HoverSurface {
    let entry: JSON
    var info: JSON { didSet { refresh() } }
    var selected = false { didSet { refresh(); needsDisplay = true } }
    private let tile: TileView
    private let title = UI.label("", size: 13, weight: .medium, color: Tok.fg)
    private let sub = UI.label("", size: 11, color: Tok.fg3)
    private let meter = Meter()
    private let badge = Surface(fill: Tok.warnSoft, stroke: nil, radius: 999)
    private let badgeText = UI.label("", size: 10.5, weight: .semibold, color: Tok.warn)

    init(entry: JSON, info: JSON) {
        self.entry = entry
        self.info = info
        tile = TileView(driver: entry["driver"].str, remote: entry["kind"].str == "remote")
        super.init(fill: nil, stroke: nil, radius: Tok.rCard)
        let compact = Theme.compact
        let side: CGFloat = compact ? 26 : 32
        tile.widthAnchor.constraint(equalToConstant: side).isActive = true
        tile.heightAnchor.constraint(equalToConstant: side).isActive = true
        title.stringValue = entry["name"].str
        title.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        UI.pin(badgeText, in: badge, insets: NSEdgeInsets(top: 1, left: 7, bottom: 1, right: 7))
        badge.setContentHuggingPriority(.required, for: .horizontal)
        badge.setContentCompressionResistancePriority(.required, for: .horizontal)
        let top = UI.hstack([title, UI.spacer(), badge], spacing: 6)
        meter.heightAnchor.constraint(equalToConstant: 4).isActive = true
        meter.widthAnchor.constraint(equalToConstant: 56).isActive = true
        let bottom = UI.hstack([meter, sub], spacing: 6)
        sub.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        let col = UI.vstack([top, bottom], spacing: compact ? 2 : 4)
        top.widthAnchor.constraint(equalTo: col.widthAnchor).isActive = true
        let row = UI.hstack([tile, col], spacing: 10)
        UI.pin(row, in: self, insets: NSEdgeInsets(top: compact ? 6 : 9, left: 8, bottom: compact ? 6 : 9, right: 8))
        refresh()
    }
    required init?(coder: NSCoder) { fatalError() }

    private func refresh() {
        title.textColor = selected ? Tok.accentInk : Tok.fg
        badge.isHidden = true
        meter.isHidden = true
        sub.textColor = Tok.fg3
        switch entry["status"].str {
        case "auth_expired", "needs_login":
            badge.isHidden = false
            badge.fill = Tok.warnSoft
            badgeText.textColor = Tok.warn
            badgeText.stringValue = tr("side.relogin_badge")
        case "error":
            badge.isHidden = false
            badge.fill = Tok.dangerSoft
            badgeText.textColor = Tok.danger
            badgeText.stringValue = tr("files.status_error")
        default: break
        }
        if entry["kind"].str == "remote" {
            sub.stringValue = tr("files.kind_remote")
        } else if !info["buckets"].isNull {
            sub.stringValue = tr("side.buckets", ["n": info["buckets"].int])
        } else if info["total"].int64 > 0 {
            meter.isHidden = false
            meter.value = info["used"].double / info["total"].double
            sub.stringValue = Fmt.bytes(info["used"].int64) + " / " + Fmt.bytes(info["total"].int64)
        } else if entry["status"].str == "disabled" {
            sub.stringValue = tr("files.status_disabled")
        } else {
            sub.stringValue = AppState.shared.drivers.first { $0["id"].str == entry["driver"].str }.map { bi($0, "name", "name_en") } ?? entry["driver"].str
        }
        toolTip = [entry["name"].str, entry["status_message"].str].filter { !$0.isEmpty }.joined(separator: "\n")
        setAccessibilityLabel(entry["name"].str + "，" + sub.stringValue)
        alphaValue = entry["status"].str == "disabled" ? 0.6 : 1
    }

    override func draw(_ dirtyRect: NSRect) {
        fill = selected ? Tok.accentSoft : (hovering ? Tok.surface2 : nil)
        super.draw(dirtyRect)
    }
}

/// 存储的品牌色方块。
final class TileView: NSView {
    let driver: String, remote: Bool
    init(driver: String, remote: Bool) { self.driver = driver; self.remote = remote; super.init(frame: .zero); translatesAutoresizingMaskIntoConstraints = false }
    required init?(coder: NSCoder) { fatalError() }
    override var isFlipped: Bool { true }
    override func draw(_ dirtyRect: NSRect) { Glyph.storageTile(in: bounds, driver: driver, remote: remote) }
}

/// 「添加存储」虚线按钮。
final class AddStorageButton: HoverSurface {
    init() {
        super.init(fill: nil, stroke: Tok.line, radius: Tok.rCard)
        dashed = true
        strokeWidth = 1.2
        let icon = NSImageView(image: sym("plus", size: 12, weight: .semibold) ?? NSImage())
        icon.contentTintColor = Tok.fg2
        let l = UI.label(tr("side.add_storage"), size: 12.5, color: Tok.fg2)
        let row = UI.hstack([icon, l], spacing: 6)
        row.translatesAutoresizingMaskIntoConstraints = false
        addSubview(row)
        NSLayoutConstraint.activate([
            row.centerXAnchor.constraint(equalTo: centerXAnchor),
            row.centerYAnchor.constraint(equalTo: centerYAnchor),
            heightAnchor.constraint(equalToConstant: Theme.compact ? 32 : 38),
        ])
        setAccessibilityLabel(l.stringValue)
    }
    required init?(coder: NSCoder) { fatalError() }

    override func draw(_ dirtyRect: NSRect) {
        fill = hovering ? Tok.surface2 : nil
        stroke = hovering ? Tok.accent : Tok.fg3.withAlphaComponent(0.6)
        super.draw(dirtyRect)
    }
}

/// 「活动」分组的一行：图标 + 名称 + 数量徽标。
final class ActivityRow: HoverSurface {
    var pageID = ""
    var selected = false { didSet { refresh(); needsDisplay = true } }
    private let icon = NSImageView()
    private let label = UI.label("", size: 13, color: Tok.fg)
    private let badge = Surface(fill: Tok.accent, stroke: nil, radius: 999)

    init(title: String, symbol: String, badge n: Int) {
        super.init(fill: nil, stroke: nil, radius: Tok.rSmall)
        icon.image = sym(symbol, size: 13)
        label.stringValue = title
        let bt = UI.label(String(n), size: 10.5, weight: .bold, color: .white)
        UI.pin(bt, in: badge, insets: NSEdgeInsets(top: 1, left: 7, bottom: 1, right: 7))
        badge.isHidden = n == 0
        icon.widthAnchor.constraint(equalToConstant: 18).isActive = true
        let row = UI.hstack([icon, label, UI.spacer(), badge], spacing: 8)
        UI.pin(row, in: self, insets: NSEdgeInsets(top: Theme.compact ? 4 : 6, left: 10, bottom: Theme.compact ? 4 : 6, right: 8))
        setAccessibilityLabel(n > 0 ? "\(title) \(n)" : title)
        refresh()
    }
    required init?(coder: NSCoder) { fatalError() }

    private func refresh() {
        icon.contentTintColor = selected ? Tok.accentInk : Tok.fg2
        label.textColor = selected ? Tok.accentInk : Tok.fg
        label.font = .systemFont(ofSize: 13, weight: selected ? .medium : .regular)
    }

    override func draw(_ dirtyRect: NSRect) {
        fill = selected ? Tok.accentSoft : (hovering ? Tok.surface2 : nil)
        super.draw(dirtyRect)
    }
}

/// 身份头像：首字。
final class Avatar: NSView {
    let text: String
    init(text: String) {
        self.text = text
        super.init(frame: .zero)
        translatesAutoresizingMaskIntoConstraints = false
        widthAnchor.constraint(equalToConstant: 22).isActive = true
        heightAnchor.constraint(equalToConstant: 22).isActive = true
    }
    required init?(coder: NSCoder) { fatalError() }
    override func draw(_ dirtyRect: NSRect) {
        Tok.accentSoft.setFill()
        NSBezierPath(ovalIn: bounds).fill()
        let s = NSAttributedString(string: String(text.prefix(1)).uppercased(),
                                   attributes: [.font: NSFont.systemFont(ofSize: 11, weight: .semibold), .foregroundColor: Tok.accentInk])
        let sz = s.size()
        s.draw(at: NSPoint(x: bounds.midX - sz.width / 2, y: bounds.midY - sz.height / 2))
    }
}

/// 图标：存储按驱动分组，文件按类型。
enum Icons {
    static func driver(_ id: String) -> String {
        switch id.hasSuffix("_account") ? String(id.dropLast(8)) : id {
        case "baidu", "aliyundrive": return "cloud"
        case "s3", "oss", "cos": return "shippingbox"
        case "webdav", "sftp", "ftp", "smb": return "network"
        case "local": return "internaldrive"
        case "lemuni": return "server.rack"
        default: return "externaldrive"
        }
    }

    private static var cache: [String: NSImage] = [:]

    /// 文件 / 目录的系统图标（选择目录等对话框里用，与 Finder 一致）。
    static func file(_ e: JSON, size: CGFloat = 16) -> NSImage {
        if e["kind"].str == "storage" || e["kind"].str == "remote" {
            let s = e["kind"].str == "remote" ? "server.rack" : driver(e["driver"].str)
            return sym(s, size: size * 0.8) ?? NSImage()
        }
        let ext = e["is_dir"].bool ? "/dir" : (e["name"].str as NSString).pathExtension.lowercased()
        let k = "\(ext)@\(size)"
        if let i = cache[k] { return i }
        let img: NSImage
        if e["is_dir"].bool {
            img = NSWorkspace.shared.icon(for: .folder)
        } else if let t = UTType(filenameExtension: ext) {
            img = NSWorkspace.shared.icon(for: t)
        } else {
            img = NSWorkspace.shared.icon(for: .data)
        }
        let copy = img.copy() as! NSImage
        copy.size = NSSize(width: size, height: size)
        cache[k] = copy
        return copy
    }

    /// 文件种类说明（「种类」列）。
    static func kind(_ e: JSON) -> String {
        if e["kind"].str == "storage" { return tr("files.kind_storage") }
        if e["kind"].str == "remote" { return tr("files.kind_remote") }
        if Glyph.isBucket(e) { return tr("files.kind_bucket") }
        if e["is_dir"].bool { return tr("files.kind_folder") }
        let ext = (e["name"].str as NSString).pathExtension
        if ext.isEmpty { return tr("files.kind_file") }
        // 跟界面语言走（系统的 UTType 说明跟系统语言，中文界面里会出现英文）
        let k: String
        switch FileKind.of(ext: ext.lowercased()) {
        case .pdf: return tr("kind.pdf")
        case .doc: k = "kind.doc"
        case .sheet: k = "kind.sheet"
        case .slides: k = "kind.slides"
        case .archive: k = "kind.archive"
        case .code: k = "kind.code"
        case .image: k = "kind.image"
        case .video: k = "kind.video"
        case .audio: k = "kind.audio"
        default: k = "kind.other"
        }
        return tr(k, ["ext": ext.uppercased()])
    }
}
