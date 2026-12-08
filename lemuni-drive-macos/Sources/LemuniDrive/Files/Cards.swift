import AppKit
import LemuniDriveKit

/// 卡片视图里的一张卡片（design.md §3）：缩略图区（4:3）+ 名称（单行省略）+ 次要信息（大小 · 修改时间）。
/// 悬停在右上角出现快捷操作（下载 / 更多）。整张卡片用 draw(_:) 画，离屏取图与屏幕一致。
final class CardView: NSView {
    var entry: JSON = .null { didSet { needsDisplay = true; setAccessibilityLabel(Theme.displayName(entry)) } }
    var thumb: NSImage? { didSet { needsDisplay = true } }
    var selected = false { didSet { needsDisplay = true } }
    var dropTarget = false { didSet { needsDisplay = true } }
    /// 剪切后待移动（半透明）。
    var dimmed = false { didSet { needsDisplay = true } }
    var onDownload: (() -> Void)?
    var onMore: ((NSView) -> Void)?
    private var hovering = false { didSet { needsDisplay = true; actions.isHidden = !hovering || !showActions } }
    private var area: NSTrackingArea?
    private let actions = NSStackView()
    private let dl = RoundIconButton(symbol: "arrow.down", tip: "")
    private let more = RoundIconButton(symbol: "ellipsis", tip: "")
    var showActions = true

    override init(frame: NSRect) {
        super.init(frame: frame)
        actions.orientation = .horizontal
        actions.spacing = 4
        actions.setViews([dl, more], in: .leading)
        actions.isHidden = true
        actions.translatesAutoresizingMaskIntoConstraints = false
        addSubview(actions)
        NSLayoutConstraint.activate([
            actions.topAnchor.constraint(equalTo: topAnchor, constant: 12),
            actions.trailingAnchor.constraint(equalTo: trailingAnchor, constant: -12),
        ])
        dl.onClick = { [weak self] _ in self?.onDownload?() }
        more.onClick = { [weak self] _ in guard let self else { return }; self.onMore?(self.more) }
        setAccessibilityRole(.cell)
    }
    required init?(coder: NSCoder) { fatalError() }

    override var isFlipped: Bool { true }

    func localize() {
        dl.toolTip = tr("files.download")
        more.toolTip = tr("files.more")
    }

    override func updateTrackingAreas() {
        super.updateTrackingAreas()
        if let a = area { removeTrackingArea(a) }
        let a = NSTrackingArea(rect: bounds, options: [.mouseEnteredAndExited, .activeInKeyWindow, .inVisibleRect], owner: self)
        addTrackingArea(a)
        area = a
    }
    override func mouseEntered(with event: NSEvent) { hovering = true }
    override func mouseExited(with event: NSEvent) { hovering = false }

    static func pad(_ w: CGFloat) -> CGFloat { Theme.compact || w < 120 ? 6 : 8 }
    static func showsMeta(_ w: CGFloat) -> Bool { w >= 112 }

    /// 宽为 w 的卡片的高度。
    static func height(for w: CGFloat) -> CGFloat {
        let p = pad(w)
        let thumb = (w - 2 * p) * 0.75
        return ceil(p + thumb + 7 + 17 + (showsMeta(w) ? 16 : 0) + p + 2)
    }

