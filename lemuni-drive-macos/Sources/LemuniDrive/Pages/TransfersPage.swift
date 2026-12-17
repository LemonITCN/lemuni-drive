import AppKit
import LemuniDriveKit

/// 传输（对照 Web TransfersView）：进行中 / 已完成 / 失败分组，速度、剩余时间，取消、重试、打开所在位置。
/// 数据：/tasks + 事件 task.progress、task.done；另有界面里进行的上传下载（拖放）。
final class TransfersPage: Page {
    private var table: DataTable!
    private let filter = NSSegmentedControl(labels: ["", "", ""], trackingMode: .selectOne, target: nil, action: nil)
    private var tasks: [JSON] = []

    init() { super.init("transfers") }
    required init?(coder: NSCoder) { fatalError() }

    override var actions: [NSView] {
        [UI.iconButton("arrow.clockwise", tip: tr("common.refresh")) { [weak self] in self?.reload() }]
    }

    override func build() {
        for (i, k) in ["transfers.active", "transfers.done", "transfers.failed"].enumerated() { filter.setLabel(tr(k), forSegment: i) }
        filter.selectedSegment = 0
        filter.onAction { [weak self] _ in self?.show() }
        table = DataTable([
            Column(id: "name", title: tr("transfers.col_task"), width: 190, min: 130, text: { TaskText.title($0) },
                   icon: { sym(TaskText.symbol($0), size: 15) }, sort: { .s(TaskText.title($0)) }),
            Column(id: "dest", title: tr("transfers.col_dest"), width: 190, min: 110, secondary: true, text: { TaskText.destination($0) },
                   sort: { .s(TaskText.destination($0)) }),
            Column(id: "progress", title: tr("transfers.col_progress"), width: 150, view: { Self.progressView($0) }),
            Column(id: "speed", title: tr("transfers.col_speed"), width: 80, align: .right, mono: true, secondary: true,
                   text: { $0["state"].str == "running" ? Fmt.speed($0["speed"].double) : "" }),
            Column(id: "state", title: tr("transfers.col_state"), width: 105, secondary: true, text: { Self.stateText($0) },
                   tint: { $0["state"].str == "failed" ? .systemRed : nil }),
            Column(id: "time", title: tr("transfers.col_time"), width: 105, secondary: true,
                   text: { Fmt.date(($0["finished"].date ?? $0["created"].date)) }, sort: { .n(($0["created"].date ?? .distantPast).timeIntervalSince1970) }),
        ], rowHeight: 34)
        table.table.sortDescriptors = [NSSortDescriptor(key: "time", ascending: false)]
        table.menuFor = { [weak self] sel in self?.menu(sel) }
        table.onDoubleClick = { [weak self] t in self?.reveal(t) }
        tableLayout(table, header: UI.hstack([filter, UI.spacer(), UI.button(tr("transfers.clear_local")) { [weak self] in
            AppState.shared.uploads.clearFinished(); self?.show()
        }]))
        AppState.shared.events.on(self) { [weak self] type, data in
            guard let self, type.hasPrefix("task.") else { return }
            let id = data["id"].str
            if let i = self.tasks.firstIndex(where: { $0["id"].str == id }) {
                for (k, v) in data.object { self.tasks[i][k] = v }
                if type == "task.done" { self.reload() } else { self.table.update(self.tasks[i]) }
            } else { self.reload() }
        }
        AppState.shared.uploads.changed.on(self) { [weak self] j in
            guard let self else { return }
            if self.table.rows.contains(where: { $0["id"].str == j.id }) && j.state == .running { self.table.update(j.json) } else { self.show() }
        }
    }

    static func stateText(_ t: JSON) -> String {
        let s = t["state"].str
        if s == "running" {
            let total = t["bytes_total"].double, done = t["bytes_done"].double, sp = t["speed"].double
            if total > 0 && sp > 0 { return tr("transfers.eta", ["t": Fmt.duration((total - done) / sp)]) }
        }
        if s == "failed", let e = t["error"].string, !e.isEmpty { return e }
        return TaskText.state(t)
    }

