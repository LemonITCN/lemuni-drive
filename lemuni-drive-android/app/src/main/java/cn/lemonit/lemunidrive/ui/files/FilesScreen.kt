package cn.lemonit.lemunidrive.ui.files

import android.Manifest
import android.content.ActivityNotFoundException
import android.content.pm.PackageManager
import android.os.Build
import androidx.activity.compose.BackHandler
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.grid.GridCells
import androidx.compose.foundation.lazy.grid.LazyVerticalGrid
import androidx.compose.foundation.lazy.grid.items
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.ArrowBack
import androidx.compose.material.icons.automirrored.outlined.DriveFileMove
import androidx.compose.material.icons.automirrored.outlined.Sort
import androidx.compose.material.icons.automirrored.outlined.ViewList
import androidx.compose.material.icons.outlined.Add
import androidx.compose.material.icons.outlined.CheckCircle
import androidx.compose.material.icons.outlined.ChevronRight
import androidx.compose.material.icons.outlined.Close
import androidx.compose.material.icons.outlined.ContentCopy
import androidx.compose.material.icons.outlined.CreateNewFolder
import androidx.compose.material.icons.outlined.Delete
import androidx.compose.material.icons.outlined.Download
import androidx.compose.material.icons.outlined.Edit
import androidx.compose.material.icons.outlined.FolderOpen
import androidx.compose.material.icons.outlined.GridView
import androidx.compose.material.icons.outlined.MoreVert
import androidx.compose.material.icons.outlined.RadioButtonUnchecked
import androidx.compose.material.icons.outlined.Refresh
import androidx.compose.material.icons.outlined.Search
import androidx.compose.material.icons.outlined.SelectAll
import androidx.compose.material.icons.outlined.Share
import androidx.compose.material.icons.outlined.Storage
import androidx.compose.material.icons.outlined.Upload
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FloatingActionButton
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.ListItem
import androidx.compose.material3.ListItemDefaults
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TextField
import androidx.compose.material3.TextFieldDefaults
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.TopAppBarDefaults
import androidx.compose.material3.VerticalDivider
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import androidx.core.content.ContextCompat
import androidx.lifecycle.viewmodel.compose.viewModel
import cn.lemonit.lemunidrive.R
import cn.lemonit.lemunidrive.core.Entry
import cn.lemonit.lemunidrive.core.list
import cn.lemonit.lemunidrive.core.mkdir
import cn.lemonit.lemunidrive.ui.common.io
import cn.lemonit.lemunidrive.logic.Format
import cn.lemonit.lemunidrive.logic.Paths
import cn.lemonit.lemunidrive.logic.SortKey
import cn.lemonit.lemunidrive.logic.SortOrder
import cn.lemonit.lemunidrive.transfer.FileCache
import cn.lemonit.lemunidrive.transfer.TransferManager
import cn.lemonit.lemunidrive.ui.common.Chip
import cn.lemonit.lemunidrive.ui.common.ConfirmDialog
import cn.lemonit.lemunidrive.ui.common.EmptyState
import cn.lemonit.lemunidrive.ui.common.ErrorState
import cn.lemonit.lemunidrive.ui.common.Loading
import cn.lemonit.lemunidrive.ui.common.TextInputDialog
import cn.lemonit.lemunidrive.ui.common.Toasts
import cn.lemonit.lemunidrive.ui.common.act
import cn.lemonit.lemunidrive.ui.common.errorText
import cn.lemonit.lemunidrive.ui.theme.StatusColors
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.util.Locale

