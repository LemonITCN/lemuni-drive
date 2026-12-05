import UIKit
import UniformTypeIdentifiers

// 分享扩展：在其他 App（微信、浏览器、备忘录……）的分享面板里选「LemuniDrive」，把别人分享的网盘链接交给主 App。
//
// 扩展本身不启动内核、不联网：只把收到的文字（链接 + 附近的提取码）放进 App Group 的 UserDefaults（10 分钟内有效，
// 主 App 取出即删），然后提示用户打开 LemuniDrive——主 App 回到前台时会自动弹出「打开分享链接」对话框。
// 系统不允许分享扩展直接拉起主 App（extensionContext.open 只对少数扩展类型有效），这里先试一次，不行就只提示。
// 界面用 UIKit 原生控件，颜色取自 docs/design.md 的令牌。

final class ShareViewController: UIViewController {
    private static let group = "group.cn.lemonit.lemunidrive"
    private static let textKey = "share.handoff.text"
    private static let timeKey = "share.handoff.time"

    private let card = UIView()
    private let icon = UIImageView()
    private let titleLabel = UILabel()
    private let detailLabel = UILabel()
    private let linkLabel = UILabel()
    private let doneButton = UIButton(type: .system)
    private let spinner = UIActivityIndicatorView(style: .medium)

    private static var chinese: Bool { (Locale.preferredLanguages.first ?? "en").hasPrefix("zh") }
    private static func L(_ zh: String, _ en: String) -> String { chinese ? zh : en }

    private static func dynamic(_ light: UInt32, _ dark: UInt32) -> UIColor {
        UIColor { tc in
            let v = tc.userInterfaceStyle == .dark ? dark : light
            return UIColor(red: CGFloat((v >> 16) & 0xFF) / 255, green: CGFloat((v >> 8) & 0xFF) / 255, blue: CGFloat(v & 0xFF) / 255, alpha: 1)
        }
    }

