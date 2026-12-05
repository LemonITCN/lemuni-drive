package cn.lemonit.lemunidrive.logic

/**
 * 分享文字的本地辅助（只为界面显示；链接识别以内核 /shares/parse 为准，docs/spec.md §8.4「识别」）。
 */
object ShareText {
    private val paramPassword = Regex("""(?i)[?&#](?:pwd|password|passcode|pass|code)=([A-Za-z0-9]{4,8})(?![A-Za-z0-9])""")
    private val nearPassword = Regex("""(?i)(?:提取码|访问码|密码|提取|code|pwd)\s*[:：=]?\s*([A-Za-z0-9]{4,8})(?![A-Za-z0-9])""")
    private val urlLike = Regex("""(?i)(?:https?://|\b[a-z0-9-]+(?:\.[a-z0-9-]+)+/)\S+""")

    /** 文本里可能有链接（粘贴时先用它过滤，再调 /shares/parse）。 */
    fun mightContainLink(text: String): Boolean = text.length <= 20_000 && urlLike.containsMatchIn(text)

    /**
     * 文本里给出的提取码：地址参数（pwd、password、passcode 等）优先；否则取地址后 60 个字符内
     * 「提取码 / 访问码 / 密码 / 提取 / code / pwd」后面的 4–8 位字母数字。[anchor] 是分享 ID（定位是哪个链接），
     * 找不到时用第一个地址。没有时返回空串。
     */
    fun password(text: String, anchor: String? = null): String {
        val start = anchor?.takeIf { it.isNotEmpty() }?.let { text.indexOf(it) }?.takeIf { it >= 0 }
        val url = if (start != null) {
            // 从 ID 往前找到这个地址的开头，往后到空白为止
            val s = text.lastIndexOfAny(charArrayOf(' ', '\n', '\t', '\r', '　'), start).let { it + 1 }
            val e = (start until text.length).firstOrNull { text[it].isWhitespace() || text[it] == '　' } ?: text.length
            s until e
        } else {
            urlLike.find(text)?.range?.let { it.first until it.last + 1 } ?: return ""
        }
        val token = text.substring(url.first, url.last + 1)
        paramPassword.find(token)?.let { return it.groupValues[1] }
        // 地址与「提取码」之间没有空格时（如 …/s/1abc提取码:x7k2）也认：从 ID 之后开始找
        val from = if (start != null) start + anchor!!.length else url.last + 1
        val after = text.substring(from, minOf(text.length, url.last + 1 + 60))
        return nearPassword.find(after)?.groupValues?.get(1).orEmpty()
    }
}
