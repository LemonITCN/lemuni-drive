package cn.lemonit.lemunidrive.ui.trash

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.DeleteForever
import androidx.compose.material.icons.outlined.DeleteOutline
import androidx.compose.material.icons.outlined.Refresh
import androidx.compose.material.icons.outlined.RestoreFromTrash
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.ListItem
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import cn.lemonit.lemunidrive.R
import cn.lemonit.lemunidrive.core.TrashItem
import cn.lemonit.lemunidrive.core.purgeTrash
import cn.lemonit.lemunidrive.core.restoreTrash
import cn.lemonit.lemunidrive.core.trash
import cn.lemonit.lemunidrive.logic.FileKinds
import cn.lemonit.lemunidrive.logic.Format
import cn.lemonit.lemunidrive.logic.Paths
import cn.lemonit.lemunidrive.ui.common.ConfirmDialog
import cn.lemonit.lemunidrive.ui.common.EmptyState
import cn.lemonit.lemunidrive.ui.common.ErrorState
import cn.lemonit.lemunidrive.ui.common.Loading
import cn.lemonit.lemunidrive.ui.common.act
import cn.lemonit.lemunidrive.ui.common.errorText
import cn.lemonit.lemunidrive.ui.common.io
import cn.lemonit.lemunidrive.ui.files.kindIcon
import java.util.Locale

/** 回收站：还原（同名时自动改名）、永久删除、到期时间（docs/spec.md §8.3）。 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun TrashScreen(navigationIcon: (@Composable () -> Unit)? = null) {
    val ctx = LocalContext.current
    val scope = rememberCoroutineScope()
    var items by remember { mutableStateOf<List<TrashItem>?>(null) }
    var next by remember { mutableStateOf<String?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var loading by remember { mutableStateOf(false) }
    var key by remember { mutableIntStateOf(0) }
    var purge by remember { mutableStateOf<TrashItem?>(null) }

    LaunchedEffect(key) {
        loading = true
        error = null
        try {
            val p = io { trash() }
            items = p.items
            next = p.next
        } catch (e: Throwable) {
            error = errorText(e)
        } finally {
            loading = false
        }
    }

    Scaffold(topBar = {
        TopAppBar(
            title = { Text(stringResource(R.string.nav_trash)) },
            navigationIcon = { navigationIcon?.invoke() },
            actions = { IconButton(onClick = { key++ }) { Icon(Icons.Outlined.Refresh, stringResource(R.string.common_refresh)) } },
        )
    }) { pad ->
        PullToRefreshBox(isRefreshing = loading && items != null, onRefresh = { key++ }, modifier = Modifier.padding(pad).fillMaxSize()) {
            val list = items
            when {
                list == null && error != null -> ErrorState(error!!, { key++ })
                list == null -> Loading()
                list.isEmpty() -> EmptyState(Icons.Outlined.DeleteOutline, stringResource(R.string.trash_empty))
                else -> LazyColumn(Modifier.fillMaxSize()) {
                    items(list, key = { it.id }) { t ->
                        ListItem(
                            leadingContent = { Icon(kindIcon(FileKinds.of(Paths.name(t.path), "", t.isDir)), null, tint = MaterialTheme.colorScheme.onSurfaceVariant) },
                            headlineContent = { Text(Paths.name(t.path), maxLines = 1, overflow = TextOverflow.Ellipsis) },
                            supportingContent = {
                                Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
                                    Text(Paths.parent(t.path), maxLines = 1, overflow = TextOverflow.Ellipsis, style = MaterialTheme.typography.bodySmall)
                                    Text(
                                        buildString {
                                            if (!t.isDir) append(Format.size(t.size)).append("  ·  ")
                                            append(ctx.getString(R.string.trash_deleted_at, Format.time(t.deletedAt, Locale.getDefault())))
                                            if (t.expiresAt != null) append("  ·  ").append(ctx.getString(R.string.trash_expires, Format.time(t.expiresAt, Locale.getDefault())))
                                        },
                                        style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                                    )
                                }
                            },
                            trailingContent = {
                                Row {
                                    IconButton(onClick = {
                                        scope.act(ok = ctx.getString(R.string.trash_restored)) { io { restoreTrash(t.id) }; key++ }
                                    }) { Icon(Icons.Outlined.RestoreFromTrash, stringResource(R.string.trash_restore)) }
                                    IconButton(onClick = { purge = t }) { Icon(Icons.Outlined.DeleteForever, stringResource(R.string.trash_purge), tint = MaterialTheme.colorScheme.error) }
                                }
                            },
                        )
                    }
                    if (next != null) item {
                        LaunchedEffect(next) {
                            runCatching { io { trash(next) } }.onSuccess { p -> items = (items ?: emptyList()) + p.items; next = p.next }
                        }
                    }
                }
            }
        }
    }
    purge?.let { t ->
        ConfirmDialog(
            stringResource(R.string.trash_purge_title), stringResource(R.string.trash_purge_text, Paths.name(t.path)),
            stringResource(R.string.trash_purge), danger = true, onDismiss = { purge = null },
        ) { scope.act { io { purgeTrash(t.id) }; key++ } }
    }
}
