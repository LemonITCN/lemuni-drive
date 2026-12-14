import AppKit
import LemuniDriveKit

/// 客户端升级的接口（/api/v1/client/update*，docs/desktop.md §10）。自测换成固定数据。
protocol UpdateService: Sendable {
    func status() async throws -> JSON
    func check() async throws -> JSON
    func download() async throws -> JSON
    func cancelDownload() async throws -> JSON
}

struct LiveUpdateService: UpdateService {
    func status() async throws -> JSON { try await AppState.shared.local.get("/client/update") }
    func check() async throws -> JSON { try await AppState.shared.local.post("/client/update", timeout: 60) }
    func download() async throws -> JSON { try await AppState.shared.local.post("/client/update/download", timeout: 60) }
    func cancelDownload() async throws -> JSON { try await AppState.shared.local.delete("/client/update/download") }
}

/// 「软件更新」对话框：检查结果、下载进度、版本说明（Markdown 排版）与「下载更新 / 重启并安装」。
/// 关于页的「检查更新…」「查看更新…」与主窗口的更新横幅都打开它；检查、下载与验签都在守护进程里做。
final class UpdateSheet: SheetController {
    private let service: UpdateService
    private let checkOnOpen: Bool
    private var info: JSON = .null
    private var checking = false
    private var poll: Task<Void, Never>?
    /// 自测用：读完状态（检查结束）。
    private(set) var isLoaded = false

    init(service: UpdateService = LiveUpdateService(), check: Bool) {
        self.service = service
        checkOnOpen = check
        super.init(title: tr("update.title"), ok: tr("update.download"), cancel: tr("common.close"))
        width = 600
    }
    required init?(coder: NSCoder) { fatalError() }

    /// 打开对话框；check 为 true 时先检查一次。
    static func open(check: Bool, in window: NSWindow?) {
        UpdateSheet(check: check).present(in: window)
    }

    override func build() {
        let outer = onClose
        onClose = { [weak self] in
            self?.poll?.cancel()
            outer?()
        }
        onOK = { [weak self] in await self?.primary() ?? true }
        AppState.shared.events.on(self) { [weak self] type, _ in
            guard let self, !self.checking else { return }
            if type == "client.update" || type == "update.available" { Task { await self.reload() } }
        }
        checking = checkOnOpen
        render()
        Task {
            if checkOnOpen { await runCheck() } else { await reload() }
        }
    }

    // MARK: - 数据

    private func reload() async {
        do { show(try await service.status()) } catch { showError(errText(error)) }
    }

    private func runCheck() async {
        checking = true
        render()
        do {
            let u = try await service.check()
            checking = false
            show(u)
        } catch {
            checking = false
            if let u = try? await service.status() { show(u) } else { render() }
            showError(errText(error))
        }
    }

    private func show(_ u: JSON) {
        info = u
        if service is LiveUpdateService { AppState.shared.noteUpdate(u) }
        isLoaded = true
        render()
        if u["download"]["state"].str == "downloading" { schedulePoll() }
    }

    private func schedulePoll() {
        guard poll == nil else { return }
        poll = Task { [weak self] in
            try? await Task.sleep(nanoseconds: 600_000_000)
            guard let self, !Task.isCancelled else { return }
            self.poll = nil
            await self.reload()
        }
    }

    // MARK: - 主按钮

    private enum Action { case none, download, install, openPage }

    private var action: Action {
        let available = info["available"].bool
        guard available, !checking else { return .none }
        guard info["can_install"].bool else { return .openPage }
        switch info["download"]["state"].str {
        case "ready": return .install
        case "downloading": return .none
        default: return .download
        }
    }

    private func primary() async -> Bool {
        switch action {
        case .none:
            return true
        case .openPage:
            NSWorkspace.shared.open(URL(string: info["url"].string ?? "https://github.com/LemonITCN/lemuni-drive/releases/latest")!)
            return true
        case .download:
            do { show(try await service.download()) } catch { showError(errText(error)) }
            return false
        case .install:
            await install()
            return false
        }
    }

    /// 重启并安装：确认（列出进行中的传输与未上传完的缓存）→ 守护进程启动替换程序 → 界面立即退出。
    private func install() async {
        let st = AppState.shared
        let parent = view.window?.sheetParent ?? view.window
        await st.refreshSummary()
        var lines = [tr("update.install_message", ["v": info["download"]["version"].str])]
        if !st.running.isEmpty { lines.append(tr("quit.pending_tasks", ["n": st.running.count])) }
        let uploads = st.mounts.reduce(0) { $0 + $1["pending_uploads"].int }
        if uploads > 0 { lines.append(tr("quit.pending_uploads", ["n": uploads])) }
        close()
        guard await Dialog.confirm(tr("update.install_title"), lines.joined(separator: "\n"), ok: tr("update.install"), in: parent) else { return }
        do {
            let r = try await st.local.post("/client/update/apply", ["pid": JSON(Int(ProcessInfo.processInfo.processIdentifier))], timeout: 60)
            if r["action"].str == "quit" {
                st.stopEvents()
                NSApp.terminate(nil)
            } else if r["action"].str == "manual" {
                Dialog.alert(r["message"].str, r["command"].str, style: .informational, in: parent)
            }
        } catch {
            Dialog.error(error, in: parent)
        }
    }

    // MARK: - 界面

