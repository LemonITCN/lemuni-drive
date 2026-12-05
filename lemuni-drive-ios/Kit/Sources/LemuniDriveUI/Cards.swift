import LemuniDriveKit
import SwiftUI

// 卡片视图（docs/design.md §3）：缩略图区 4:3 + 名称 + 次要信息；文件夹是强调色文件夹图形，
// 其他文件是按类型着色的文件标签；存储桶是桶图形。

/// 强调色文件夹图形。
public struct FolderGraphic: View {
    @Environment(\.lmTheme) private var t
    public init() {}
    public var body: some View {
        GeometryReader { g in
            let w = g.size.width, h = g.size.height
            let r = max(3, w * 0.07)
            ZStack(alignment: .topLeading) {
                // 标签 + 后片
                RoundedRectangle(cornerRadius: r, style: .continuous)
                    .fill(t.accent.opacity(0.62))
                    .frame(width: w * 0.42, height: h * 0.3)
                RoundedRectangle(cornerRadius: r, style: .continuous)
                    .fill(t.accent.opacity(0.62))
                    .frame(width: w, height: h * 0.88)
                    .offset(y: h * 0.12)
                // 前片
                RoundedRectangle(cornerRadius: r, style: .continuous)
                    .fill(t.accent)
                    .frame(width: w, height: h * 0.74)
                    .offset(y: h * 0.26)
                Rectangle()
                    .fill(.white.opacity(0.22))
                    .frame(width: w * 0.84, height: 1)
                    .offset(x: w * 0.08, y: h * 0.34)
            }
        }
        .aspectRatio(1.3, contentMode: .fit)
    }
}

/// 文件类型标签（折角纸 + 彩色扩展名条）。
public struct TypeTile: View {
    let badge: FileBadge
    @Environment(\.lmTheme) private var t
    public init(_ badge: FileBadge) { self.badge = badge }

    public var body: some View {
        let color = Color(hex: badge.color.value(dark: t.dark))
        GeometryReader { g in
            let w = g.size.width, h = g.size.height
            let fold = w * 0.26
            ZStack(alignment: .bottomLeading) {
                Path { p in
                    p.move(to: CGPoint(x: 0, y: 4))
                    p.addQuadCurve(to: CGPoint(x: 4, y: 0), control: .zero)
                    p.addLine(to: CGPoint(x: w - fold, y: 0))
                    p.addLine(to: CGPoint(x: w, y: fold))
                    p.addLine(to: CGPoint(x: w, y: h - 4))
                    p.addQuadCurve(to: CGPoint(x: w - 4, y: h), control: CGPoint(x: w, y: h))
                    p.addLine(to: CGPoint(x: 4, y: h))
                    p.addQuadCurve(to: CGPoint(x: 0, y: h - 4), control: CGPoint(x: 0, y: h))
                    p.closeSubpath()
                }
                .fill(t.surface)
                .overlay(
                    Path { p in
                        p.move(to: CGPoint(x: 0, y: 4))
                        p.addQuadCurve(to: CGPoint(x: 4, y: 0), control: .zero)
                        p.addLine(to: CGPoint(x: w - fold, y: 0))
                        p.addLine(to: CGPoint(x: w, y: fold))
                        p.addLine(to: CGPoint(x: w, y: h - 4))
                        p.addQuadCurve(to: CGPoint(x: w - 4, y: h), control: CGPoint(x: w, y: h))
                        p.addLine(to: CGPoint(x: 4, y: h))
                        p.addQuadCurve(to: CGPoint(x: 0, y: h - 4), control: CGPoint(x: 0, y: h))
                        p.closeSubpath()
                    }.stroke(t.line, lineWidth: 1)
                )
                Path { p in
                    p.move(to: CGPoint(x: w - fold, y: 0))
                    p.addLine(to: CGPoint(x: w - fold, y: fold - 3))
                    p.addQuadCurve(to: CGPoint(x: w - fold + 3, y: fold), control: CGPoint(x: w - fold, y: fold))
                    p.addLine(to: CGPoint(x: w, y: fold))
                    p.closeSubpath()
                }
                .fill(color.opacity(0.25))
                // 类型图标
                LMIcon(badge.kind.symbol, size: w * 0.26)
                    .foregroundStyle(color)
                    .frame(width: w, height: h * 0.62)
                    .offset(y: -h * 0.3)
                if !badge.label.isEmpty {
                    Text(badge.label)
                        .font(.system(size: max(8, w * 0.15), weight: .bold, design: .rounded))
                        .foregroundStyle(.white)
                        .lineLimit(1)
                        .minimumScaleFactor(0.5)
                        .padding(.horizontal, w * 0.06)
                        .padding(.vertical, w * 0.025)
                        .background(color, in: RoundedRectangle(cornerRadius: 3, style: .continuous))
                        .offset(x: -w * 0.08, y: -h * 0.12)
                }
            }
        }
        .aspectRatio(0.78, contentMode: .fit)
    }
}

