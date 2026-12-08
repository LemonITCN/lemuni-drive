import AppKit
import LemuniDriveKit

/// 排序值：字符串按本地化的 Finder 规则比较，数字按大小。
enum SortValue {
    case s(String), n(Double)
    static func < (a: SortValue, b: SortValue) -> Bool {
        switch (a, b) {
        case (.n(let x), .n(let y)): return x < y
        case (.s(let x), .s(let y)): return x.localizedStandardCompare(y) == .orderedAscending
        case (.n, .s): return true
        case (.s, .n): return false
        }
    }
}

/// 表格的一列。text / view 二选一；icon 只在 text 列上显示。
struct Column {
    var id: String
    var title: String
    var width: CGFloat = 120
    var min: CGFloat = 50
    var align: NSTextAlignment = .left
    var mono = false
    var secondary = false
    var text: ((JSON) -> String)?
    var icon: ((JSON) -> NSImage?)?
    var tint: ((JSON) -> NSColor?)?
    var view: ((JSON) -> NSView)?
    var sort: ((JSON) -> SortValue)?
}

/// 通用列表：NSTableView + 列声明 + 排序 + 多选 + 双击 + 右键菜单 + 拖放钩子。
/// 各管理页（传输、回收站、定时任务、存储、挂载、账号、令牌、审计）都用它，文件页也用它的列表视图。
final class DataTable: NSObject, NSTableViewDataSource, NSTableViewDelegate, NSMenuDelegate {
    let table = KeyTableView()
    let scroll = NSScrollView()
    private(set) var columns: [Column] = []
    private var raw: [JSON] = []
    private(set) var rows: [JSON] = []
    var key: (JSON) -> String = { $0["id"].str.isEmpty ? $0["path"].str : $0["id"].str }
    /// 固定在最前的排序（文件页：目录在前）。
    var pinFirst: ((JSON) -> Bool)?
    var onDoubleClick: ((JSON) -> Void)?
    var onSelect: (([JSON]) -> Void)?
    var menuFor: (([JSON]) -> NSMenu?)?
    var onDelete: (([JSON]) -> Void)?
    var onReturn: (([JSON]) -> Void)?
    var onSpace: (([JSON]) -> Void)?
    // 拖放
    var dragWriter: ((JSON) -> NSPasteboardWriting?)?
    var dropValidate: ((NSDraggingInfo, JSON?) -> NSDragOperation)?
    var dropAccept: ((NSDraggingInfo, JSON?) -> Bool)?
    /// 用户点表头改了排序（文件页按目录记住排序）。
    var onSort: ((String, Bool) -> Void)?
    /// 文字字号（文件页随密度变化）。
    var fontSize: CGFloat = 13
    /// 自绘的淡斑马纹（只画有内容的行，空白处保持干净）；为空时用系统的交替底色。
    var zebra: NSColor?

    init(_ columns: [Column], rowHeight: CGFloat = 24) {
        super.init()
        table.owner = self
        table.rowHeight = rowHeight
        table.usesAlternatingRowBackgroundColors = true
        table.allowsMultipleSelection = true
        table.allowsColumnReordering = false
        table.columnAutoresizingStyle = .lastColumnOnlyAutoresizingStyle
        table.style = .inset
        table.dataSource = self
        table.delegate = self
        table.target = self
        table.doubleAction = #selector(doubleClicked)
        let menu = NSMenu()
        menu.delegate = self
        table.menu = menu
        scroll.documentView = table
        scroll.hasVerticalScroller = true
        scroll.autohidesScrollers = true
        scroll.drawsBackground = false
        setColumns(columns)
    }

    func setColumns(_ cols: [Column]) {
        for c in table.tableColumns { table.removeTableColumn(c) }
        columns = cols
        for c in cols {
            let tc = NSTableColumn(identifier: .init(c.id))
            tc.title = c.title
            tc.width = c.width
            tc.minWidth = c.min
            tc.headerCell.alignment = c.align
            if c.sort != nil { tc.sortDescriptorPrototype = NSSortDescriptor(key: c.id, ascending: true) }
            table.addTableColumn(tc)
        }
    }

    func setRows(_ items: [JSON], keepSelection: Bool = true) {
        let sel = Set(selected.map(key))
        raw = items
        applySort()
        // 空表不画斑马纹：空状态提示叠在上面时背景干净（Finder 的空文件夹也是这样）
        table.usesAlternatingRowBackgroundColors = zebra == nil && !rows.isEmpty
        table.reloadData()
        if keepSelection && !sel.isEmpty {
            let idx = IndexSet(rows.indices.filter { sel.contains(key(rows[$0])) })
            table.selectRowIndexes(idx, byExtendingSelection: false)
        }
    }

