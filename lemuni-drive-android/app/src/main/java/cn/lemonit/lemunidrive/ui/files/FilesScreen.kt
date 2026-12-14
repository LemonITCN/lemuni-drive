package cn.lemonit.lemunidrive.ui.files

import android.Manifest
import android.content.ActivityNotFoundException
import android.content.pm.PackageManager
import android.os.Build
import androidx.activity.compose.BackHandler
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.ui.draw.shadow
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.focusable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.ArrowBack
import androidx.compose.material.icons.automirrored.outlined.DriveFileMove
import androidx.compose.material.icons.automirrored.outlined.ViewList
import androidx.compose.material.icons.outlined.Add
import androidx.compose.material.icons.outlined.AddLink
import androidx.compose.material.icons.outlined.Check
import androidx.compose.material.icons.outlined.ChevronRight
import androidx.compose.material.icons.outlined.Close
import androidx.compose.material.icons.outlined.ContentCopy
import androidx.compose.material.icons.outlined.ContentCut
import androidx.compose.material.icons.outlined.ContentPaste
import androidx.compose.material.icons.outlined.CreateNewFolder
import androidx.compose.material.icons.outlined.Delete
import androidx.compose.material.icons.outlined.Download
import androidx.compose.material.icons.outlined.Edit
import androidx.compose.material.icons.outlined.FolderCopy
import androidx.compose.material.icons.outlined.FolderOpen
import androidx.compose.material.icons.outlined.GridView
import androidx.compose.material.icons.outlined.Link
import androidx.compose.material.icons.outlined.MoreHoriz
import androidx.compose.material.icons.outlined.MoreVert
import androidx.compose.material.icons.outlined.PhotoSizeSelectLarge
import androidx.compose.material.icons.outlined.PlayCircleOutline
import androidx.compose.material.icons.outlined.Refresh
import androidx.compose.material.icons.outlined.Search
import androidx.compose.material.icons.outlined.SelectAll
import androidx.compose.material.icons.outlined.Share
import androidx.compose.material.icons.outlined.Upload
import androidx.compose.material.icons.outlined.VerticalSplit
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.Checkbox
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
import androidx.compose.material3.Slider
import androidx.compose.material3.SliderDefaults
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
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
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.input.key.KeyEventType
import androidx.compose.ui.input.key.isCtrlPressed
import androidx.compose.ui.input.key.isMetaPressed
import androidx.compose.ui.input.key.key
import androidx.compose.ui.input.key.onPreviewKeyEvent
import androidx.compose.ui.input.key.type
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import androidx.core.content.ContextCompat
import cn.lemonit.lemunidrive.R
import cn.lemonit.lemunidrive.core.DeleteInfo
import cn.lemonit.lemunidrive.core.Entry
import cn.lemonit.lemunidrive.core.list
import cn.lemonit.lemunidrive.core.mkdir
import cn.lemonit.lemunidrive.logic.AppClip
import cn.lemonit.lemunidrive.logic.CardSizes
import cn.lemonit.lemunidrive.logic.ConflictPolicy
import cn.lemonit.lemunidrive.logic.FileKind
import cn.lemonit.lemunidrive.logic.FileKinds
import cn.lemonit.lemunidrive.logic.Format
import cn.lemonit.lemunidrive.logic.Paste
import cn.lemonit.lemunidrive.logic.Paths
import cn.lemonit.lemunidrive.logic.SortKey
import cn.lemonit.lemunidrive.logic.SortOrder
import cn.lemonit.lemunidrive.logic.ViewMode
import cn.lemonit.lemunidrive.transfer.FileCache
import cn.lemonit.lemunidrive.transfer.TransferManager
import cn.lemonit.lemunidrive.ui.player.PlayerActivity
import cn.lemonit.lemunidrive.ui.common.EmptyState
import cn.lemonit.lemunidrive.ui.common.ErrorState
import cn.lemonit.lemunidrive.ui.common.Loading
import cn.lemonit.lemunidrive.ui.common.TextInputDialog
import cn.lemonit.lemunidrive.ui.common.Toasts
import cn.lemonit.lemunidrive.ui.common.act
import cn.lemonit.lemunidrive.ui.common.errorText
import cn.lemonit.lemunidrive.ui.common.io
import cn.lemonit.lemunidrive.ui.theme.Lemuni
import cn.lemonit.lemunidrive.logic.ShareText
import cn.lemonit.lemunidrive.ui.shares.ShareLinkInbox
import cn.lemonit.lemunidrive.ui.links.ExportLinksDialog
import cn.lemonit.lemunidrive.ui.links.PublicLinkDialog
import cn.lemonit.lemunidrive.logic.LinkCaps
import cn.lemonit.lemunidrive.logic.PublicLinkAction
import cn.lemonit.lemunidrive.ui.shares.readClipboard
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

/** 窗口宽度够放两个窗格时才允许分屏（平板横屏、折叠屏展开）；手机不分屏。 */
val SPLIT_MIN_WIDTH = 640.dp

/**
 * 文件页（docs/design.md §2–§7）：一个或两个浏览窗格（平板横屏 / 折叠屏展开可左右分屏），
 * 卡片 / 列表两种视图、加载骨架与缓存先显后刷、失败与空状态、应用内复制剪切粘贴、与系统分享互通。
 * [sidePreview] 为 true 时（宽屏且不分屏）预览显示在右侧，否则全屏。[canSplit] 为 true 时（平板 / 折叠屏展开）可左右分屏。
 */
