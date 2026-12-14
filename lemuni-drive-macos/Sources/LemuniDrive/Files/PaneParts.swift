import AppKit
import LemuniDriveKit

// 浏览窗格顶栏与内容区的小部件：面包屑、胶囊搜索框、骨架、空状态 / 失败。

/// 面包屑的一段（最后一段加粗带底色）。
final class CrumbView: HoverSurface {
    private let label = NSTextField(labelWithString: "")
    private let icon = NSImageView()
    let isLast: Bool

    init(title: String, image: NSImage?, last: Bool) {
        isLast = last
        super.init(fill: nil, stroke: nil, radius: Tok.rSmall)
        label.stringValue = title
        label.font = .systemFont(ofSize: 13, weight: last ? .semibold : .regular)
        label.textColor = last ? Tok.fg : Tok.fg2
        label.lineBreakMode = .byTruncatingMiddle
        label.setContentCompressionResistancePriority(last ? .init(740) : .init(250), for: .horizontal)
        icon.image = image
        icon.isHidden = image == nil
        let row = UI.hstack([icon, label], spacing: 5)
        if image != nil {
            icon.widthAnchor.constraint(equalToConstant: 16).isActive = true
            icon.heightAnchor.constraint(equalToConstant: 16).isActive = true
        }
        UI.pin(row, in: self, insets: NSEdgeInsets(top: 3, left: 8, bottom: 3, right: 8))
        heightAnchor.constraint(equalToConstant: 26).isActive = true
        setAccessibilityLabel(title)
        toolTip = title
    }
    required init?(coder: NSCoder) { fatalError() }

    override func draw(_ dirtyRect: NSRect) {
        fill = isLast ? Tok.surface2 : (hovering ? Tok.surface2 : nil)
        super.draw(dirtyRect)
    }
}

/// 胶囊搜索框（当前目录）。回车搜索，Esc 清空。
final class CapsuleSearch: Surface, NSTextFieldDelegate {
    let field = NSTextField()
    private let clear = NSButton()
    var onSubmit: ((String) -> Void)?

    init() {
        super.init(fill: Tok.surface2, stroke: Tok.line, radius: 999)
        let icon = NSImageView(image: sym("magnifyingglass", size: 12) ?? NSImage())
        icon.contentTintColor = Tok.fg3
        field.isBordered = false
        field.drawsBackground = false
        field.focusRingType = .none
        field.font = .systemFont(ofSize: 12.5)
        field.textColor = Tok.fg
        field.usesSingleLineMode = true
        field.lineBreakMode = .byTruncatingTail
        field.delegate = self
        field.cell?.sendsActionOnEndEditing = false
        field.onAction { [weak self] _ in self?.submit() }
        clear.image = sym("xmark.circle.fill", size: 11)
        clear.isBordered = false
        clear.bezelStyle = .inline
        clear.contentTintColor = Tok.fg3
        clear.isHidden = true
        clear.onAction { [weak self] _ in self?.reset(); self?.submit() }
        let row = UI.hstack([icon, field, clear], spacing: 5)
        field.setContentHuggingPriority(.init(1), for: .horizontal)
        UI.pin(row, in: self, insets: NSEdgeInsets(top: 4, left: 10, bottom: 4, right: 8))
        heightAnchor.constraint(equalToConstant: 28).isActive = true
    }
    required init?(coder: NSCoder) { fatalError() }

    var placeholder: String {
        get { field.placeholderString ?? "" }
        set {
            field.placeholderAttributedString = NSAttributedString(string: newValue, attributes: [.foregroundColor: Tok.fg3, .font: NSFont.systemFont(ofSize: 12.5)])
            field.setAccessibilityLabel(newValue)
        }
    }

    func reset() {
        field.stringValue = ""
        clear.isHidden = true
    }

    private func submit() {
        clear.isHidden = field.stringValue.isEmpty
        onSubmit?(field.stringValue.trimmingCharacters(in: .whitespaces))
    }

    func controlTextDidChange(_ obj: Notification) { clear.isHidden = field.stringValue.isEmpty }

    func control(_ control: NSControl, textView: NSTextView, doCommandBy sel: Selector) -> Bool {
        if sel == #selector(NSResponder.cancelOperation(_:)) {
            reset()
            submit()
            window?.makeFirstResponder(nil)
            return true
        }
        return false
    }
}

/// 读取中的骨架：卡片视图画骨架卡片，列表视图画骨架行；顶部「正在读取 <目录>…」，超过 10 秒提示网盘响应慢并给出取消。
final class SkeletonView: NSView {
    var cards = true { didSet { needsDisplay = true } }
    var cardWidth: CGFloat = 148 { didSet { needsDisplay = true } }
    var rowHeight: CGFloat = 30 { didSet { needsDisplay = true } }
    private let label = UI.label("", size: 12.5, color: Tok.fg2)
    private let spinner = NSProgressIndicator()
    private let cancel = NSButton()
    private var pulse: CGFloat = 0
    private var timer: Timer?
    var onCancel: (() -> Void)?

