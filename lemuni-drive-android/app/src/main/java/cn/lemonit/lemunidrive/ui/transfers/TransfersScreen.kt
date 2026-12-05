package cn.lemonit.lemunidrive.ui.transfers

import android.content.ActivityNotFoundException
import android.content.Intent
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Cancel
import androidx.compose.material.icons.outlined.CheckCircle
import androidx.compose.material.icons.outlined.ClearAll
import androidx.compose.material.icons.outlined.CloudSync
import androidx.compose.material.icons.outlined.Download
import androidx.compose.material.icons.outlined.ErrorOutline
import androidx.compose.material.icons.outlined.Refresh
import androidx.compose.material.icons.outlined.SwapHoriz
import androidx.compose.material.icons.outlined.Upload
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.ListItem
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import cn.lemonit.lemunidrive.R
import cn.lemonit.lemunidrive.core.Task
import cn.lemonit.lemunidrive.core.cancelTask
import cn.lemonit.lemunidrive.core.retryTask
import cn.lemonit.lemunidrive.logic.Format
import cn.lemonit.lemunidrive.logic.Paths
import cn.lemonit.lemunidrive.transfer.LocalTransfer
import cn.lemonit.lemunidrive.transfer.TasksRepo
import cn.lemonit.lemunidrive.transfer.TransferKind
import cn.lemonit.lemunidrive.transfer.TransferManager
import cn.lemonit.lemunidrive.transfer.TransferState
import cn.lemonit.lemunidrive.ui.common.EmptyState
import cn.lemonit.lemunidrive.ui.common.SectionHeader
import cn.lemonit.lemunidrive.ui.common.Toasts
import cn.lemonit.lemunidrive.ui.common.act
import cn.lemonit.lemunidrive.ui.common.io
import cn.lemonit.lemunidrive.ui.theme.StatusColors

