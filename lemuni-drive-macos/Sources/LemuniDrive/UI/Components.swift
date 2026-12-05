import AppKit
import LemuniDriveKit

// 纯代码界面的小工具：闭包按钮、标签、表单网格、「i」气泡、空状态、对话框。
// 全部用系统控件与系统语义色，浅色 / 深色自动跟随。

/// 让 NSControl / NSMenuItem 用闭包当动作。
final class ActionTarget: NSObject {
    let fn: (Any?) -> Void
    init(_ fn: @escaping (Any?) -> Void) { self.fn = fn }
    @objc func fire(_ sender: Any?) { fn(sender) }
}

private nonisolated(unsafe) var actionKey: UInt8 = 0

extension NSControl {
    func onAction(_ fn: @escaping (Any?) -> Void) {
        let t = ActionTarget(fn)
        objc_setAssociatedObject(self, &actionKey, t, .OBJC_ASSOCIATION_RETAIN)
        target = t
        action = #selector(ActionTarget.fire(_:))
    }
}

extension NSMenuItem {
    convenience init(_ title: String, symbol: String? = nil, key: String = "", mods: NSEvent.ModifierFlags = .command, enabled: Bool = true, _ fn: @escaping () -> Void) {
        self.init(title: title, action: nil, keyEquivalent: key)
        keyEquivalentModifierMask = mods
        let t = ActionTarget { _ in fn() }
        objc_setAssociatedObject(self, &actionKey, t, .OBJC_ASSOCIATION_RETAIN)
        target = t
        action = enabled ? #selector(ActionTarget.fire(_:)) : nil
        isEnabled = enabled
        if let s = symbol { image = sym(s, size: 14) }
    }
}

func sym(_ name: String, size: CGFloat = 15, weight: NSFont.Weight = .regular, label: String? = nil) -> NSImage? {
    let img = NSImage(systemSymbolName: name, accessibilityDescription: label) ?? NSImage(systemSymbolName: "questionmark.square.dashed", accessibilityDescription: label)
    return img?.withSymbolConfiguration(.init(pointSize: size, weight: weight))
}

enum UI {
    static func label(_ text: String, size: CGFloat = NSFont.systemFontSize, weight: NSFont.Weight = .regular,
                      color: NSColor = .labelColor, wrap: Bool = false, select: Bool = false) -> NSTextField {
        let l = wrap ? NSTextField(wrappingLabelWithString: text) : NSTextField(labelWithString: text)
        l.font = .systemFont(ofSize: size, weight: weight)
        l.textColor = color
        l.isSelectable = select
        if !wrap { l.lineBreakMode = .byTruncatingTail }
        return l
    }

    static func secondary(_ text: String, size: CGFloat = NSFont.smallSystemFontSize) -> NSTextField {
        label(text, size: size, color: .secondaryLabelColor)
    }

    static func mono(_ text: String, size: CGFloat = 12, select: Bool = true) -> NSTextField {
        let l = NSTextField(wrappingLabelWithString: text)
        l.font = .monospacedSystemFont(ofSize: size, weight: .regular)
        l.isSelectable = select
        return l
    }

    static func title(_ text: String) -> NSTextField { label(text, size: 15, weight: .semibold) }

    static func button(_ title: String, symbol: String? = nil, style: NSButton.BezelStyle = .rounded, primary: Bool = false,
                       _ fn: @escaping () -> Void) -> NSButton {
        let b = NSButton(title: title, target: nil, action: nil)
        b.bezelStyle = style
        if let s = symbol, let img = sym(s, size: 13) {
            b.image = img
            b.imagePosition = title.isEmpty ? .imageOnly : .imageLeading
        }
        if primary { b.keyEquivalent = "\r" }
        b.onAction { _ in fn() }
        b.setAccessibilityLabel(title.isEmpty ? symbol : title)
        return b
    }

    /// 工具栏风格的图标按钮（无边框，悬停显示提示）。
    static func iconButton(_ symbol: String, tip: String, _ fn: @escaping () -> Void) -> NSButton {
        let b = NSButton(image: sym(symbol, size: 14) ?? NSImage(), target: nil, action: nil)
        b.bezelStyle = .texturedRounded
        b.isBordered = true
        b.toolTip = tip
        b.setAccessibilityLabel(tip)
        b.onAction { _ in fn() }
        return b
    }

