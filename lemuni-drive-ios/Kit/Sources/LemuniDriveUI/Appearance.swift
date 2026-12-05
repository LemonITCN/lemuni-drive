import LemuniDriveKit
import SwiftUI

// 设置 → 外观（docs/design.md §5）：强调色五种、外观（跟随系统 / 浅色 / 深色）、密度、默认视图与卡片大小、
// 隐藏文件与扩展名。改动立即生效，上方有实时预览。iOS 没有系统强调色可跟随，所以不提供「跟随系统强调色」。

public extension AccentChoice {
    var title: String {
        switch self {
        case .lime: return T("柠檬绿", "Lime")
        case .ocean: return T("海蓝", "Ocean")
        case .indigo: return T("靛紫", "Indigo")
        case .coral: return T("珊瑚橙", "Coral")
        case .graphite: return T("石墨", "Graphite")
        }
    }
}

public struct AppearancePanel: View {
    @Binding var prefs: AppearancePrefs
    @Environment(\.lmTheme) private var t
    @Environment(\.lmStatic) private var isStatic

    public init(prefs: Binding<AppearancePrefs>) { _prefs = prefs }

    public var body: some View {
        let content = VStack(alignment: .leading, spacing: 16) {
            preview
            section(T("强调色", "Accent Color")) {
                HStack(spacing: 14) {
                    ForEach(AccentChoice.allCases, id: \.self) { c in swatch(c) }
                    Spacer(minLength: 0)
                }
                .padding(.vertical, 4)
            }
            section(T("外观", "Appearance")) {
                Segmented([.init(ThemeChoice.system, title: T("跟随系统", "System"), symbol: "circle.lefthalf.filled"),
                           .init(ThemeChoice.light, title: T("浅色", "Light"), symbol: "sun.max"),
                           .init(ThemeChoice.dark, title: T("深色", "Dark"), symbol: "moon")],
                          selection: prefs.theme) { prefs.theme = $0 }
            }
            section(T("密度", "Density")) {
                Segmented([.init(Density.comfortable, title: T("舒适", "Comfortable")), .init(Density.compact, title: T("紧凑", "Compact"))],
                          selection: prefs.density) { prefs.density = $0 }
            }
            section(T("新目录默认", "New Folders Open In")) {
                VStack(alignment: .leading, spacing: 12) {
                    Segmented([.init(ViewMode.cards, title: T("卡片", "Cards"), symbol: "square.grid.2x2"),
                               .init(ViewMode.list, title: T("列表", "List"), symbol: "list.bullet")],
                              selection: prefs.defaultView) { prefs.defaultView = $0 }
                    HStack(spacing: 10) {
                        Text(T("卡片大小", "Card size")).font(.system(size: 13)).foregroundStyle(t.fg2)
                        LMSlider(value: Binding(get: { prefs.defaultCardSize }, set: { prefs.defaultCardSize = CardSize.clamp($0.rounded()) }),
                                 range: CardSize.min...CardSize.max)
                        Text("\(Int(prefs.defaultCardSize))").font(.system(size: 12).monospacedDigit()).foregroundStyle(t.fg3).frame(width: 32, alignment: .trailing)
                    }
                }
            }
            section(T("文件", "Files")) {
                VStack(spacing: 0) {
                    toggleRow(T("显示隐藏文件", "Show hidden files"), T("名字以「.」开头的文件与文件夹", "Names starting with a dot"), prefs.showHidden) { prefs.showHidden = $0 }
                    Rectangle().fill(t.line).frame(height: 1).padding(.vertical, 10)
                    toggleRow(T("显示文件扩展名", "Show file extensions"), T("例如「报告.pdf」中的「.pdf」", "For example “.pdf” in “Report.pdf”"), prefs.showExtensions) { prefs.showExtensions = $0 }
                }
            }
        }
        .padding(16)
        if isStatic {
            content.frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .top).background(t.win)
        } else {
            ScrollView { content }.background(t.win)
        }
    }

    private func section<C: View>(_ title: String, @ViewBuilder _ content: () -> C) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            GroupTitle(title)
            content()
                .padding(14)
                .frame(maxWidth: .infinity, alignment: .leading)
                .lmCard(t, shadow: false)
        }
    }

    private func swatch(_ c: AccentChoice) -> some View {
        let on = prefs.accent == c
        let col = Color(hex: AccentPalette.of(c).accent.value(dark: t.dark))
        return Button { prefs.accent = c } label: {
            VStack(spacing: 6) {
                ZStack {
                    Circle().fill(col).frame(width: 30, height: 30)
                    if on { Image(systemName: "checkmark").font(.system(size: 12, weight: .bold)).foregroundStyle(.white) }
                }
                .padding(3)
                .overlay(Circle().strokeBorder(on ? col : .clear, lineWidth: 2))
                Text(c.title).font(.system(size: 11, weight: on ? .semibold : .regular)).foregroundStyle(on ? t.fg : t.fg2).lineLimit(1)
            }
            .frame(minWidth: 52)
        }
        .buttonStyle(.plain)
        .accessibilityLabel(c.title)
        .accessibilityAddTraits(on ? .isSelected : [])
    }

    private func toggleRow(_ title: String, _ detail: String, _ on: Bool, _ set: @escaping (Bool) -> Void) -> some View {
        HStack(spacing: 12) {
            VStack(alignment: .leading, spacing: 2) {
                Text(title).font(.system(size: 14)).foregroundStyle(t.fg)
                Text(detail).font(.system(size: 12)).foregroundStyle(t.fg3)
            }
            Spacer(minLength: 0)
            LMSwitch(on, onChange: set)
        }
        .accessibilityElement(children: .combine)
    }

    /// 实时预览：两张卡片 + 两行列表，跟着强调色、密度、卡片大小变化。
    private var preview: some View {
        let sample: [EntryVM] = [
            EntryVM(["path": "/p/a", "name": JSON(T("项目资料", "Projects")), "is_dir": true, "mod_time": "2026-11-28T09:30:00Z"], showExtensions: prefs.showExtensions),
            EntryVM(["path": "/p/b", "name": JSON(T("季度报告.pdf", "Quarterly report.pdf")), "size": 2_480_000, "mod_time": "2026-12-01T15:10:00Z"], showExtensions: prefs.showExtensions),
        ]
        let w = CGFloat(min(prefs.defaultCardSize, 150))
        let cards = HStack(alignment: .top, spacing: 12) {
            FileCard(entry: sample[0], width: w, selected: true)
            FileCard(entry: sample[1], width: w)
        }
        let rows = VStack(spacing: 0) {
            ForEach(Array(sample.enumerated()), id: \.offset) { i, e in
                ListRow(entry: e, layout: ColumnLayout(visible: [.name, .size]), available: 300, index: i, selected: i == 0)
            }
        }
        .frame(width: 300, alignment: .leading)
        .clipped()
        .lmCard(t, shadow: false)
        return ViewThatFits(in: .horizontal) {
            HStack(alignment: .top, spacing: 12) { cards; rows; Spacer(minLength: 0) }
            VStack(alignment: .leading, spacing: 12) { cards; rows }
        }
        .padding(14)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(t.bg, in: RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusCard), style: .continuous))
        .environment(\.lmTheme, LMTheme(dark: t.dark, accent: prefs.accent, density: prefs.density))
    }
}
