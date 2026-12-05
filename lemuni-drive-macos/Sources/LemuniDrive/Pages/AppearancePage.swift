import AppKit
import LemuniDriveKit

/// 设置 → 外观（design.md §5）：强调色（五种 + 跟随系统）、外观、密度、默认视图与卡片大小、隐藏文件与扩展名。
/// 改了立刻生效（所有用到强调色的地方随之改变），下方有预览。
final class AppearancePage: Page {
    private let host = NSView()
    private let preview = AppearancePreview()

    init() { super.init("appearance") }
    required init?(coder: NSCoder) { fatalError() }

    override func build() { UI.pin(host, in: view) }

    override func reload() {
        render()
        ready = true
    }

    private func render() {
        host.subviews.forEach { $0.removeFromSuperview() }
        UI.pin(UI.scroll(content(), inset: 28), in: host)
    }

    private func changed() {
        Theme.apply()
        preview.needsDisplay = true
        Theme.redraw(view)
    }

    private func segmented(_ items: [(String, String)], selected: String, _ fn: @escaping (String) -> Void) -> NSSegmentedControl {
        let s = NSSegmentedControl(labels: items.map(\.1), trackingMode: .selectOne, target: nil, action: nil)
        s.selectedSegment = items.firstIndex { $0.0 == selected } ?? 0
        s.onAction { _ in fn(items[s.selectedSegment].0) }
        return s
    }

    private func content() -> NSView {
        // 强调色
        var swatches: [NSView] = []
        let name = UI.label(tr("appearance.accent." + Prefs.accent.rawValue), size: 12, color: Tok.fg2)
        for a in Accent.allCases {
            let b = Swatch(accent: a)
            b.selected = Prefs.accent == a
            b.toolTip = tr("appearance.accent." + a.rawValue)
            b.setAccessibilityLabel(b.toolTip)
            b.onClick = { [weak self] _ in
                Prefs.accent = a
                name.stringValue = tr("appearance.accent." + a.rawValue)
                for case let s as Swatch in swatches { s.selected = s.accent == a }
                self?.changed()
            }
            swatches.append(b)
        }
        let accentRow = UI.hstack(swatches + [name], spacing: 10)
        accentRow.setCustomSpacing(14, after: swatches.last!)

        let mode = segmented([("system", tr("appearance.mode_system")), ("light", tr("appearance.mode_light")), ("dark", tr("appearance.mode_dark"))],
                             selected: Prefs.appearance) { [weak self] v in Prefs.appearance = v; self?.changed() }
        let density = segmented([("comfortable", tr("appearance.density_comfortable")), ("compact", tr("appearance.density_compact"))],
                                selected: Prefs.density) { [weak self] v in Prefs.density = v; self?.changed() }
        let view = segmented([("cards", tr("files.view_cards")), ("list", tr("files.view_list"))],
                             selected: Prefs.defaultView) { v in Prefs.defaultView = v; Theme.changed.emit(()) }
        let sizeLabel = UI.label("\(Prefs.defaultCardSize) px", size: 12, color: Tok.fg2)
        sizeLabel.font = .monospacedDigitSystemFont(ofSize: 12, weight: .regular)
        let slider = NSSlider(value: Double(Prefs.defaultCardSize), minValue: Double(Theme.cardMin), maxValue: Double(Theme.cardMax), target: nil, action: nil)
        slider.isContinuous = true
        slider.widthAnchor.constraint(equalToConstant: 220).isActive = true
        slider.onAction { [weak self] _ in
            Prefs.defaultCardSize = Int(slider.doubleValue)
            sizeLabel.stringValue = "\(Prefs.defaultCardSize) px"
            self?.preview.needsDisplay = true
        }
        let hidden = UI.checkbox(tr("appearance.show_hidden"), on: Prefs.showHidden) { [weak self] on in Prefs.showHidden = on; self?.changed() }
        let ext = UI.checkbox(tr("appearance.show_ext"), on: Prefs.showExtensions) { [weak self] on in Prefs.showExtensions = on; self?.changed() }

        preview.translatesAutoresizingMaskIntoConstraints = false
        preview.widthAnchor.constraint(equalToConstant: 560).isActive = true
        preview.heightAnchor.constraint(equalToConstant: 196).isActive = true

        let g = UI.form([
            (tr("appearance.accent"), accentRow),
            (tr("appearance.mode"), mode),
            (tr("appearance.density"), labeled(density, info: tr("appearance.density_info"))),
            (tr("appearance.default_view"), labeled(view, info: tr("appearance.default_view_info"))),
            (tr("appearance.card_size"), UI.hstack([slider, sizeLabel], spacing: 10)),
            ("", hidden),
            ("", ext),
        ], labelWidth: 150)
        let t = UI.label(tr("appearance.preview"), size: 13, weight: .semibold, color: Tok.fg)
        return UI.vstack([UI.label(tr("nav.appearance"), size: 13, weight: .semibold, color: Tok.fg), g, UI.separator(), t, preview], spacing: 14)
    }
}

