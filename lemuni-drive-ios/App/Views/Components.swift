import LemuniDriveKit
import SwiftUI

/// 「i」说明：点开是气泡（说明文字不铺在界面上）。
struct InfoButton: View {
    let text: String
    @State private var shown = false

    init(_ text: String) { self.text = text }

    var body: some View {
        // 没有说明就不显示「i」（弹出内容不能为空）
        if !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty { button }
    }

    private var button: some View {
        Button {
            shown = true
        } label: {
            Image(systemName: "info.circle").foregroundStyle(.secondary)
        }
        .buttonStyle(.borderless)
        .accessibilityLabel(L("说明", "Info"))
        .popover(isPresented: $shown) {
            // 固定宽度、高度按内容撑开：只给 idealWidth 时气泡在部分系统上算出零尺寸，显示成空白
            Text(text)
                .font(.callout)
                .foregroundStyle(.primary)
                .multilineTextAlignment(.leading)
                .frame(width: 300, alignment: .leading)
                .fixedSize(horizontal: false, vertical: true)
                .padding(16)
                .presentationCompactAdaptationIfAvailable()
        }
    }
}

extension View {
    /// 删除确认框的 sheet 尺寸：手机为中号，iPad（iOS 18 起）按内容收成小窗。
    @ViewBuilder func deleteSheetSizing() -> some View {
        if #available(iOS 18, *) {
            self.frame(idealWidth: 420)
                .fixedSize(horizontal: false, vertical: true)
                .presentationDetents([.medium, .large])
                .presentationSizing(.fitted)
                .presentationDragIndicator(.visible)
        } else {
            self.presentationDetents([.medium, .large])
                .presentationDragIndicator(.visible)
        }
    }

    /// iOS 16.4 起气泡在手机上也保持气泡样式。
    @ViewBuilder func presentationCompactAdaptationIfAvailable() -> some View {
        if #available(iOS 16.4, *) {
            presentationCompactAdaptation(.popover)
        } else {
            self
        }
    }
}

/// 空列表 / 加载失败时的占位。
struct EmptyStateView: View {
    let symbol: String
    let title: String
    var detail: String?
    var action: (String, () -> Void)?

    var body: some View {
        VStack(spacing: 10) {
            Image(systemName: symbol)
                .font(.system(size: 38, weight: .light))
                .foregroundStyle(.tertiary)
            Text(title).font(.headline)
            if let detail {
                Text(detail).font(.subheadline).foregroundStyle(.secondary).multilineTextAlignment(.center)
            }
            if let (t, f) = action {
                Button(t, action: f).buttonStyle(.borderedProminent).padding(.top, 4)
            }
        }
        .padding(32)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }
}

/// 状态小标签。
struct StatusBadge: View {
    let text: String
    let color: Color

    var body: some View {
        Text(text)
            .font(.caption2.weight(.medium))
            .padding(.horizontal, 6)
            .padding(.vertical, 2)
            .foregroundStyle(color)
            .background(color.opacity(0.12), in: Capsule())
    }
}

/// 存储状态（根目录条目与存储列表共用）。
struct StorageStatusBadge: View {
    let status: String

    var body: some View {
        if StorageStatus.needsLogin(status) {
            StatusBadge(text: L("需要重新登录", "Sign-in required"), color: .orange)
        } else if StorageStatus.isError(status) {
            StatusBadge(text: L("不可用", "Unavailable"), color: .red)
        } else if status == "disabled" {
            StatusBadge(text: L("已停用", "Disabled"), color: .secondary)
        }
    }
}

/// 顶部提示条。
struct ToastView: View {
    let toast: AppModel.Toast

    var body: some View {
        HStack(spacing: 8) {
            Image(systemName: toast.isError ? "exclamationmark.triangle.fill" : "checkmark.circle.fill")
                .foregroundStyle(toast.isError ? Color.orange : Color.green)
            Text(toast.text).font(.subheadline).lineLimit(3)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 10)
        .background(.regularMaterial, in: Capsule())
        .shadow(color: .black.opacity(0.12), radius: 8, y: 2)
        .padding(.horizontal)
    }
}

/// 只读的等宽文本块（令牌、配置片段、恢复码），带复制按钮。
struct CodeBlock: View {
    let text: String
    var copyable = true

    var body: some View {
        VStack(alignment: .trailing, spacing: 6) {
            ScrollView(.horizontal, showsIndicators: false) {
                Text(text)
                    .font(.system(.footnote, design: .monospaced))
                    .textSelection(.enabled)
                    .fixedSize(horizontal: true, vertical: true)
                    .padding(10)
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(Color(.secondarySystemBackground), in: RoundedRectangle(cornerRadius: 8))
            if copyable {
                Button {
                    Clipboard.copy(text)
                } label: {
                    Label(L("复制", "Copy"), systemImage: "doc.on.doc")
                }
                .font(.footnote)
                .buttonStyle(.borderless)
            }
        }
    }
}

/// 带加载与错误状态的异步内容。
struct LoadState {
    var loading = false
    var error: String?
}

/// 一行「标题 + 值」。
struct ValueRow: View {
    let title: String
    let value: String
    var mono = false

    var body: some View {
        HStack(alignment: .firstTextBaseline) {
            Text(title).foregroundStyle(.secondary)
            Spacer(minLength: 12)
            Text(value)
                .font(mono ? .system(.footnote, design: .monospaced) : .body)
                .multilineTextAlignment(.trailing)
                .textSelection(.enabled)
        }
    }
}