/// 存储桶图形。
public struct BucketGraphic: View {
    @Environment(\.lmTheme) private var t
    public init() {}
    public var body: some View {
        ZStack {
            RoundedRectangle(cornerRadius: 10, style: .continuous).fill(t.accentSoft)
            LMIcon("cylinder.split.1x2", size: 30).foregroundStyle(t.accent)
        }
        .aspectRatio(1, contentMode: .fit)
    }
}

/// 一张文件卡片。
public struct FileCard: View {
    let entry: EntryVM
    let width: CGFloat
    var selected = false
    var selecting = false
    var cut = false
    var thumbnail: Image?
    var onMore: (() -> Void)?
    @Environment(\.lmTheme) private var t

    public init(entry: EntryVM, width: CGFloat, selected: Bool = false, selecting: Bool = false, cut: Bool = false,
                thumbnail: Image? = nil, onMore: (() -> Void)? = nil) {
        self.entry = entry
        self.width = width
        self.selected = selected
        self.selecting = selecting
        self.cut = cut
        self.thumbnail = thumbnail
        self.onMore = onMore
    }

    public var body: some View {
        let pad = width < 130 ? max(6, t.cardPadding - 4) : t.cardPadding
        let inner = width - pad * 2
        VStack(alignment: .leading, spacing: width < 130 ? 6 : 8) {
            ZStack {
                RoundedRectangle(cornerRadius: 8, style: .continuous).fill(t.surface2)
                art(inner)
            }
            .frame(width: inner, height: inner * 0.75)
            .clipShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
            VStack(alignment: .leading, spacing: 2) {
                Text(entry.name)
                    .font(.system(size: width < 130 ? 12 : 13, weight: .medium))
                    .foregroundStyle(selected ? t.accentInk : t.fg)
                    .lineLimit(1)
                    .truncationMode(.middle)
                let sub = entry.subtitle
                Text(sub.isEmpty ? " " : sub)
                    .font(.system(size: 11).monospacedDigit())
                    .foregroundStyle(t.fg3)
                    .lineLimit(1)
            }
            .frame(width: inner, alignment: .leading)
        }
        .padding(pad)
        .frame(width: width)
        .lmCard(t, selected: selected, shadow: !selected)
        .overlay(alignment: .topTrailing) {
            if selecting {
                selectionMark.padding(8)
            } else if let onMore {
                Button(action: onMore) {
                    LMIcon("ellipsis", size: 12)
                        .frame(width: 24, height: 24)
                        .foregroundStyle(t.fg2)
                        .background(t.surface.opacity(0.92), in: Circle())
                        .overlay(Circle().strokeBorder(t.line))
                }
                .buttonStyle(.plain)
                .padding(pad + 4)
                .accessibilityLabel(T("更多", "More"))
            }
        }
        .opacity(cut ? 0.5 : 1)
        .contentShape(RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusCard)))
    }

    private var selectionMark: some View {
        ZStack {
            Circle().fill(selected ? t.accent : t.surface)
            Circle().strokeBorder(selected ? t.accent : t.fg3, lineWidth: 1.5)
            if selected { Image(systemName: "checkmark").font(.system(size: 10, weight: .bold)).foregroundStyle(.white) }
        }
        .frame(width: 20, height: 20)
    }

    @ViewBuilder private func art(_ inner: CGFloat) -> some View {
        if let thumbnail {
            thumbnail.resizable().aspectRatio(contentMode: .fill).frame(width: inner, height: inner * 0.75).clipped()
        } else if entry.isBucket {
            BucketGraphic().frame(height: inner * 0.75 * 0.55)
        } else if entry.isDir {
            FolderGraphic().frame(width: inner * 0.5)
        } else {
            TypeTile(entry.badge).frame(height: inner * 0.75 * 0.68)
        }
    }
}

