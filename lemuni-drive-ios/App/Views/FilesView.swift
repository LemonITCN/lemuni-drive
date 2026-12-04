import LemuniDriveKit
import SwiftUI
import UniformTypeIdentifiers

// 文件浏览的辅助类型：选择目标文件夹（复制 / 移动到…）、导入文件。浏览本身见 Browser/。

struct IdentifiedJSON: Identifiable {
    let json: JSON
    var id: String { json["path"].str }
}

struct IdentifiedPaths: Identifiable {
    let paths: [String]
    var id: String { paths.joined(separator: "\n") }
}

/// 从照片 / 文件导入的文件：复制进 App 临时目录（上传完成后删除）。
struct PickedFile: Transferable {
    let url: URL

    static var transferRepresentation: some TransferRepresentation {
        FileRepresentation(contentType: .item) { f in SentTransferredFile(f.url) } importing: { received in
            PickedFile(url: try copyIn(received.file))
        }
    }

    static func copyIn(_ src: URL, suggested: String? = nil) throws -> URL {
        let scoped = src.startAccessingSecurityScopedResource()
        defer { if scoped { src.stopAccessingSecurityScopedResource() } }
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent("Uploads/\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        var name = src.lastPathComponent
        if let s = suggested, !s.isEmpty, !src.pathExtension.isEmpty, (s as NSString).pathExtension.isEmpty {
            name = s + "." + src.pathExtension
        }
        let dst = dir.appendingPathComponent(name)
        try FileManager.default.copyItem(at: src, to: dst)
        return dst
    }
}

/// 选择目标文件夹（复制 / 移动）。
struct FolderPicker: View {
    let title: String
    let start: String
    let onPick: (String) -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var path: [String] = []

    var body: some View {
        NavigationStack(path: $path) {
            FolderPickerLevel(dir: "/", path: $path)
                .navigationDestination(for: String.self) { FolderPickerLevel(dir: $0, path: $path) }
                .toolbar {
                    ToolbarItem(placement: .cancellationAction) { Button(L("取消", "Cancel")) { dismiss() } }
                }
                .safeAreaInset(edge: .bottom) { pickBar }
        }
        .onAppear {
            // 从当前所在目录开始
            var acc = ""
            path = Paths.components(start).map { acc += "/" + $0; return acc }
        }
    }

    private var pickBar: some View {
        let current = path.last ?? "/"
        return VStack(spacing: 6) {
            Text(current).font(.caption).foregroundStyle(.secondary).lineLimit(1).truncationMode(.head)
            Button {
                onPick(current)
                dismiss()
            } label: {
                Text(title).frame(maxWidth: .infinity)
            }
            .buttonStyle(.borderedProminent)
            .disabled(current == "/")
        }
        .padding()
        .background(.bar)
    }
}

struct FolderPickerLevel: View {
    let dir: String
    @Binding var path: [String]
    @EnvironmentObject var model: AppModel
    @State private var dirs: [JSON] = []
    @State private var error: String?

    var body: some View {
        List(dirs, id: \.self["path"].str) { e in
            NavigationLink(value: e["path"].str) {
                Label(e["name"].str, systemImage: dir == "/" ? DriverSymbol.of(e["driver"].str) : "folder")
            }
        }
        .overlay {
            if let error { EmptyStateView(symbol: "exclamationmark.triangle", title: error) }
        }
        .navigationTitle(dir == "/" ? L("位置", "Locations") : Paths.base(dir))
        .navigationBarTitleDisplayMode(.inline)
        .task {
            do {
                let r = try await model.client.get("/fs/list", ["path": dir, "limit": "1000"], timeout: 60)
                dirs = r.items.filter { $0["is_dir"].bool || dir == "/" }
            } catch { self.error = errorText(error) }
        }
    }
}
