import AppKit
import LemuniDriveKit

/// 关于页里的「更新」一节：只显示一行状态与按钮（docs/desktop.md §10）。检查结果、下载进度、版本说明与
/// 「下载更新 / 重启并安装」都在「软件更新」对话框（UpdateSheet）里：「检查更新…」先检查再打开，「查看更新…」直接打开。
@MainActor
final class UpdatePane: NSObject {
    let view = NSStackView()
    private weak var window: NSWindow?
    private var info: JSON = .null

    init(window: NSWindow?) {
        self.window = window
        super.init()
        view.orientation = .vertical
        view.alignment = .leading
        view.spacing = 8
        AppState.shared.events.on(self) { [weak self] type, _ in
            if type == "client.update" || type == "update.available" { self?.refresh() }
        }
    }

    func load() {
        refresh()
    }

    private func refresh() {
        Task {
            if let u = try? await AppState.shared.local.get("/client/update") { show(u) }
        }
    }

    private func show(_ u: JSON) {
        info = u
        AppState.shared.noteUpdate(u)
        view.arrangedSubviews.forEach { $0.removeFromSuperview() }
        let dl = u["download"]
        let state = dl["state"].string ?? "idle"
        let available = u["available"].bool

        // 程序已经换成新版本、后台服务还是旧的：先重启后台服务完成更新
        if AppState.shared.needsRestart {
            let restart = UI.button(tr("banner.restart_now"), primary: true) { [weak self] in
                Task {
                    await App.delegate?.restartDaemon()
                    self?.refresh()
                }
            }
            view.addArrangedSubview(UI.hstack([UI.label(tr("banner.restart"), size: 12, weight: .semibold), UI.spacer(), restart]))
        }

        // 状态行
        var line: String
        if available && state == "downloading" {
            let total = dl["total"].int64, done = dl["done"].int64
            line = total > 0 ? tr("update.downloading_pct", ["v": dl["version"].str, "p": Int(Double(done) * 100 / Double(total))])
                             : tr("update.downloading", ["v": dl["version"].str])
        } else if available && state == "ready" && u["can_install"].bool { line = tr("update.ready", ["v": dl["version"].str]) }
        else if available { line = tr("about.update_available", ["v": u["latest"].str]) }
        else if let e = u["error"].string, !e.isEmpty { line = tr("update.failed_check", ["e": e]) }
        else if !u["checked_at"].isNull { line = tr("about.up_to_date", ["t": Fmt.date(u["checked_at"].date)]) }
        else { line = tr("about.not_checked") }
        let label = UI.label(line, size: 12, weight: available ? .semibold : .regular)
        label.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        var row: [NSView] = [label, UI.spacer(), UI.button(tr("about.check")) { [weak self] in self?.openSheet(check: true) }]
        if available {
            row.append(UI.button(tr("about.view_update"), primary: true) { [weak self] in self?.openSheet(check: false) })
        }
        view.addArrangedSubview(UI.hstack(row))

        // 上次更新的结果（替换程序写下，新守护进程读走）
        let last = u["last_result"]
        if !last.isNull && !last["ok"].bool {
            let t = UI.label(tr("update.last_failed", ["v": last["to"].str, "e": last["message"].str]), size: 11.5, color: .systemOrange, wrap: true)
            t.preferredMaxLayoutWidth = 560
            view.addArrangedSubview(t)
        }
        view.addArrangedSubview(labeled(UI.secondary(tr("update.hint"), size: 11.5), info: tr("update.info")))
    }

    private func openSheet(check: Bool) {
        let sheet = UpdateSheet(check: check)
        sheet.onClose = { [weak self] in self?.refresh() }
        sheet.present(in: window ?? view.window)
    }
}
