import AppKit
import LemuniDriveKit

/// 属性（desktop.md §6.2：哈希、直链）：GET /fs/stat，按需 /fs/hash、/fs/link。
final class InfoSheet: SheetController {
    private var entry: JSON
    private let grid = NSGridView()
    private let hashOut = UI.mono("", size: 11)
    private let linkOut = UI.mono("", size: 11)

    init(entry: JSON) {
        self.entry = entry
        super.init(title: entry["name"].str, ok: tr("common.done"))
        width = 520
        cancelButton.isHidden = true
    }
    required init?(coder: NSCoder) { fatalError() }

    override func build() {
        let header = UI.hstack([NSImageView(image: Icons.file(entry, size: 40)), UI.vstack([
            UI.label(entry["name"].str, size: 14, weight: .semibold),
            UI.secondary(Icons.kind(entry) + (entry["is_dir"].bool ? "" : " · " + Fmt.bytes(entry["size"].int64))),
        ], spacing: 2)], spacing: 10)
        body.addArrangedSubview(header)
        body.addArrangedSubview(UI.separator())
        grid.rowSpacing = 6
        grid.columnSpacing = 10
        body.addArrangedSubview(grid)
        fill()
        if !entry["is_dir"].bool {
            let algo = UI.popup([("md5", "MD5"), ("sha1", "SHA-1"), ("sha256", "SHA-256")])
            let hashBtn = UI.button(tr("info.compute_hash")) { [weak self] in self?.hash(algo.selectedValue) }
            let linkBtn = UI.button(tr("info.get_link")) { [weak self] in self?.link() }
            body.addArrangedSubview(UI.separator())
            body.addArrangedSubview(UI.hstack([algo, hashBtn, UI.spacer(), linkBtn]))
            body.addArrangedSubview(hashOut)
            body.addArrangedSubview(linkOut)
            for v in [hashOut, linkOut] { v.preferredMaxLayoutWidth = width - 40; v.isHidden = true }
        }
        for v in body.arrangedSubviews where v is NSBox { v.widthAnchor.constraint(equalTo: body.widthAnchor).isActive = true }
        Task {
            if let e = try? await AppState.shared.api.get("/fs/stat", ["path": entry["path"].str]) {
                entry = e
                fill()
            }
        }
    }

    private func fill() {
        while grid.numberOfRows > 0 { grid.removeRow(at: 0) }
        var rows: [(String, String)] = [
            (tr("info.path"), entry["path"].str),
            (tr("files.col_modified"), Fmt.date(entry["mod_time"].date)),
        ]
        if !entry["is_dir"].bool {
            let n = entry["size"].int64
            rows.append((tr("files.col_size"), n < 1024 ? Fmt.bytes(n) : "\(Fmt.bytes(n)) (\(n.formatted()) B)"))
        }
        if let m = entry["mime"].string, !m.isEmpty { rows.append(("MIME", m)) }
        if let s = entry["storage"].string, !s.isEmpty { rows.append((tr("info.storage"), s)) }
        if let id = entry["id"].string, !id.isEmpty { rows.append((tr("info.driver_id"), id)) }
        for (k, v) in entry["hashes"].object.sorted(by: { $0.key < $1.key }) { rows.append((k.uppercased(), v.str)) }
        if entry["pinned"].bool { rows.append((tr("info.pinned"), tr("common.yes"))) }
        for (k, v) in rows {
            let l = UI.secondary(k, size: 12)
            l.alignment = .right
            let val = UI.mono(v, size: 11.5)
            val.preferredMaxLayoutWidth = width - 160
            grid.addRow(with: [l, val])
        }
        if grid.numberOfColumns > 0 { grid.column(at: 0).xPlacement = .trailing; grid.column(at: 0).width = 100 }
    }

    private func hash(_ algo: String) {
        hashOut.isHidden = false
        hashOut.stringValue = tr("info.computing")
        Task {
            do {
                let r = try await AppState.shared.api.get("/fs/hash", ["path": entry["path"].str, "algo": algo], timeout: 600)
                hashOut.stringValue = "\(algo.uppercased()): \(r["hash"].str)"
            } catch { hashOut.stringValue = errText(error) }
        }
    }

    private func link() {
        linkOut.isHidden = false
        linkOut.stringValue = tr("info.computing")
        Task {
            do {
                let r = try await AppState.shared.api.post("/fs/link", ["path": JSON(entry["path"].str), "expires_seconds": 900, "download": true])
                linkOut.stringValue = r["url"].str + "\n" + tr("info.link_expires", ["t": Fmt.date(r["expires"].date)])
                Clipboard.copy(r["url"].str)
            } catch { linkOut.stringValue = errText(error) }
        }
    }
}

/// 分享（驱动原生分享链接，POST /shares）。
final class ShareSheet: SheetController {
    private let paths: [String]
    private let expiry = UI.popup([("86400", ""), ("604800", ""), ("2592000", ""), ("0", "")])
    private let password = UI.field("", placeholder: "", width: 200)
    private let result = UI.mono("", size: 12)

    init(paths: [String]) {
        self.paths = paths
        super.init(title: tr("files.share"), ok: tr("share.create"))
    }
    required init?(coder: NSCoder) { fatalError() }

