import LemuniDriveKit
import SwiftUI

// 「打开分享链接」对话框（docs/spec.md §8.4「界面」，docs/design.md 的令牌与组件）。
// 纯 SwiftUI：App 里作为 sheet / 全屏 sheet 弹出，离屏自测（lemuni-ios-selftest）画的也是这一个视图。
// 所有状态（加载、需要提取码、已失效、需要人工验证、不支持、没有同网盘存储）都在对话框内显示，不弹二级对话框。

/// 对话框要由宿主完成的动作（选目录、添加存储、在浏览器打开、转存后跳到传输）。
public struct ShareDialogActions {
    public var close: () -> Void = {}
    public var pickTarget: () -> Void = {}
    /// 添加某个网盘的存储（参数为驱动 ID）。
    public var addStorage: (String) -> Void = { _ in }
    public var openInBrowser: (String) -> Void = { _ in }
    /// 转存任务已创建（参数为任务）。
    public var saved: (JSON) -> Void = { _ in }
    public init() {}
}

public struct ShareDialogView<Paste: View>: View {
    @ObservedObject var model: ShareDialogModel
    let actions: ShareDialogActions
    let compact: Bool
    let paste: Paste
    @Environment(\.lmTheme) private var t
    @Environment(\.lmStatic) private var isStatic

    /// paste：「从剪贴板粘贴」按钮（App 里是系统 PasteButton，避免弹「允许粘贴」）。
    public init(model: ShareDialogModel, actions: ShareDialogActions, compact: Bool = false, @ViewBuilder paste: () -> Paste) {
        self.model = model
        self.actions = actions
        self.compact = compact
        self.paste = paste()
    }

    public var body: some View {
        VStack(spacing: 0) {
            header
            Rectangle().fill(t.line).frame(height: 1)
            VStack(spacing: 12) {
                linkCard
                if showsShareStrip { shareStrip }
                middle
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .lmCard(t, shadow: false)
            }
            .padding(compact ? 12 : 16)
            .frame(maxHeight: .infinity)
            if model.phase == .ready {
                Rectangle().fill(t.line).frame(height: 1)
                footer
            }
        }
        .background(t.win)
    }

    // MARK: 顶栏