    override init(frame: NSRect) {
        super.init(frame: frame)
        spinner.style = .spinning
        spinner.controlSize = .small
        cancel.bezelStyle = .rounded
        cancel.controlSize = .small
        cancel.isHidden = true
        cancel.onAction { [weak self] _ in self?.onCancel?() }
        let row = UI.hstack([spinner, label, cancel], spacing: 8)
        row.translatesAutoresizingMaskIntoConstraints = false
        addSubview(row)
        NSLayoutConstraint.activate([
            row.topAnchor.constraint(equalTo: topAnchor, constant: 14),
            row.centerXAnchor.constraint(equalTo: centerXAnchor),
        ])
    }
    required init?(coder: NSCoder) { fatalError() }

    override var isFlipped: Bool { true }

    func show(dir: String) {
        isHidden = false
        label.stringValue = tr("files.reading", ["dir": dir])
        label.textColor = Tok.fg2
        cancel.title = tr("common.cancel")
        cancel.isHidden = true
        spinner.startAnimation(nil)
        if timer == nil && !App.selftest {
            let t = Timer(timeInterval: 1.0 / 12, repeats: true) { [weak self] _ in
                MainActor.assumeIsolated {
                    guard let self else { return }
                    self.pulse += 0.08
                    self.needsDisplay = true
                }
            }
            RunLoop.main.add(t, forMode: .common)
            timer = t
        }
        needsDisplay = true
    }

    /// 超过 10 秒仍在读取。
    func slow() {
        label.stringValue = tr("files.reading_slow")
        label.textColor = Tok.warn
        cancel.isHidden = false
    }

    func hide() {
        isHidden = true
        spinner.stopAnimation(nil)
        timer?.invalidate()
        timer = nil
    }

    override func draw(_ dirtyRect: NSRect) {
        Tok.surface.setFill()
        bounds.fill()
        let a = 0.75 + 0.25 * sin(pulse)
        let block = Tok.surface2.withAlphaComponent(a)
        let line = Tok.line.withAlphaComponent(a)
        let top: CGFloat = 48
        if cards {
            let inset: CGFloat = 16, sp: CGFloat = Theme.compact ? 8 : 12
            let avail = bounds.width - inset * 2
            let cols = max(1, Int((avail + sp) / (cardWidth + sp)))
            let w = floor((avail - sp * CGFloat(cols - 1)) / CGFloat(cols))
            let h = CardView.height(for: w)
            var y = top
            var row = 0
            while y < bounds.height && row < 6 {
                for c in 0..<cols {
                    let r = NSRect(x: inset + CGFloat(c) * (w + sp), y: y, width: w, height: h)
                    let p = NSBezierPath(roundedRect: r.insetBy(dx: 1, dy: 1), xRadius: Tok.rCard, yRadius: Tok.rCard)
                    Tok.surface.setFill(); p.fill()
                    line.setStroke(); p.stroke()
                    let pad = CardView.pad(w)
                    let th = NSRect(x: r.minX + pad + 1, y: r.minY + pad + 1, width: w - 2 * pad - 2, height: (w - 2 * pad - 2) * 0.75)
                    block.setFill()
                    NSBezierPath(roundedRect: th, xRadius: Tok.rSmall, yRadius: Tok.rSmall).fill()
                    NSBezierPath(roundedRect: NSRect(x: th.minX + 2, y: th.maxY + 10, width: th.width * 0.7, height: 9), xRadius: 4, yRadius: 4).fill()
                    if CardView.showsMeta(w) {
                        NSBezierPath(roundedRect: NSRect(x: th.minX + 2, y: th.maxY + 26, width: th.width * 0.45, height: 7), xRadius: 3.5, yRadius: 3.5).fill()
                    }
                }
                y += h + sp
                row += 1
            }
        } else {
            var y = top
            var i = 0
            while y < bounds.height && i < 30 {
                let x: CGFloat = 20
                block.setFill()
                NSBezierPath(roundedRect: NSRect(x: x, y: y + rowHeight / 2 - 8, width: 16, height: 16), xRadius: 4, yRadius: 4).fill()
                let nameW = bounds.width * (0.22 + 0.12 * CGFloat((i * 7) % 5) / 4)
                NSBezierPath(roundedRect: NSRect(x: x + 26, y: y + rowHeight / 2 - 4.5, width: nameW, height: 9), xRadius: 4.5, yRadius: 4.5).fill()
                for (fx, fw) in [(0.56, 0.14), (0.74, 0.08), (0.86, 0.1)] as [(CGFloat, CGFloat)] {
                    NSBezierPath(roundedRect: NSRect(x: bounds.width * fx, y: y + rowHeight / 2 - 4, width: bounds.width * fw, height: 8), xRadius: 4, yRadius: 4).fill()
                }
                y += rowHeight
                i += 1
            }
        }
    }
}