/// 骨架卡片。
public struct SkeletonCard: View {
    let width: CGFloat
    @Environment(\.lmTheme) private var t
    public init(width: CGFloat) { self.width = width }
    public var body: some View {
        let pad = t.cardPadding
        let inner = width - pad * 2
        VStack(alignment: .leading, spacing: 8) {
            RoundedRectangle(cornerRadius: 8, style: .continuous).fill(t.surface2).frame(width: inner, height: inner * 0.75)
            RoundedRectangle(cornerRadius: 4).fill(t.surface2).frame(width: inner * 0.8, height: 10)
            RoundedRectangle(cornerRadius: 4).fill(t.surface2).frame(width: inner * 0.5, height: 8)
        }
        .padding(pad)
        .frame(width: width)
        .lmCard(t, shadow: false)
        .modifier(Shimmer())
    }
}

/// 骨架的呼吸动画。
struct Shimmer: ViewModifier {
    @State private var on = false
    @Environment(\.lmStatic) private var isStatic
    func body(content: Content) -> some View {
        content
            .opacity(isStatic ? 1 : (on ? 0.55 : 1))
            .onAppear {
                guard !isStatic else { return }
                withAnimation(.easeInOut(duration: 0.9).repeatForever(autoreverses: true)) { on = true }
            }
    }
}

/// 网格：按卡片宽度与可用宽度算列数，卡片均分剩余空间。lazy 为 true 时用惰性容器（App 里在滚动视图中）。
public struct CardGrid<Item: Identifiable, Cell: View>: View {
    let items: [Item]
    let width: CGFloat
    let cardSize: Double
    var spacing: CGFloat = 12
    let cell: (Item, CGFloat) -> Cell
    @Environment(\.lmStatic) private var isStatic

    public init(items: [Item], width: CGFloat, cardSize: Double, spacing: CGFloat = 12, @ViewBuilder cell: @escaping (Item, CGFloat) -> Cell) {
        self.items = items
        self.width = width
        self.cardSize = cardSize
        self.spacing = spacing
        self.cell = cell
    }

    public var body: some View {
        let cols = CardSize.columns(width: Double(width), card: cardSize, spacing: Double(spacing))
        // 卡片宽度按用户设定，不拉伸到填满（像资源管理器的图标大小）；行内左对齐
        let w = CGFloat(CardSize.clamp(cardSize))
        let rows = stride(from: 0, to: items.count, by: cols).map { Array(items[$0..<min($0 + cols, items.count)]) }
        let content = ForEach(Array(rows.enumerated()), id: \.offset) { _, row in
            HStack(alignment: .top, spacing: spacing) {
                ForEach(row) { cell($0, w) }
                Spacer(minLength: 0)
            }
        }
        if isStatic {
            VStack(alignment: .leading, spacing: spacing) { content }
        } else {
            LazyVStack(alignment: .leading, spacing: spacing) { content }
        }
    }
}