/**
 * 文件页：面包屑、列表 / 网格、排序、多选、上传（系统文件选择器）、下载、预览、分享、新建文件夹、改名、
 * 复制 / 移动（跨存储自动转为传输任务）、删除进回收站、搜索。宽屏时右侧显示预览窗格。
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun FilesScreen(
    twoPane: Boolean,
    onOpenStorages: () -> Unit,
    navigationIcon: (@Composable () -> Unit)? = null,
    vm: FilesViewModel = viewModel(),
) {
    val ctx = LocalContext.current
    val scope = rememberCoroutineScope()
    LaunchedEffect(Unit) { if (vm.raw.isEmpty()) vm.reload() }
    BackHandler(enabled = vm.preview != null || vm.selecting || vm.searchQuery != null || !Paths.isRoot(vm.path)) {
        if (vm.preview != null) vm.preview = null else vm.up()
    }

    var dialog by remember { mutableStateOf<FileDialog?>(null) }
    var sharing by remember { mutableStateOf<ShareProgress?>(null) }
    var searchOpen by rememberSaveable { mutableStateOf(false) }

    // 上传：系统文件选择器（可多选）
    val notifyPerm = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) {}
    fun askNotify() {
        if (Build.VERSION.SDK_INT >= 33 && ContextCompat.checkSelfPermission(ctx, Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) {
            notifyPerm.launch(Manifest.permission.POST_NOTIFICATIONS)
        }
    }
    val picker = rememberLauncherForActivityResult(ActivityResultContracts.OpenMultipleDocuments()) { uris ->
        if (uris.isNotEmpty()) {
            TransferManager.enqueueUploads(uris, vm.path)
            Toasts.show(ctx.getString(R.string.files_upload_queued, uris.size))
        }
    }
    var pendingDownload by remember { mutableStateOf<List<Entry>>(emptyList()) }
    val storagePerm = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { ok ->
        if (ok && pendingDownload.isNotEmpty()) {
            TransferManager.enqueueDownloads(pendingDownload)
            Toasts.show(ctx.getString(R.string.files_download_queued, pendingDownload.size))
        }
        pendingDownload = emptyList()
    }
    fun download(list: List<Entry>) {
        val files = list.filter { !it.isDir }
        if (files.isEmpty()) {
            Toasts.show(ctx.getString(R.string.files_download_dirs_unsupported)); return
        }
        askNotify()
        if (Build.VERSION.SDK_INT <= 28 &&
            ContextCompat.checkSelfPermission(ctx, Manifest.permission.WRITE_EXTERNAL_STORAGE) != PackageManager.PERMISSION_GRANTED
        ) {
            pendingDownload = files
            storagePerm.launch(Manifest.permission.WRITE_EXTERNAL_STORAGE)
            return
        }
        TransferManager.enqueueDownloads(files)
        Toasts.show(ctx.getString(R.string.files_download_queued, files.size))
        vm.selected.clear()
    }
    var shareJob by remember { mutableStateOf<Job?>(null) }
    fun share(list: List<Entry>, openWith: Boolean = false) {
        val files = list.filter { !it.isDir }
        if (files.isEmpty()) return
        val total = files.sumOf { maxOf(it.size, 0) }
        sharing = ShareProgress(total, 0)
        shareJob = scope.launch {
            try {
                var base = 0L
                val got = files.map { e ->
                    val f = withContext(Dispatchers.IO) { FileCache.fetch(ctx, e, progress = { b -> sharing = ShareProgress(total, base + b) }) }
                    base += maxOf(e.size, 0)
                    f to e
                }
                sharing = null
                val intent = if (openWith && got.size == 1) FileCache.viewIntent(ctx, got[0].first, got[0].second) else FileCache.shareIntent(ctx, got)
                try {
                    ctx.startActivity(intent)
                } catch (_: ActivityNotFoundException) {
                    Toasts.show(ctx.getString(R.string.files_no_app))
                }
            } catch (e: kotlinx.coroutines.CancellationException) {
                sharing = null
            } catch (e: Throwable) {
                sharing = null
                Toasts.show(errorText(e))
            }
        }
    }

    val content: @Composable (Modifier) -> Unit = { mod ->
        Scaffold(
            modifier = mod,
            topBar = {
                when {
                    vm.selecting -> SelectionBar(vm, onDownload = { download(vm.selectedEntries()) }, onShare = { share(vm.selectedEntries()) },
                        onCopy = { dialog = FileDialog.Transfer(false, vm.selected.toList()) }, onMove = { dialog = FileDialog.Transfer(true, vm.selected.toList()) },
                        onDelete = { dialog = FileDialog.Delete(vm.selected.toList()) })
                    searchOpen -> SearchBar(vm, onClose = { searchOpen = false; vm.clearSearch() })
                    else -> TopAppBar(
                        title = {
                            Text(
                                if (Paths.isRoot(vm.path)) stringResource(R.string.nav_files) else Paths.name(vm.path),
                                maxLines = 1, overflow = TextOverflow.Ellipsis,
                            )
                        },
                        navigationIcon = {
                            if (!Paths.isRoot(vm.path)) IconButton(onClick = { vm.up() }) { Icon(Icons.AutoMirrored.Outlined.ArrowBack, stringResource(R.string.common_back)) }
                            else navigationIcon?.invoke()
                        },
                        actions = {
                            IconButton(onClick = { searchOpen = true }) { Icon(Icons.Outlined.Search, stringResource(R.string.files_search)) }
                            IconButton(onClick = { vm.changeGrid(!vm.grid) }) {
                                Icon(if (vm.grid) Icons.AutoMirrored.Outlined.ViewList else Icons.Outlined.GridView, stringResource(if (vm.grid) R.string.files_view_list else R.string.files_view_grid))
                            }
                            SortMenu(vm.sort) { vm.changeSort(it) }
                            OverflowMenu(
                                listOfNotNull(
                                    if (!Paths.isRoot(vm.path)) MenuAction(stringResource(R.string.files_new_folder), Icons.Outlined.CreateNewFolder) { dialog = FileDialog.NewFolder } else null,
                                    MenuAction(stringResource(R.string.common_refresh), Icons.Outlined.Refresh) { vm.reload(refresh = true) },
                                    if (!Paths.isRoot(vm.path)) MenuAction(stringResource(R.string.files_select), Icons.Outlined.SelectAll) { vm.selectAll() } else null,
                                ),
                            )
                        },
                    )
                }
            },
            floatingActionButton = {
                if (!Paths.isRoot(vm.path) && !vm.selecting && vm.searchQuery == null) {
                    FloatingActionButton(onClick = { askNotify(); picker.launch(arrayOf("*/*")) }) { Icon(Icons.Outlined.Upload, stringResource(R.string.files_upload)) }
                }
            },
        ) { pad ->
            Column(Modifier.padding(pad).fillMaxSize()) {
                if (!Paths.isRoot(vm.path) && vm.searchQuery == null) Breadcrumb(vm.path) { vm.open(it) }
                if (vm.searchQuery != null) {
                    Text(
                        stringResource(R.string.files_search_results, vm.searchQuery!!, Paths.name(vm.path).ifEmpty { "/" }),
                        style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant,
                        modifier = Modifier.padding(horizontal = 16.dp, vertical = 6.dp),
                    )
                }
                PullToRefreshBox(isRefreshing = vm.loading && vm.raw.isNotEmpty(), onRefresh = { vm.reload(refresh = true) }, modifier = Modifier.weight(1f)) {
                    val items = vm.items
                    when {
                        vm.loading && items.isEmpty() -> Loading()
                        vm.error != null && items.isEmpty() -> ErrorState(vm.error!!, { vm.reload() })
                        items.isEmpty() && Paths.isRoot(vm.path) -> EmptyState(Icons.Outlined.Storage, stringResource(R.string.files_no_storage)) {
                            OutlinedButton(onClick = onOpenStorages) { Text(stringResource(R.string.storages_add)) }
                        }
                        items.isEmpty() -> EmptyState(Icons.Outlined.FolderOpen, stringResource(if (vm.searchQuery != null) R.string.files_search_empty else R.string.files_empty))
                        vm.grid && !Paths.isRoot(vm.path) -> FileGrid(vm, items, onOpen = { open(vm, it, onOpenStorages) }, onMenu = { dialog = FileDialog.Menu(it) })
                        else -> FileList(vm, items, onOpen = { open(vm, it, onOpenStorages) }, onMenu = { dialog = FileDialog.Menu(it) })
                    }
                }
                vm.quota?.takeIf { it.total > 0 }?.let { q ->
                    HorizontalDivider()
                    Row(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 6.dp), verticalAlignment = Alignment.CenterVertically) {
                        LinearProgressIndicator(progress = { Format.fraction(q.used, q.total) }, modifier = Modifier.weight(1f))
                        Text(
                            stringResource(R.string.files_quota, Format.size(q.used), Format.size(q.total)),
                            style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                            modifier = Modifier.padding(start = 12.dp),
                        )
                    }
                }
            }
        }
    }

    val previewPane: @Composable (Entry, Modifier) -> Unit = { e, mod ->
        PreviewPane(
            e, onClose = { vm.preview = null }, onDownload = { download(listOf(e)) }, onShare = { share(listOf(e)) },
            onOpenWith = { share(listOf(e), openWith = true) }, modifier = mod,
        )
    }

    val p = vm.preview
    if (twoPane) {
        Row(Modifier.fillMaxSize()) {
            content(Modifier.weight(1f))
            if (p != null) {
                VerticalDivider()
                previewPane(p, Modifier.weight(1.2f).fillMaxHeight())
            }
        }
    } else {
        content(Modifier)
        if (p != null) {
            Dialog(onDismissRequest = { vm.preview = null }, properties = DialogProperties(usePlatformDefaultWidth = false)) {
                previewPane(p, Modifier.fillMaxSize())
            }
        }
    }

    // ---- 对话框 ----
    when (val d = dialog) {
        null -> {}
        FileDialog.NewFolder -> TextInputDialog(
            stringResource(R.string.files_new_folder), stringResource(R.string.files_name), confirm = stringResource(R.string.common_create),
            validate = { Paths.validName(it) }, onDismiss = { dialog = null },
        ) { name -> scope.act { vm.mkdir(name) } }
        is FileDialog.Rename -> TextInputDialog(
            stringResource(R.string.files_rename), stringResource(R.string.files_name), initial = d.entry.name, confirm = stringResource(R.string.common_save),
            validate = { Paths.validName(it) && it != d.entry.name }, onDismiss = { dialog = null },
        ) { name -> scope.act { vm.rename(d.entry, name) } }
        is FileDialog.Delete -> ConfirmDialog(
            stringResource(R.string.files_delete_title, d.paths.size),
            stringResource(R.string.files_delete_text), stringResource(R.string.common_delete), danger = true, onDismiss = { dialog = null },
        ) { scope.act(ok = ctx.getString(R.string.files_deleted)) { vm.delete(d.paths) } }
        is FileDialog.Transfer -> FolderPickerDialog(
            title = stringResource(if (d.move) R.string.files_move_to else R.string.files_copy_to),
            start = vm.path, onDismiss = { dialog = null },
        ) { dst ->
            dialog = null
            scope.act {
                val n = vm.transfer(d.move, d.paths, dst)
                Toasts.show(if (n > 0) ctx.getString(R.string.files_transfer_tasks, n) else ctx.getString(if (d.move) R.string.files_moved else R.string.files_copied))
            }
        }
        is FileDialog.Menu -> ItemMenuSheet(
            d.entry, onDismiss = { dialog = null },
            onOpen = { dialog = null; open(vm, d.entry, onOpenStorages) },
            onDownload = { dialog = null; download(listOf(d.entry)) },
            onShare = { dialog = null; share(listOf(d.entry)) },
            onRename = { dialog = FileDialog.Rename(d.entry) },
            onCopy = { dialog = FileDialog.Transfer(false, listOf(d.entry.path)) },
            onMove = { dialog = FileDialog.Transfer(true, listOf(d.entry.path)) },
            onDelete = { dialog = FileDialog.Delete(listOf(d.entry.path)) },
        )
    }
    sharing?.let { s ->
        AlertDialog(
            onDismissRequest = {},
            title = { Text(stringResource(R.string.files_preparing)) },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    LinearProgressIndicator(progress = { Format.fraction(s.done, s.total) }, modifier = Modifier.fillMaxWidth())
                    Text("${Format.size(s.done)} / ${Format.size(s.total)}", style = MaterialTheme.typography.bodySmall)
                }
            },
            confirmButton = { TextButton(onClick = { shareJob?.cancel(); sharing = null }) { Text(stringResource(R.string.common_cancel)) } },
        )
    }
}

