import LemuniDriveKit
import SwiftUI

/// 传输（对照 Web TransfersView）：进行中 / 已完成 / 失败；内核传输任务（/tasks + 事件）与 App 里的上传下载合在一起显示。
struct TransfersView: View {
    @EnvironmentObject var model: AppModel
    @EnvironmentObject var transfers: LocalTransfers
    @State private var filter = Filter.active

    enum Filter: String, CaseIterable, Identifiable {
        case active, done, failed
        var id: String { rawValue }
        var title: String {
            switch self {
            case .active: return L("进行中", "Active")
            case .done: return L("已完成", "Completed")
            case .failed: return L("失败", "Failed")
            }
        }
    }

    private var kernelTasks: [JSON] {
        model.tasks.filter { t in
            switch filter {
            case .active: return TaskState.isActive(t)
            case .done: return TaskState.isDone(t)
            case .failed: return TaskState.isFailed(t)
            }
        }
        .sorted { ($0["created"].date ?? .distantPast) > ($1["created"].date ?? .distantPast) }
    }

    private var localItems: [LocalTransfers.Item] {
        transfers.items.filter { i in
            switch filter {
            case .active: return i.state == .running
            case .done: return i.state == .done
            case .failed: return i.state == .failed || i.state == .cancelled
            }
        }
    }

    var body: some View {
        List {
            Picker("", selection: $filter) {
                ForEach(Filter.allCases) { Text($0.title).tag($0) }
            }
            .pickerStyle(.segmented)
            .listRowSeparator(.hidden)
            .listRowBackground(Color.clear)

            if !localItems.isEmpty {
                SwiftUI.Section(L("本机上传下载", "On This Device")) {
                    ForEach(localItems) { LocalTransferRow(item: $0) }
                }
            }
            if !kernelTasks.isEmpty {
                SwiftUI.Section(L("传输任务", "Tasks")) {
                    ForEach(kernelTasks, id: \.self["id"].str) { t in
                        TaskRow(task: t)
                            .swipeActions {
                                if TaskState.isActive(t) {
                                    Button(role: .destructive) { cancel(t) } label: { Label(L("取消", "Cancel"), systemImage: "xmark") }
                                } else if TaskState.isFailed(t) {
                                    Button { retry(t) } label: { Label(L("重试", "Retry"), systemImage: "arrow.clockwise") }.tint(.blue)
                                }
                            }
                            .contextMenu {
                                if TaskState.isActive(t) { Button(role: .destructive) { cancel(t) } label: { Label(L("取消", "Cancel"), systemImage: "xmark") } }
                                if TaskState.isFailed(t) { Button { retry(t) } label: { Label(L("重试", "Retry"), systemImage: "arrow.clockwise") } }
                                Button { Clipboard.copy(t["spec"]["dst"].str) } label: { Label(L("拷贝目标路径", "Copy Destination Path"), systemImage: "link") }
                            }
                    }
                }
            }
        }
        .listStyle(.insetGrouped)
        .overlay {
            if localItems.isEmpty && kernelTasks.isEmpty {
                EmptyStateView(symbol: "arrow.up.arrow.down", title: filter == .active ? L("没有进行中的传输", "No active transfers") : L("没有记录", "Nothing here"))
            }
        }
        .navigationTitle(L("传输", "Transfers"))
        .toolbar {
            ToolbarItem(placement: .primaryAction) {
                Menu {
                    Button { Task { await model.refreshTasks() } } label: { Label(L("刷新", "Refresh"), systemImage: "arrow.clockwise") }
                    Button { transfers.clearFinished() } label: { Label(L("清除本机已结束的记录", "Clear Finished on This Device"), systemImage: "clear") }
                } label: {
                    Label(L("更多", "More"), systemImage: "ellipsis.circle")
                }
            }
        }
        .refreshable { await model.refreshTasks() }
        .task { await model.refreshTasks() }
        .onReceive(NotificationCenter.default.publisher(for: AppCommand.notification)) { n in
            if n.object as? String == AppCommand.refresh.rawValue { Task { await model.refreshTasks() } }
        }
    }

    private func cancel(_ t: JSON) {
        model.run {
            _ = try await model.client.post("/tasks/\(LemuniClient.encode(t["id"].str))/cancel")
            await model.refreshTasks()
        }
    }

    private func retry(_ t: JSON) {
        model.run {
            _ = try await model.client.post("/tasks/\(LemuniClient.encode(t["id"].str))/retry")
            await model.refreshTasks()
        }
    }
}

