package cn.lemonit.lemunidrive.logic

import cn.lemonit.lemunidrive.core.Entry

/** 排序键：前四种是常用列，后面几种是列表视图里可选显示的列（搜索结果的路径、账号型存储桶的地域与创建时间等）。 */
enum class SortKey { NAME, SIZE, TIME, TYPE, PATH, REGION, STORAGE_CLASS, CREATED }

data class SortOrder(val key: SortKey = SortKey.NAME, val ascending: Boolean = true)

object EntrySort {
    /** 自然顺序：数字按数值比较（file2 < file10），不区分大小写。 */
    val natural: Comparator<String> = Comparator { a, b -> compareNatural(a, b) }

    fun compareNatural(a: String, b: String): Int {
        var i = 0
        var j = 0
        while (i < a.length && j < b.length) {
            val ca = a[i]
            val cb = b[j]
            if (ca.isDigit() && cb.isDigit()) {
                val si = i
                val sj = j
                while (i < a.length && a[i].isDigit()) i++
                while (j < b.length && b[j].isDigit()) j++
                val na = a.substring(si, i).trimStart('0')
                val nb = b.substring(sj, j).trimStart('0')
                if (na.length != nb.length) return na.length - nb.length
                val c = na.compareTo(nb)
                if (c != 0) return c
            } else {
                val c = ca.lowercaseChar().compareTo(cb.lowercaseChar())
                if (c != 0) return c
                i++; j++
            }
        }
        return (a.length - i) - (b.length - j)
    }

    /** 目录总在前面；同键时按名字。 */
    fun sort(items: List<Entry>, order: SortOrder): List<Entry> {
        val byKey: Comparator<Entry> = when (order.key) {
            SortKey.NAME -> Comparator { a, b -> compareNatural(a.name, b.name) }
            SortKey.SIZE -> compareBy { it.size }
            SortKey.TIME -> compareBy { it.modTime?.toEpochMilli() ?: 0L }
            SortKey.TYPE -> compareBy { Paths.ext(it.name) }
            SortKey.PATH -> Comparator { a, b -> compareNatural(a.path, b.path) }
            SortKey.REGION -> Comparator { a, b -> compareNatural(a.region, b.region) }
            SortKey.STORAGE_CLASS -> Comparator { a, b -> compareNatural(a.storageClass, b.storageClass) }
            SortKey.CREATED -> compareBy { it.created?.toEpochMilli() ?: 0L }
        }
        val dir = if (order.ascending) byKey else byKey.reversed()
        val withName = dir.thenComparator { a, b -> compareNatural(a.name, b.name) }
        return items.sortedWith(compareBy<Entry> { !it.isDir }.then(withName))
    }
}
