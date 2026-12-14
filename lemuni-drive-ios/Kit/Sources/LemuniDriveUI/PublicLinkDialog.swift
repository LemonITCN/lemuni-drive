import CoreImage
import CoreImage.CIFilterBuiltins
import LemuniDriveKit
import SwiftUI

// 「生成访问链接」「导出访问链接」对话框与「我的分享」列表（docs/spec.md §8.5 第 4 条，docs/design.md 的令牌与组件）。
// 纯 SwiftUI：App 里作为 sheet 弹出，离屏自测（lemuni-ios-selftest）画的也是这些视图。

/// 对话框要由宿主完成的动作。
public struct PublicLinkActions {
    public var close: () -> Void = {}
    public var copy: (String) -> Void = { _ in }
    /// 系统分享面板（手机端「分享到…」）；nil 不显示按钮。
    public var share: ((String) -> Void)?
    /// 导出后：交给系统分享 / 存储到「文件」。
    public var shareFile: (URL) -> Void = { _ in }
    public var saveFile: (URL) -> Void = { _ in }
    public init() {}
}

public struct PublicLinkDialogView: View {
    @ObservedObject var model: PublicLinkDialogModel
    let actions: PublicLinkActions
    let compact: Bool
    @Environment(\.lmTheme) private var t
    @Environment(\.lmStatic) private var isStatic

    public init(model: PublicLinkDialogModel, actions: PublicLinkActions, compact: Bool = false) {
        self.model = model
        self.actions = actions
        self.compact = compact
    }

    public var body: some View {
        VStack(spacing: 0) {
            header
            Rectangle().fill(t.line).frame(height: 1)
            if isStatic {
                content.frame(maxHeight: .infinity, alignment: .top).clipped()
            } else {
                ScrollView { content }
            }
        }
        .background(t.win)
        .task { if model.phase == .loading && model.info.domains.isEmpty { model.load() } }
    }

    // MARK: 顶栏

    private var header: some View {
        HStack(spacing: 8) {
            Text(model.exporting ? T("导出访问链接", "Export Access Links") : T("生成访问链接", "Create Access Link"))
                .font(.system(size: 17, weight: .semibold))
                .foregroundStyle(t.fg)
            Spacer()
            Button(action: actions.close) {
                LMIcon("xmark", size: 13)
                    .foregroundStyle(t.fg2)
                    .frame(width: 30, height: 30)
                    .background(t.surface2, in: Circle())
            }
            .buttonStyle(.plain)
            .keyboardShortcut(.cancelAction)
            .accessibilityLabel(T("关闭", "Close"))
        }
        .padding(.horizontal, 16)
        .frame(height: 52)
        .background(t.surface)
    }

    // MARK: 内容

    private var content: some View {
        VStack(alignment: .leading, spacing: 14) {
            fileStrip
            switch model.phase {
            case .loading:
                HStack(spacing: 8) {
                    Spinner()
                    Text(T("正在读取域名与权限…", "Reading domains and permissions…")).font(.system(size: 13)).foregroundStyle(t.fg2)
                    Spacer()
                }
                .padding(14)
                .lmCard(t, shadow: false)
            case .failed(let msg):
                ShareMessage(symbol: "exclamationmark.triangle", title: T("读取不到访问链接选项", "Couldn't load link options"), detail: msg, tone: .danger,
                             primary: (T("重试", "Retry"), { model.load() }))
                    .frame(height: 260)
                    .lmCard(t, shadow: false)
            case .ready:
                options
                submitBar
                if let e = model.error { errorLine(e) }
                if model.exporting {
                    if let r = model.exportResult { exportResultCard(r) }
                } else if let r = model.result {
                    resultCard(r)
                }
                if !model.info.localizedWarnings.isEmpty { warnings }
            }
        }
        .padding(compact ? 12 : 16)
        .frame(maxWidth: .infinity, alignment: .topLeading)
    }

    // MARK: 文件 + 权限标签

