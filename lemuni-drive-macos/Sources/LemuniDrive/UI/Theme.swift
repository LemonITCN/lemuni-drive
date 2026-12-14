import AppKit
import LemuniDriveKit

// 设计令牌（docs/design.md §1）：颜色、圆角、间距、密度与强调色。七端同一套数值。
// 颜色全部是动态色（随深浅外观解析），强调色另随「设置 → 外观」的选择变化；改了偏好后 Theme.changed 通知各视图重画。

extension NSColor {
    /// 0xRRGGBB。
    nonisolated convenience init(hex: UInt32, alpha: CGFloat = 1) {
        self.init(srgbRed: CGFloat((hex >> 16) & 0xff) / 255, green: CGFloat((hex >> 8) & 0xff) / 255,
                  blue: CGFloat(hex & 0xff) / 255, alpha: alpha)
    }
}

/// 强调色（design.md §5）：五种预设 + 跟随系统强调色。
nonisolated enum Accent: String, CaseIterable, Sendable {
    case lime, ocean, indigo, coral, graphite, system

    /// (accent, accent-soft, accent-ink)，浅色与深色各一组。
    var palette: (light: (UInt32, UInt32, UInt32), dark: (UInt32, UInt32, UInt32)) {
        switch self {
        case .lime, .system: return ((0x2F9E57, 0xE3F3E8, 0x1F7A40), (0x4CC277, 0x1D3325, 0x7FDCA0))
        case .ocean: return ((0x1F74D6, 0xE2EDFA, 0x1659A8), (0x4E9BF0, 0x172B42, 0x9CC8FA))
        case .indigo: return ((0x5B50D6, 0xECEAFB, 0x4438AE), (0x8D83F2, 0x262245, 0xBDB6FF))
        case .coral: return ((0xD9583A, 0xFBEAE4, 0xAE3F22), (0xF08566, 0x3B231B, 0xFFB7A0))
        case .graphite: return ((0x4B5560, 0xE8ECEF, 0x2D353D), (0xA9B3BC, 0x272C31, 0xD6DCE1))
        }
    }
}

/// 颜色令牌。
nonisolated enum Tok {
    /// 当前强调色（改偏好时由 Theme.apply 更新；绘制时读，不每次读 UserDefaults）。
    nonisolated(unsafe) static var accentChoice: Accent = .lime

    static func isDark(_ ap: NSAppearance) -> Bool { ap.bestMatch(from: [.aqua, .darkAqua]) == .darkAqua }

    static func dyn(_ light: UInt32, _ dark: UInt32) -> NSColor {
        NSColor(name: nil) { ap in NSColor(hex: isDark(ap) ? dark : light) }
    }

    static let bg = dyn(0xEEF1EE, 0x0F1311)
    static let win = dyn(0xF8FAF8, 0x161B18)
    static let side = dyn(0xF1F4F1, 0x131815)
    static let surface = dyn(0xFFFFFF, 0x1C221E)
    static let surface2 = dyn(0xF4F7F4, 0x212823)
    static let line = dyn(0xE1E7E1, 0x2A322D)
    static let fg = dyn(0x17201A, 0xE8EEE9)
    static let fg2 = dyn(0x5C685F, 0xA3ADA6)
    static let fg3 = dyn(0x8B968E, 0x6F7A72)
    static let warn = dyn(0xC27A12, 0xE0A54A)
    static let warnSoft = dyn(0xFBF0DD, 0x3A2E18)
    static let danger = dyn(0xC8463C, 0xE36B60)
    static let dangerSoft = dyn(0xFBE6E4, 0x3A1F1C)
    /// 卡片悬浮阴影的颜色（深色加深）。
    static let shadow = NSColor(name: nil) { ap in NSColor.black.withAlphaComponent(isDark(ap) ? 0.45 : 0.10) }

    /// 0 = accent，1 = accent-soft，2 = accent-ink。
    private static func accentRole(_ role: Int, _ ap: NSAppearance) -> NSColor {
        let dark = isDark(ap)
        if accentChoice == .system {
            var base = NSColor.controlAccentColor
            ap.performAsCurrentDrawingAppearance { base = NSColor.controlAccentColor.usingColorSpace(.sRGB) ?? base }
            switch role {
            case 1: return base.withAlphaComponent(dark ? 0.24 : 0.14)
            case 2: return dark ? (base.blended(withFraction: 0.35, of: .white) ?? base) : (base.blended(withFraction: 0.25, of: .black) ?? base)
            default: return base
            }
        }
        let p = dark ? accentChoice.palette.dark : accentChoice.palette.light
        return NSColor(hex: role == 0 ? p.0 : role == 1 ? p.1 : p.2)
    }

    static let accent = NSColor(name: nil) { accentRole(0, $0) }
    static let accentSoft = NSColor(name: nil) { accentRole(1, $0) }
    static let accentInk = NSColor(name: nil) { accentRole(2, $0) }

    /// 预设强调色的样色（设置页色块）。
    static func swatch(_ a: Accent) -> NSColor {
        if a == .system { return .controlAccentColor }
        return NSColor(name: nil) { ap in NSColor(hex: isDark(ap) ? a.palette.dark.0 : a.palette.light.0) }
    }

    // 圆角与间距
    static let rWindow: CGFloat = 16
    static let rCard: CGFloat = 12
    static let rSmall: CGFloat = 8
}