    static func checkbox(_ title: String, on: Bool, _ fn: ((Bool) -> Void)? = nil) -> NSButton {
        let b = NSButton(checkboxWithTitle: title, target: nil, action: nil)
        b.state = on ? .on : .off
        if let fn { b.onAction { s in fn((s as? NSButton)?.state == .on) } }
        return b
    }

    static func field(_ value: String = "", placeholder: String = "", width: CGFloat? = 300) -> NSTextField {
        let f = NSTextField(string: value)
        f.placeholderString = placeholder
        f.lineBreakMode = .byTruncatingTail
        f.usesSingleLineMode = true
        if let w = width { f.widthAnchor.constraint(greaterThanOrEqualToConstant: w).isActive = true }
        return f
    }

    static func secure(_ placeholder: String = "", width: CGFloat = 300) -> NSSecureTextField {
        let f = NSSecureTextField(string: "")
        f.placeholderString = placeholder
        f.widthAnchor.constraint(greaterThanOrEqualToConstant: width).isActive = true
        return f
    }

    static func popup(_ items: [(String, String)], selected: String? = nil, _ fn: ((String) -> Void)? = nil) -> NSPopUpButton {
        let p = NSPopUpButton(frame: .zero, pullsDown: false)
        for (value, title) in items {
            p.addItem(withTitle: title)
            p.lastItem?.representedObject = value
        }
        if let s = selected, let i = items.firstIndex(where: { $0.0 == s }) { p.selectItem(at: i) }
        if let fn { p.onAction { _ in fn(p.selectedValue) } }
        return p
    }

    static func hstack(_ views: [NSView], spacing: CGFloat = 8, align: NSLayoutConstraint.Attribute = .centerY) -> NSStackView {
        let s = NSStackView(views: views)
        s.orientation = .horizontal
        s.spacing = spacing
        s.alignment = align
        return s
    }

    static func vstack(_ views: [NSView], spacing: CGFloat = 8, align: NSLayoutConstraint.Attribute = .leading) -> NSStackView {
        let s = NSStackView(views: views)
        s.orientation = .vertical
        s.spacing = spacing
        s.alignment = align
        return s
    }

    static func spacer() -> NSView {
        let v = NSView()
        v.setContentHuggingPriority(.init(1), for: .horizontal)
        v.setContentCompressionResistancePriority(.init(1), for: .horizontal)
        return v
    }

    static func separator() -> NSBox {
        let b = NSBox()
        b.boxType = .separator
        return b
    }

    /// 表单网格：左列右对齐的标签，右列控件；行可以带「i」气泡。
    static func form(_ rows: [(String, NSView)], labelWidth: CGFloat = 120) -> NSGridView {
        let g = NSGridView(views: rows.map { r in
            let l = label(r.0.isEmpty ? "" : r.0 + (KitText.english ? ":" : "："), color: .secondaryLabelColor)
            l.alignment = .right
            return [l, r.1]
        })
        g.rowSpacing = 10
        g.columnSpacing = 10
        g.column(at: 0).xPlacement = .trailing
        g.column(at: 0).width = labelWidth
        g.rowAlignment = .firstBaseline
        return g
    }

    static func pin(_ v: NSView, in parent: NSView, insets: NSEdgeInsets = NSEdgeInsets()) {
        v.translatesAutoresizingMaskIntoConstraints = false
        parent.addSubview(v)
        NSLayoutConstraint.activate([
            v.leadingAnchor.constraint(equalTo: parent.leadingAnchor, constant: insets.left),
            v.trailingAnchor.constraint(equalTo: parent.trailingAnchor, constant: -insets.right),
            v.topAnchor.constraint(equalTo: parent.topAnchor, constant: insets.top),
            v.bottomAnchor.constraint(equalTo: parent.bottomAnchor, constant: -insets.bottom),
        ])
    }