    private var fileStrip: some View {
        HStack(spacing: 12) {
            Group {
                if model.exporting {
                    FolderGraphic().frame(width: 34)
                } else {
                    TypeTile(FileBadge.of(name: model.name, isDir: false)).frame(width: 28, height: 34)
                }
            }
            .frame(width: 36, height: 36)
            VStack(alignment: .leading, spacing: 4) {
                Text(model.name)
                    .font(.system(size: 15, weight: .semibold))
                    .foregroundStyle(t.fg)
                    .lineLimit(1)
                    .truncationMode(.middle)
                if model.phase == .ready { permissionPill }
            }
            Spacer(minLength: 0)
        }
    }

    @ViewBuilder private var permissionPill: some View {
        HStack(spacing: 4) {
            switch model.info.isPublic {
            case .some(true): Pill(T("公共读", "Public read"), fg: t.accentInk, bg: t.accentSoft)
            case .some(false): Pill(T("私有读", "Private read"), fg: t.warn, bg: t.warnSoft)
            case .none:
                Pill(T("权限未知", "Permission unknown"), fg: t.fg2, bg: t.surface2)
                InfoBubble(model.info.unknownReason)
            }
        }
    }

    // MARK: 选项

    private var options: some View {
        VStack(alignment: .leading, spacing: 16) {
            row(T("域名", "Domain"), info: model.selectedDomain?.localizedNote ?? "") { domainPicker }
            row(T("链接类型", "Link type"), info: "") {
                VStack(alignment: .leading, spacing: 6) {
                    typeSegments
                    if !model.signableDomain {
                        hint(T("这个域名只能生成不带签名的地址", "This domain only supports unsigned links"))
                    }
                }
            }
            if model.signed {
                row(T("有效期", "Valid for"), info: model.info.maxExpiresSeconds > 0 ? ExpirySetting.limitText(model.info.maxExpiresSeconds) : "") { expiryPicker }
                checkRow(T("下载时作为附件", "Download as attachment"), on: model.download) { model.download.toggle() }
            }
            if model.exporting {
                row(T("格式", "Format"), info: "") {
                    Segmented(LinkExportFormat.allCases.map { .init($0, title: $0.title) }, selection: model.format) { model.format = $0 }
                        .frame(maxWidth: 260)
                }
                checkRow(T("包括子文件夹", "Include subfolders"), on: model.recursive) { model.recursive.toggle() }
            }
        }
        .padding(14)
        .lmCard(t, shadow: false)
    }