/// 强调色色块（圆形；选中时外圈）。「跟随系统」画成多色。
final class Swatch: HoverSurface {
    let accent: Accent
    var selected = false { didSet { needsDisplay = true } }
    init(accent: Accent) {
        self.accent = accent
        super.init(fill: nil, stroke: nil, radius: 999)
        translatesAutoresizingMaskIntoConstraints = false
        widthAnchor.constraint(equalToConstant: 26).isActive = true
        heightAnchor.constraint(equalToConstant: 26).isActive = true
    }
    required init?(coder: NSCoder) { fatalError() }

    override func draw(_ dirtyRect: NSRect) {
        let outer = bounds.insetBy(dx: 1, dy: 1)
        if selected || hovering {
            (selected ? Tok.swatch(accent) : Tok.line).setStroke()
            let p = NSBezierPath(ovalIn: outer)
            p.lineWidth = 2
            p.stroke()
        }
        let inner = bounds.insetBy(dx: 5, dy: 5)
        if accent == .system {
            let colors: [NSColor] = [.systemBlue, .systemPurple, .systemPink, .systemRed, .systemOrange, .systemYellow, .systemGreen]
            let c = NSPoint(x: inner.midX, y: inner.midY)
            let step = 360.0 / CGFloat(colors.count)
            for (i, col) in colors.enumerated() {
                let p = NSBezierPath()
                p.move(to: c)
                p.appendArc(withCenter: c, radius: inner.width / 2, startAngle: CGFloat(i) * step, endAngle: CGFloat(i + 1) * step)
                p.close()
                col.setFill()
                p.fill()
            }
        } else {
            Tok.swatch(accent).setFill()
            NSBezierPath(ovalIn: inner).fill()
        }
    }
}

/// 外观预览：侧栏卡片、三张卡片与两行列表，按当前偏好绘制。
final class AppearancePreview: NSView {
    override var isFlipped: Bool { true }

    override func draw(_ dirtyRect: NSRect) {
        let frame = bounds.insetBy(dx: 1, dy: 1)
        let fp = NSBezierPath(roundedRect: frame, xRadius: Tok.rCard, yRadius: Tok.rCard)
        Tok.win.setFill(); fp.fill()
        // 侧栏
        NSGraphicsContext.saveGraphicsState()
        fp.addClip()
        Tok.side.setFill()
        NSRect(x: frame.minX, y: frame.minY, width: 150, height: frame.height).fill()
        Tok.surface.setFill()
        NSRect(x: frame.minX + 150, y: frame.minY, width: frame.width - 150, height: frame.height).fill()
        NSGraphicsContext.restoreGraphicsState()
        Tok.line.setStroke(); fp.lineWidth = 1; fp.stroke()
        let rowH: CGFloat = Theme.compact ? 34 : 42
        for (i, (name, driver)) in [("Workspace", "local"), ("Archive", "s3")].enumerated() {
            let r = NSRect(x: frame.minX + 10, y: frame.minY + 12 + CGFloat(i) * (rowH + 4), width: 130, height: rowH)
            if i == 0 { Tok.accentSoft.setFill(); NSBezierPath(roundedRect: r, xRadius: 10, yRadius: 10).fill() }
            let t = rowH - 14
            Glyph.storageTile(in: NSRect(x: r.minX + 7, y: r.midY - t / 2, width: t, height: t), driver: driver)
            NSAttributedString(string: name, attributes: [.font: NSFont.systemFont(ofSize: 12, weight: .medium), .foregroundColor: i == 0 ? Tok.accentInk : Tok.fg])
                .draw(at: NSPoint(x: r.minX + t + 14, y: r.midY - 8))
        }
        // 卡片
        let w = min(120, CGFloat(Prefs.defaultCardSize))
        let samples: [JSON] = [["name": "Documents", "is_dir": true], ["name": "Q4 Report.pdf", "size": 182_000], ["name": "Budget.xlsx", "size": 64_000]]
        for (i, e) in samples.enumerated() {
            let x = frame.minX + 166 + CGFloat(i) * (w + 10)
            guard x + w < frame.maxX - 8 else { break }
            let h = CardView.height(for: w)
            let r = NSRect(x: x, y: frame.minY + 12, width: w, height: min(h, frame.height - 24))
            let p = NSBezierPath(roundedRect: r, xRadius: Tok.rCard, yRadius: Tok.rCard)
            (i == 0 ? Tok.accentSoft : Tok.surface).setFill(); p.fill()
            (i == 0 ? Tok.accent : Tok.line).setStroke(); p.lineWidth = i == 0 ? 1.5 : 1; p.stroke()
            let pad = CardView.pad(w)
            let th = NSRect(x: r.minX + pad, y: r.minY + pad, width: w - 2 * pad, height: (w - 2 * pad) * 0.75)
            Tok.surface2.setFill()
            NSBezierPath(roundedRect: th, xRadius: Tok.rSmall, yRadius: Tok.rSmall).fill()
            let g = th.height * 0.56
            Glyph.draw(e, in: NSRect(x: th.midX - g / 2, y: th.midY - g / 2, width: g, height: g))
            NSAttributedString(string: Theme.displayName(e), attributes: [.font: NSFont.systemFont(ofSize: 12, weight: .medium), .foregroundColor: i == 0 ? Tok.accentInk : Tok.fg])
                .draw(with: NSRect(x: th.minX + 2, y: th.maxY + 6, width: th.width - 4, height: 16), options: [.usesLineFragmentOrigin, .truncatesLastVisibleLine])
        }
    }
}
