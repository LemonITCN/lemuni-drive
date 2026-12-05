import LemuniDriveKit
import SwiftUI

/// 设置的「通用」与「高级」分页。
/// 通用：「文件」App 接入（本端）、临时文件；高级：内核设置（/settings：回收站保留、并发、时区、日志级别）。
struct SettingsView: View {
    enum Part { case general, advanced }
    var part: Part = .general

    @EnvironmentObject var model: AppModel
    @EnvironmentObject var files: FilesAppIntegration
    @State private var settings: JSON = .null
    @State private var trashDays = 30
    @State private var concurrency = 4
    @State private var timezone = ""
    @State private var logLevel = "info"
    @State private var working = false
    @State private var cacheSize: Int64 = -1

    var body: some View {
        Form {
            if part == .general { general } else { advanced }
        }
        .navigationTitle(part == .general ? L("通用", "General") : L("高级", "Advanced"))
        .task { await load() }
    }

    @ViewBuilder private var general: some View {
        SwiftUI.Section {
            Toggle(isOn: Binding(get: { files.enabled }, set: { on in Task { await files.setEnabled(on) } })) {
                HStack(spacing: 4) {
                    Text(L("在「文件」App 中显示", "Show in the Files App"))
                    InfoButton(L("全部存储出现在「文件」App 的 LemuniDrive 位置下，其他 App 也能经它打开、保存文件。文件按需下载，关闭时移除本地副本。",
                                 "All storage appears under LemuniDrive in the Files app, so other apps can open and save files there. Files download on demand; turning this off removes local copies."))
                }
            }
            .disabled(!files.available || files.working)
            if !files.available {
                Text(L("这个安装包没有 App Group 权限（未签名构建），不能接入「文件」App。", "This build has no App Group entitlement (unsigned), so the Files app integration is unavailable."))
                    .font(.footnote).foregroundStyle(.secondary)
            }
            if let e = files.lastError { Text(e).font(.footnote).foregroundStyle(.red) }
        } header: {
            Text(L("本机", "This Device"))
        }
        SwiftUI.Section {
            LabeledContent(L("临时文件", "Temporary files"), value: cacheSize < 0 ? "—" : Fmt.bytes(cacheSize))
            Button(L("清除临时文件", "Clear Temporary Files")) { clearTemp() }
                .disabled(model.transfers.activeCount > 0)
        } header: {
            Text(L("存储空间", "Space"))
        } footer: {
            Text(L("预览、分享时下载的副本与上传前复制的文件。", "Copies downloaded for preview or sharing, and files staged for upload."))
        }
    }

    @ViewBuilder private var advanced: some View {
        SwiftUI.Section {
            Stepper(value: $trashDays, in: 0...3650) {
                HStack(spacing: 4) {
                    Text(L("回收站保留 \(trashDays) 天", "Keep trash for \(trashDays) days"))
                    InfoButton(L("0 表示删除时直接永久删除，不进回收站。", "0 deletes permanently without using the trash."))
                }
            }
            Stepper(L("同一存储并发 \(concurrency) 个任务", "\(concurrency) concurrent tasks per storage"), value: $concurrency, in: 1...16)
            LabeledContent(L("时区", "Time zone")) {
                TextField(TimeZone.current.identifier, text: $timezone).multilineTextAlignment(.trailing)
                    .textInputAutocapitalization(.never).autocorrectionDisabled()
            }
            Picker(L("日志级别", "Log level"), selection: $logLevel) {
                ForEach(["debug", "info", "warn", "error"], id: \.self) { Text($0).tag($0) }
            }
            Button(L("保存", "Save")) { save() }.disabled(working || settings.isNull)
        } header: {
            Text(L("内核", "Core"))
        }
    }

    private func load() async {
        cacheSize = Self.tempSize()
        guard let s = try? await model.client.get("/settings") else { return }
        settings = s
        trashDays = s["trash_retention_days"].isNull ? 30 : s["trash_retention_days"].int
        concurrency = max(1, s["task_concurrency"].int)
        timezone = s["timezone"].str
        logLevel = s["log_level"].string ?? "info"
    }

    private func save() {
        working = true
        Task {
            defer { working = false }
            do {
                settings = try await model.client.patch("/settings", ["trash_retention_days": JSON(trashDays), "task_concurrency": JSON(concurrency),
                                                                      "timezone": JSON(timezone.trimmingCharacters(in: .whitespaces)), "log_level": JSON(logLevel)])
                model.show(L("已保存", "Saved"))
            } catch { model.fail(error) }
        }
    }

    static func tempSize() -> Int64 {
        let fm = FileManager.default
        var total: Int64 = 0
        for sub in ["Downloads", "Uploads"] {
            let dir = fm.temporaryDirectory.appendingPathComponent(sub)
            guard let e = fm.enumerator(at: dir, includingPropertiesForKeys: [.fileSizeKey]) else { continue }
            for case let u as URL in e {
                total += Int64((try? u.resourceValues(forKeys: [.fileSizeKey]).fileSize) ?? 0)
            }
        }
        return total
    }

    private func clearTemp() {
        let fm = FileManager.default
        for sub in ["Downloads", "Uploads"] { try? fm.removeItem(at: fm.temporaryDirectory.appendingPathComponent(sub)) }
        Thumbnails.shared.clear()
        cacheSize = Self.tempSize()
        model.show(L("已清除", "Cleared"))
    }
}

/// 关于：版本（App / 内核）、内核在哪个进程、许可证、源代码。
struct AboutView: View {
    @EnvironmentObject var model: AppModel

    var body: some View {
        Form {
            SwiftUI.Section {
                HStack(spacing: 14) {
                    Image(systemName: "externaldrive.connected.to.line.below").font(.system(size: 34)).foregroundStyle(Color.accentColor)
                    VStack(alignment: .leading, spacing: 2) {
                        Text("LemuniDrive").font(.title3.weight(.semibold))
                        Text(L("一个客户端连接一切存储", "One client for all your storage")).font(.subheadline).foregroundStyle(.secondary)
                    }
                }
                .padding(.vertical, 4)
            }
            SwiftUI.Section {
                ValueRow(title: L("版本", "Version"), value: "\(model.version) (\(model.build))")
                ValueRow(title: L("内核", "Core"), value: model.coreVersion, mono: true)
                ValueRow(title: L("内核运行在", "Core runs in"), value: roleText)
                ValueRow(title: L("事件流", "Events"), value: model.eventsConnected ? L("已连接", "Connected") : L("未连接", "Disconnected"))
            }
            SwiftUI.Section {
                Link(destination: URL(string: "https://github.com/LemonITCN/lemuni-drive")!) {
                    Label(L("源代码", "Source Code"), systemImage: "chevron.left.forwardslash.chevron.right")
                }
                Link(destination: URL(string: "https://github.com/LemonITCN/lemuni-drive/blob/main/LICENSE")!) {
                    Label(L("MIT 许可证", "MIT License"), systemImage: "doc.text")
                }
                Link(destination: URL(string: "https://github.com/LemonITCN/lemuni-drive/issues")!) {
                    Label(L("反馈问题", "Report an Issue"), systemImage: "exclamationmark.bubble")
                }
            } footer: {
                Text("Copyright © LemonIT. MIT License.")
            }
        }
        .navigationTitle(L("关于", "About"))
    }

    private var roleText: String {
        switch model.role {
        case .host: return L("本 App", "This app")
        case .client: return L("「文件」扩展", "Files extension")
        case .none: return "—"
        }
    }
}