    private func row<C: View>(_ title: String, info: String, @ViewBuilder _ c: () -> C) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 4) {
                Text(title).font(.system(size: 13, weight: .semibold)).foregroundStyle(t.fg2)
                if !info.isEmpty { InfoBubble(info) }
            }
            c()
        }
    }

    private func checkRow(_ title: String, on: Bool, toggle: @escaping () -> Void) -> some View {
        Button(action: toggle) {
            HStack(spacing: 8) {
                CheckBox(state: on ? .on : .off)
                Text(title).font(.system(size: 14)).foregroundStyle(t.fg)
                Spacer(minLength: 0)
            }
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityAddTraits(on ? .isSelected : [])
    }

    private func hint(_ s: String) -> some View {
        HStack(alignment: .top, spacing: 5) {
            LMIcon("info.circle", size: 11).foregroundStyle(t.fg3).padding(.top, 1)
            Text(s).font(.system(size: 12)).foregroundStyle(t.fg2).fixedSize(horizontal: false, vertical: true)
        }
    }

    // 域名下拉：「类别名 · 主机」
    @ViewBuilder private var domainPicker: some View {
        let label = HStack(spacing: 8) {
            LMIcon("globe", size: 13).foregroundStyle(t.fg3)
            if let d = model.selectedDomain {
                Text(d.kindTitle).font(.system(size: 14, weight: .medium)).foregroundStyle(t.fg).lineLimit(1).layoutPriority(1)
                Text("· " + d.host).font(.system(size: 14)).foregroundStyle(t.fg2).lineLimit(1).truncationMode(.middle)
            }
            Spacer(minLength: 4)
            LMIcon("chevron.up.chevron.down", size: 11).foregroundStyle(t.fg3)
        }
        .padding(.horizontal, 10)
        .frame(height: 36)
        .background(t.surface2, in: RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous).strokeBorder(t.line))
        .contentShape(Rectangle())
        if isStatic {
            label
        } else {
            Menu {
                ForEach(model.info.domains) { d in
                    Button { model.selectDomain(d.host) } label: {
                        if d.host == model.selectedDomain?.host { Label(d.title, systemImage: "checkmark") } else { Text(d.title) }
                    }
                }
            } label: { label }
                .menuStyle(.borderlessButton)
                .menuIndicator(.hidden)
                .buttonStyle(.plain)
                .accessibilityLabel(T("域名", "Domain"))
        }
    }

    // 「带签名（限时）/ 不带签名（永久）」，不可签名的域名上「带签名」置灰
    private var typeSegments: some View {
        HStack(spacing: 2) {
            segment(T("带签名（限时）", "Signed (expires)"), on: model.signed, enabled: model.signableDomain) { model.setSigned(true) }
            segment(T("不带签名（永久）", "Unsigned (permanent)"), on: !model.signed, enabled: true) { model.setSigned(false) }
        }
        .padding(2)
        .background(t.surface2, in: RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous).strokeBorder(t.line))
    }

    private func segment(_ title: String, on: Bool, enabled: Bool, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Text(title)
                .font(.system(size: 13, weight: on ? .semibold : .regular))
                .lineLimit(1)
                .minimumScaleFactor(0.8)
                .foregroundStyle(!enabled ? t.fg3.opacity(0.6) : (on ? t.accentInk : t.fg2))
                .frame(maxWidth: .infinity)
                .frame(height: 30)
                .background {
                    if on {
                        RoundedRectangle(cornerRadius: 6, style: .continuous).fill(t.surface)
                            .shadow(color: .black.opacity(t.dark ? 0.4 : 0.08), radius: 1.5, y: 1)
                    }
                }
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .disabled(!enabled)
        .accessibilityAddTraits(on ? .isSelected : [])
    }

    // 有效期：档位胶囊 + 自定义（数字 + 单位）
    private var expiryPicker: some View {
        VStack(alignment: .leading, spacing: 10) {
            FlowChips(items: model.presets.map { Optional($0) } + [nil], selected: model.expiry.preset) { v in
                v.map(ExpirySetting.title) ?? T("自定义", "Custom")
            } onSelect: { model.selectPreset($0) }
            if model.expiry.preset == nil {
                HStack(spacing: 8) {
                    numberField
                        .frame(width: 96)
                    Segmented(ExpiryUnit.allCases.map { .init($0, title: $0.title) }, selection: model.expiry.customUnit, compact: true) { u in
                        var e = model.expiry
                        e.customUnit = u
                        model.expiry = e
                    }
                    Spacer(minLength: 0)
                }
            }
            if let e = model.expiryError {
                HStack(spacing: 5) {
                    LMIcon("exclamationmark.circle", size: 12)
                    Text(e).font(.system(size: 12))
                }
                .foregroundStyle(t.danger)
            }
        }
    }

    @ViewBuilder private var numberField: some View {
        let binding = Binding(get: { model.expiry.customValue }, set: { v in
            var e = model.expiry
            e.customValue = String(v.filter(\.isNumber).prefix(6))
            model.expiry = e
        })
        Group {
            if isStatic {
                Text(binding.wrappedValue.isEmpty ? " " : binding.wrappedValue).font(.system(size: 14).monospacedDigit()).foregroundStyle(t.fg)
                    .frame(maxWidth: .infinity, alignment: .leading)
            } else {
                TextField(T("数字", "Number"), text: binding)
                    .font(.system(size: 14).monospacedDigit())
                    .textFieldStyle(.plain)
                    #if os(iOS)
                    .keyboardType(.numberPad)
                    #endif
            }
        }
        .padding(.horizontal, 10)
        .frame(height: 30)
        .background(t.surface2, in: RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous)
            .strokeBorder(model.expiryError != nil ? t.danger : t.line))
    }

    // MARK: 生成 / 导出按钮

    private var submitBar: some View {
        HStack {
            Spacer()
            Button { model.exporting ? model.export() : model.generate() } label: {
                HStack(spacing: 6) {
                    Text(model.exporting ? (model.working ? T("正在导出…", "Exporting…") : T("导出", "Export"))
                                         : (model.working ? T("正在生成…", "Creating…") : T("生成", "Create")))
                        .font(.system(size: 14, weight: .semibold))
                }
                .foregroundStyle(.white)
                .padding(.horizontal, 20)
                .frame(height: 36)
                .frame(minWidth: compact ? nil : 120)
                .frame(maxWidth: compact ? .infinity : nil)
                .background(model.canSubmit ? t.accent : t.accent.opacity(0.45), in: RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous))
            }
            .buttonStyle(.plain)
            .disabled(!model.canSubmit)
            .keyboardShortcut(.defaultAction)
        }
    }

    private func errorLine(_ e: String) -> some View {
        HStack(alignment: .top, spacing: 8) {
            LMIcon("exclamationmark.triangle", size: 13).foregroundStyle(t.danger).padding(.top, 1)
            Text(e).font(.system(size: 13)).foregroundStyle(t.fg).fixedSize(horizontal: false, vertical: true)
            Spacer(minLength: 0)
        }
        .padding(12)
        .background(t.danger.opacity(t.dark ? 0.16 : 0.08), in: RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous))
    }

    private func warnBox(_ s: String) -> some View {
        HStack(alignment: .top, spacing: 8) {
            LMIcon("exclamationmark.triangle", size: 13).foregroundStyle(t.warn).padding(.top, 1)
            Text(s).font(.system(size: 13)).foregroundStyle(t.fg).fixedSize(horizontal: false, vertical: true)
            Spacer(minLength: 0)
        }
        .padding(12)
        .background(t.warnSoft, in: RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous))
    }

    // MARK: 结果

    private func resultCard(_ r: PublicLinkResult) -> some View {
        VStack(alignment: .leading, spacing: 12) {
            if r.unsignedPrivate {
                warnBox(T("这个文件是私有读，不带签名的地址别人打不开", "This file is private. Others can't open an unsigned link."))
            }
            HStack(alignment: .top, spacing: 14) {
                VStack(alignment: .leading, spacing: 10) {
                    urlBox(r.url)
                    Text(r.expires.map(PublicLinkDialogModel.expiresText) ?? T("永久有效", "Never expires"))
                        .font(.system(size: 12).monospacedDigit())
                        .foregroundStyle(t.fg2)
                    HStack(spacing: 8) {
                        actionButton("doc.on.doc", T("复制", "Copy"), primary: true) { actions.copy(r.url) }
                        if let share = actions.share {
                            actionButton("square.and.arrow.up", T("分享到…", "Share…"), primary: false) { share(r.url) }
                        }
                        Spacer(minLength: 0)
                    }
                }
                if !compact { QRCodeView(text: r.url).frame(width: 132, height: 132) }
            }
            if compact {
                HStack { Spacer(); QRCodeView(text: r.url).frame(width: 156, height: 156); Spacer() }
            }
        }
        .padding(14)
        .lmCard(t, shadow: false)
    }

    @ViewBuilder private func urlBox(_ url: String) -> some View {
        Text(url)
            .font(.system(size: 12.5, design: .monospaced))
            .foregroundStyle(t.fg)
            .lineLimit(5)
            .truncationMode(.middle)
            .textSelection(.enabled)
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(10)
            .background(t.surface2, in: RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous))
            .overlay(RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous).strokeBorder(t.line))
            .accessibilityLabel(T("地址", "Address"))
    }

    private func exportResultCard(_ r: LinkExportResult) -> some View {
        VStack(alignment: .leading, spacing: 12) {
            if r.truncated { warnBox(PublicLinkDialogModel.truncatedText(r.count)) }
            HStack(spacing: 12) {
                TypeTile(FileBadge.of(name: r.file.lastPathComponent, isDir: false)).frame(width: 26, height: 32)
                VStack(alignment: .leading, spacing: 3) {
                    Text(r.file.lastPathComponent).font(.system(size: 14, weight: .semibold)).foregroundStyle(t.fg).lineLimit(1).truncationMode(.middle)
                    Text(T("共 \(r.count) 个地址", r.count == 1 ? "1 link" : "\(r.count) links")).font(.system(size: 12)).foregroundStyle(t.fg2)
                }
                Spacer(minLength: 0)
            }
            HStack(spacing: 8) {
                actionButton("square.and.arrow.up", T("分享…", "Share…"), primary: true) { actions.shareFile(r.file) }
                actionButton("folder", T("存储到「文件」", "Save to Files"), primary: false) { actions.saveFile(r.file) }
                Spacer(minLength: 0)
            }
        }
        .padding(14)
        .lmCard(t, shadow: false)
    }

    private func actionButton(_ symbol: String, _ title: String, primary: Bool, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            HStack(spacing: 6) {
                LMIcon(symbol, size: 13)
                Text(title).font(.system(size: 13, weight: .semibold)).lineLimit(1)
            }
            .foregroundStyle(primary ? t.accentInk : t.fg)
            .padding(.horizontal, 12)
            .frame(height: 32)
            .background(primary ? t.accentSoft : t.surface2, in: RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous))
            .overlay(RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous).strokeBorder(primary ? .clear : t.line))
        }
        .buttonStyle(.plain)
    }

    private var warnings: some View {
        VStack(alignment: .leading, spacing: 4) {
            ForEach(Array(model.info.localizedWarnings.enumerated()), id: \.offset) { _, w in
                HStack(alignment: .top, spacing: 5) {
                    Text("·").font(.system(size: 11)).foregroundStyle(t.fg3)
                    Text(w).font(.system(size: 11)).foregroundStyle(t.fg3).fixedSize(horizontal: false, vertical: true)
                }
            }
        }
        .padding(.horizontal, 4)
    }
}

