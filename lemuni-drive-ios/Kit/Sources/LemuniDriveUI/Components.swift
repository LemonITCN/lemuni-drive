import LemuniDriveKit
import SwiftUI

// 基础组件：品牌方块、状态徽标、按钮、分段选择、滑块、开关、面包屑、搜索胶囊。
// 都用形状自己画（不用系统分段控件 / 滑块），七端外观一致，离屏渲染也画得出来。

/// 线性图标（SF Symbols 的常规字重，近似 1.7 粗细的线性图标）。
public struct LMIcon: View {
    let name: String
    let size: CGFloat
    public init(_ name: String, size: CGFloat = 15) { self.name = name; self.size = size }
    public var body: some View {
        Image(systemName: name).font(.system(size: size, weight: .regular))
    }
}

/// 存储的品牌色方块：两字以内缩写。
public struct BrandTile: View {
    let driver: String
    let name: String
    let isRemote: Bool
    var size: CGFloat = 32

    public init(driver: String, name: String, isRemote: Bool = false, size: CGFloat = 32) {
        self.driver = driver
        self.name = name
        self.isRemote = isRemote
        self.size = size
    }

    public var body: some View {
        let abbr = isRemote ? "" : DriverBrand.abbreviation(driver: driver, name: name)
        RoundedRectangle(cornerRadius: size * 0.28, style: .continuous)
            .fill(Color(hex: isRemote ? 0x5E6B63 : DriverBrand.color(driver)))
            .frame(width: size, height: size)
            .overlay {
                if isRemote {
                    LMIcon("server.rack", size: size * 0.45).foregroundStyle(.white)
                } else {
                    Text(abbr)
                        .font(.system(size: abbr.count >= 3 ? size * 0.3 : size * 0.36, weight: .semibold))
                        .foregroundStyle(.white)
                        .minimumScaleFactor(0.6)
                        .lineLimit(1)
                        .padding(.horizontal, 2)
                }
            }
    }
}

/// 胶囊徽标。
public struct Pill: View {
    let text: String
    let fg: Color
    let bg: Color
    public init(_ text: String, fg: Color, bg: Color) { self.text = text; self.fg = fg; self.bg = bg }
    public var body: some View {
        Text(text)
            .font(.system(size: 11, weight: .medium))
            .lineLimit(1)
            .padding(.horizontal, 7)
            .padding(.vertical, 2)
            .foregroundStyle(fg)
            .background(bg, in: Capsule())
    }
}

/// 存储状态徽标：需要重新登录 = warn，不可用 = danger，已停用 = 灰。
public struct StorageStatusPill: View {
    let status: String
    @Environment(\.lmTheme) private var t
    public init(status: String) { self.status = status }
    public var body: some View {
        if StorageStatus.needsLogin(status) {
            Pill(T("需要重新登录", "Sign in"), fg: t.warn, bg: t.warnSoft)
        } else if StorageStatus.isError(status) {
            Pill(T("不可用", "Unavailable"), fg: t.danger, bg: t.danger.opacity(0.14))
        } else if status == "disabled" {
            Pill(T("已停用", "Disabled"), fg: t.fg2, bg: t.surface2)
        }
    }
}

/// 细进度条（容量条、顶栏刷新条）。
public struct Meter: View {
    let value: Double
    var height: CGFloat = 4
    var color: Color?
    @Environment(\.lmTheme) private var t
    public init(value: Double, height: CGFloat = 4, color: Color? = nil) { self.value = value; self.height = height; self.color = color }
    public var body: some View {
        GeometryReader { g in
            ZStack(alignment: .leading) {
                Capsule().fill(t.line)
                Capsule().fill(color ?? (value > 0.9 ? t.danger : t.accent))
                    .frame(width: max(height, g.size.width * min(1, max(0, value))))
            }
        }
        .frame(height: height)
    }
}

/// 不确定进度的细条（顶栏后台刷新）。
public struct IndeterminateBar: View {
    @Environment(\.lmTheme) private var t
    @State private var phase: CGFloat = 0
    public init() {}
    public var body: some View {
        GeometryReader { g in
            Capsule().fill(t.accent)
                .frame(width: g.size.width * 0.3, height: 2)
                .offset(x: (g.size.width * 1.3) * phase - g.size.width * 0.3)
        }
        .frame(height: 2)
        .clipped()
        .onAppear {
            withAnimation(.linear(duration: 1.1).repeatForever(autoreverses: false)) { phase = 1 }
        }
    }
}

