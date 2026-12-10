import CryptoKit
import Foundation
import ImageIO
import LemuniDriveKit
import SwiftUI
import UIKit

/// 卡片视图的图片 / 视频缩略图：先向内核要 GET /fs/thumb?size=small（网盘生成的缩略图与视频封面，或内核缩小的原图，
/// docs/spec.md §15.6）；没有（404 not_supported）或失败时，不大于 8 MB 的图片按旧办法读原文件用 ImageIO 缩小（如 HEIC）。
/// 结果缩到 360 像素，存在内存与「缓存」目录里（按路径 + 修改时间 + 大小）。同时最多取 3 个；都没有时显示类型图标。
@MainActor
final class Thumbnails: ObservableObject {
    static let shared = Thumbnails()
    nonisolated static let maxBytes: Int64 = 8 * 1024 * 1024

    @Published private(set) var images: [String: Image] = [:]
    private var pending: Set<String> = []
    private var failed: Set<String> = []
    private var queue: [JSON] = []
    private var running = 0
    private let dir: URL = {
        let d = FileManager.default.urls(for: .cachesDirectory, in: .userDomainMask)[0].appendingPathComponent("Thumbnails", isDirectory: true)
        try? FileManager.default.createDirectory(at: d, withIntermediateDirectories: true)
        return d
    }()

    static func eligible(_ e: JSON) -> Bool {
        guard !e["is_dir"].bool, e["size"].int64 > 0 else { return false }
        let k = FileKind.of(name: e["name"].str, isDir: false, mime: e["mime"].str)
        return k == .image || k == .video || readsOriginal(e)
    }

    /// 旧办法（读原文件自己缩小）适用的图片。
    nonisolated static func readsOriginal(_ e: JSON) -> Bool {
        guard e["size"].int64 > 0, e["size"].int64 <= maxBytes else { return false }
        let ext = (e["name"].str as NSString).pathExtension.lowercased()
        return ["jpg", "jpeg", "png", "gif", "heic", "heif", "webp", "bmp", "tif", "tiff"].contains(ext)
    }

    private static func key(_ e: JSON) -> String {
        let raw = "\(e["path"].str)|\(e["mod_time"].str)|\(e["size"].int64)"
        return SHA256.hash(data: Data(raw.utf8)).map { String(format: "%02x", $0) }.joined()
    }

    /// 取缩略图；还没有时排队读取（读完后发布，卡片自动重画）。
    func image(for e: JSON) -> Image? {
        guard Self.eligible(e) else { return nil }
        let k = Self.key(e)
        if let i = images[k] { return i }
        if failed.contains(k) || pending.contains(k) { return nil }
        pending.insert(k)
        // 磁盘缓存
        let file = dir.appendingPathComponent(k + ".jpg")
        if let ui = UIImage(contentsOfFile: file.path) {
            pending.remove(k)
            let img = Image(uiImage: ui)
            DispatchQueue.main.async { self.images[k] = img }
            return nil
        }
        queue.append(e)
        pump()
        return nil
    }

    private func pump() {
        while running < 3, !queue.isEmpty {
            let e = queue.removeLast()
            running += 1
            let k = Self.key(e)
            let client = AppModel.shared.client
            let file = dir.appendingPathComponent(k + ".jpg")
            Task.detached(priority: .utility) {
                var made: UIImage?
                // 1. 内核缩略图接口
                if let (head, data) = try? await client.raw("GET", client.target("/fs/thumb", ["path": e["path"].str, "size": "small"]),
                                                            headers: [("Accept", "image/*")], timeout: 60),
                   (200..<300).contains(head.status) {
                    made = Self.downsample(data, max: 360)
                }
                // 2. 兜底：读原文件自己缩小
                if made == nil, Self.readsOriginal(e),
                   let (head, data) = try? await client.raw("GET", client.target("/fs/content", ["path": e["path"].str]),
                                                            headers: [("Accept", "*/*")], timeout: 60),
                   (200..<300).contains(head.status) {
                    made = Self.downsample(data, max: 360)
                }
                if let r = made, let jpg = r.jpegData(compressionQuality: 0.8) { try? jpg.write(to: file) }
                let result = made
                await MainActor.run {
                    self.running -= 1
                    self.pending.remove(k)
                    if let r = result { self.images[k] = Image(uiImage: r) } else { self.failed.insert(k) }
                    self.pump()
                }
            }
        }
    }

    nonisolated static func downsample(_ data: Data, max: CGFloat) -> UIImage? {
        guard let src = CGImageSourceCreateWithData(data as CFData, [kCGImageSourceShouldCache: false] as CFDictionary) else { return nil }
        let opts: [CFString: Any] = [
            kCGImageSourceCreateThumbnailFromImageAlways: true,
            kCGImageSourceCreateThumbnailWithTransform: true,
            kCGImageSourceThumbnailMaxPixelSize: max,
        ]
        guard let cg = CGImageSourceCreateThumbnailAtIndex(src, 0, opts as CFDictionary) else { return nil }
        return UIImage(cgImage: cg)
    }

    /// 清除缓存（设置里清临时文件时一起清）。
    func clear() {
        images = [:]
        failed = []
        try? FileManager.default.removeItem(at: dir)
        try? FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
    }
}