/// 可换行的选项胶囊（有效期档位）。
struct FlowChips<V: Hashable>: View {
    let items: [V]
    let selected: V
    let title: (V) -> String
    let onSelect: (V) -> Void
    @Environment(\.lmTheme) private var t

    var body: some View {
        WrapLayout(spacing: 6) {
            ForEach(items, id: \.self) { v in
                let on = v == selected
                Button { onSelect(v) } label: {
                    Text(title(v))
                        .font(.system(size: 13, weight: on ? .semibold : .regular))
                        .foregroundStyle(on ? t.accentInk : t.fg2)
                        .padding(.horizontal, 11)
                        .frame(height: 28)
                        .background(on ? t.accentSoft : t.surface2, in: Capsule())
                        .overlay(Capsule().strokeBorder(on ? t.accent : t.line, lineWidth: on ? 1.2 : 1))
                }
                .buttonStyle(.plain)
                .accessibilityAddTraits(on ? .isSelected : [])
            }
        }
    }
}

/// 简单的换行布局。
struct WrapLayout: Layout {
    var spacing: CGFloat = 6

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        let maxW = proposal.width ?? .infinity
        var x: CGFloat = 0, y: CGFloat = 0, rowH: CGFloat = 0, width: CGFloat = 0
        for s in subviews {
            let sz = s.sizeThatFits(.unspecified)
            if x > 0 && x + sz.width > maxW { x = 0; y += rowH + spacing; rowH = 0 }
            x += sz.width + spacing
            rowH = max(rowH, sz.height)
            width = max(width, x - spacing)
        }
        return CGSize(width: proposal.width ?? width, height: y + rowH)
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        var x = bounds.minX, y = bounds.minY, rowH: CGFloat = 0
        for s in subviews {
            let sz = s.sizeThatFits(.unspecified)
            if x > bounds.minX && x + sz.width > bounds.maxX { x = bounds.minX; y += rowH + spacing; rowH = 0 }
            s.place(at: CGPoint(x: x, y: y), proposal: ProposedViewSize(sz))
            x += sz.width + spacing
            rowH = max(rowH, sz.height)
        }
    }
}

