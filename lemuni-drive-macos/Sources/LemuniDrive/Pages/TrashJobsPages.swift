import AppKit
import LemuniDriveKit

/// 回收站（对照 Web TrashView）：按存储筛选，还原（冲突策略）、永久删除、到期时间。
final class TrashPage: Page {
    private var table: DataTable!
    private let storage = UI.popup([("", "")])

    init() { super.init("trash") }
    required init?(coder: NSCoder) { fatalError() }

    override var actions: [NSView] {
        [UI.iconButton("arrow.uturn.backward", tip: tr("trash.restore")) { [weak self] in self?.restore(self?.table.selected ?? []) },
         UI.iconButton("xmark.bin", tip: tr("trash.purge")) { [weak self] in self?.purge(self?.table.selected ?? []) },
         UI.iconButton("arrow.clockwise", tip: tr("common.refresh")) { [weak self] in self?.reload() }]
    }

    override func build() {
        table = DataTable([
            Column(id: "name", title: tr("files.col_name"), width: 210, text: { Paths.base($0["path"].str) },
                   icon: { Icons.file(["name": JSON(Paths.base($0["path"].str)), "is_dir": $0["is_dir"]], size: 16) }, sort: { .s(Paths.base($0["path"].str)) }),
            Column(id: "path", title: tr("trash.col_origin"), width: 210, secondary: true, text: { Paths.parent($0["path"].str) }, sort: { .s($0["path"].str) }),
            Column(id: "size", title: tr("files.col_size"), width: 80, align: .right, mono: true, secondary: true,
                   text: { $0["is_dir"].bool ? "—" : Fmt.bytes($0["size"].int64) }, sort: { .n($0["size"].double) }),
            Column(id: "deleted", title: tr("trash.col_deleted"), width: 140, secondary: true, text: { Fmt.date($0["deleted_at"].date) },
                   sort: { .n($0["deleted_at"].date?.timeIntervalSince1970 ?? 0) }),
            Column(id: "by", title: tr("trash.col_by"), width: 90, secondary: true,
                   text: { t in t["deleted_by"].str + (t["source"].str.isEmpty || t["source"].str == t["deleted_by"].str ? "" : " · " + t["source"].str) }),
            Column(id: "expires", title: tr("trash.col_expires"), width: 140, secondary: true, text: { Fmt.date($0["expires_at"].date) },
                   sort: { .n($0["expires_at"].date?.timeIntervalSince1970 ?? 0) }),
        ])
        table.table.sortDescriptors = [NSSortDescriptor(key: "deleted", ascending: false)]
        table.onDelete = { [weak self] sel in self?.purge(sel) }
        table.menuFor = { [weak self] sel in
            guard let self, !sel.isEmpty else { return nil }
            let m = NSMenu()
            m.addItem(NSMenuItem(tr("trash.restore"), symbol: "arrow.uturn.backward") { self.restore(sel) })
            m.addItem(NSMenuItem(tr("trash.restore_as"), symbol: "doc.on.doc") { self.restore(sel, conflict: "rename") })
            m.addItem(NSMenuItem(tr("trash.restore_overwrite"), symbol: "arrow.triangle.2.circlepath") { self.restore(sel, conflict: "overwrite") })
            m.addItem(.separator())
            m.addItem(NSMenuItem(tr("trash.purge"), symbol: "xmark.bin") { self.purge(sel) })
            return m
        }
        storage.removeAllItems()
        storage.onAction { [weak self] _ in self?.reload() }
        tableLayout(table, header: UI.hstack([UI.label(tr("trash.storage")), storage, InfoButton(tr("trash.info")), UI.spacer()]))
    }

    override func reload() {
        load { [weak self] in
            guard let self else { return }
            let current = self.storage.selectedValue
            let st = (try? await self.api.get("/storages"))?.items ?? []
            self.storage.removeAllItems()
            self.storage.addItem(withTitle: tr("trash.all_storages")); self.storage.lastItem?.representedObject = ""
            for s in st { self.storage.addItem(withTitle: s["name"].str); self.storage.lastItem?.representedObject = s["name"].str }
            self.storage.select(value: current)
            let r = try await self.api.get("/trash", ["storage": current.isEmpty ? nil : current, "limit": "1000"])
            self.table.setRows(r.items)
            self.showEmpty(r.items, symbol: "trash", text: tr("trash.empty"))
        }
    }

