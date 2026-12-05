package cn.lemonit.lemunidrive.ui.settings

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.ArrowBack
import androidx.compose.material.icons.automirrored.outlined.KeyboardArrowRight
import androidx.compose.material.icons.outlined.Dns
import androidx.compose.material.icons.outlined.Palette
import androidx.compose.material.icons.outlined.Info
import androidx.compose.material.icons.outlined.Key
import androidx.compose.material.icons.outlined.Public
import androidx.compose.material.icons.outlined.Storage
import androidx.compose.material.icons.outlined.Tune
import androidx.compose.material.icons.outlined.Settings
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.ListItem
import androidx.compose.material3.ListItemDefaults
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.VerticalDivider
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.unit.dp
import cn.lemonit.lemunidrive.R
import cn.lemonit.lemunidrive.ui.about.AboutScreen
import cn.lemonit.lemunidrive.ui.common.SectionHeader
import cn.lemonit.lemunidrive.ui.remotes.RemotesScreen
import cn.lemonit.lemunidrive.ui.server.ServerScreen
import cn.lemonit.lemunidrive.ui.storages.StoragesScreen
import cn.lemonit.lemunidrive.ui.tokens.TokensScreen

/**
 * 设置里的各页（docs/desktop.md §6.1：主界面只用来「用」存储，「管」的功能都收进设置）。
 * 顺序与桌面端设置窗口一致；手机上没有挂载、账号与审计（spec §14.3）。
 */
enum class SettingsPage(val label: Int, val icon: ImageVector, val group: Int) {
    APPEARANCE(R.string.settings_appearance, Icons.Outlined.Palette, R.string.settings_group_app),
    GENERAL(R.string.settings_general, Icons.Outlined.Settings, R.string.settings_group_app),
    STORAGES(R.string.nav_storages, Icons.Outlined.Storage, R.string.settings_group_storage),
    REMOTES(R.string.nav_remotes, Icons.Outlined.Dns, R.string.settings_group_storage),
    SERVER(R.string.nav_server, Icons.Outlined.Public, R.string.settings_group_service),
    TOKENS(R.string.nav_tokens, Icons.Outlined.Key, R.string.settings_group_service),
    ADVANCED(R.string.settings_advanced, Icons.Outlined.Tune, R.string.settings_group_app),
    ABOUT(R.string.nav_about, Icons.Outlined.Info, R.string.settings_group_app),
}

private val listOrder = listOf(
    SettingsPage.STORAGES, SettingsPage.REMOTES,
    SettingsPage.SERVER, SettingsPage.TOKENS,
    SettingsPage.APPEARANCE, SettingsPage.GENERAL, SettingsPage.ADVANCED, SettingsPage.ABOUT,
)

/**
 * 设置：手机上是列表，点进去是对应页（返回回到列表）；宽屏左侧列表、右侧内容。
 * [page] 为空表示停在列表（宽屏时右侧默认显示「存储」）。
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun SettingsHub(twoPane: Boolean, page: SettingsPage?, navigationIcon: (@Composable () -> Unit)? = null, onPage: (SettingsPage?) -> Unit) {
    if (twoPane) {
        val current = page ?: SettingsPage.STORAGES
        Row(Modifier.fillMaxSize()) {
            Box(Modifier.width(300.dp).fillMaxHeight()) {
                SettingsList(current, null) { onPage(it) }
            }
            VerticalDivider()
            Box(Modifier.weight(1f)) { SettingsPageContent(current, null) }
        }
        return
    }
    if (page == null) {
        SettingsList(null, navigationIcon) { onPage(it) }
        return
    }
    BackHandler { onPage(null) }
    SettingsPageContent(page) {
        IconButton(onClick = { onPage(null) }) { Icon(Icons.AutoMirrored.Outlined.ArrowBack, stringResource(R.string.common_back)) }
    }
}

@Composable
private fun SettingsPageContent(page: SettingsPage, nav: (@Composable () -> Unit)?) {
    when (page) {
        SettingsPage.APPEARANCE -> AppearanceScreen(nav)
        SettingsPage.GENERAL -> GeneralSettingsScreen(nav)
        SettingsPage.STORAGES -> StoragesScreen(nav)
        SettingsPage.REMOTES -> RemotesScreen(nav)
        SettingsPage.SERVER -> ServerScreen(nav)
        SettingsPage.TOKENS -> TokensScreen(nav)
        SettingsPage.ADVANCED -> AdvancedSettingsScreen(nav)
        SettingsPage.ABOUT -> AboutScreen(nav)
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun SettingsList(selected: SettingsPage?, navigationIcon: (@Composable () -> Unit)?, onPick: (SettingsPage) -> Unit) {
    Scaffold(topBar = { TopAppBar(title = { Text(stringResource(R.string.nav_settings)) }, navigationIcon = { navigationIcon?.invoke() }) }) { pad ->
        LazyColumn(Modifier.padding(pad).fillMaxSize()) {
            var lastGroup = 0
            listOrder.forEach { p ->
                if (p.group != lastGroup) {
                    val g = p.group
                    lastGroup = g
                    item(key = "g-$g") { SectionHeader(stringResource(g)) }
                }
                item(key = p.name) {
                    val on = p == selected
                    ListItem(
                        modifier = Modifier.clickable { onPick(p) },
                        colors = if (on) ListItemDefaults.colors(containerColor = MaterialTheme.colorScheme.secondaryContainer) else ListItemDefaults.colors(),
                        leadingContent = { Icon(p.icon, null, tint = MaterialTheme.colorScheme.primary) },
                        headlineContent = { Text(stringResource(p.label)) },
                        trailingContent = if (selected == null) ({ Icon(Icons.AutoMirrored.Outlined.KeyboardArrowRight, null, tint = MaterialTheme.colorScheme.onSurfaceVariant) }) else null,
                    )
                }
            }
        }
    }
}
