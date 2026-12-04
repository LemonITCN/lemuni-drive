import LemuniDriveKit
import SwiftUI

// 侧栏（docs/design.md §2）：「存储」分组每个存储一张小卡片 + 末尾「添加存储」虚线按钮；
// 「活动」分组：传输（进行中数量徽标）、回收站；底部身份 + 齿轮。没有「全部文件」。

public struct SidebarActivity: Identifiable, Equatable {
    public let id: String
    public let symbol: String
    public let title: String
    public let badge: String?
    public init(id: String, symbol: String, title: String, badge: String? = nil) {
        self.id = id
        self.symbol = symbol
        self.title = title
        self.badge = badge
    }
}

public struct SidebarContent: View {
    let storages: [StorageCardData]
    let selectedStorage: String?
    let activities: [SidebarActivity]
    let selectedActivity: String?
    let identity: String
    let onStorage: (StorageCardData) -> Void
    let onAdd: () -> Void
    let onActivity: (SidebarActivity) -> Void
    let onSettings: () -> Void
    var decorate: (StorageCardData, AnyView) -> AnyView
    var loading: Bool
    var showFooter: Bool
    @Environment(\.lmTheme) private var t
    @Environment(\.lmStatic) private var isStatic

    public init(storages: [StorageCardData], selectedStorage: String?, activities: [SidebarActivity], selectedActivity: String?,
                identity: String, loading: Bool = false, footer: Bool = true,
                onStorage: @escaping (StorageCardData) -> Void, onAdd: @escaping () -> Void,
                onActivity: @escaping (SidebarActivity) -> Void, onSettings: @escaping () -> Void,
                decorate: @escaping (StorageCardData, AnyView) -> AnyView = { $1 }) {
        self.storages = storages
        self.selectedStorage = selectedStorage
        self.activities = activities
        self.selectedActivity = selectedActivity
        self.identity = identity
        self.loading = loading
        self.showFooter = footer
        self.onStorage = onStorage
        self.onAdd = onAdd
        self.onActivity = onActivity
        self.onSettings = onSettings
        self.decorate = decorate
    }

    public var body: some View {
        VStack(spacing: 0) {
            if isStatic {
                groups.frame(maxHeight: .infinity, alignment: .top)
            } else {
                ScrollView { groups }
            }
            if showFooter { footer }
        }
        .background(t.side)
    }

    private var groups: some View {
        VStack(alignment: .leading, spacing: 8) {
            // 手机上没有「活动」分组（在标签栏里），页面标题就是「存储」，不再重复分组标题
            if !activities.isEmpty { GroupTitle(T("存储", "Storage")).padding(.top, 8) }
            if loading && storages.isEmpty {
                ForEach(0..<3, id: \.self) { _ in
                    RoundedRectangle(cornerRadius: CGFloat(Tokens.radiusCard)).fill(t.surface2).frame(height: 58).modifier(Shimmer())
                }
            }
            ForEach(storages) { s in
                decorate(s, AnyView(
                    StorageCardView(s, selected: s.name == selectedStorage)
                        .onTapGesture { onStorage(s) }
                        .accessibilityAddTraits(.isButton)
                ))
            }
            Button(action: onAdd) { AddStorageTile() }.buttonStyle(.plain)
            if !activities.isEmpty { GroupTitle(T("活动", "Activity")).padding(.top, 16) }
            ForEach(activities) { a in
                Button { onActivity(a) } label: {
                    SidebarRow(symbol: a.symbol, title: a.title, badge: a.badge, selected: a.id == selectedActivity)
                }
                .buttonStyle(.plain)
            }
        }
        .padding(.horizontal, 12)
        .padding(.bottom, 16)
    }

    private var footer: some View {
        HStack(spacing: 10) {
            ZStack {
                Circle().fill(t.accentSoft)
                LMIcon("person", size: 13).foregroundStyle(t.accentInk)
            }
            .frame(width: 28, height: 28)
            Text(identity).font(.system(size: 13)).foregroundStyle(t.fg2).lineLimit(1)
            Spacer(minLength: 0)
            IconButton("gearshape", label: T("设置", "Settings"), action: onSettings)
        }
        .padding(.horizontal, 14)
        .frame(height: 52)
        .overlay(alignment: .top) { Rectangle().fill(t.line).frame(height: 1) }
        .background(t.side)
    }
}

/// 传输浮层（主区右下角）：进行中的数量与总进度，点开传输页。
public struct TransferFloat: View {
    let count: Int
    let fraction: Double?
    let onTap: () -> Void
    @Environment(\.lmTheme) private var t
    public init(count: Int, fraction: Double?, onTap: @escaping () -> Void) {
        self.count = count
        self.fraction = fraction
        self.onTap = onTap
    }
    public var body: some View {
        Button(action: onTap) {
            HStack(spacing: 10) {
                ZStack {
                    Circle().stroke(t.line, lineWidth: 3)
                    Circle().trim(from: 0, to: fraction ?? 0.25).stroke(t.accent, style: StrokeStyle(lineWidth: 3, lineCap: .round))
                        .rotationEffect(.degrees(-90))
                }
                .frame(width: 22, height: 22)
                Text(T("\(count) 项传输中", count == 1 ? "1 transfer" : "\(count) transfers"))
                    .font(.system(size: 13, weight: .medium))
                    .foregroundStyle(t.fg)
                LMIcon("chevron.up", size: 11).foregroundStyle(t.fg3)
            }
            .padding(.horizontal, 14)
            .frame(height: 40)
            .lmCard(t, radius: 20)
        }
        .buttonStyle(.plain)
    }
}
