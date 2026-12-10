import AppKit
import LemuniDriveKit

/// 关于页里的「更新」一节：客户端整包升级（docs/desktop.md §10）。检查、下载与验签都在守护进程里做
/// （/api/v1/client/update*：官网与 GitHub 两边都查、Ed25519 验签、核对 SHA-256），这里只显示状态、进度与按钮；
/// 「重启并安装」后守护进程启动替换程序，界面立即退出，替换程序把「应用程序」里的 LemuniDrive.app 换成新版本并重新打开。
@MainActor
final class UpdatePane: NSObject {
    let view = NSStackView()
    private weak var window: NSWindow?
    private var info: JSON = .null
    private var poll: Task<Void, Never>?
    private var busy = false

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

    deinit { poll?.cancel() }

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
        let canInstall = u["can_install"].bool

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
        if let e = u["error"].string, !e.isEmpty, !available { line = tr("update.failed_check", ["e": e]) }
        else if available { line = tr("about.update_available", ["v": u["latest"].str]) }
        else if !u["checked_at"].isNull { line = tr("about.up_to_date", ["t": Fmt.date(u["checked_at"].date)]) }
        else { line = tr("about.not_checked") }
        let check = UI.button(tr("about.check")) { [weak self] in self?.check() }
        check.isEnabled = !busy && state != "downloading"
        var row: [NSView] = [UI.label(line, size: 12, weight: available ? .semibold : .regular), UI.spacer(), check]
        if available && canInstall {
            switch state {
            case "ready":
                row.append(UI.button(tr("update.install"), primary: true) { [weak self] in self?.install() })
            case "downloading":
                break
            default:
                row.append(UI.button(tr("update.download"), primary: true) { [weak self] in self?.download() })
            }
        } else if available {
            row.append(UI.button(tr("about.download"), primary: true) {
                NSWorkspace.shared.open(URL(string: u["url"].string ?? "https://github.com/LemonITCN/lemuni-drive/releases/latest")!)
            })
        }
        view.addArrangedSubview(UI.hstack(row))

        // 下载进度
        if state == "downloading" {
            let bar = NSProgressIndicator()
            bar.style = .bar
            bar.controlSize = .small
            let total = dl["total"].int64, done = dl["done"].int64
            bar.isIndeterminate = total <= 0
            if total > 0 { bar.minValue = 0; bar.maxValue = Double(total); bar.doubleValue = Double(done) } else { bar.startAnimation(nil) }
            bar.widthAnchor.constraint(equalToConstant: 360).isActive = true
            let text = total > 0 ? "\(Fmt.bytes(done)) / \(Fmt.bytes(total))" : Fmt.bytes(done)
            let cancel = UI.button(tr("common.cancel")) {
                Task { if let u = try? await AppState.shared.local.delete("/client/update/download") { self.show(u) } }
            }
            cancel.controlSize = .small
            view.addArrangedSubview(UI.hstack([UI.secondary(tr("update.downloading", ["v": dl["version"].str]), size: 11.5), bar,
                                               UI.mono(text, size: 11), cancel], spacing: 8))
            schedulePoll()
        } else {
            poll?.cancel()
            poll = nil
        }
        if state == "ready" && available && canInstall {
            view.addArrangedSubview(UI.secondary(tr("update.ready", ["v": dl["version"].str]), size: 11.5))
        }
        if state == "failed", let e = dl["error"].string, !e.isEmpty {
            view.addArrangedSubview(UI.label(tr("update.download_failed", ["e": e]), size: 11.5, color: .systemRed, wrap: true))
        }
        if available && !canInstall, let r = u["reason"].string, !r.isEmpty {
            let t = UI.label(r, size: 11.5, color: .secondaryLabelColor, wrap: true)
            t.preferredMaxLayoutWidth = 560
            view.addArrangedSubview(t)
        }
        // 上次更新的结果（替换程序写下，新守护进程读走）
        let last = u["last_result"]
        if !last.isNull && !last["ok"].bool {
            let t = UI.label(tr("update.last_failed", ["v": last["to"].str, "e": last["message"].str]), size: 11.5, color: .systemOrange, wrap: true)
            t.preferredMaxLayoutWidth = 560
            view.addArrangedSubview(t)
        }
        // 版本说明
        if available, let n = u["notes"].string, !n.isEmpty {
            view.addArrangedSubview(UI.label(tr("update.notes"), size: 11.5, weight: .semibold))
            let t = UI.label(n, size: 11.5, color: .secondaryLabelColor, wrap: true)
            t.preferredMaxLayoutWidth = 560
            view.addArrangedSubview(t)
        }
        view.addArrangedSubview(labeled(UI.secondary(tr("update.hint"), size: 11.5), info: tr("update.info")))
    }

    private func schedulePoll() {
        guard poll == nil else { return }
        poll = Task { [weak self] in
            while !Task.isCancelled {
                try? await Task.sleep(nanoseconds: 600_000_000)
                guard let self, !Task.isCancelled else { return }
                if let u = try? await AppState.shared.local.get("/client/update") {
                    self.poll = nil
                    self.show(u)
                    return
                }
            }
        }
    }

    private func check() {
        busy = true
        show(info)
        Task {
            defer { busy = false }
            do { show(try await AppState.shared.local.post("/client/update", timeout: 60)) } catch {
                busy = false
                refresh()
                Dialog.error(error, in: window)
            }
        }
    }

    private func download() {
        Task {
            do { show(try await AppState.shared.local.post("/client/update/download", timeout: 60)) } catch { Dialog.error(error, in: window) }
        }
    }

    /// 重启并安装：确认（列出进行中的传输与未上传完的缓存）→ 守护进程启动替换程序 → 界面立即退出。
    private func install() {
        Task {
            let st = AppState.shared
            await st.refreshSummary()
            var lines = [tr("update.install_message", ["v": info["download"]["version"].str])]
            if !st.running.isEmpty { lines.append(tr("quit.pending_tasks", ["n": st.running.count])) }
            let uploads = st.mounts.reduce(0) { $0 + $1["pending_uploads"].int }
            if uploads > 0 { lines.append(tr("quit.pending_uploads", ["n": uploads])) }
            guard await Dialog.confirm(tr("update.install_title"), lines.joined(separator: "\n"), ok: tr("update.install"), in: window) else { return }
            do {
                let r = try await st.local.post("/client/update/apply", ["pid": JSON(Int(ProcessInfo.processInfo.processIdentifier))], timeout: 60)
                if r["action"].str == "quit" {
                    st.stopEvents()
                    NSApp.terminate(nil)
                } else if r["action"].str == "manual" {
                    Dialog.alert(r["message"].str, r["command"].str, style: .informational, in: window)
                }
            } catch {
                Dialog.error(error, in: window)
                refresh()
            }
        }
    }
}