/// 外观偏好（design.md §5），存在界面自己的 UserDefaults 里。
extension Prefs {
    static var accent: Accent {
        get { Accent(rawValue: d.string(forKey: "accent") ?? "") ?? .lime }
        set { d.set(newValue.rawValue, forKey: "accent") }
    }
    /// system / light / dark。
    static var appearance: String { get { d.string(forKey: "appearance") ?? "system" } set { d.set(newValue, forKey: "appearance") } }
    /// comfortable / compact。
    static var density: String { get { d.string(forKey: "density") ?? "comfortable" } set { d.set(newValue, forKey: "density") } }
    /// 新目录的默认视图：cards / list。
    static var defaultView: String {
        get {
            if let v = d.string(forKey: "default_view") { return v }
            return d.string(forKey: "file_view") == "list" ? "list" : "cards"
        }
        set { d.set(newValue, forKey: "default_view") }
    }
    static var defaultCardSize: Int {
        get { let v = d.integer(forKey: "default_card_size"); return v == 0 ? 148 : Theme.clampCard(v) }
        set { d.set(Theme.clampCard(newValue), forKey: "default_card_size") }
    }
    static var showHidden: Bool { get { d.bool(forKey: "show_hidden") } set { d.set(newValue, forKey: "show_hidden") } }
    static var showExtensions: Bool { get { d.object(forKey: "show_extensions") as? Bool ?? true } set { d.set(newValue, forKey: "show_extensions") } }
}

enum Theme {
    static let cardMin = 96, cardMax = 240
    static func clampCard(_ v: Int) -> Int { min(cardMax, max(cardMin, v)) }

    /// 外观偏好变化（强调色、深浅、密度、隐藏文件等）。
    static let changed = Signal<Void>()

    static var compact: Bool { Prefs.density == "compact" }
    /// 列表行高（随密度）。
    static var rowHeight: CGFloat { compact ? 24 : 30 }

    /// 按偏好设置应用外观（启动时与改偏好后调用）。
    static func apply() {
        Tok.accentChoice = Prefs.accent
        if !App.selftest {
            switch Prefs.appearance {
            case "light": NSApp.appearance = NSAppearance(named: .aqua)
            case "dark": NSApp.appearance = NSAppearance(named: .darkAqua)
            default: NSApp.appearance = nil
            }
        }
        for w in NSApp.windows { if let v = w.contentView?.superview ?? w.contentView { redraw(v) } }
        changed.emit(())
    }

    /// 递归标记重画（层缓存的内容不会因为强调色变化自己更新）。
    static func redraw(_ v: NSView) {
        v.needsDisplay = true
        for s in v.subviews { redraw(s) }
    }

