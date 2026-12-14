package cn.lemonit.lemunidrive.ui

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.DeleteOutline
import androidx.compose.material.icons.outlined.Folder
import androidx.compose.material.icons.outlined.Menu
import androidx.compose.material.icons.outlined.Settings
import androidx.compose.material.icons.outlined.Share
import androidx.compose.material.icons.outlined.SwapVert
import androidx.compose.material3.Badge
import androidx.compose.material3.BadgedBox
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.DrawerValue
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalDrawerSheet
import androidx.compose.material3.ModalNavigationDrawer
import androidx.compose.material3.Scaffold
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.Text
import androidx.compose.material3.VerticalDivider
import androidx.compose.material3.rememberDrawerState
import androidx.compose.material3.windowsizeclass.WindowHeightSizeClass
import androidx.compose.material3.windowsizeclass.WindowSizeClass
import androidx.compose.material3.windowsizeclass.WindowWidthSizeClass
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.unit.dp
import androidx.lifecycle.viewmodel.compose.viewModel
import cn.lemonit.lemunidrive.R
import cn.lemonit.lemunidrive.core.Kernel
import cn.lemonit.lemunidrive.core.KernelState
import cn.lemonit.lemunidrive.transfer.TasksRepo
import cn.lemonit.lemunidrive.transfer.TransferManager
import cn.lemonit.lemunidrive.ui.common.ErrorState
import cn.lemonit.lemunidrive.ui.common.Toasts
import cn.lemonit.lemunidrive.ui.files.FilesScreen
import cn.lemonit.lemunidrive.ui.files.SPLIT_MIN_WIDTH
import cn.lemonit.lemunidrive.ui.files.FilesViewModel
import cn.lemonit.lemunidrive.ui.files.PrefsStore
import cn.lemonit.lemunidrive.ui.files.Workspace
import cn.lemonit.lemunidrive.ui.shares.KernelMySharesSource
import cn.lemonit.lemunidrive.ui.shares.KernelShareSource
import cn.lemonit.lemunidrive.ui.shares.MySharesScreen
import cn.lemonit.lemunidrive.ui.shares.MySharesSource
import cn.lemonit.lemunidrive.ui.shares.ShareBrowser
import cn.lemonit.lemunidrive.ui.shares.ShareLinkInbox
import cn.lemonit.lemunidrive.ui.shares.ShareSaveDialogFrame
import cn.lemonit.lemunidrive.ui.shares.ShareSavePage
import cn.lemonit.lemunidrive.ui.shares.ShareSource
import cn.lemonit.lemunidrive.logic.ShareText
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.input.key.KeyEventType
import androidx.compose.ui.input.key.isCtrlPressed
import androidx.compose.ui.input.key.isMetaPressed
import androidx.compose.ui.input.key.isShiftPressed
import androidx.compose.ui.input.key.key
import androidx.compose.ui.input.key.onPreviewKeyEvent
import androidx.compose.ui.input.key.type
import cn.lemonit.lemunidrive.ui.settings.SettingsHub
import cn.lemonit.lemunidrive.ui.settings.SettingsPage
import cn.lemonit.lemunidrive.ui.storages.StorageRequests
import cn.lemonit.lemunidrive.ui.theme.Lemuni
import cn.lemonit.lemunidrive.ui.transfers.TransfersScreen
import cn.lemonit.lemunidrive.ui.trash.TrashScreen
import kotlinx.coroutines.launch

/**
 * 主界面的页：文件（侧栏里的存储）、传输、回收站、设置（docs/desktop.md §6.1：「管」的功能都收进设置）。
 */
enum class Dest(val label: Int, val icon: ImageVector) {
    FILES(R.string.nav_files, Icons.Outlined.Folder),
    TRANSFERS(R.string.nav_transfers, Icons.Outlined.SwapVert),
    TRASH(R.string.nav_trash, Icons.Outlined.DeleteOutline),
    SHARES(R.string.nav_my_shares, Icons.Outlined.Share),
    SETTINGS(R.string.nav_settings, Icons.Outlined.Settings),
}

