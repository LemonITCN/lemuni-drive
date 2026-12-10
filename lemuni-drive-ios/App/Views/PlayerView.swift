import AVFoundation
import AVKit
import LemuniDriveKit
import SwiftUI
import UIKit

// 在线播放（docs/spec.md §15.6）：不先下载整份文件，AVPlayer 直接连内核的本机播放端口（127.0.0.1，/play/<令牌>/…）。
//   入口：点开视频 / 音频文件、右键菜单「在线播放」（BrowserPane）。
//   选流：原文件 AVFoundation 能直接播时用原画，否则用网盘转码流的 default；顶栏菜单切清晰度，切换时保持播放位置。
//   播放控制（播放 / 暂停、进度、音量、倍速 0.5～2、全屏、画中画）由 AVPlayerViewController 提供。
//   画中画开始时收起播放页（播放器对象留在窗口级的 PlayerPresenter 里），从画中画还原时重新弹出。
//   播放地址失效（内核在后台让出后重启，令牌随之作废）时自动重新取一次地址并回到原位置。

/// 打开播放页的入口（经环境变量交给窗格）。download：「不能在线播放」时的「下载」按钮走窗格原有的下载流程。
struct OpenPlayerAction {
    let run: (JSON, @escaping () -> Void) -> Void
    func callAsFunction(_ entry: JSON, download: @escaping () -> Void) { run(entry, download) }
}

private struct OpenPlayerKey: EnvironmentKey {
    static let defaultValue: OpenPlayerAction? = nil
}

extension EnvironmentValues {
    var openPlayer: OpenPlayerAction? {
        get { self[OpenPlayerKey.self] }
        set { self[OpenPlayerKey.self] = newValue }
    }
}

/// 文件能不能用在线播放打开（音视频）。
enum OnlinePlayback {
    static func supports(_ e: JSON) -> Bool {
        guard !e["is_dir"].bool, e["kind"].str != "storage", e["kind"].str != "remote" else { return false }
        let k = FileKind.of(name: e["name"].str, isDir: false, mime: e["mime"].str)
        return k == .video || k == .audio
    }
}

// MARK: - 窗口级

/// 一个窗口当前的播放会话（画中画期间播放页收起，会话仍在）。
@MainActor
final class PlayerPresenter: ObservableObject {
    @Published var model: PlayerModel?
    @Published var shown = false
    private var restoreCompletion: ((Bool) -> Void)?

    func open(_ entry: JSON, download: @escaping () -> Void) {
        model?.close()
        let m = PlayerModel(entry: entry)
        m.onDownload = { [weak self] in
            self?.dismiss()
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.4) { download() }
        }
        m.onPiPStarted = { [weak self] in self?.shown = false }
        m.onPiPRestore = { [weak self] done in
            guard let self else { done(false); return }
            self.restoreCompletion = done
            self.shown = true
        }
        m.onPiPStopped = { [weak self] in
            guard let self, !self.shown else { return }
            self.close()
        }
        model = m
        shown = true
        m.start()
    }

    /// 播放页出现后通知画中画还原完成。
    func appeared() {
        guard let done = restoreCompletion else { return }
        restoreCompletion = nil
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.3) { done(true) }
    }

    func dismiss() { shown = false }

    /// 播放页关闭（不是因为画中画收起）时结束会话。
    func dismissed() {
        guard let m = model, !m.inPiP else { return }
        close()
    }

    func close() {
        model?.close()
        model = nil
        restoreCompletion?(false)
        restoreCompletion = nil
    }
}

struct PlayerHost: ViewModifier {
    @StateObject private var presenter = PlayerPresenter()

    func body(content: Content) -> some View {
        content
            .environment(\.openPlayer, OpenPlayerAction { entry, download in presenter.open(entry, download: download) })
            .fullScreenCover(isPresented: $presenter.shown, onDismiss: { presenter.dismissed() }) {
                if let m = presenter.model {
                    PlayerScreen(model: m, onClose: { presenter.dismiss() })
                        .onAppear { presenter.appeared() }
                }
            }
    }
}

// MARK: - 播放会话

@MainActor
final class PlayerModel: NSObject, ObservableObject, AVPlayerViewControllerDelegate {
    enum Phase: Equatable {
        case loading
        case playing
        /// 不能在线播放（transcoding：网盘还在转码）。
        case unsupported(transcoding: Bool)
        case failed(String)
    }