    /// 显示名：不显示扩展名时去掉文件的扩展名（目录不变）。
    static func displayName(_ e: JSON) -> String {
        let n = e["name"].str
        if Prefs.showExtensions || e["is_dir"].bool || !e["kind"].isNull { return n }
        let base = (n as NSString).deletingPathExtension
        return base.isEmpty ? n : base
    }
}

// MARK: - 绘制型视图

/// 用 draw(_:) 画的圆角面（不依赖层：离屏 cacheDisplay 取图与屏幕上一致，动态色在绘制时按外观解析）。
class Surface: NSView {
    var fill: NSColor? { didSet { needsDisplay = true } }
    var stroke: NSColor? { didSet { needsDisplay = true } }
    var strokeWidth: CGFloat = 1 { didSet { needsDisplay = true } }
    var radius: CGFloat = Tok.rSmall { didSet { needsDisplay = true } }
    var dashed = false { didSet { needsDisplay = true } }
    /// 悬浮阴影（卡片）；画在边界内，四周留 inset。
    var shadowed = false { didSet { needsDisplay = true } }
    var inset: CGFloat = 0 { didSet { needsDisplay = true } }
    /// 只圆上面两个角（标签页）。
    var topOnly = false

    init(fill: NSColor? = nil, stroke: NSColor? = nil, radius: CGFloat = Tok.rSmall) {
        self.fill = fill; self.stroke = stroke; self.radius = radius
        super.init(frame: .zero)
    }
    required init?(coder: NSCoder) { fatalError() }

    override var isFlipped: Bool { true }

    func path(_ r: NSRect) -> NSBezierPath {
        let rad = min(radius, r.height / 2, r.width / 2)
        if !topOnly { return NSBezierPath(roundedRect: r, xRadius: rad, yRadius: rad) }
        let p = NSBezierPath()
        p.move(to: NSPoint(x: r.minX, y: r.maxY))
        p.line(to: NSPoint(x: r.minX, y: r.minY + rad))
        p.appendArc(withCenter: NSPoint(x: r.minX + rad, y: r.minY + rad), radius: rad, startAngle: 180, endAngle: 270)
        p.line(to: NSPoint(x: r.maxX - rad, y: r.minY))
        p.appendArc(withCenter: NSPoint(x: r.maxX - rad, y: r.minY + rad), radius: rad, startAngle: 270, endAngle: 360)
        p.line(to: NSPoint(x: r.maxX, y: r.maxY))
        p.close()
        return p
    }

    override func draw(_ dirtyRect: NSRect) {
        let r = bounds.insetBy(dx: inset + strokeWidth / 2, dy: inset + strokeWidth / 2)
        guard r.width > 0, r.height > 0 else { return }
        let p = path(r)
        if shadowed, let f = fill {
            NSGraphicsContext.saveGraphicsState()
            let s1 = NSShadow()
            s1.shadowColor = Tok.shadow
            s1.shadowBlurRadius = 18
            s1.shadowOffset = NSSize(width: 0, height: -6)
            s1.set()
            f.setFill()
            p.fill()
            NSGraphicsContext.restoreGraphicsState()
        }
        if let f = fill { f.setFill(); p.fill() }
        if let s = stroke {
            s.setStroke()
            p.lineWidth = strokeWidth
            if dashed { p.setLineDash([4, 3], count: 2, phase: 0) }
            p.stroke()
        }
    }
}

/// 带悬停状态与点击回调的面（侧栏卡片、面包屑、标签页）。
class HoverSurface: Surface {
    var onClick: ((NSEvent) -> Void)?
    var onRightClick: ((NSEvent) -> NSMenu?)?
    private(set) var hovering = false
    var onHover: ((Bool) -> Void)?
    private var area: NSTrackingArea?