/// 图标按钮（工具栏）。
public struct IconButton: View {
    let symbol: String
    let label: String
    var active = false
    var enabled = true
    let action: () -> Void
    @Environment(\.lmTheme) private var t

    public init(_ symbol: String, label: String, active: Bool = false, enabled: Bool = true, action: @escaping () -> Void) {
        self.symbol = symbol
        self.label = label
        self.active = active
        self.enabled = enabled
        self.action = action
    }

    public var body: some View {
        Button(action: action) {
            LMIcon(symbol, size: 15)
                .frame(width: 32, height: 32)
                .foregroundStyle(enabled ? (active ? t.accentInk : t.fg2) : t.fg3.opacity(0.6))
                .background(active ? t.accentSoft : .clear, in: RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous))
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .disabled(!enabled)
        .accessibilityLabel(label)
    }
}

/// 分段选择（视图切换、外观选项）。
public struct Segmented<V: Hashable>: View {
    public struct Option {
        let value: V
        let title: String?
        let symbol: String?
        public init(_ value: V, title: String? = nil, symbol: String? = nil) {
            self.value = value
            self.title = title
            self.symbol = symbol
        }
    }

    let options: [Option]
    let selection: V
    let onSelect: (V) -> Void
    var compact = false
    @Environment(\.lmTheme) private var t

    public init(_ options: [Option], selection: V, compact: Bool = false, onSelect: @escaping (V) -> Void) {
        self.options = options
        self.selection = selection
        self.compact = compact
        self.onSelect = onSelect
    }

    public var body: some View {
        HStack(spacing: 2) {
            ForEach(Array(options.enumerated()), id: \.offset) { _, o in
                let on = o.value == selection
                Button { onSelect(o.value) } label: {
                    HStack(spacing: 6) {
                        if let s = o.symbol { LMIcon(s, size: 13) }
                        if let title = o.title { Text(title).font(.system(size: 13, weight: on ? .semibold : .regular)).lineLimit(1) }
                    }
                    .padding(.horizontal, compact ? 8 : 12)
                    .frame(minWidth: compact ? 30 : nil)
                    .frame(height: compact ? 26 : 30)
                    .frame(maxWidth: compact ? nil : .infinity)
                    .foregroundStyle(on ? t.accentInk : t.fg2)
                    .background {
                        if on {
                            RoundedRectangle(cornerRadius: 6, style: .continuous).fill(t.surface)
                                .shadow(color: .black.opacity(t.dark ? 0.4 : 0.08), radius: 1.5, y: 1)
                        }
                    }
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityAddTraits(on ? .isSelected : [])
                .accessibilityLabel(o.title ?? o.symbol ?? "")
            }
        }
        .padding(2)
        .background(t.surface2, in: RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous).strokeBorder(t.line))
    }
}

/// 滑块（卡片大小）：自己画，拖动与点按都可以。
public struct LMSlider: View {
    @Binding var value: Double
    let range: ClosedRange<Double>
    var onEditingEnded: (() -> Void)?
    @Environment(\.lmTheme) private var t

    public init(value: Binding<Double>, range: ClosedRange<Double>, onEditingEnded: (() -> Void)? = nil) {
        _value = value
        self.range = range
        self.onEditingEnded = onEditingEnded
    }

    public var body: some View {
        GeometryReader { g in
            let w = max(1, g.size.width - 16)
            let f = (min(range.upperBound, max(range.lowerBound, value)) - range.lowerBound) / (range.upperBound - range.lowerBound)
            ZStack(alignment: .leading) {
                Capsule().fill(t.line).frame(height: 4).padding(.horizontal, 8)
                Capsule().fill(t.accent).frame(width: 8 + w * f, height: 4)
                Circle().fill(t.surface)
                    .overlay(Circle().strokeBorder(t.line))
                    .shadow(color: .black.opacity(t.dark ? 0.5 : 0.15), radius: 2, y: 1)
                    .frame(width: 16, height: 16)
                    .offset(x: w * f)
            }
            .frame(maxHeight: .infinity)
            .contentShape(Rectangle())
            .gesture(DragGesture(minimumDistance: 0).onChanged { v in
                let p = min(1, max(0, (v.location.x - 8) / w))
                value = range.lowerBound + p * (range.upperBound - range.lowerBound)
            }.onEnded { _ in onEditingEnded?() })
        }
        .frame(height: 24)
        .accessibilityElement()
        .accessibilityValue("\(Int(value))")
        .accessibilityAdjustableAction { dir in
            switch dir {
            case .increment: value = min(range.upperBound, value + 16)
            case .decrement: value = max(range.lowerBound, value - 16)
            @unknown default: break
            }
        }
    }
}

