import AppKit
import LemuniDriveKit

// 访问链接（spec §8.5 第 4 条，仿 COSBrowser「创建临时链接」）：
//   「生成访问链接」对话框（文件）与「导出访问链接」对话框（目录），共用域名 / 链接类型 / 有效期 / 附件四项选项。
// 打开时先 POST /fs/public-link/info 取权限与域名；生成走 /fs/public-link，导出走 /fs/public-link/export（流式写进本机文件）。

/// 圆角色块（权限标签、提示条）：背景色随外观更新。
final class SoftBox: NSView {
    var fill: NSColor { didSet { needsDisplay = true } }
    var radius: CGFloat

    init(_ fill: NSColor, radius: CGFloat = 5) {
        self.fill = fill
        self.radius = radius
        super.init(frame: .zero)
    }
    required init?(coder: NSCoder) { fatalError() }

    override func draw(_ dirtyRect: NSRect) {
        fill.setFill()
        NSBezierPath(roundedRect: bounds, xRadius: radius, yRadius: radius).fill()
    }

    /// 文字标签：小号字、左右 7 点内边距。
    static func pill(_ text: String, fg: NSColor, bg: NSColor) -> SoftBox {
        let b = SoftBox(bg, radius: 4)
        let l = UI.label(text, size: 11, weight: .medium, color: fg)
        UI.pin(l, in: b, insets: NSEdgeInsets(top: 2, left: 7, bottom: 2, right: 7))
        b.setContentHuggingPriority(.required, for: .horizontal)
        return b
    }
}

/// 生成 / 导出共用的选项（域名、链接类型、有效期、下载时作为附件）。
final class LinkOptions {
    let info: JSON
    let grid: NSGridView
    private let domain = NSPopUpButton(frame: .zero, pullsDown: false)
    private let domainNote = NSStackView()
    private let kind = NSSegmentedControl(labels: [tr("plink.signed"), tr("plink.unsigned")], trackingMode: .selectOne, target: nil, action: nil)
    private let kindNote = NSStackView()
    private let expiry = NSPopUpButton(frame: .zero, pullsDown: false)
    private let customValue = UI.field("", width: 64)
    private let customUnit = UI.popup(LinkExpiry.Unit.allCases.map { ($0.rawValue, tr("plink.unit." + $0.rawValue)) })
    private let download = UI.checkbox(tr("plink.download"), on: false)
    private var expiryRow = 0
    private var downloadRow = 0
    /// 选项变了（结果要重新生成）。
    var onChange: (() -> Void)?

    var maxSeconds: Int64 { max(0, info["max_expires_seconds"].int64) }
    var domains: [JSON] { info["domains"].array }
    var isPublic: Bool? { info["public"].isNull ? nil : info["public"].bool }
    var selectedDomain: JSON { domains.first { $0["host"].str == domain.selectedValue } ?? domains.first ?? .null }
    var signed: Bool { kind.selectedSegment == 0 }
    var custom: Bool { expiry.selectedValue == "custom" }

    static func kindLabel(_ kind: String) -> String {
        let key = "plink.domain." + kind
        return Strings.zh[key] != nil ? tr(key) : kind
    }

    init(info: JSON, extra: [(String, NSView)] = []) {
        self.info = info
        for d in info["domains"].array {
            domain.addItem(withTitle: Self.kindLabel(d["kind"].str) + " · " + d["host"].str)
            domain.lastItem?.representedObject = d["host"].str
        }
        if let i = info["domains"].array.firstIndex(where: { $0["default"].bool }) { domain.selectItem(at: i) }
        domain.widthAnchor.constraint(lessThanOrEqualToConstant: 360).isActive = true
        (domain.cell as? NSPopUpButtonCell)?.lineBreakMode = .byTruncatingMiddle
        domainNote.orientation = .horizontal
        kindNote.orientation = .horizontal
        // 有效期：常用档位（不超过上限）+ 自定义
        let presets = LinkExpiry.presets(max: info["max_expires_seconds"].int64)
        for s in presets {
            expiry.addItem(withTitle: LinkExpiry.label(s))
            expiry.lastItem?.representedObject = String(s)
        }
        expiry.menu?.addItem(.separator())
        expiry.addItem(withTitle: tr("plink.custom"))
        expiry.lastItem?.representedObject = "custom"
        customValue.alignment = .right
        customValue.widthAnchor.constraint(equalToConstant: 64).isActive = true
        let expiryLine = UI.hstack([expiry, customValue, customUnit], spacing: 6)
        var rows: [(String, NSView)] = [
            (tr("plink.domain"), UI.hstack([domain, domainNote], spacing: 4)),
            (tr("plink.kind"), UI.hstack([kind, kindNote], spacing: 4)),
            (tr("plink.expires"), expiryLine),
            ("", download),
        ]
        expiryRow = 2
        downloadRow = 3
        rows += extra
        grid = UI.form(rows, labelWidth: 96)
        restoreExpiry(presets)
        let isPublic = self.isPublic
        kind.selectedSegment = PublicLinkKind.defaultSigned(public: isPublic, signable: selectedDomain["signable"].bool) ? 0 : 1
        domain.onAction { [weak self] _ in self?.domainChanged() }
        kind.onAction { [weak self] _ in self?.refresh(); self?.onChange?() }
        expiry.onAction { [weak self] _ in
            guard let self else { return }
            if self.custom && self.customValue.stringValue.isEmpty { self.fillCustom(LinkExpiry.defaultSeconds) }
            self.refresh()
            self.onChange?()
            if self.custom { self.customValue.window?.makeFirstResponder(self.customValue) }
        }
        customUnit.onAction { [weak self] _ in self?.onChange?() }
        customValue.onAction { [weak self] _ in self?.onChange?() }
        download.onAction { [weak self] _ in self?.onChange?() }
        refresh()
    }