    override func updateTrackingAreas() {
        super.updateTrackingAreas()
        if let a = area { removeTrackingArea(a) }
        let a = NSTrackingArea(rect: bounds, options: [.mouseEnteredAndExited, .activeInKeyWindow, .inVisibleRect], owner: self)
        addTrackingArea(a)
        area = a
    }
    override func mouseEntered(with event: NSEvent) { hovering = true; onHover?(true); needsDisplay = true }
    override func mouseExited(with event: NSEvent) { hovering = false; onHover?(false); needsDisplay = true }
    override func mouseDown(with event: NSEvent) {}
    override func mouseUp(with event: NSEvent) {
        let p = convert(event.locationInWindow, from: nil)
        if bounds.contains(p) { onClick?(event) }
    }
    override func menu(for event: NSEvent) -> NSMenu? { onRightClick?(event) }
    override func accessibilityRole() -> NSAccessibility.Role? { .button }
    override func isAccessibilityElement() -> Bool { true }
    override func accessibilityPerformPress() -> Bool { if let e = NSApp.currentEvent { onClick?(e) }; return true }
}

/// 纯色背景（窗口、侧栏、内容区底色）。
/// 只填自己的边界：按 macOS 14 及以后的 SDK 链接时视图默认不裁剪到边界，draw 拿到的 dirtyRect 可能远大于视图本身，
/// 直接填 dirtyRect 会盖住别的视图（0.1.2 侧栏那条 1 像素分隔线把上面整片存储卡片都盖掉了）。
final class Backdrop: NSView {
    var color: NSColor { didSet { needsDisplay = true } }
    init(_ c: NSColor) { color = c; super.init(frame: .zero) }
    required init?(coder: NSCoder) { fatalError() }
    override func draw(_ dirtyRect: NSRect) { color.setFill(); dirtyRect.intersection(bounds).fill() }
}

/// 细进度条（顶栏后台刷新时）：不定进度时一段强调色来回移动。
final class ThinProgress: NSView {
    private var timer: Timer?
    private var phase: CGFloat = 0
    var running: Bool { timer != nil }

    override var isFlipped: Bool { true }

    func start() {
        guard timer == nil else { return }
        isHidden = false
        let t = Timer(timeInterval: 1.0 / 30, repeats: true) { [weak self] _ in
            MainActor.assumeIsolated {
                guard let self else { return }
                self.phase = (self.phase + 0.02).truncatingRemainder(dividingBy: 1.4)
                self.needsDisplay = true
            }
        }
        RunLoop.main.add(t, forMode: .common)
        timer = t
    }

    func stop() {
        timer?.invalidate()
        timer = nil
        isHidden = true
    }

    override func draw(_ dirtyRect: NSRect) {
        Tok.accentSoft.setFill()
        bounds.fill()
        let w = bounds.width * 0.3
        let x = (phase - 0.3) * bounds.width
        Tok.accent.setFill()
        NSRect(x: x, y: 0, width: w, height: bounds.height).intersection(bounds).fill()
    }
}

// MARK: - 线性图形（文件夹、文件标签、存储方块）

/// 文件类型的分类与颜色（design.md §3：PDF 红、文档蓝、表格绿、压缩包琥珀、代码灰紫……）。
enum FileKind {
    case folder, pdf, doc, sheet, slides, archive, code, image, video, audio, other

    static func of(_ e: JSON) -> FileKind {
        if e["is_dir"].bool { return .folder }
        return of(ext: (e["name"].str as NSString).pathExtension.lowercased())
    }

    static func of(ext: String) -> FileKind {
        switch ext {
        case "pdf": return .pdf
        case "doc", "docx", "pages", "rtf", "txt", "md", "odt", "wps": return .doc
        case "xls", "xlsx", "csv", "numbers", "ods", "tsv": return .sheet
        case "ppt", "pptx", "key", "odp": return .slides
        case "zip", "rar", "7z", "gz", "tgz", "tar", "bz2", "xz", "dmg", "pkg", "iso", "apk", "ipa": return .archive
        case "go", "swift", "js", "ts", "tsx", "jsx", "py", "rb", "rs", "java", "kt", "c", "h", "cpp", "hpp", "cs", "sh", "json",
             "yaml", "yml", "toml", "xml", "html", "css", "scss", "vue", "sql", "php", "lua", "m", "mm", "ini", "conf", "log": return .code
        case "png", "jpg", "jpeg", "gif", "heic", "heif", "webp", "tif", "tiff", "bmp", "svg", "raw", "psd": return .image
        case "mp4", "mov", "m4v", "mkv", "avi", "webm", "flv", "wmv": return .video
        case "mp3", "m4a", "aac", "flac", "wav", "ogg", "opus", "ape": return .audio
        default: return .other
        }
    }

