import AppKit
import AVFoundation
import AVKit
import LemuniDriveKit

/// 在线播放窗口（spec §15.6）：不下载整个文件，边下边播。
/// 原文件（original）经守护进程本机播放端口按区段读取；系统播放不了的格式改用网盘转码后的 HLS（streams），可切清晰度。
/// 自带进度、音量、倍速、全屏、画中画（AVPlayerView）。每个文件一个窗口，同一文件再次打开时把已有窗口提到前面。
@MainActor
final class PlayerWindowController: NSWindowController, NSWindowDelegate {
    private static var open: [String: PlayerWindowController] = [:]

    /// 能在线播放的条目（音视频文件；存储 / 服务器条目除外）。
    static func playable(_ e: JSON) -> Bool {
        !e["is_dir"].bool && e["kind"].isNull && [.video, .audio].contains(FileKind.of(e))
    }

    /// AVFoundation 能直接播的扩展名（其余格式优先用网盘转码流）。
    static let nativeExts: Set<String> = ["mp4", "m4v", "mov", "3gp", "3g2", "mp3", "m4a", "m4b", "aac", "wav", "aif", "aiff", "aifc", "caf", "ac3", "eac3", "flac", "ts", "m2ts", "mts"]

    /// download：播放不了时「下载」按钮走的下载流程（文件页的下载）。
    static func show(_ e: JSON, in parent: NSWindow?, download: @escaping (JSON) -> Void) {
        let path = e["path"].str
        if let c = open[path] { c.showWindow(nil); c.window?.makeKeyAndOrderFront(nil); return }
        let c = PlayerWindowController(entry: e)
        c.download = download
        open[path] = c
        c.showWindow(nil)
        c.load(parent: parent)
    }

    private struct Source {
        let id: String  // "" = 原画
        let label: String
        let url: URL
    }

    private let entry: JSON
    private let isAudio: Bool
    private let playerView = AVPlayerView()
    private let player = AVPlayer()
    private let quality = NSPopUpButton(frame: .zero, pullsDown: false)
    private let status = NSTextField(labelWithString: "")
    private let spinner = NSProgressIndicator()
    private var sources: [Source] = []
    private var current: Source?
    private var itemObs: NSKeyValueObservation?
    private var loadTask: Task<Void, Never>?
    private var download: ((JSON) -> Void)?

    private init(entry: JSON) {
        self.entry = entry
        isAudio = FileKind.of(entry) == .audio
        let size = isAudio ? NSSize(width: 520, height: 150) : NSSize(width: 960, height: 560)
        let w = NSWindow(contentRect: NSRect(origin: .zero, size: size), styleMask: [.titled, .closable, .miniaturizable, .resizable, .fullSizeContentView],
                         backing: .buffered, defer: false)
        w.title = entry["name"].str
        w.titlebarAppearsTransparent = !isAudio
        w.isReleasedWhenClosed = false
        w.minSize = isAudio ? NSSize(width: 380, height: 120) : NSSize(width: 420, height: 260)
        w.collectionBehavior.insert(.fullScreenPrimary)
        w.setFrameAutosaveName(isAudio ? "LemuniPlayerAudio" : "LemuniPlayerVideo")
        if w.frame.origin == .zero { w.center() }
        super.init(window: w)
        w.delegate = self
        buildUI()
    }

    required init?(coder: NSCoder) { fatalError() }