    let entry: JSON
    let player = AVPlayer()
    let controller = AVPlayerViewController()
    @Published private(set) var phase: Phase = .loading
    @Published private(set) var info: PlayInfo?
    @Published private(set) var current: PlaySource?
    private(set) var inPiP = false

    var onDownload: (() -> Void)?
    var onPiPStarted: (() -> Void)?
    var onPiPRestore: ((@escaping (Bool) -> Void) -> Void)?
    var onPiPStopped: (() -> Void)?

    private var statusObservation: NSKeyValueObservation?
    private var timeControlObservation: NSKeyValueObservation?
    private var failObserver: NSObjectProtocol?
    /// 准备好之后要跳到的位置（切清晰度 / 重新取地址时保持进度）。
    private var pendingSeek: CMTime?
    /// 上次自动重新取地址的时间（30 秒内只自动重试一次，避免反复失败时打转）。
    private var lastAutoReload: Date?
    private var loadTask: Task<Void, Never>?
    private var closed = false

    var isAudio: Bool { FileKind.of(name: entry["name"].str, isDir: false, mime: entry["mime"].str) == .audio }

    init(entry: JSON) {
        self.entry = entry
        super.init()
        controller.player = player
        controller.delegate = self
        controller.allowsPictureInPicturePlayback = true
        controller.canStartPictureInPictureAutomaticallyFromInline = true
        controller.speeds = [0.5, 0.75, 1, 1.25, 1.5, 2].map { AVPlaybackSpeed(rate: $0, localizedName: Self.speedName($0)) }
        if isAudio, let overlay = controller.contentOverlayView {
            let icon = UIImageView(image: UIImage(systemName: "music.note", withConfiguration: UIImage.SymbolConfiguration(pointSize: 72, weight: .light)))
            icon.tintColor = .secondaryLabel
            icon.translatesAutoresizingMaskIntoConstraints = false
            overlay.addSubview(icon)
            NSLayoutConstraint.activate([icon.centerXAnchor.constraint(equalTo: overlay.centerXAnchor),
                                         icon.centerYAnchor.constraint(equalTo: overlay.centerYAnchor)])
        }
        timeControlObservation = player.observe(\.timeControlStatus, options: [.initial, .new]) { p, _ in
            let active = p.timeControlStatus != .paused
            Task { @MainActor in AppModel.shared.mediaPlaying = active }
        }
    }

    private static func speedName(_ r: Float) -> String {
        r == 1 ? L("正常", "Normal") : String(format: "%gx", r)
    }

    func start() {
        let session = AVAudioSession.sharedInstance()
        try? session.setCategory(.playback, mode: isAudio ? .default : .moviePlayback)
        try? session.setActive(true)
        reload(keep: nil, sourceID: nil)
    }

    func close() {
        guard !closed else { return }
        closed = true
        loadTask?.cancel()
        player.pause()
        player.replaceCurrentItem(with: nil)
        statusObservation = nil
        timeControlObservation = nil
        if let o = failObserver { NotificationCenter.default.removeObserver(o) }
        failObserver = nil
        AppModel.shared.mediaPlaying = false
        try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
    }

    /// 取播放地址（POST /fs/play），选源播放。sourceID 为空时按默认规则选。
    func reload(keep: CMTime?, sourceID: String?) {
        if current == nil { phase = .loading }
        loadTask?.cancel()
        let path = entry["path"].str
        loadTask = Task { [weak self] in
            do {
                let j = try await AppModel.shared.client.post("/fs/play", ["path": JSON(path)], timeout: 60)
                guard let self, !Task.isCancelled, !self.closed else { return }
                let i = PlayInfo(j)
                self.info = i
                guard let s = sourceID.flatMap(i.source(id:)) ?? i.initialSource else {
                    self.current = nil
                    self.phase = .unsupported(transcoding: i.transcoding)
                    return
                }
                self.play(s, at: keep)
            } catch {
                guard let self, !Task.isCancelled, !self.closed else { return }
                self.phase = .failed(errorText(error))
            }
        }
    }

    /// 切清晰度：保持当前播放位置与倍速。
    func select(_ s: PlaySource) {
        guard s != current || phase != .playing else { return }
        lastAutoReload = nil
        let t = player.currentItem == nil ? pendingSeek : player.currentTime()
        play(s, at: t)
    }

