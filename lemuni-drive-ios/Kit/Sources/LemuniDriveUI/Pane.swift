import LemuniDriveKit
import SwiftUI

// 浏览窗格（docs/design.md §2、§3、§6）：顶栏（前进后退、面包屑、搜索胶囊、视图切换、卡片大小滑块、分屏）
// + 内容区（卡片 / 列表、骨架、空状态、失败）。只负责画，数据与操作由 App 传进来。

/// 窗格要显示的状态。
public struct PaneDisplay {
    public var crumbs: [Crumb]
    public var dirTitle: String
    public var canBack: Bool
    public var canForward: Bool
    public var canUp: Bool
    public var prefs: ViewPrefs
    public var items: [EntryVM]
    public var phase: LoadPhase
    public var selection: Set<String>
    public var selecting: Bool
    public var cutPaths: Set<String>
    public var layout: ColumnLayout
    public var buckets: Bool
    public var searching: Bool
    public var focused: Bool
    /// 分屏按钮：nil 不显示（手机），true / false 为当前是否分屏。
    public var split: Bool?
    /// 底部的容量文字（可为空）。
    public var footnote: String
    /// 手机上：卡片大小滑块收进菜单，顶栏更紧凑。
    public var compact: Bool

    public init(crumbs: [Crumb], dirTitle: String, canBack: Bool = false, canForward: Bool = false, canUp: Bool = false,
                prefs: ViewPrefs, items: [EntryVM], phase: LoadPhase, selection: Set<String> = [], selecting: Bool = false,
                cutPaths: Set<String> = [], layout: ColumnLayout, buckets: Bool = false, searching: Bool = false,
                focused: Bool = true, split: Bool? = nil, footnote: String = "", compact: Bool = false) {
        self.crumbs = crumbs
        self.dirTitle = dirTitle
        self.canBack = canBack
        self.canForward = canForward
        self.canUp = canUp
        self.prefs = prefs
        self.items = items
        self.phase = phase
        self.selection = selection
        self.selecting = selecting
        self.cutPaths = cutPaths
        self.layout = layout
        self.buckets = buckets
        self.searching = searching
        self.focused = focused
        self.split = split
        self.footnote = footnote
        self.compact = compact
    }
}

/// 窗格里的操作。
public struct PaneActions {
    public var back: () -> Void = {}
    public var forward: () -> Void = {}
    public var up: () -> Void = {}
    public var crumb: (String) -> Void = { _ in }
    public var open: (EntryVM) -> Void = { _ in }
    public var toggleSelect: (EntryVM) -> Void = { _ in }
    public var more: ((EntryVM) -> Void)?
    public var setMode: (ViewMode) -> Void = { _ in }
    public var setSort: (SortKey) -> Void = { _ in }
    /// 卡片大小：拖动 / 捏合中（commit = false）与结束（commit = true）。
    public var setCardSize: (Double, Bool) -> Void = { _, _ in }
    public var setLayout: (ColumnLayout) -> Void = { _ in }
    public var toggleSplit: () -> Void = {}
    /// iPad：显示 / 收起侧栏（只给左侧窗格）。
    public var toggleSidebar: (() -> Void)?
    public var retry: () -> Void = {}
    public var cancelLoad: () -> Void = {}
    public var search: () -> Void = {}
    public var focus: () -> Void = {}
    /// 给条目加上下文菜单、拖拽等（App 里实现）。
    public var decorate: (EntryVM, AnyView) -> AnyView = { $1 }
    public var thumbnail: (EntryVM) -> Image? = { _ in nil }

    public init() {}
}

public struct PaneView<Trailing: View>: View {
    let d: PaneDisplay
    let a: PaneActions
    @Binding var query: String
    let trailing: Trailing
    @Environment(\.lmTheme) private var t
    @Environment(\.lmStatic) private var isStatic
    @State private var pinchStart: Double?
    @State private var liveSize: Double?
    @State private var searchOpen = false

    public init(display: PaneDisplay, actions: PaneActions, query: Binding<String>, @ViewBuilder trailing: () -> Trailing) {
        d = display
        a = actions
        _query = query
        self.trailing = trailing()
    }

    private var cardSize: Double { liveSize ?? d.prefs.cardSize }