    private let surface = dynamic(0xFFFFFF, 0x1C221E)
    private let line = dynamic(0xE1E7E1, 0x2A322D)
    private let fg = dynamic(0x17201A, 0xE8EEE9)
    private let fg2 = dynamic(0x5C685F, 0xA3ADA6)
    private let accent = dynamic(0x2F9E57, 0x4CC277)
    private let accentSoft = dynamic(0xE3F3E8, 0x1D3325)
    private let warn = dynamic(0xC27A12, 0xE0A54A)

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = UIColor.black.withAlphaComponent(0.25)
        buildCard()
        collect()
    }

    private func buildCard() {
        card.backgroundColor = surface
        card.layer.cornerRadius = 16
        card.layer.cornerCurve = .continuous
        card.layer.borderWidth = 1
        card.layer.borderColor = line.resolvedColor(with: traitCollection).cgColor
        card.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(card)

        icon.image = UIImage(systemName: "link", withConfiguration: UIImage.SymbolConfiguration(pointSize: 20, weight: .regular))
        icon.tintColor = accent
        icon.contentMode = .center
        icon.backgroundColor = accentSoft
        icon.layer.cornerRadius = 24
        icon.translatesAutoresizingMaskIntoConstraints = false

        titleLabel.font = .systemFont(ofSize: 17, weight: .semibold)
        titleLabel.textColor = fg
        titleLabel.textAlignment = .center
        titleLabel.numberOfLines = 0
        titleLabel.text = Self.L("正在读取…", "Reading…")

        linkLabel.font = .monospacedSystemFont(ofSize: 12, weight: .regular)
        linkLabel.textColor = fg2
        linkLabel.textAlignment = .center
        linkLabel.lineBreakMode = .byTruncatingMiddle

        detailLabel.font = .systemFont(ofSize: 14)
        detailLabel.textColor = fg2
        detailLabel.textAlignment = .center
        detailLabel.numberOfLines = 0

        var cfg = UIButton.Configuration.filled()
        cfg.baseBackgroundColor = accent
        cfg.baseForegroundColor = .white
        cfg.cornerStyle = .medium
        cfg.title = Self.L("好", "OK")
        cfg.contentInsets = NSDirectionalEdgeInsets(top: 10, leading: 24, bottom: 10, trailing: 24)
        doneButton.configuration = cfg
        doneButton.addTarget(self, action: #selector(done), for: .touchUpInside)
        doneButton.isHidden = true

        spinner.startAnimating()

        let stack = UIStackView(arrangedSubviews: [icon, titleLabel, linkLabel, detailLabel, spinner, doneButton])
        stack.axis = .vertical
        stack.alignment = .center
        stack.spacing = 10
        stack.setCustomSpacing(16, after: detailLabel)
        stack.translatesAutoresizingMaskIntoConstraints = false
        card.addSubview(stack)

        NSLayoutConstraint.activate([
            card.centerXAnchor.constraint(equalTo: view.centerXAnchor),
            card.centerYAnchor.constraint(equalTo: view.centerYAnchor),
            card.widthAnchor.constraint(lessThanOrEqualToConstant: 360),
            card.leadingAnchor.constraint(greaterThanOrEqualTo: view.leadingAnchor, constant: 24),
            card.trailingAnchor.constraint(lessThanOrEqualTo: view.trailingAnchor, constant: -24),
            card.widthAnchor.constraint(equalToConstant: 360).withPriority(.defaultHigh),
            icon.widthAnchor.constraint(equalToConstant: 48),
            icon.heightAnchor.constraint(equalToConstant: 48),
            stack.topAnchor.constraint(equalTo: card.topAnchor, constant: 24),
            stack.bottomAnchor.constraint(equalTo: card.bottomAnchor, constant: -20),
            stack.leadingAnchor.constraint(equalTo: card.leadingAnchor, constant: 20),
            stack.trailingAnchor.constraint(equalTo: card.trailingAnchor, constant: -20),
            linkLabel.widthAnchor.constraint(lessThanOrEqualTo: stack.widthAnchor),
        ])
    }

    override func traitCollectionDidChange(_ previous: UITraitCollection?) {
        super.traitCollectionDidChange(previous)
        card.layer.borderColor = line.resolvedColor(with: traitCollection).cgColor
    }

    // MARK: 读取分享内容

    private func collect() {
        let items = (extensionContext?.inputItems as? [NSExtensionItem]) ?? []
        var parts: [String] = []
        let lock = NSLock()
        let group = DispatchGroup()
        for item in items {
            if let t = item.attributedContentText?.string, !t.isEmpty { lock.lock(); parts.append(t); lock.unlock() }
            for p in item.attachments ?? [] {
                if p.hasItemConformingToTypeIdentifier(UTType.url.identifier) {
                    group.enter()
                    p.loadItem(forTypeIdentifier: UTType.url.identifier) { v, _ in
                        if let u = v as? URL, ["http", "https"].contains(u.scheme?.lowercased() ?? "") {
                            lock.lock(); parts.append(u.absoluteString); lock.unlock()
                        }
                        group.leave()
                    }
                } else if p.hasItemConformingToTypeIdentifier(UTType.plainText.identifier) {
                    group.enter()
                    p.loadItem(forTypeIdentifier: UTType.plainText.identifier) { v, _ in
                        if let s = v as? String {
                            lock.lock(); parts.append(s); lock.unlock()
                        }
                        group.leave()
                    }
                }
            }
        }
        group.notify(queue: .main) { [weak self] in self?.finish(parts) }
    }

    /// 去重后合并（同一个链接可能既是 URL 附件又在正文里）。
    private func merge(_ parts: [String]) -> String {
        var out: [String] = []
        for p in parts.map({ $0.trimmingCharacters(in: .whitespacesAndNewlines) }) where !p.isEmpty {
            if out.contains(where: { $0.contains(p) }) { continue }
            out.removeAll { p.contains($0) }
            out.append(p)
        }
        return out.joined(separator: "\n")
    }

    private func finish(_ parts: [String]) {
        spinner.stopAnimating()
        spinner.isHidden = true
        doneButton.isHidden = false
        let text = String(merge(parts).prefix(8192))
        guard let host = Self.firstHost(text) else {
            icon.image = UIImage(systemName: "questionmark", withConfiguration: UIImage.SymbolConfiguration(pointSize: 20))
            icon.tintColor = warn
            titleLabel.text = Self.L("没有找到链接", "No link found")
            detailLabel.text = Self.L("请分享包含网盘分享链接的文字或网址。", "Share text or a web address that contains a share link.")
            return
        }
        guard let d = UserDefaults(suiteName: Self.group) else {
            titleLabel.text = Self.L("无法交给 LemuniDrive", "Couldn't hand this to LemuniDrive")
            detailLabel.text = Self.L("请复制链接后在 LemuniDrive 里粘贴。", "Copy the link and paste it in LemuniDrive.")
            return
        }
        d.set(text, forKey: Self.textKey)
        d.set(Date().timeIntervalSince1970, forKey: Self.timeKey)
        linkLabel.text = host
        icon.image = UIImage(systemName: "checkmark", withConfiguration: UIImage.SymbolConfiguration(pointSize: 20, weight: .semibold))
        titleLabel.text = Self.L("已交给 LemuniDrive", "Sent to LemuniDrive")
        detailLabel.text = Self.L("打开 LemuniDrive，就能查看分享里的文件并选择要转存的内容（10 分钟内有效）。",
                                  "Open LemuniDrive to browse the shared files and choose what to save (within 10 minutes).")
        // 能直接拉起主 App 时拉起（多数系统版本上分享扩展不支持，失败时保持提示）
        if let url = URL(string: "lemunidrive://share") {
            extensionContext?.open(url) { [weak self] ok in
                if ok { DispatchQueue.main.async { self?.done() } }
            }
        }
    }

    /// 文字里第一个网址的「域名/路径开头」（只用于显示，不含查询参数与提取码）。
    static func firstHost(_ text: String) -> String? {
        guard let re = try? NSRegularExpression(pattern: #"(?:https?://)?((?:[A-Za-z0-9-]+\.)+[A-Za-z]{2,})(/[^\s?#，。]*)?"#, options: [.caseInsensitive]) else { return nil }
        let ns = text as NSString
        guard let m = re.firstMatch(in: text, range: NSRange(location: 0, length: ns.length)) else { return nil }
        let host = ns.substring(with: m.range(at: 1))
        let path = m.range(at: 2).location != NSNotFound ? ns.substring(with: m.range(at: 2)) : ""
        guard !path.isEmpty || text.lowercased().contains("http") else { return nil }
        return host + (path.count > 4 ? String(path.prefix(4)) + "…" : path)
    }

    @objc private func done() {
        extensionContext?.completeRequest(returningItems: nil)
    }
}

private extension NSLayoutConstraint {
    func withPriority(_ p: UILayoutPriority) -> NSLayoutConstraint {
        priority = p
        return self
    }
}