    func retry() {
        lastAutoReload = nil
        reload(keep: currentPosition, sourceID: current?.id)
    }

    /// 出错后改用原画。
    func useOriginal() {
        guard let o = info?.original else { return }
        lastAutoReload = nil
        play(o, at: currentPosition)
    }

    var canUseOriginal: Bool { info?.original != nil && current?.isOriginal != true }

    private var currentPosition: CMTime? {
        if let t = pendingSeek { return t }
        let t = player.currentTime()
        return t.isValid && t.seconds > 0 ? t : nil
    }

    private func play(_ s: PlaySource, at time: CMTime?) {
        guard let url = s.resolved() else {
            current = s
            phase = .failed(L("本机播放服务没有启动，暂时不能在线播放", "The local playback service isn't running, so this can't be played online right now"))
            return
        }
        current = s
        phase = .playing
        pendingSeek = (time?.isValid == true && (time?.seconds ?? 0) > 0) ? time : nil
        let item = AVPlayerItem(url: url)
        statusObservation = item.observe(\.status, options: [.new]) { [weak self] item, _ in
            Task { @MainActor in self?.statusChanged(item) }
        }
        if let o = failObserver { NotificationCenter.default.removeObserver(o) }
        failObserver = NotificationCenter.default.addObserver(forName: .AVPlayerItemFailedToPlayToEndTime, object: item, queue: .main) { [weak self] n in
            let err = n.userInfo?[AVPlayerItemFailedToPlayToEndTimeErrorKey] as? Error
            Task { @MainActor in self?.failed(item, err) }
        }
        player.replaceCurrentItem(with: item)
        player.play()
    }

    private func statusChanged(_ item: AVPlayerItem) {
        guard item === player.currentItem else { return }
        switch item.status {
        case .readyToPlay:
            if let t = pendingSeek {
                pendingSeek = nil
                player.seek(to: t, toleranceBefore: .zero, toleranceAfter: CMTime(seconds: 1, preferredTimescale: 600))
            }
        case .failed:
            failed(item, item.error)
        default:
            break
        }
    }

    /// 播放失败：先自动重新取一次地址（内核重启后旧令牌失效）；仍失败时向播放地址要内核的错误说明（如需要会员）显示给用户。
    private func failed(_ item: AVPlayerItem, _ error: Error?) {
        guard item === player.currentItem, !closed else { return }
        let keep = currentPosition
        if lastAutoReload.map({ Date().timeIntervalSince($0) > 30 }) ?? true {
            lastAutoReload = Date()
            reload(keep: keep, sourceID: current?.id)
            return
        }
        let url = current?.resolved()
        let fallback = error.map { ($0 as NSError).localizedDescription } ?? L("播放失败", "Playback failed")
        player.pause()
        Task { [weak self] in
            var msg = fallback
            if let url, let m = await Self.probe(url) { msg = m }
            guard let self, item === self.player.currentItem else { return }
            self.pendingSeek = keep
            self.phase = .failed(msg)
        }
    }

    /// 读播放地址返回的错误：内核出错时是 {"error": {"message"}}，令牌失效时是纯文字。成功（2xx）返回 nil。
    private nonisolated static func probe(_ url: URL) async -> String? {
        var req = URLRequest(url: url, timeoutInterval: 15)
        req.setValue("bytes=0-0", forHTTPHeaderField: "Range")
        guard let (data, resp) = try? await URLSession.shared.data(for: req), let h = resp as? HTTPURLResponse,
              !(200..<300).contains(h.statusCode) else { return nil }
        if let j = try? JSON.parse(data), let m = j["error"]["message"].string, !m.isEmpty { return m }
        let text = String(decoding: data.prefix(300), as: UTF8.self).trimmingCharacters(in: .whitespacesAndNewlines)
        return text.isEmpty ? "HTTP \(h.statusCode)" : text
    }

    // MARK: AVPlayerViewControllerDelegate（画中画）

    nonisolated func playerViewControllerDidStartPictureInPicture(_ playerViewController: AVPlayerViewController) {
        Task { @MainActor in
            self.inPiP = true
            self.onPiPStarted?()
        }
    }