    /// 上次的选择（本机偏好）；不在可选范围内时用默认的 1 小时（上限不到 1 小时时取最长的档位）。
    private func restoreExpiry(_ presets: [Int64]) {
        let last = Prefs.linkExpiry
        if Prefs.linkExpiryCustom, last > 0, LinkExpiry.validate(last, max: maxSeconds) == nil {
            expiry.select(value: "custom")
            fillCustom(last)
            return
        }
        var pick = presets.contains(last) ? last : LinkExpiry.defaultSeconds
        if !presets.contains(pick) { pick = presets.last ?? LinkExpiry.defaultSeconds }
        expiry.select(value: String(pick))
        fillCustom(pick)
    }

    private func fillCustom(_ seconds: Int64) {
        let (n, u) = LinkExpiry.split(seconds)
        customValue.stringValue = String(n)
        customUnit.select(value: u.rawValue)
    }

    private func domainChanged() {
        // 换到不能签名的域名时只能不带签名
        if !selectedDomain["signable"].bool { kind.selectedSegment = 1 }
        refresh()
        onChange?()
    }

    private func refresh() {
        let d = selectedDomain
        let signable = d["signable"].bool
        kind.setEnabled(signable, forSegment: 0)
        if !signable && kind.selectedSegment == 0 { kind.selectedSegment = 1 }
        kindNote.setViews(signable ? [] : [InfoButton(tr("plink.unsignable"))], in: .leading)
        let note = L10n.isZh ? d["note"].str : (d["note_en"].string.flatMap { $0.isEmpty ? nil : $0 } ?? d["note"].str)
        domainNote.setViews(note.isEmpty ? [] : [InfoButton(note)], in: .leading)
        grid.row(at: expiryRow).isHidden = !signed
        download.isEnabled = signed
        customValue.isHidden = !custom
        customUnit.isHidden = !custom
    }

    /// 选中的有效期（秒）；自定义输入不是正整数时为 nil。
    var expiresSeconds: Int64? {
        if custom {
            let u = LinkExpiry.Unit(rawValue: customUnit.selectedValue) ?? .hours
            return LinkExpiry.seconds(customValue.stringValue, unit: u)
        }
        return Int64(expiry.selectedValue)
    }

    /// 校验；没问题时为 nil，否则是给人看的原因。
    func problem() -> String? {
        guard signed else { return nil }
        guard let s = expiresSeconds else { return tr("plink.bad_expiry") }
        switch LinkExpiry.validate(s, max: maxSeconds) {
        case .none: return nil
        case .invalid: return tr("plink.bad_expiry")
        case .tooLong(let m): return tr("plink.too_long", ["d": LinkExpiry.label(m)])
        }
    }

    func request(path: String) -> PublicLinkRequest {
        PublicLinkRequest(path: path, domain: selectedDomain["host"].str, signed: signed,
                          expiresSeconds: signed ? (expiresSeconds ?? LinkExpiry.defaultSeconds) : 0,
                          download: signed && download.state == .on)
    }

    /// 记住这次的有效期（生成或导出成功后）。
    func remember() {
        guard signed, let s = expiresSeconds else { return }
        Prefs.linkExpiry = s
        Prefs.linkExpiryCustom = custom
    }