    override func build() {
        for (i, t) in [tr("share.1d"), tr("share.7d"), tr("share.30d"), tr("share.never")].enumerated() { expiry.item(at: i)?.title = t }
        expiry.selectItem(at: 1)
        password.placeholderString = tr("share.password_ph")
        body.addArrangedSubview(UI.secondary(paths.count == 1 ? paths[0] : tr("files.count", ["n": paths.count]), size: 12))
        body.addArrangedSubview(UI.form([(tr("share.expiry"), expiry), (tr("share.password"), labeled(password, info: tr("share.password_info")))], labelWidth: 90))
        result.isHidden = true
        result.preferredMaxLayoutWidth = width - 40
        body.addArrangedSubview(result)
        onOK = { [weak self] in
            guard let self else { return true }
            if !self.result.isHidden { return true }
            do {
                var b: JSON = ["paths": JSON(self.paths), "expires_seconds": JSON(Int(self.expiry.selectedValue) ?? 0)]
                if !self.password.stringValue.isEmpty { b["password"] = JSON(self.password.stringValue) }
                let r = try await AppState.shared.api.post("/shares", b)
                var text = r["url"].str
                if let p = r["password"].string, !p.isEmpty { text += "\n" + tr("share.password") + ": " + p }
                self.result.stringValue = text
                self.result.isHidden = false
                Clipboard.copy(text)
                self.okButton.title = tr("common.done")
                self.cancelButton.isHidden = true
                return false
            } catch {
                self.showError(errText(error))
                return false
            }
        }
    }
}

/// 删除确认（spec §8.3「删除确认」）：「移到回收站」（默认）/「彻底删除」/「取消」。
/// 打开前先调 POST /fs/delete-info：回收站是 LemuniDrive 模拟的（存储没有可用的自带回收站）时，
/// 在回收站说明旁放「i」说明文件其实还在存储的隐藏目录里；网盘自带回收站不显示「i」。
final class DeleteSheet: SheetController {
    enum Choice { case trash, purge }

    private let items: [JSON]
    private let info: JSON
    private let preferPurge: Bool
    private let purgeButton = NSButton(title: tr("files.delete_purge"), target: nil, action: nil)
    var onChoice: ((Choice) -> Void)?

    /// info 为 /fs/delete-info 的结果；取不到时传 .null（照样给两个按钮，不显示「i」）。
    init(items: [JSON], info: JSON, preferPurge: Bool = false) {
        self.items = items
        self.info = info
        self.preferPurge = preferPurge
        let title = items.count == 1 ? tr("files.delete_one", ["name": items[0]["name"].str]) : tr("files.delete_many", ["n": items.count])
        super.init(title: title, ok: tr("files.delete_to_trash"))
        width = 440
    }
    required init?(coder: NSCoder) { fatalError() }

    var mode: String { info["mode"].str }
    var trashOff: Bool { mode == "off" }
    /// 取不到说明时按可以彻底删除处理（真没有权限时内核会拒绝并报错）。
    var canPurge: Bool { info.isNull || info["can_purge"].bool }
    var days: Int { max(0, Int(info["days"].int64)) }

    /// 用模拟回收站的存储名（统一路径第一段，去重，保持顺序）。
    var emulatedStorages: [String] {
        var seen = Set<String>(), out: [String] = []
        for it in info["items"].array where it["mode"].str == "emulated" {
            let name = it["path"].str.split(separator: "/").first.map(String.init) ?? ""
            if !name.isEmpty, seen.insert(name).inserted { out.append(name) }
        }
        return out
    }

    static func emulatedText(storages: [String], days: Int, mixed: Bool) -> String {
        let d = days > 0 ? days : 30
        let shown = storages.prefix(3).joined(separator: L10n.isZh ? "、" : ", ") + (storages.count > 3 ? (L10n.isZh ? " 等" : ", …") : "")
        let head = mixed && !storages.isEmpty ? tr("files.delete_emulated_some", ["names": shown]) : tr("files.delete_emulated_all")
        return head + tr("files.delete_emulated_detail", ["days": d])
    }

    override func build() {
        let trashLine: NSView
        if trashOff {
            trashLine = UI.label(tr("files.delete_trash_off"), size: 12, color: .secondaryLabelColor, wrap: true)
        } else {
            let text = days > 0 ? tr("files.delete_trash_detail", ["days": days]) : tr("files.delete_trash_detail_nodays")
            let l = UI.label(text, size: 12, color: .secondaryLabelColor, wrap: true)
            let emu = emulatedStorages
            if !emu.isEmpty {
                trashLine = UI.hstack([l, InfoButton(Self.emulatedText(storages: emu, days: days, mixed: mode == "mixed")), UI.spacer()], spacing: 4)
            } else {
                trashLine = l
            }
        }
        body.addArrangedSubview(trashLine)
        if mode == "mixed" && info["items"].array.contains(where: { $0["mode"].str == "off" }) {
            body.addArrangedSubview(UI.label(tr("files.delete_some_off"), size: 12, color: .secondaryLabelColor, wrap: true))
        }
        if canPurge && !trashOff {
            body.addArrangedSubview(UI.label(tr("files.delete_purge_detail"), size: 12, color: .secondaryLabelColor, wrap: true))
        }
        purgeButton.bezelStyle = .rounded
        purgeButton.hasDestructiveAction = true
        purgeButton.contentTintColor = .systemRed
        purgeButton.onAction { [weak self] _ in self?.choose(.purge) }
        purgeButton.isHidden = !canPurge
        if trashOff {
            // 回收站关闭：只能彻底删除，主按钮就是它
            okButton.title = tr("files.delete_purge")
            okButton.hasDestructiveAction = true
            purgeButton.isHidden = true
        } else if preferPurge && canPurge {
            okButton.keyEquivalent = ""
            purgeButton.keyEquivalent = "\r"
        }
        footer.insertView(purgeButton, at: 0, in: .leading)
        onOK = { [weak self] in
            guard let self else { return true }
            self.choose(self.trashOff ? .purge : .trash)
            return false
        }
    }

    private func choose(_ c: Choice) {
        close()
        onChoice?(c)
    }
}
