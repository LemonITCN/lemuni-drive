package cn.lemonit.lemunidrive.logic

/**
 * 卡片缩略图区的文件标签（docs/design.md §3）：按类型着色——PDF 红、文档蓝、表格绿、演示橙、压缩包琥珀、代码灰紫……
 * 颜色是中等明度，深浅色底上都能看清；标签上的字用白色。
 */
enum class FileLabel(val color: Long) {
    FOLDER(0),
    IMAGE(0xFF8E5BD0),
    VIDEO(0xFFD0457A),
    AUDIO(0xFF2E9AA6),
    PDF(0xFFD0443A),
    DOC(0xFF2F6FD6),
    SHEET(0xFF259458),
    SLIDE(0xFFE0782B),
    ARCHIVE(0xFFC99118),
    CODE(0xFF6E6A8E),
    TEXT(0xFF64707A),
    APP(0xFF4E9A3A),
    OTHER(0xFF7C8780),
    ;

    companion object {
        private val doc = setOf("doc", "docx", "odt", "rtf", "pages", "wps")
        private val sheet = setOf("xls", "xlsx", "ods", "numbers", "csv", "tsv", "et")
        private val slide = setOf("ppt", "pptx", "odp", "key", "dps")
        private val app = setOf("apk", "aab", "ipa", "exe", "msi", "dmg", "pkg", "deb", "rpm", "appimage", "hap")
        private val code = setOf(
            "js", "mjs", "cjs", "ts", "tsx", "jsx", "vue", "go", "rs", "py", "rb", "php", "java", "kt", "kts", "swift", "m", "mm",
            "c", "h", "cc", "cpp", "hpp", "cs", "sh", "bash", "zsh", "fish", "ps1", "bat", "cmd", "sql", "gradle", "lua", "pl", "r",
            "dart", "scala", "html", "htm", "css", "scss", "less", "json", "jsonl", "xml", "yaml", "yml", "toml", "ini", "conf",
        )

        fun of(name: String, mime: String = "", isDir: Boolean = false): FileLabel {
            if (isDir) return FOLDER
            val e = Paths.ext(name)
            return when {
                e in doc -> DOC
                e in sheet -> SHEET
                e in slide -> SLIDE
                e in app -> APP
                e in code -> CODE
                else -> when (FileKinds.of(name, mime, false)) {
                    FileKind.IMAGE -> IMAGE
                    FileKind.VIDEO -> VIDEO
                    FileKind.AUDIO -> AUDIO
                    FileKind.PDF -> PDF
                    FileKind.ARCHIVE -> ARCHIVE
                    FileKind.TEXT -> TEXT
                    else -> OTHER
                }
            }
        }

        /** 标签上显示的扩展名：大写，最多 4 个字符；没有扩展名时为空。 */
        fun badge(name: String): String = Paths.ext(name).uppercase().take(4)
    }
}