/// 「i」说明气泡（离屏渲染时只画图标）。
public struct InfoBubble: View {
    let text: String
    @State private var shown = false
    @Environment(\.lmTheme) private var t
    @Environment(\.lmStatic) private var isStatic

    public init(_ text: String) { self.text = text }

    public var body: some View {
        if !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            Button { shown = true } label: {
                LMIcon("info.circle", size: 13).foregroundStyle(t.fg3).frame(width: 22, height: 22).contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityLabel(T("说明", "Info"))
            .popover(isPresented: $shown) {
                Text(text)
                    .font(.system(size: 14))
                    .foregroundStyle(t.fg)
                    .multilineTextAlignment(.leading)
                    .frame(width: 280, alignment: .leading)
                    .fixedSize(horizontal: false, vertical: true)
                    .padding(16)
                    .modifier(CompactPopover())
            }
        }
    }
}

private struct CompactPopover: ViewModifier {
    func body(content: Content) -> some View {
        #if os(iOS)
        if #available(iOS 16.4, *) { content.presentationCompactAdaptation(.popover) } else { content }
        #else
        content
        #endif
    }
}

/// 二维码（白底，深浅色下都能扫）。
public struct QRCodeView: View {
    let text: String
    public init(text: String) { self.text = text }

    public var body: some View {
        Group {
            if let img = QRCode.image(text) {
                Image(decorative: img, scale: 1).interpolation(.none).resizable().aspectRatio(1, contentMode: .fit)
            } else {
                Color.clear
            }
        }
        .padding(8)
        .background(Color.white, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: 8, style: .continuous).strokeBorder(Color.black.opacity(0.08)))
        .accessibilityLabel(T("二维码", "QR code"))
    }
}