    private var header: some View {
        HStack(spacing: 8) {
            Text(T("打开分享链接", "Open Share Link"))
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

    // MARK: 链接与提取码

    private var linkCard: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack(alignment: .top, spacing: 8) {
                field(text: $model.text, prompt: T("粘贴分享链接，或包含链接和提取码的整段文字", "Paste a share link, or text containing the link and its code"),
                      symbol: "link", multiline: true) { model.textChanged() }
                paste
            }
            HStack(spacing: 8) {
                field(text: $model.password, prompt: T("提取码（没有可不填）", "Access code (if any)"), symbol: "key", multiline: false,
                      highlight: isPasswordPhase) { }
                    .frame(maxWidth: compact ? .infinity : 260)
                if !model.autoPassword.isEmpty && model.password == model.autoPassword {
                    Pill(T("已从文字中识别", "Detected"), fg: t.accentInk, bg: t.accentSoft)
                }
                if !compact { Spacer(minLength: 0) }
                Button(action: model.reopen) {
                    Text(model.phase == .ready ? T("重新打开", "Reopen") : T("打开", "Open"))
                        .font(.system(size: 13, weight: .semibold))
                        .foregroundStyle(isPasswordPhase ? .white : t.fg)
                        .padding(.horizontal, 14)
                        .frame(height: 34)
                        .background(isPasswordPhase ? t.accent : t.surface2, in: RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous))
                        .overlay(RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous).strokeBorder(isPasswordPhase ? .clear : t.line))
                }
                .buttonStyle(.plain)
                .disabled(model.text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || busy)
            }
            if model.links.count > 1 { linkPicker }
        }
        .padding(12)
        .lmCard(t, shadow: false)
    }

    private var isPasswordPhase: Bool { if case .needsPassword = model.phase { return true }; return false }
    private var busy: Bool { model.phase == .opening || model.phase == .parsing }

    /// 文字里有多个链接时：切换要打开哪一个。
    private var linkPicker: some View {
        HStack(spacing: 6) {
            Text(T("文字里有 \(model.links.count) 个链接", "\(model.links.count) links found"))
                .font(.system(size: 12)).foregroundStyle(t.fg2)
            ForEach(Array(model.links.enumerated()), id: \.offset) { i, l in
                let on = i == model.linkIndex
                Button { model.selectLink(i) } label: {
                    Text("\(i + 1). \(l.providerName.isEmpty ? l.provider : l.providerName)")
                        .font(.system(size: 12, weight: on ? .semibold : .regular))
                        .foregroundStyle(on ? t.accentInk : (l.supported ? t.fg2 : t.fg3))
                        .padding(.horizontal, 8)
                        .frame(height: 24)
                        .background(on ? t.accentSoft : t.surface2, in: Capsule())
                }
                .buttonStyle(.plain)
            }
            Spacer(minLength: 0)
        }
    }

    @ViewBuilder
    private func field(text: Binding<String>, prompt: String, symbol: String, multiline: Bool, highlight: Bool = false,
                       onChange: @escaping () -> Void) -> some View {
        HStack(alignment: multiline ? .top : .center, spacing: 8) {
            LMIcon(symbol, size: 13).foregroundStyle(t.fg3).padding(.top, multiline ? 2 : 0)
            if isStatic {
                Text(text.wrappedValue.isEmpty ? prompt : text.wrappedValue)
                    .font(.system(size: 14))
                    .foregroundStyle(text.wrappedValue.isEmpty ? t.fg3 : t.fg)
                    .lineLimit(multiline ? 2 : 1)
                    .truncationMode(.middle)
                    .frame(maxWidth: .infinity, alignment: .leading)
            } else {
                Group {
                    if multiline {
                        TextField(prompt, text: text, axis: .vertical).lineLimit(1...3)
                    } else {
                        TextField(prompt, text: text)
                    }
                }
                .font(.system(size: 14))
                .textFieldStyle(.plain)
                .autocorrectionDisabled()
                #if os(iOS)
                .textInputAutocapitalization(.never)
                .keyboardType(multiline ? .default : .asciiCapable)
                #endif
                .onChange(of: text.wrappedValue) { _ in onChange() }
                .onSubmit { model.reopen() }
            }
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 8)
        .frame(minHeight: 34)
        .background(t.surface2, in: RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous)
            .strokeBorder(highlight ? t.accent : t.line, lineWidth: highlight ? 1.5 : 1))
    }

    // MARK: 分享信息

    private var showsShareStrip: Bool {
        switch model.phase {
        case .ready, .opening, .needsPassword, .unavailable, .verification, .noStorage, .unsupported: return !model.providerName.isEmpty || !model.provider.isEmpty
        default: return false
        }
    }

    private var shareStrip: some View {
        HStack(spacing: 12) {
            BrandTile(driver: model.provider, name: model.providerName, size: 36)
            VStack(alignment: .leading, spacing: 3) {
                HStack(spacing: 6) {
                    Text(model.info.title.isEmpty ? model.providerName : model.info.title)
                        .font(.system(size: 15, weight: .semibold))
                        .foregroundStyle(t.fg)
                        .lineLimit(1)
                        .truncationMode(.middle)
                    if model.phase == .ready && !model.info.title.isEmpty {
                        Pill(model.providerName, fg: t.fg2, bg: t.surface2)
                    }
                }
                Text(metaLine)
                    .font(.system(size: 12))
                    .foregroundStyle(t.fg2)
                    .lineLimit(compact ? 2 : 1)
            }
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 4)
    }

    private var metaLine: String {
        var parts: [String] = []
        if model.phase != .ready {
            parts.append(model.linkURL.isEmpty ? (model.currentLink?.url ?? "") : model.linkURL)
            return parts.filter { !$0.isEmpty }.joined(separator: " · ")
        }
        let i = model.info
        if !i.owner.isEmpty { parts.append(T("分享者 \(i.owner)", "Shared by \(i.owner)")) }
        if let c = i.created { parts.append(T("\(ShareFormat.date(c)) 分享", "Shared \(ShareFormat.date(c))")) }
        if let e = i.expires {
            parts.append(e < Date() ? T("已过期", "Expired") : T("\(ShareFormat.date(e)) 到期", "Expires \(ShareFormat.date(e))"))
        }
        if i.fileCount >= 0 { parts.append(T("\(i.fileCount) 个文件", "\(i.fileCount) files")) }
        if i.totalSize >= 0 { parts.append(Fmt.bytes(i.totalSize)) }
        if !model.openedVia.isEmpty {
            parts.append(model.openedVia == "anonymous" ? T("未登录打开", "Opened without sign-in")
                                                        : T("经「\(model.openedVia)」打开", "Opened via “\(model.openedVia)”"))
        }
        return parts.joined(separator: " · ")
    }

    // MARK: 中间：目录树或状态

    @ViewBuilder private var middle: some View {
        switch model.phase {
        case .empty:
            ShareMessage(symbol: "link", title: T("粘贴别人分享给你的网盘链接", "Paste a link someone shared with you"),
                         detail: T("支持百度网盘、阿里云盘、夸克、UC 网盘、115、123 云盘、天翼云盘；文字里的提取码会自动识别。",
                                   "Baidu, Aliyun Drive, Quark, UC, 115, 123 Pan and Tianyi Cloud links are supported. Access codes in the text are detected automatically."))
        case .notLink:
            ShareMessage(symbol: "questionmark.circle", title: T("没有识别出分享链接", "No share link found"),
                         detail: T("请粘贴完整的分享地址，例如 pan.baidu.com/s/… 或 www.alipan.com/s/…", "Paste the full share address, such as pan.baidu.com/s/… or www.alipan.com/s/…"))
        case .parsing, .opening:
            loadingView
        case .unsupported(let name):
            ShareMessage(symbol: "nosign", title: T("暂不支持「\(name)」的分享链接", "“\(name)” share links aren't supported yet"),
                         detail: T("目前支持百度网盘、阿里云盘、夸克、UC 网盘、115、123 云盘、天翼云盘。", "Supported now: Baidu, Aliyun Drive, Quark, UC, 115, 123 Pan and Tianyi Cloud."))
        case .needsPassword(let wrong, let message):
            ShareMessage(symbol: "lock", title: wrong ? T("提取码不正确", "Wrong access code") : T("需要提取码", "Access code required"),
                         detail: message.isEmpty ? T("在上面填写提取码后点「打开」。", "Enter the access code above, then tap Open.") : message,
                         tone: wrong ? .danger : .normal)
        case .unavailable(let message):
            ShareMessage(symbol: "link.badge.plus", title: T("分享已失效", "This share is no longer available"),
                         detail: message.isEmpty ? T("分享可能已过期、被取消或被删除。", "It may have expired, been cancelled or removed.") : message,
                         tone: .danger)
        case .verification(let message, let url):
            ShareMessage(symbol: "hand.raised", title: T("网盘要求人工验证", "The service asks for verification"),
                         detail: (message.isEmpty ? "" : message + "\n") + T("请在浏览器里打开链接完成验证，再回来点「重试」。LemuniDrive 不会绕过验证。",
                                                                             "Open the link in a browser and complete the check, then come back and tap Retry. LemuniDrive never bypasses verification."),
                         tone: .warn,
                         primary: (T("在浏览器打开", "Open in Browser"), { actions.openInBrowser(url) }),
                         secondary: (T("重试", "Retry"), model.reopen))
        case .noStorage(let provider, let name, let message):
            ShareMessage(symbol: "externaldrive.badge.plus", title: T("需要一个已登录的「\(name)」存储", "Add a signed-in “\(name)” storage"),
                         detail: message.isEmpty ? T("这个网盘的分享要用你自己的账号打开。添加后回到这里点「重试」。", "Shares on this service open with your own account. Add one, then tap Retry.") : message,
                         tone: .warn,
                         primary: (T("添加\(name)存储", "Add \(name)"), { actions.addStorage(provider) }),
                         secondary: (T("重试", "Retry"), model.reopen))
        case .failed(let message):
            ShareMessage(symbol: "exclamationmark.triangle", title: T("打不开这个分享", "Couldn't open this share"), detail: message, tone: .danger,
                         primary: (T("重试", "Retry"), model.reopen))
        case .ready:
            treeView
        }
    }

    private var loadingView: some View {
        VStack(spacing: 0) {
            HStack(spacing: 8) {
                Spinner()
                Text(model.phase == .parsing ? T("正在识别链接…", "Reading the link…") : T("正在打开分享…", "Opening the share…"))
                    .font(.system(size: 13)).foregroundStyle(t.fg2)
                Spacer()
            }
            .padding(.horizontal, 14)
            .frame(height: 40)
            Rectangle().fill(t.line).frame(height: 1)
            VStack(spacing: 0) {
                ForEach(0..<6, id: \.self) { i in
                    HStack(spacing: 10) {
                        RoundedRectangle(cornerRadius: 4).fill(t.surface2).frame(width: 16, height: 16)
                        RoundedRectangle(cornerRadius: 4).fill(t.surface2).frame(width: 20, height: 20)
                        RoundedRectangle(cornerRadius: 4).fill(t.surface2).frame(width: CGFloat([180, 240, 140, 210, 160, 120][i]), height: 10)
                        Spacer()
                        RoundedRectangle(cornerRadius: 4).fill(t.surface2).frame(width: 48, height: 10)
                    }
                    .padding(.horizontal, 14)
                    .frame(height: 38)
                }
            }
            Spacer(minLength: 0)
        }
    }

    // MARK: 目录树

    private var treeView: some View {
        VStack(spacing: 0) {
            treeToolbar
            Rectangle().fill(t.line).frame(height: 1)
            if model.tree.rows.isEmpty {
                ShareMessage(symbol: "folder", title: T("分享里没有文件", "This share is empty"), detail: nil)
            } else if isStatic {
                // 离屏渲染：不用滚动容器，行放在不参与布局的叠层里，超出部分裁掉
                Color.clear
                    .overlay(alignment: .top) { VStack(spacing: 0) { ForEach(model.tree.rows) { rowView($0) } } }
                    .clipped()
            } else {
                ScrollView {
                    LazyVStack(spacing: 0) { ForEach(model.tree.rows) { rowView($0) } }
                }
            }
        }
    }

    private var treeToolbar: some View {
        let s = model.summary
        let state: CheckState = model.tree.allSelected ? .on : (model.tree.selection.isEmpty ? .off : .mixed)
        return HStack(spacing: 10) {
            Button { model.selectAll(state != .on) } label: {
                HStack(spacing: 8) {
                    CheckBox(state: state)
                    Text(T("全选", "Select All")).font(.system(size: 13, weight: .medium)).foregroundStyle(t.fg)
                }
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            Spacer(minLength: 8)
            Text(ShareFormat.summary(s, empty: model.tree.selection.isEmpty))
                .font(.system(size: 12).monospacedDigit())
                .foregroundStyle(model.tree.selection.isEmpty ? t.fg3 : t.accentInk)
                .lineLimit(1)
        }
        .padding(.horizontal, 14)
        .frame(height: 40)
    }

    @ViewBuilder private func rowView(_ row: ShareTree.Row) -> some View {
        switch row {
        case .node(let n, let depth):
            nodeRow(n, depth: depth)
        case .more(let dir, let depth):
            Button { model.loadMore(dir) } label: {
                HStack(spacing: 6) {
                    LMIcon("ellipsis.circle", size: 13)
                    Text(T("加载更多", "Load More")).font(.system(size: 13, weight: .medium))
                    Spacer()
                }
                .foregroundStyle(t.accentInk)
                .padding(.leading, indent(depth) + 40)
                .frame(height: 34)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
        case .loading(_, let depth):
            HStack(spacing: 8) {
                Spinner()
                Text(T("正在读取…", "Loading…")).font(.system(size: 12)).foregroundStyle(t.fg2)
                Spacer()
            }
            .padding(.leading, indent(depth) + 40)
            .frame(height: 34)
        case .failed(let dir, let message, let depth):
            HStack(spacing: 8) {
                LMIcon("exclamationmark.triangle", size: 12).foregroundStyle(t.danger)
                Text(message).font(.system(size: 12)).foregroundStyle(t.danger).lineLimit(1)
                Button(T("重试", "Retry")) { model.retry(dir) }
                    .font(.system(size: 12, weight: .semibold)).buttonStyle(.plain).foregroundStyle(t.accentInk)
                Spacer()
            }
            .padding(.leading, indent(depth) + 40)
            .frame(height: 34)
        case .empty(_, let depth):
            Text(T("空文件夹", "Empty folder")).font(.system(size: 12)).foregroundStyle(t.fg3)
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(.leading, indent(depth) + 40)
                .frame(height: 30)
        }
    }

    private func indent(_ depth: Int) -> CGFloat { CGFloat(depth) * (compact ? 16 : 20) }

    private func nodeRow(_ n: ShareNode, depth: Int) -> some View {
        let state = model.tree.state(n.path)
        let open = model.tree.expanded.contains(n.path)
        return HStack(spacing: 8) {
            // 展开箭头（文件占位）
            Button { if n.isDir { model.toggleExpand(n.path) } } label: {
                LMIcon("chevron.right", size: 11)
                    .foregroundStyle(n.isDir ? t.fg2 : .clear)
                    .rotationEffect(.degrees(open ? 90 : 0))
                    .frame(width: 20, height: 34)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .disabled(!n.isDir)
            .accessibilityLabel(open ? T("收起", "Collapse") : T("展开", "Expand"))
            Button { model.toggle(n.path) } label: { CheckBox(state: state).frame(width: 22, height: 34).contentShape(Rectangle()) }
                .buttonStyle(.plain)
                .accessibilityLabel(n.name)
                .accessibilityValue(state == .on ? T("已选", "Selected") : (state == .mixed ? T("部分选中", "Partly selected") : T("未选", "Not selected")))
            Group {
                if n.isDir {
                    FolderGraphic().frame(width: 20)
                } else {
                    TypeTile(FileBadge.of(name: n.name, isDir: false)).frame(height: 22)
                }
            }
            .frame(width: 24)
            Text(n.name)
                .font(.system(size: 13))
                .foregroundStyle(t.fg)
                .lineLimit(1)
                .truncationMode(.middle)
            Spacer(minLength: 8)
            if !n.isDir {
                Text(Fmt.bytes(n.size)).font(.system(size: 12).monospacedDigit()).foregroundStyle(t.fg2).lineLimit(1)
            }
            if !compact, let m = n.modified {
                Text(ShareFormat.date(m)).font(.system(size: 12).monospacedDigit()).foregroundStyle(t.fg3)
                    .frame(width: 88, alignment: .trailing).lineLimit(1)
            }
        }
        .padding(.leading, 6 + indent(depth))
        .padding(.trailing, 14)
        .frame(height: 36)
        .background(state == .on ? t.accentSoft.opacity(0.6) : .clear, in: RoundedRectangle(cornerRadius: 6, style: .continuous))
        .padding(.horizontal, 4)
        .contentShape(Rectangle())
        .onTapGesture { if n.isDir { model.toggleExpand(n.path) } else { model.toggle(n.path) } }
    }

    // MARK: 底部：目标、中转、冲突、转存

    private var footer: some View {
        VStack(alignment: .leading, spacing: 10) {
            if model.readOnlyBrowse {
                notice(symbol: "externaldrive.badge.plus",
                       text: T("当前是未登录打开，只能查看。添加一个已登录的「\(model.providerName)」存储后就能转存。",
                               "Opened without sign-in, so you can only browse. Add a signed-in “\(model.providerName)” storage to save files."),
                       action: (T("添加存储", "Add Storage"), { actions.addStorage(model.provider) }))
            } else {
                targetRow
                if model.crossDrive { relayNotice }
            }
            HStack(spacing: 10) {
                if !compact {
                    Text(T("同名时", "If a name exists")).font(.system(size: 12)).foregroundStyle(t.fg2)
                }
                Segmented([.init("rename", title: T("保留两者", "Keep Both")), .init("skip", title: T("跳过", "Skip")),
                           .init("overwrite", title: T("替换", "Replace"))],
                          selection: model.conflict, compact: true) { model.conflict = $0 }
                Spacer(minLength: 0)
                if !compact { buttons }
            }
            if let e = model.saveError {
                HStack(spacing: 6) {
                    LMIcon("exclamationmark.circle", size: 12)
                    Text(e).font(.system(size: 12)).lineLimit(2)
                }
                .foregroundStyle(t.danger)
            }
            if compact { buttons }
        }
        .padding(compact ? 12 : 16)
        .background(t.surface)
    }

    private var buttons: some View {
        HStack(spacing: 8) {
            if compact { Spacer(minLength: 0) }
            Button(action: actions.close) {
                Text(T("取消", "Cancel")).font(.system(size: 14, weight: .medium)).foregroundStyle(t.fg)
                    .padding(.horizontal, 16).frame(height: 36)
                    .frame(maxWidth: compact ? .infinity : nil)
                    .background(t.surface2, in: RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous))
                    .overlay(RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous).strokeBorder(t.line))
            }
            .buttonStyle(.plain)
            Button {
                Task { if let task = await model.save() { actions.saved(task) } }
            } label: {
                HStack(spacing: 6) {
                    if model.saving { Spinner() }
                    Text(saveTitle).font(.system(size: 14, weight: .semibold))
                }
                .foregroundStyle(.white)
                .padding(.horizontal, 18).frame(height: 36)
                .frame(maxWidth: compact ? .infinity : nil)
                .background(model.canSave ? t.accent : t.accent.opacity(0.4), in: RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous))
            }
            .buttonStyle(.plain)
            .disabled(!model.canSave)
            .keyboardShortcut(.defaultAction)
        }
    }

    private var saveTitle: String {
        let n = model.summary.items
        if model.tree.selection.isEmpty { return T("转存", "Save") }
        return T("转存 \(n) 项", n == 1 ? "Save 1 Item" : "Save \(n) Items")
    }

    private var targetRow: some View {
        HStack(spacing: 10) {
            Text(T("保存到", "Save to")).font(.system(size: 12)).foregroundStyle(t.fg2)
                .frame(width: compact ? nil : 52, alignment: .leading)
            Button(action: actions.pickTarget) {
                HStack(spacing: 8) {
                    if let s = model.targetStorageInfo {
                        BrandTile(driver: s.driver, name: s.name, isRemote: s.isRemote, size: 22)
                    } else {
                        LMIcon("folder", size: 14).foregroundStyle(t.fg3)
                    }
                    Text(model.target.isEmpty ? T("选择位置", "Choose a location") : model.target)
                        .font(.system(size: 13, weight: .medium))
                        .foregroundStyle(model.target.isEmpty ? t.fg3 : t.fg)
                        .lineLimit(1)
                        .truncationMode(.head)
                    Spacer(minLength: 4)
                    Text(T("更改", "Change")).font(.system(size: 12, weight: .semibold)).foregroundStyle(t.accentInk)
                }
                .padding(.horizontal, 10)
                .frame(height: 36)
                .background(t.surface2, in: RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous))
                .overlay(RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous).strokeBorder(t.line))
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
        }
    }

    /// 跨网盘：先转存到中转存储再经本机复制（显示约多少流量），可选中转存储。
    private var relayNotice: some View {
        let s = model.summary
        let size = s.bytes > 0 ? (s.exact ? T("约 ", "about ") : T("至少 ", "at least ")) + Fmt.bytes(s.bytes) : T("与所选文件相当的", "as much as the selected files'")
        let dst = model.targetStorageInfo?.name ?? model.targetStorage
        return VStack(alignment: .leading, spacing: 8) {
            HStack(alignment: .top, spacing: 8) {
                LMIcon("arrow.triangle.branch", size: 13).foregroundStyle(t.warn).padding(.top, 1)
                Text(T("「\(dst)」不是\(model.providerName)：会先转存到中转存储，再经本机复制过去，需要\(size) 流量，完成后自动删除中转文件。",
                       "“\(dst)” isn't on \(model.providerName). Files are saved to a relay storage first, then copied through this device (\(size) traffic). The relay copy is removed afterwards."))
                    .font(.system(size: 12))
                    .foregroundStyle(t.fg)
                    .fixedSize(horizontal: false, vertical: true)
            }
            HStack(spacing: 8) {
                Text(T("中转存储", "Relay")).font(.system(size: 12)).foregroundStyle(t.fg2)
                if isStatic || model.canSaveTo.count <= 1 {
                    relayLabel
                } else {
                    Menu {
                        ForEach(model.canSaveTo, id: \.self) { n in
                            Button { model.relay = n } label: {
                                if n == model.relay { Label(n, systemImage: "checkmark") } else { Text(n) }
                            }
                        }
                    } label: { relayLabel }
                    .menuStyle(.borderlessButton)
                    .fixedSize()
                }
                Spacer(minLength: 0)
            }
        }
        .padding(10)
        .background(t.warnSoft, in: RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous))
    }

    private var relayLabel: some View {
        HStack(spacing: 6) {
            BrandTile(driver: model.provider, name: model.relay, size: 18)
            Text(model.relay.isEmpty ? T("无", "None") : model.relay).font(.system(size: 12, weight: .medium)).foregroundStyle(t.fg)
            if model.canSaveTo.count > 1 { LMIcon("chevron.up.chevron.down", size: 10).foregroundStyle(t.fg3) }
        }
        .padding(.horizontal, 8)
        .frame(height: 26)
        .background(t.surface, in: Capsule())
        .overlay(Capsule().strokeBorder(t.line))
    }

    private func notice(symbol: String, text: String, action: (String, () -> Void)?) -> some View {
        HStack(spacing: 10) {
            LMIcon(symbol, size: 14).foregroundStyle(t.warn)
            Text(text).font(.system(size: 12)).foregroundStyle(t.fg).fixedSize(horizontal: false, vertical: true)
            Spacer(minLength: 0)
            if let (title, f) = action {
                Button(action: f) {
                    Text(title).font(.system(size: 12, weight: .semibold)).foregroundStyle(t.accentInk)
                        .padding(.horizontal, 10).frame(height: 28)
                        .background(t.surface, in: RoundedRectangle(cornerRadius: 6, style: .continuous))
                }
                .buttonStyle(.plain)
            }
        }
        .padding(10)
        .background(t.warnSoft, in: RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous))
    }
}

