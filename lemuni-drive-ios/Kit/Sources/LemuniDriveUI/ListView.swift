import LemuniDriveKit
import SwiftUI

// 列表（详细）视图（docs/design.md §3）：表头列可点击排序、拖动右缘调列宽、长按 / 右键表头选择显示的列；
// 行高随密度；斑马纹淡。

public struct ListHeader: View {
    let layout: ColumnLayout
    let available: CGFloat
    let sort: SortKey
    let ascending: Bool
    let buckets: Bool
    let onSort: (SortKey) -> Void
    let onLayout: (ColumnLayout) -> Void
    @Environment(\.lmTheme) private var t
    @State private var dragStart: Double?

    public init(layout: ColumnLayout, available: CGFloat, sort: SortKey, ascending: Bool, buckets: Bool,
                onSort: @escaping (SortKey) -> Void, onLayout: @escaping (ColumnLayout) -> Void) {
        self.layout = layout
        self.available = available
        self.sort = sort
        self.ascending = ascending
        self.buckets = buckets
        self.onSort = onSort
        self.onLayout = onLayout
    }

    public var body: some View {
        HStack(spacing: 0) {
            ForEach(layout.visible, id: \.self) { c in
                cell(c)
            }
        }
        .frame(height: 30)
        .background(t.surface)
        .overlay(alignment: .bottom) { Rectangle().fill(t.line).frame(height: 1) }
        .contextMenu {
            Text(T("显示的列", "Columns"))
            ForEach(ColumnLayout.optional(buckets: buckets), id: \.self) { c in
                Button {
                    var l = layout
                    l.toggle(c)
                    onLayout(l)
                } label: {
                    if layout.visible.contains(c) { Label(c.title, systemImage: "checkmark") } else { Text(c.title) }
                }
            }
        }
    }

    private func width(_ c: ListColumn) -> CGFloat {
        c == .name ? CGFloat(layout.nameWidth(available: Double(available))) : CGFloat(layout.width(c))
    }

    private func cell(_ c: ListColumn) -> some View {
        let on = c.sortKey == sort
        return HStack(spacing: 4) {
            if c.trailing { Spacer(minLength: 0) }
            Text(c == .name && buckets ? T("存储桶", "Bucket") : c.title)
                .font(.system(size: 12, weight: on ? .semibold : .medium))
                .foregroundStyle(on ? t.fg : t.fg2)
                .lineLimit(1)
            if on {
                Image(systemName: ascending ? "chevron.up" : "chevron.down")
                    .font(.system(size: 9, weight: .bold))
                    .foregroundStyle(t.fg2)
            }
            if !c.trailing { Spacer(minLength: 0) }
        }
        .padding(.horizontal, 10)
        .frame(width: width(c), height: 30)
        .contentShape(Rectangle())
        .onTapGesture { if let k = c.sortKey { onSort(k) } }
        .overlay(alignment: .trailing) {
            // 列宽拖动柄（名称列在可用宽度内自动撑满，拖动改的是它的最小宽度）
            Rectangle()
                .fill(t.line)
                .frame(width: 1, height: 14)
                .frame(width: 12, height: 30)
                .contentShape(Rectangle())
                .gesture(DragGesture(minimumDistance: 1).onChanged { v in
                    let base = dragStart ?? Double(c == .name ? layout.width(.name) : layout.width(c))
                    if dragStart == nil { dragStart = base }
                    var l = layout
                    l.resize(c, to: base + Double(v.translation.width))
                    onLayout(l)
                }.onEnded { _ in dragStart = nil })
                .offset(x: 6)
        }
        .accessibilityElement(children: .combine)
        .accessibilityAddTraits(.isButton)
    }
}

/// 列表的一行。
public struct ListRow: View {
    let entry: EntryVM
    let layout: ColumnLayout
    let available: CGFloat
    let index: Int
    var selected = false
    var selecting = false
    var cut = false
    @Environment(\.lmTheme) private var t

    public init(entry: EntryVM, layout: ColumnLayout, available: CGFloat, index: Int,
                selected: Bool = false, selecting: Bool = false, cut: Bool = false) {
        self.entry = entry
        self.layout = layout
        self.available = available
        self.index = index
        self.selected = selected
        self.selecting = selecting
        self.cut = cut
    }

    public var body: some View {
        HStack(spacing: 0) {
            ForEach(layout.visible, id: \.self) { c in
                cell(c)
            }
        }
        .frame(height: t.rowHeight)
        .background(background)
        .opacity(cut ? 0.5 : 1)
        .contentShape(Rectangle())
    }

    private var background: Color {
        if selected { return t.accentSoft }
        return index % 2 == 1 ? t.surface2.opacity(t.dark ? 0.55 : 0.6) : .clear
    }

    @ViewBuilder private func cell(_ c: ListColumn) -> some View {
        let w = c == .name ? CGFloat(layout.nameWidth(available: Double(available))) : CGFloat(layout.width(c))
        if c == .name {
            HStack(spacing: 8) {
                if selecting {
                    Image(systemName: selected ? "checkmark.circle.fill" : "circle")
                        .font(.system(size: 16))
                        .foregroundStyle(selected ? t.accent : t.fg3)
                }
                smallIcon.frame(width: 20, height: 20)
                Text(entry.name)
                    .font(.system(size: 13, weight: selected ? .semibold : .regular))
                    .foregroundStyle(selected ? t.accentInk : t.fg)
                    .lineLimit(1)
                    .truncationMode(.middle)
                Spacer(minLength: 0)
            }
            .padding(.horizontal, 10)
            .frame(width: w, alignment: .leading)
        } else {
            HStack {
                if c.trailing { Spacer(minLength: 0) }
                Text(entry.text(c))
                    .font(.system(size: 12).monospacedDigit())
                    .foregroundStyle(t.fg2)
                    .lineLimit(1)
                    .truncationMode(c == .path ? .head : .tail)
                if !c.trailing { Spacer(minLength: 0) }
            }
            .padding(.horizontal, 10)
            .frame(width: w)
        }
    }

    @ViewBuilder private var smallIcon: some View {
        if entry.isBucket {
            LMIcon("cylinder.split.1x2", size: 14).foregroundStyle(t.accent)
        } else if entry.isDir {
            FolderGraphic().frame(width: 18)
        } else {
            LMIcon(entry.badge.kind.symbol, size: 13).foregroundStyle(Color(hex: entry.badge.color.value(dark: t.dark)))
        }
    }
}

/// 骨架行。
public struct SkeletonRow: View {
    let index: Int
    let layout: ColumnLayout
    let available: CGFloat
    @Environment(\.lmTheme) private var t
    public init(index: Int, layout: ColumnLayout, available: CGFloat) {
        self.index = index
        self.layout = layout
        self.available = available
    }
    public var body: some View {
        HStack(spacing: 0) {
            ForEach(layout.visible, id: \.self) { c in
                let w = c == .name ? CGFloat(layout.nameWidth(available: Double(available))) : CGFloat(layout.width(c))
                HStack(spacing: 8) {
                    if c == .name { RoundedRectangle(cornerRadius: 4).fill(t.surface2).frame(width: 18, height: 18) }
                    RoundedRectangle(cornerRadius: 4).fill(t.surface2)
                        .frame(width: (w - 40) * (c == .name ? [0.6, 0.45, 0.7, 0.5][index % 4] : 0.6), height: 9)
                    Spacer(minLength: 0)
                }
                .padding(.horizontal, 10)
                .frame(width: w)
            }
        }
        .frame(height: t.rowHeight)
        .modifier(Shimmer())
    }
}