    nonisolated func playerViewControllerDidStopPictureInPicture(_ playerViewController: AVPlayerViewController) {
        Task { @MainActor in
            self.inPiP = false
            self.onPiPStopped?()
        }
    }

    nonisolated func playerViewController(_ playerViewController: AVPlayerViewController,
                                          restoreUserInterfaceForPictureInPictureStopWithCompletionHandler completionHandler: @escaping (Bool) -> Void) {
        Task { @MainActor in
            if let r = self.onPiPRestore { r(completionHandler) } else { completionHandler(false) }
        }
    }
}

// MARK: - 播放页

struct PlayerScreen: View {
    @ObservedObject var model: PlayerModel
    var onClose: () -> Void

    var body: some View {
        NavigationStack {
            ZStack {
                Color.black.ignoresSafeArea()
                content
            }
            .navigationTitle(model.entry["name"].str)
            .navigationBarTitleDisplayMode(.inline)
            .toolbarBackground(.black, for: .navigationBar)
            .toolbarBackground(.visible, for: .navigationBar)
            .toolbarColorScheme(.dark, for: .navigationBar)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(action: onClose) { Image(systemName: "xmark") }
                        .accessibilityLabel(L("关闭", "Close"))
                }
                ToolbarItem(placement: .primaryAction) { qualityMenu }
            }
        }
        .environment(\.colorScheme, .dark)
    }

    @ViewBuilder private var content: some View {
        switch model.phase {
        case .loading:
            ProgressView().controlSize(.large)
        case .playing:
            PlayerControllerView(controller: model.controller).ignoresSafeArea(edges: .bottom)
        case .unsupported(let transcoding):
            message(symbol: transcoding ? "hourglass" : "play.slash",
                    text: transcoding ? L("网盘正在转码这个文件，请稍后再试", "The storage service is still transcoding this file. Try again later.")
                                      : L("这个格式不能在线播放", "This format can't be played online")) {
                if transcoding { Button(L("重试", "Try Again")) { model.retry() }.buttonStyle(.bordered) }
                downloadButton
            }
        case .failed(let text):
            message(symbol: "exclamationmark.triangle", text: text) {
                Button(L("重试", "Try Again")) { model.retry() }.buttonStyle(.bordered)
                if model.canUseOriginal {
                    Button(L("改用原画", "Play Original")) { model.useOriginal() }.buttonStyle(.bordered)
                }
                downloadButton
            }
        }
    }

    private var downloadButton: some View {
        Button { model.onDownload?() } label: { Label(L("下载", "Download"), systemImage: "arrow.down.circle") }
            .buttonStyle(.borderedProminent)
    }

    private func message<B: View>(symbol: String, text: String, @ViewBuilder buttons: () -> B) -> some View {
        VStack(spacing: 16) {
            Image(systemName: symbol).font(.system(size: 40, weight: .light)).foregroundStyle(.secondary)
            Text(text).font(.callout).multilineTextAlignment(.center).foregroundStyle(.primary)
            HStack(spacing: 12) { buttons() }
        }
        .padding(32)
        .frame(maxWidth: 480)
    }

    /// 清晰度：「原画」= 原文件，其余为网盘转码各档。
    @ViewBuilder private var qualityMenu: some View {
        if let info = model.info, !info.sources.isEmpty {
            Menu {
                ForEach(info.sources) { s in
                    Button { model.select(s) } label: {
                        if s.id == model.current?.id { Label(title(s), systemImage: "checkmark") } else { Text(title(s)) }
                    }
                }
            } label: {
                HStack(spacing: 4) {
                    Text(model.current.map(title) ?? L("清晰度", "Quality"))
                    Image(systemName: "chevron.down").font(.caption2.weight(.semibold))
                }
            }
            .accessibilityLabel(L("清晰度", "Quality"))
        }
    }

    private func title(_ s: PlaySource) -> String { s.isOriginal ? L("原画", "Original") : s.label }
}

/// 复用会话里的同一个 AVPlayerViewController（画中画期间它要一直活着，播放页重新弹出时接回来）。
struct PlayerControllerView: UIViewControllerRepresentable {
    let controller: AVPlayerViewController
    func makeUIViewController(context: Context) -> AVPlayerViewController { controller }
    func updateUIViewController(_ vc: AVPlayerViewController, context: Context) {}
}