    /// 只刷新某一行（传输进度）。
    func update(_ item: JSON) {
        let k = key(item)
        if let i = raw.firstIndex(where: { key($0) == k }) { raw[i] = item }
        if let r = rows.firstIndex(where: { key($0) == k }) {
            rows[r] = item
            table.reloadData(forRowIndexes: IndexSet(integer: r), columnIndexes: IndexSet(integersIn: 0..<table.numberOfColumns))
        }
    }

    var selected: [JSON] { table.selectedRowIndexes.compactMap { $0 < rows.count ? rows[$0] : nil } }

    /// 右键点在未选中的行上时，以那一行为操作对象（Finder 的行为）。
    var targetRows: [JSON] {
        let c = table.clickedRow
        if c >= 0 && c < rows.count && !table.selectedRowIndexes.contains(c) { return [rows[c]] }
        return selected
    }

    private func applySort() {
        var r = raw
        if let d = table.sortDescriptors.first, let k = d.key, let col = columns.first(where: { $0.id == k }), let s = col.sort {
            r.sort { a, b in d.ascending ? s(a) < s(b) : s(b) < s(a) }
        }
        if let p = pinFirst { r = r.filter(p) + r.filter { !p($0) } }
        rows = r
    }

    func tableView(_ tableView: NSTableView, sortDescriptorsDidChange oldDescriptors: [NSSortDescriptor]) {
        applySort()
        table.reloadData()
        if let d = table.sortDescriptors.first, let k = d.key { onSort?(k, d.ascending) }
    }

    /// 按代码设置排序（不触发 onSort）。
    func setSort(_ key: String, ascending: Bool) {
        let cb = onSort
        onSort = nil
        table.sortDescriptors = [NSSortDescriptor(key: key, ascending: ascending)]
        onSort = cb
    }

    func numberOfRows(in tableView: NSTableView) -> Int { rows.count }

    func tableView(_ tableView: NSTableView, viewFor tableColumn: NSTableColumn?, row: Int) -> NSView? {
        guard let tc = tableColumn, let col = columns.first(where: { $0.id == tc.identifier.rawValue }), row < rows.count else { return nil }
        let item = rows[row]
        if let v = col.view { return v(item) }
        let id = NSUserInterfaceItemIdentifier("cell.\(col.id).\(Int(tableView.rowHeight))")
        let cell: NSTableCellView
        if let c = tableView.makeView(withIdentifier: id, owner: nil) as? NSTableCellView {
            cell = c
        } else {
            cell = NSTableCellView()
            cell.identifier = id
            let tf = NSTextField(labelWithString: "")
            tf.lineBreakMode = .byTruncatingMiddle
            tf.translatesAutoresizingMaskIntoConstraints = false
            cell.addSubview(tf)
            cell.textField = tf
            if col.icon != nil {
                let iv = NSImageView()
                iv.translatesAutoresizingMaskIntoConstraints = false
                iv.imageScaling = .scaleProportionallyDown
                cell.addSubview(iv)
                cell.imageView = iv
                let side = min(tableView.rowHeight - 4, 32)
                NSLayoutConstraint.activate([
                    iv.leadingAnchor.constraint(equalTo: cell.leadingAnchor, constant: 2),
                    iv.centerYAnchor.constraint(equalTo: cell.centerYAnchor),
                    iv.widthAnchor.constraint(equalToConstant: side),
                    iv.heightAnchor.constraint(equalToConstant: side),
                    tf.leadingAnchor.constraint(equalTo: iv.trailingAnchor, constant: 6),
                ])
            } else {
                tf.leadingAnchor.constraint(equalTo: cell.leadingAnchor, constant: 2).isActive = true
            }
            NSLayoutConstraint.activate([
                tf.trailingAnchor.constraint(equalTo: cell.trailingAnchor, constant: -2),
                tf.centerYAnchor.constraint(equalTo: cell.centerYAnchor),
            ])
        }
        cell.textField?.stringValue = col.text?(item) ?? ""
        cell.textField?.alignment = col.align
        cell.textField?.font = col.mono ? .monospacedDigitSystemFont(ofSize: fontSize - 1, weight: .regular) : .systemFont(ofSize: fontSize)
        cell.textField?.textColor = col.tint?(item) ?? (col.secondary ? .secondaryLabelColor : .labelColor)
        cell.imageView?.image = col.icon?(item)
        return cell
    }