    private func buildUI() {
        guard let w = window, let content = w.contentView else { return }
        content.wantsLayer = true
        content.layer?.backgroundColor = isAudio ? NSColor.windowBackgroundColor.cgColor : NSColor.black.cgColor

        playerView.player = player
        playerView.controlsStyle = isAudio ? .inline : .floating
        playerView.showsFullScreenToggleButton = !isAudio
        playerView.allowsPictureInPicturePlayback = !isAudio
        playerView.speeds = [0.5, 0.75, 1, 1.25, 1.5, 2].map {
            AVPlaybackSpeed(rate: $0, localizedName: $0 == 1 ? tr("player.speed_normal") : String(format: "%gx", $0))
        }
        playerView.translatesAutoresizingMaskIntoConstraints = false
        content.addSubview(playerView)

        status.textColor = isAudio ? .secondaryLabelColor : NSColor(white: 1, alpha: 0.85)
        status.alignment = .center
        status.maximumNumberOfLines = 4
        status.lineBreakMode = .byWordWrapping
        status.translatesAutoresizingMaskIntoConstraints = false
        spinner.style = .spinning
        spinner.controlSize = .small
        spinner.translatesAutoresizingMaskIntoConstraints = false
        if !isAudio { spinner.appearance = NSAppearance(named: .darkAqua) }
        content.addSubview(status)
        content.addSubview(spinner)

        NSLayoutConstraint.activate([
            playerView.leadingAnchor.constraint(equalTo: content.leadingAnchor),
            playerView.trailingAnchor.constraint(equalTo: content.trailingAnchor),
            playerView.topAnchor.constraint(equalTo: isAudio ? content.safeAreaLayoutGuide.topAnchor : content.topAnchor),
            playerView.bottomAnchor.constraint(equalTo: content.bottomAnchor),
            spinner.centerXAnchor.constraint(equalTo: content.centerXAnchor),
            spinner.centerYAnchor.constraint(equalTo: content.centerYAnchor, constant: -14),
            status.centerXAnchor.constraint(equalTo: content.centerXAnchor),
            status.topAnchor.constraint(equalTo: spinner.bottomAnchor, constant: 10),
            status.widthAnchor.constraint(lessThanOrEqualTo: content.widthAnchor, constant: -48),
        ])

        // 清晰度：标题栏右侧
        quality.controlSize = .small
        quality.font = .systemFont(ofSize: NSFont.smallSystemFontSize)
        quality.target = self
        quality.action = #selector(qualityChanged)
        quality.isHidden = true
        quality.toolTip = tr("player.quality")
        let acc = NSTitlebarAccessoryViewController()
        let box = NSView(frame: NSRect(x: 0, y: 0, width: 120, height: 28))
        quality.frame = NSRect(x: 4, y: 3, width: 108, height: 22)
        box.addSubview(quality)
        acc.view = box
        acc.layoutAttribute = .trailing
        w.addTitlebarAccessoryViewController(acc)
    }

    private func setBusy(_ text: String?) {
        if let text {
            spinner.isHidden = false
            spinner.startAnimation(nil)
            status.stringValue = text
        } else {
            spinner.stopAnimation(nil)
            spinner.isHidden = true
            status.stringValue = ""
        }
    }

    private func showMessage(_ text: String) {
        spinner.stopAnimation(nil)
        spinner.isHidden = true
        status.stringValue = text
    }

    /// 播放地址的基准：本机守护进程用它返回的绝对地址；管理远程服务器时用服务器对外地址拼相对路径。
    private func resolve(_ u: JSON) -> URL? {
        if let m = AppState.shared.managing {
            var base = m["url"].str
            while base.hasSuffix("/") { base.removeLast() }
            return URL(string: base + u["path"].str)
        }
        return URL(string: u["url"].str)
    }

    private func load(parent: NSWindow?) {
        setBusy(tr("player.loading"))
        loadTask = Task { [weak self] in
            guard let self else { return }
            let r: JSON
            do {
                r = try await AppState.shared.api.post("/fs/play", ["path": JSON(entry["path"].str)], timeout: 90)
            } catch {
                self.showMessage(errText(error))
                return
            }
            var list: [Source] = []
            if let u = resolve(r["original"]) { list.append(Source(id: "", label: tr("player.original"), url: u)) }
            for s in r["streams"].array {
                if let u = resolve(s) { list.append(Source(id: s["id"].str, label: s["label"].str, url: u)) }
            }
            sources = list
            let ext = (entry["name"].str as NSString).pathExtension.lowercased()
            let native = Self.nativeExts.contains(ext)
            let streamDefault = list.first { !$0.id.isEmpty && $0.id == r["default"].str } ?? list.first { !$0.id.isEmpty }
            let pick: Source? = native ? list.first { $0.id.isEmpty } : (streamDefault ?? list.first { $0.id.isEmpty })

            quality.removeAllItems()
            for s in list { quality.addItem(withTitle: s.label) }
            quality.isHidden = list.count < 2

            guard let pick else { showMessage(tr("player.no_source")); return }
            if !native && streamDefault == nil && r["transcoding"].bool {
                // 系统播放不了、网盘还在转码：仍然试原画（部分格式 AVFoundation 能播），失败再提示
                status.stringValue = tr("player.transcoding")
            }
            play(pick, at: .zero, autoplay: true)
        }
    }

