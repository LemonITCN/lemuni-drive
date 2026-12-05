package cn.lemonit.lemunidrive.logic

import cn.lemonit.lemunidrive.core.LenientJson
import cn.lemonit.lemunidrive.core.get
import cn.lemonit.lemunidrive.core.int
import cn.lemonit.lemunidrive.core.obj
import cn.lemonit.lemunidrive.core.strings
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive

/**
 * 列表（详细）视图的列（docs/design.md §3）：名称、修改日期、大小、种类为常用列，路径、哈希、存储类别、地域、创建时间可选。
 * 宽度单位 dp；名称列占剩余宽度，[defaultWidth] 是它的最小宽度。
 */
enum class Column(val defaultWidth: Int, val minWidth: Int, val sortKey: SortKey?) {
    NAME(200, 120, SortKey.NAME),
    MODIFIED(150, 90, SortKey.TIME),
    SIZE(90, 64, SortKey.SIZE),
    KIND(110, 64, SortKey.TYPE),
    PATH(220, 100, SortKey.PATH),
    HASH(160, 80, null),
    STORAGE_CLASS(120, 72, SortKey.STORAGE_CLASS),
    REGION(130, 72, SortKey.REGION),
    CREATED(150, 90, SortKey.CREATED),
    ;

    companion object {
        const val MAX_WIDTH = 480
    }
}

/** 列表的场景：普通目录、搜索结果（加路径列）、账号型存储的桶列表（桶名、地域、创建时间）。 */
enum class ListContext { DIR, SEARCH, BUCKETS }

/** 显示哪些列、各列宽度（按场景各记一份）。名称列总在第一列、不能隐藏。 */
data class ColumnLayout(val visible: List<Column>, val widths: Map<Column, Int> = emptyMap()) {
    fun width(c: Column): Int = widths[c] ?: c.defaultWidth

    fun toggle(c: Column): ColumnLayout {
        if (c == Column.NAME) return this
        val v = if (c in visible) visible - c else (visible + c).sortedBy { it.ordinal }
        return copy(visible = v)
    }

    /** 拖动表头分隔线：按 delta 改宽度，夹在最小与最大宽度之间。 */
    fun resize(c: Column, delta: Int): ColumnLayout =
        copy(widths = widths + (c to (width(c) + delta).coerceIn(c.minWidth, Column.MAX_WIDTH)))

    /** 名称列以外各列的总宽度。 */
    fun fixedWidth(): Int = visible.filter { it != Column.NAME }.sumOf { width(it) }

    /**
     * 名称列实际宽度：可用宽度扣掉其余列后剩下的（不小于它的最小宽度）；返回值大于可用宽度时表格要横向滚动。
     */
    fun nameWidth(available: Int): Int = maxOf(width(Column.NAME), available - fixedWidth())

    fun encode(): String = JsonObject(
        mapOf(
            "visible" to JsonArray(visible.map { JsonPrimitive(it.name) }),
            "widths" to JsonObject(widths.mapKeys { it.key.name }.mapValues { JsonPrimitive(it.value) }),
        ),
    ).toString()

    companion object {
        fun default(ctx: ListContext): ColumnLayout = when (ctx) {
            ListContext.DIR -> ColumnLayout(listOf(Column.NAME, Column.MODIFIED, Column.SIZE, Column.KIND))
            ListContext.SEARCH -> ColumnLayout(listOf(Column.NAME, Column.PATH, Column.MODIFIED, Column.SIZE))
            ListContext.BUCKETS -> ColumnLayout(listOf(Column.NAME, Column.REGION, Column.CREATED))
        }

        /** 可在表头菜单里勾选的列。 */
        fun choices(ctx: ListContext): List<Column> = when (ctx) {
            ListContext.BUCKETS -> listOf(Column.REGION, Column.STORAGE_CLASS, Column.CREATED)
            else -> listOf(Column.MODIFIED, Column.SIZE, Column.KIND, Column.PATH, Column.HASH, Column.STORAGE_CLASS)
        }

        fun decode(s: String?, ctx: ListContext): ColumnLayout {
            val j = s?.let { runCatching { LenientJson.parseToJsonElement(it) }.getOrNull() } ?: return default(ctx)
            val v = j["visible"].strings.mapNotNull { n -> Column.entries.firstOrNull { it.name == n } }
            val w = j["widths"].obj.mapNotNull { (k, x) -> Column.entries.firstOrNull { it.name == k }?.let { c -> c to x.int.coerceIn(c.minWidth, Column.MAX_WIDTH) } }.toMap()
            val vis = (listOf(Column.NAME) + v.filter { it != Column.NAME }).distinct()
            return ColumnLayout(if (vis.size <= 1 && v.isEmpty()) default(ctx).visible else vis, w)
        }
    }
}
