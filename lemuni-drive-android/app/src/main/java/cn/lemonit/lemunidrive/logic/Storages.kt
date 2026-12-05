package cn.lemonit.lemunidrive.logic

import cn.lemonit.lemunidrive.core.Entry

/**
 * 存储的展示规则：侧栏卡片的缩写与品牌色、账号型存储（docs/design.md §2、§8）、隐藏文件与扩展名。
 */
object Storages {
    /** 账号型存储：根目录第一层是存储桶（spec §6）。 */
    val ACCOUNT_DRIVERS = setOf("cos_account", "oss_account", "s3_account")

    fun isAccount(driver: String) = driver in ACCOUNT_DRIVERS

    /** 统一路径的第一段（存储名）；根目录为空串。 */
    fun storageOf(path: String): String = Paths.normalize(path).trimStart('/').substringBefore('/')

    /** 统一路径在存储内的深度：/存储 为 0，/存储/a 为 1。 */
    fun depth(path: String): Int = Paths.normalize(path).trimStart('/').split('/').count { it.isNotEmpty() } - 1

    /** 是否是账号型存储的根（这一层列出的是存储桶）。 */
    fun isBucketList(path: String, driver: String) = isAccount(driver) && depth(path) == 0

    /** 品牌色（驱动已知时固定一种，其余按名字散列到一组柔和色）。 */
    fun brandColor(driver: String, name: String): Long = when (driver.removeSuffix("_account")) {
        "baidu" -> 0xFF2F6FE4
        "aliyundrive" -> 0xFF5B5BE0
        "quark" -> 0xFF2D7CF6
        "uc" -> 0xFFE8862A
        "cloud115" -> 0xFF1E88E5
        "tianyi" -> 0xFF2F80ED
        "pan123" -> 0xFF4F7CF7
        "onedrive" -> 0xFF0F6CBD
        "googledrive" -> 0xFF1A9D5C
        "dropbox" -> 0xFF0061FE
        "s3" -> 0xFFD9822B
        "oss" -> 0xFFE0662F
        "cos" -> 0xFF2C7BE5
        "azureblob" -> 0xFF0078D4
        "webdav" -> 0xFF6F7F75
        "sftp", "ftp" -> 0xFF5B6B8C
        "smb" -> 0xFF6A7B8A
        "local" -> 0xFF3F8F5F
        "lemuni" -> 0xFF2F9E57
        else -> fallback[Math.floorMod(name.hashCode(), fallback.size)]
    }

    private val fallback = listOf(0xFF2F9E57, 0xFF2C7BE5, 0xFF7A5BD0, 0xFFD2602B, 0xFF1E9AA6, 0xFFC0469A)

    /**
     * 两字以内的缩写：中文名取前两个字；英文按分隔取前两个词的首字母，只有一个词时取前两个字母（首字母大写）。
     */
    fun abbreviation(name: String): String {
        val n = name.trim()
        if (n.isEmpty()) return "?"
        val cps = n.codePoints().toArray()
        if (isCjk(cps[0])) return cps.take(2).joinToString("") { String(Character.toChars(it)) }
        val words = n.split(Regex("[-_.\\s]+")).filter { it.isNotEmpty() }
        val camel = if (words.size == 1) words[0].split(Regex("(?<=[a-z0-9])(?=[A-Z])")).filter { it.isNotEmpty() } else words
        return if (camel.size >= 2) (camel[0].take(1) + camel[1].take(1)).uppercase()
        else camel[0].take(2).let { w -> if (camel[0].all { !it.isLetter() || it.isUpperCase() }) w else w.lowercase().replaceFirstChar { it.uppercase() } }
    }

    private fun isCjk(cp: Int) = Character.UnicodeScript.of(cp) in setOf(
        Character.UnicodeScript.HAN, Character.UnicodeScript.HIRAGANA, Character.UnicodeScript.KATAKANA, Character.UnicodeScript.HANGUL,
    )

    /** 隐藏文件：名字以点开头。 */
    fun isHidden(e: Entry) = e.name.startsWith(".")

    fun visible(items: List<Entry>, showHidden: Boolean): List<Entry> = if (showHidden) items else items.filter { !isHidden(it) }

    /** 显示名：不显示扩展名时去掉文件的扩展名（目录、点开头、没有扩展名的名字不变）。 */
    fun displayName(name: String, isDir: Boolean, showExtensions: Boolean): String {
        if (showExtensions || isDir) return name
        val i = name.lastIndexOf('.')
        return if (i <= 0 || i == name.length - 1) name else name.substring(0, i)
    }
}