/// 三态勾选框。
public struct CheckBox: View {
    let state: CheckState
    @Environment(\.lmTheme) private var t
    public init(state: CheckState) { self.state = state }
    public var body: some View {
        RoundedRectangle(cornerRadius: 4, style: .continuous)
            .fill(state == .off ? t.surface : t.accent)
            .overlay(RoundedRectangle(cornerRadius: 4, style: .continuous).strokeBorder(state == .off ? t.fg3.opacity(0.7) : t.accent, lineWidth: 1.3))
            .overlay {
                switch state {
                case .on: Image(systemName: "checkmark").font(.system(size: 9, weight: .bold)).foregroundStyle(.white)
                case .mixed: Capsule().fill(.white).frame(width: 8, height: 2)
                case .off: EmptyView()
                }
            }
            .frame(width: 16, height: 16)
    }
}

/// 对话框内的状态提示（图标 + 标题 + 说明 + 最多两个按钮）。
struct ShareMessage: View {
    enum Tone { case normal, warn, danger }
    let symbol: String
    let title: String
    let detail: String?
    var tone: Tone = .normal
    var primary: (String, () -> Void)?
    var secondary: (String, () -> Void)?
    @Environment(\.lmTheme) private var t

    var body: some View {
        let color: Color = tone == .danger ? t.danger : (tone == .warn ? t.warn : t.fg3)
        let bg: Color = tone == .danger ? t.danger.opacity(0.12) : (tone == .warn ? t.warnSoft : t.surface2)
        VStack(spacing: 10) {
            ZStack {
                Circle().fill(bg).frame(width: 60, height: 60)
                LMIcon(symbol, size: 22).foregroundStyle(color)
            }
            Text(title).font(.system(size: 15, weight: .semibold)).foregroundStyle(t.fg).multilineTextAlignment(.center)
            if let detail, !detail.isEmpty {
                Text(detail).font(.system(size: 13)).foregroundStyle(t.fg2).multilineTextAlignment(.center).frame(maxWidth: 440)
                    .fixedSize(horizontal: false, vertical: true)
            }
            if primary != nil || secondary != nil {
                HStack(spacing: 8) {
                    if let (title, f) = secondary {
                        Button(action: f) {
                            Text(title).font(.system(size: 13, weight: .medium)).foregroundStyle(t.fg)
                                .padding(.horizontal, 14).frame(height: 32)
                                .background(t.surface2, in: RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous))
                                .overlay(RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous).strokeBorder(t.line))
                        }
                        .buttonStyle(.plain)
                    }
                    if let (title, f) = primary {
                        Button(action: f) {
                            Text(title).font(.system(size: 13, weight: .semibold)).foregroundStyle(.white)
                                .padding(.horizontal, 16).frame(height: 32)
                                .background(t.accent, in: RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous))
                        }
                        .buttonStyle(.plain)
                    }
                }
                .padding(.top, 4)
            }
        }
        .padding(24)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }
}