/// 开关（自己画的胶囊开关）。
public struct LMSwitch: View {
    let on: Bool
    let onChange: (Bool) -> Void
    @Environment(\.lmTheme) private var t
    public init(_ on: Bool, onChange: @escaping (Bool) -> Void) { self.on = on; self.onChange = onChange }
    public var body: some View {
        Button { onChange(!on) } label: {
            Capsule()
                .fill(on ? t.accent : t.line)
                .frame(width: 42, height: 24)
                .overlay(alignment: on ? .trailing : .leading) {
                    Circle().fill(.white).frame(width: 20, height: 20).padding(2)
                        .shadow(color: .black.opacity(0.15), radius: 1, y: 1)
                }
        }
        .buttonStyle(.plain)
        .accessibilityAddTraits(.isButton)
        .accessibilityValue(on ? "1" : "0")
    }
}

/// 面包屑：最后一段加粗带底色。
public struct Breadcrumbs: View {
    let crumbs: [Crumb]
    let onTap: (String) -> Void
    @Environment(\.lmTheme) private var t

    public init(_ crumbs: [Crumb], onTap: @escaping (String) -> Void) {
        self.crumbs = crumbs
        self.onTap = onTap
    }

    public var body: some View {
        HStack(spacing: 2) {
            ForEach(Array(crumbs.enumerated()), id: \.offset) { i, c in
                let last = i == crumbs.count - 1
                if i > 0 { LMIcon("chevron.right", size: 10).foregroundStyle(t.fg3) }
                Button { onTap(c.path) } label: {
                    Text(c.title)
                        .font(.system(size: 13, weight: last ? .semibold : .regular))
                        .foregroundStyle(last ? t.fg : t.fg2)
                        .lineLimit(1)
                        .truncationMode(.middle)
                        .padding(.horizontal, 8)
                        .padding(.vertical, 4)
                        .background(last ? t.surface2 : .clear, in: RoundedRectangle(cornerRadius: 6, style: .continuous))
                }
                .buttonStyle(.plain)
                .layoutPriority(last ? 1 : 0)
            }
        }
    }
}

/// 搜索胶囊。离屏渲染时只画占位文字。
public struct SearchCapsule: View {
    @Binding var text: String
    let prompt: String
    let onSubmit: () -> Void
    @Environment(\.lmTheme) private var t
    @Environment(\.lmStatic) private var isStatic

    public init(text: Binding<String>, prompt: String, onSubmit: @escaping () -> Void) {
        _text = text
        self.prompt = prompt
        self.onSubmit = onSubmit
    }

    public var body: some View {
        HStack(spacing: 6) {
            LMIcon("magnifyingglass", size: 13).foregroundStyle(t.fg3)
            if isStatic {
                Text(text.isEmpty ? prompt : text).font(.system(size: 13)).foregroundStyle(text.isEmpty ? t.fg3 : t.fg).lineLimit(1)
                Spacer(minLength: 0)
            } else {
                TextField(prompt, text: $text)
                    .font(.system(size: 13))
                    .textFieldStyle(.plain)
                    .onSubmit(onSubmit)
                    .submitLabel(.search)
                if !text.isEmpty {
                    Button { text = ""; onSubmit() } label: {
                        Image(systemName: "xmark.circle.fill").font(.system(size: 12)).foregroundStyle(t.fg3)
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel(T("清除", "Clear"))
                }
            }
        }
        .padding(.horizontal, 12)
        .frame(height: 32)
        .background(t.surface2, in: Capsule())
        .overlay(Capsule().strokeBorder(t.line))
    }
}