@Composable
fun FilesScreen(
    ws: Workspace,
    sidePreview: Boolean,
    canSplit: Boolean,
    onOpenStorages: () -> Unit,
    onAddStorage: () -> Unit,
    navigationIcon: (@Composable () -> Unit)? = null,
) {
    val ctx = LocalContext.current
    val scope = rememberCoroutineScope()
    var dialog by remember { mutableStateOf<FileDialog?>(null) }
    var preview by remember { mutableStateOf<Entry?>(null) }
    var sharing by remember { mutableStateOf<ShareProgress?>(null) }
    var shareJob by remember { mutableStateOf<Job?>(null) }

    BackHandler(enabled = preview != null || ws.pane.selecting || ws.pane.searchQuery != null || !ws.pane.atStorageRoot) {
        if (preview != null) preview = null else ws.pane.up()
    }

    val notifyPerm = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) {}
    fun askNotify() {
        if (Build.VERSION.SDK_INT >= 33 && ContextCompat.checkSelfPermission(ctx, Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) {
            notifyPerm.launch(Manifest.permission.POST_NOTIFICATIONS)
        }
    }
    var uploadDir by remember { mutableStateOf("") }
    val picker = rememberLauncherForActivityResult(ActivityResultContracts.OpenMultipleDocuments()) { uris ->
        if (uris.isNotEmpty() && uploadDir.isNotEmpty()) {
            TransferManager.enqueueUploads(uris, uploadDir)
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

    val actions = remember(ws) {
        object : PaneActions {
            override fun open(p: BrowserPane, e: Entry) {
                when {
                    p.selecting -> p.toggle(e)
                    e.isStorage && e.needsLogin -> onOpenStorages()
                    e.isDir -> p.open(e.path)
                    // 音视频直接在线播放（边下边播，docs/spec.md §15.6）；其他类型走预览
                    isMedia(e) -> PlayerActivity.start(ctx, e)
                    else -> preview = e
                }
            }

            override fun menu(p: BrowserPane, e: Entry) {
                dialog = FileDialog.Menu(p, e)
            }

            override fun upload(p: BrowserPane) {
                askNotify()
                uploadDir = p.path
                picker.launch(arrayOf("*/*"))
            }

            override fun download(list: List<Entry>) {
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
                ws.panes.forEach { it.selected.clear() }
            }

            override fun share(list: List<Entry>, openWith: Boolean) {
                val files = list.filter { !it.isDir }
                if (files.isEmpty()) {
                    Toasts.show(ctx.getString(R.string.files_share_dirs_unsupported)); return
                }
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

            override fun toClipboard(p: BrowserPane, paths: List<String>, cut: Boolean) {
                if (paths.isEmpty()) return
                ws.clip = AppClip(paths, cut)
                p.selected.clear()
                Toasts.show(ctx.getString(if (cut) R.string.clip_cut_done else R.string.clip_copied_done, paths.size))
            }

            override fun paste(p: BrowserPane) {
                val clip = ws.clip ?: run {
                    // 应用内剪贴板为空：系统剪贴板里是分享链接时打开「打开分享链接」（只在用户按 Ctrl+V 时读）
                    readClipboard(ctx)?.takeIf { ShareText.mightContainLink(it) }?.let { ShareLinkInbox.offer(it) }
                    return
                }
                val (ops, problems) = Paste.plan(clip, p.path)
                problems.firstOrNull()?.let { (_, why) ->
                    Toasts.show(
                        ctx.getString(
                            when (why) {
                                Paste.Problem.INTO_ITSELF -> R.string.clip_into_itself
                                Paste.Problem.SAME_PLACE_CUT -> R.string.clip_same_place
                                Paste.Problem.NO_STORAGE -> R.string.clip_no_target
                            },
                        ),
                    )
                }
                if (ops.isEmpty()) return
                val conflicts = Paste.conflicts(ops, p.raw.map { it.name }.toSet()).filter { it.src != it.dst }
                if (conflicts.isEmpty()) runPaste(ops, clip.cut, p.path, emptyMap())
                else dialog = FileDialog.Conflicts(ops, conflicts, clip.cut, p.path)
            }

            override fun transferDialog(paths: List<String>, move: Boolean, from: String) {
                dialog = FileDialog.Transfer(move, paths, from)
            }

            override fun delete(paths: List<String>) {
                if (paths.isEmpty()) return
                // 先问内核「移到回收站」去哪、能否彻底删除；失败时照样弹框（两个按钮都在，不显示说明图标）
                scope.launch {
                    val info = try {
                        ws.deleteInfo(paths)
                    } catch (e: kotlinx.coroutines.CancellationException) {
                        throw e
                    } catch (_: Throwable) {
                        null
                    }
                    dialog = FileDialog.Delete(paths, info)
                }
            }

            override fun rename(e: Entry) {
                dialog = FileDialog.Rename(e)
            }

            override fun newFolder(p: BrowserPane) {
                dialog = FileDialog.NewFolder(p)
            }

            override fun cardSize(p: BrowserPane) {
                dialog = FileDialog.CardSize(p)
            }

            override fun uploadInbox(p: BrowserPane) {
                val uris = ShareInbox.uris
                if (uris.isEmpty()) return
                askNotify()
                TransferManager.enqueueUploads(uris, p.path)
                Toasts.show(ctx.getString(R.string.files_upload_queued, uris.size))
                ShareInbox.clear()
            }

            override fun addStorage() = onAddStorage()

            override fun openShareLink() = ShareLinkInbox.openBlank()

            override fun publicLink(e: Entry, action: PublicLinkAction) {
                dialog = FileDialog.PublicLink(e, action)
            }

            fun runPaste(ops: List<Paste.Op>, cut: Boolean, dst: String, decisions: Map<Paste.Op, ConflictPolicy>) {
                scope.act {
                    val (n, tasks) = ws.paste(ops, cut, dst) { op ->
                        when (decisions[op]) {
                            null -> "rename"
                            ConflictPolicy.SKIP -> null
                            else -> decisions[op]!!.api
                        }
                    }
                    when {
                        tasks > 0 -> Toasts.show(ctx.getString(if (cut) R.string.clip_move_started else R.string.clip_copy_started, n))
                        n > 0 -> Toasts.show(ctx.getString(R.string.clip_pasted, n))
                    }
                }
            }

            override fun finishConflicts(d: FileDialog.Conflicts, decisions: Map<Paste.Op, ConflictPolicy>) {
                dialog = null
                runPaste(d.ops, d.cut, d.dst, decisions)
            }
        }
    }

    val focus = remember { FocusRequester() }
    LaunchedEffect(Unit) { runCatching { focus.requestFocus() } }

    val splitOk = canSplit
    Box(
        Modifier.fillMaxSize().background(Lemuni.colors.win)
            .onPreviewKeyEvent { ev -> ev.type == KeyEventType.KeyDown && shortcut(ws, actions, ev.key, ev.isCtrlPressed || ev.isMetaPressed, splitOk) }
            .focusRequester(focus).focusable(),
    ) {
        val allowSplit = canSplit
        val p = preview
        Row(Modifier.fillMaxSize()) {
            if (ws.split && allowSplit) {
                ws.panes.forEachIndexed { i, pane ->
                    if (i > 0) VerticalDivider(color = Lemuni.colors.line)
                    PaneView(ws, pane, i, actions, allowSplit, if (i == 0) navigationIcon else null, Modifier.weight(1f))
                }
            } else {
                PaneView(ws, ws.pane, ws.focused, actions, allowSplit, navigationIcon, Modifier.weight(1f))
            }
            if (p != null && sidePreview && !(ws.split && allowSplit)) {
                VerticalDivider(color = Lemuni.colors.line)
                PreviewPane(
                    p, onClose = { preview = null }, onDownload = { actions.download(listOf(p)) }, onShare = { actions.share(listOf(p), false) },
                    onOpenWith = { actions.share(listOf(p), true) }, modifier = Modifier.weight(1.1f).fillMaxHeight(),
                )
            }
        }
        if (p != null && !(sidePreview && !(ws.split && allowSplit))) {
            Dialog(onDismissRequest = { preview = null }, properties = DialogProperties(usePlatformDefaultWidth = false)) {
                PreviewPane(
                    p, onClose = { preview = null }, onDownload = { actions.download(listOf(p)) }, onShare = { actions.share(listOf(p), false) },
                    onOpenWith = { actions.share(listOf(p), true) }, modifier = Modifier.fillMaxSize(),
                )
            }
        }
    }

    // ---- 对话框 ----
    val linkPrefs = remember { PrefsStore(ctx, "links") }
    // 远程服务器下的存储：菜单打开时还不知道远程那边的驱动就去查一次（菜单随之刷新）
    (dialog as? FileDialog.Menu)?.let { m -> LaunchedEffect(m) { ws.ensureRemoteDriver(m.entry.path) } }
    when (val d = dialog) {
        null -> {}
        is FileDialog.NewFolder -> TextInputDialog(
            stringResource(R.string.files_new_folder), stringResource(R.string.files_name), confirm = stringResource(R.string.common_create),
            validate = { Paths.validName(it) }, onDismiss = { dialog = null },
        ) { name -> scope.act { ws.mkdir(d.pane, name) } }
        is FileDialog.Rename -> TextInputDialog(
            stringResource(R.string.files_rename), stringResource(R.string.files_name), initial = d.entry.name, confirm = stringResource(R.string.common_save),
            validate = { Paths.validName(it) && it != d.entry.name }, onDismiss = { dialog = null },
        ) { name -> scope.act { ws.rename(d.entry, name) } }
        is FileDialog.Delete -> DeleteConfirmDialog(d.paths, d.info, onDismiss = { dialog = null }, onDelete = { permanent ->
            scope.act(ok = ctx.getString(if (permanent) R.string.files_purged else R.string.files_deleted)) { ws.delete(d.paths, permanent) }
        })
        is FileDialog.Transfer -> FolderPickerDialog(
            title = stringResource(if (d.move) R.string.files_move_to else R.string.files_copy_to),
            start = d.from, onDismiss = { dialog = null },
        ) { dst ->
            dialog = null
            scope.act {
                val n = ws.transfer(d.move, d.paths, dst)
                Toasts.show(if (n > 0) ctx.getString(R.string.files_transfer_tasks, n) else ctx.getString(if (d.move) R.string.files_moved else R.string.files_copied))
            }
        }
        is FileDialog.Menu -> ItemMenuSheet(
            d.entry, LinkCaps.publicLinkAction(d.entry, ws.linkCaps(d.entry.path)), onDismiss = { dialog = null },
            onPublicLink = { a -> dialog = FileDialog.PublicLink(d.entry, a) },
            onOpen = { dialog = null; actions.open(d.pane, d.entry) },
            onPlay = { dialog = null; PlayerActivity.start(ctx, d.entry) },
            onDownload = { dialog = null; actions.download(listOf(d.entry)) },
            onShare = { dialog = null; actions.share(listOf(d.entry), false) },
            onCopy = { dialog = null; actions.toClipboard(d.pane, listOf(d.entry.path), false) },
            onCut = { dialog = null; actions.toClipboard(d.pane, listOf(d.entry.path), true) },
            onRename = { dialog = FileDialog.Rename(d.entry) },
            onCopyTo = { dialog = FileDialog.Transfer(false, listOf(d.entry.path), d.pane.path) },
            onMoveTo = { dialog = FileDialog.Transfer(true, listOf(d.entry.path), d.pane.path) },
            onDelete = { dialog = null; actions.delete(listOf(d.entry.path)) },
        )
        is FileDialog.Conflicts -> ConflictDialog(d, onCancel = { dialog = null }) { actions.finishConflicts(d, it) }
        is FileDialog.CardSize -> CardSizeDialog(d.pane) { dialog = null }
        is FileDialog.PublicLink -> when (d.action) {
            PublicLinkAction.CREATE -> PublicLinkDialog(d.entry, linkPrefs, onDismiss = { dialog = null })
            PublicLinkAction.EXPORT -> ExportLinksDialog(d.entry, linkPrefs, onDismiss = { dialog = null })
        }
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

/** 窗格里的操作（文件页统一处理对话框、权限、系统分享）。 */
interface PaneActions {
    fun open(p: BrowserPane, e: Entry)
    fun menu(p: BrowserPane, e: Entry)
    fun upload(p: BrowserPane)
    fun download(list: List<Entry>)
    fun share(list: List<Entry>, openWith: Boolean)
    fun toClipboard(p: BrowserPane, paths: List<String>, cut: Boolean)
    fun paste(p: BrowserPane)
    fun transferDialog(paths: List<String>, move: Boolean, from: String)
    fun delete(paths: List<String>)
    fun rename(e: Entry)
    fun newFolder(p: BrowserPane)
    fun cardSize(p: BrowserPane)
    fun uploadInbox(p: BrowserPane)
    fun addStorage()
    fun openShareLink() {}
    /** 生成访问链接 / 导出访问链接（驱动声明 public_link 时，单个文件或目录）。 */
    fun publicLink(e: Entry, action: PublicLinkAction) {}
    fun finishConflicts(d: FileDialog.Conflicts, decisions: Map<Paste.Op, ConflictPolicy>) {}
}

/** 截图测试与预览用：什么都不做的操作。 */
object NoPaneActions : PaneActions {
    override fun open(p: BrowserPane, e: Entry) {}
    override fun menu(p: BrowserPane, e: Entry) {}
    override fun upload(p: BrowserPane) {}
    override fun download(list: List<Entry>) {}
    override fun share(list: List<Entry>, openWith: Boolean) {}
    override fun toClipboard(p: BrowserPane, paths: List<String>, cut: Boolean) {}
    override fun paste(p: BrowserPane) {}
    override fun transferDialog(paths: List<String>, move: Boolean, from: String) {}
    override fun delete(paths: List<String>) {}
    override fun rename(e: Entry) {}
    override fun newFolder(p: BrowserPane) {}
    override fun cardSize(p: BrowserPane) {}
    override fun uploadInbox(p: BrowserPane) {}
    override fun addStorage() {}
}

/**
 * 键盘快捷键（平板接键盘时）：Ctrl+1 卡片、Ctrl+2 列表、Ctrl+= / Ctrl+- 卡片大小、Ctrl+C / X / V 复制剪切粘贴、
 * Ctrl+A 全选、Ctrl+\ 分屏、Delete 删除。
 */
private fun shortcut(ws: Workspace, a: PaneActions, key: Key, ctrl: Boolean, allowSplit: Boolean): Boolean {
    val p = ws.pane
    if (!ctrl) {
        if (key == Key.Delete && p.selecting) {
            a.delete(p.selected.toList()); return true
        }
        return false
    }
    when (key) {
        Key.One -> p.setMode(ViewMode.CARD)
        Key.Two -> p.setMode(ViewMode.LIST)
        Key.Equals, Key.Plus, Key.NumPadAdd -> p.setCardSize(CardSizes.bigger(p.view.cardSize))
        Key.Minus, Key.NumPadSubtract -> p.setCardSize(CardSizes.smaller(p.view.cardSize))
        Key.C -> a.toClipboard(p, p.selected.toList(), false)
        Key.X -> a.toClipboard(p, p.selected.toList(), true)
        Key.V -> a.paste(p)
        Key.A -> p.selectAll()
        Key.Backslash -> if (allowSplit) ws.toggleSplit() else return false
        else -> return false
    }
    return true
}

/** 一个浏览窗格：顶栏、内容（卡片 / 列表 / 骨架 / 失败 / 空）、底部操作栏、上传按钮。 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun PaneView(
    ws: Workspace,
    pane: BrowserPane,
    index: Int,
    actions: PaneActions,
    allowSplit: Boolean,
    navigationIcon: (@Composable () -> Unit)?,
    modifier: Modifier = Modifier,
) {
    val c = Lemuni.colors
    val focused = ws.split && allowSplit && ws.focused == index
    Column(
        modifier.fillMaxHeight().background(c.win)
            .then(if (ws.split) Modifier.clickableNoRipple { ws.focus(index) } else Modifier),
    ) {
        // 有焦点的窗格顶部一条强调色线
        Box(Modifier.fillMaxWidth().height(2.dp).background(if (focused) c.accent else Color.Transparent))
        if (pane.selecting) SelectionHeader(pane) else PaneTopBar(ws, pane, actions, allowSplit, navigationIcon)
        if (pane.phase == LoadPhase.REFRESHING) LinearProgressIndicator(Modifier.fillMaxWidth().height(2.dp), color = c.accent, trackColor = Color.Transparent)
        else Spacer(Modifier.height(2.dp))
        val items = pane.items
        val err = pane.error
        if (err != null && items.isNotEmpty()) InlineError(err) { pane.load() }
        pane.searchQuery?.let { q ->
            Text(
                stringResource(R.string.files_search_results, q, Paths.name(pane.path)),
                fontSize = 12.sp, color = c.fg2, modifier = Modifier.padding(horizontal = 16.dp, vertical = 4.dp),
            )
        }
        Box(Modifier.weight(1f).fillMaxWidth()) {
            PullToRefreshBox(isRefreshing = false, onRefresh = { pane.load(refresh = true) }, modifier = Modifier.fillMaxSize()) {
                when {
                    !pane.hasStorage -> if (ws.storagesLoaded) Illustrated(
                        stringResource(R.string.files_no_storage_title), stringResource(R.string.files_no_storage),
                    ) { Button(onClick = { actions.addStorage() }) { Text(stringResource(R.string.storages_add)) } }
                    else Loading()
                    pane.phase == LoadPhase.SKELETON -> if (pane.view.mode == ViewMode.CARD) SkeletonGrid(pane.view.cardSize) else SkeletonRows()
                    pane.canceled && items.isEmpty() -> Illustrated(stringResource(R.string.files_load_canceled), Paths.name(pane.path)) {
                        Button(onClick = { pane.load() }) { Text(stringResource(R.string.common_retry)) }
                    }
                    err != null && items.isEmpty() -> FailureState(err, { pane.load() })
                    items.isEmpty() -> if (pane.searchQuery != null) EmptyState(Icons.Outlined.Search, stringResource(R.string.files_search_empty))
                    else Illustrated(
                        stringResource(R.string.files_empty), stringResource(if (pane.isBucketList) R.string.files_no_buckets else R.string.files_empty_hint),
                    )
                    pane.view.mode == ViewMode.CARD -> CardGrid(pane, items, { actions.open(pane, it) }, { actions.menu(pane, it) })
                    else -> ListTable(ws, pane, items, { actions.open(pane, it) }, { actions.menu(pane, it) })
                }
            }
            if (pane.phase == LoadPhase.SKELETON) {
                LoadingNote(
                    pane.searchQuery ?: Paths.name(pane.path), pane.slow, { pane.cancelLoad() },
                    Modifier.align(Alignment.TopCenter).padding(top = 12.dp, start = 16.dp, end = 16.dp),
                )
            }
            val canUpload = pane.hasStorage && !pane.isBucketList && !pane.selecting && pane.searchQuery == null && pane.phase != LoadPhase.SKELETON
            if (canUpload) FloatingActionButton(
                onClick = { actions.upload(pane) }, containerColor = c.accent, contentColor = c.onAccent,
                shape = RoundedCornerShape(16.dp),
                modifier = Modifier.align(Alignment.BottomEnd).padding(16.dp),
            ) { Icon(Icons.Outlined.Upload, stringResource(R.string.files_upload)) }
        }
        when {
            pane.selecting -> SelectionActions(ws, pane, actions)
            ShareInbox.uris.isNotEmpty() && pane.hasStorage && (!ws.split || ws.focused == index) ->
                PasteBar(
                    stringResource(R.string.inbox_received, ShareInbox.uris.size), stringResource(R.string.inbox_upload_here),
                    enabled = !pane.isBucketList && pane.searchQuery == null, onPaste = { actions.uploadInbox(pane) }, onClear = { ShareInbox.clear() },
                )
            ws.clip != null && pane.hasStorage && (!ws.split || ws.focused == index) -> {
                val clip = ws.clip!!
                PasteBar(
                    stringResource(if (clip.cut) R.string.clip_cut_n else R.string.clip_copied_n, clip.count), stringResource(R.string.clip_paste_here),
                    enabled = pane.searchQuery == null, onPaste = { actions.paste(pane) }, onClear = { ws.clip = null },
                )
            }
        }
    }
}

@Composable
private fun Modifier.clickableNoRipple(f: () -> Unit): Modifier =
    this.clickable(interactionSource = remember { androidx.compose.foundation.interaction.MutableInteractionSource() }, indication = null, onClick = f)

/** 窗格顶栏：面包屑（最后一段加粗带底色）、搜索框（胶囊）、视图切换、卡片大小滑块、分屏。窄时收起搜索与滑块。 */
@Composable
private fun PaneTopBar(ws: Workspace, pane: BrowserPane, actions: PaneActions, allowSplit: Boolean, navigationIcon: (@Composable () -> Unit)?) {
    val c = Lemuni.colors
    var searching by rememberSaveable(pane.path) { mutableStateOf(pane.searchQuery != null) }
    BoxWithConstraints(Modifier.fillMaxWidth()) {
        val barW = maxWidth
        val wide = barW >= 560.dp
        Row(Modifier.fillMaxWidth().height(56.dp).padding(horizontal = 4.dp), verticalAlignment = Alignment.CenterVertically) {
            when {
                navigationIcon != null -> navigationIcon()
                !pane.atStorageRoot -> IconButton(onClick = { pane.up() }) { Icon(Icons.AutoMirrored.Outlined.ArrowBack, stringResource(R.string.common_back)) }
                else -> Spacer(Modifier.width(8.dp))
            }
            if (!wide && searching) {
                SearchCapsule(pane, Modifier.weight(1f), autoFocus = true) { searching = false; pane.clearSearch() }
            } else {
                Breadcrumb(ws, pane, Modifier.weight(1f))
                if (!pane.hasStorage) Unit
                else if (wide) SearchCapsule(pane, Modifier.width(if (barW >= 760.dp) 200.dp else 150.dp).padding(start = 8.dp))
                else IconButton(onClick = { searching = true }) { Icon(Icons.Outlined.Search, stringResource(R.string.files_search), tint = c.fg2) }
            }
            if (pane.hasStorage) {
                ViewToggle(pane.view.mode, Modifier.padding(start = 6.dp)) { pane.setMode(it) }
                if (wide && pane.view.mode == ViewMode.CARD && barW >= 700.dp) CardSizeSlider(pane, Modifier.width(112.dp).padding(start = 8.dp))
            }
            if (wide) IconButton(onClick = { actions.openShareLink() }) {
                Icon(Icons.Outlined.AddLink, stringResource(R.string.shares_open), tint = c.fg2)
            }
            if (allowSplit) IconButton(onClick = { ws.toggleSplit() }) {
                Icon(Icons.Outlined.VerticalSplit, stringResource(if (ws.split) R.string.files_unsplit else R.string.files_split), tint = if (ws.split) c.accent else c.fg2)
            }
            if (pane.hasStorage) PaneMenu(ws, pane, actions, showCardSize = !(wide && barW >= 700.dp))
        }
    }
}

@Composable
private fun Breadcrumb(ws: Workspace, pane: BrowserPane, modifier: Modifier) {
    val c = Lemuni.colors
    val crumbs = Paths.crumbs(pane.path).drop(1)
    val scroll = rememberScrollState()
    LaunchedEffect(pane.path) { scroll.scrollTo(scroll.maxValue) }
    Row(modifier.horizontalScroll(scroll), verticalAlignment = Alignment.CenterVertically) {
        if (crumbs.isEmpty()) Text(stringResource(R.string.nav_files), fontSize = 16.sp, fontWeight = FontWeight.SemiBold, color = c.fg, modifier = Modifier.padding(horizontal = 8.dp))
        crumbs.forEachIndexed { i, (p, name) ->
            if (i > 0) Icon(Icons.Outlined.ChevronRight, null, modifier = Modifier.size(16.dp), tint = c.fg3)
            val last = i == crumbs.size - 1
            Text(
                name, maxLines = 1, fontSize = 14.sp,
                fontWeight = if (last) FontWeight.SemiBold else FontWeight.Normal,
                color = if (last) c.fg else c.fg2,
                modifier = Modifier.clip(RoundedCornerShape(8.dp))
                    .then(if (last) Modifier.background(c.surface2) else Modifier.clickable { pane.open(p) })
                    .padding(horizontal = 8.dp, vertical = 5.dp),
            )
        }
    }
}

/** 当前目录搜索框（胶囊）。 */
@Composable
private fun SearchCapsule(pane: BrowserPane, modifier: Modifier, autoFocus: Boolean = false, onClose: (() -> Unit)? = null) {
    val c = Lemuni.colors
    var q by rememberSaveable(pane.path) { mutableStateOf(pane.searchQuery ?: "") }
    val fr = remember { FocusRequester() }
    if (autoFocus) LaunchedEffect(Unit) { runCatching { fr.requestFocus() } }
    Row(
        modifier.height(36.dp).clip(RoundedCornerShape(999.dp)).background(c.surface2).padding(start = 10.dp, end = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Icon(Icons.Outlined.Search, null, tint = c.fg3, modifier = Modifier.size(16.dp))
        Box(Modifier.weight(1f).padding(start = 6.dp), contentAlignment = Alignment.CenterStart) {
            if (q.isEmpty()) Text(stringResource(R.string.files_search_hint), fontSize = 13.sp, color = c.fg3, maxLines = 1, overflow = TextOverflow.Ellipsis)
            BasicTextField(
                q, { q = it }, singleLine = true, textStyle = TextStyle(fontSize = 13.sp, color = c.fg), cursorBrush = SolidColor(c.accent),
                keyboardOptions = KeyboardOptions(imeAction = ImeAction.Search),
                keyboardActions = KeyboardActions(onSearch = { pane.search(q) }),
                modifier = Modifier.fillMaxWidth().focusRequester(fr),
            )
        }
        if (q.isNotEmpty() || onClose != null) IconButton(onClick = { q = ""; pane.clearSearch(); onClose?.invoke() }, modifier = Modifier.size(28.dp)) {
            Icon(Icons.Outlined.Close, stringResource(R.string.common_close), tint = c.fg3, modifier = Modifier.size(14.dp))
        }
    }
}

/** 视图切换（卡片 / 列表），分段按钮。 */
@Composable
fun ViewToggle(mode: ViewMode, modifier: Modifier = Modifier, onChange: (ViewMode) -> Unit) {
    val c = Lemuni.colors
    Row(modifier.clip(RoundedCornerShape(8.dp)).background(c.surface2).padding(2.dp)) {
        listOf(
            Triple(ViewMode.CARD, Icons.Outlined.GridView, R.string.files_view_grid),
            Triple(ViewMode.LIST, Icons.AutoMirrored.Outlined.ViewList, R.string.files_view_list),
        ).forEach { (m, icon, label) ->
            val on = m == mode
            Surface(
                onClick = { onChange(m) }, shape = RoundedCornerShape(6.dp), color = if (on) c.surface else Color.Transparent,
                shadowElevation = if (on) 1.dp else 0.dp, modifier = Modifier.size(width = 34.dp, height = 28.dp),
            ) {
                Box(contentAlignment = Alignment.Center) { Icon(icon, stringResource(label), tint = if (on) c.accent else c.fg2, modifier = Modifier.size(17.dp)) }
            }
        }
    }
}

/** 卡片大小滑块（96–240）：两端小图标，细轨道 + 圆点把手。 */
@Composable
fun CardSizeSlider(pane: BrowserPane, modifier: Modifier = Modifier) {
    val c = Lemuni.colors
    Row(modifier, verticalAlignment = Alignment.CenterVertically) {
        Icon(Icons.Outlined.GridView, null, tint = c.fg3, modifier = Modifier.size(11.dp))
        LemuniSlider(
            pane.view.cardSize.toFloat(), { pane.previewCardSize(it.toInt()) }, { pane.commitCardSize() },
            CardSizes.MIN.toFloat()..CardSizes.MAX.toFloat(), Modifier.weight(1f).padding(horizontal = 4.dp),
        )
        Icon(Icons.Outlined.GridView, null, tint = c.fg3, modifier = Modifier.size(16.dp))
    }
}

/** 统一样式的滑块：4dp 轨道、白底强调色描边的圆点把手。 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun LemuniSlider(value: Float, onChange: (Float) -> Unit, onDone: () -> Unit, range: ClosedFloatingPointRange<Float>, modifier: Modifier = Modifier) {
    val c = Lemuni.colors
    val colors = SliderDefaults.colors(thumbColor = c.accent, activeTrackColor = c.accent, inactiveTrackColor = c.line)
    Slider(
        value = value, onValueChange = onChange, onValueChangeFinished = onDone, valueRange = range, modifier = modifier.height(28.dp), colors = colors,
        thumb = {
            Box(
                Modifier.size(16.dp).shadow(1.dp, CircleShape).background(c.surface, CircleShape)
                    .border(2.dp, c.accent, CircleShape),
            )
        },
        track = { st ->
            SliderDefaults.Track(sliderState = st, modifier = Modifier.height(4.dp), colors = colors, drawStopIndicator = null, thumbTrackGapSize = 0.dp)
        },
    )
}

@Composable
private fun PaneMenu(ws: Workspace, pane: BrowserPane, actions: PaneActions, showCardSize: Boolean) {
    val c = Lemuni.colors
    var open by remember { mutableStateOf(false) }
    Box {
        IconButton(onClick = { open = true }) { Icon(Icons.Outlined.MoreVert, stringResource(R.string.common_more), tint = c.fg2) }
        DropdownMenu(open, { open = false }) {
            @Composable
            fun item(label: Int, icon: ImageVector, enabled: Boolean = true, f: () -> Unit) =
                DropdownMenuItem(text = { Text(stringResource(label)) }, leadingIcon = { Icon(icon, null) }, enabled = enabled, onClick = { open = false; f() })
            if (!pane.isBucketList) item(R.string.files_new_folder, Icons.Outlined.CreateNewFolder) { actions.newFolder(pane) }
            if (ws.clip != null) item(R.string.clip_paste_here, Icons.Outlined.ContentPaste) { actions.paste(pane) }
            item(R.string.shares_open, Icons.Outlined.AddLink) { actions.openShareLink() }
            item(R.string.common_refresh, Icons.Outlined.Refresh) { pane.load(refresh = true) }
            item(R.string.files_select, Icons.Outlined.SelectAll) { pane.selectAll() }
            if (showCardSize && pane.view.mode == ViewMode.CARD) item(R.string.files_card_size, Icons.Outlined.PhotoSizeSelectLarge) { actions.cardSize(pane) }
            HorizontalDivider()
            Text(stringResource(R.string.files_sort), fontSize = 12.sp, color = c.fg2, modifier = Modifier.padding(horizontal = 16.dp, vertical = 6.dp))
            val o = pane.view.sort
            listOf(
                SortKey.NAME to R.string.files_sort_name, SortKey.TIME to R.string.files_sort_time,
                SortKey.SIZE to R.string.files_sort_size, SortKey.TYPE to R.string.files_sort_type,
            ).forEach { (k, label) ->
                DropdownMenuItem(
                    text = { Text(stringResource(label)) },
                    leadingIcon = { if (o.key == k) Icon(Icons.Outlined.Check, null, tint = c.accent) else Spacer(Modifier.size(24.dp)) },
                    trailingIcon = { if (o.key == k) Text(stringResource(if (o.ascending) R.string.files_sort_asc else R.string.files_sort_desc), fontSize = 12.sp, color = c.fg2) },
                    onClick = {
                        open = false
                        pane.setSort(if (o.key == k) o.copy(ascending = !o.ascending) else SortOrder(k, k == SortKey.NAME || k == SortKey.TYPE))
                    },
                )
            }
        }
    }
}

@Composable
private fun SelectionHeader(pane: BrowserPane) {
    val c = Lemuni.colors
    Row(Modifier.fillMaxWidth().height(56.dp).background(c.accentSoft).padding(horizontal = 4.dp), verticalAlignment = Alignment.CenterVertically) {
        IconButton(onClick = { pane.selected.clear() }) { Icon(Icons.Outlined.Close, stringResource(R.string.common_cancel), tint = c.accentInk) }
        Text(stringResource(R.string.files_selected, pane.selected.size), fontSize = 16.sp, fontWeight = FontWeight.SemiBold, color = c.accentInk, modifier = Modifier.weight(1f))
        TextButton(onClick = { pane.selectAll() }) { Text(stringResource(R.string.files_select_all), color = c.accentInk) }
    }
}

private data class BarAction(val label: Int, val icon: ImageVector, val danger: Boolean = false, val f: () -> Unit)

/** 选择后的底部操作栏：复制到 / 移动到 / 复制 / 剪切 / 下载 / 分享 / 重命名 / 删除；放不下的收进「更多」。 */
@Composable
private fun SelectionActions(ws: Workspace, pane: BrowserPane, actions: PaneActions) {
    val c = Lemuni.colors
    val sel = pane.selectedEntries()
    val paths = sel.map { it.path }
    val all = buildList {
        add(BarAction(R.string.files_copy_to, Icons.Outlined.FolderCopy) { actions.transferDialog(paths, false, pane.path) })
        add(BarAction(R.string.files_move_to, Icons.AutoMirrored.Outlined.DriveFileMove) { actions.transferDialog(paths, true, pane.path) })
        add(BarAction(R.string.clip_copy, Icons.Outlined.ContentCopy) { actions.toClipboard(pane, paths, false) })
        add(BarAction(R.string.clip_cut, Icons.Outlined.ContentCut) { actions.toClipboard(pane, paths, true) })
        if (sel.any { !it.isDir }) {
            add(BarAction(R.string.files_download, Icons.Outlined.Download) { actions.download(sel) })
            add(BarAction(R.string.files_share, Icons.Outlined.Share) { actions.share(sel, false) })
        }
        if (sel.size == 1) add(BarAction(R.string.files_rename, Icons.Outlined.Edit) { actions.rename(sel[0]) })
        // 访问链接只对单个文件或单个目录可用
        if (sel.size == 1) LinkCaps.publicLinkAction(sel[0], ws.linkCaps(sel[0].path))?.let { a ->
            add(BarAction(if (a == PublicLinkAction.CREATE) R.string.links_create_menu else R.string.links_export_menu, Icons.Outlined.Link) { actions.publicLink(sel[0], a) })
        }
        add(BarAction(R.string.common_delete, Icons.Outlined.Delete, danger = true) { actions.delete(paths) })
    }
    Surface(color = c.surface, shadowElevation = 8.dp, border = BorderStroke(1.dp, c.line)) {
        BoxWithConstraints(Modifier.fillMaxWidth().navigationBarsPadding()) {
            val slots = (maxWidth / 80.dp).toInt().coerceAtLeast(3)
            val shown = if (all.size <= slots) all else all.take(slots - 1)
            val rest = all.drop(shown.size)
            Row(Modifier.fillMaxWidth().padding(vertical = 4.dp), horizontalArrangement = Arrangement.SpaceEvenly) {
                shown.forEach { a -> BarButton(stringResource(a.label), a.icon, if (a.danger) c.danger else c.fg, a.f) }
                if (rest.isNotEmpty()) {
                    var more by remember { mutableStateOf(false) }
                    Box {
                        BarButton(stringResource(R.string.common_more), Icons.Outlined.MoreHoriz, c.fg) { more = true }
                        DropdownMenu(more, { more = false }) {
                            rest.forEach { a ->
                                DropdownMenuItem(
                                    text = { Text(stringResource(a.label), color = if (a.danger) c.danger else Color.Unspecified) },
                                    leadingIcon = { Icon(a.icon, null, tint = if (a.danger) c.danger else c.fg2) },
                                    onClick = { more = false; a.f() },
                                )
                            }
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun BarButton(label: String, icon: ImageVector, tint: Color, f: () -> Unit) {
    Column(
        Modifier.width(76.dp).clip(RoundedCornerShape(8.dp)).clickable(onClick = f).padding(vertical = 6.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        Icon(icon, null, tint = tint, modifier = Modifier.size(22.dp))
        Text(label, fontSize = 11.sp, color = tint, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.padding(top = 3.dp))
    }
}

/** 剪贴板式的底部条：「已复制 N 项」+「粘贴到这里」；分享进来的文件同样用它「上传到这里」。 */
@Composable
private fun PasteBar(text: String, action: String, enabled: Boolean, onPaste: () -> Unit, onClear: () -> Unit) {
    val c = Lemuni.colors
    Surface(color = c.surface, shadowElevation = 8.dp, border = BorderStroke(1.dp, c.line)) {
        Row(
            Modifier.fillMaxWidth().navigationBarsPadding().padding(start = 16.dp, end = 8.dp, top = 8.dp, bottom = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Box(Modifier.size(32.dp).background(c.accentSoft, CircleShape), contentAlignment = Alignment.Center) {
                Icon(Icons.Outlined.ContentPaste, null, tint = c.accentInk, modifier = Modifier.size(16.dp))
            }
            Text(text, fontSize = 14.sp, color = c.fg, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.padding(start = 12.dp).weight(1f))
            TextButton(onClick = onClear) { Text(stringResource(R.string.common_cancel), color = c.fg2) }
            Button(onClick = onPaste, enabled = enabled, contentPadding = PaddingValues(horizontal = 16.dp)) { Text(action) }
        }
    }
}

/** 手机上调卡片大小（双指缩放之外）：滑块 + 实时生效。 */
@Composable
private fun CardSizeDialog(pane: BrowserPane, onDismiss: () -> Unit) {
    AlertDialog(
        onDismissRequest = { pane.commitCardSize(); onDismiss() },
        title = { Text(stringResource(R.string.files_card_size)) },
        text = {
            Column {
                CardSizeSlider(pane, Modifier.fillMaxWidth())
                Text(stringResource(R.string.files_card_size_hint), fontSize = 12.sp, color = Lemuni.colors.fg2)
            }
        },
        confirmButton = { TextButton(onClick = { pane.commitCardSize(); onDismiss() }) { Text(stringResource(R.string.common_ok)) } },
    )
}

/** 同名冲突：替换 / 保留两者 / 跳过，可勾选「对其余项同样处理」。 */
@Composable
private fun ConflictDialog(d: FileDialog.Conflicts, onCancel: () -> Unit, onDone: (Map<Paste.Op, ConflictPolicy>) -> Unit) {
    var index by remember { mutableStateOf(0) }
    var applyAll by remember { mutableStateOf(false) }
    val decisions = remember { HashMap<Paste.Op, ConflictPolicy>() }
    val op = d.conflicts[index]
    val left = d.conflicts.size - index - 1
    fun choose(p: ConflictPolicy) {
        decisions[op] = p
        if (applyAll) d.conflicts.drop(index + 1).forEach { decisions[it] = p }
        if (applyAll || index >= d.conflicts.size - 1) onDone(decisions) else index++
    }
    AlertDialog(
        onDismissRequest = onCancel,
        title = { Text(stringResource(R.string.conflict_title)) },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Text(stringResource(R.string.conflict_text, Paths.name(op.dst)))
                if (left > 0) Row(Modifier.clickable { applyAll = !applyAll }, verticalAlignment = Alignment.CenterVertically) {
                    Checkbox(applyAll, { applyAll = it })
                    Text(stringResource(R.string.conflict_apply_rest, left), fontSize = 14.sp)
                }
            }
        },
        confirmButton = {
            Row {
                TextButton(onClick = { choose(ConflictPolicy.SKIP) }) { Text(stringResource(R.string.conflict_skip)) }
                TextButton(onClick = { choose(ConflictPolicy.KEEP_BOTH) }) { Text(stringResource(R.string.conflict_keep_both)) }
                TextButton(onClick = { choose(ConflictPolicy.REPLACE) }) { Text(stringResource(R.string.conflict_replace), color = Lemuni.colors.danger) }
            }
        },
    )
}

private data class ShareProgress(val total: Long, val done: Long)

sealed interface FileDialog {
    data class NewFolder(val pane: BrowserPane) : FileDialog
    data class Rename(val entry: Entry) : FileDialog
    /** info 为 null 表示 delete-info 调用失败。 */
    data class Delete(val paths: List<String>, val info: DeleteInfo?) : FileDialog
    data class Transfer(val move: Boolean, val paths: List<String>, val from: String) : FileDialog
    data class Menu(val pane: BrowserPane, val entry: Entry) : FileDialog
    data class Conflicts(val ops: List<Paste.Op>, val conflicts: List<Paste.Op>, val cut: Boolean, val dst: String) : FileDialog
    data class CardSize(val pane: BrowserPane) : FileDialog
    /** 生成访问链接（文件）/ 导出访问链接（目录），docs/spec.md §8.5。 */
    data class PublicLink(val entry: Entry, val action: PublicLinkAction) : FileDialog
}

data class MenuAction(val label: String, val icon: ImageVector, val onClick: () -> Unit)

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

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun ItemMenuSheet(
    e: Entry,
    linkAction: PublicLinkAction?,
    onDismiss: () -> Unit,
    onPublicLink: (PublicLinkAction) -> Unit,
    onOpen: () -> Unit,
    onPlay: () -> Unit,
    onDownload: () -> Unit,
    onShare: () -> Unit,
    onCopy: () -> Unit,
    onCut: () -> Unit,
    onRename: () -> Unit,
    onCopyTo: () -> Unit,
    onMoveTo: () -> Unit,
    onDelete: () -> Unit,
) {
    val c = Lemuni.colors
    androidx.compose.material3.ModalBottomSheet(onDismissRequest = onDismiss, containerColor = c.surface) {
        Column(Modifier.padding(bottom = 24.dp)) {
            ListItem(
                colors = ListItemDefaults.colors(containerColor = c.surface),
                leadingContent = { EntrySmallIcon(e, false, 28.dp) },
                headlineContent = { Text(e.name, maxLines = 2, overflow = TextOverflow.Ellipsis, fontWeight = FontWeight.SemiBold) },
                supportingContent = {
                    val parts = listOfNotNull(if (e.isDir) null else Format.size(e.size), e.modTime?.let { Format.time(it, java.util.Locale.getDefault()) })
                    if (parts.isNotEmpty()) Text(parts.joinToString(" · "), fontSize = 12.sp, color = c.fg2)
                },
            )
            HorizontalDivider(color = c.line)
            @Composable
            fun row(label: Int, icon: ImageVector, danger: Boolean = false, f: () -> Unit) {
                ListItem(
                    modifier = Modifier.clickable(onClick = f),
                    colors = ListItemDefaults.colors(containerColor = c.surface),
                    leadingContent = { Icon(icon, null, tint = if (danger) c.danger else c.fg2) },
                    headlineContent = { Text(stringResource(label), color = if (danger) c.danger else c.fg) },
                )
            }
            row(R.string.files_open, Icons.Outlined.FolderOpen, f = onOpen)
            if (isMedia(e)) row(R.string.files_play_online, Icons.Outlined.PlayCircleOutline, f = onPlay)
            if (!e.isDir) {
                row(R.string.files_download, Icons.Outlined.Download, f = onDownload)
                row(R.string.files_share, Icons.Outlined.Share, f = onShare)
            }
            when (linkAction) {
                PublicLinkAction.CREATE -> row(R.string.links_create_menu, Icons.Outlined.Link) { onPublicLink(linkAction) }
                PublicLinkAction.EXPORT -> row(R.string.links_export_menu, Icons.Outlined.Link) { onPublicLink(linkAction) }
                null -> {}
            }
            row(R.string.clip_copy, Icons.Outlined.ContentCopy, f = onCopy)
            row(R.string.clip_cut, Icons.Outlined.ContentCut, f = onCut)
            row(R.string.files_copy_to, Icons.Outlined.FolderCopy, f = onCopyTo)
            row(R.string.files_move_to, Icons.AutoMirrored.Outlined.DriveFileMove, f = onMoveTo)
            row(R.string.files_rename, Icons.Outlined.Edit, f = onRename)
            row(R.string.common_delete, Icons.Outlined.Delete, danger = true, f = onDelete)
        }
    }
}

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
    val c = Lemuni.colors
    Dialog(onDismissRequest = onDismiss) {
        Surface(shape = RoundedCornerShape(16.dp), color = c.surface) {
            Column(Modifier.padding(vertical = 16.dp).fillMaxWidth()) {
                Text(title, style = MaterialTheme.typography.titleLarge, modifier = Modifier.padding(horizontal = 20.dp))
                Row(Modifier.padding(horizontal = 8.dp), verticalAlignment = Alignment.CenterVertically) {
                    IconButton(enabled = !Paths.isRoot(dir), onClick = { dir = Paths.parent(dir) }) { Icon(Icons.AutoMirrored.Outlined.ArrowBack, stringResource(R.string.common_back)) }
                    Text(if (Paths.isRoot(dir)) "/" else dir, style = MaterialTheme.typography.bodySmall, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
                    if (!Paths.isRoot(dir)) IconButton(onClick = { newFolder = true }) { Icon(Icons.Outlined.Add, stringResource(R.string.files_new_folder)) }
                }
                HorizontalDivider(color = c.line)
                Box(Modifier.fillMaxWidth().height(320.dp)) {
                    val list = items
                    when {
                        err != null -> ErrorState(err!!, { reloadKey++ })
                        list == null -> Loading()
                        list.isEmpty() -> EmptyState(Icons.Outlined.FolderOpen, stringResource(R.string.files_no_subfolders))
                        else -> LazyColumn {
                            items(list, key = { it.path }) { e ->
                                ListItem(
                                    modifier = Modifier.clickable { dir = e.path },
                                    colors = ListItemDefaults.colors(containerColor = c.surface),
                                    leadingContent = { EntrySmallIcon(e, false, 22.dp) },
                                    headlineContent = { Text(e.name, maxLines = 1, overflow = TextOverflow.Ellipsis) },
                                )
                            }
                        }
                    }
                }
                HorizontalDivider(color = c.line)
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

/** 音频、视频文件（打开时进在线播放窗口）。 */
private fun isMedia(e: Entry): Boolean = !e.isDir && !e.isStorage && FileKinds.of(e.name, e.mime).let { it == FileKind.VIDEO || it == FileKind.AUDIO }