    static func progressView(_ t: JSON) -> NSView {
        let total = t["bytes_total"].double, done = t["bytes_done"].double
        let p = NSProgressIndicator()
        p.style = .bar
        p.controlSize = .small
        p.minValue = 0
        p.maxValue = 1
        let finished = ["done", "failed", "canceled"].contains(t["state"].str)
        p.isIndeterminate = !finished && total <= 0
        p.doubleValue = finished && t["state"].str == "done" ? 1 : (total > 0 ? done / total : 0)
        if p.isIndeterminate { p.startAnimation(nil) }
        var text = total > 0 ? "\(Fmt.bytes(Int64(done))) / \(Fmt.bytes(Int64(total)))" : Fmt.bytes(Int64(done))
        let files = t["files_total"].int
        if files > 1 { text += " · " + tr("transfers.files", ["d": t["files_done"].int, "n": files]) }
        let l = UI.label(text, size: 10.5, color: .secondaryLabelColor)
        let v = UI.vstack([p, l], spacing: 2)
        p.widthAnchor.constraint(equalTo: v.widthAnchor).isActive = true
        let wrap = NSView()
        UI.pin(v, in: wrap, insets: NSEdgeInsets(top: 4, left: 2, bottom: 2, right: 8))
        return wrap
    }

    override func reload() {
        load { [weak self] in
            guard let self else { return }
            let r = try await AppState.shared.local.get("/tasks", ["limit": "300"])
            self.tasks = r.items
            self.show()
        }
    }

    private func show() {
        let local = AppState.shared.uploads.jobs.map(\.json)
        let all = local + tasks
        let want: (JSON) -> Bool
        switch filter.selectedSegment {
        case 1: want = { $0["state"].str == "done" || $0["state"].str == "canceled" }
        case 2: want = { $0["state"].str == "failed" }
        default: want = { $0["state"].str == "running" || $0["state"].str == "queued" }
        }
        let rows = all.filter(want)
        table.setRows(rows)
        let texts = ["transfers.empty_active", "transfers.empty_done", "transfers.empty_failed"]
        showEmpty(rows, symbol: "arrow.up.arrow.down", text: tr(texts[max(0, filter.selectedSegment)]))
    }

    private func menu(_ sel: [JSON]) -> NSMenu? {
        guard let t = sel.first else { return nil }
        let m = NSMenu()
        let s = t["state"].str
        if s == "running" || s == "queued" {
            m.addItem(NSMenuItem(tr("transfers.cancel"), symbol: "xmark.circle") { [weak self] in self?.cancel(sel) })
        }
        if s == "failed" && !t["local"].bool {
            m.addItem(NSMenuItem(tr("transfers.retry"), symbol: "arrow.clockwise") { [weak self] in self?.retry(sel) })
        }
        m.addItem(NSMenuItem(tr("transfers.reveal"), symbol: "folder") { [weak self] in self?.reveal(t) })
        if let f = t["failures"].array.first {
            m.addItem(.separator())
            m.addItem(NSMenuItem(f["path"].str + ": " + f["error"].str, enabled: false) {})
        }
        return m
    }

    private func cancel(_ sel: [JSON]) {
        for t in sel {
            if t["local"].bool { AppState.shared.uploads.cancel(t["id"].str); continue }
            run({ _ = try await AppState.shared.local.post("/tasks/\(LemuniClient.encode(t["id"].str))/cancel") })
        }
    }

    private func retry(_ sel: [JSON]) {
        for t in sel { run({ _ = try await AppState.shared.local.post("/tasks/\(LemuniClient.encode(t["id"].str))/retry") }) }
    }

    /// 打开所在位置：目标是统一路径时在文件页打开其所在目录，本机路径在 Finder 中显示。
    private func reveal(_ t: JSON) {
        let dst = t["spec"]["dst"].str
        if dst.hasPrefix("/") && (t["spec"]["kind"].str == "download" || (t["local"].bool && t["spec"]["kind"].str == "download")) {
            NSWorkspace.shared.activateFileViewerSelecting([URL(fileURLWithPath: dst)])
        } else if !dst.isEmpty {
            App.delegate?.show(page: "files", path: t["spec"]["kind"].str == "upload" && t["local"].bool ? dst : Paths.parent(dst))
        }
    }
}

extension UploadManager {
    func clearFinished() {
        let keep = jobs.filter { $0.state == .running }
        setJobs(keep)
    }
}