    /// 滚动容器里的纵向内容（设置页、关于页等长表单）。
    static func scroll(_ content: NSView, inset: CGFloat = 24) -> NSScrollView {
        let sv = NSScrollView()
        sv.hasVerticalScroller = true
        sv.drawsBackground = false
        sv.autohidesScrollers = true
        let doc = FlippedView()
        doc.translatesAutoresizingMaskIntoConstraints = false
        content.translatesAutoresizingMaskIntoConstraints = false
        doc.addSubview(content)
        sv.documentView = doc
        NSLayoutConstraint.activate([
            doc.leadingAnchor.constraint(equalTo: sv.contentView.leadingAnchor),
            doc.trailingAnchor.constraint(equalTo: sv.contentView.trailingAnchor),
            doc.topAnchor.constraint(equalTo: sv.contentView.topAnchor),
            content.leadingAnchor.constraint(equalTo: doc.leadingAnchor, constant: inset),
            content.trailingAnchor.constraint(lessThanOrEqualTo: doc.trailingAnchor, constant: -inset),
            content.topAnchor.constraint(equalTo: doc.topAnchor, constant: inset - 6),
            content.bottomAnchor.constraint(equalTo: doc.bottomAnchor, constant: -inset),
        ])
        return sv
    }

    /// 状态小圆点 + 文字（存储、挂载、远程服务器的状态）。
    static func status(_ text: String, color: NSColor) -> NSView {
        let dot = NSImageView(image: sym("circle.fill", size: 7) ?? NSImage())
        dot.contentTintColor = color
        return hstack([dot, label(text, size: 12, color: color == .systemGray ? .secondaryLabelColor : .labelColor)], spacing: 5)
    }
}

final class FlippedView: NSView {
    override var isFlipped: Bool { true }
}

extension NSPopUpButton {
    var selectedValue: String { (selectedItem?.representedObject as? String) ?? "" }
    func select(value: String) {
        if let i = itemArray.firstIndex(where: { ($0.representedObject as? String) == value }) { selectItem(at: i) }
    }
}

// MARK: - 「i」说明气泡

/// 小「i」按钮，点开在气泡里显示说明（界面不铺解释性小字，desktop.md §1）。
final class InfoButton: NSButton {
    private let text: String
    private var popover: NSPopover?

    init(_ text: String) {
        self.text = text
        super.init(frame: .zero)
        image = sym("info.circle", size: 12)
        isBordered = false
        bezelStyle = .inline
        contentTintColor = .secondaryLabelColor
        toolTip = text.count < 80 ? text : nil
        setAccessibilityLabel(text)
        target = self
        action = #selector(show)
    }
    required init?(coder: NSCoder) { fatalError() }

    @objc private func show() {
        if let p = popover, p.isShown { p.close(); return }
        let vc = NSViewController()
        let box = Self.content(text)
        vc.view = box
        vc.preferredContentSize = box.frame.size
        let p = NSPopover()
        p.behavior = .transient
        p.contentViewController = vc
        p.contentSize = box.frame.size
        p.show(relativeTo: bounds, of: self, preferredEdge: .maxY)
        popover = p
    }

    /// 气泡内容：按文字算好尺寸、用固定 frame 排版。
    /// 以前的写法是一个 frame 为零、靠约束撑开的根视图：NSPopover 取根视图的 frame / preferredContentSize（都是 0）当内容尺寸，
    /// 不按约束算 fittingSize，文字被压成 0 宽，弹出来是空的。现在尺寸在弹出前就确定，与约束无关。
    static func content(_ text: String, maxWidth: CGFloat = 320) -> NSView {
        let font = NSFont.systemFont(ofSize: 12)
        let pad = NSSize(width: 14, height: 11)
        let para = NSMutableParagraphStyle()
        para.lineBreakMode = .byWordWrapping
        let attr = NSAttributedString(string: text, attributes: [.font: font, .paragraphStyle: para])
        let r = attr.boundingRect(with: NSSize(width: maxWidth, height: 10_000), options: [.usesLineFragmentOrigin, .usesFontLeading])
        let textSize = NSSize(width: ceil(min(maxWidth, max(r.width, 40))) + 4, height: ceil(r.height) + 2)
        let l = NSTextField(wrappingLabelWithString: text)
        l.font = font
        l.textColor = .labelColor
        l.isSelectable = true
        l.preferredMaxLayoutWidth = textSize.width
        l.frame = NSRect(origin: NSPoint(x: pad.width, y: pad.height), size: textSize)
        let box = NSView(frame: NSRect(x: 0, y: 0, width: textSize.width + pad.width * 2, height: textSize.height + pad.height * 2))
        box.addSubview(l)
        return box
    }
}