@Composable
fun LemuniApp(size: WindowSizeClass, openRequest: Dest?, onOpenHandled: () -> Unit) {
    val kernel by Kernel.state.collectAsState()
    val snackbar = remember { SnackbarHostState() }
    LaunchedEffect(Unit) { Toasts.flow.collect { snackbar.showSnackbar(it) } }
    val ctx = LocalContext.current

    when (val k = kernel) {
        KernelState.Starting -> Box(Modifier.fillMaxSize().background(Lemuni.colors.win), contentAlignment = Alignment.Center) {
            Column(horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(16.dp)) {
                Icon(painterResource(R.drawable.ic_logo), null, modifier = Modifier.size(64.dp), tint = Color.Unspecified)
                CircularProgressIndicator()
                Text(stringResource(R.string.kernel_starting), color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
        }
        is KernelState.Failed -> Scaffold { pad ->
            Column(Modifier.padding(pad).fillMaxSize(), horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.Center) {
                ErrorState(stringResource(R.string.kernel_failed) + "\n" + k.message, { Kernel.retry(ctx) })
            }
        }
        is KernelState.Running -> {
            val vm: FilesViewModel = viewModel()
            val width = size.widthSizeClass
            val compactHeight = size.heightSizeClass == WindowHeightSizeClass.Compact
            // 手机（宽度紧凑或横屏高度紧凑）：侧栏收进抽屉；其余（折叠屏展开、平板）：常驻侧栏
            MainLayout(vm.ws, permanentSidebar = width != WindowWidthSizeClass.Compact && !compactHeight, snackbar, openRequest, onOpenHandled)
        }
    }
}

/**
 * 主布局：侧栏（常驻或抽屉）+ 主区。主区是文件页（一个或两个窗格）、传输、回收站或设置。
 * 与内核无关，截图自测直接用它。
 */
@Composable
fun MainLayout(
    ws: Workspace,
    permanentSidebar: Boolean,
    snackbar: SnackbarHostState = remember { SnackbarHostState() },
    openRequest: Dest? = null,
    onOpenHandled: () -> Unit = {},
    initialDest: Dest = Dest.FILES,
    drawerOpen: Boolean = false,
    shareSource: ShareSource = KernelShareSource,
    mySharesSource: MySharesSource = KernelMySharesSource,
) {
    var dest by rememberSaveable { mutableStateOf(initialDest) }
    var settingsPage by rememberSaveable { mutableStateOf<SettingsPage?>(null) }
    LaunchedEffect(openRequest) {
        if (openRequest != null) {
            dest = openRequest; onOpenHandled()
        }
    }
    // 从设置回到文件时刷新侧栏（可能刚添加或删除了存储）
    LaunchedEffect(dest) { if (dest == Dest.FILES && ws.storagesLoaded) ws.loadStorages() }
    val local by TransferManager.items.collectAsState()
    val tasks by TasksRepo.tasks.collectAsState()
    val active = local.count { it.active } + tasks.count { it.active }
    val drawer = rememberDrawerState(if (drawerOpen) DrawerValue.Open else DrawerValue.Closed)
    val scope = rememberCoroutineScope()

    // 「打开分享链接」（docs/spec.md §8.4）：菜单 / 快捷键 / 粘贴 / 系统分享进来的文字
    val ctx = LocalContext.current
    val shareStore = remember { PrefsStore(ctx, "shares") }
    var shareState by remember { mutableStateOf<ShareBrowser?>(null) }
    fun openShare(text: String) {
        shareState = ShareBrowser(scope, shareSource, shareStore, { ws.storages }, text, { ws.pane.path }).also { if (text.isNotBlank()) it.open() }
    }
    val shareReq = ShareLinkInbox.request
    LaunchedEffect(shareReq) {
        val r = shareReq ?: return@LaunchedEffect
        ShareLinkInbox.request = null
        if (!r.check) {
            openShare(r.text); return@LaunchedEffect
        }
        // 先只解析文本（不联网），识别到链接才打开
        val links = if (ShareText.mightContainLink(r.text)) runCatching { shareSource.parse(r.text) }.getOrDefault(emptyList()) else emptyList()
        if (links.isNotEmpty()) openShare(r.text) else Toasts.show(ctx.getString(R.string.shares_no_link_in_text))
    }
    fun closeShare() {
        shareState = null
    }

    BackHandler(enabled = dest != Dest.FILES) { dest = Dest.FILES }
    BackHandler(enabled = drawer.isOpen) { scope.launch { drawer.close() } }

    fun go(d: Dest) {
        if (d == Dest.SETTINGS && dest == Dest.SETTINGS) settingsPage = null
        dest = d
        scope.launch { drawer.close() }
    }

    val sidebar: @Composable (Modifier, androidx.compose.ui.unit.Dp) -> Unit = { mod, w ->
        Sidebar(
            ws, dest, active,
            onStorage = { name, other ->
                dest = Dest.FILES
                ws.openStorage(name, if (other && ws.split) 1 - ws.focused else ws.focused)
                scope.launch { drawer.close() }
            },
            onDest = { go(it) },
            onAddStorage = { settingsPage = SettingsPage.STORAGES; StorageRequests.add = true; go(Dest.SETTINGS) },
            modifier = mod, width = w,
        )
    }

    BoxWithConstraints(
        Modifier.fillMaxSize().onPreviewKeyEvent { ev ->
            // Ctrl+Shift+O（接键盘时；与桌面端 ⌘⇧O / Ctrl+Shift+O 一致）
            if (ev.type == KeyEventType.KeyDown && (ev.isCtrlPressed || ev.isMetaPressed) && ev.isShiftPressed && ev.key == Key.O) {
                ShareLinkInbox.openBlank(); true
            } else false
        },
    ) {
        val windowW = maxWidth
        // 平板 / 折叠屏可分屏；窗口不够宽（折叠屏展开）时分屏期间侧栏收进抽屉，把宽度让给两个窗格
        val canSplit = permanentSidebar && windowW >= SPLIT_MIN_WIDTH
        val showSidebar = permanentSidebar && !(dest == Dest.FILES && ws.split && windowW < 1000.dp)
        val menuButton: (@Composable () -> Unit)? = if (showSidebar) null else ({
            IconButton(onClick = { scope.launch { drawer.open() } }) {
                if (active > 0) BadgedBox(badge = { Badge { Text(active.toString()) } }) { Icon(Icons.Outlined.Menu, stringResource(R.string.common_menu)) }
                else Icon(Icons.Outlined.Menu, stringResource(R.string.common_menu))
            }
        })

        val content: @Composable () -> Unit = {
            when (dest) {
                Dest.FILES -> FilesScreen(
                    ws, sidePreview = showSidebar && !ws.split, canSplit = canSplit,
                    onOpenStorages = { settingsPage = SettingsPage.STORAGES; dest = Dest.SETTINGS },
                    onAddStorage = { settingsPage = SettingsPage.STORAGES; StorageRequests.add = true; dest = Dest.SETTINGS },
                    navigationIcon = menuButton,
                )
                Dest.TRANSFERS -> TransfersScreen(menuButton)
                Dest.TRASH -> TrashScreen(menuButton)
                Dest.SHARES -> MySharesScreen(menuButton, mySharesSource)
                Dest.SETTINGS -> SettingsHub(twoPane = permanentSidebar, page = settingsPage, navigationIcon = menuButton) { settingsPage = it }
            }
        }

        Box(Modifier.fillMaxSize().background(Lemuni.colors.win)) {
            if (showSidebar) {
                Row(Modifier.fillMaxSize().safeDrawingPadding()) {
                    sidebar(Modifier, 248.dp)
                    VerticalDivider(color = Lemuni.colors.line)
                    Box(Modifier.weight(1f)) { content() }
                }
            } else {
                ModalNavigationDrawer(
                    drawerState = drawer,
                    drawerContent = { ModalDrawerSheet(drawerContainerColor = Lemuni.colors.side, modifier = Modifier.width(280.dp)) { sidebar(Modifier.safeDrawingPadding(), 280.dp) } },
                ) {
                    Box(Modifier.fillMaxSize().safeDrawingPadding()) { content() }
                }
            }
            val share = shareState
            if (share != null) {
                val onAdd = {
                    closeShare()
                    settingsPage = SettingsPage.STORAGES; StorageRequests.add = true; go(Dest.SETTINGS)
                }
                val onSaved: (cn.lemonit.lemunidrive.core.Task) -> Unit = {
                    closeShare()
                    Toasts.show(ctx.getString(R.string.shares_started))
                    go(Dest.TRANSFERS)
                    scope.launch { runCatching { TasksRepo.refresh(); TasksRepo.pollWhileActive() } }
                }
                if (permanentSidebar) {
                    ShareSaveDialogFrame(onDismiss = { closeShare() }) { m -> ShareSavePage(share, { closeShare() }, onAdd, onSaved, m) }
                } else {
                    // 手机：全屏页面
                    BackHandler { if (share.picking) share.cancelPick() else closeShare() }
                    androidx.compose.material3.Surface(Modifier.fillMaxSize(), color = Lemuni.colors.win) {
                        ShareSavePage(share, { closeShare() }, onAdd, onSaved, Modifier.fillMaxSize().safeDrawingPadding())
                    }
                }
            }
            SnackbarHost(snackbar, Modifier.align(Alignment.BottomCenter).padding(bottom = 88.dp))
        }
    }
}
