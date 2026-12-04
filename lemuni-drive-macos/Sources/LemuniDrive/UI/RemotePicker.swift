import AppKit
import LemuniDriveKit

/// 选择统一命名空间里的目录（复制 / 移动目标、挂载源、定时任务、系统级占位）：NSBrowser 分栏浏览，按需加载。
final class RemotePicker: SheetController, NSBrowserDelegate {
    private let browser = NSBrowser()
    private let pathField = UI.field("", width: nil)
    private var dirs: [String: [JSON]] = [:]
    private var loading = Set<String>()
    private let start: String
    private let api: LemuniClient
    private let allowRoot: Bool
    var onPick: ((String) -> Void)?

    init(title: String, start: String = "/", ok: String, allowRoot: Bool = false, api: LemuniClient = AppState.shared.api) {
        self.start = start
        self.api = api
        self.allowRoot = allowRoot
        super.init(title: title, ok: ok)
        width = 640
    }
    required init?(coder: NSCoder) { fatalError() }

    override func build() {
        browser.delegate = self
        browser.hasHorizontalScroller = true
        browser.separatesColumns = true
        browser.minColumnWidth = 150
        browser.isTitled = false
        browser.allowsMultipleSelection = false
        browser.translatesAutoresizingMaskIntoConstraints = false
        browser.heightAnchor.constraint(equalToConstant: 280).isActive = true
        browser.target = self
        browser.action = #selector(changed)
        pathField.isEditable = true
        body.addArrangedSubview(browser)
        body.addArrangedSubview(UI.form([(tr("picker.path"), pathField)], labelWidth: 60))
        browser.widthAnchor.constraint(equalTo: body.widthAnchor).isActive = true
        pathField.stringValue = start
        onOK = { [weak self] in
            guard let self else { return true }
            let p = self.pathField.stringValue.trimmingCharacters(in: .whitespaces)
            if p.isEmpty || !p.hasPrefix("/") || (p == "/" && !self.allowRoot) {
                self.showError(tr("picker.invalid"))
                return false
            }
            self.onPick?(p)
            return true
        }
        load("/")
    }

    private func load(_ path: String) {
        guard dirs[path] == nil, !loading.contains(path) else { return }
        loading.insert(path)
        Task {
            var all: [JSON] = []
            var cursor: String?
            repeat {
                guard let r = try? await api.get("/fs/list", ["path": path, "cursor": cursor, "limit": "1000"], timeout: 60) else { break }
                all += r.items.filter { $0["is_dir"].bool }
                cursor = r["next_cursor"].string.flatMap { $0.isEmpty ? nil : $0 }
            } while cursor != nil && all.count < 5000
            dirs[path] = all
            loading.remove(path)
            browser.loadColumnZero()
            restore()
        }
    }

    /// 按起始路径逐级展开。
    private func restore() {
        let comps = Paths.components(start)
        var p = "/"
        for (col, c) in comps.enumerated() {
            guard let list = dirs[p], let row = list.firstIndex(where: { $0["name"].str == c }) else { return }
            browser.selectRow(row, inColumn: col)
            p = Paths.join(p, c)
            if dirs[p] == nil { load(p); return }
        }
    }

    private func path(forColumn col: Int) -> String {
        if col == 0 { return "/" }
        return browser.path(toColumn: col).isEmpty ? "/" : browser.path(toColumn: col)
    }

    @objc private func changed() {
        let p = browser.path()
        pathField.stringValue = p.isEmpty ? "/" : p
    }

    func browser(_ sender: NSBrowser, numberOfRowsInColumn column: Int) -> Int {
        let p = path(forColumn: column)
        if let c = dirs[p] { return c.count }
        load(p)
        return 0
    }

    func browser(_ sender: NSBrowser, willDisplayCell cell: Any, atRow row: Int, column: Int) {
        guard let c = cell as? NSBrowserCell, let list = dirs[path(forColumn: column)], row < list.count else { return }
        let e = list[row]
        c.title = e["name"].str
        c.image = Icons.file(e, size: 16)
        c.isLeaf = false
    }
}
