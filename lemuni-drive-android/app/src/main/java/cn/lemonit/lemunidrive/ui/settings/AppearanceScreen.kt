package cn.lemonit.lemunidrive.ui.settings

import android.os.Build
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.AutoAwesome
import androidx.compose.material.icons.outlined.Check
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.TopAppBarDefaults
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import cn.lemonit.lemunidrive.R
import cn.lemonit.lemunidrive.core.Entry
import cn.lemonit.lemunidrive.logic.AccentChoice
import cn.lemonit.lemunidrive.logic.Appearance
import cn.lemonit.lemunidrive.logic.CardSizes
import cn.lemonit.lemunidrive.logic.Palette
import cn.lemonit.lemunidrive.logic.ThemeMode
import cn.lemonit.lemunidrive.logic.UiDensity
import cn.lemonit.lemunidrive.logic.ViewMode
import cn.lemonit.lemunidrive.ui.common.FormColumn
import cn.lemonit.lemunidrive.ui.files.FileCard
import cn.lemonit.lemunidrive.ui.storages.SwitchRow
import cn.lemonit.lemunidrive.ui.theme.AppearanceStore
import cn.lemonit.lemunidrive.ui.theme.Lemuni
import cn.lemonit.lemunidrive.ui.theme.TabularNums
import java.time.Instant