/// 内容区里的空状态与失败（不弹对话框，design.md §6）：插图 + 标题 + 说明 + 按钮。
final class PaneStateView: NSView {
    enum Art { case folder, search, storage, error, cancelled }
    private let art = ArtView()
    private let title = UI.label("", size: 15, weight: .semibold, color: Tok.fg)
    private let detail = UI.label("", size: 12.5, color: Tok.fg2, wrap: true)
    private let stack = UI.vstack([], spacing: 10, align: .centerX)
    private var button: NSButton?

    override init(frame: NSRect) {
        super.init(frame: frame)
        title.alignment = .center
        detail.alignment = .center
        detail.preferredMaxLayoutWidth = 380
        stack.setViews([art, title, detail], in: .center)
        stack.setCustomSpacing(16, after: art)
        stack.translatesAutoresizingMaskIntoConstraints = false
        addSubview(stack)
        NSLayoutConstraint.activate([
            stack.centerXAnchor.constraint(equalTo: centerXAnchor),
            stack.centerYAnchor.constraint(equalTo: centerYAnchor, constant: -24),
            stack.widthAnchor.constraint(lessThanOrEqualToConstant: 440),
            art.widthAnchor.constraint(equalToConstant: 120),
            art.heightAnchor.constraint(equalToConstant: 96),
        ])
    }
    required init?(coder: NSCoder) { fatalError() }

    override func draw(_ dirtyRect: NSRect) { Tok.surface.setFill(); dirtyRect.intersection(bounds).fill() }

    func show(_ a: Art, _ t: String, detail d: String = "", action: (String, () -> Void)? = nil) {
        isHidden = false
        art.art = a
        title.stringValue = t
        detail.stringValue = d
        detail.isHidden = d.isEmpty
        button?.removeFromSuperview()
        button = nil
        if let (bt, fn) = action {
            let b = UI.button(bt, fn)
            stack.addArrangedSubview(b)
            stack.setCustomSpacing(14, after: detail.isHidden ? title : detail)
            button = b
        }
    }

    func hide() { isHidden = true }

    /// 插图：柔和底色的圆 + 线性图形。
    final class ArtView: NSView {
        var art = Art.folder { didSet { needsDisplay = true } }
        override var isFlipped: Bool { true }
        override func draw(_ dirtyRect: NSRect) {
            let c = NSRect(x: bounds.midX - 44, y: bounds.midY - 44, width: 88, height: 88)
            let soft: NSColor = art == .error ? Tok.dangerSoft : (art == .cancelled ? Tok.warnSoft : Tok.accentSoft)
            soft.setFill()
            NSBezierPath(ovalIn: c).fill()
            // 几道装饰线
            (art == .error ? Tok.danger : Tok.accent).withAlphaComponent(0.35).setStroke()
            for (x, y, l) in [(c.minX - 10, c.minY + 14, 10.0), (c.maxX + 2, c.minY + 6, 12.0), (c.maxX + 6, c.maxY - 20, 8.0)] as [(CGFloat, CGFloat, CGFloat)] {
                let p = NSBezierPath()
                p.move(to: NSPoint(x: x, y: y)); p.line(to: NSPoint(x: x + l, y: y))
                p.lineWidth = 2; p.lineCapStyle = .round; p.stroke()
            }
            let g = c.insetBy(dx: 22, dy: 24)
            switch art {
            case .folder:
                Glyph.folder(in: g)
            case .storage:
                Glyph.storageTile(in: c.insetBy(dx: 26, dy: 26), driver: "local")
            case .search, .error, .cancelled:
                let s = art == .search ? "magnifyingglass" : (art == .error ? "exclamationmark.triangle" : "pause.circle")
                let col: NSColor = art == .error ? Tok.danger : (art == .cancelled ? Tok.warn : Tok.accent)
                if let img = sym(s, size: 34, weight: .medium)?.tinted(col) {
                    let sz = img.size
                    img.draw(in: NSRect(x: c.midX - sz.width / 2, y: c.midY - sz.height / 2, width: sz.width, height: sz.height),
                             from: .zero, operation: .sourceOver, fraction: 1, respectFlipped: true, hints: nil)
                }
            }
        }
    }
}

/// 窗格根视图：内容区底色 + 有焦点时顶部一条强调色线（分屏时）。
final class PaneRootView: NSView {
    var focusLine = false { didSet { needsDisplay = true } }
    override var isFlipped: Bool { true }
    override func draw(_ dirtyRect: NSRect) {
        Tok.surface.setFill()
        dirtyRect.intersection(bounds).fill()
    }
}

/// 窗格顶部的强调色线（盖在最上层）。
final class FocusLineView: NSView {
    override func draw(_ dirtyRect: NSRect) { Tok.accent.setFill(); bounds.fill() }
    override func hitTest(_ point: NSPoint) -> NSView? { nil }
}