private data class ShareProgress(val total: Long, val done: Long)

private sealed interface FileDialog {
    data object NewFolder : FileDialog
    data class Rename(val entry: Entry) : FileDialog
    data class Delete(val paths: List<String>) : FileDialog
    data class Transfer(val move: Boolean, val paths: List<String>) : FileDialog
    data class Menu(val entry: Entry) : FileDialog
}

private fun open(vm: FilesViewModel, e: Entry, onOpenStorages: () -> Unit) {
    when {
        vm.selecting -> vm.toggle(e)
        e.isStorage && e.needsLogin -> onOpenStorages()
        e.isDir -> vm.open(e.path)
        else -> vm.preview = e
    }
}

@Composable
private fun Breadcrumb(path: String, onOpen: (String) -> Unit) {
    val crumbs = Paths.crumbs(path)
    val scroll = rememberScrollState()
    LaunchedEffect(path) { scroll.scrollTo(scroll.maxValue) }
    Row(
        Modifier.fillMaxWidth().horizontalScroll(scroll).padding(horizontal = 8.dp, vertical = 2.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        crumbs.forEachIndexed { i, (p, name) ->
            if (i > 0) Icon(Icons.Outlined.ChevronRight, null, modifier = Modifier.size(16.dp), tint = MaterialTheme.colorScheme.outline)
            val last = i == crumbs.size - 1
            TextButton(onClick = { onOpen(p) }, enabled = !last) {
                Text(
                    if (i == 0) stringResource(R.string.nav_files) else name,
                    style = MaterialTheme.typography.labelLarge,
                    fontWeight = if (last) FontWeight.SemiBold else FontWeight.Normal,
                    color = if (last) MaterialTheme.colorScheme.onSurface else MaterialTheme.colorScheme.primary,
                    maxLines = 1,
                )
            }
        }
    }
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun FileList(vm: FilesViewModel, items: List<Entry>, onOpen: (Entry) -> Unit, onMenu: (Entry) -> Unit) {
    LazyColumn(Modifier.fillMaxSize()) {
        items(items, key = { it.path }) { e ->
            val sel = e.path in vm.selected
            ListItem(
                modifier = Modifier.combinedClickable(onClick = { onOpen(e) }, onLongClick = { vm.toggle(e) }),
                colors = ListItemDefaults.colors(containerColor = if (sel) MaterialTheme.colorScheme.primaryContainer else MaterialTheme.colorScheme.surface),
                leadingContent = {
                    if (vm.selecting && !e.isStorage) {
                        Icon(if (sel) Icons.Outlined.CheckCircle else Icons.Outlined.RadioButtonUnchecked, null, tint = MaterialTheme.colorScheme.primary)
                    } else {
                        Icon(fileIcon(e), null, tint = if (e.isDir) MaterialTheme.colorScheme.primary else MaterialTheme.colorScheme.onSurfaceVariant)
                    }
                },
                headlineContent = { Text(e.name, maxLines = 1, overflow = TextOverflow.Ellipsis) },
                supportingContent = { EntrySubtitle(e) },
                trailingContent = if (e.isStorage || vm.selecting) null else ({
                    IconButton(onClick = { onMenu(e) }) { Icon(Icons.Outlined.MoreVert, stringResource(R.string.common_more)) }
                }),
            )
        }
        if (vm.next != null) item {
            LaunchedEffect(vm.next) { vm.loadMore() }
            Box(Modifier.fillMaxWidth().padding(16.dp), contentAlignment = Alignment.Center) { CircularProgressIndicator(Modifier.size(24.dp)) }
        }
    }
}

@Composable
private fun EntrySubtitle(e: Entry) {
    if (e.isStorage) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            Text(if (e.kind == "remote") stringResource(R.string.files_remote_server) else e.driver, style = MaterialTheme.typography.bodySmall)
            when {
                e.needsLogin -> Chip(stringResource(R.string.storages_needs_login), MaterialTheme.colorScheme.error)
                e.status.isNotEmpty() && e.status != "ok" -> Chip(e.status, StatusColors.warning)
            }
        }
        return
    }
    val parts = buildList {
        if (!e.isDir) add(Format.size(e.size))
        if (e.modTime != null) add(Format.time(e.modTime, Locale.getDefault()))
    }
    if (parts.isNotEmpty()) Text(parts.joinToString("  ·  "), style = MaterialTheme.typography.bodySmall)
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun FileGrid(vm: FilesViewModel, items: List<Entry>, onOpen: (Entry) -> Unit, onMenu: (Entry) -> Unit) {
    LazyVerticalGrid(
        GridCells.Adaptive(116.dp), Modifier.fillMaxSize(),
        contentPadding = androidx.compose.foundation.layout.PaddingValues(8.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp), horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        items(items, key = { it.path }) { e ->
            val sel = e.path in vm.selected
            Surface(
                shape = RoundedCornerShape(10.dp),
                color = if (sel) MaterialTheme.colorScheme.primaryContainer else MaterialTheme.colorScheme.surfaceContainerLow,
                modifier = Modifier.combinedClickable(onClick = { onOpen(e) }, onLongClick = { if (vm.selecting) vm.toggle(e) else onMenu(e) }),
            ) {
                Column(Modifier.padding(10.dp).fillMaxWidth(), horizontalAlignment = Alignment.CenterHorizontally) {
                    Box(Modifier.size(56.dp), contentAlignment = Alignment.Center) {
                        Icon(fileIcon(e), null, modifier = Modifier.size(44.dp), tint = if (e.isDir) MaterialTheme.colorScheme.primary else MaterialTheme.colorScheme.onSurfaceVariant)
                        if (vm.selecting) Icon(
                            if (sel) Icons.Outlined.CheckCircle else Icons.Outlined.RadioButtonUnchecked, null,
                            tint = MaterialTheme.colorScheme.primary, modifier = Modifier.align(Alignment.TopEnd).size(18.dp)
                                .background(MaterialTheme.colorScheme.surface, RoundedCornerShape(9.dp)),
                        )
                    }
                    Text(e.name, maxLines = 2, overflow = TextOverflow.Ellipsis, textAlign = TextAlign.Center, style = MaterialTheme.typography.bodySmall, modifier = Modifier.height(34.dp))
                    Text(if (e.isDir) " " else Format.size(e.size), style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
            }
        }
        if (vm.next != null) item {
            LaunchedEffect(vm.next) { vm.loadMore() }
            Box(Modifier.padding(16.dp), contentAlignment = Alignment.Center) { CircularProgressIndicator(Modifier.size(24.dp)) }
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun SelectionBar(vm: FilesViewModel, onDownload: () -> Unit, onShare: () -> Unit, onCopy: () -> Unit, onMove: () -> Unit, onDelete: () -> Unit) {
    TopAppBar(
        colors = TopAppBarDefaults.topAppBarColors(containerColor = MaterialTheme.colorScheme.secondaryContainer),
        navigationIcon = { IconButton(onClick = { vm.selected.clear() }) { Icon(Icons.Outlined.Close, stringResource(R.string.common_cancel)) } },
        title = { Text(stringResource(R.string.files_selected, vm.selected.size)) },
        actions = {
            IconButton(onClick = onDownload) { Icon(Icons.Outlined.Download, stringResource(R.string.files_download)) }
            IconButton(onClick = onShare) { Icon(Icons.Outlined.Share, stringResource(R.string.files_share)) }
            IconButton(onClick = onDelete) { Icon(Icons.Outlined.Delete, stringResource(R.string.common_delete)) }
            OverflowMenu(
                listOf(
                    MenuAction(stringResource(R.string.files_select_all), Icons.Outlined.SelectAll) { vm.selectAll() },
                    MenuAction(stringResource(R.string.files_copy_to), Icons.Outlined.ContentCopy, onCopy),
                    MenuAction(stringResource(R.string.files_move_to), Icons.AutoMirrored.Outlined.DriveFileMove, onMove),
                ),
            )
        },
    )
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun SearchBar(vm: FilesViewModel, onClose: () -> Unit) {
    var q by rememberSaveable { mutableStateOf(vm.searchQuery ?: "") }
    TopAppBar(
        navigationIcon = { IconButton(onClick = onClose) { Icon(Icons.AutoMirrored.Outlined.ArrowBack, stringResource(R.string.common_back)) } },
        title = {
            TextField(
                q, { q = it }, singleLine = true, modifier = Modifier.fillMaxWidth(),
                placeholder = { Text(stringResource(R.string.files_search_hint)) },
                keyboardOptions = KeyboardOptions(imeAction = ImeAction.Search),
                keyboardActions = KeyboardActions(onSearch = { vm.search(q) }),
                colors = TextFieldDefaults.colors(
                    focusedContainerColor = MaterialTheme.colorScheme.surface, unfocusedContainerColor = MaterialTheme.colorScheme.surface,
                ),
            )
        },
        actions = { IconButton(onClick = { vm.search(q) }) { Icon(Icons.Outlined.Search, stringResource(R.string.files_search)) } },
    )
}

data class MenuAction(val label: String, val icon: androidx.compose.ui.graphics.vector.ImageVector, val onClick: () -> Unit)

@Composable
fun OverflowMenu(actions: List<MenuAction>) {
    var open by remember { mutableStateOf(false) }
    Box {
        IconButton(onClick = { open = true }) { Icon(Icons.Outlined.MoreVert, stringResource(R.string.common_more)) }
        DropdownMenu(open, { open = false }) {
            actions.forEach { a ->
                DropdownMenuItem(text = { Text(a.label) }, leadingIcon = { Icon(a.icon, null) }, onClick = { open = false; a.onClick() })
            }
        }
    }
}

@Composable
private fun SortMenu(order: SortOrder, onChange: (SortOrder) -> Unit) {
    var open by remember { mutableStateOf(false) }
    Box {
        IconButton(onClick = { open = true }) { Icon(Icons.AutoMirrored.Outlined.Sort, stringResource(R.string.files_sort)) }
        DropdownMenu(open, { open = false }) {
            listOf(
                SortKey.NAME to R.string.files_sort_name, SortKey.TIME to R.string.files_sort_time,
                SortKey.SIZE to R.string.files_sort_size, SortKey.TYPE to R.string.files_sort_type,
            ).forEach { (k, label) ->
                DropdownMenuItem(
                    text = { Text(stringResource(label)) },
                    trailingIcon = { if (order.key == k) Text(if (order.ascending) "↑" else "↓", color = MaterialTheme.colorScheme.primary) },
                    onClick = {
                        open = false
                        onChange(if (order.key == k) order.copy(ascending = !order.ascending) else SortOrder(k, k == SortKey.NAME || k == SortKey.TYPE))
                    },
                )
            }
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun ItemMenuSheet(
    e: Entry,
    onDismiss: () -> Unit,
    onOpen: () -> Unit,
    onDownload: () -> Unit,
    onShare: () -> Unit,
    onRename: () -> Unit,
    onCopy: () -> Unit,
    onMove: () -> Unit,
    onDelete: () -> Unit,
) {
    androidx.compose.material3.ModalBottomSheet(onDismissRequest = onDismiss) {
        Column(Modifier.padding(bottom = 24.dp)) {
            ListItem(
                leadingContent = { Icon(fileIcon(e), null) },
                headlineContent = { Text(e.name, maxLines = 2, overflow = TextOverflow.Ellipsis, fontWeight = FontWeight.SemiBold) },
                supportingContent = { EntrySubtitle(e) },
            )
            HorizontalDivider()
            @Composable
            fun row(label: Int, icon: androidx.compose.ui.graphics.vector.ImageVector, danger: Boolean = false, f: () -> Unit) {
                ListItem(
                    modifier = Modifier.combinedClickableCompat(f),
                    leadingContent = { Icon(icon, null, tint = if (danger) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant) },
                    headlineContent = { Text(stringResource(label), color = if (danger) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurface) },
                )
            }
            row(R.string.files_open, Icons.Outlined.FolderOpen, f = onOpen)
            if (!e.isDir) {
                row(R.string.files_download, Icons.Outlined.Download, f = onDownload)
                row(R.string.files_share, Icons.Outlined.Share, f = onShare)
            }
            row(R.string.files_rename, Icons.Outlined.Edit, f = onRename)
            row(R.string.files_copy_to, Icons.Outlined.ContentCopy, f = onCopy)
            row(R.string.files_move_to, Icons.AutoMirrored.Outlined.DriveFileMove, f = onMove)
            row(R.string.common_delete, Icons.Outlined.Delete, danger = true, f = onDelete)
        }
    }
}

@OptIn(ExperimentalFoundationApi::class)
private fun Modifier.combinedClickableCompat(f: () -> Unit) = this.combinedClickable(onClick = f)

/** 选目标目录（复制 / 移动到）：只列目录，根目录下是存储。 */
@Composable
fun FolderPickerDialog(title: String, start: String, onDismiss: () -> Unit, onPick: (String) -> Unit) {
    var dir by remember { mutableStateOf(start) }
    var items by remember { mutableStateOf<List<Entry>?>(null) }
    var err by remember { mutableStateOf<String?>(null) }
    var reloadKey by remember { mutableLongStateOf(0L) }
    LaunchedEffect(dir, reloadKey) {
        items = null
        err = null
        try {
            items = io { list(dir, null, 1000) }.items.filter { it.isDir }
                .sortedWith { a, b -> cn.lemonit.lemunidrive.logic.EntrySort.compareNatural(a.name, b.name) }
        } catch (e: Throwable) {
            err = errorText(e)
        }
    }
    var newFolder by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    Dialog(onDismissRequest = onDismiss) {
        Surface(shape = RoundedCornerShape(20.dp), color = MaterialTheme.colorScheme.surfaceContainerHigh) {
            Column(Modifier.padding(vertical = 16.dp).fillMaxWidth()) {
                Text(title, style = MaterialTheme.typography.titleLarge, modifier = Modifier.padding(horizontal = 20.dp))
                Row(Modifier.padding(horizontal = 8.dp), verticalAlignment = Alignment.CenterVertically) {
                    IconButton(enabled = !Paths.isRoot(dir), onClick = { dir = Paths.parent(dir) }) { Icon(Icons.AutoMirrored.Outlined.ArrowBack, stringResource(R.string.common_back)) }
                    Text(if (Paths.isRoot(dir)) "/" else dir, style = MaterialTheme.typography.bodySmall, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
                    if (!Paths.isRoot(dir)) IconButton(onClick = { newFolder = true }) { Icon(Icons.Outlined.Add, stringResource(R.string.files_new_folder)) }
                }
                HorizontalDivider()
                Box(Modifier.fillMaxWidth().height(320.dp)) {
                    val list = items
                    when {
                        err != null -> ErrorState(err!!, { reloadKey++ })
                        list == null -> Loading()
                        list.isEmpty() -> EmptyState(Icons.Outlined.FolderOpen, stringResource(R.string.files_no_subfolders))
                        else -> LazyColumn {
                            items(list, key = { it.path }) { e ->
                                ListItem(
                                    modifier = Modifier.combinedClickableCompat { dir = e.path },
                                    colors = ListItemDefaults.colors(containerColor = MaterialTheme.colorScheme.surfaceContainerHigh),
                                    leadingContent = { Icon(fileIcon(e), null, tint = MaterialTheme.colorScheme.primary) },
                                    headlineContent = { Text(e.name, maxLines = 1, overflow = TextOverflow.Ellipsis) },
                                )
                            }
                        }
                    }
                }
                HorizontalDivider()
                Row(Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 8.dp), horizontalArrangement = Arrangement.End) {
                    TextButton(onClick = onDismiss) { Text(stringResource(R.string.common_cancel)) }
                    TextButton(enabled = !Paths.isRoot(dir), onClick = { onPick(dir) }) { Text(stringResource(R.string.files_choose_here)) }
                }
            }
        }
    }
    if (newFolder) TextInputDialog(
        stringResource(R.string.files_new_folder), stringResource(R.string.files_name), confirm = stringResource(R.string.common_create),
        validate = { Paths.validName(it) }, onDismiss = { newFolder = false },
    ) { name ->
        scope.act {
            val e = io { mkdir(Paths.join(dir, name)) }
            dir = e.path.ifEmpty { Paths.join(dir, name) }
        }
    }
}