    var color: NSColor {
        switch self {
        case .folder: return Tok.accent
        case .pdf: return Tok.dyn(0xD2463C, 0xE8675D)
        case .doc: return Tok.dyn(0x2F6FDB, 0x5B93EC)
        case .sheet: return Tok.dyn(0x2E9B5A, 0x4CC277)
        case .slides: return Tok.dyn(0xDD7426, 0xF09A55)
        case .archive: return Tok.dyn(0xC28A12, 0xE0A94A)
        case .code: return Tok.dyn(0x6C6790, 0x9D98C2)
        case .image: return Tok.dyn(0x1E949B, 0x45BFC5)
        case .video: return Tok.dyn(0x8A4FD3, 0xAE84EA)
        case .audio: return Tok.dyn(0xCC4A83, 0xE57AAA)
        case .other: return Tok.dyn(0x7D8792, 0x8C969F)
        }
    }

    var isImage: Bool { self == .image }
}

enum Glyph {
    /// 文件夹：强调色，后片稍深、前片稍浅。
    static func folder(in r: NSRect, color: NSColor = Tok.accent) {
        let w = r.width, h = r.height
        let back = NSBezierPath()
        let tabW = w * 0.38, tabH = h * 0.12
        let top = r.minY + h * 0.12
        back.move(to: NSPoint(x: r.minX, y: top + tabH + w * 0.05))
        back.appendArc(from: NSPoint(x: r.minX, y: top), to: NSPoint(x: r.minX + w * 0.1, y: top), radius: w * 0.06)
        back.line(to: NSPoint(x: r.minX + tabW - w * 0.04, y: top))
        back.line(to: NSPoint(x: r.minX + tabW + w * 0.04, y: top + tabH))
        back.appendArc(from: NSPoint(x: r.maxX, y: top + tabH), to: NSPoint(x: r.maxX, y: r.maxY), radius: w * 0.06)
        back.appendArc(from: NSPoint(x: r.maxX, y: r.maxY), to: NSPoint(x: r.minX, y: r.maxY), radius: w * 0.06)
        back.appendArc(from: NSPoint(x: r.minX, y: r.maxY), to: NSPoint(x: r.minX, y: top), radius: w * 0.06)
        back.close()
        (color.blended(withFraction: 0.18, of: .black) ?? color).setFill()
        back.fill()
        let front = NSBezierPath(roundedRect: NSRect(x: r.minX, y: top + tabH + h * 0.1, width: w, height: r.maxY - (top + tabH + h * 0.1)),
                                 xRadius: w * 0.06, yRadius: w * 0.06)
        color.setFill()
        front.fill()
        NSColor.white.withAlphaComponent(0.22).setFill()
        NSRect(x: r.minX + w * 0.06, y: top + tabH + h * 0.1 + 1, width: w * 0.88, height: max(1, h * 0.02)).fill()
    }

