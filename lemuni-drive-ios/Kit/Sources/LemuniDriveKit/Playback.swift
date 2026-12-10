import Foundation

/// 在线播放（docs/spec.md §15.6）：POST /fs/play 的结果与选流规则。
///
/// 一个可选的播放源：original（原文件，支持 Range）或网盘转码的 HLS 某一档清晰度。
public struct PlaySource: Sendable, Equatable, Identifiable {
    /// 原文件的 id。
    public static let originalID = "original"

    public var id: String
    /// 清晰度名（原文件为空，界面显示「原画」）。
    public var label: String
    /// 本机播放端口上的绝对地址（没有播放端口时为空）。
    public var url: String
    /// 相对路径（拼在服务器对外地址后）。
    public var path: String

    public var isOriginal: Bool { id == Self.originalID }

    public init(id: String, label: String, url: String, path: String) {
        self.id = id
        self.label = label
        self.url = url
        self.path = path
    }

    /// 播放器用的地址：优先 url；为空时把 path 拼在 base（服务器对外地址）后；都没有返回 nil。
    public func resolved(base: String? = nil) -> URL? {
        if !url.isEmpty { return URL(string: url) }
        guard let base, !base.isEmpty, !path.isEmpty else { return nil }
        let b = base.hasSuffix("/") ? String(base.dropLast()) : base
        return URL(string: b + path)
    }
}

public struct PlayInfo: Sendable, Equatable {
    public var name: String
    public var mime: String
    public var size: Int64
    public var original: PlaySource?
    /// 网盘转码流，按清晰度从高到低。
    public var streams: [PlaySource]
    public var defaultStream: String
    /// 网盘还在转码（稍后再取会有 streams）。
    public var transcoding: Bool

    public init(_ j: JSON) {
        name = j["name"].str
        mime = j["mime"].str
        size = j["size"].int64
        let o = j["original"]
        original = o.isObject && !(o["url"].str.isEmpty && o["path"].str.isEmpty)
            ? PlaySource(id: PlaySource.originalID, label: "", url: o["url"].str, path: o["path"].str) : nil
        streams = j["streams"].array.map {
            PlaySource(id: $0["id"].str, label: $0["label"].string ?? $0["id"].str, url: $0["url"].str, path: $0["path"].str)
        }
        defaultStream = j["default"].str
        transcoding = j["transcoding"].bool
    }

    /// 全部可选源：原画在前，转码各档在后。
    public var sources: [PlaySource] { (original.map { [$0] } ?? []) + streams }

    public func source(id: String) -> PlaySource? { sources.first { $0.id == id } }

    /// 原文件本平台播放器（AVPlayer）能不能直接播。
    public var originalNativelyPlayable: Bool { Self.nativelyPlayable(name: name, mime: mime) }

    /// 默认选流：原文件能直接播时用原画，否则用转码流的 default（没有 default 用第一档）；都不行为 nil（不能在线播放）。
    public var initialSource: PlaySource? {
        if let o = original, originalNativelyPlayable { return o }
        if let s = streams.first(where: { $0.id == defaultStream }) ?? streams.first { return s }
        return nil
    }

    /// AVFoundation 能直接播放的容器（按扩展名，扩展名不认识时看 MIME）。
    public static func nativelyPlayable(name: String, mime: String) -> Bool {
        let ext = (name as NSString).pathExtension.lowercased()
        let exts: Set<String> = ["mp4", "m4v", "mov", "3gp", "3g2", "mp3", "m4a", "m4b", "aac", "wav", "aif", "aiff", "aifc",
                                 "caf", "flac", "ac3", "eac3", "amr"]
        if exts.contains(ext) { return true }
        if !ext.isEmpty { return false }
        let m = mime.lowercased()
        let mimes: Set<String> = ["video/mp4", "video/quicktime", "video/x-m4v", "video/3gpp", "audio/mpeg", "audio/mp4",
                                  "audio/x-m4a", "audio/aac", "audio/wav", "audio/x-wav", "audio/aiff", "audio/x-aiff", "audio/flac"]
        return mimes.contains(m)
    }
}