    func tableViewSelectionDidChange(_ notification: Notification) { onSelect?(selected) }

    func tableView(_ tableView: NSTableView, rowViewForRow row: Int) -> NSTableRowView? {
        guard let z = zebra else { return nil }
        let v = ZebraRowView()
        v.stripe = row % 2 == 1 ? z : nil
        return v
    }

    @objc private func doubleClicked() {
        let r = table.clickedRow
        if r >= 0 && r < rows.count { onDoubleClick?(rows[r]) }
    }

    func menuNeedsUpdate(_ menu: NSMenu) {
        menu.removeAllItems()
        guard let m = menuFor?(targetRows) else { return }
        for item in m.items { m.removeItem(item); menu.addItem(item) }
    }

    // MARK: 拖放

    func tableView(_ tableView: NSTableView, pasteboardWriterForRow row: Int) -> NSPasteboardWriting? {
        guard row < rows.count else { return nil }
        return dragWriter?(rows[row])
    }

    func tableView(_ tableView: NSTableView, validateDrop info: NSDraggingInfo, proposedRow row: Int, proposedDropOperation op: NSTableView.DropOperation) -> NSDragOperation {
        guard let v = dropValidate else { return [] }
        if op == .on, row < rows.count {
            let r = v(info, rows[row])
            if r != [] { return r }
        }
        tableView.setDropRow(-1, dropOperation: .on)
        return v(info, nil)
    }

    func tableView(_ tableView: NSTableView, acceptDrop info: NSDraggingInfo, row: Int, dropOperation: NSTableView.DropOperation) -> Bool {
        let target = (row >= 0 && row < rows.count && dropOperation == .on) ? rows[row] : nil
        return dropAccept?(info, target) ?? false
    }
}

/// 淡斑马纹的行。
final class ZebraRowView: NSTableRowView {
    var stripe: NSColor?
    override func drawBackground(in dirtyRect: NSRect) {
        guard let s = stripe else { return }
        s.setFill()
        NSBezierPath(roundedRect: bounds.insetBy(dx: 6, dy: 0), xRadius: 6, yRadius: 6).fill()
    }
}

/// 让表格响应删除键、回车、空格（Quick Look）。
final class KeyTableView: NSTableView {
    weak var owner: DataTable?
    var externalDrop: ExternalDrop?

    override func draggingEntered(_ sender: NSDraggingInfo) -> NSDragOperation {
        if let d = externalDrop, ExternalDrop.isExternal(sender) { return d.operation(sender, in: self, stage: "entered") }
        return super.draggingEntered(sender)
    }

    override func draggingUpdated(_ sender: NSDraggingInfo) -> NSDragOperation {
        if let d = externalDrop, ExternalDrop.isExternal(sender) { return d.operation(sender, in: self, stage: "updated") }
        return super.draggingUpdated(sender)
    }

    override func draggingExited(_ sender: NSDraggingInfo?) {
        if externalDrop != nil, let s = sender, ExternalDrop.isExternal(s) { ExternalDrop.log.notice("external drag exited"); return }
        super.draggingExited(sender)
    }

    override func prepareForDragOperation(_ sender: NSDraggingInfo) -> Bool {
        if externalDrop != nil, ExternalDrop.isExternal(sender) { return true }
        return super.prepareForDragOperation(sender)
    }

    override func performDragOperation(_ sender: NSDraggingInfo) -> Bool {
        if let d = externalDrop, ExternalDrop.isExternal(sender) { return d.perform(sender, in: self) }
        return super.performDragOperation(sender)
    }

    override func concludeDragOperation(_ sender: NSDraggingInfo?) {
        if externalDrop != nil, let s = sender, ExternalDrop.isExternal(s) { return }
        super.concludeDragOperation(sender)
    }
    override func keyDown(with event: NSEvent) {
        guard let o = owner else { return super.keyDown(with: event) }
        let sel = o.selected
        switch event.keyCode {
        case 51 where event.modifierFlags.contains(.command): if !sel.isEmpty, let f = o.onDelete { f(sel); return }
        case 36, 76: if !sel.isEmpty, let f = o.onReturn { f(sel); return }
        case 49: if let f = o.onSpace { f(sel); return }
        default: break
        }
        super.keyDown(with: event)
    }
}
