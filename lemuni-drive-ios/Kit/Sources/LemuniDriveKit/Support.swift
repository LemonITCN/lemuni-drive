import Foundation

/// 统一命名空间路径（spec §7）。
public enum Paths {
    public static func join(_ dir: String, _ name: String) -> String { dir == "/" ? "/" + name : dir + "/" + name }
    public static func parent(_ p: String) -> String {
        guard let i = p.lastIndex(of: "/"), p != "/" else { return "/" }
        let s = String(p[..<i])
        return s.isEmpty ? "/" : s
    }
    public static func base(_ p: String) -> String { p == "/" ? "/" : String(p.split(separator: "/").last ?? "") }
    public static func components(_ p: String) -> [String] { p.split(separator: "/").map(String.init) }

    /// 面包屑：[(名字, 路径)]，根为 ("", "/")。
    public static func crumbs(_ p: String) -> [(String, String)] {
        var out: [(String, String)] = [("", "/")]
        var cur = ""
        for c in components(p) {
            cur += "/" + c
            out.append((c, cur))
        }
        return out
    }

    /// 同名时生成不冲突的名字：a.txt → a (1).txt（与内核 conflict=rename 的写法一致）。
    public static func uniqueName(_ name: String, taken: Set<String>) -> String {
        if !taken.contains(name) { return name }
        let ext = (name as NSString).pathExtension
        let stem = ext.isEmpty ? name : String(name.dropLast(ext.count + 1))
        var i = 1
        while true {
            let n = ext.isEmpty ? "\(stem) (\(i))" : "\(stem) (\(i)).\(ext)"
            if !taken.contains(n) { return n }
            i += 1
        }
    }

    /// 文件名是否可用（不能为空、不能含「/」、不能是 . 或 ..）。
    public static func validName(_ s: String) -> Bool {
        let t = s.trimmingCharacters(in: .whitespacesAndNewlines)
        return !t.isEmpty && t != "." && t != ".." && !t.contains("/") && !t.contains("\u{0}")
    }
}

/// 文件类型（决定图标与预览方式）。
public enum FileKind: String, Sendable {
    case folder, image, video, audio, pdf, text, code, markdown, archive, document, other

    public static func of(name: String, isDir: Bool, mime: String = "") -> FileKind {
        if isDir { return .folder }
        let ext = (name as NSString).pathExtension.lowercased()
        switch ext {
        case "jpg", "jpeg", "png", "gif", "heic", "heif", "webp", "bmp", "tif", "tiff", "svg", "ico", "avif": return .image
        case "mp4", "mov", "m4v", "mkv", "avi", "webm", "3gp", "flv", "wmv": return .video
        case "mp3", "m4a", "aac", "wav", "flac", "ogg", "opus", "aiff", "wma": return .audio
        case "pdf": return .pdf
        case "md", "markdown": return .markdown
        case "txt", "log", "csv", "tsv", "ini", "conf", "cfg", "env": return .text
        case "swift", "go", "js", "ts", "tsx", "jsx", "py", "rb", "rs", "java", "kt", "c", "h", "cpp", "hpp", "m", "cs", "php",
             "sh", "zsh", "bash", "json", "yaml", "yml", "toml", "xml", "html", "htm", "css", "scss", "vue", "sql", "lua", "dart":
            return .code
        case "zip", "rar", "7z", "tar", "gz", "tgz", "bz2", "xz", "zst", "dmg", "iso": return .archive
        case "doc", "docx", "xls", "xlsx", "ppt", "pptx", "pages", "numbers", "key", "rtf", "odt", "ods", "odp", "epub": return .document
        default: break
        }
        if mime.hasPrefix("image/") { return .image }
        if mime.hasPrefix("video/") { return .video }
        if mime.hasPrefix("audio/") { return .audio }
        if mime.hasPrefix("text/") { return .text }
        return .other
    }

    /// SF Symbols 名（与 Web / 桌面端同名图标语义一致）。
    public var symbol: String {
        switch self {
        case .folder: return "folder.fill"
        case .image: return "photo"
        case .video: return "film"
        case .audio: return "music.note"
        case .pdf: return "doc.richtext"
        case .text: return "doc.text"
        case .code: return "chevron.left.forwardslash.chevron.right"
        case .markdown: return "doc.plaintext"
        case .archive: return "doc.zipper"
        case .document: return "doc"
        case .other: return "doc"
        }
    }
}

/// 驱动图标（SF Symbols）。
public enum DriverSymbol {
    public static func of(_ driver: String) -> String {
        switch driver {
        case "local": return "internaldrive"
        case "s3", "cos", "oss", "azure", "r2": return "shippingbox"
        case "webdav", "ftp", "sftp", "smb": return "server.rack"
        case "lemuni": return "network"
        case "baidu", "aliyundrive", "onedrive", "gdrive", "dropbox", "115", "quark": return "cloud"
        default: return "externaldrive"
        }
    }
}

/// 传输任务（/tasks）的状态判断。
public enum TaskState {
    public static func isActive(_ t: JSON) -> Bool { ["running", "queued", "pending", "paused"].contains(t["state"].str) }
    public static func isFailed(_ t: JSON) -> Bool { ["failed", "canceled", "cancelled"].contains(t["state"].str) }
    public static func isDone(_ t: JSON) -> Bool { t["state"].str == "done" }

    /// 进度 0…1；总量未知时为 nil。
    public static func fraction(_ t: JSON) -> Double? {
        if isDone(t) { return 1 }
        let total = t["bytes_total"].double
        guard total > 0 else { return nil }
        return min(1, max(0, t["bytes_done"].double / total))
    }

    /// 剩余时间（秒）。
    public static func eta(_ t: JSON) -> Double? {
        let total = t["bytes_total"].double, done = t["bytes_done"].double, sp = t["speed"].double
        guard t["state"].str == "running", total > 0, sp > 0 else { return nil }
        return (total - done) / sp
    }
}

/// 存储状态（根目录条目 / 存储列表里的 status）。
public enum StorageStatus {
    /// 需要重新登录（醒目标记）。
    public static func needsLogin(_ s: String) -> Bool { ["auth_expired", "needs_login"].contains(s) }
    public static func isError(_ s: String) -> Bool { ["error", "offline", "unavailable"].contains(s) }
}

/// 远程服务器地址检查（spec §11：https；明文 http 只允许回环与私有网段并需二次确认）。
public enum RemoteURL {
    public enum Verdict: Equatable, Sendable { case ok, needsConfirm, invalid }

    public static func check(_ s: String) -> Verdict {
        guard let u = URL(string: s.trimmingCharacters(in: .whitespaces)), let scheme = u.scheme?.lowercased(), let host = u.host, !host.isEmpty else {
            return .invalid
        }
        if scheme == "https" { return .ok }
        guard scheme == "http" else { return .invalid }
        return isPrivate(host) ? .needsConfirm : .invalid
    }

    public static func isPrivate(_ host: String) -> Bool {
        let h = host.lowercased().trimmingCharacters(in: CharacterSet(charactersIn: "[]"))
        if h == "localhost" || h == "::1" || h.hasSuffix(".local") { return true }
        let parts = h.split(separator: ".").compactMap { Int($0) }
        if parts.count == 4 {
            switch (parts[0], parts[1]) {
            case (10, _), (127, _), (192, 168): return true
            case (172, 16...31): return true
            case (169, 254): return true
            case (100, 64...127): return true
            default: return false
            }
        }
        if h.hasPrefix("fc") || h.hasPrefix("fd") || h.hasPrefix("fe80") { return h.contains(":") }
        return false
    }
}
