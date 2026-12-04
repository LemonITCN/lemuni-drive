package cn.lemonit.lemunidrive.ui

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.clickable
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
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.ArrowBack
import androidx.compose.material.icons.outlined.Dns
import androidx.compose.material.icons.outlined.Folder
import androidx.compose.material.icons.outlined.Info
import androidx.compose.material.icons.outlined.Key
import androidx.compose.material.icons.outlined.MoreHoriz
import androidx.compose.material.icons.outlined.Public
import androidx.compose.material.icons.outlined.Settings
import androidx.compose.material.icons.outlined.Storage
import androidx.compose.material.icons.outlined.SwapVert
import androidx.compose.material.icons.outlined.DeleteOutline
import androidx.compose.material3.Badge
import androidx.compose.material3.BadgedBox
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.ListItem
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
import androidx.compose.material3.TopAppBar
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
import cn.lemonit.lemunidrive.ui.about.AboutScreen
import cn.lemonit.lemunidrive.ui.common.ErrorState
import cn.lemonit.lemunidrive.ui.common.Toasts
import cn.lemonit.lemunidrive.ui.files.FilesScreen
import cn.lemonit.lemunidrive.ui.remotes.RemotesScreen
import cn.lemonit.lemunidrive.ui.server.ServerScreen
import cn.lemonit.lemunidrive.ui.settings.SettingsScreen
import cn.lemonit.lemunidrive.ui.storages.StoragesScreen
import cn.lemonit.lemunidrive.ui.tokens.TokensScreen
import cn.lemonit.lemunidrive.ui.transfers.TransfersScreen
import cn.lemonit.lemunidrive.ui.trash.TrashScreen

/** 页面（与 Web 的导航一一对应，手机上省去挂载、定时任务与账号管理）。 */
enum class Dest(val label: Int, val icon: ImageVector) {
    FILES(R.string.nav_files, Icons.Outlined.Folder),
    TRANSFERS(R.string.nav_transfers, Icons.Outlined.SwapVert),
    TRASH(R.string.nav_trash, Icons.Outlined.DeleteOutline),
    STORAGES(R.string.nav_storages, Icons.Outlined.Storage),
    REMOTES(R.string.nav_remotes, Icons.Outlined.Dns),
    TOKENS(R.string.nav_tokens, Icons.Outlined.Key),
    SERVER(R.string.nav_server, Icons.Outlined.Public),
    SETTINGS(R.string.nav_settings, Icons.Outlined.Settings),
    ABOUT(R.string.nav_about, Icons.Outlined.Info),
}