/// 控件 + 「i」气泡；说明为空时不显示「i」（docs/desktop.md §6.1.1：弹出内容不能为空）。
func labeled(_ view: NSView, info: String) -> NSView {
    if info.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty { return view }
    return UI.hstack([view, InfoButton(info)], spacing: 4)
}

// MARK: - 空状态 / 错误 / 加载

/// 列表区域内的空状态、错误与加载（网络错误就地显示 + 重试，不连续弹框，desktop.md §6.3）。
final class StateView: NSView {
    private let icon = NSImageView()
    private let title = UI.label("", size: 14, weight: .medium, color: .secondaryLabelColor)
    private let detail = UI.label("", size: 12, color: .tertiaryLabelColor, wrap: true)
    private let spinner = NSProgressIndicator()
    private var retryButton: NSButton?
    private let stack: NSStackView

    override init(frame: NSRect) {
        stack = UI.vstack([], spacing: 8, align: .centerX)
        super.init(frame: frame)
        spinner.style = .spinning
        spinner.controlSize = .small
        icon.contentTintColor = .tertiaryLabelColor
        detail.alignment = .center
        detail.preferredMaxLayoutWidth = 360
        title.alignment = .center
        stack.setViews([spinner, icon, title, detail], in: .center)
        stack.translatesAutoresizingMaskIntoConstraints = false
        addSubview(stack)
        NSLayoutConstraint.activate([
            stack.centerXAnchor.constraint(equalTo: centerXAnchor),
            stack.centerYAnchor.constraint(equalTo: centerYAnchor, constant: -20),
            stack.widthAnchor.constraint(lessThanOrEqualToConstant: 420),
        ])
    }
    required init?(coder: NSCoder) { fatalError() }

    private(set) var isLoading = false

    func loading() {
        isLoading = true
        isHidden = false
        spinner.isHidden = false
        spinner.startAnimation(nil)
        icon.isHidden = true; title.isHidden = true; detail.isHidden = true
        retryButton?.removeFromSuperview(); retryButton = nil
    }

    func empty(_ symbol: String, _ text: String, detail d: String = "", action: (String, () -> Void)? = nil) {
        isLoading = false
        isHidden = false
        spinner.stopAnimation(nil); spinner.isHidden = true
        icon.isHidden = false
        icon.image = sym(symbol, size: 34, weight: .light)
        title.isHidden = false; title.stringValue = text
        detail.isHidden = d.isEmpty; detail.stringValue = d
        retryButton?.removeFromSuperview(); retryButton = nil
        if let (t, fn) = action {
            let b = UI.button(t, fn)
            stack.addArrangedSubview(b)
            retryButton = b
        }
    }

    func error(_ err: Error, retry: @escaping () -> Void) {
        empty("exclamationmark.triangle", tr("common.load_failed"), detail: errText(err), action: (tr("common.retry"), retry))
        icon.contentTintColor = .systemOrange
    }

    func hide() {
        isLoading = false
        spinner.stopAnimation(nil)
        isHidden = true
        icon.contentTintColor = .tertiaryLabelColor
    }
}

func errText(_ e: Error) -> String {
    if let a = e as? APIError { return a.errorDescription ?? a.code }
    if let c = e as? ChannelError { return c.errorDescription ?? "" }
    return (e as? LocalizedError)?.errorDescription ?? e.localizedDescription
}

// MARK: - 对话框

enum Dialog {
    /// 在自测模式下不弹任何窗口。
    static var suppressed: Bool { App.selftest }