    /// 自测：选中域名 / 类型 / 档位。
    func set(domain host: String? = nil, signed: Bool? = nil, expiry value: String? = nil, custom text: String? = nil, unit: LinkExpiry.Unit? = nil) {
        if let h = host { domain.select(value: h); domainChanged() }
        if let s = signed, s == false || selectedDomain["signable"].bool { kind.selectedSegment = s ? 0 : 1 }
        if let v = value { expiry.select(value: v) }
        if let t = text { customValue.stringValue = t }
        if let u = unit { customUnit.select(value: u.rawValue) }
        refresh()
    }

    /// 权限标签：公共读 / 私有读 / 权限未知（未知时带「i」说明原因）。
    func permissionView() -> NSView {
        switch isPublic {
        case .some(true): return SoftBox.pill(tr("plink.public"), fg: Tok.accentInk, bg: Tok.accentSoft)
        case .some(false): return SoftBox.pill(tr("plink.private"), fg: Tok.fg2, bg: Tok.surface2)
        case .none:
            return UI.hstack([SoftBox.pill(tr("plink.unknown"), fg: Tok.warn, bg: Tok.warnSoft), InfoButton(tr("plink.unknown_info"))], spacing: 4)
        }
    }

    /// 底部的小号提示（查询域名或权限时遇到的问题）。
    func warningsView(width: CGFloat) -> NSView? {
        let list = (L10n.isZh ? info["warnings"] : (info["warnings_en"].array.isEmpty ? info["warnings"] : info["warnings_en"])).array.map(\.str)
        guard !list.isEmpty else { return nil }
        let labels: [NSView] = list.map { w in
            let l = UI.label(w, size: 11, color: .secondaryLabelColor, wrap: true)
            l.preferredMaxLayoutWidth = width
            return l
        }
        return UI.vstack(labels, spacing: 3)
    }
}

/// 打开对话框前读权限与域名的公共部分：标题行（文件图标、名称、权限标签）、读取中、选项、底部提示。
class LinkSheetBase: SheetController {
    let entry: JSON
    let service: PublicLinkService
    private(set) var options: LinkOptions?
    /// 已读到权限与域名（自测用来等对话框就绪）。
    private(set) var isLoaded = false
    private let badgeHost = NSStackView()
    private let loadingRow: NSStackView
    let optionsHost = NSStackView()
    let footnotes = NSStackView()

    init(entry: JSON, service: PublicLinkService, title: String, ok: String) {
        self.entry = entry
        self.service = service
        let spin = NSProgressIndicator()
        spin.style = .spinning
        spin.controlSize = .small
        spin.startAnimation(nil)
        loadingRow = UI.hstack([spin, UI.secondary(tr("plink.loading"), size: 12)], spacing: 8)
        super.init(title: title, ok: ok)
        width = 580
    }
    required init?(coder: NSCoder) { fatalError() }

    /// 选项下面的内容（生成结果 / 导出结果）。
    func extraViews() -> [NSView] { [] }
    /// 选项表里另外的行（导出：格式、包括子文件夹）。
    func extraRows() -> [(String, NSView)] { [] }
    /// 选项变了。
    func optionsChanged() {}

    override func build() {
        let name = UI.label(entry["name"].str, size: 14, weight: .semibold)
        name.lineBreakMode = .byTruncatingMiddle
        name.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        badgeHost.orientation = .horizontal
        let header = UI.hstack([NSImageView(image: Icons.file(entry, size: 32)), name, badgeHost, UI.spacer()], spacing: 10)
        optionsHost.orientation = .vertical
        optionsHost.alignment = .leading
        footnotes.orientation = .vertical
        footnotes.alignment = .leading
        // 空的容器也会占一份间距：读到之前、没有提示时先隐藏
        optionsHost.isHidden = true
        footnotes.isHidden = true
        let sep = UI.separator()
        let views: [NSView] = [header, sep, loadingRow, optionsHost] + extraViews() + [footnotes]
        for v in views { body.addArrangedSubview(v) }
        for v in [header, sep] as [NSView] { v.widthAnchor.constraint(equalTo: body.widthAnchor).isActive = true }
        okButton.isEnabled = false
        Task { await load() }
    }

    func load() async {
        do {
            let info = try await service.info(path: entry["path"].str)
            apply(info)
        } catch {
            loadingRow.isHidden = true
            showError(errText(error))
        }
    }

