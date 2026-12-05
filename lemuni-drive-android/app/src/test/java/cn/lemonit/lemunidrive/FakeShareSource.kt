package cn.lemonit.lemunidrive

import cn.lemonit.lemunidrive.core.ApiException
import cn.lemonit.lemunidrive.core.Entry
import cn.lemonit.lemunidrive.core.ShareEntry
import cn.lemonit.lemunidrive.core.ShareInfo
import cn.lemonit.lemunidrive.core.ShareInspect
import cn.lemonit.lemunidrive.core.ShareInspectRequest
import cn.lemonit.lemunidrive.core.ShareLink
import cn.lemonit.lemunidrive.core.ShareSaveRequest
import cn.lemonit.lemunidrive.core.ShareStats
import cn.lemonit.lemunidrive.core.Task
import cn.lemonit.lemunidrive.ui.shares.ShareSource
import kotlinx.coroutines.CompletableDeferred
import java.time.Instant

/**
 * 测试用的分享数据：一个百度网盘分享（根目录两页、子目录两页）。[error] 不为空时 inspect 抛这个错误；
 * [hang] 为 true 时 inspect 永远不返回（截「正在打开」）。
 */
class FakeShareSource(zh: Boolean = true) : ShareSource {
    val inspects = mutableListOf<ShareInspectRequest>()
    val saves = mutableListOf<ShareSaveRequest>()
    var error: ApiException? = null
    var hang = false
    var canSaveTo = listOf(if (zh) "百度网盘" else "Baidu")
    var links: List<ShareLink>? = null

    private val now = Instant.parse("2026-12-05T02:30:00Z")
    private fun t(d: Long) = now.minusSeconds(d * 86400)
    private fun dir(p: String, d: Long = 2) = ShareEntry(p, p.substringAfterLast('/'), true, -1, t(d), id = "d$p")
    private fun file(p: String, size: Long, d: Long = 3) = ShareEntry(p, p.substringAfterLast('/'), false, size, t(d), mapOf("md5" to "0cc175b9c0f1b6a831c399e269772661"), "f$p")

    val design = if (zh) "/设计稿" else "/Designs"
    val refs = if (zh) "/参考图片" else "/References"

    private val pages: Map<String, List<List<ShareEntry>>> = mapOf(
        "/" to listOf(
            listOf(
                dir(design), dir(refs),
                file(if (zh) "/使用说明.pdf" else "/Read me.pdf", 1_240_000),
                file(if (zh) "/字体包.zip" else "/Fonts.zip", 386_000_000),
            ),
            listOf(file("/cover.png", 2_400_000), file(if (zh) "/品牌规范.key" else "/Brand guide.key", 58_000_000)),
        ),
        design to listOf(
            listOf(
                dir("$design/App"), file("$design/home.fig", 24_800_000, 1), file("$design/settings.fig", 9_100_000, 1),
                file("$design/icons.svg", 182_000, 4),
            ),
            listOf(file("$design/onboarding.fig", 13_500_000, 6)),
        ),
        refs to listOf(listOf(file("$refs/a.jpg", 3_200_000), file("$refs/b.jpg", 2_900_000))),
        "$design/App" to listOf(listOf(file("$design/App/login.png", 840_000))),
    )

    val info = ShareInfo(
        title = if (zh) "2026 年度品牌设计素材" else "2026 brand design kit", owner = if (zh) "林晓" else "Lin Xiao",
        created = t(4), expires = Instant.parse("2027-01-04T00:00:00Z"), fileCount = 14, totalSize = 512_000_000,
    )

    val link = ShareLink("baidu", if (zh) "百度网盘" else "Baidu Netdisk", true, "https://pan.baidu.com/s/1AbCdEf", "1AbCdEf", true, "")

    fun page(path: String, cursor: String?): ShareInspect {
        val ps = pages[path] ?: emptyList()
        val i = cursor?.removePrefix("p")?.toIntOrNull() ?: 0
        val entries = ps.getOrNull(i) ?: emptyList()
        return ShareInspect(
            provider = "baidu", providerName = link.providerName, link = link.url, info = info, path = path,
            entries = entries, nextCursor = if (i + 1 < ps.size) "p${i + 1}" else null, truncated = false,
            stats = ShareStats(entries.count { !it.isDir }.toLong(), entries.count { it.isDir }.toLong(), entries.sumOf { maxOf(it.size, 0) }),
            openedVia = canSaveTo.firstOrNull() ?: "anonymous", canSaveTo = canSaveTo,
        )
    }

    override suspend fun parse(text: String): List<ShareLink> = links ?: if (text.contains("pan.baidu.com")) listOf(link) else emptyList()

    override suspend fun inspect(r: ShareInspectRequest): ShareInspect {
        inspects += r
        if (hang) CompletableDeferred<Unit>().await()
        error?.let { throw it }
        return page(r.path ?: "/", r.cursor)
    }

    override suspend fun save(r: ShareSaveRequest): Task {
        saves += r
        return Task("t1", "share_save", link.url, r.target, "queued", "", 0L, 0L, 0L, 0L, 0L, 0L, null, null)
    }

    override suspend fun listDirs(path: String): List<Entry> = emptyList()
}