    static func alert(_ title: String, _ message: String = "", style: NSAlert.Style = .warning, in window: NSWindow? = nil) {
        if suppressed { return }
        let a = NSAlert()
        a.messageText = title
        a.informativeText = message
        a.alertStyle = style
        if let w = window ?? NSApp.keyWindow { a.beginSheetModal(for: w) } else { a.runModal() }
    }

    static func error(_ e: Error, title: String? = nil, in window: NSWindow? = nil) {
        alert(title ?? tr("common.failed"), errText(e), in: window)
    }

    static func confirm(_ title: String, _ message: String = "", ok: String, danger: Bool = false, in window: NSWindow? = nil) async -> Bool {
        if suppressed { return false }
        let a = NSAlert()
        a.messageText = title
        a.informativeText = message
        a.alertStyle = danger ? .critical : .warning
        let b = a.addButton(withTitle: ok)
        if danger { b.hasDestructiveAction = true }
        a.addButton(withTitle: tr("common.cancel"))
        return await runAlert(a, window) == .alertFirstButtonReturn
    }

    static func prompt(_ title: String, _ message: String = "", value: String = "", placeholder: String = "", ok: String, secure: Bool = false,
                       in window: NSWindow? = nil) async -> String? {
        if suppressed { return nil }
        let a = NSAlert()
        a.messageText = title
        a.informativeText = message
        let f: NSTextField = secure ? NSSecureTextField(string: value) : NSTextField(string: value)
        f.placeholderString = placeholder
        f.frame = NSRect(x: 0, y: 0, width: 300, height: 24)
        a.accessoryView = f
        a.addButton(withTitle: ok)
        a.addButton(withTitle: tr("common.cancel"))
        a.window.initialFirstResponder = f
        guard await runAlert(a, window) == .alertFirstButtonReturn else { return nil }
        return f.stringValue
    }

    static func choose(_ title: String, _ message: String = "", buttons: [String], in window: NSWindow? = nil) async -> Int {
        if suppressed { return -1 }
        let a = NSAlert()
        a.messageText = title
        a.informativeText = message
        for b in buttons { a.addButton(withTitle: b) }
        let r = await runAlert(a, window)
        return r.rawValue - NSApplication.ModalResponse.alertFirstButtonReturn.rawValue
    }

    static func runAlert(_ a: NSAlert, _ window: NSWindow?) async -> NSApplication.ModalResponse {
        if let w = window ?? NSApp.keyWindow, w.isVisible {
            return await withCheckedContinuation { c in a.beginSheetModal(for: w) { c.resume(returning: $0) } }
        }
        return a.runModal()
    }
}

// MARK: - 表单对话框（sheet）

/// 以 sheet 显示的表单：标题、内容、底部按钮。onOK 返回 true 时关闭；忙碌时按钮显示进度。
class SheetController: NSViewController {
    let titleText: String
    let body = NSStackView()
    let footer = NSStackView()
    let okButton: NSButton
    let cancelButton: NSButton
    let errorLabel = UI.label("", size: 12, color: .systemRed, wrap: true)
    private let spinner = NSProgressIndicator()
    var onOK: (() async -> Bool)?
    var width: CGFloat = 460
    var onClose: (() -> Void)?

    init(title: String, ok: String? = nil, cancel: String? = nil) {
        titleText = title
        okButton = NSButton(title: ok ?? tr("common.ok"), target: nil, action: nil)
        cancelButton = NSButton(title: cancel ?? tr("common.cancel"), target: nil, action: nil)
        super.init(nibName: nil, bundle: nil)
    }
    required init?(coder: NSCoder) { fatalError() }

    /// 子类在这里往 body 里加内容。
    func build() {}

