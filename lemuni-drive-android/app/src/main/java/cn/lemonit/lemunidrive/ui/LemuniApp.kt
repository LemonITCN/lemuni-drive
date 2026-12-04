package cn.lemonit.lemunidrive.ui

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Folder
import androidx.compose.material.icons.outlined.Settings
import androidx.compose.material.icons.outlined.SwapVert
import androidx.compose.material.icons.outlined.DeleteOutline
import androidx.compose.material3.Badge
import androidx.compose.material3.BadgedBox
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.NavigationBar
import androidx.compose.material3.NavigationBarItem
import androidx.compose.material3.NavigationDrawerItem
import androidx.compose.material3.NavigationRail
import androidx.compose.material3.NavigationRailItem
import androidx.compose.material3.PermanentDrawerSheet
import androidx.compose.material3.Scaffold
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.Text
import androidx.compose.material3.VerticalDivider
import androidx.compose.material3.windowsizeclass.WindowHeightSizeClass
import androidx.compose.material3.windowsizeclass.WindowSizeClass
import androidx.compose.material3.windowsizeclass.WindowWidthSizeClass
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.unit.dp
import cn.lemonit.lemunidrive.R
import cn.lemonit.lemunidrive.core.Kernel
import cn.lemonit.lemunidrive.core.KernelState
import cn.lemonit.lemunidrive.transfer.TasksRepo
import cn.lemonit.lemunidrive.transfer.TransferManager
import cn.lemonit.lemunidrive.ui.common.ErrorState
import cn.lemonit.lemunidrive.ui.common.Toasts
import cn.lemonit.lemunidrive.ui.files.FilesScreen
import cn.lemonit.lemunidrive.ui.transfers.TransfersScreen
import cn.lemonit.lemunidrive.ui.trash.TrashScreen
import cn.lemonit.lemunidrive.ui.settings.SettingsHub
import cn.lemonit.lemunidrive.ui.settings.SettingsPage

/**
 * 主界面的页（docs/desktop.md §6.1 手机端：主界面是文件与传输，存储管理、远程服务器、对外服务、
 * MCP 令牌等「管」的功能都收进设置）。
 */
enum class Dest(val label: Int, val icon: ImageVector) {
    FILES(R.string.nav_files, Icons.Outlined.Folder),
    TRANSFERS(R.string.nav_transfers, Icons.Outlined.SwapVert),
    TRASH(R.string.nav_trash, Icons.Outlined.DeleteOutline),
    SETTINGS(R.string.nav_settings, Icons.Outlined.Settings),
}

/**
 * 自适应外壳：手机（宽度紧凑或横屏高度紧凑）底部导航 +「更多」；折叠屏展开 / 平板竖屏为侧边导航栏；
 * 平板横屏与大屏为常驻侧边栏，文件页右侧显示预览窗格。
 */
