package cn.lemonit.lemunidrive.logic

/** 文件的预览类别（按扩展名，其次按 MIME）。 */
enum class FileKind { DIR, IMAGE, VIDEO, AUDIO, PDF, TEXT, ARCHIVE, OTHER }

object FileKinds {
    private val image = setOf("jpg", "jpeg", "png", "gif", "webp", "bmp", "heic", "heif", "avif", "ico")
    private val video = setOf("mp4", "m4v", "mov", "mkv", "webm", "3gp", "ts", "avi", "flv", "wmv")
    private val audio = setOf("mp3", "m4a", "aac", "flac", "wav", "ogg", "oga", "opus", "amr", "wma")
    private val archive = setOf("zip", "rar", "7z", "tar", "gz", "tgz", "bz2", "xz", "zst")
    private val text = setOf(
        "txt", "md", "markdown", "log", "csv", "tsv", "json", "jsonl", "xml", "yaml", "yml", "toml", "ini", "conf", "cfg", "env",
        "properties", "html", "htm", "css", "js", "mjs", "cjs", "ts", "tsx", "jsx", "vue", "go", "rs", "py", "rb", "php", "java",
        "kt", "kts", "swift", "m", "mm", "c", "h", "cc", "cpp", "hpp", "cs", "sh", "bash", "zsh", "fish", "ps1", "bat", "cmd",
        "sql", "gradle", "lua", "pl", "r", "dart", "scala", "srt", "vtt", "ass", "gitignore", "dockerfile", "makefile",
    )

    private val mimeByExt = mapOf(
        "jpg" to "image/jpeg", "jpeg" to "image/jpeg", "png" to "image/png", "gif" to "image/gif", "webp" to "image/webp",
        "bmp" to "image/bmp", "heic" to "image/heic", "heif" to "image/heif", "avif" to "image/avif",
        "mp4" to "video/mp4", "m4v" to "video/mp4", "mov" to "video/quicktime", "mkv" to "video/x-matroska", "webm" to "video/webm",
        "3gp" to "video/3gpp", "mp3" to "audio/mpeg", "m4a" to "audio/mp4", "aac" to "audio/aac", "flac" to "audio/flac",
        "wav" to "audio/wav", "ogg" to "audio/ogg", "opus" to "audio/opus", "pdf" to "application/pdf", "zip" to "application/zip",
        "txt" to "text/plain", "md" to "text/markdown", "csv" to "text/csv", "json" to "application/json", "xml" to "text/xml",
        "html" to "text/html", "htm" to "text/html", "apk" to "application/vnd.android.package-archive",
        "doc" to "application/msword", "docx" to "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
        "xls" to "application/vnd.ms-excel", "xlsx" to "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
        "ppt" to "application/vnd.ms-powerpoint", "pptx" to "application/vnd.openxmlformats-officedocument.presentationml.presentation",
    )

    fun of(name: String, mime: String = "", isDir: Boolean = false): FileKind {
        if (isDir) return FileKind.DIR
        val e = Paths.ext(name).ifEmpty { name.lowercase() }
        return when {
            e == "pdf" -> FileKind.PDF
            e in image -> FileKind.IMAGE
            e in video -> FileKind.VIDEO
            e in audio -> FileKind.AUDIO
            e in archive -> FileKind.ARCHIVE
            e in text -> FileKind.TEXT
            mime.startsWith("image/") -> FileKind.IMAGE
            mime.startsWith("video/") -> FileKind.VIDEO
            mime.startsWith("audio/") -> FileKind.AUDIO
            mime == "application/pdf" -> FileKind.PDF
            mime.startsWith("text/") || mime == "application/json" -> FileKind.TEXT
            else -> FileKind.OTHER
        }
    }

    /** 交给系统与其他 App 的 MIME：优先接口给的，其次按扩展名。 */
    fun mime(name: String, given: String = ""): String {
        val g = given.substringBefore(';').trim()
        if (g.isNotEmpty() && g != "application/octet-stream") return g
        return mimeByExt[Paths.ext(name)] ?: when (of(name)) {
            FileKind.TEXT -> "text/plain"
            else -> "application/octet-stream"
        }
    }
}
