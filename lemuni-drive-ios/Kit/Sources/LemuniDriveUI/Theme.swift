import LemuniDriveKit
import SwiftUI

// 设计令牌（docs/design.md §1）落到 SwiftUI：颜色按当前深浅色与用户选的强调色算出，经环境变量往下传。
// 这里只用纯 SwiftUI（iOS 与 macOS 都能编译），macOS 上的离屏自测（lemuni-ios-selftest）画的就是 App 里同一批视图。

public extension Color {
    init(hex: UInt32, opacity: Double = 1) {
        self.init(.sRGB,
                  red: Double((hex >> 16) & 0xFF) / 255,
                  green: Double((hex >> 8) & 0xFF) / 255,
                  blue: Double(hex & 0xFF) / 255,
                  opacity: opacity)
    }
}

public struct LMTheme: Equatable {
    public var dark: Bool
    public var accentChoice: AccentChoice
    public var density: Density

    public init(dark: Bool = false, accent: AccentChoice = .lime, density: Density = .comfortable) {
        self.dark = dark
        self.accentChoice = accent
        self.density = density
    }

    public func c(_ t: TokenPair) -> Color { Color(hex: t.value(dark: dark)) }

    public var bg: Color { c(Tokens.bg) }
    public var win: Color { c(Tokens.win) }
    public var side: Color { c(Tokens.side) }
    public var surface: Color { c(Tokens.surface) }
    public var surface2: Color { c(Tokens.surface2) }
    public var line: Color { c(Tokens.line) }
    public var fg: Color { c(Tokens.fg) }
    public var fg2: Color { c(Tokens.fg2) }
    public var fg3: Color { c(Tokens.fg3) }
    public var warn: Color { c(Tokens.warn) }
    public var warnSoft: Color { c(Tokens.warnSoft) }
    public var danger: Color { c(Tokens.danger) }

    var palette: AccentPalette { AccentPalette.of(accentChoice) }
    public var accent: Color { c(palette.accent) }
    public var accentSoft: Color { c(palette.soft) }
    public var accentInk: Color { c(palette.ink) }

    /// 卡片悬浮阴影（0 1 2 + 0 8 24，低不透明度；深色加深）。
    public var shadowNear: Color { .black.opacity(dark ? 0.35 : 0.05) }
    public var shadowFar: Color { .black.opacity(dark ? 0.35 : 0.06) }

    public var rowHeight: CGFloat { CGFloat(density.rowHeight) }
    public var cardPadding: CGFloat { CGFloat(density.cardPadding) }
}

private struct LMThemeKey: EnvironmentKey {
    static let defaultValue = LMTheme()
}

/// 离屏渲染（自测）时为 true：不用平台原生控件（输入框等在离屏渲染里画不出来），也不用滚动容器。
private struct LMStaticKey: EnvironmentKey {
    static let defaultValue = false
}

public extension EnvironmentValues {
    var lmTheme: LMTheme {
        get { self[LMThemeKey.self] }
        set { self[LMThemeKey.self] = newValue }
    }
    var lmStatic: Bool {
        get { self[LMStaticKey.self] }
        set { self[LMStaticKey.self] = newValue }
    }
}

/// 按当前深浅色与外观设置注入主题，并把系统控件的强调色设成用户选的颜色。
struct ThemeInjector: ViewModifier {
    let prefs: AppearancePrefs
    @Environment(\.colorScheme) private var scheme

    func body(content: Content) -> some View {
        let t = LMTheme(dark: scheme == .dark, accent: prefs.accent, density: prefs.density)
        content
            .environment(\.lmTheme, t)
            .tint(t.accent)
    }
}

public extension View {
    /// 根视图调用：外观设置（深浅色固定、强调色、密度）生效。
    func lmThemed(_ prefs: AppearancePrefs) -> some View {
        modifier(ThemeInjector(prefs: prefs))
            .preferredColorScheme(prefs.theme == .system ? nil : (prefs.theme == .dark ? .dark : .light))
    }

    /// 卡片外观：surface 底、line 描边、12 圆角、低阴影。
    func lmCard(_ t: LMTheme, radius: CGFloat = CGFloat(Tokens.radiusCard), selected: Bool = false, shadow: Bool = true) -> some View {
        self
            .background(selected ? t.accentSoft : t.surface, in: RoundedRectangle(cornerRadius: radius, style: .continuous))
            .overlay(
                RoundedRectangle(cornerRadius: radius, style: .continuous)
                    .strokeBorder(selected ? t.accent : t.line, lineWidth: selected ? 1.5 : 1)
            )
            .shadow(color: shadow ? t.shadowNear : .clear, radius: 1, y: 1)
            .shadow(color: shadow ? t.shadowFar : .clear, radius: 12, y: 8)
    }
}

/// 界面文字（与 App 的 L() 一致，跟着 KitText.english 走）。
public func T(_ zh: String, _ en: String) -> String { KitText.t(zh, en) }
