import LemuniDriveKit
import LemuniDriveUI
import SwiftUI

/// 设置 → 外观（docs/design.md §5）：界面在 LemuniDriveUI.AppearancePanel，改动立即生效并保存。
struct AppearanceView: View {
    @ObservedObject private var store = AppearanceStore.shared

    var body: some View {
        AppearancePanel(prefs: $store.prefs)
            .navigationTitle(L("外观", "Appearance"))
            .navigationBarTitleDisplayMode(.inline)
            // 设置在 iPad 上是弹出面板：在这里再注入一次主题，预览随改动即时变化
            .lmThemed(store.prefs)
    }
}