    override func draw(_ dirtyRect: NSRect) {
        let w = bounds.width
        let p = Self.pad(w)
        let card = bounds.insetBy(dx: 1, dy: 1)
        let path = NSBezierPath(roundedRect: card, xRadius: Tok.rCard, yRadius: Tok.rCard)
        let fill: NSColor = selected || dropTarget ? Tok.accentSoft : Tok.surface
        if hovering && !selected {
            NSGraphicsContext.saveGraphicsState()
            let s = NSShadow()
            s.shadowColor = Tok.shadow
            s.shadowBlurRadius = 10
            s.shadowOffset = NSSize(width: 0, height: -3)
            s.set()
            fill.setFill()
            path.fill()
            NSGraphicsContext.restoreGraphicsState()
        }
        fill.setFill()
        path.fill()
        (selected || dropTarget ? Tok.accent : Tok.line).setStroke()
        path.lineWidth = selected || dropTarget ? 1.5 : 1
        path.stroke()

        // 缩略图区
        let tr = NSRect(x: p + 1, y: p + 1, width: w - 2 * p - 2, height: (w - 2 * p - 2) * 0.75)
        let tp = NSBezierPath(roundedRect: tr, xRadius: Tok.rSmall, yRadius: Tok.rSmall)
        Tok.surface2.setFill()
        tp.fill()
        let alpha: CGFloat = dimmed ? 0.45 : 1
        if let img = thumb {
            NSGraphicsContext.saveGraphicsState()
            tp.addClip()
            let s = img.size
            let scale = max(tr.width / max(s.width, 1), tr.height / max(s.height, 1))
            let dw = s.width * scale, dh = s.height * scale
            img.draw(in: NSRect(x: tr.midX - dw / 2, y: tr.midY - dh / 2, width: dw, height: dh), from: .zero, operation: .sourceOver,
                     fraction: alpha, respectFlipped: true, hints: [.interpolation: NSImageInterpolation.high.rawValue])
            NSGraphicsContext.restoreGraphicsState()
        } else {
            let g = min(tr.height * 0.56, tr.width * 0.5)
            let gr = NSRect(x: tr.midX - g / 2, y: tr.midY - g / 2, width: g, height: g)
            NSGraphicsContext.saveGraphicsState()
            if dimmed { NSGraphicsContext.current?.cgContext.setAlpha(alpha) }
            Glyph.draw(entry, in: gr)
            NSGraphicsContext.restoreGraphicsState()
        }
        if let badge = statusBadge() {
            chip(badge.0, at: NSPoint(x: tr.minX + 6, y: tr.maxY - 6), color: badge.1, soft: badge.2)
        }

        // 名称与次要信息
        let nameY = tr.maxY + 7
        let nameColor: NSColor = selected ? Tok.accentInk : Tok.fg
        text(Theme.displayName(entry), in: NSRect(x: p + 3, y: nameY, width: w - 2 * p - 6, height: 17),
             font: .systemFont(ofSize: w < 120 ? 12 : 13, weight: .medium), color: nameColor.withAlphaComponent(alpha))
        if Self.showsMeta(w) {
            text(Self.meta(entry), in: NSRect(x: p + 3, y: nameY + 17, width: w - 2 * p - 6, height: 15),
                 font: .monospacedDigitSystemFont(ofSize: 11, weight: .regular), color: entry["status"].str == "auth_expired" ? Tok.warn : Tok.fg2)
        }
    }

    private func statusBadge() -> (String, NSColor, NSColor)? {
        switch entry["status"].str {
        case "auth_expired", "needs_login": return (tr("files.needs_login"), Tok.warn, Tok.warnSoft)
        case "error": return (tr("files.status_error"), Tok.danger, Tok.dangerSoft)
        default: return nil
        }
    }

    private func chip(_ s: String, at bottomLeft: NSPoint, color: NSColor = Tok.fg2, soft: NSColor = Tok.surface) {
        let attr: [NSAttributedString.Key: Any] = [.font: NSFont.systemFont(ofSize: 10.5, weight: .medium), .foregroundColor: color]
        let a = NSAttributedString(string: s, attributes: attr)
        let sz = a.size()
        let r = NSRect(x: bottomLeft.x, y: bottomLeft.y - sz.height - 4, width: min(sz.width + 12, bounds.width - 24), height: sz.height + 4)
        soft.setFill()
        NSBezierPath(roundedRect: r, xRadius: r.height / 2, yRadius: r.height / 2).fill()
        a.draw(with: r.insetBy(dx: 6, dy: 2), options: [.truncatesLastVisibleLine, .usesLineFragmentOrigin])
    }

    private func text(_ s: String, in r: NSRect, font: NSFont, color: NSColor) {
        let para = NSMutableParagraphStyle()
        para.lineBreakMode = .byTruncatingMiddle
        let a = NSAttributedString(string: s, attributes: [.font: font, .foregroundColor: color, .paragraphStyle: para])
        a.draw(with: r, options: [.usesLineFragmentOrigin, .truncatesLastVisibleLine])
    }

    /// 次要信息：文件为「大小 · 修改时间」，目录为修改时间，存储桶为「地域 · 存储类别」，存储为类型或状态。
    static func meta(_ e: JSON) -> String {
        if Glyph.isBucket(e) {
            return [e["region"].str, e["storage_class"].str].filter { !$0.isEmpty }.joined(separator: " · ")
        }
        if !e["kind"].isNull {
            switch e["status"].str {
            case "auth_expired", "needs_login": return tr("files.needs_login")
            case "error": return tr("files.status_error")
            case "disabled": return tr("files.status_disabled")
            default:
                if e["kind"].str == "remote" { return tr("files.kind_remote") }
                return AppState.shared.drivers.first { $0["id"].str == e["driver"].str }.map { bi($0, "name", "name_en") } ?? e["driver"].str
            }
        }
        let d = ShortDate.string(e["mod_time"].date)
        if e["is_dir"].bool { return d }
        let s = e["size"].int64 >= 0 ? Fmt.bytes(e["size"].int64) : ""
        return [s, d].filter { !$0.isEmpty }.joined(separator: " · ")
    }
}