/** 传输页：本机上传下载与内核传输任务，按进行中 / 已结束分组；取消、重试、打开下载好的文件。 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun TransfersScreen(navigationIcon: (@Composable () -> Unit)? = null) {
    val local by TransferManager.items.collectAsState()
    val tasks by TasksRepo.tasks.collectAsState()
    val scope = rememberCoroutineScope()
    val ctx = LocalContext.current
    LaunchedEffect(Unit) {
        TasksRepo.refresh()
        TasksRepo.pollWhileActive()
    }

    Scaffold(topBar = {
        TopAppBar(
            title = { Text(stringResource(R.string.nav_transfers)) },
            navigationIcon = { navigationIcon?.invoke() },
            actions = {
                IconButton(onClick = { scope.act { TasksRepo.refresh() } }) { Icon(Icons.Outlined.Refresh, stringResource(R.string.common_refresh)) }
                IconButton(onClick = { TransferManager.clearFinished() }) { Icon(Icons.Outlined.ClearAll, stringResource(R.string.transfers_clear)) }
            },
        )
    }) { pad ->
        val activeLocal = local.filter { it.active }
        val doneLocal = local.filter { !it.active }
        val activeTasks = tasks.filter { it.active }
        val doneTasks = tasks.filter { !it.active }.take(50)
        if (local.isEmpty() && tasks.isEmpty()) {
            EmptyState(Icons.Outlined.SwapHoriz, stringResource(R.string.transfers_empty), Modifier.padding(pad))
            return@Scaffold
        }
        LazyColumn(Modifier.padding(pad).fillMaxSize()) {
            if (activeLocal.isNotEmpty() || activeTasks.isNotEmpty()) {
                item { SectionHeader(stringResource(R.string.transfers_active)) }
                items(activeLocal, key = { "l" + it.id }) { LocalRow(it) }
                items(activeTasks, key = { "t" + it.id }) { t -> TaskRow(t, onCancel = { scope.act { io { cancelTask(t.id) }; TasksRepo.refresh() } }, onRetry = {}) }
            }
            if (doneLocal.isNotEmpty() || doneTasks.isNotEmpty()) {
                item { SectionHeader(stringResource(R.string.transfers_finished)) }
                items(doneLocal, key = { "l" + it.id }) { t ->
                    LocalRow(t, onOpen = t.localUri?.let { uri ->
                        {
                            try {
                                ctx.startActivity(Intent(Intent.ACTION_VIEW).setData(uri).addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION))
                            } catch (_: ActivityNotFoundException) {
                                Toasts.show(ctx.getString(R.string.files_no_app))
                            }
                        }
                    })
                }
                items(doneTasks, key = { "t" + it.id }) { t ->
                    TaskRow(t, onCancel = {}, onRetry = { scope.act { io { retryTask(t.id) }; TasksRepo.refresh(); TasksRepo.pollWhileActive() } })
                }
            }
        }
    }
}

@Composable
private fun LocalRow(t: LocalTransfer, onOpen: (() -> Unit)? = null) {
    ListItem(
        modifier = if (onOpen != null) Modifier.clickable(onClick = onOpen) else Modifier,
        leadingContent = { StateIcon(t.state, if (t.kind == TransferKind.UPLOAD) Icons.Outlined.Upload else Icons.Outlined.Download) },
        headlineContent = { Text(t.name, maxLines = 1, overflow = TextOverflow.Ellipsis) },
        supportingContent = {
            Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                val dir = if (t.kind == TransferKind.UPLOAD) Paths.parent(t.remotePath) else stringResource(R.string.transfers_to_downloads)
                Text(
                    (if (t.kind == TransferKind.UPLOAD) stringResource(R.string.transfers_upload_to, dir) else stringResource(R.string.transfers_download_to, dir)),
                    maxLines = 1, overflow = TextOverflow.Ellipsis, style = MaterialTheme.typography.bodySmall,
                )
                if (t.active) {
                    if (t.total > 0) LinearProgressIndicator(progress = { Format.fraction(t.done, t.total) }, modifier = Modifier.fillMaxWidth())
                    else LinearProgressIndicator(Modifier.fillMaxWidth())
                    Text(progressText(t.done, t.total, t.speed), style = MaterialTheme.typography.labelSmall)
                } else if (t.state == TransferState.FAILED) {
                    Text(t.error, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall)
                } else if (t.state == TransferState.DONE) {
                    Text(Format.size(maxOf(t.total, t.done)), style = MaterialTheme.typography.labelSmall)
                }
            }
        },
        trailingContent = {
            Row {
                if (t.active) IconButton(onClick = { TransferManager.cancel(t.id) }) { Icon(Icons.Outlined.Cancel, stringResource(R.string.common_cancel)) }
                if (t.state == TransferState.FAILED || t.state == TransferState.CANCELED) {
                    IconButton(onClick = { TransferManager.retry(t.id) }) { Icon(Icons.Outlined.Refresh, stringResource(R.string.common_retry)) }
                }
            }
        },
    )
}

@Composable
private fun TaskRow(t: Task, onCancel: () -> Unit, onRetry: () -> Unit) {
    val kind = when (t.kind) {
        "copy" -> R.string.task_copy
        "move" -> R.string.task_move
        "delete" -> R.string.task_delete
        "sync" -> R.string.task_sync
        "fetch_url" -> R.string.task_fetch
        "share_save" -> R.string.task_share_save
        else -> R.string.task_transfer
    }
    val state = when (t.state) {
        "done" -> TransferState.DONE
        "failed" -> TransferState.FAILED
        "canceled" -> TransferState.CANCELED
        "running" -> TransferState.RUNNING
        else -> TransferState.QUEUED
    }
    ListItem(
        leadingContent = { StateIcon(state, Icons.Outlined.CloudSync) },
        headlineContent = { Text(stringResource(kind) + "  " + Paths.name(t.src).ifEmpty { t.src }, maxLines = 1, overflow = TextOverflow.Ellipsis) },
        supportingContent = {
            Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                if (t.dst.isNotEmpty()) Text("→ " + t.dst, maxLines = 1, overflow = TextOverflow.Ellipsis, style = MaterialTheme.typography.bodySmall)
                if (t.active) {
                    if (t.bytesTotal > 0) LinearProgressIndicator(progress = { Format.fraction(t.bytesDone, t.bytesTotal) }, modifier = Modifier.fillMaxWidth())
                    else LinearProgressIndicator(Modifier.fillMaxWidth())
                    Text(
                        stringResource(R.string.transfers_files, t.filesDone, t.filesTotal) + "  ·  " + progressText(t.bytesDone, t.bytesTotal, t.speed),
                        style = MaterialTheme.typography.labelSmall,
                    )
                } else if (t.state == "failed") {
                    Text(t.error.ifEmpty { stringResource(R.string.transfers_failed) }, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall)
                }
            }
        },
        trailingContent = {
            if (t.active) IconButton(onClick = onCancel) { Icon(Icons.Outlined.Cancel, stringResource(R.string.common_cancel)) }
            else if (t.state == "failed" || t.state == "canceled") IconButton(onClick = onRetry) { Icon(Icons.Outlined.Refresh, stringResource(R.string.common_retry)) }
        },
    )
}

@Composable
private fun StateIcon(s: TransferState, base: androidx.compose.ui.graphics.vector.ImageVector) {
    when (s) {
        TransferState.DONE -> Icon(Icons.Outlined.CheckCircle, null, tint = StatusColors.success)
        TransferState.FAILED -> Icon(Icons.Outlined.ErrorOutline, null, tint = MaterialTheme.colorScheme.error)
        TransferState.CANCELED -> Icon(Icons.Outlined.Cancel, null, tint = MaterialTheme.colorScheme.outline)
        else -> Icon(base, null, tint = MaterialTheme.colorScheme.primary)
    }
}

private fun progressText(done: Long, total: Long, speed: Long): String {
    val parts = mutableListOf<String>()
    parts += if (total > 0) "${Format.size(done)} / ${Format.size(total)}" else Format.size(done)
    Format.speed(speed).takeIf { it.isNotEmpty() }?.let { parts += it }
    val eta = Format.etaSeconds(done, total, speed)
    if (eta >= 0) parts += Format.duration(eta)
    return parts.joinToString("  ·  ")
}