// MARK: - 侧栏

/// 侧栏一张存储卡片。
public struct StorageCardView: View {
    let data: StorageCardData
    var selected = false
    @Environment(\.lmTheme) private var t

    public init(_ data: StorageCardData, selected: Bool = false) {
        self.data = data
        self.selected = selected
    }

    public var body: some View {
        let compact = t.density == .compact
        HStack(alignment: .center, spacing: 10) {
            BrandTile(driver: data.driver, name: data.name, isRemote: data.isRemote, size: compact ? 28 : 34)
            VStack(alignment: .leading, spacing: compact ? 3 : 5) {
                HStack(spacing: 6) {
                    Text(data.name)
                        .font(.system(size: 14, weight: .semibold))
                        .foregroundStyle(selected ? t.accentInk : t.fg)
                        .lineLimit(1)
                        .truncationMode(.middle)
                    Spacer(minLength: 0)
                    StorageStatusPill(status: data.status)
                }
                if let u = data.usage {
                    Meter(value: u, height: 4)
                }
                Text(data.subtitle)
                    .font(.system(size: 11).monospacedDigit())
                    .foregroundStyle(t.fg3)
                    .lineLimit(1)
            }
        }
        .padding(CGFloat(t.density.sidebarPadding))
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(selected ? t.accentSoft : t.surface, in: RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusCard), style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusCard), style: .continuous)
                .strokeBorder(selected ? t.accent.opacity(0.7) : t.line, lineWidth: 1)
        )
        .contentShape(RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusCard)))
    }
}

/// 侧栏「活动」分组的一行（传输、回收站）。
public struct SidebarRow: View {
    let symbol: String
    let title: String
    var badge: String?
    var selected = false
    @Environment(\.lmTheme) private var t

    public init(symbol: String, title: String, badge: String? = nil, selected: Bool = false) {
        self.symbol = symbol
        self.title = title
        self.badge = badge
        self.selected = selected
    }

    public var body: some View {
        HStack(spacing: 10) {
            LMIcon(symbol, size: 15).frame(width: 22).foregroundStyle(selected ? t.accentInk : t.fg2)
            Text(title).font(.system(size: 14, weight: selected ? .semibold : .regular)).foregroundStyle(selected ? t.accentInk : t.fg)
            Spacer(minLength: 0)
            if let badge {
                Text(badge)
                    .font(.system(size: 11, weight: .semibold).monospacedDigit())
                    .foregroundStyle(.white)
                    .padding(.horizontal, 6)
                    .frame(minWidth: 18, minHeight: 18)
                    .background(t.accent, in: Capsule())
            }
        }
        .padding(.horizontal, 10)
        .frame(height: t.density == .compact ? 32 : 38)
        .background(selected ? t.accentSoft : .clear, in: RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous))
        .contentShape(Rectangle())
    }
}

/// 「添加存储」虚线按钮。
public struct AddStorageTile: View {
    @Environment(\.lmTheme) private var t
    public init() {}
    public var body: some View {
        HStack(spacing: 8) {
            LMIcon("plus", size: 14)
            Text(T("添加存储", "Add Storage")).font(.system(size: 13, weight: .medium))
        }
        .foregroundStyle(t.fg2)
        .frame(maxWidth: .infinity)
        .frame(height: t.density == .compact ? 36 : 44)
        .overlay(
            RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusCard), style: .continuous)
                .strokeBorder(t.fg3.opacity(0.7), style: StrokeStyle(lineWidth: 1.2, dash: [5, 4]))
        )
        .contentShape(Rectangle())
    }
}

/// 分组标题。
public struct GroupTitle: View {
    let text: String
    @Environment(\.lmTheme) private var t
    public init(_ text: String) { self.text = text }
    public var body: some View {
        Text(text)
            .font(.system(size: 12, weight: .semibold))
            .foregroundStyle(t.fg3)
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.horizontal, 4)
    }
}
