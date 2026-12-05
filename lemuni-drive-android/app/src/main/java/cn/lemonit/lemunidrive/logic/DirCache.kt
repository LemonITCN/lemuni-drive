package cn.lemonit.lemunidrive.logic

import cn.lemonit.lemunidrive.core.Entry

/** 缓存的一页目录内容。 */
data class CachedDir(val items: List<Entry>, val next: String?, val at: Long)

/**
 * 目录内容的内存缓存（docs/design.md §6）：进入看过的目录时先立即显示上次内容，后台刷新后替换。
 * 按最近使用保留 [max] 个目录；全进程共用（分屏两个窗格、切走再切回都能命中）。
 */
class DirCache(private val max: Int = 96) {
    private val m = object : LinkedHashMap<String, CachedDir>(16, 0.75f, true) {
        override fun removeEldestEntry(eldest: MutableMap.MutableEntry<String, CachedDir>?) = size > max
    }

    @Synchronized
    fun get(path: String): CachedDir? = m[Paths.normalize(path)]

    @Synchronized
    fun put(path: String, items: List<Entry>, next: String?, now: Long = System.currentTimeMillis()) {
        m[Paths.normalize(path)] = CachedDir(items, next, now)
    }

    /** 目录有变化（增删改名、粘贴）后作废它的缓存，下次进入走骨架。 */
    @Synchronized
    fun invalidate(path: String) {
        m.remove(Paths.normalize(path))
    }

    /** 作废某个存储下的全部缓存（存储删除、重新登录）。 */
    @Synchronized
    fun invalidateStorage(storage: String) {
        m.keys.removeAll { Storages.storageOf(it) == storage }
    }

    @Synchronized
    fun clear() = m.clear()
}