    private func restore(_ sel: [JSON], conflict: String = "error") {
        guard !sel.isEmpty else { return }
        Task {
            for t in sel {
                do {
                    _ = try await api.post("/trash/\(LemuniClient.encode(t["id"].str))/restore", ["conflict": JSON(conflict)], timeout: 120)
                } catch let e as APIError where conflict == "error" && (e.status == 409 || e.code == "exists") {
                    let i = await Dialog.choose(tr("files.exists_title", ["name": Paths.base(t["path"].str)]), tr("trash.exists_detail"),
                                                buttons: [tr("files.keep_both"), tr("files.replace"), tr("common.cancel")], in: window)
                    if i == 0 || i == 1 {
                        do { _ = try await api.post("/trash/\(LemuniClient.encode(t["id"].str))/restore", ["conflict": JSON(i == 0 ? "rename" : "overwrite")]) } catch { Dialog.error(error, in: window) }
                    }
                } catch { Dialog.error(error, in: window); break }
            }
            reload()
        }
    }

    private func purge(_ sel: [JSON]) {
        guard !sel.isEmpty else { return }
        Task {
            guard await Dialog.confirm(tr("trash.purge_title", ["n": sel.count]), tr("trash.purge_detail"), ok: tr("trash.purge"), danger: true, in: window) else { return }
            run { for t in sel { _ = try await self.api.delete("/trash/\(LemuniClient.encode(t["id"].str))") } }
        }
    }
}

/// 定时任务（对照 Web JobsView）：copy / sync / backup / upload，cron 或间隔，过滤条件，运行记录。
final class JobsPage: Page {
    private var table: DataTable!

    init() { super.init("jobs") }
    required init?(coder: NSCoder) { fatalError() }

    override var actions: [NSView] {
        [UI.iconButton("plus", tip: tr("jobs.add")) { [weak self] in self?.edit(nil) },
         UI.iconButton("play", tip: tr("jobs.run")) { [weak self] in if let j = self?.table.selected.first { self?.runNow(j) } },
         UI.iconButton("arrow.clockwise", tip: tr("common.refresh")) { [weak self] in self?.reload() }]
    }

    static func schedule(_ j: JSON) -> String {
        if let c = j["cron"].string, !c.isEmpty { return "cron  " + c }
        let s = j["interval"].int
        if s > 0 { return s % 3600 == 0 ? tr("jobs.every_hours", ["n": s / 3600]) : tr("jobs.every_minutes", ["n": max(1, s / 60)]) }
        return j["schedule"].str
    }

    override func build() {
        table = DataTable([
            Column(id: "enabled", title: "", width: 28, min: 28, view: { [weak self] j in
                let c = UI.checkbox("", on: j["enabled"].bool) { on in self?.toggle(j, on) }
                c.toolTip = tr("jobs.enabled")
                return c
            }),
            Column(id: "name", title: tr("jobs.col_name"), width: 160, text: { $0["name"].str }, icon: { _ in sym("calendar.badge.clock", size: 14) }, sort: { .s($0["name"].str) }),
            Column(id: "kind", title: tr("jobs.col_kind"), width: 80, secondary: true, text: { tr("jobs.kind." + $0["kind"].str) }),
            Column(id: "route", title: tr("jobs.col_route"), width: 250, secondary: true, text: { "\($0["src"].str)  →  \($0["dst"].str)" }),
            Column(id: "schedule", title: tr("jobs.col_schedule"), width: 110, secondary: true, text: { Self.schedule($0) }),
            Column(id: "last", title: tr("jobs.col_last"), width: 140, secondary: true,
                   text: { $0["running"].bool ? tr("task.state.running") : ($0["last_state"].string.map { tr("task.state." + $0) + " · " } ?? "") + Fmt.date($0["last_run"].date) },
                   tint: { $0["last_state"].str == "failed" ? .systemRed : nil }),
            Column(id: "next", title: tr("jobs.col_next"), width: 140, secondary: true, text: { $0["enabled"].bool ? Fmt.date($0["next_run"].date) : "—" },
                   sort: { .n($0["next_run"].date?.timeIntervalSince1970 ?? 0) }),
        ])
        table.onDoubleClick = { [weak self] j in self?.edit(j) }
        table.onDelete = { [weak self] sel in if let j = sel.first { self?.remove(j) } }
        table.menuFor = { [weak self] sel in
            guard let self, let j = sel.first else { return nil }
            let m = NSMenu()
            m.addItem(NSMenuItem(tr("jobs.run"), symbol: "play") { self.runNow(j) })
            m.addItem(NSMenuItem(tr("jobs.runs"), symbol: "clock.arrow.circlepath") { JobRunsSheet(job: j).present(in: self.window) })
            m.addItem(NSMenuItem(tr("common.edit"), symbol: "pencil") { self.edit(j) })
            m.addItem(.separator())
            m.addItem(NSMenuItem(tr("common.delete"), symbol: "trash") { self.remove(j) })
            return m
        }
        tableLayout(table)
        AppState.shared.events.on(self) { [weak self] type, data in
            if type == "task.done", data["job_id"].int > 0 { self?.reload() }
        }
    }

