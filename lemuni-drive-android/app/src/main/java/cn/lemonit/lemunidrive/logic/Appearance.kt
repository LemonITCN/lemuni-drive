package cn.lemonit.lemunidrive.logic

import cn.lemonit.lemunidrive.core.LenientJson
import cn.lemonit.lemunidrive.core.bool
import cn.lemonit.lemunidrive.core.get
import cn.lemonit.lemunidrive.core.int
import cn.lemonit.lemunidrive.core.jsonOf
import cn.lemonit.lemunidrive.core.str

/** 强调色（docs/design.md §5）：五种预设 + 跟随系统（Android 12 起的系统取色，取不到时回到柠檬绿）。 */
enum class AccentChoice { LEMON, OCEAN, INDIGO, CORAL, GRAPHITE, SYSTEM }

/** 外观：跟随系统 / 浅色 / 深色。 */
enum class ThemeMode { SYSTEM, LIGHT, DARK }

/** 密度：影响列表行高、侧栏卡片与卡片内边距。 */
enum class UiDensity { COMFORTABLE, COMPACT }

/** 视图：卡片（图标）/ 列表（详细）。 */
enum class ViewMode { CARD, LIST }

/** 卡片宽度（dp），像资源管理器调图标大小一样连续可调。 */
object CardSizes {
    const val MIN = 96
    const val MAX = 240
    const val DEFAULT = 144
    const val STEP = 16

    fun clamp(v: Int) = v.coerceIn(MIN, MAX)

    /** 双指缩放：按手势的缩放倍数连续改变。 */
    fun pinch(current: Int, zoom: Float): Int = clamp(Math.round(current * zoom))

    fun bigger(v: Int) = clamp(v + STEP)
    fun smaller(v: Int) = clamp(v - STEP)
}

/** 用户自定义外观（设置 → 外观），存成一段 JSON。 */
data class Appearance(
    val accent: AccentChoice = AccentChoice.LEMON,
    val theme: ThemeMode = ThemeMode.SYSTEM,
    val density: UiDensity = UiDensity.COMFORTABLE,
    val defaultView: ViewMode = ViewMode.CARD,
    val defaultCardSize: Int = CardSizes.DEFAULT,
    val showHidden: Boolean = false,
    val showExtensions: Boolean = true,
) {
    val compact get() = density == UiDensity.COMPACT

    fun encode(): String = jsonOf(
        "accent" to accent.name, "theme" to theme.name, "density" to density.name, "default_view" to defaultView.name,
        "card_size" to defaultCardSize, "show_hidden" to showHidden, "show_ext" to showExtensions,
    ).toString()

    companion object {
        private inline fun <reified E : Enum<E>> enumOr(s: String, d: E): E = runCatching { enumValueOf<E>(s) }.getOrDefault(d)

        /** 读不出来的项用默认值（版本升级后新增的项也一样）。 */
        fun decode(s: String?): Appearance {
            val j = s?.let { runCatching { LenientJson.parseToJsonElement(it) }.getOrNull() } ?: return Appearance()
            val d = Appearance()
            return Appearance(
                accent = enumOr(j["accent"].str, d.accent),
                theme = enumOr(j["theme"].str, d.theme),
                density = enumOr(j["density"].str, d.density),
                defaultView = enumOr(j["default_view"].str, d.defaultView),
                defaultCardSize = j["card_size"]?.int?.let(CardSizes::clamp) ?: d.defaultCardSize,
                showHidden = j["show_hidden"]?.bool ?: d.showHidden,
                showExtensions = j["show_ext"]?.bool ?: d.showExtensions,
            )
        }
    }
}
