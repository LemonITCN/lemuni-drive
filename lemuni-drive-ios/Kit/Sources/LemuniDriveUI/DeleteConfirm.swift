import LemuniDriveKit
import SwiftUI

// 删除确认框（docs/spec.md §8.3「删除确认」）：「移到回收站」（默认）、「彻底删除」、「取消」。
// 存储用 LemuniDrive 模拟的回收站时，「移到回收站」旁有说明图标 i，点按展开说明；网盘自带回收站不显示。
// 纯 SwiftUI：App 里作为小 sheet 弹出，离屏自测（lemuni-ios-selftest）画的也是这一个视图。

public struct DeleteConfirmView: View {
    let plan: DeletePlan
    /// 选了哪个：true 为彻底删除。
    let onDelete: (Bool) -> Void
    let onCancel: () -> Void
    @State private var infoShown: Bool
    @Environment(\.lmTheme) private var t
    @Environment(\.lmStatic) private var isStatic

    /// infoShown：说明一开始是否展开（自测用）。
    public init(plan: DeletePlan, infoShown: Bool = false, onDelete: @escaping (Bool) -> Void, onCancel: @escaping () -> Void) {
        self.plan = plan
        self.onDelete = onDelete
        self.onCancel = onCancel
        _infoShown = State(initialValue: infoShown)
    }

    public var body: some View {
        if isStatic {
            content
        } else {
            // 手机中号 sheet 放不下（说明展开、字号放大）时可以滚动
            ViewThatFits(in: .vertical) {
                content
                ScrollView { content }
            }
        }
    }

    private var content: some View {
        VStack(alignment: .leading, spacing: 14) {
            header
            if !plan.notice.isEmpty { notice }
            if plan.showsTrash { trashOption }
            if infoShown && plan.showsInfo { infoBox }
            if plan.showsPurge { purgeOption }
            cancelButton
        }
        .padding(20)
        .frame(maxWidth: .infinity, alignment: .topLeading)
    }

    private var header: some View {
        HStack(alignment: .center, spacing: 12) {
            LMIcon("trash", size: 16)
                .foregroundStyle(t.danger)
                .frame(width: 36, height: 36)
                .background(t.danger.opacity(t.dark ? 0.18 : 0.10), in: Circle())
            Text(plan.title)
                .font(.system(size: 17, weight: .semibold))
                .foregroundStyle(t.fg)
                .lineLimit(2)
                .truncationMode(.middle)
                .fixedSize(horizontal: false, vertical: true)
            Spacer(minLength: 0)
        }
    }

    private var notice: some View {
        HStack(alignment: .top, spacing: 8) {
            LMIcon("exclamationmark.triangle", size: 13).foregroundStyle(t.warn).padding(.top, 1)
            Text(plan.notice)
                .font(.system(size: 13))
                .foregroundStyle(t.fg)
                .fixedSize(horizontal: false, vertical: true)
            Spacer(minLength: 0)
        }
        .padding(12)
        .background(t.warnSoft, in: RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous))
    }

    // MARK: 选项

    private var trashOption: some View {
        option(symbol: "trash", symbolColor: t.accentInk, title: plan.trashTitle, titleColor: t.fg, note: plan.trashNote,
               primary: true, trailingSpace: plan.showsInfo) { onDelete(false) }
            .keyboardShortcut(.defaultAction)
            .overlay(alignment: .trailing) {
                if plan.showsInfo {
                    Button { withAnimation(.easeOut(duration: 0.15)) { infoShown.toggle() } } label: {
                        Image(systemName: infoShown ? "info.circle.fill" : "info.circle")
                            .font(.system(size: 17))
                            .foregroundStyle(infoShown ? t.accentInk : t.fg2)
                            .frame(width: 44, height: 44)
                            .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .padding(.trailing, 4)
                    .accessibilityLabel(T("关于这个回收站", "About this trash"))
                }
            }
    }

    private var purgeOption: some View {
        option(symbol: "xmark.bin", symbolColor: t.danger, title: plan.purgeTitle, titleColor: t.danger, note: plan.purgeNote,
               primary: false, trailingSpace: false) { onDelete(true) }
    }

    private func option(symbol: String, symbolColor: Color, title: String, titleColor: Color, note: String,
                        primary: Bool, trailingSpace: Bool, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            HStack(alignment: .center, spacing: 12) {
                LMIcon(symbol, size: 16)
                    .foregroundStyle(symbolColor)
                    .frame(width: 24)
                VStack(alignment: .leading, spacing: 3) {
                    Text(title)
                        .font(.system(size: 15, weight: .semibold))
                        .foregroundStyle(titleColor)
                    Text(note)
                        .font(.system(size: 12.5))
                        .foregroundStyle(t.fg2)
                        .fixedSize(horizontal: false, vertical: true)
                        .multilineTextAlignment(.leading)
                }
                Spacer(minLength: 0)
            }
            .padding(.leading, 14)
            .padding(.trailing, trailingSpace ? 48 : 14)
            .padding(.vertical, 12)
            .frame(maxWidth: .infinity, minHeight: 58, alignment: .leading)
            .lmCard(t, selected: primary, shadow: false)
            .contentShape(RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusCard)))
        }
        .buttonStyle(.plain)
    }

    private var infoBox: some View {
        Text(plan.infoText)
            .font(.system(size: 12.5))
            .foregroundStyle(t.fg2)
            .lineSpacing(2)
            .fixedSize(horizontal: false, vertical: true)
            .padding(12)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(t.surface2, in: RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous))
    }

    private var cancelButton: some View {
        Button(action: onCancel) {
            Text(plan.cancelTitle)
                .font(.system(size: 15, weight: .medium))
                .foregroundStyle(t.fg)
                .frame(maxWidth: .infinity, minHeight: 44)
                .background(t.surface2, in: RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusControl), style: .continuous))
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .keyboardShortcut(.cancelAction)
    }
}