    /// 文件：带折角的纸张 + 按类型着色的标签（扩展名）。
    static func fileTag(in r: NSRect, ext: String, kind: FileKind) {
        let w = r.width, h = r.height
        let fold = w * 0.26
        let page = NSBezierPath()
        let rad = max(2, w * 0.07)
        page.move(to: NSPoint(x: r.minX + rad, y: r.minY))
        page.line(to: NSPoint(x: r.maxX - fold, y: r.minY))
        page.line(to: NSPoint(x: r.maxX, y: r.minY + fold))
        page.appendArc(from: NSPoint(x: r.maxX, y: r.maxY), to: NSPoint(x: r.minX, y: r.maxY), radius: rad)
        page.appendArc(from: NSPoint(x: r.minX, y: r.maxY), to: NSPoint(x: r.minX, y: r.minY), radius: rad)
        page.appendArc(from: NSPoint(x: r.minX, y: r.minY), to: NSPoint(x: r.maxX, y: r.minY), radius: rad)
        page.close()
        Tok.surface.setFill()
        page.fill()
        Tok.line.setStroke()
        page.lineWidth = max(1, w * 0.025)
        page.stroke()
        let corner = NSBezierPath()
        corner.move(to: NSPoint(x: r.maxX - fold, y: r.minY))
        corner.line(to: NSPoint(x: r.maxX - fold, y: r.minY + fold - rad))
        corner.appendArc(from: NSPoint(x: r.maxX - fold, y: r.minY + fold), to: NSPoint(x: r.maxX, y: r.minY + fold), radius: rad)
        corner.line(to: NSPoint(x: r.maxX, y: r.minY + fold))
        corner.close()
        Tok.surface2.setFill()
        corner.fill()
        Tok.line.setStroke()
        corner.stroke()
        // 类型色的几道「文字线」
        let c = kind.color
        c.withAlphaComponent(0.28).setFill()
        for i in 0..<3 {
            let lw = w * (i == 2 ? 0.36 : 0.56)
            NSBezierPath(roundedRect: NSRect(x: r.minX + w * 0.16, y: r.minY + h * (0.3 + Double(i) * 0.1), width: lw, height: max(1.5, h * 0.035)),
                         xRadius: 1, yRadius: 1).fill()
        }
        // 标签
        let label = ext.isEmpty ? "" : String(ext.uppercased().prefix(4))
        let tagH = max(8, h * 0.22)
        let tag = NSRect(x: r.minX - w * 0.06, y: r.maxY - tagH - h * 0.12, width: w * 0.78, height: tagH)
        c.setFill()
        NSBezierPath(roundedRect: tag, xRadius: tagH * 0.28, yRadius: tagH * 0.28).fill()
        if !label.isEmpty && w >= 14 {
            let fs = max(5, tagH * 0.62)
            let attr: [NSAttributedString.Key: Any] = [.font: NSFont.systemFont(ofSize: fs, weight: .bold), .foregroundColor: NSColor.white]
            let s = NSAttributedString(string: label, attributes: attr)
            let sz = s.size()
            s.draw(at: NSPoint(x: tag.midX - sz.width / 2, y: tag.midY - sz.height / 2))
        }
    }

    /// 小尺寸的文件（列表行）：类型色描边的纸张 + 折角 + 底部色块，不写字。
    static func fileSmall(in r: NSRect, kind: FileKind) {
        let c = kind.color
        let fold = r.width * 0.34
        let rad = max(1.5, r.width * 0.12)
        let page = NSBezierPath()
        page.move(to: NSPoint(x: r.minX + rad, y: r.minY + 0.5))
        page.line(to: NSPoint(x: r.maxX - fold, y: r.minY + 0.5))
        page.line(to: NSPoint(x: r.maxX - 0.5, y: r.minY + fold))
        page.appendArc(from: NSPoint(x: r.maxX - 0.5, y: r.maxY - 0.5), to: NSPoint(x: r.minX, y: r.maxY - 0.5), radius: rad)
        page.appendArc(from: NSPoint(x: r.minX + 0.5, y: r.maxY - 0.5), to: NSPoint(x: r.minX + 0.5, y: r.minY), radius: rad)
        page.appendArc(from: NSPoint(x: r.minX + 0.5, y: r.minY + 0.5), to: NSPoint(x: r.maxX, y: r.minY + 0.5), radius: rad)
        page.close()
        c.withAlphaComponent(0.14).setFill()
        page.fill()
        NSGraphicsContext.saveGraphicsState()
        page.addClip()
        c.setFill()
        NSRect(x: r.minX, y: r.maxY - r.height * 0.36, width: r.width, height: r.height * 0.36).fill()
        NSGraphicsContext.restoreGraphicsState()
        c.setStroke()
        page.lineWidth = 1.1
        page.stroke()
        let f = NSBezierPath()
        f.move(to: NSPoint(x: r.maxX - fold, y: r.minY + 0.5))
        f.line(to: NSPoint(x: r.maxX - fold, y: r.minY + fold))
        f.line(to: NSPoint(x: r.maxX - 0.5, y: r.minY + fold))
        f.lineWidth = 1.1
        f.stroke()
    }