    private func render() {
        guard isViewLoaded else { return }
        body.arrangedSubviews.forEach { $0.removeFromSuperview() }
        let u = info
        let dl = u["download"]
        let state = dl["state"].str
        let available = u["available"].bool
        let inner = width - 40

        // 程序已经换成新版本、后台服务还是旧的：先重启后台服务完成更新
        if AppState.shared.needsRestart && service is LiveUpdateService {
            let restart = UI.button(tr("banner.restart_now")) { [weak self] in
                Task {
                    await App.delegate?.restartDaemon()
                    await self?.reload()
                }
            }
            add(UI.hstack([UI.label(tr("banner.restart"), size: 12, weight: .semibold), UI.spacer(), restart]), full: true)
        }

        // 状态
        let icon = NSImageView(image: NSApp.applicationIconImage ?? NSImage())
        icon.widthAnchor.constraint(equalToConstant: 48).isActive = true
        icon.heightAnchor.constraint(equalToConstant: 48).isActive = true
        let headline: String
        if checking { headline = tr("update.checking") }
        else if available { headline = tr("about.update_available", ["v": u["latest"].str]) }
        else if let e = u["error"].string, !e.isEmpty { headline = tr("update.failed_check", ["e": e]) }
        else if !u["checked_at"].isNull { headline = tr("about.up_to_date", ["t": Fmt.date(u["checked_at"].date)]) }
        else { headline = tr("about.not_checked") }
        let head = UI.label(headline, size: 14, weight: .semibold, wrap: true)
        head.preferredMaxLayoutWidth = inner - 70
        var lines: [NSView] = [head, UI.secondary(tr("update.current", ["v": u["current"].string.flatMap { $0.isEmpty ? nil : $0 } ?? App.version]), size: 12)]
        if checking {
            let spin = NSProgressIndicator()
            spin.style = .bar
            spin.isIndeterminate = true
            spin.controlSize = .small
            spin.startAnimation(nil)
            spin.widthAnchor.constraint(equalToConstant: 280).isActive = true
            lines.append(spin)
        }
        add(UI.hstack([icon, UI.vstack(lines, spacing: 4)], spacing: 14, align: .top))

        // 下载进度
        if state == "downloading" {
            let bar = NSProgressIndicator()
            bar.style = .bar
            bar.controlSize = .small
            let total = dl["total"].int64, done = dl["done"].int64
            bar.isIndeterminate = total <= 0
            if total > 0 { bar.minValue = 0; bar.maxValue = Double(total); bar.doubleValue = Double(done) } else { bar.startAnimation(nil) }
            bar.widthAnchor.constraint(equalToConstant: 300).isActive = true
            let text = total > 0 ? "\(Fmt.bytes(done)) / \(Fmt.bytes(total))" : Fmt.bytes(done)
            let cancel = UI.button(tr("common.cancel")) { [weak self] in
                Task {
                    guard let self else { return }
                    do { self.show(try await self.service.cancelDownload()) } catch { self.showError(errText(error)) }
                }
            }
            cancel.controlSize = .small
            add(UI.vstack([UI.secondary(tr("update.downloading", ["v": dl["version"].str]), size: 12),
                           UI.hstack([bar, UI.mono(text, size: 11, select: false), cancel], spacing: 8)], spacing: 6))
        }
        if state == "ready" && available && u["can_install"].bool {
            add(UI.label(tr("update.ready", ["v": dl["version"].str]), size: 12, color: .systemGreen))
        }
        if state == "failed", let e = dl["error"].string, !e.isEmpty {
            add(wrapped(tr("update.download_failed", ["e": e]), .systemRed, inner))
        }
        if available && !u["can_install"].bool, let r = u["reason"].string, !r.isEmpty {
            add(wrapped(r, .secondaryLabelColor, inner))
        }
        let last = u["last_result"]
        if !last.isNull && !last["ok"].bool {
            add(wrapped(tr("update.last_failed", ["v": last["to"].str, "e": last["message"].str]), .systemOrange, inner))
        }

        // 版本说明
        if available, !checking, let n = u["notes"].string, !n.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            add(UI.separator(), full: true)
            add(UI.label(tr("update.notes"), size: 12.5, weight: .semibold))
            add(MarkdownView.make(n, width: inner, maxHeight: 340))
        }

        add(UI.separator(), full: true)
        add(labeled(UI.secondary(tr("update.hint"), size: 11.5), info: tr("update.info")))

        // 主按钮
        switch action {
        case .none:
            okButton.isHidden = true
            cancelButton.keyEquivalent = "\r"
        case .download, .install, .openPage:
            okButton.isHidden = false
            okButton.title = action == .install ? tr("update.install") : action == .download ? tr("update.download") : tr("about.download")
            okButton.keyEquivalent = "\r"
            cancelButton.keyEquivalent = "\u{1b}"
        }
        view.layoutSubtreeIfNeeded()
        view.window?.setContentSize(view.fittingSize)
    }

    private func add(_ v: NSView, full: Bool = false) {
        body.addArrangedSubview(v)
        if full { v.widthAnchor.constraint(equalTo: body.widthAnchor).isActive = true }
    }

    private func wrapped(_ text: String, _ color: NSColor, _ w: CGFloat) -> NSTextField {
        let t = UI.label(text, size: 12, color: color, wrap: true)
        t.preferredMaxLayoutWidth = w
        return t
    }
}