    override func reload() {
        load { [weak self] in
            guard let self else { return }
            let r = try await self.api.get("/jobs")
            self.table.setRows(r.items)
            self.showEmpty(r.items, symbol: "calendar.badge.clock", text: tr("jobs.empty"), detail: tr("jobs.empty_detail"),
                           action: (tr("jobs.add"), { [weak self] in self?.edit(nil) }))
        }
    }

    func edit(_ j: JSON?) {
        let s = JobEditor(job: j)
        s.onSaved = { [weak self] in self?.reload() }
        s.present(in: window)
    }

    private func toggle(_ j: JSON, _ on: Bool) { run { _ = try await self.api.patch("/jobs/\(j["id"].int)", ["enabled": JSON(on)]) } }
    private func runNow(_ j: JSON) { run { _ = try await self.api.post("/jobs/\(j["id"].int)/run") } }
    private func remove(_ j: JSON) {
        Task {
            guard await Dialog.confirm(tr("jobs.delete_title", ["name": j["name"].str]), ok: tr("common.delete"), danger: true, in: window) else { return }
            run { _ = try await self.api.delete("/jobs/\(j["id"].int)") }
        }
    }
}

/// 新建 / 编辑定时任务。
final class JobEditor: SheetController {
    private let job: JSON?
    private let name = UI.field()
    private let kind = UI.popup([("copy", ""), ("sync", ""), ("backup", ""), ("upload", "")])
    private let src = UI.field("", width: 260)
    private let dst = UI.field("", width: 260)
    private let mode = UI.popup([("interval", ""), ("cron", "")])
    private let interval = UI.field("60", width: 60)
    private let intervalUnit = UI.popup([("60", ""), ("3600", ""), ("86400", "")])
    private let cron = UI.field("0 2 * * *", width: 160)
    private let include = UI.field("", width: 260)
    private let exclude = UI.field("", width: 260)
    private let conflict = UI.popup([("skip", ""), ("overwrite", ""), ("rename", ""), ("error", "")])
    private let mirror = UI.checkbox("", on: false)
    private let keepCount = UI.field("", width: 60)
    private let keepDays = UI.field("", width: 60)
    private let deleteSource = UI.checkbox("", on: false)
    private let enabled = UI.checkbox("", on: true)
    private var kindRows: [String: [NSView]] = [:]
    var onSaved: (() -> Void)?

    init(job: JSON?) {
        self.job = job
        super.init(title: job == nil ? tr("jobs.add") : tr("jobs.edit"), ok: tr("common.save"))
        width = 560
    }
    required init?(coder: NSCoder) { fatalError() }

