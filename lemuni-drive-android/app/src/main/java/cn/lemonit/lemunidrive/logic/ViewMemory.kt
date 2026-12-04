package cn.lemonit.lemunidrive.logic

import cn.lemonit.lemunidrive.core.LenientJson
import cn.lemonit.lemunidrive.core.arr
import cn.lemonit.lemunidrive.core.bool
import cn.lemonit.lemunidrive.core.get
import cn.lemonit.lemunidrive.core.int
import cn.lemonit.lemunidrive.core.obj
import cn.lemonit.lemunidrive.core.str
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive

/** 简单的键值存储（安卓上是 SharedPreferences，测试里是内存）。 */
interface KeyValueStore {
    fun get(key: String): String?
    fun put(key: String, value: String?)
}

class MemoryStore : KeyValueStore {
    private val m = HashMap<String, String>()
    override fun get(key: String) = m[key]
    override fun put(key: String, value: String?) {
        if (value == null) m.remove(key) else m[key] = value
    }
}

/** 一个目录的视图设置（docs/design.md §3：每个目录记住自己的视图、排序与卡片大小）。 */
data class DirView(val mode: ViewMode, val sort: SortOrder, val cardSize: Int)

/**
 * 按「存储 + 目录」持久化的视图设置与每个存储上次打开的目录。
 * 没记过的目录沿用最近的上级目录的设置，再没有就用外观里的默认视图与默认卡片大小。
 * 最多记 [max] 个目录，超出时丢最久没改过的。
 */
class ViewMemory(private val store: KeyValueStore, private val max: Int = 400) {
    private val views = LinkedHashMap<String, DirView>(16, 0.75f, true)
    private val lastDirs = LinkedHashMap<String, String>()

    init {
        runCatching {
            val j = LenientJson.parseToJsonElement(store.get(KEY) ?: return@runCatching)
            for (v in j["views"].arr) {
                val key = SortKey.entries.firstOrNull { it.name == v["sort"].str } ?: SortKey.NAME
                views[v["p"].str] = DirView(
                    if (v["mode"].str == ViewMode.LIST.name) ViewMode.LIST else ViewMode.CARD,
                    SortOrder(key, v["asc"]?.bool ?: true),
                    CardSizes.clamp(v["size"].int),
                )
            }
            for ((k, v) in j["last"].obj) lastDirs[k] = v.str
        }
    }

    fun view(path: String, default: DirView): DirView {
        var p = Paths.normalize(path)
        while (true) {
            views[p]?.let { return it }
            if (Paths.isRoot(p)) return default
            p = Paths.parent(p)
        }
    }

    /** 记住目录 path 的视图（只在用户改动时调用）。 */
    fun remember(path: String, v: DirView) {
        val p = Paths.normalize(path)
        views.remove(p)
        views[p] = v
        while (views.size > max) views.remove(views.keys.first())
        save()
    }

    /** 存储 storage 上次打开的目录；没有时为存储根。 */
    fun lastDir(storage: String): String = lastDirs[storage]?.takeIf { Storages.storageOf(it) == storage } ?: "/$storage"

    fun rememberDir(path: String) {
        val p = Paths.normalize(path)
        val s = Storages.storageOf(p)
        if (s.isEmpty() || lastDirs[s] == p) return
        lastDirs[s] = p
        save()
    }

    /** 存储被删除或改名后清掉它的记录。 */
    fun forgetStorage(storage: String) {
        lastDirs.remove(storage)
        views.keys.removeAll { Storages.storageOf(it) == storage }
        save()
    }

    private fun save() {
        val j = JsonObject(
            mapOf(
                "views" to JsonArray(
                    views.map { (p, v) ->
                        JsonObject(
                            mapOf(
                                "p" to JsonPrimitive(p), "mode" to JsonPrimitive(v.mode.name), "sort" to JsonPrimitive(v.sort.key.name),
                                "asc" to JsonPrimitive(v.sort.ascending), "size" to JsonPrimitive(v.cardSize),
                            ),
                        )
                    },
                ),
                "last" to JsonObject(lastDirs.mapValues { JsonPrimitive(it.value) }),
            ),
        )
        store.put(KEY, j.toString())
    }

    private companion object {
        const val KEY = "view_memory"
    }
}