    public var body: some View {
        GeometryReader { g in
            VStack(spacing: 0) {
                topBar(narrow: d.compact || g.size.width < 600)
                if searchOpen && (d.compact || g.size.width < 600) {
                    SearchCapsule(text: $query, prompt: T("搜索当前目录", "Search this folder"), onSubmit: a.search)
                        .padding(.horizontal, 12)
                        .padding(.bottom, 8)
                        .background(t.surface)
                }
                ZStack(alignment: .top) {
                    Rectangle().fill(t.line).frame(height: 1)
                    if d.phase == .refreshing || d.searching {
                        IndeterminateBar()
                    }
                }
                .frame(height: 2)
                content
                    .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
            }
            .frame(width: g.size.width, height: g.size.height)
        }
        .background(t.surface)
        .overlay(alignment: .top) {
            // 有焦点的窗格顶部一条强调色线（分屏时）
            if d.split == true && d.focused { Rectangle().fill(t.accent).frame(height: 2) }
        }
        .contentShape(Rectangle())
        .simultaneousGesture(TapGesture().onEnded { a.focus() })
    }

    // MARK: 顶栏

    /// 顶栏。窄（手机、分屏后的半屏）时：只留后退、搜索收成按钮（点开在下面一行）、滑块变短。
    private func topBar(narrow: Bool) -> some View {
        HStack(spacing: narrow ? 6 : 8) {
            if let ts = a.toggleSidebar {
                IconButton("sidebar.left", label: T("侧栏", "Sidebar"), action: ts)
            }
            if !d.compact {
                IconButton("chevron.left", label: T("后退", "Back"), enabled: d.canBack, action: a.back)
                if !narrow {
                    IconButton("chevron.right", label: T("前进", "Forward"), enabled: d.canForward, action: a.forward)
                }
            }
            ViewThatFits(in: .horizontal) {
                Breadcrumbs(d.crumbs, onTap: a.crumb)
                Breadcrumbs(Array(d.crumbs.suffix(2)), onTap: a.crumb)
                Breadcrumbs(Array(d.crumbs.suffix(1)), onTap: a.crumb)
            }
            .frame(minWidth: 40, maxWidth: .infinity, alignment: .leading)
            .clipped()
            if narrow {
                IconButton("magnifyingglass", label: T("搜索", "Search"), active: searchOpen || !query.isEmpty) {
                    searchOpen.toggle()
                }
            } else {
                SearchCapsule(text: $query, prompt: T("搜索当前目录", "Search this folder"), onSubmit: a.search)
                    .frame(width: 200)
            }
            Segmented([.init(ViewMode.cards, symbol: "square.grid.2x2"), .init(ViewMode.list, symbol: "list.bullet")],
                      selection: d.prefs.mode, compact: true, onSelect: a.setMode)
            if d.prefs.mode == .cards && !d.compact {
                HStack(spacing: 6) {
                    if !narrow { LMIcon("square.grid.3x3", size: 11).foregroundStyle(t.fg3) }
                    LMSlider(value: Binding(get: { cardSize }, set: { liveSize = $0; a.setCardSize($0, false) }),
                             range: CardSize.min...CardSize.max) {
                        if let s = liveSize { a.setCardSize(s, true) }
                        liveSize = nil
                    }
                    .frame(width: narrow ? 60 : 96)
                    if !narrow { LMIcon("square.grid.2x2", size: 13).foregroundStyle(t.fg3) }
                }
                .accessibilityLabel(T("卡片大小", "Card size"))
            }
            if let split = d.split {
                IconButton(split ? "rectangle" : "rectangle.split.2x1", label: split ? T("关闭分屏", "Close Split") : T("分屏", "Split View"),
                           active: split, action: a.toggleSplit)
            }
            trailing
        }
        .padding(.horizontal, narrow ? 8 : 12)
        .frame(height: 52)
        .background(t.surface)
    }

    // MARK: 内容

    @ViewBuilder private var content: some View {
        GeometryReader { g in
            let w = g.size.width
            Group {
                if case .failed(let msg) = d.phase, d.items.isEmpty {
                    PaneMessage(symbol: "exclamationmark.triangle", title: T("无法读取这个目录", "Couldn't read this folder"), detail: msg,
                                action: (T("重试", "Retry"), a.retry))
                } else if case .skeleton(let slow) = d.phase {
                    skeleton(width: w, slow: slow)
                } else if d.items.isEmpty && d.phase == .idle {
                    if d.searching {
                        Color.clear
                    } else if !query.isEmpty {
                        PaneMessage(symbol: "magnifyingglass", title: T("没有找到", "No results"), detail: nil, action: nil)
                    } else {
                        EmptyFolderView(compact: d.compact)
                    }
                } else {
                    VStack(spacing: 0) {
                        if case .failed(let msg) = d.phase { inlineError(msg) }
                        if d.prefs.mode == .cards { cards(width: w) } else { list(width: w) }
                    }
                }
            }
            .frame(width: w, height: g.size.height, alignment: .topLeading)
        }
    }