    override func build() {
        for (i, k) in ["copy", "sync", "backup", "upload"].enumerated() { kind.item(at: i)?.title = tr("jobs.kind." + k) }
        mode.item(at: 0)?.title = tr("jobs.mode_interval"); mode.item(at: 1)?.title = tr("jobs.mode_cron")
        intervalUnit.item(at: 0)?.title = tr("jobs.unit_minutes"); intervalUnit.item(at: 1)?.title = tr("jobs.unit_hours"); intervalUnit.item(at: 2)?.title = tr("jobs.unit_days")
        for (i, k) in ["skip", "overwrite", "rename", "error"].enumerated() { conflict.item(at: i)?.title = tr("conflict." + k) }
        mirror.title = tr("jobs.mirror"); deleteSource.title = tr("jobs.delete_source"); enabled.title = tr("jobs.enabled")
        include.placeholderString = "*.log, *.txt"
        exclude.placeholderString = "*.tmp"
        let pickSrc = UI.button("", symbol: "folder") { [weak self] in self?.pick(self?.src) }
        let pickDst = UI.button("", symbol: "folder") { [weak self] in self?.pick(self?.dst) }
        let intervalRow = UI.hstack([interval, intervalUnit])
        let schedRow = UI.hstack([mode, intervalRow, cron, InfoButton(tr("jobs.cron_info"))])
        let keepRow = UI.hstack([UI.label(tr("jobs.keep_count")), keepCount, UI.label(tr("jobs.keep_days")), keepDays])
        let form = UI.form([
            (tr("jobs.col_name"), name),
            (tr("jobs.col_kind"), labeled(kind, info: tr("jobs.kind_info"))),
            (tr("jobs.src"), UI.hstack([src, pickSrc])),
            (tr("jobs.dst"), UI.hstack([dst, pickDst])),
            (tr("jobs.col_schedule"), schedRow),
            (tr("jobs.include"), include),
            (tr("jobs.exclude"), exclude),
            (tr("jobs.conflict"), conflict),
            ("", mirror),
            (tr("jobs.keep"), keepRow),
            ("", deleteSource),
            ("", enabled),
        ], labelWidth: 110)
        body.addArrangedSubview(form)
        kindRows = ["sync": [mirror], "backup": [keepRow], "upload": [deleteSource, pickSrc]]
        let update = { [weak self] in
            guard let self else { return }
            let k = self.kind.selectedValue
            self.mirror.superview?.isHidden = false
            for (key, views) in self.kindRows { for v in views where v !== pickSrc { Self.row(of: v, in: form)?.isHidden = key != k } }
            pickSrc.isHidden = k == "upload"
            self.src.placeholderString = k == "upload" ? tr("jobs.src_local_ph") : "/storage/path"
            let cronMode = self.mode.selectedValue == "cron"
            intervalRow.isHidden = cronMode
            self.cron.isHidden = !cronMode
        }
        kind.onAction { _ in update() }
        mode.onAction { _ in update() }
        if let j = job {
            name.stringValue = j["name"].str
            kind.select(value: j["kind"].str)
            src.stringValue = j["src"].str
            dst.stringValue = j["dst"].str
            if let c = j["cron"].string, !c.isEmpty { mode.select(value: "cron"); cron.stringValue = c } else {
                let s = j["interval"].int
                if s % 86400 == 0 && s > 0 { intervalUnit.select(value: "86400"); interval.stringValue = String(s / 86400) }
                else if s % 3600 == 0 && s > 0 { intervalUnit.select(value: "3600"); interval.stringValue = String(s / 3600) }
                else { intervalUnit.select(value: "60"); interval.stringValue = String(max(1, s / 60)) }
            }
            include.stringValue = j["include"].stringArray.joined(separator: ", ")
            exclude.stringValue = j["exclude"].stringArray.joined(separator: ", ")
            conflict.select(value: j["conflict"].string ?? "skip")
            mirror.state = j["mirror"].bool ? .on : .off
            keepCount.stringValue = j["keep_count"].int > 0 ? String(j["keep_count"].int) : ""
            keepDays.stringValue = j["keep_days"].int > 0 ? String(j["keep_days"].int) : ""
            deleteSource.state = j["delete_source"].bool ? .on : .off
            enabled.state = j["enabled"].bool ? .on : .off
            kind.isEnabled = false
        } else {
            intervalUnit.select(value: "3600")
            interval.stringValue = "24"
        }
        update()
        onOK = { [weak self] in await self?.save() ?? true }
    }