/// 卡片上的短日期：今年只写月日，否则写年月日。
enum ShortDate {
    private static var cache: [String: DateFormatter] = [:]
    static func string(_ d: Date?) -> String {
        guard let d, d.timeIntervalSince1970 > 86400 else { return "" }
        let sameYear = Calendar.current.component(.year, from: d) == Calendar.current.component(.year, from: Date())
        let tmpl = sameYear ? "MMMd" : "yMMMd"
        let key = tmpl + Fmt.locale.identifier
        let f = cache[key] ?? {
            let f = DateFormatter()
            f.locale = Fmt.locale
            f.setLocalizedDateFormatFromTemplate(tmpl)
            cache[key] = f
            return f
        }()
        return f.string(from: d)
    }
}

/// 圆形小图标按钮（卡片悬停操作）。
final class RoundIconButton: HoverSurface {
    private let symbol: String
    init(symbol: String, tip: String) {
        self.symbol = symbol
        super.init(fill: Tok.surface, stroke: Tok.line, radius: 999)
        toolTip = tip
        translatesAutoresizingMaskIntoConstraints = false
        widthAnchor.constraint(equalToConstant: 24).isActive = true
        heightAnchor.constraint(equalToConstant: 24).isActive = true
    }
    required init?(coder: NSCoder) { fatalError() }

    override func draw(_ dirtyRect: NSRect) {
        fill = hovering ? Tok.surface2 : Tok.surface
        super.draw(dirtyRect)
        if let img = sym(symbol, size: 11, weight: .semibold)?.tinted(Tok.fg) {
            let s = img.size
            img.draw(in: NSRect(x: bounds.midX - s.width / 2, y: bounds.midY - s.height / 2, width: s.width, height: s.height),
                     from: .zero, operation: .sourceOver, fraction: 1, respectFlipped: true, hints: nil)
        }
    }
    override func accessibilityLabel() -> String? { toolTip }
}

/// 卡片网格的一项。
final class CardItem: NSCollectionViewItem {
    static let id = NSUserInterfaceItemIdentifier("CardItem")
    let card = CardView()

    override func loadView() { view = card }

    override var isSelected: Bool { didSet { card.selected = isSelected } }
    override var highlightState: NSCollectionViewItem.HighlightState {
        didSet { card.dropTarget = highlightState == .asDropTarget }
    }
}

/// 卡片网格：键盘（空格预览、回车打开、⌘⌫ 删除）、触控板捏合与 ⌃ / ⌘ + 滚轮调卡片大小。
final class GridView: NSCollectionView {
    var onKey: ((NSEvent) -> Bool)?
    var onZoom: ((CGFloat) -> Void)?
    private var magnifyAcc: CGFloat = 0

    /// 内容少时也铺满可见区域：空白处也能放下拖入的文件、点空白处取消选择。
    override func setFrameSize(_ newSize: NSSize) {
        var s = newSize
        if let clip = enclosingScrollView?.contentView { s.height = max(s.height, clip.bounds.height) }
        super.setFrameSize(s)
    }

    var externalDrop: ExternalDrop?

    override func draggingEntered(_ sender: NSDraggingInfo) -> NSDragOperation {
        if let d = externalDrop, ExternalDrop.isExternal(sender) { return d.operation(sender, in: self, stage: "entered") }
        return super.draggingEntered(sender)
    }

    override func draggingUpdated(_ sender: NSDraggingInfo) -> NSDragOperation {
        if let d = externalDrop, ExternalDrop.isExternal(sender) { return d.operation(sender, in: self, stage: "updated") }
        return super.draggingUpdated(sender)
    }

    override func draggingExited(_ sender: NSDraggingInfo?) {
        if externalDrop != nil, let s = sender, ExternalDrop.isExternal(s) { ExternalDrop.log.notice("external drag exited"); return }
        super.draggingExited(sender)
    }

    override func prepareForDragOperation(_ sender: NSDraggingInfo) -> Bool {
        if externalDrop != nil, ExternalDrop.isExternal(sender) { return true }
        return super.prepareForDragOperation(sender)
    }

    override func performDragOperation(_ sender: NSDraggingInfo) -> Bool {
        if let d = externalDrop, ExternalDrop.isExternal(sender) { return d.perform(sender, in: self) }
        return super.performDragOperation(sender)
    }

    override func concludeDragOperation(_ sender: NSDraggingInfo?) {
        if externalDrop != nil, let s = sender, ExternalDrop.isExternal(s) { return }
        super.concludeDragOperation(sender)
    }

    override func keyDown(with event: NSEvent) {
        if onKey?(event) == true { return }
        super.keyDown(with: event)
    }

    override func magnify(with event: NSEvent) {
        magnifyAcc += event.magnification
        if abs(magnifyAcc) > 0.06 {
            onZoom?(magnifyAcc > 0 ? 12 : -12)
            magnifyAcc = 0
        }
    }

    override func scrollWheel(with event: NSEvent) {
        if event.modifierFlags.contains(.control) || event.modifierFlags.contains(.command) {
            let d = event.scrollingDeltaY
            if abs(d) > 0.5 { onZoom?(d > 0 ? 8 : -8) }
            return
        }
        super.scrollWheel(with: event)
    }
}