/// 剪贴板里有链接时的提示条（回到前台时提示一次；内容由系统 PasteButton 读取，不弹「允许粘贴」）。
public struct ClipboardLinkBanner<Paste: View>: View {
    let onDismiss: () -> Void
    let paste: Paste
    @Environment(\.lmTheme) private var t
    public init(onDismiss: @escaping () -> Void, @ViewBuilder paste: () -> Paste) {
        self.onDismiss = onDismiss
        self.paste = paste()
    }
    public var body: some View {
        HStack(spacing: 10) {
            LMIcon("link", size: 14).foregroundStyle(t.accentInk)
                .frame(width: 30, height: 30)
                .background(t.accentSoft, in: Circle())
            VStack(alignment: .leading, spacing: 2) {
                Text(T("剪贴板里有链接", "Link on the clipboard")).font(.system(size: 13, weight: .semibold)).foregroundStyle(t.fg).lineLimit(1)
                Text(T("如果是网盘分享，可以直接打开并转存", "If it's a share link, open it and save files")).font(.system(size: 12)).foregroundStyle(t.fg2).lineLimit(1)
            }
            Spacer(minLength: 4)
            paste
            Button(action: onDismiss) {
                LMIcon("xmark", size: 11).foregroundStyle(t.fg3).frame(width: 26, height: 26).contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityLabel(T("忽略", "Dismiss"))
        }
        .padding(.leading, 10)
        .padding(.trailing, 6)
        .padding(.vertical, 8)
        .lmCard(t, radius: 14)
    }
}

public enum ShareFormat {
    public static func date(_ d: Date) -> String {
        let f = DateFormatter()
        f.locale = Fmt.locale
        f.setLocalizedDateFormatFromTemplate("yyyyMMdd")
        return f.string(from: d)
    }

    /// 「已选 5 项 · 1.24 GB」；有目录内容未加载时写「至少」。
    public static func summary(_ s: ShareTree.Summary, empty: Bool) -> String {
        if empty { return T("未选择", "Nothing selected") }
        var text = T("已选 \(s.items) 项", s.items == 1 ? "1 item selected" : "\(s.items) items selected")
        if s.bytes > 0 || s.exact {
            text += " · " + (s.exact ? Fmt.bytes(s.bytes) : T("至少 ", "at least ") + Fmt.bytes(s.bytes))
        }
        return text
    }
}