    /// 网格里控件所在的整行（隐藏行用）。
    private static func row(of v: NSView, in g: NSGridView) -> NSGridRow? {
        for i in 0..<g.numberOfRows {
            let r = g.row(at: i)
            for c in 0..<r.numberOfCells where r.cell(at: c).contentView === v { return r }
        }
        return nil
    }

    private func pick(_ f: NSTextField?) {
        guard let f else { return }
        let p = RemotePicker(title: tr("picker.choose_folder"), start: f.stringValue.hasPrefix("/") ? f.stringValue : "/", ok: tr("common.choose"))
        p.onPick = { f.stringValue = $0 }
        p.present(in: view.window)
    }

    private func list(_ s: String) -> [String] { s.split(separator: ",").map { $0.trimmingCharacters(in: .whitespaces) }.filter { !$0.isEmpty } }

    private func save() async -> Bool {
        guard !name.stringValue.trimmingCharacters(in: .whitespaces).isEmpty, !src.stringValue.isEmpty, !dst.stringValue.isEmpty else {
            showError(tr("jobs.required")); return false
        }
        var b: JSON = ["name": JSON(name.stringValue.trimmingCharacters(in: .whitespaces)), "kind": JSON(kind.selectedValue),
                       "src": JSON(src.stringValue.trimmingCharacters(in: .whitespaces)), "dst": JSON(dst.stringValue.trimmingCharacters(in: .whitespaces)),
                       "include": JSON(list(include.stringValue)), "exclude": JSON(list(exclude.stringValue)),
                       "conflict": JSON(conflict.selectedValue), "enabled": JSON(enabled.state == .on)]
        if mode.selectedValue == "cron" { b["cron"] = JSON(cron.stringValue.trimmingCharacters(in: .whitespaces)) }
        else {
            let n = Int(interval.stringValue) ?? 0
            let unit = Int(intervalUnit.selectedValue) ?? 60
            guard n > 0 else { showError(tr("jobs.bad_interval")); return false }
            b["interval"] = JSON(n * unit)
            b["cron"] = ""
        }
        switch kind.selectedValue {
        case "sync": b["mirror"] = JSON(mirror.state == .on)
        case "backup":
            b["keep_count"] = JSON(Int(keepCount.stringValue) ?? 0)
            b["keep_days"] = JSON(Int(keepDays.stringValue) ?? 0)
        case "upload": b["delete_source"] = JSON(deleteSource.state == .on)
        default: break
        }
        do {
            if let j = job { _ = try await AppState.shared.api.patch("/jobs/\(j["id"].int)", b) } else { _ = try await AppState.shared.api.post("/jobs", b) }
            onSaved?()
            return true
        } catch {
            showError(errText(error))
            return false
        }
    }
}

/// 运行记录。
final class JobRunsSheet: SheetController {
    private let job: JSON
    private var table: DataTable!

    init(job: JSON) {
        self.job = job
        super.init(title: tr("jobs.runs_title", ["name": job["name"].str]), ok: tr("common.done"))
        width = 680
        cancelButton.isHidden = true
    }
    required init?(coder: NSCoder) { fatalError() }

    override func build() {
        table = DataTable([
            Column(id: "started", title: tr("jobs.run_started"), width: 160, text: { Fmt.date($0["started"].date) }),
            Column(id: "state", title: tr("transfers.col_state"), width: 90, text: { tr("task.state." + $0["state"].str) },
                   tint: { $0["state"].str == "failed" ? .systemRed : nil }),
            Column(id: "files", title: tr("jobs.run_files"), width: 70, align: .right, mono: true, text: { String($0["files"].int) }),
            Column(id: "bytes", title: tr("files.col_size"), width: 90, align: .right, mono: true, text: { Fmt.bytes($0["bytes"].int64) }),
            Column(id: "error", title: tr("jobs.run_error"), width: 220, secondary: true, text: { $0["error"].str }),
        ])
        table.scroll.heightAnchor.constraint(equalToConstant: 260).isActive = true
        body.addArrangedSubview(table.scroll)
        table.scroll.widthAnchor.constraint(equalTo: body.widthAnchor).isActive = true
        Task {
            do {
                let r = try await AppState.shared.api.get("/jobs/\(job["id"].int)/runs", ["limit": "50"])
                table.setRows(r.items)
            } catch { showError(errText(error)) }
        }
    }
}