enum TaskText {
    static func title(_ t: JSON) -> String {
        let sp = t["spec"]
        let src = Paths.base(sp["src"].str), dst = sp["dst"].str
        switch sp["kind"].str {
        case "upload":
            let dir = Paths.parent(dst)
            return L("上传 \(src) 到 \(dir)", "Upload \(src) to \(dir)")
        case "download": return L("下载 \(src)", "Download \(src)")
        case "delete": return L("删除 \(src)", "Delete \(src)")
        case "move": return L("移动 \(src) 到 \(dst)", "Move \(src) to \(dst)")
        case "sync": return L("同步 \(src) 到 \(dst)", "Sync \(src) to \(dst)")
        case "fetch_url": return L("离线下载到 \(dst)", "Fetch URL to \(dst)")
        default: return L("拷贝 \(src) 到 \(dst)", "Copy \(src) to \(dst)")
        }
    }

    static func symbol(_ t: JSON) -> String {
        switch t["spec"]["kind"].str {
        case "upload": return "arrow.up.circle"
        case "download": return "arrow.down.circle"
        case "delete": return "trash.circle"
        case "move": return "arrow.right.circle"
        case "sync": return "arrow.triangle.2.circlepath.circle"
        default: return "doc.on.doc"
        }
    }

    static func state(_ t: JSON) -> String {
        switch t["state"].str {
        case "running": return L("进行中", "Running")
        case "queued", "pending": return L("排队中", "Queued")
        case "paused": return L("已暂停", "Paused")
        case "done": return L("已完成", "Done")
        case "failed": return L("失败", "Failed")
        case "canceled", "cancelled": return L("已取消", "Cancelled")
        default: return t["state"].str
        }
    }
}

struct TaskRow: View {
    let task: JSON

    var body: some View {
        HStack(alignment: .top, spacing: 12) {
            Image(systemName: TaskText.symbol(task)).font(.title3).foregroundStyle(Color.accentColor)
            VStack(alignment: .leading, spacing: 4) {
                Text(TaskText.title(task)).lineLimit(2)
                if TaskState.isActive(task) {
                    if let f = TaskState.fraction(task) { ProgressView(value: f) } else { ProgressView().progressViewStyle(.linear) }
                }
                HStack(spacing: 6) {
                    Text(detail).font(.caption).foregroundStyle(TaskState.isFailed(task) ? .red : .secondary).lineLimit(2)
                }
            }
        }
        .padding(.vertical, 2)
    }

    private var detail: String {
        var parts: [String] = []
        if TaskState.isFailed(task), let e = task["error"].string, !e.isEmpty { return e }
        let total = task["bytes_total"].int64, done = task["bytes_done"].int64
        if total > 0 { parts.append("\(Fmt.bytes(done)) / \(Fmt.bytes(total))") } else if done > 0 { parts.append(Fmt.bytes(done)) }
        let files = task["files_total"].int
        if files > 1 { parts.append(L("\(task["files_done"].int)/\(files) 个文件", "\(task["files_done"].int)/\(files) files")) }
        if task["state"].str == "running" {
            let sp = Fmt.speed(task["speed"].double)
            if !sp.isEmpty { parts.append(sp) }
            if let eta = TaskState.eta(task) { parts.append(L("剩余 \(Fmt.duration(eta))", "\(Fmt.duration(eta)) left")) }
        } else {
            parts.append(TaskText.state(task))
            if let d = task["finished"].date ?? task["created"].date { parts.append(Fmt.relative(d)) }
        }
        return parts.joined(separator: " · ")
    }
}

struct LocalTransferRow: View {
    @ObservedObject var item: LocalTransfers.Item
    @EnvironmentObject var transfers: LocalTransfers

    var body: some View {
        HStack(alignment: .top, spacing: 12) {
            Image(systemName: item.kind == .upload ? "arrow.up.circle" : "arrow.down.circle").font(.title3).foregroundStyle(Color.accentColor)
            VStack(alignment: .leading, spacing: 4) {
                Text(item.name).lineLimit(1).truncationMode(.middle)
                Text(item.path).font(.caption2).foregroundStyle(.tertiary).lineLimit(1).truncationMode(.head)
                if item.state == .running {
                    if let f = item.fraction { ProgressView(value: f) } else { ProgressView().progressViewStyle(.linear) }
                }
                Text(detail).font(.caption).foregroundStyle(item.state == .failed ? .red : .secondary).lineLimit(2)
            }
            Spacer(minLength: 0)
            if item.state == .running {
                Button { transfers.cancel(item) } label: { Image(systemName: "xmark.circle.fill").foregroundStyle(.secondary) }
                    .buttonStyle(.borderless)
                    .accessibilityLabel(L("取消", "Cancel"))
            }
        }
        .padding(.vertical, 2)
    }

    private var detail: String {
        switch item.state {
        case .running:
            var s = item.total > 0 ? "\(Fmt.bytes(item.done)) / \(Fmt.bytes(item.total))" : Fmt.bytes(item.done)
            let sp = Fmt.speed(item.speed)
            if !sp.isEmpty { s += " · " + sp }
            return s
        case .done: return L("已完成", "Done") + " · " + Fmt.relative(item.started)
        case .cancelled: return item.error ?? L("已取消", "Cancelled")
        case .failed: return item.error ?? L("失败", "Failed")
        }
    }
}
