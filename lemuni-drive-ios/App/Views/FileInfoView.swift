import LemuniDriveKit
import SwiftUI

/// 简介：路径、大小、时间、哈希（计算）、直链（POST /fs/link）。
struct FileInfoView: View {
    @State var entry: JSON
    @EnvironmentObject var model: AppModel
    @Environment(\.dismiss) private var dismiss
    @State private var algo = "sha256"
    @State private var hash: String?
    @State private var hashing = false
    @State private var link: JSON?
    @State private var linking = false

    var body: some View {
        Form {
            SwiftUI.Section {
                ValueRow(title: L("路径", "Path"), value: entry["path"].str, mono: true)
                ValueRow(title: L("修改时间", "Modified"), value: Fmt.date(entry["mod_time"].date))
                if !entry["is_dir"].bool {
                    let n = entry["size"].int64
                    ValueRow(title: L("大小", "Size"), value: n < 1000 ? Fmt.bytes(n) : "\(Fmt.bytes(n)) (\(n.formatted()) B)")
                }
                if let m = entry["mime"].string, !m.isEmpty { ValueRow(title: "MIME", value: m) }
                if let s = entry["storage"].string, !s.isEmpty { ValueRow(title: L("存储", "Storage"), value: s) }
                ForEach(entry["hashes"].object.sorted(by: { $0.key < $1.key }), id: \.key) { k, v in
                    ValueRow(title: k.uppercased(), value: v.str, mono: true)
                }
            }
            if !entry["is_dir"].bool {
                SwiftUI.Section {
                    Picker(L("算法", "Algorithm"), selection: $algo) {
                        Text("MD5").tag("md5")
                        Text("SHA-1").tag("sha1")
                        Text("SHA-256").tag("sha256")
                    }
                    Button {
                        computeHash()
                    } label: {
                        HStack {
                            Text(L("计算哈希", "Compute Hash"))
                            if hashing { Spacer(); ProgressView() }
                        }
                    }
                    .disabled(hashing)
                    if let hash { CodeBlock(text: hash) }
                } header: {
                    Text(L("校验", "Checksum"))
                }
                SwiftUI.Section {
                    Button {
                        getLink()
                    } label: {
                        HStack {
                            Text(L("获取下载直链", "Get Download Link"))
                            if linking { Spacer(); ProgressView() }
                        }
                    }
                    .disabled(linking)
                    if let link {
                        CodeBlock(text: link["url"].str)
                        if let d = link["expires"].date {
                            Text(L("有效期至 \(Fmt.date(d))", "Valid until \(Fmt.date(d))")).font(.footnote).foregroundStyle(.secondary)
                        }
                    }
                } header: {
                    HStack {
                        Text(L("直链", "Direct Link"))
                        InfoButton(L("直链或预签名地址，15 分钟内有效，任何拿到地址的人都能下载。不是所有存储都支持。",
                                     "A direct or pre-signed URL valid for 15 minutes. Anyone with the link can download the file. Not every storage supports this."))
                    }
                }
            }
        }
        .navigationTitle(entry["name"].str)
        .navigationBarTitleDisplayMode(.inline)
        .toolbar { ToolbarItem(placement: .confirmationAction) { Button(L("完成", "Done")) { dismiss() } } }
        .task {
            if let e = try? await model.client.get("/fs/stat", ["path": entry["path"].str]) { entry = e }
        }
    }

    private func computeHash() {
        hashing = true
        Task {
            defer { hashing = false }
            do {
                let r = try await model.client.get("/fs/hash", ["path": entry["path"].str, "algo": algo], timeout: 600)
                hash = "\(algo.uppercased()): \(r["hash"].str)"
            } catch { model.fail(error) }
        }
    }

    private func getLink() {
        linking = true
        Task {
            defer { linking = false }
            do {
                link = try await model.client.post("/fs/link", ["path": JSON(entry["path"].str), "expires_seconds": 900, "download": true])
            } catch { model.fail(error) }
        }
    }
}

/// 分享链接（驱动原生分享，POST /shares）。
struct ShareLinkView: View {
    let paths: [String]
    @EnvironmentObject var model: AppModel
    @Environment(\.dismiss) private var dismiss
    @State private var expiry = 604_800
    @State private var password = ""
    @State private var result: JSON?
    @State private var working = false

    var body: some View {
        Form {
            SwiftUI.Section {
                Text(paths.count == 1 ? paths[0] : L("\(paths.count) 个项目", "\(paths.count) items"))
                    .font(.footnote).foregroundStyle(.secondary)
                Picker(L("有效期", "Expires"), selection: $expiry) {
                    Text(L("1 天", "1 day")).tag(86_400)
                    Text(L("7 天", "7 days")).tag(604_800)
                    Text(L("30 天", "30 days")).tag(2_592_000)
                    Text(L("永久", "Never")).tag(0)
                }
                SecureField(L("提取码（可选）", "Password (optional)"), text: $password)
            } footer: {
                Text(L("使用存储自己的分享功能，链接由网盘或对象存储提供；不支持分享的存储会提示原因。",
                       "Uses the storage's own sharing. Storage without sharing support will say so."))
            }
            if let r = result {
                SwiftUI.Section(L("分享链接", "Link")) {
                    CodeBlock(text: r["url"].str)
                    if let p = r["password"].string, !p.isEmpty { ValueRow(title: L("提取码", "Password"), value: p, mono: true) }
                    if let u = URL(string: r["url"].str) { ShareLink(item: u) { Label(L("发送链接", "Send Link"), systemImage: "square.and.arrow.up") } }
                }
            }
        }
        .navigationTitle(L("分享链接", "Share Link"))
        .navigationBarTitleDisplayMode(.inline)
        .toolbar {
            ToolbarItem(placement: .cancellationAction) { Button(result == nil ? L("取消", "Cancel") : L("完成", "Done")) { dismiss() } }
            if result == nil {
                ToolbarItem(placement: .confirmationAction) {
                    Button(L("创建", "Create")) { create() }.disabled(working)
                }
            }
        }
    }

    private func create() {
        working = true
        Task {
            defer { working = false }
            do {
                var b: JSON = ["paths": JSON(paths), "expires_seconds": JSON(expiry)]
                if !password.isEmpty { b["password"] = JSON(password) }
                result = try await model.client.post("/shares", b)
            } catch { model.fail(error) }
        }
    }
}