    private func inlineError(_ msg: String) -> some View {
        HStack(spacing: 8) {
            LMIcon("exclamationmark.triangle", size: 13).foregroundStyle(t.warn)
            Text(msg).font(.system(size: 12)).foregroundStyle(t.fg2).lineLimit(2)
            Spacer(minLength: 0)
            Button(T("重试", "Retry"), action: a.retry).font(.system(size: 12, weight: .semibold)).buttonStyle(.plain).foregroundStyle(t.accentInk)
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 8)
        .background(t.warnSoft)
    }

    private func cardCell(_ e: EntryVM, _ cw: CGFloat) -> AnyView {
        let card = FileCard(entry: e, width: cw, selected: d.selection.contains(e.path), selecting: d.selecting,
                            cut: d.cutPaths.contains(e.path), thumbnail: a.thumbnail(e),
                            onMore: a.more.map { f in { f(e) } })
        return a.decorate(e, AnyView(
            card.onTapGesture { d.selecting ? a.toggleSelect(e) : a.open(e) }
        ))
    }

    @ViewBuilder private func cards(width: CGFloat) -> some View {
        let inner = width - 32
        let grid = CardGrid(items: d.items, width: inner, cardSize: cardSize) { e, cw in cardCell(e, cw) }
            .padding(16)
        if isStatic {
            VStack(alignment: .leading, spacing: 0) { grid; footer }
        } else {
            ScrollView {
                VStack(alignment: .leading, spacing: 0) { grid; footer }
            }
            .simultaneousGesture(MagnificationGesture().onChanged { s in
                let start = pinchStart ?? d.prefs.cardSize
                if pinchStart == nil { pinchStart = start }
                let v = CardSize.pinch(start: start, scale: Double(s))
                liveSize = v
                a.setCardSize(v, false)
            }.onEnded { _ in
                if let v = liveSize { a.setCardSize(v, true) }
                pinchStart = nil
                liveSize = nil
            })
        }
    }

    private func rowCell(_ e: EntryVM, index: Int, available: CGFloat) -> AnyView {
        let row = ListRow(entry: e, layout: d.layout, available: available, index: index,
                          selected: d.selection.contains(e.path), selecting: d.selecting, cut: d.cutPaths.contains(e.path))
        return a.decorate(e, AnyView(row.onTapGesture { d.selecting ? a.toggleSelect(e) : a.open(e) }))
    }

    @ViewBuilder private func list(width: CGFloat) -> some View {
        let total = CGFloat(d.layout.totalWidth(available: Double(width)))
        let header = ListHeader(layout: d.layout, available: width, sort: d.prefs.sort, ascending: d.prefs.ascending,
                                buckets: d.buckets, onSort: a.setSort, onLayout: a.setLayout)
        if isStatic {
            VStack(alignment: .leading, spacing: 0) {
                header
                ForEach(Array(d.items.enumerated()), id: \.element.id) { i, e in rowCell(e, index: i, available: width) }
                footer
            }
            .frame(width: total, alignment: .leading)
            .frame(width: width, alignment: .leading)
            .clipped()
        } else {
            ScrollView(.horizontal, showsIndicators: total > width + 1) {
                ScrollView(.vertical) {
                    LazyVStack(alignment: .leading, spacing: 0, pinnedViews: [.sectionHeaders]) {
                        SwiftUI.Section(header: header) {
                            ForEach(Array(d.items.enumerated()), id: \.element.id) { i, e in rowCell(e, index: i, available: width) }
                        }
                        footer
                    }
                    .frame(width: total, alignment: .leading)
                }
            }
        }
    }

    @ViewBuilder private var footer: some View {
        if !d.footnote.isEmpty {
            Text(d.footnote)
                .font(.system(size: 11).monospacedDigit())
                .foregroundStyle(t.fg3)
                .frame(maxWidth: .infinity)
                .padding(.vertical, 12)
        }
    }

    // MARK: 骨架