    /// 存储桶：带地域色带的圆角筒。
    static func bucket(in r: NSRect, color: NSColor = Tok.accent) {
        let w = r.width, h = r.height
        let body = NSBezierPath()
        body.move(to: NSPoint(x: r.minX + w * 0.08, y: r.minY + h * 0.18))
        body.line(to: NSPoint(x: r.maxX - w * 0.08, y: r.minY + h * 0.18))
        body.line(to: NSPoint(x: r.maxX - w * 0.18, y: r.maxY - h * 0.04))
        body.line(to: NSPoint(x: r.minX + w * 0.18, y: r.maxY - h * 0.04))
        body.close()
        color.withAlphaComponent(0.85).setFill()
        body.fill()
        let rim = NSBezierPath(ovalIn: NSRect(x: r.minX + w * 0.06, y: r.minY + h * 0.08, width: w * 0.88, height: h * 0.2))
        (color.blended(withFraction: 0.25, of: .black) ?? color).setFill()
        rim.fill()
        NSColor.white.withAlphaComponent(0.35).setFill()
        NSRect(x: r.minX + w * 0.2, y: r.minY + h * 0.5, width: w * 0.6, height: max(1, h * 0.05)).fill()
    }

    /// 存储的品牌色方块 + 两字以内缩写（或驱动图标）。
    static func storageTile(in r: NSRect, driver: String, remote: Bool = false) {
        let b = Brand.of(driver, remote: remote)
        b.color.setFill()
        let rad = r.width * 0.26
        NSBezierPath(roundedRect: r, xRadius: rad, yRadius: rad).fill()
        if let s = b.symbol, let img = sym(s, size: r.width * 0.5, weight: .medium) {
            let tinted = img.tinted(.white)
            let sz = tinted.size
            tinted.draw(in: NSRect(x: r.midX - sz.width / 2, y: r.midY - sz.height / 2, width: sz.width, height: sz.height),
                        from: .zero, operation: .sourceOver, fraction: 1, respectFlipped: true, hints: nil)
            return
        }
        let text = b.abbr
        let fs = r.width * (text.count >= 3 ? 0.3 : text.unicodeScalars.first.map { $0.value > 0x2E80 } == true ? 0.34 : 0.4)
        let attr: [NSAttributedString.Key: Any] = [.font: NSFont.systemFont(ofSize: fs, weight: .bold), .foregroundColor: NSColor.white]
        let s = NSAttributedString(string: text, attributes: attr)
        let sz = s.size()
        s.draw(at: NSPoint(x: r.midX - sz.width / 2, y: r.midY - sz.height / 2))
    }

    /// 条目对应的小图（列表视图的名称列、面包屑）。drawingHandler 在绘制时执行，动态色按当时的外观解析。
    static func image(for e: JSON, size: CGFloat) -> NSImage {
        NSImage(size: NSSize(width: size, height: size), flipped: true) { r in
            draw(e, in: r)
            return true
        }
    }