    override func loadView() {
        let root = NSView()
        let title = UI.title(titleText)
        body.orientation = .vertical
        body.alignment = .leading
        body.spacing = 12
        spinner.style = .spinning
        spinner.controlSize = .small
        spinner.isHidden = true
        okButton.bezelStyle = .rounded
        okButton.keyEquivalent = "\r"
        cancelButton.bezelStyle = .rounded
        cancelButton.keyEquivalent = "\u{1b}"
        okButton.onAction { [weak self] _ in self?.submit() }
        cancelButton.onAction { [weak self] _ in self?.close() }
        footer.setViews([spinner, UI.spacer(), cancelButton, okButton], in: .leading)
        footer.orientation = .horizontal
        footer.spacing = 8
        errorLabel.isHidden = true
        errorLabel.preferredMaxLayoutWidth = width - 40
        let stack = UI.vstack([title, body, errorLabel, footer], spacing: 14)
        stack.setHuggingPriority(.required, for: .vertical)
        footer.translatesAutoresizingMaskIntoConstraints = false
        UI.pin(stack, in: root, insets: NSEdgeInsets(top: 20, left: 20, bottom: 16, right: 20))
        footer.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true
        body.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true
        root.widthAnchor.constraint(equalToConstant: width).isActive = true
        view = root
        build()
    }

    func setBusy(_ b: Bool) {
        okButton.isEnabled = !b
        spinner.isHidden = !b
        b ? spinner.startAnimation(nil) : spinner.stopAnimation(nil)
    }

    func showError(_ text: String) {
        errorLabel.stringValue = text
        errorLabel.isHidden = text.isEmpty
    }

    func submit() {
        guard let fn = onOK else { close(); return }
        showError("")
        setBusy(true)
        Task {
            let done = await fn()
            setBusy(false)
            if done { close() }
        }
    }

    func close() {
        if let w = view.window, let parent = w.sheetParent { parent.endSheet(w) } else { view.window?.close() }
        onClose?()
    }

    /// 以 sheet 显示在窗口上；没有可见窗口时单独弹窗。
    func present(in window: NSWindow?) {
        if Dialog.suppressed { return }
        let w = NSWindow(contentViewController: self)
        w.styleMask = [.titled]
        if let parent = window ?? NSApp.keyWindow ?? App.mainWindow, parent.isVisible {
            parent.beginSheet(w)
        } else {
            w.center()
            w.makeKeyAndOrderFront(nil)
        }
    }
}

// MARK: - 剪贴板

enum Clipboard {
    static func copy(_ s: String) {
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(s, forType: .string)
    }
}

/// 只读的等宽文本块（MCP 片段、恢复码），带「复制」按钮。
final class CodeBlock: NSView {
    let textView = NSTextView()
    private let scroll = NSScrollView()

    init(_ text: String, height: CGFloat = 140, copyLabel: String? = nil) {
        super.init(frame: .zero)
        wantsLayer = true
        textView.isEditable = false
        textView.isSelectable = true
        textView.font = .monospacedSystemFont(ofSize: 11.5, weight: .regular)
        textView.textContainerInset = NSSize(width: 8, height: 8)
        textView.backgroundColor = .textBackgroundColor
        textView.string = text
        textView.isVerticallyResizable = true
        textView.autoresizingMask = [.width]
        scroll.documentView = textView
        scroll.hasVerticalScroller = true
        scroll.borderType = .bezelBorder
        let copy = UI.button(copyLabel ?? tr("common.copy"), symbol: "doc.on.doc", style: .rounded) { [weak self] in
            Clipboard.copy(self?.textView.string ?? "")
        }
        copy.controlSize = .small
        scroll.translatesAutoresizingMaskIntoConstraints = false
        copy.translatesAutoresizingMaskIntoConstraints = false
        addSubview(scroll)
        addSubview(copy)
        NSLayoutConstraint.activate([
            scroll.leadingAnchor.constraint(equalTo: leadingAnchor),
            scroll.trailingAnchor.constraint(equalTo: trailingAnchor),
            scroll.topAnchor.constraint(equalTo: topAnchor),
            scroll.heightAnchor.constraint(equalToConstant: height),
            copy.topAnchor.constraint(equalTo: scroll.bottomAnchor, constant: 6),
            copy.trailingAnchor.constraint(equalTo: trailingAnchor),
            copy.bottomAnchor.constraint(equalTo: bottomAnchor),
        ])
    }
    required init?(coder: NSCoder) { fatalError() }

    var text: String {
        get { textView.string }
        set { textView.string = newValue }
    }
}
