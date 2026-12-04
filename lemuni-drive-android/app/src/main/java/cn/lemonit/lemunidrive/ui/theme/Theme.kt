package cn.lemonit.lemunidrive.ui.theme

import android.content.Context
import android.os.Build
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.material3.ColorScheme
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Typography
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.dynamicDarkColorScheme
import androidx.compose.material3.dynamicLightColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.toArgb
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import cn.lemonit.lemunidrive.logic.AccentChoice
import cn.lemonit.lemunidrive.logic.Appearance
import cn.lemonit.lemunidrive.logic.Palette
import cn.lemonit.lemunidrive.logic.ThemeMode
import cn.lemonit.lemunidrive.logic.Tokens
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow

/** 设计令牌（docs/design.md §1），七端同一套；强调色随用户设置变化。 */
@Immutable
data class LemuniColors(
    val bg: Color,
    val win: Color,
    val side: Color,
    val surface: Color,
    val surface2: Color,
    val line: Color,
    val fg: Color,
    val fg2: Color,
    val fg3: Color,
    val accent: Color,
    val accentSoft: Color,
    val accentInk: Color,
    val warn: Color,
    val warnSoft: Color,
    val danger: Color,
    val dark: Boolean,
) {
    /** 强调色上的文字（深色主题的强调色偏亮，配深色字）。 */
    val onAccent: Color get() = if (dark) Color(0xFF0F1311) else Color.White

    companion object {
        fun of(t: Tokens, dark: Boolean) = LemuniColors(
            Color(t.bg), Color(t.win), Color(t.side), Color(t.surface), Color(t.surface2), Color(t.line), Color(t.fg), Color(t.fg2),
            Color(t.fg3), Color(t.accent), Color(t.accentSoft), Color(t.accentInk), Color(t.warn), Color(t.warnSoft), Color(t.danger), dark,
        )
    }
}

/** 圆角与间距（窗口 16，卡片 12，按钮与小块 8，胶囊 999；间距 4 的倍数）。 */
object Radii {
    val window = 16.dp
    val card = 12.dp
    val small = 8.dp
}

@Immutable
data class LemuniUi(val colors: LemuniColors, val appearance: Appearance)

val LocalLemuni = staticCompositionLocalOf { LemuniUi(LemuniColors.of(Palette.light, false), Appearance()) }

/** 当前主题的令牌（Composable 里用 Lemuni.colors.accent 等）。 */
object Lemuni {
    val colors: LemuniColors @Composable get() = LocalLemuni.current.colors
    val appearance: Appearance @Composable get() = LocalLemuni.current.appearance
    val compact: Boolean @Composable get() = LocalLemuni.current.appearance.compact
}

/** 外观设置的保存与读取（SharedPreferences「ui」里的 appearance）。 */
object AppearanceStore {
    private const val KEY = "appearance"
    private val _state = MutableStateFlow(Appearance())
    val state: StateFlow<Appearance> = _state
    private var prefs: android.content.SharedPreferences? = null

    fun init(context: Context) {
        val p = context.applicationContext.getSharedPreferences("ui", Context.MODE_PRIVATE)
        prefs = p
        _state.value = Appearance.decode(p.getString(KEY, null))
    }

    fun set(a: Appearance) {
        _state.value = a
        prefs?.edit()?.putString(KEY, a.encode())?.apply()
    }

    fun update(f: (Appearance) -> Appearance) = set(f(_state.value))
}

/** 状态色：成功 / 警告（警告即令牌 warn，需要重新登录等）。 */
object StatusColors {
    val success @Composable get() = Lemuni.colors.accentInk
    val warning @Composable get() = Lemuni.colors.warn
}

private val Type = Typography().let { t ->
    t.copy(
        titleLarge = t.titleLarge.copy(fontWeight = FontWeight.SemiBold, fontSize = 20.sp),
        titleMedium = t.titleMedium.copy(fontWeight = FontWeight.SemiBold, fontSize = 15.sp),
        titleSmall = t.titleSmall.copy(fontWeight = FontWeight.SemiBold, fontSize = 14.sp),
        bodyMedium = t.bodyMedium.copy(fontSize = 14.sp),
        bodySmall = t.bodySmall.copy(fontSize = 12.sp),
        labelLarge = t.labelLarge.copy(fontWeight = FontWeight.Medium),
    )
}

val MonoStyle = TextStyle(fontFamily = FontFamily.Monospace, fontSize = 13.sp, lineHeight = 19.sp)

/** 数字用等宽数字（大小、时间、进度）。 */
val TabularNums = TextStyle(fontFeatureSettings = "tnum")

private fun scheme(c: LemuniColors): ColorScheme {
    val base = if (c.dark) darkColorScheme() else lightColorScheme()
    val high = if (c.dark) Color(0xFF242B26) else Color(0xFFF0F3F0)
    val highest = if (c.dark) Color(0xFF2B332E) else Color(0xFFE8EDE9)
    val outline = if (c.dark) Color(0xFF46504A) else Color(0xFFC4CDC6)
    return base.copy(
        primary = c.accent, onPrimary = c.onAccent, primaryContainer = c.accentSoft, onPrimaryContainer = c.accentInk,
        inversePrimary = c.accentInk,
        secondary = c.fg2, onSecondary = c.surface, secondaryContainer = c.accentSoft, onSecondaryContainer = c.accentInk,
        tertiary = c.warn, onTertiary = c.surface, tertiaryContainer = c.warnSoft, onTertiaryContainer = c.warn,
        background = c.win, onBackground = c.fg, surface = c.surface, onSurface = c.fg,
        surfaceVariant = c.surface2, onSurfaceVariant = c.fg2, surfaceTint = Color.Transparent,
        surfaceContainerLowest = c.surface, surfaceContainerLow = c.win, surfaceContainer = c.surface2,
        surfaceContainerHigh = high, surfaceContainerHighest = highest, surfaceBright = c.surface, surfaceDim = c.bg,
        outline = outline, outlineVariant = c.line,
        error = c.danger, onError = c.surface, errorContainer = if (c.dark) Color(0xFF3B1F1C) else Color(0xFFFBE6E4),
        onErrorContainer = c.danger,
    )
}

/** 按外观设置算出令牌：深浅色、强调色（跟随系统时 Android 12 起用系统取色）。 */
@Composable
fun rememberLemuniColors(a: Appearance): LemuniColors {
    val dark = when (a.theme) {
        ThemeMode.SYSTEM -> isSystemInDarkTheme()
        ThemeMode.LIGHT -> false
        ThemeMode.DARK -> true
    }
    val ctx = LocalContext.current
    return remember(a.accent, dark) {
        val set = if (a.accent == AccentChoice.SYSTEM && Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            val seed = (if (dark) dynamicDarkColorScheme(ctx) else dynamicLightColorScheme(ctx)).primary.toArgb().toLong() and 0xFFFFFFFFL
            Palette.accentFrom(seed, dark)
        } else Palette.accent(a.accent, dark)
        LemuniColors.of(Palette.tokens(dark, set), dark)
    }
}

@Composable
fun LemuniTheme(appearance: Appearance? = null, content: @Composable () -> Unit) {
    val stored by AppearanceStore.state.collectAsState()
    val a = appearance ?: stored
    val colors = rememberLemuniColors(a)
    CompositionLocalProvider(LocalLemuni provides LemuniUi(colors, a)) {
        MaterialTheme(colorScheme = scheme(colors), typography = Type, content = content)
    }
}
