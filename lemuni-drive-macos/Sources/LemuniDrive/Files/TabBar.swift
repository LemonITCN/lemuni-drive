import AppKit
import LemuniDriveKit

/// 标签栏（design.md §4）：标签标题「存储名 · 当前目录名」，当前标签为内容区底色；悬停或当前标签显示关闭；可拖动排序；末尾「+」新标签。
final class TabBarView: NSView {
    var titles: [String] = [] { didSet { rebuild() } }
    var active = 0 { didSet { for (i, t) in items.enumerated() { t.active = i == active } } }
    var onSelect: ((Int) -> Void)?
    var onClose: ((Int) -> Void)?
    var onMove: ((Int, Int) -> Void)?
    var onNew: (() -> Void)?
    private var items: [TabItemView] = []
    private let plus = TabPlusButton()

    override init(frame: NSRect) {
        super.init(frame: frame)
        plus.onClick = { [weak self] _ in self?.onNew?() }
        addSubview(plus)
    }
    required init?(coder: NSCoder) { fatalError() }

    override var isFlipped: Bool { true }

    override func draw(_ dirtyRect: NSRect) {
        Tok.win.setFill()
        bounds.fill()
        Tok.line.setFill()
        NSRect(x: 0, y: bounds.maxY - 1, width: bounds.width, height: 1).fill()
    }

    func localize() { plus.toolTip = tr("files.new_tab") + "  ⌘T"; plus.setAccessibilityLabel(tr("files.new_tab")) }

    private func rebuild() {
        while items.count > titles.count { items.removeLast().removeFromSuperview() }
        while items.count < titles.count {
            let t = TabItemView()
            t.bar = self
            addSubview(t)
            items.append(t)
        }
        for (i, t) in items.enumerated() {
            t.index = i
            t.title = titles[i]
            t.active = i == active
            t.closable = titles.count > 1
        }
        needsLayout = true
    }

    var tabWidth: CGFloat {
        let avail = bounds.width - 16 - 36
        return max(96, min(230, avail / CGFloat(max(1, items.count))))
    }

    override func layout() {
        super.layout()
        let w = tabWidth
        for (i, t) in items.enumerated() where !t.dragging {
            t.frame = NSRect(x: 8 + CGFloat(i) * w, y: 5, width: w - 2, height: bounds.height - 5)
        }
        let px = min(8 + CGFloat(items.count) * w + 4, bounds.width - 32)
        plus.frame = NSRect(x: px, y: 8, width: 26, height: 24)
    }

    /// 拖动中的标签换位。
    func dragged(_ item: TabItemView, to x: CGFloat) {
        let w = tabWidth
        let target = max(0, min(items.count - 1, Int((x - 8 + w / 2) / w)))
        if target != item.index {
            let from = item.index
            items.remove(at: from)
            items.insert(item, at: target)
            for (i, t) in items.enumerated() { t.index = i }
            onMove?(from, target)
            NSAnimationContext.runAnimationGroup { ctx in
                ctx.duration = 0.12
                for (i, t) in items.enumerated() where !t.dragging {
                    t.animator().frame = NSRect(x: 8 + CGFloat(i) * w, y: 5, width: w - 2, height: bounds.height - 5)
                }
            }
        }
    }

    func endDrag() { needsLayout = true }
}

/// 一个标签。
final class TabItemView: HoverSurface {
    weak var bar: TabBarView?
    var index = 0
    var title = "" { didSet { label.stringValue = title; toolTip = title; setAccessibilityLabel(title) } }
    var active = false { didSet { needsDisplay = true; refresh() } }
    var closable = true { didSet { refresh() } }
    private(set) var dragging = false
    private var downX: CGFloat = 0
    private var startX: CGFloat = 0
    private let label = NSTextField(labelWithString: "")
    private let close = TabCloseButton()