    @ViewBuilder private func skeleton(width: CGFloat, slow: Bool) -> some View {
        VStack(alignment: .leading, spacing: 0) {
            LoadingNote(dir: d.dirTitle, slow: slow, onCancel: a.cancelLoad)
            if d.prefs.mode == .cards {
                CardGrid(items: (0..<12).map { SkeletonID(id: $0) }, width: width - 32, cardSize: cardSize) { _, cw in
                    SkeletonCard(width: cw)
                }
                .padding(.horizontal, 16)
                .environment(\.lmStatic, true)
            } else {
                VStack(spacing: 0) {
                    ListHeader(layout: d.layout, available: width, sort: d.prefs.sort, ascending: d.prefs.ascending,
                               buckets: d.buckets, onSort: { _ in }, onLayout: { _ in })
                    ForEach(0..<14, id: \.self) { i in SkeletonRow(index: i, layout: d.layout, available: width) }
                }
                .frame(width: CGFloat(d.layout.totalWidth(available: Double(width))), alignment: .leading)
                .frame(width: width, alignment: .leading)
                .clipped()
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
        .clipped()
    }
}

struct SkeletonID: Identifiable { let id: Int }

/// 「正在读取 <目录>…」；超过 10 秒「仍在读取，网盘响应较慢」与取消。
public struct LoadingNote: View {
    let dir: String
    let slow: Bool
    let onCancel: () -> Void
    @Environment(\.lmTheme) private var t
    public init(dir: String, slow: Bool, onCancel: @escaping () -> Void) {
        self.dir = dir
        self.slow = slow
        self.onCancel = onCancel
    }
    public var body: some View {
        HStack(spacing: 8) {
            Spinner()
            Text(slow ? T("仍在读取，网盘响应较慢", "Still reading — the service is responding slowly")
                      : T("正在读取「\(dir)」…", "Reading “\(dir)”…"))
                .font(.system(size: 12))
                .foregroundStyle(slow ? t.warn : t.fg2)
                .lineLimit(1)
            Spacer(minLength: 0)
            if slow {
                Button(T("取消", "Cancel"), action: onCancel)
                    .font(.system(size: 12, weight: .semibold))
                    .buttonStyle(.plain)
                    .foregroundStyle(t.accentInk)
            }
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 10)
    }
}

/// 小转圈（自己画，离屏渲染也能看到）。
public struct Spinner: View {
    @Environment(\.lmTheme) private var t
    @Environment(\.lmStatic) private var isStatic
    @State private var angle: Double = 0
    public init() {}
    public var body: some View {
        Circle()
            .trim(from: 0, to: 0.72)
            .stroke(t.accent, style: StrokeStyle(lineWidth: 2, lineCap: .round))
            .frame(width: 12, height: 12)
            .rotationEffect(.degrees(angle))
            .onAppear {
                guard !isStatic else { return }
                withAnimation(.linear(duration: 0.8).repeatForever(autoreverses: false)) { angle = 360 }
            }
    }
}

/// 内容区里的提示（失败原因 + 重试、没有搜索结果）。
public struct PaneMessage: View {
    let symbol: String
    let title: String
    let detail: String?
    let action: (String, () -> Void)?
    @Environment(\.lmTheme) private var t

    public init(symbol: String, title: String, detail: String?, action: (String, () -> Void)?) {
        self.symbol = symbol
        self.title = title
        self.detail = detail
        self.action = action
    }

    public var body: some View {
        VStack(spacing: 10) {
            ZStack {
                Circle().fill(t.surface2).frame(width: 64, height: 64)
                LMIcon(symbol, size: 24).foregroundStyle(t.fg3)
            }
            Text(title).font(.system(size: 15, weight: .semibold)).foregroundStyle(t.fg)
            if let detail {
                Text(detail).font(.system(size: 13)).foregroundStyle(t.fg2).multilineTextAlignment(.center).frame(maxWidth: 420)
            }
            if let (title, f) = action {
                Button(action: f) {
                    Text(title).font(.system(size: 13, weight: .semibold)).foregroundStyle(.white)
                        .padding(.horizontal, 16).frame(height: 32)
                        .background(t.accent, in: RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous))
                }
                .buttonStyle(.plain)
                .padding(.top, 4)
            }
        }
        .padding(32)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }
}

/// 空目录：插图 +「拖入文件或按 ⌘V 粘贴」。
public struct EmptyFolderView: View {
    let compact: Bool
    @Environment(\.lmTheme) private var t
    public init(compact: Bool = false) { self.compact = compact }
    public var body: some View {
        VStack(spacing: 12) {
            ZStack {
                RoundedRectangle(cornerRadius: 20, style: .continuous)
                    .strokeBorder(t.line, style: StrokeStyle(lineWidth: 1.5, dash: [6, 5]))
                    .frame(width: 132, height: 104)
                FolderGraphic().frame(width: 64).opacity(0.85)
                LMIcon("arrow.down", size: 14)
                    .foregroundStyle(.white)
                    .frame(width: 26, height: 26)
                    .background(t.accentInk, in: Circle())
                    .offset(x: 40, y: 30)
            }
            Text(T("这个文件夹是空的", "This folder is empty")).font(.system(size: 15, weight: .semibold)).foregroundStyle(t.fg)
            Text(compact ? T("点右上角的「+」上传，或长按粘贴", "Tap + to upload, or long-press to paste")
                         : T("拖入文件或按 ⌘V 粘贴", "Drop files here or press ⌘V to paste"))
                .font(.system(size: 13)).foregroundStyle(t.fg2)
        }
        .padding(32)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }
}