    private func play(_ s: Source, at time: CMTime, autoplay: Bool) {
        current = s
        if let i = sources.firstIndex(where: { $0.id == s.id }) { quality.selectItem(at: i) }
        setBusy(tr("player.loading"))
        let item = AVPlayerItem(url: s.url)
        itemObs = item.observe(\.status, options: [.new]) { [weak self] item, _ in
            let st = item.status
            let err = item.error
            Task { @MainActor in self?.itemStatus(st, error: err, source: s) }
        }
        player.replaceCurrentItem(with: item)
        if time.isValid && time.seconds > 0 {
            item.seek(to: time, toleranceBefore: .zero, toleranceAfter: .positiveInfinity, completionHandler: nil)
        }
        if autoplay { player.play() }
    }

    private func itemStatus(_ st: AVPlayerItem.Status, error: Error?, source: Source) {
        guard current?.id == source.id else { return }
        switch st {
        case .readyToPlay:
            setBusy(nil)
        case .failed:
            Task { await self.explainFailure(source, error: error) }
        default:
            break
        }
    }

    /// 播放失败：转码流先向播放地址要一次，拿内核返回的具体原因（需要会员、正在转码等）；原画失败多半是格式不支持。
    private func explainFailure(_ s: Source, error: Error?) async {
        var text = error?.localizedDescription ?? tr("player.failed")
        if !s.id.isEmpty {
            if let (data, resp) = try? await URLSession.shared.data(from: s.url), let h = resp as? HTTPURLResponse, h.statusCode >= 400 {
                let j = (try? JSON.parse(data)) ?? .null
                if let m = j["error"]["message"].string, !m.isEmpty { text = m }
            }
        } else {
            let hasStream = sources.contains { !$0.id.isEmpty }
            text = hasStream ? tr("player.unsupported_try_quality") : tr("player.unsupported")
        }
        guard current?.id == s.id else { return }
        showMessage(text)
        if s.id.isEmpty, !sources.contains(where: { !$0.id.isEmpty }) {
            offerDownload(text)
        }
    }

    private func offerDownload(_ text: String) {
        guard let w = window else { return }
        let a = NSAlert()
        a.messageText = tr("player.unsupported_title")
        a.informativeText = text
        a.addButton(withTitle: tr("files.download") + "…")
        a.addButton(withTitle: tr("common.cancel"))
        a.beginSheetModal(for: w) { [weak self] r in
            guard r == .alertFirstButtonReturn, let self else { return }
            let e = self.entry
            let dl = self.download
            self.close()
            dl?(e)
        }
    }

    @objc private func qualityChanged() {
        let i = quality.indexOfSelectedItem
        guard sources.indices.contains(i), sources[i].id != current?.id else { return }
        let t = player.currentTime()
        let playing = player.rate > 0 || player.timeControlStatus == .waitingToPlayAtSpecifiedRate
        play(sources[i], at: t, autoplay: playing || player.currentItem?.status != .readyToPlay)
    }

    func windowWillClose(_ notification: Notification) {
        loadTask?.cancel()
        itemObs = nil
        player.pause()
        player.replaceCurrentItem(with: nil)
        Self.open.removeValue(forKey: entry["path"].str)
    }
}