    func apply(_ info: JSON) {
        loadingRow.isHidden = true
        let o = LinkOptions(info: info, extra: extraRows())
        o.onChange = { [weak self] in self?.optionsChanged() }
        options = o
        badgeHost.setViews([o.permissionView()], in: .leading)
        optionsHost.setViews([o.grid], in: .leading)
        optionsHost.isHidden = false
        if let w = o.warningsView(width: width - 40) {
            footnotes.setViews([UI.separator(), w], in: .leading)
            footnotes.isHidden = false
        }
        for v in footnotes.arrangedSubviews where v is NSBox { v.widthAnchor.constraint(equalTo: body.widthAnchor).isActive = true }
        okButton.isEnabled = true
        isLoaded = true
        view.window?.setContentSize(view.fittingSize)
    }

    func resize() {
        view.layoutSubtreeIfNeeded()
        view.window?.setContentSize(view.fittingSize)
    }
}

/// 「生成访问链接」（文件）。
final class PublicLinkSheet: LinkSheetBase {
    private let result = NSStackView()
    private let urlField = NSTextField()
    private let expiresLabel = UI.secondary("", size: 12)
    private let warning = NSStackView()
    private let qr = NSImageView()
    private var url = ""

    init(entry: JSON, service: PublicLinkService? = nil) {
        super.init(entry: entry, service: service ?? LivePublicLinkService(client: AppState.shared.api),
                   title: tr("plink.title"), ok: tr("plink.generate"))
    }
    required init?(coder: NSCoder) { fatalError() }

    override func extraViews() -> [NSView] {
        let icon = NSImageView(image: sym("exclamationmark.triangle.fill", size: 12) ?? NSImage())
        icon.contentTintColor = Tok.warn
        let text = UI.label(tr("plink.private_warning"), size: 12, color: .labelColor, wrap: true)
        text.preferredMaxLayoutWidth = width - 220
        warning.orientation = .horizontal
        warning.alignment = .firstBaseline
        warning.spacing = 6
        warning.setViews([icon, text], in: .leading)

        urlField.isEditable = false
        urlField.isSelectable = true
        urlField.isBezeled = true
        urlField.bezelStyle = .squareBezel
        urlField.drawsBackground = true
        urlField.backgroundColor = .textBackgroundColor
        urlField.font = .monospacedSystemFont(ofSize: 11.5, weight: .regular)
        urlField.cell?.wraps = true
        urlField.cell?.isScrollable = false
        urlField.lineBreakMode = .byCharWrapping
        urlField.maximumNumberOfLines = 5
        urlField.preferredMaxLayoutWidth = width - 200
        urlField.setAccessibilityLabel(tr("plink.url"))
        let copy = UI.button(tr("common.copy"), symbol: "doc.on.doc") { [weak self] in self?.copyURL() }
        copy.controlSize = .small
        let left = UI.vstack([warning, urlField, UI.hstack([expiresLabel, UI.spacer(), copy])], spacing: 8)
        for v in [warning, urlField] as [NSView] { v.widthAnchor.constraint(equalTo: left.widthAnchor).isActive = true }
        (left.arrangedSubviews.last)?.widthAnchor.constraint(equalTo: left.widthAnchor).isActive = true
        qr.imageScaling = .scaleProportionallyUpOrDown
        qr.widthAnchor.constraint(equalToConstant: 132).isActive = true
        qr.heightAnchor.constraint(equalToConstant: 132).isActive = true
        qr.setAccessibilityLabel(tr("plink.qr"))
        result.orientation = .horizontal
        result.alignment = .top
        result.spacing = 16
        result.setViews([left, qr], in: .leading)
        result.isHidden = true
        return [result]
    }

    override func build() {
        super.build()
        result.widthAnchor.constraint(equalTo: body.widthAnchor).isActive = true
        onOK = { [weak self] in
            await self?.generate()
            return false
        }
    }

    override func optionsChanged() {
        // 改了选项要重新点「生成」：旧地址不再显示，免得拷走和选项不符的地址
        if !result.isHidden {
            result.isHidden = true
            resize()
        }
        showError("")
    }

    func generate() async {
        guard let o = options else { return }
        if let p = o.problem() { showError(p); return }
        do {
            let r = try await service.create(o.request(path: entry["path"].str))
            o.remember()
            show(r)
        } catch {
            showError(errText(error))
        }
    }

    func show(_ r: JSON) {
        url = r["url"].str
        urlField.stringValue = url
        if r["signed"].bool, let d = r["expires"].date {
            let f = DateFormatter()
            f.dateFormat = "yyyy-MM-dd HH:mm"
            expiresLabel.stringValue = tr("plink.expires_at", ["t": f.string(from: d)])
        } else {
            expiresLabel.stringValue = tr("plink.permanent")
        }
        warning.isHidden = !(!r["signed"].bool && !r["public"].isNull && r["public"].bool == false)
        qr.image = QR.image(url, size: 116)
        result.isHidden = false
        cancelButton.title = tr("common.done")
        resize()
    }