public enum QRCode {
    public static func image(_ text: String) -> CGImage? {
        let f = CIFilter.qrCodeGenerator()
        f.message = Data(text.utf8)
        f.correctionLevel = "M"
        guard let out = f.outputImage else { return nil }
        let scaled = out.transformed(by: CGAffineTransform(scaleX: 8, y: 8))
        return CIContext(options: [.useSoftwareRenderer: false]).createCGImage(scaled, from: scaled.extent)
    }
}

// MARK: - 我的分享

public struct MySharesActions {
    public var copy: (ShareItem) -> Void = { _ in }
    /// 点了「取消分享」（宿主弹确认框）。
    public var cancel: (ShareItem) -> Void = { _ in }
    public var retry: () -> Void = {}
    public init() {}
}

public struct MySharesView: View {
    @ObservedObject var model: MySharesModel
    let actions: MySharesActions
    let compact: Bool
    @Environment(\.lmTheme) private var t
    @Environment(\.lmStatic) private var isStatic

    public init(model: MySharesModel, actions: MySharesActions, compact: Bool = false) {
        self.model = model
        self.actions = actions
        self.compact = compact
    }

    public var body: some View {
        Group {
            if isStatic {
                content.frame(maxHeight: .infinity, alignment: .top).clipped()
            } else {
                ScrollView { content }
            }
        }
        .background(t.win)
    }

    private var content: some View {
        VStack(alignment: .leading, spacing: 12) {
            if !model.errors.isEmpty { errorBanner }
            if let f = model.failure, model.items.isEmpty {
                ShareMessage(symbol: "exclamationmark.triangle", title: T("读取不到分享列表", "Couldn't load shares"), detail: f, tone: .danger,
                             primary: (T("重试", "Retry"), actions.retry))
                    .frame(height: 320)
            } else if !model.loaded {
                VStack(spacing: 0) { ForEach(0..<5, id: \.self) { i in skeletonRow(i) } }
                    .lmCard(t, shadow: false)
            } else if model.items.isEmpty {
                ShareMessage(symbol: "link", title: T("还没有分享", "No shares yet"),
                             detail: T("在网盘的文件上选「分享链接…」创建分享，会显示在这里。", "Shares you create with “Share Link…” on cloud drive files appear here."))
                    .frame(height: 320)
            } else {
                VStack(spacing: 0) {
                    ForEach(Array(model.items.enumerated()), id: \.element.id) { i, item in
                        if i > 0 { Rectangle().fill(t.line).frame(height: 1).padding(.leading, 56) }
                        row(item)
                    }
                }
                .lmCard(t, shadow: false)
            }
        }
        .padding(compact ? 12 : 16)
        .frame(maxWidth: .infinity, alignment: .topLeading)
    }