@Composable
fun LemuniApp(size: WindowSizeClass, openRequest: Dest?, onOpenHandled: () -> Unit) {
    val kernel by Kernel.state.collectAsState()
    val snackbar = remember { SnackbarHostState() }
    LaunchedEffect(Unit) { Toasts.flow.collect { snackbar.showSnackbar(it) } }
    val ctx = LocalContext.current

    when (val k = kernel) {
        KernelState.Starting -> Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
            Column(horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(16.dp)) {
                Icon(painterResource(R.drawable.ic_logo), null, modifier = Modifier.size(64.dp), tint = androidx.compose.ui.graphics.Color.Unspecified)
                CircularProgressIndicator()
                Text(stringResource(R.string.kernel_starting), color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
        }
        is KernelState.Failed -> Scaffold { pad ->
            Column(Modifier.padding(pad).fillMaxSize(), horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.Center) {
                ErrorState(stringResource(R.string.kernel_failed) + "\n" + k.message, { Kernel.retry(ctx) })
            }
        }
        is KernelState.Running -> Shell(size, snackbar, openRequest, onOpenHandled)
    }
}

@Composable
private fun Shell(size: WindowSizeClass, snackbar: SnackbarHostState, openRequest: Dest?, onOpenHandled: () -> Unit) {
    var dest by rememberSaveable { mutableStateOf(Dest.FILES) }
    var settingsPage by rememberSaveable { mutableStateOf<SettingsPage?>(null) }
    LaunchedEffect(openRequest) {
        if (openRequest != null) {
            dest = openRequest; onOpenHandled()
        }
    }
    val local by TransferManager.items.collectAsState()
    val tasks by TasksRepo.tasks.collectAsState()
    val active = local.count { it.active } + tasks.count { it.active }

    val width = size.widthSizeClass
    val compactHeight = size.heightSizeClass == WindowHeightSizeClass.Compact
    val layout = when {
        width == WindowWidthSizeClass.Expanded && !compactHeight -> Layout.DRAWER
        width == WindowWidthSizeClass.Compact || compactHeight -> Layout.BOTTOM
        else -> Layout.RAIL
    }

    @Composable
    fun page(d: Dest) {
        when (d) {
            Dest.FILES -> FilesScreen(
                twoPane = width == WindowWidthSizeClass.Expanded,
                onOpenStorages = { settingsPage = SettingsPage.STORAGES; dest = Dest.SETTINGS },
            )
            Dest.TRANSFERS -> TransfersScreen()
            Dest.TRASH -> TrashScreen()
            Dest.SETTINGS -> SettingsHub(twoPane = layout != Layout.BOTTOM, page = settingsPage) { settingsPage = it }
        }
    }

    @Composable
    fun badgeIcon(d: Dest) {
        if (d == Dest.TRANSFERS && active > 0) BadgedBox(badge = { Badge { Text(active.toString()) } }) { Icon(d.icon, null) }
        else Icon(d.icon, null)
    }

    // 子页面（设置里的各页）自己处理返回；这里只负责回到文件页
    BackHandler(enabled = dest != Dest.FILES) { dest = Dest.FILES }

    Box(Modifier.fillMaxSize()) {
        when (layout) {
            Layout.BOTTOM -> Scaffold(
                contentWindowInsets = WindowInsets(0),
                bottomBar = {
                    NavigationBar {
                        Dest.entries.forEach { d ->
                            NavigationBarItem(
                                selected = dest == d,
                                onClick = {
                                    // 在设置里再点一次「设置」回到设置列表
                                    if (d == Dest.SETTINGS && dest == Dest.SETTINGS) settingsPage = null
                                    dest = d
                                },
                                icon = { badgeIcon(d) }, label = { Text(stringResource(d.label)) },
                            )
                        }
                    }
                },
            ) { pad -> Box(Modifier.padding(pad).fillMaxSize()) { page(dest) } }
            Layout.RAIL -> Row(Modifier.fillMaxSize()) {
                NavigationRail(Modifier.fillMaxHeight()) {
                    Spacer(Modifier.height(8.dp))
                    Dest.entries.filter { it != Dest.SETTINGS }.forEach { d ->
                        NavigationRailItem(
                            selected = dest == d, onClick = { dest = d },
                            icon = { badgeIcon(d) }, label = { Text(stringResource(d.label), maxLines = 1) },
                        )
                    }
                    Spacer(Modifier.weight(1f))
                    NavigationRailItem(
                        selected = dest == Dest.SETTINGS, onClick = { dest = Dest.SETTINGS },
                        icon = { Icon(Dest.SETTINGS.icon, null) }, label = { Text(stringResource(Dest.SETTINGS.label), maxLines = 1) },
                    )
                    Spacer(Modifier.height(12.dp))
                }
                VerticalDivider()
                Box(Modifier.weight(1f)) { page(dest) }
            }
            Layout.DRAWER -> Row(Modifier.fillMaxSize()) {
                PermanentDrawerSheet(Modifier.width(248.dp)) {
                    Column(Modifier.fillMaxHeight().padding(horizontal = 12.dp)) {
                        Row(Modifier.padding(horizontal = 8.dp, vertical = 20.dp), verticalAlignment = Alignment.CenterVertically) {
                            Icon(painterResource(R.drawable.ic_logo), null, modifier = Modifier.size(28.dp), tint = androidx.compose.ui.graphics.Color.Unspecified)
                            Text(stringResource(R.string.app_name), style = MaterialTheme.typography.titleMedium, modifier = Modifier.padding(start = 10.dp))
                        }
                        Column(Modifier.weight(1f).verticalScroll(rememberScrollState())) {
                            listOf(Dest.FILES, Dest.TRANSFERS, Dest.TRASH).forEach { d ->
                                NavigationDrawerItem(
                                    label = { Text(stringResource(d.label)) },
                                    icon = { Icon(d.icon, null) },
                                    badge = { if (d == Dest.TRANSFERS && active > 0) Text(active.toString()) },
                                    selected = d == dest, onClick = { dest = d },
                                )
                            }
                        }
                        HorizontalDivider(Modifier.padding(vertical = 8.dp))
                        NavigationDrawerItem(
                            label = { Text(stringResource(Dest.SETTINGS.label)) },
                            icon = { Icon(Dest.SETTINGS.icon, null) },
                            selected = dest == Dest.SETTINGS, onClick = { dest = Dest.SETTINGS },
                            modifier = Modifier.padding(bottom = 12.dp),
                        )
                    }
                }
                VerticalDivider()
                Box(Modifier.weight(1f)) { page(dest) }
            }
        }
        SnackbarHost(snackbar, Modifier.align(Alignment.BottomCenter).padding(bottom = if (layout == Layout.BOTTOM) 88.dp else 16.dp))
    }
}

private enum class Layout { BOTTOM, RAIL, DRAWER }
