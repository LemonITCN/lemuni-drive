import AppKit
import LemuniDriveKit

/// 我的分享（spec §8.5 第 4 条）：侧栏「活动」分组里的一页，列出所有支持分享的存储里的原生分享（GET /shares → {items, errors}）。
/// 某个存储列出失败时在列表顶部提示，不影响其他存储；操作：复制链接（含提取码）、在浏览器中打开、取消分享（确认框）。
/// 只有存在声明 share 的存储时侧栏才出现入口（AppState.hasShareStorage）。
final class MySharesPage: Page {
    private var table: DataTable!
    private let errorBar = SoftBox(Tok.warnSoft, radius: 8)
    private let errorText = UI.label("", size: 12, color: .labelColor, wrap: true)
    var service: PublicLinkService?

    init() { super.init("shares") }
    required init?(coder: NSCoder) { fatalError() }

    private var svc: PublicLinkService { service ?? LivePublicLinkService(client: api) }

    override var actions: [NSView] {
        [UI.iconButton("doc.on.doc", tip: tr("myshares.copy")) { [weak self] in if let s = self?.table.selected.first { self?.copy(s) } },
         UI.iconButton("xmark.circle", tip: tr("myshares.cancel")) { [weak self] in if let s = self?.table.selected.first { self?.cancel(s) } },
         UI.iconButton("arrow.clockwise", tip: tr("common.refresh")) { [weak self] in self?.reload() }]
    }

    override func build() {
        table = DataTable([
            Column(id: "name", title: tr("files.col_name"), width: 240, text: { ShareListing.name($0) },
                   icon: { _ in sym("link", size: 13)?.tinted(Tok.fg2) }, sort: { .s(ShareListing.name($0)) }),
            Column(id: "storage", title: tr("myshares.col_storage"), width: 130, secondary: true, text: { $0["storage"].str }, sort: { .s($0["storage"].str) }),
            Column(id: "created", title: tr("myshares.col_created"), width: 150, secondary: true, text: { Fmt.date(ShareListing.created($0)) },
                   sort: { .n(ShareListing.created($0)?.timeIntervalSince1970 ?? 0) }),
            Column(id: "expires", title: tr("myshares.col_expires"), width: 150, secondary: true,
                   text: { ShareListing.expires($0).map { Fmt.date($0) } ?? tr("myshares.permanent") },
                   tint: { s in ShareListing.expires(s).map { $0 < Date() ? NSColor.systemRed : nil } ?? nil },
                   sort: { .n(ShareListing.expires($0)?.timeIntervalSince1970 ?? .greatestFiniteMagnitude) }),
            Column(id: "password", title: tr("myshares.col_password"), width: 90, mono: true, secondary: true,
                   text: { $0["password"].str.isEmpty ? "—" : $0["password"].str }),
        ])
        table.key = { $0["storage"].str + "\u{1}" + $0["id"].str }
        table.table.sortDescriptors = [NSSortDescriptor(key: "created", ascending: false)]
        table.onDoubleClick = { [weak self] s in self?.copy(s) }
        table.onDelete = { [weak self] sel in if let s = sel.first { self?.cancel(s) } }
        table.menuFor = { [weak self] sel in
            guard let self, let s = sel.first else { return nil }
            let m = NSMenu()
            m.addItem(NSMenuItem(tr("myshares.copy"), symbol: "doc.on.doc") { self.copy(s) })
            m.addItem(NSMenuItem(tr("myshares.open"), symbol: "safari") { if let u = URL(string: s["url"].str) { NSWorkspace.shared.open(u) } })
            m.addItem(.separator())
            m.addItem(NSMenuItem(tr("myshares.cancel"), symbol: "xmark.circle") { self.cancel(s) })
            return m
        }
        let icon = NSImageView(image: sym("exclamationmark.triangle.fill", size: 12) ?? NSImage())
        icon.contentTintColor = Tok.warn
        let row = UI.hstack([icon, errorText], spacing: 8, align: .firstBaseline)
        UI.pin(row, in: errorBar, insets: NSEdgeInsets(top: 8, left: 12, bottom: 8, right: 12))
        let wrap = NSView()
        UI.pin(errorBar, in: wrap, insets: NSEdgeInsets(top: 10, left: 16, bottom: 4, right: 16))
        wrap.isHidden = true
        let stack = UI.vstack([wrap, table.scroll], spacing: 0)
        for v in [wrap, table.scroll] as [NSView] { v.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true }
        table.scroll.setContentHuggingPriority(.init(1), for: .vertical)
        UI.pin(stack, in: view)
    }

    override func reload() {
        load { [weak self] in
            guard let self else { return }
            let r = try await self.svc.shares()
            self.apply(r)
        }
    }

    /// 显示一次 GET /shares 的结果（自测也直接调用）。
    func apply(_ r: JSON) {
        let rows = r["items"].array
        table.setRows(rows)
        let errs = r["errors"].array
        errorText.stringValue = errs.isEmpty ? "" : tr("myshares.errors") + "\n" + errs.map(ShareListing.errorLine).joined(separator: "\n")
        errorBar.superview?.isHidden = errs.isEmpty
        showEmpty(rows, symbol: "link", text: tr("myshares.empty"))
        if !rows.isEmpty || errs.isEmpty { return }
        // 没有分享但有存储失败：空状态盖住了顶部提示，把失败原因写进空状态的说明
        stateView.empty("link", tr("myshares.empty"), detail: errorText.stringValue)
    }

    private func copy(_ s: JSON) {
        Clipboard.copy(ShareListing.copyText(s))
    }

    private func cancel(_ s: JSON) {
        Task {
            guard await Dialog.confirm(tr("myshares.cancel_title", ["name": ShareListing.name(s)]), tr("myshares.cancel_detail"),
                                       ok: tr("myshares.cancel"), danger: true, in: window) else { return }
            run { try await self.svc.cancelShare(id: s["id"].str, storage: s["storage"].str) }
        }
    }
}
