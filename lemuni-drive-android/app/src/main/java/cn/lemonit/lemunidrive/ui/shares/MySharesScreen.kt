package cn.lemonit.lemunidrive.ui.shares

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.ContentCopy
import androidx.compose.material.icons.outlined.LinkOff
import androidx.compose.material.icons.outlined.Refresh
import androidx.compose.material.icons.outlined.Share
import androidx.compose.material.icons.outlined.WarningAmber
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.ListItem
import androidx.compose.material3.ListItemDefaults
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.TopAppBarDefaults
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import cn.lemonit.lemunidrive.R
import cn.lemonit.lemunidrive.core.MyShare
import cn.lemonit.lemunidrive.core.MySharesResult
import cn.lemonit.lemunidrive.core.cancelShare
import cn.lemonit.lemunidrive.core.myShares
import cn.lemonit.lemunidrive.logic.FileKinds
import cn.lemonit.lemunidrive.logic.Format
import cn.lemonit.lemunidrive.logic.ShareDisplay
import cn.lemonit.lemunidrive.ui.common.EmptyState
import cn.lemonit.lemunidrive.ui.common.ErrorState
import cn.lemonit.lemunidrive.ui.common.Loading
import cn.lemonit.lemunidrive.ui.common.Toasts
import cn.lemonit.lemunidrive.ui.common.act
import cn.lemonit.lemunidrive.ui.common.copyText
import cn.lemonit.lemunidrive.ui.common.errorText
import cn.lemonit.lemunidrive.ui.common.io
import cn.lemonit.lemunidrive.ui.files.kindIcon
import cn.lemonit.lemunidrive.ui.theme.Lemuni
import cn.lemonit.lemunidrive.ui.theme.TabularNums
import java.time.Instant
import java.util.Locale

/** 「我的分享」读写内核的入口（截图测试里换成假的）。 */
interface MySharesSource {
    suspend fun list(): MySharesResult
    suspend fun cancel(s: MyShare)
}

object KernelMySharesSource : MySharesSource {
    override suspend fun list() = io { myShares() }
    override suspend fun cancel(s: MyShare) = io { cancelShare(s.id, s.storage) }
}