    private var errorBanner: some View {
        HStack(alignment: .top, spacing: 8) {
            LMIcon("exclamationmark.triangle", size: 13).foregroundStyle(t.warn).padding(.top, 1)
            VStack(alignment: .leading, spacing: 3) {
                Text(T("部分存储没能列出分享", "Some storage couldn't list shares")).font(.system(size: 13, weight: .semibold)).foregroundStyle(t.fg)
                ForEach(model.errors) { e in
                    Text(e.text).font(.system(size: 12)).foregroundStyle(t.fg2).fixedSize(horizontal: false, vertical: true)
                }
            }
            Spacer(minLength: 0)
        }
        .padding(12)
        .background(t.warnSoft, in: RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous))
    }

    private func row(_ item: ShareItem) -> some View {
        let busy = model.cancelling.contains(item.id)
        return HStack(alignment: .center, spacing: 12) {
            LMIcon("link", size: 14)
                .foregroundStyle(item.expired ? t.fg3 : t.accentInk)
                .frame(width: 32, height: 32)
                .background(item.expired ? t.surface2 : t.accentSoft, in: RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous))
            VStack(alignment: .leading, spacing: 4) {
                HStack(spacing: 6) {
                    Text(item.name)
                        .font(.system(size: 14, weight: .semibold))
                        .foregroundStyle(t.fg)
                        .lineLimit(1)
                        .truncationMode(.middle)
                    Pill(item.storage, fg: t.fg2, bg: t.surface2)
                }
                metaLine(item)
            }
            Spacer(minLength: 4)
            if busy {
                Spinner().frame(width: 32, height: 32)
            } else {
                rowButton("doc.on.doc", T("复制链接", "Copy Link")) { actions.copy(item) }
                rowButton("xmark.circle", T("取消分享", "Cancel Share"), danger: true) { actions.cancel(item) }
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 10)
        .contentShape(Rectangle())
        .contextMenu {
            Button { actions.copy(item) } label: { Label(T("复制链接", "Copy Link"), systemImage: "doc.on.doc") }
            Button(role: .destructive) { actions.cancel(item) } label: { Label(T("取消分享", "Cancel Share"), systemImage: "xmark.circle") }
        }
    }

    @ViewBuilder private func metaLine(_ item: ShareItem) -> some View {
        // 手机上日期用短写法，分两行（过期时间一行，创建时间 + 提取码一行）
        let fmt: (Date) -> String = { compact ? ShareFormat.date($0) : Fmt.date($0) }
        let created = item.created.map { d in T("\(fmt(d)) 创建", "Created \(fmt(d))") }
        let expires: String = {
            guard let e = item.expires else { return T("永久有效", "Never expires") }
            return item.expired ? T("已过期", "Expired") : T("\(fmt(e)) 过期", "Expires \(fmt(e))")
        }()
        let expiresText = Text(expires).foregroundStyle(item.expired ? t.danger : t.fg2)
        let code = HStack(spacing: 3) {
            LMIcon("key", size: 10)
            Text(T("提取码 ", "Code ") + item.password).font(.system(size: 12, design: .monospaced))
        }
        .foregroundStyle(t.fg2)
        if compact {
            VStack(alignment: .leading, spacing: 2) {
                expiresText.font(.system(size: 12).monospacedDigit()).lineLimit(1)
                HStack(spacing: 8) {
                    if let created { Text(created).font(.system(size: 12).monospacedDigit()).foregroundStyle(t.fg2).lineLimit(1) }
                    if !item.password.isEmpty { code }
                }
            }
        } else {
            HStack(spacing: 8) {
                HStack(spacing: 0) {
                    if let created { Text(created + " · ").foregroundStyle(t.fg2) }
                    expiresText
                }
                .font(.system(size: 12).monospacedDigit())
                .lineLimit(1)
                if !item.password.isEmpty { code }
            }
        }
    }

    private func rowButton(_ symbol: String, _ label: String, danger: Bool = false, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            LMIcon(symbol, size: 14)
                .foregroundStyle(danger ? t.danger : t.fg2)
                .frame(width: 32, height: 32)
                .background(t.surface2, in: RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous))
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityLabel(label)
    }

    private func skeletonRow(_ i: Int) -> some View {
        HStack(spacing: 12) {
            RoundedRectangle(cornerRadius: 8).fill(t.surface2).frame(width: 32, height: 32)
            VStack(alignment: .leading, spacing: 6) {
                RoundedRectangle(cornerRadius: 4).fill(t.surface2).frame(width: CGFloat([180, 140, 220, 160, 120][i]), height: 11)
                RoundedRectangle(cornerRadius: 4).fill(t.surface2).frame(width: 120, height: 9)
            }
            Spacer()
        }
        .padding(.horizontal, 12)
        .frame(height: 58)
    }
}