private val compactTabs = listOf(Dest.FILES, Dest.TRANSFERS, Dest.STORAGES)
private val moreItems = listOf(Dest.TRASH, Dest.REMOTES, Dest.TOKENS, Dest.SERVER, Dest.SETTINGS, Dest.ABOUT)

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

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun Shell(size: WindowSizeClass, snackbar: SnackbarHostState, openRequest: Dest?, onOpenHandled: () -> Unit) {
    var dest by rememberSaveable { mutableStateOf(Dest.FILES) }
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
    fun page(d: Dest, nav: (@Composable () -> Unit)?) {
        when (d) {
            Dest.FILES -> FilesScreen(twoPane = width == WindowWidthSizeClass.Expanded, onOpenStorages = { dest = Dest.STORAGES }, navigationIcon = nav)
            Dest.TRANSFERS -> TransfersScreen(nav)
            Dest.TRASH -> TrashScreen(nav)
            Dest.STORAGES -> StoragesScreen(nav)
            Dest.REMOTES -> RemotesScreen(nav)
            Dest.TOKENS -> TokensScreen(nav)
            Dest.SERVER -> ServerScreen(nav)
            Dest.SETTINGS -> SettingsScreen(nav)
            Dest.ABOUT -> AboutScreen(nav)
        }
    }

    @Composable
    fun badgeIcon(d: Dest) {
        if (d == Dest.TRANSFERS && active > 0) BadgedBox(badge = { Badge { Text(active.toString()) } }) { Icon(d.icon, null) }
        else Icon(d.icon, null)
    }

    Box(Modifier.fillMaxSize()) {
        when (layout) {
            Layout.BOTTOM -> {
                var inMore by rememberSaveable { mutableStateOf(false) }
                val tab = if (dest in compactTabs) dest else null
                BackHandler(enabled = dest != Dest.FILES || inMore) {
                    when {
                        inMore -> inMore = false
                        dest in moreItems -> inMore = true
                        else -> dest = Dest.FILES
                    }
                }
                Scaffold(
                    contentWindowInsets = WindowInsets(0),
                    bottomBar = {
                        NavigationBar {
                            compactTabs.forEach { d ->
                                NavigationBarItem(
                                    selected = !inMore && tab == d, onClick = { inMore = false; dest = d },
                                    icon = { badgeIcon(d) }, label = { Text(stringResource(d.label)) },
                                )
                            }
                            NavigationBarItem(
                                selected = inMore || dest in moreItems, onClick = { inMore = true },
                                icon = { Icon(Icons.Outlined.MoreHoriz, null) }, label = { Text(stringResource(R.string.nav_more)) },
                            )
                        }
                    },
                ) { pad ->
                    Box(Modifier.padding(pad).fillMaxSize()) {
                        if (inMore) MoreScreen { d -> inMore = false; dest = d }
                        else if (dest in moreItems) page(dest) {
                            IconButton(onClick = { inMore = true }) { Icon(Icons.AutoMirrored.Outlined.ArrowBack, stringResource(R.string.common_back)) }
                        }
                        else page(dest, null)
                    }
                }
            }
            Layout.RAIL -> {
                BackHandler(enabled = dest != Dest.FILES) { dest = Dest.FILES }
                Row(Modifier.fillMaxSize()) {
                    NavigationRail(Modifier.fillMaxHeight()) {
                        Column(Modifier.verticalScroll(rememberScrollState()), horizontalAlignment = Alignment.CenterHorizontally) {
                            Spacer(Modifier.height(8.dp))
                            Dest.entries.forEach { d ->
                                NavigationRailItem(
                                    selected = dest == d, onClick = { dest = d },
                                    icon = { badgeIcon(d) }, label = { Text(stringResource(d.label), maxLines = 1) },
                                )
                            }
                        }
                    }
                    VerticalDivider()
                    Box(Modifier.weight(1f)) { page(dest, null) }
                }
            }
            Layout.DRAWER -> {
                BackHandler(enabled = dest != Dest.FILES) { dest = Dest.FILES }
                Row(Modifier.fillMaxSize()) {
                    PermanentDrawerSheet(Modifier.width(248.dp)) {
                        Column(Modifier.verticalScroll(rememberScrollState()).padding(horizontal = 12.dp)) {
                            Row(Modifier.padding(horizontal = 8.dp, vertical = 20.dp), verticalAlignment = Alignment.CenterVertically) {
                                Icon(painterResource(R.drawable.ic_logo), null, modifier = Modifier.size(28.dp), tint = androidx.compose.ui.graphics.Color.Unspecified)
                                Text(stringResource(R.string.app_name), style = MaterialTheme.typography.titleMedium, modifier = Modifier.padding(start = 10.dp))
                            }
                            DrawerGroup(stringResource(R.string.side_files), listOf(Dest.FILES, Dest.TRANSFERS, Dest.TRASH), dest, active) { dest = it }
                            DrawerGroup(stringResource(R.string.side_storage), listOf(Dest.STORAGES, Dest.REMOTES), dest, active) { dest = it }
                            DrawerGroup(stringResource(R.string.side_admin), listOf(Dest.TOKENS, Dest.SERVER, Dest.SETTINGS, Dest.ABOUT), dest, active) { dest = it }
                        }
                    }
                    VerticalDivider()
                    Box(Modifier.weight(1f)) { page(dest, null) }
                }
            }
        }
        SnackbarHost(snackbar, Modifier.align(Alignment.BottomCenter).padding(bottom = if (layout == Layout.BOTTOM) 88.dp else 16.dp))
    }
}

private enum class Layout { BOTTOM, RAIL, DRAWER }

@Composable
private fun DrawerGroup(title: String, items: List<Dest>, current: Dest, active: Int, onPick: (Dest) -> Unit) {
    Text(title, style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(start = 16.dp, top = 12.dp, bottom = 4.dp))
    items.forEach { d ->
        NavigationDrawerItem(
            label = { Text(stringResource(d.label)) },
            icon = { Icon(d.icon, null) },
            badge = { if (d == Dest.TRANSFERS && active > 0) Text(active.toString()) },
            selected = d == current, onClick = { onPick(d) },
        )
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun MoreScreen(onPick: (Dest) -> Unit) {
    Scaffold(topBar = { TopAppBar(title = { Text(stringResource(R.string.nav_more)) }) }) { pad ->
        LazyColumn(Modifier.padding(pad).fillMaxSize()) {
            items(moreItems) { d ->
                ListItem(
                    modifier = Modifier.clickable { onPick(d) },
                    leadingContent = { Icon(d.icon, null, tint = MaterialTheme.colorScheme.primary) },
                    headlineContent = { Text(stringResource(d.label)) },
                )
                if (d == Dest.REMOTES || d == Dest.SERVER) HorizontalDivider()
            }
        }
    }
}
