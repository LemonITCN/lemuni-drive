package cn.lemonit.lemunidrive.logic

/** 统一命名空间路径（docs/spec.md §7）：/ 开头、/ 分隔。 */
object Paths {
    fun isRoot(p: String) = p.isEmpty() || p == "/"

    fun normalize(p: String): String {
        val segs = p.split('/').filter { it.isNotEmpty() && it != "." }
        return "/" + segs.joinToString("/")
    }

    fun join(dir: String, name: String): String = if (isRoot(dir)) "/$name" else dir.trimEnd('/') + "/" + name

    fun parent(p: String): String {
        val n = normalize(p)
        if (n == "/") return "/"
        val i = n.lastIndexOf('/')
        return if (i <= 0) "/" else n.substring(0, i)
    }

    fun name(p: String): String = normalize(p).substringAfterLast('/')

    /** 面包屑：[("/", ""), ("/a", "a"), ("/a/b", "b")]。 */
    fun crumbs(p: String): List<Pair<String, String>> {
        val segs = normalize(p).split('/').filter { it.isNotEmpty() }
        val out = mutableListOf("/" to "")
        var acc = ""
        for (s in segs) {
            acc += "/$s"
            out += acc to s
        }
        return out
    }

    /** a 是否是 b 本身或在 b 之下。 */
    fun isWithin(a: String, b: String): Boolean {
        val na = normalize(a)
        val nb = normalize(b)
        return nb == "/" || na == nb || na.startsWith("$nb/")
    }

    /** a 是否是 b 的上级目录（严格上级，不含 b 本身）。 */
    fun isAncestor(a: String, b: String): Boolean {
        val na = normalize(a)
        val nb = normalize(b)
        return na != nb && (na == "/" || nb.startsWith("$na/"))
    }

    /** 文件名能否用作统一路径的一段（不含 / 、控制字符，不是 . 或 ..）。 */
    fun validName(n: String): Boolean =
        n.isNotBlank() && n != "." && n != ".." && !n.contains('/') && !n.contains('\\') && n.none { it.code < 0x20 || it.code == 0x7f }

    /** 扩展名（小写，不含点）。 */
    fun ext(name: String): String {
        val i = name.lastIndexOf('.')
        return if (i <= 0 || i == name.length - 1) "" else name.substring(i + 1).lowercase()
    }
}
