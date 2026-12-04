package cn.lemonit.lemunidrive.ui.theme

import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Typography
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.sp

// 克制的中性色 + 一个强调色（与 Web 界面的蓝色一致）；浅色 / 深色跟随系统。

private val Accent = Color(0xFF2563EB)
private val AccentDark = Color(0xFF7AA2F7)

private val Light = lightColorScheme(
    primary = Accent,
    onPrimary = Color.White,
    primaryContainer = Color(0xFFE3EBFD),
    onPrimaryContainer = Color(0xFF0B2A6F),
    secondary = Color(0xFF4B5563),
    onSecondary = Color.White,
    secondaryContainer = Color(0xFFE8EAEE),
    onSecondaryContainer = Color(0xFF1F2937),
    tertiary = Color(0xFF0F766E),
    background = Color(0xFFFAFAFB),
    onBackground = Color(0xFF111827),
    surface = Color(0xFFFAFAFB),
    onSurface = Color(0xFF111827),
    surfaceVariant = Color(0xFFEEF0F3),
    onSurfaceVariant = Color(0xFF5B6270),
    surfaceContainerLowest = Color.White,
    surfaceContainerLow = Color(0xFFF5F6F8),
    surfaceContainer = Color(0xFFF0F1F4),
    surfaceContainerHigh = Color(0xFFEAEBEF),
    surfaceContainerHighest = Color(0xFFE4E6EA),
    outline = Color(0xFFC9CDD4),
    outlineVariant = Color(0xFFE2E5E9),
    error = Color(0xFFDC2626),
    onError = Color.White,
    errorContainer = Color(0xFFFDE8E8),
    onErrorContainer = Color(0xFF7F1D1D),
)

private val Dark = darkColorScheme(
    primary = AccentDark,
    onPrimary = Color(0xFF0B1F4D),
    primaryContainer = Color(0xFF1E3A8A),
    onPrimaryContainer = Color(0xFFDCE6FD),
    secondary = Color(0xFFB4BAC4),
    onSecondary = Color(0xFF1F2937),
    secondaryContainer = Color(0xFF2B2F36),
    onSecondaryContainer = Color(0xFFE5E7EB),
    tertiary = Color(0xFF5EEAD4),
    background = Color(0xFF111214),
    onBackground = Color(0xFFE6E7EA),
    surface = Color(0xFF111214),
    onSurface = Color(0xFFE6E7EA),
    surfaceVariant = Color(0xFF24262B),
    onSurfaceVariant = Color(0xFFA3A8B2),
    surfaceContainerLowest = Color(0xFF0C0D0F),
    surfaceContainerLow = Color(0xFF17181B),
    surfaceContainer = Color(0xFF1B1C20),
    surfaceContainerHigh = Color(0xFF222328),
    surfaceContainerHighest = Color(0xFF2A2C31),
    outline = Color(0xFF41444C),
    outlineVariant = Color(0xFF2E3036),
    error = Color(0xFFF87171),
    onError = Color(0xFF450A0A),
    errorContainer = Color(0xFF5B1717),
    onErrorContainer = Color(0xFFFDE2E2),
)

/** 状态色：成功 / 警告。 */
object StatusColors {
    val success @Composable get() = if (isSystemInDarkTheme()) Color(0xFF4ADE80) else Color(0xFF15803D)
    val warning @Composable get() = if (isSystemInDarkTheme()) Color(0xFFFBBF24) else Color(0xFFB45309)
}

private val Type = Typography().let { t ->
    t.copy(
        titleLarge = t.titleLarge.copy(fontWeight = FontWeight.SemiBold, fontSize = 20.sp),
        titleMedium = t.titleMedium.copy(fontWeight = FontWeight.SemiBold),
        labelLarge = t.labelLarge.copy(fontWeight = FontWeight.Medium),
    )
}

val MonoStyle = TextStyle(fontFamily = androidx.compose.ui.text.font.FontFamily.Monospace, fontSize = 13.sp, lineHeight = 19.sp)

@Composable
fun LemuniTheme(content: @Composable () -> Unit) {
    MaterialTheme(colorScheme = if (isSystemInDarkTheme()) Dark else Light, typography = Type, content = content)
}
