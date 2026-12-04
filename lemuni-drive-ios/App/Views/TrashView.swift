import LemuniDriveKit
import SwiftUI

/// 回收站（对照 Web TrashView）：按存储筛选，还原（冲突策略），永久删除，到期时间。
struct TrashView: View {
    @EnvironmentObject var model: AppModel
    @State private var items: [JSON] = []
    @State private var storages: [JSON] = []
    @State private var storage = ""
    @State private var state = LoadState()
    @State private var purging: [JSON]?
    @State private var conflictFor: JSON?

    var body: some View {
        List {
            if storages.count > 1 {
                Picker(L("存储", "Storage"), selection: $storage) {
                    Text(L("全部存储", "All Storage")).tag("")
                    ForEach(storages, id: \.self["name"].str) { s in Text(s["name"].str).tag(s["name"].str) }
                }
            }
            ForEach(items, id: \.self["id"].str) { t in
                row(t)
                    .swipeActions(edge: .leading) {
                        Button { restore(t, conflict: "error") } label: { Label(L("还原", "Restore"), systemImage: "arrow.uturn.backward") }.tint(.blue)
                    }
                    .swipeActions(edge: .trailing) {
                        Button(role: .destructive) { purging = [t] } label: { Label(L("永久删除", "Delete Permanently"), systemImage: "xmark.bin") }
                    }
                    .contextMenu {
                        Button { restore(t, conflict: "error") } label: { Label(L("还原", "Restore"), systemImage: "arrow.uturn.backward") }
                        Button { restore(t, conflict: "rename") } label: { Label(L("还原为副本", "Restore as Copy"), systemImage: "doc.on.doc") }
                        Button { restore(t, conflict: "overwrite") } label: { Label(L("还原并覆盖", "Restore and Replace"), systemImage: "arrow.triangle.2.circlepath") }
                        Divider()
                        Button(role: .destructive) { purging = [t] } label: { Label(L("永久删除", "Delete Permanently"), systemImage: "xmark.bin") }
                    }
            }
        }
        .overlay {
            if let e = state.error, items.isEmpty {
                EmptyStateView(symbol: "exclamationmark.triangle", title: L("无法读取回收站", "Couldn't load the trash"), detail: e)
            } else if !state.loading && items.isEmpty {
                EmptyStateView(symbol: "trash", title: L("回收站是空的", "Trash is empty"))
            } else if state.loading && items.isEmpty {
                ProgressView()
            }
        }
        .navigationTitle(L("回收站", "Trash"))
        .toolbar {
            ToolbarItem(placement: .primaryAction) {
                InfoButton(L("删除的文件默认保留 30 天（可在设置里修改），之后自动清空。网盘用自己的回收站，其他存储移到隐藏目录 .lemuni-trash。",
                             "Deleted files are kept for 30 days by default (change it in Settings), then removed. Cloud drives use their own trash; other storage keeps items in a hidden .lemuni-trash folder."))
            }
        }
        .refreshable { await load() }
        .task { await load() }
        .onChange(of: storage) { _ in Task { await load() } }
        .confirmationDialog(L("永久删除后无法恢复。", "This can't be undone."), isPresented: Binding(get: { purging != nil }, set: { if !$0 { purging = nil } }),
                            titleVisibility: .visible) {
            Button(L("永久删除", "Delete Permanently"), role: .destructive) { purge() }
        }
        .confirmationDialog(L("原位置已有同名项目", "An item already exists at the original location"),
                            isPresented: Binding(get: { conflictFor != nil }, set: { if !$0 { conflictFor = nil } }), titleVisibility: .visible,
                            presenting: conflictFor) { t in
            Button(L("还原为副本", "Restore as Copy")) { restore(t, conflict: "rename") }
            Button(L("覆盖", "Replace"), role: .destructive) { restore(t, conflict: "overwrite") }
        }
    }

    private func row(_ t: JSON) -> some View {
        let name = Paths.base(t["path"].str)
        let kind = FileKind.of(name: name, isDir: t["is_dir"].bool)
        return HStack(spacing: 12) {
            Image(systemName: kind.symbol).font(.title3).foregroundStyle(.secondary).frame(width: 30)
            VStack(alignment: .leading, spacing: 2) {
                Text(name).lineLimit(1).truncationMode(.middle)
                Text(Paths.parent(t["path"].str)).font(.caption).foregroundStyle(.secondary).lineLimit(1).truncationMode(.head)
                HStack(spacing: 6) {
                    if !t["is_dir"].bool { Text(Fmt.bytes(t["size"].int64)) }
                    Text(L("删除于 \(Fmt.relative(t["deleted_at"].date))", "Deleted \(Fmt.relative(t["deleted_at"].date))"))
                    if let e = t["expires_at"].date { Text(L("\(Fmt.relative(e))清除", "Removed \(Fmt.relative(e))")) }
                }
                .font(.caption2).foregroundStyle(.tertiary)
            }
        }
    }

    private func load() async {
        state.loading = true
        defer { state.loading = false }
        if storages.isEmpty { storages = (try? await model.client.get("/storages"))?.items ?? [] }
        do {
            let r = try await model.client.get("/trash", ["storage": storage.isEmpty ? nil : storage, "limit": "1000"])
            items = r.items.sorted { ($0["deleted_at"].date ?? .distantPast) > ($1["deleted_at"].date ?? .distantPast) }
            state.error = nil
        } catch {
            state.error = errorText(error)
        }
    }

    private func restore(_ t: JSON, conflict: String) {
        Task {
            do {
                _ = try await model.client.post("/trash/\(LemuniClient.encode(t["id"].str))/restore", ["conflict": JSON(conflict)], timeout: 120)
                model.show(L("已还原", "Restored"))
                model.notifyChanged(Paths.parent(t["path"].str))
                await load()
            } catch let e as APIError where e.status == 409 && conflict == "error" {
                conflictFor = t
            } catch {
                model.fail(error)
            }
        }
    }

    private func purge() {
        guard let list = purging else { return }
        purging = nil
        model.run {
            for t in list { _ = try await model.client.delete("/trash/\(LemuniClient.encode(t["id"].str))") }
            await load()
        }
    }
}