    init() {
        super.init(fill: nil, stroke: nil, radius: Tok.rSmall)
        topOnly = true
        label.font = .systemFont(ofSize: 12.5)
        label.lineBreakMode = .byTruncatingMiddle
        label.translatesAutoresizingMaskIntoConstraints = false
        close.translatesAutoresizingMaskIntoConstraints = false
        addSubview(label)
        addSubview(close)
        NSLayoutConstraint.activate([
            close.leadingAnchor.constraint(equalTo: leadingAnchor, constant: 6),
            close.centerYAnchor.constraint(equalTo: centerYAnchor),
            close.widthAnchor.constraint(equalToConstant: 18),
            close.heightAnchor.constraint(equalToConstant: 18),
            label.leadingAnchor.constraint(equalTo: close.trailingAnchor, constant: 4),
            label.trailingAnchor.constraint(equalTo: trailingAnchor, constant: -24),
            label.centerYAnchor.constraint(equalTo: centerYAnchor),
        ])
        close.onClick = { [weak self] _ in guard let self else { return }; self.bar?.onClose?(self.index) }
        onHover = { [weak self] _ in self?.refresh() }
        setAccessibilityRole(.radioButton)
    }
    required init?(coder: NSCoder) { fatalError() }

    private func refresh() {
        close.isHidden = !closable || !(active || hovering)
        label.textColor = active ? Tok.fg : Tok.fg2
        label.font = .systemFont(ofSize: 12.5, weight: active ? .medium : .regular)
        label.alignment = .center
        close.toolTip = tr("files.close_tab") + "  ⌘W"
    }

    override func draw(_ dirtyRect: NSRect) {
        fill = active ? Tok.surface : (hovering ? Tok.surface2 : nil)
        stroke = active ? Tok.line : nil
        super.draw(dirtyRect)
        if active {
            // 盖住底部分隔线，与内容区连成一片
            Tok.surface.setFill()
            NSRect(x: 1, y: bounds.maxY - 1, width: bounds.width - 2, height: 1).fill()
        } else if !hovering, index > 0, let b = bar, b.active != index - 1 {
            Tok.line.setFill()
            NSRect(x: 0, y: 9, width: 1, height: bounds.height - 18).fill()
        }
    }

    override func mouseDown(with event: NSEvent) {
        downX = event.locationInWindow.x
        startX = frame.minX
        bar?.onSelect?(index)
    }

    override func mouseDragged(with event: NSEvent) {
        let dx = event.locationInWindow.x - downX
        guard dragging || abs(dx) > 4, let b = bar else { return }
        dragging = true
        superview?.addSubview(self, positioned: .above, relativeTo: nil)
        var f = frame
        f.origin.x = max(0, min(b.bounds.width - f.width, startX + dx))
        frame = f
        b.dragged(self, to: f.minX)
    }

    override func mouseUp(with event: NSEvent) {
        if dragging {
            dragging = false
            bar?.endDrag()
            return
        }
        if event.clickCount == 1, event.buttonNumber == 2 { bar?.onClose?(index) }
    }

    override func otherMouseUp(with event: NSEvent) {
        if closable { bar?.onClose?(index) }
    }
}

/// 标签上的关闭按钮。
final class TabCloseButton: HoverSurface {
    init() { super.init(fill: nil, stroke: nil, radius: 5) }
    required init?(coder: NSCoder) { fatalError() }
    override func draw(_ dirtyRect: NSRect) {
        fill = hovering ? Tok.line : nil
        super.draw(dirtyRect)
        Tok.fg2.setStroke()
        let p = NSBezierPath()
        let r = bounds.insetBy(dx: 5.5, dy: 5.5)
        p.move(to: NSPoint(x: r.minX, y: r.minY)); p.line(to: NSPoint(x: r.maxX, y: r.maxY))
        p.move(to: NSPoint(x: r.maxX, y: r.minY)); p.line(to: NSPoint(x: r.minX, y: r.maxY))
        p.lineWidth = 1.4
        p.lineCapStyle = .round
        p.stroke()
    }
}

/// 「+」新标签。
final class TabPlusButton: HoverSurface {
    init() { super.init(fill: nil, stroke: nil, radius: Tok.rSmall) }
    required init?(coder: NSCoder) { fatalError() }
    override func draw(_ dirtyRect: NSRect) {
        fill = hovering ? Tok.surface2 : nil
        super.draw(dirtyRect)
        Tok.fg2.setStroke()
        let p = NSBezierPath()
        let c = NSPoint(x: bounds.midX, y: bounds.midY)
        p.move(to: NSPoint(x: c.x - 5, y: c.y)); p.line(to: NSPoint(x: c.x + 5, y: c.y))
        p.move(to: NSPoint(x: c.x, y: c.y - 5)); p.line(to: NSPoint(x: c.x, y: c.y + 5))
        p.lineWidth = 1.5
        p.lineCapStyle = .round
        p.stroke()
    }
}
