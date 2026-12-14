package cn.lemonit.lemunidrive

import cn.lemonit.lemunidrive.core.DeleteInfo
import cn.lemonit.lemunidrive.core.DeleteInfoItem
import cn.lemonit.lemunidrive.core.DriverInfo
import cn.lemonit.lemunidrive.core.Entry
import cn.lemonit.lemunidrive.core.Page
import cn.lemonit.lemunidrive.core.Quota
import cn.lemonit.lemunidrive.core.Task
import cn.lemonit.lemunidrive.logic.Paths
import cn.lemonit.lemunidrive.ui.files.DirSource
import kotlinx.coroutines.CompletableDeferred
import java.time.Instant

/**
 * 测试用的目录数据：内存里的一棵树。[hang] 里的目录读取永远不返回（模拟网盘很慢），[fail] 里的目录读取抛错。
 */
class FakeSource(zh: Boolean = true, empty: Boolean = false) : DirSource {
    val calls = mutableListOf<String>()
    val transfers = mutableListOf<Triple<String, String, String>>()
    val hang = mutableSetOf<String>()
    val fail = mutableMapOf<String, String>()
    private val tree = mutableMapOf<String, MutableList<Entry>>()

    private val now = Instant.parse("2026-12-05T02:30:00Z")
    private fun t(daysAgo: Long, h: Long = 0) = now.minusSeconds(daysAgo * 86400 + h * 3600)

    fun storage(name: String, driver: String, status: String = "ok", kind: String = "storage") =
        Entry("/$name", name, true, 0, null, "", name, kind, driver, status, emptyMap())

    fun dir(path: String, mod: Instant? = null, extra: Map<String, String> = emptyMap()) =
        Entry(path, Paths.name(path), true, 0, mod, "", Paths.normalize(path).split('/')[1], "", "", "", emptyMap(), extra)

    fun file(path: String, size: Long, mod: Instant?) =
        Entry(path, Paths.name(path), false, size, mod, "", Paths.normalize(path).split('/')[1], "", "", "", mapOf("md5" to "9e107d9d372bb6826bd81d3542a419d6"))

    fun put(dir: String, vararg items: Entry) {
        tree.getOrPut(Paths.normalize(dir)) { mutableListOf() }.addAll(items)
    }

    init {
        if (empty) put("/") else fill(zh)
    }

    private fun fill(zh: Boolean) {
        val baidu = if (zh) "百度网盘" else "Baidu"
        val ali = if (zh) "阿里云盘" else "AliDrive"
        val tx = if (zh) "腾讯云账号" else "TencentCloud"
        put(
            "/",
            storage(baidu, "baidu"), storage(ali, "aliyundrive"), storage("NAS", "smb"), storage(tx, "cos_account"),
            storage("OneDrive", "onedrive", status = "auth_expired"),
        )
        val docs = if (zh) "工作文档" else "Work"
        val photos = if (zh) "照片" else "Photos"
        put(
            "/$baidu",
            dir("/$baidu/$docs", t(1)), dir("/$baidu/$photos", t(3)), dir("/$baidu/Projects", t(12)), dir("/$baidu/.config", t(40)),
            file("/$baidu/${if (zh) "季度报告" else "Quarterly report"}.pdf", 2_480_000, t(0, 3)),
            file("/$baidu/${if (zh) "预算" else "Budget"}.xlsx", 86_000, t(2)),
            file("/$baidu/${if (zh) "发布会" else "Keynote"}.pptx", 12_400_000, t(5)),
            file("/$baidu/${if (zh) "需求说明" else "Requirements"}.docx", 312_000, t(7)),
            file("/$baidu/backup-2026-11.zip", 1_820_000_000, t(9)),
            file("/$baidu/main.go", 4_200, t(10)),
            file("/$baidu/cover.png", 1_200_000, t(11)),
            file("/$baidu/demo.mp4", 268_000_000, t(14)),
            file("/$baidu/README", 1_024, t(30)),
            file("/$baidu/notes.md", 8_800, t(31)),
        )
        put("/$baidu/$docs", file("/$baidu/$docs/a.txt", 10, t(1)))
        put("/$ali")
        put(
            "/$tx",
            dir("/$tx/media-assets-1250000000", null, mapOf("region" to "ap-shanghai", "storage_class" to "STANDARD", "created" to "2024-03-18T08:00:00Z")),
            dir("/$tx/backup-1250000000", null, mapOf("region" to "ap-guangzhou", "storage_class" to "STANDARD_IA", "created" to "2023-11-02T08:00:00Z")),
            dir("/$tx/logs-1250000000", null, mapOf("region" to "ap-beijing", "storage_class" to "ARCHIVE", "created" to "2025-06-30T08:00:00Z")),
            dir("/$tx/web-static-1250000000", null, mapOf("region" to "ap-hongkong", "storage_class" to "STANDARD", "created" to "2025-01-09T08:00:00Z")),
        )
    }

    override suspend fun list(path: String, cursor: String?, refresh: Boolean): Page<Entry> {
        val p = Paths.normalize(path)
        calls += p
        if (p in hang) CompletableDeferred<Unit>().await()
        fail[p]?.let { throw IllegalStateException(it) }
        return Page(tree[p]?.toList() ?: emptyList(), null)
    }

    override suspend fun find(path: String, glob: String): Page<Entry> {
        val q = glob.trim('*').lowercase()
        return Page(tree.filterKeys { it.startsWith(Paths.normalize(path)) }.values.flatten().filter { q in it.name.lowercase() }, null)
    }

    override suspend fun quota(path: String) = when (Paths.name(path)) {
        "NAS" -> Quota(4_000_000_000_000, 2_950_000_000_000, 0)
        else -> Quota(2_199_023_255_552, 786_000_000_000, 0)
    }

    override suspend fun mkdir(path: String) {
        put(Paths.parent(path), dir(path, now))
    }

    override suspend fun rename(path: String, name: String) {}
    /** 记录每次删除：(路径, 是否彻底删除)。 */
    val removed = mutableListOf<Pair<String, Boolean>>()

    /** delete-info 的返回；为 null 时模拟接口失败。 */
    var deleteInfo: DeleteInfo? = DeleteInfo("native", 30, true, emptyList())

    override suspend fun remove(path: String, permanent: Boolean) {
        removed += path to permanent
        tree[Paths.parent(path)]?.removeAll { it.path == path }
    }

    override suspend fun deleteInfo(paths: List<String>): DeleteInfo =
        deleteInfo?.let { d -> d.copy(items = paths.map { DeleteInfoItem(it, d.mode, d.days, d.canPurge) }) }
            ?: throw IllegalStateException("delete-info failed")

    /** 驱动表：链接能力与内核声明一致（docs/spec.md §8.5）。为 null 时模拟旧服务器（没有 links 字段）。 */
    var driverLinks: Map<String, List<String>>? = mapOf(
        "baidu" to listOf("share"), "aliyundrive" to listOf("share"), "onedrive" to listOf("share"),
        "cos_account" to listOf("public_link"), "cos" to listOf("public_link"), "smb" to emptyList(), "lemuni" to listOf("share"),
    )

    override suspend fun drivers(): List<DriverInfo> {
        val links = driverLinks
        return listOf("baidu", "aliyundrive", "onedrive", "cos_account", "cos", "smb", "lemuni").map { id ->
            DriverInfo(id, id, id, "", emptyList(), null, false, false, links = links?.get(id)?.takeIf { it.isNotEmpty() })
        }
    }

    override suspend fun transfer(move: Boolean, src: String, dst: String, conflict: String): Task? {
        transfers += Triple(src, dst, conflict)
        return null
    }
}