/**
 * 我的分享（docs/spec.md §8.5「界面」）：所有支持原生分享的存储里的分享——名称、所属存储、创建时间、过期时间（永久显示「永久有效」）、
 * 提取码；复制链接（含提取码）、取消分享（确认框）。某个存储列出失败时在列表顶部提示，不影响其他存储。
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun MySharesScreen(
    navigationIcon: (@Composable () -> Unit)? = null,
    source: MySharesSource = KernelMySharesSource,
    now: Instant? = null,
) {
    val ctx = LocalContext.current
    val scope = rememberCoroutineScope()
    var data by remember { mutableStateOf<MySharesResult?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var loading by remember { mutableStateOf(false) }
    var key by remember { mutableIntStateOf(0) }
    var cancel by remember { mutableStateOf<MyShare?>(null) }
    val c = Lemuni.colors

    LaunchedEffect(key) {
        loading = true
        error = null
        try {
            data = source.list()
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (e: Throwable) {
            error = errorText(e)
        } finally {
            loading = false
        }
    }

    Scaffold(
        containerColor = c.win,
        topBar = {
            TopAppBar(
                title = { Text(stringResource(R.string.nav_my_shares)) },
                navigationIcon = { navigationIcon?.invoke() },
                actions = { IconButton(onClick = { key++ }) { Icon(Icons.Outlined.Refresh, stringResource(R.string.common_refresh)) } },
                colors = TopAppBarDefaults.topAppBarColors(containerColor = c.win),
            )
        },
    ) { pad ->
        PullToRefreshBox(isRefreshing = loading && data != null, onRefresh = { key++ }, modifier = Modifier.padding(pad).fillMaxSize()) {
            val d = data
            when {
                d == null && error != null -> ErrorState(error!!, { key++ })
                d == null -> Loading()
                else -> LazyColumn(Modifier.fillMaxSize()) {
                    if (d.errors.isNotEmpty()) item("errors") { ErrorsBanner(d) }
                    if (d.items.isEmpty()) item("empty") {
                        EmptyState(Icons.Outlined.Share, stringResource(R.string.myshares_empty), Modifier.padding(top = 48.dp))
                    }
                    items(d.items, key = { "${it.storage}/${it.id}" }) { s ->
                        ShareRow(s, now ?: Instant.now(), onCopy = {
                            val text = if (s.password.isNotEmpty()) ctx.getString(R.string.myshares_copy_text, s.url, s.password) else s.url
                            copyText(ctx, text)
                            Toasts.show(ctx.getString(R.string.common_copied))
                        }, onCancel = { cancel = s })
                        HorizontalDivider(color = c.line, modifier = Modifier.padding(start = 72.dp))
                    }
                }
            }
        }
    }
    cancel?.let { s ->
        val (name, more) = ShareDisplay.name(s.paths)
        val title = if (more > 0) stringResource(R.string.myshares_name_more, name, more) else name
        AlertDialog(
            onDismissRequest = { cancel = null },
            title = { Text(stringResource(R.string.myshares_cancel_title, title), maxLines = 3, overflow = TextOverflow.Ellipsis) },
            text = { Text(stringResource(R.string.myshares_cancel_text)) },
            confirmButton = {
                TextButton(onClick = {
                    cancel = null
                    scope.act(ok = ctx.getString(R.string.myshares_canceled)) {
                        source.cancel(s)
                        data = data?.let { r -> r.copy(items = r.items.filterNot { it.id == s.id && it.storage == s.storage }) }
                    }
                }) { Text(stringResource(R.string.myshares_cancel), color = MaterialTheme.colorScheme.error) }
            },
            dismissButton = { TextButton(onClick = { cancel = null }) { Text(stringResource(R.string.myshares_keep)) } },
        )
    }
}

@Composable
private fun ErrorsBanner(d: MySharesResult) {
    val c = Lemuni.colors
    Surface(color = c.warnSoft, shape = RoundedCornerShape(12.dp), modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 8.dp)) {
        Row(Modifier.padding(12.dp)) {
            Icon(Icons.Outlined.WarningAmber, null, tint = c.warn, modifier = Modifier.size(18.dp))
            Column(Modifier.padding(start = 10.dp), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                Text(stringResource(R.string.myshares_errors_title), fontSize = 13.sp, fontWeight = FontWeight.Medium, color = c.fg)
                d.errors.forEach { e ->
                    Text(stringResource(R.string.myshares_error_line, e.storage, e.message.ifEmpty { e.code }), fontSize = 12.sp, color = c.fg2)
                }
            }
        }
    }
}

@Composable
private fun ShareRow(s: MyShare, now: Instant, onCopy: () -> Unit, onCancel: () -> Unit) {
    val c = Lemuni.colors
    val (name, more) = ShareDisplay.name(s.paths)
    val locale = Locale.getDefault()
    ListItem(
        colors = ListItemDefaults.colors(containerColor = c.win),
        leadingContent = {
            Icon(kindIcon(FileKinds.of(name, "", false)), null, tint = c.fg2, modifier = Modifier.size(24.dp))
        },
        headlineContent = {
            Text(if (more > 0) stringResource(R.string.myshares_name_more, name, more) else name, maxLines = 1, overflow = TextOverflow.Ellipsis)
        },
        supportingContent = {
            Column(verticalArrangement = Arrangement.spacedBy(4.dp), modifier = Modifier.padding(top = 2.dp)) {
                Text(
                    buildList {
                        add(s.storage)
                        s.created?.let { add(stringResource(R.string.myshares_created, Format.time(it, locale, now = now))) }
                    }.joinToString("  ·  "),
                    fontSize = 12.sp, color = c.fg2, maxLines = 1, overflow = TextOverflow.Ellipsis,
                )
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    val expired = s.expires != null && s.expires.isBefore(now)
                    Text(
                        s.expires?.let { stringResource(R.string.myshares_expires, Format.time(it, locale, now = now)) } ?: stringResource(R.string.myshares_permanent),
                        fontSize = 12.sp, color = if (expired) c.danger else c.fg3, maxLines = 1,
                    )
                    if (s.password.isNotEmpty()) Text(
                        stringResource(R.string.myshares_code, s.password), fontSize = 11.sp, color = c.accentInk, style = TabularNums, maxLines = 1,
                        modifier = Modifier.clip(RoundedCornerShape(999.dp)).background(c.accentSoft).padding(horizontal = 8.dp, vertical = 1.dp),
                    )
                }
            }
        },
        trailingContent = {
            Row {
                IconButton(onClick = onCopy) { Icon(Icons.Outlined.ContentCopy, stringResource(R.string.myshares_copy), tint = c.fg2) }
                IconButton(onClick = onCancel) { Icon(Icons.Outlined.LinkOff, stringResource(R.string.myshares_cancel), tint = c.danger) }
            }
        },
    )
}