    /// 在矩形里画条目的图形（等比、居中）。
    static func draw(_ e: JSON, in r: NSRect) {
        let kind = e["kind"].str
        if kind == "storage" || kind == "remote" {
            let s = min(r.width, r.height) * 0.86
            storageTile(in: NSRect(x: r.midX - s / 2, y: r.midY - s / 2, width: s, height: s), driver: e["driver"].str, remote: kind == "remote")
            return
        }
        if isBucket(e) {
            let s = min(r.width, r.height) * 0.86
            bucket(in: NSRect(x: r.midX - s / 2, y: r.midY - s / 2, width: s, height: s))
            return
        }
        let fk = FileKind.of(e)
        if fk == .folder {
            let w = min(r.width, r.height * 1.2) * 0.94, h = w * 0.8
            folder(in: NSRect(x: r.midX - w / 2, y: r.midY - h / 2, width: w, height: h))
        } else {
            let h = min(r.height, r.width * 1.25) * 0.92, w = h * 0.8
            if h < 26 {
                fileSmall(in: NSRect(x: r.midX - w / 2, y: r.midY - h / 2, width: w, height: h), kind: fk)
                return
            }
            fileTag(in: NSRect(x: r.midX - w / 2 + w * 0.03, y: r.midY - h / 2, width: w, height: h),
                    ext: (e["name"].str as NSString).pathExtension, kind: fk)
        }
    }

    /// 账号型存储根下的存储桶条目（Entry.extra 带 region）。
    static func isBucket(_ e: JSON) -> Bool { e["is_dir"].bool && e["bucket"].bool }
}

/// 驱动的品牌色与缩写（侧栏存储卡片、面包屑）。
struct Brand {
    var color: NSColor
    var abbr: String
    var symbol: String?

    static func of(_ driver: String, remote: Bool = false) -> Brand {
        if remote { return Brand(color: Tok.dyn(0x4B5563, 0x5B6573), abbr: "", symbol: "server.rack") }
        let zh = L10n.isZh
        let id = driver.hasSuffix("_account") ? String(driver.dropLast(8)) : driver
        switch id {
        case "baidu": return Brand(color: NSColor(hex: 0x2468F2), abbr: zh ? "百度" : "BD")
        case "aliyundrive": return Brand(color: NSColor(hex: 0xFF6A00), abbr: zh ? "阿里" : "AL")
        case "quark": return Brand(color: NSColor(hex: 0x3C63F0), abbr: zh ? "夸克" : "QK")
        case "uc": return Brand(color: NSColor(hex: 0xF08A1D), abbr: "UC")
        case "tianyi": return Brand(color: NSColor(hex: 0xE5352B), abbr: zh ? "天翼" : "TY")
        case "cloud115": return Brand(color: NSColor(hex: 0x2B7FFF), abbr: "115")
        case "pan123": return Brand(color: NSColor(hex: 0x4B83F7), abbr: "123")
        case "onedrive": return Brand(color: NSColor(hex: 0x0F6CBD), abbr: "OD")
        case "googledrive": return Brand(color: NSColor(hex: 0x1A73E8), abbr: "GD")
        case "dropbox": return Brand(color: NSColor(hex: 0x0061FE), abbr: "DB")
        case "s3": return Brand(color: NSColor(hex: 0xD9622B), abbr: "S3")
        case "oss": return Brand(color: NSColor(hex: 0xFF6A00), abbr: "OSS")
        case "cos": return Brand(color: NSColor(hex: 0x0052D9), abbr: "COS")
        case "azureblob": return Brand(color: NSColor(hex: 0x0078D4), abbr: "AZ")
        case "lemuni": return Brand(color: NSColor(hex: 0x2F9E57), abbr: "", symbol: "server.rack")
        case "local": return Brand(color: Tok.dyn(0x5C685F, 0x56625A), abbr: "", symbol: "internaldrive")
        case "webdav", "sftp", "ftp", "smb": return Brand(color: Tok.dyn(0x55606E, 0x5F6B79), abbr: "", symbol: "network")
        default: return Brand(color: Tok.dyn(0x6B7280, 0x6B7280), abbr: String(id.prefix(2)).uppercased(), symbol: id.isEmpty ? "externaldrive" : nil)
        }
    }
}

extension NSImage {
    /// 把模板符号图染成指定颜色（绘制时解析动态色）。
    func tinted(_ c: NSColor) -> NSImage {
        let img = NSImage(size: size, flipped: false) { r in
            self.draw(in: r)
            c.set()
            r.fill(using: .sourceAtop)
            return true
        }
        return img
    }
}