/**
 * 设置 → 外观（docs/design.md §5）：强调色（五种 + 跟随系统）、外观（跟随系统 / 浅色 / 深色）、密度、
 * 默认视图与默认卡片大小、是否显示隐藏文件与扩展名。改动立即生效并保存。
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun AppearanceScreen(navigationIcon: (@Composable () -> Unit)? = null) {
    val a by AppearanceStore.state.collectAsState()
    AppearanceContent(a, navigationIcon) { AppearanceStore.set(it) }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun AppearanceContent(a: Appearance, navigationIcon: (@Composable () -> Unit)?, onChange: (Appearance) -> Unit) {
    val c = Lemuni.colors
    Scaffold(
        containerColor = c.win,
        topBar = {
            TopAppBar(
                title = { Text(stringResource(R.string.settings_appearance)) }, navigationIcon = { navigationIcon?.invoke() },
                colors = TopAppBarDefaults.topAppBarColors(containerColor = c.win),
            )
        },
    ) { pad ->
        FormColumn(Modifier.padding(pad)) {
            Section(stringResource(R.string.appearance_accent)) {
                val choices = AccentChoice.entries.filter { it != AccentChoice.SYSTEM || Build.VERSION.SDK_INT >= Build.VERSION_CODES.S }
                FlowRow(horizontalArrangement = Arrangement.spacedBy(12.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
                    choices.forEach { ch -> AccentSwatch(ch, ch == a.accent) { onChange(a.copy(accent = ch)) } }
                }
            }
            Section(stringResource(R.string.appearance_theme)) {
                Segmented(
                    listOf(ThemeMode.SYSTEM to R.string.appearance_theme_system, ThemeMode.LIGHT to R.string.appearance_theme_light, ThemeMode.DARK to R.string.appearance_theme_dark),
                    a.theme,
                ) { onChange(a.copy(theme = it)) }
            }
            Section(stringResource(R.string.appearance_density)) {
                Segmented(listOf(UiDensity.COMFORTABLE to R.string.appearance_density_comfortable, UiDensity.COMPACT to R.string.appearance_density_compact), a.density) {
                    onChange(a.copy(density = it))
                }
            }
            Section(stringResource(R.string.appearance_default_view)) {
                Segmented(listOf(ViewMode.CARD to R.string.files_view_grid, ViewMode.LIST to R.string.files_view_list), a.defaultView) {
                    onChange(a.copy(defaultView = it))
                }
            }
            Section(stringResource(R.string.appearance_card_size)) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    cn.lemonit.lemunidrive.ui.files.LemuniSlider(
                        a.defaultCardSize.toFloat(), { onChange(a.copy(defaultCardSize = CardSizes.clamp(it.toInt()))) }, {},
                        CardSizes.MIN.toFloat()..CardSizes.MAX.toFloat(), Modifier.weight(1f),
                    )
                    Text("${a.defaultCardSize} dp", fontSize = 13.sp, color = c.fg2, style = TabularNums, modifier = Modifier.padding(start = 12.dp).width(56.dp))
                }
                // 预览：与文件页同一个卡片组件
                Row(horizontalArrangement = Arrangement.spacedBy(12.dp), modifier = Modifier.padding(top = 4.dp)) {
                    listOf(sampleFolder, sampleFile).forEach { e ->
                        Box(Modifier.width(a.defaultCardSize.dp)) {
                            FileCard(e, bucket = false, selected = false, selecting = false, cardSize = a.defaultCardSize, onClick = {}, onLongClick = {}, onMenu = {})
                        }
                    }
                }
            }
            Section(stringResource(R.string.appearance_files)) {
                SwitchRow(stringResource(R.string.appearance_show_hidden), a.showHidden) { onChange(a.copy(showHidden = it)) }
                SwitchRow(stringResource(R.string.appearance_show_ext), a.showExtensions) { onChange(a.copy(showExtensions = it)) }
            }
        }
    }
}

private val sampleTime = Instant.parse("2026-12-01T09:30:00Z")
private val sampleFolder = Entry("/sample/Projects", "Projects", true, 0, sampleTime, "", "sample", "", "", "", emptyMap())
private val sampleFile = Entry("/sample/Report.pdf", "Report.pdf", false, 2_480_000, sampleTime, "application/pdf", "sample", "", "", "", emptyMap())

@Composable
private fun Section(title: String, content: @Composable () -> Unit) {
    val c = Lemuni.colors
    Surface(shape = RoundedCornerShape(12.dp), color = c.surface, border = BorderStroke(1.dp, c.line), modifier = Modifier.fillMaxWidth()) {
        Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
            Text(title, fontSize = 14.sp, fontWeight = FontWeight.SemiBold, color = c.fg)
            content()
        }
    }
}

@Composable
private fun accentName(ch: AccentChoice): String = stringResource(
    when (ch) {
        AccentChoice.LEMON -> R.string.accent_lemon
        AccentChoice.OCEAN -> R.string.accent_ocean
        AccentChoice.INDIGO -> R.string.accent_indigo
        AccentChoice.CORAL -> R.string.accent_coral
        AccentChoice.GRAPHITE -> R.string.accent_graphite
        AccentChoice.SYSTEM -> R.string.accent_system
    },
)

@Composable
private fun AccentSwatch(ch: AccentChoice, selected: Boolean, onClick: () -> Unit) {
    val c = Lemuni.colors
    val col = Color(Palette.accent(ch, c.dark).accent)
    Column(
        Modifier.width(64.dp).clip(RoundedCornerShape(8.dp)).clickable(onClick = onClick).padding(vertical = 4.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        Box(
            Modifier.size(36.dp).border(2.dp, if (selected) col else Color.Transparent, CircleShape).padding(4.dp)
                .clip(CircleShape).background(if (ch == AccentChoice.SYSTEM) c.surface2 else col),
            contentAlignment = Alignment.Center,
        ) {
            when {
                ch == AccentChoice.SYSTEM -> Icon(Icons.Outlined.AutoAwesome, null, tint = if (selected) c.accent else c.fg2, modifier = Modifier.size(16.dp))
                selected -> Icon(Icons.Outlined.Check, null, tint = Color.White, modifier = Modifier.size(16.dp))
            }
        }
        Text(accentName(ch), fontSize = 11.sp, color = if (selected) c.fg else c.fg2, maxLines = 1, modifier = Modifier.padding(top = 4.dp))
    }
}

/** 分段选择。 */
@Composable
private fun <T> Segmented(options: List<Pair<T, Int>>, value: T, onChange: (T) -> Unit) {
    val c = Lemuni.colors
    Row(Modifier.fillMaxWidth().height(38.dp).clip(RoundedCornerShape(8.dp)).background(c.surface2).padding(3.dp)) {
        options.forEach { (v, label) ->
            val on = v == value
            Surface(
                onClick = { onChange(v) }, shape = RoundedCornerShape(6.dp), color = if (on) c.surface else Color.Transparent,
                shadowElevation = if (on) 1.dp else 0.dp, modifier = Modifier.weight(1f).height(32.dp),
            ) {
                Box(contentAlignment = Alignment.Center) {
                    Text(stringResource(label), fontSize = 13.sp, fontWeight = if (on) FontWeight.SemiBold else FontWeight.Normal, color = if (on) c.fg else c.fg2)
                }
            }
        }
    }
}
