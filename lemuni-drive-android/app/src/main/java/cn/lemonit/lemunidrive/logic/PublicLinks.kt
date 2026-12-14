package cn.lemonit.lemunidrive.logic

import cn.lemonit.lemunidrive.core.DriverInfo
import cn.lemonit.lemunidrive.core.Entry

/**
 * 驱动的链接能力（docs/spec.md §8.5「驱动能力」）：菜单里出不出现「生成访问链接…」「导出访问链接…」与侧栏「我的分享」。
 */
object LinkCaps {
    const val SHARE = "share"
    const val PUBLIC = "public_link"

    data class Caps(val share: Boolean, val publicLink: Boolean)

    /**
     * 驱动 ID → 能力。内核对没有能力的驱动省略 links，所以表里没有任何驱动带 links 时视为旧服务器，返回 null。
     */
    fun table(drivers: List<DriverInfo>): Map<String, Set<String>>? =
        if (drivers.none { it.links != null }) null else drivers.associate { it.id to it.links.orEmpty().toSet() }

    /** 旧服务器（[table] 为 null）：保持原来的行为——分享照常，访问链接不出现。 */
    fun of(driver: String, table: Map<String, Set<String>>?): Caps =
        if (table == null) Caps(share = true, publicLink = false)
        else table[driver].orEmpty().let { Caps(SHARE in it, PUBLIC in it) }

    /** 远程服务器下的存储的键：/远程服务器名/存储名；路径不在远程服务器下时为 null。 */
    fun remoteKey(path: String, roots: List<Entry>): String? {
        val segs = Paths.normalize(path).trim('/').split('/').filter { it.isNotEmpty() }
        if (segs.size < 2) return null
        val root = roots.firstOrNull { it.name == segs[0] } ?: return null
        return if (root.kind == "remote") "/${segs[0]}/${segs[1]}" else null
    }

    /**
     * 路径所在存储的驱动：本机存储取根条目的驱动；远程服务器下的存储取远程那边的驱动 ID（[remoteDrivers]，键见 [remoteKey]），
     * 还不知道时为空串。
     */
    fun driverFor(path: String, roots: List<Entry>, remoteDrivers: Map<String, String>): String {
        val name = Storages.storageOf(path)
        val root = roots.firstOrNull { it.name == name } ?: return ""
        if (root.kind != "remote") return root.driver
        val key = remoteKey(path, roots) ?: return ""
        return remoteDrivers[key].orEmpty()
    }

    /** 「我的分享」入口：有本机存储的驱动声明了原生分享（GET /shares 只遍历本机存储）。旧服务器不显示。 */
    fun showMyShares(roots: List<Entry>, table: Map<String, Set<String>>?): Boolean =
        table != null && roots.any { it.kind == "storage" && SHARE in table[it.driver].orEmpty() }

    /**
     * 文件菜单里的访问链接入口：文件「生成访问链接…」、目录「导出访问链接…」。
     * 存储本身（根条目、远程服务器）与账号型存储的根（桶列表这一层本身）不给。
     */
    fun publicLinkAction(e: Entry, caps: Caps): PublicLinkAction? = when {
        !caps.publicLink || e.isStorage -> null
        e.isDir -> PublicLinkAction.EXPORT
        else -> PublicLinkAction.CREATE
    }
}

enum class PublicLinkAction { CREATE, EXPORT }

/** 有效期（docs/spec.md §8.5「界面」）：常用档位 + 自定义（数字 + 分钟 / 小时 / 天），默认 1 小时，记住上次选择。 */
object LinkExpiry {
    enum class Unit(val seconds: Long, val code: String) { MINUTES(60, "m"), HOURS(3600, "h"), DAYS(86400, "d") }

    private const val MIN = 60L
    private const val HOUR = 3600L
    private const val DAY = 86400L

    /** 10 分钟、30 分钟、1 小时、2 小时、12 小时、1 天、7 天、30 天、1 年。 */
    val PRESETS = listOf(10 * MIN, 30 * MIN, HOUR, 2 * HOUR, 12 * HOUR, DAY, 7 * DAY, 30 * DAY, 365 * DAY)
    const val DEFAULT = 3600L

    sealed interface Choice {
        data class Preset(val seconds: Long) : Choice
        data class Custom(val amount: String, val unit: Unit) : Choice
    }

    /** 超过上限（max>0）的档位不出现。 */
    fun presets(max: Long): List<Long> = if (max <= 0) PRESETS else PRESETS.filter { it <= max }

    enum class Problem { INVALID, TOO_LONG }

    /** 选择对应的秒数；自定义的数字不是正整数时为 null。 */
    fun seconds(c: Choice): Long? = when (c) {
        is Choice.Preset -> c.seconds
        is Choice.Custom -> c.amount.trim().toLongOrNull()?.takeIf { it in 1..100_000_000 }?.let { it * c.unit.seconds }
    }

    fun problem(c: Choice, max: Long): Problem? {
        val s = seconds(c) ?: return Problem.INVALID
        return if (max > 0 && s > max) Problem.TOO_LONG else null
    }

    /** 本机偏好里的写法：p:秒数 或 c:数字:单位。 */
    fun encode(c: Choice): String = when (c) {
        is Choice.Preset -> "p:${c.seconds}"
        is Choice.Custom -> "c:${c.amount.trim()}:${c.unit.code}"
    }

    fun decode(s: String?): Choice? {
        val parts = s?.split(':') ?: return null
        return when {
            parts.size == 2 && parts[0] == "p" -> parts[1].toLongOrNull()?.takeIf { it in PRESETS }?.let { Choice.Preset(it) }
            parts.size == 3 && parts[0] == "c" -> Unit.entries.firstOrNull { it.code == parts[2] }?.let { Choice.Custom(parts[1], it) }
            else -> null
        }
    }

    /** 打开对话框时的选择：上次的选择在上限内就沿用，否则 1 小时（1 小时也超限时取最长的档位）。 */
    fun initial(saved: String?, max: Long): Choice {
        val c = decode(saved)
        if (c != null && problem(c, max) == null) return c
        val allowed = presets(max)
        return Choice.Preset(if (DEFAULT in allowed) DEFAULT else allowed.lastOrNull() ?: DEFAULT)
    }

    /** 把秒数拆成「数量 + 单位」用于显示（年按 365 天算）：返回 (数量, 单位)；单位是 minute / hour / day / year。 */
    fun split(seconds: Long): Pair<Long, String> = when {
        seconds >= 365 * DAY && seconds % (365 * DAY) == 0L -> seconds / (365 * DAY) to "year"
        seconds >= DAY && seconds % DAY == 0L -> seconds / DAY to "day"
        seconds >= HOUR && seconds % HOUR == 0L -> seconds / HOUR to "hour"
        else -> maxOf(1, seconds / MIN) to "minute"
    }
}

/** 生成访问链接对话框的默认链接类型：公共读 → 不带签名；私有读或未知 → 带签名；域名不能签名时只能不带签名。 */
fun defaultSigned(public: Boolean?, signable: Boolean): Boolean = signable && public != true

/** 「我的分享」的显示：名称取第一个路径的文件名，多项时另报其余数量。 */
object ShareDisplay {
    fun name(paths: List<String>): Pair<String, Int> {
        val first = paths.firstOrNull()?.trimEnd('/')?.substringAfterLast('/').orEmpty().ifEmpty { "/" }
        return first to (paths.size - 1).coerceAtLeast(0)
    }
}