    private func copyURL() {
        guard !url.isEmpty else { return }
        Clipboard.copy(url)
    }
}

/// 「导出访问链接」（目录）：格式（文本 / CSV）、包括子文件夹；导出后桌面端弹保存位置。
final class ExportLinksSheet: LinkSheetBase {
    private let format = NSSegmentedControl(labels: [tr("plink.format_txt"), "CSV"], trackingMode: .selectOne, target: nil, action: nil)
    private let recursive = UI.checkbox(tr("plink.recursive"), on: true)
    private let done = NSStackView()
    private var saved: URL?

    init(entry: JSON, service: PublicLinkService? = nil) {
        super.init(entry: entry, service: service ?? LivePublicLinkService(client: AppState.shared.api),
                   title: tr("plink.export_title"), ok: tr("plink.export"))
    }
    required init?(coder: NSCoder) { fatalError() }

    var selectedFormat: LinkExportFormat { format.selectedSegment == 1 ? .csv : .txt }

    override func extraRows() -> [(String, NSView)] {
        format.selectedSegment = 0
        return [(tr("plink.format"), format), ("", recursive)]
    }

    override func extraViews() -> [NSView] {
        done.orientation = .vertical
        done.alignment = .leading
        done.spacing = 6
        done.isHidden = true
        return [done]
    }

    override func build() {
        super.build()
        onOK = { [weak self] in
            guard let self else { return true }
            if self.saved != nil { return true }
            await self.export()
            return false
        }
    }

    override func optionsChanged() { showError("") }

    /// 默认文件名「<目录名>-links.txt/.csv」（与内核 Content-Disposition 一致）。
    var suggestedName: String {
        let base = entry["name"].str.isEmpty ? "links" : entry["name"].str
        return base + "-links." + selectedFormat.rawValue
    }

    private func export() async {
        guard let o = options else { return }
        if let p = o.problem() { showError(p); return }
        guard let file = await chooseFile() else { return }
        do {
            let r = try await service.export(o.request(path: entry["path"].str), format: selectedFormat, recursive: recursive.state == .on, to: file)
            o.remember()
            showDone(r, file: file)
        } catch {
            showError(errText(error))
        }
    }

    private func chooseFile() async -> URL? {
        if Dialog.suppressed { return nil }
        let panel = NSSavePanel()
        panel.nameFieldStringValue = suggestedName
        panel.allowedContentTypes = [selectedFormat == .csv ? .commaSeparatedText : .plainText]
        panel.canCreateDirectories = true
        let resp: NSApplication.ModalResponse
        if let w = view.window, w.isVisible {
            resp = await withCheckedContinuation { c in panel.beginSheetModal(for: w) { c.resume(returning: $0) } }
        } else {
            resp = panel.runModal()
        }
        return resp == .OK ? panel.url : nil
    }

    /// 导出完成：数量、截断提示、「在访达中显示」。
    func showDone(_ r: LinkExportResult, file: URL) {
        saved = file
        let icon = NSImageView(image: sym("checkmark.circle.fill", size: 14) ?? NSImage())
        icon.contentTintColor = Tok.accent
        var views: [NSView] = [UI.hstack([icon, UI.label(tr("plink.exported", ["n": r.count.formatted()]), size: 13, weight: .medium)], spacing: 6)]
        if r.truncated {
            let w = NSImageView(image: sym("exclamationmark.triangle.fill", size: 12) ?? NSImage())
            w.contentTintColor = Tok.warn
            views.append(UI.hstack([w, UI.label(tr("plink.truncated", ["n": r.count.formatted()]), size: 12)], spacing: 6))
        }
        let reveal = UI.button(tr("plink.reveal"), symbol: "folder") { NSWorkspace.shared.activateFileViewerSelecting([file]) }
        reveal.controlSize = .small
        let path = UI.label(file.path, size: 11, color: .secondaryLabelColor)
        path.lineBreakMode = .byTruncatingMiddle
        path.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        views.append(UI.hstack([path, UI.spacer(), reveal]))
        done.setViews(views, in: .leading)
        done.arrangedSubviews.last?.widthAnchor.constraint(equalTo: done.widthAnchor).isActive = true
        done.widthAnchor.constraint(equalTo: body.widthAnchor).isActive = true
        done.isHidden = false
        okButton.title = tr("common.done")
        cancelButton.isHidden = true
        resize()
    }
}
