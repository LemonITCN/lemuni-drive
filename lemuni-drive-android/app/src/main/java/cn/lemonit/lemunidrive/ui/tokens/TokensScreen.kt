package cn.lemonit.lemunidrive.ui.tokens

import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Add
import androidx.compose.material.icons.outlined.Close
import androidx.compose.material.icons.outlined.ContentCopy
import androidx.compose.material.icons.outlined.Delete
import androidx.compose.material.icons.outlined.Key
import androidx.compose.material.icons.outlined.Refresh
import androidx.compose.material.icons.outlined.WarningAmber
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FilterChip
import androidx.compose.material3.FloatingActionButton
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.ListItem
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import cn.lemonit.lemunidrive.R
import cn.lemonit.lemunidrive.core.McpToken
import cn.lemonit.lemunidrive.core.PathGrant
import cn.lemonit.lemunidrive.core.ServerStatus
import cn.lemonit.lemunidrive.core.createToken
import cn.lemonit.lemunidrive.core.revokeToken
import cn.lemonit.lemunidrive.core.server
import cn.lemonit.lemunidrive.core.tokens
import cn.lemonit.lemunidrive.logic.Format
import cn.lemonit.lemunidrive.logic.McpSnippets
import cn.lemonit.lemunidrive.ui.common.Chip
import cn.lemonit.lemunidrive.ui.common.ConfirmDialog
import cn.lemonit.lemunidrive.ui.common.EmptyState
import cn.lemonit.lemunidrive.ui.common.ErrorState
import cn.lemonit.lemunidrive.ui.common.FormColumn
import cn.lemonit.lemunidrive.ui.common.InfoTip
import cn.lemonit.lemunidrive.ui.common.Loading
import cn.lemonit.lemunidrive.ui.common.Toasts
import cn.lemonit.lemunidrive.ui.common.act
import cn.lemonit.lemunidrive.ui.common.copyText
import cn.lemonit.lemunidrive.ui.common.errorText
import cn.lemonit.lemunidrive.ui.common.io
import cn.lemonit.lemunidrive.ui.storages.SwitchRow
import cn.lemonit.lemunidrive.ui.theme.MonoStyle
import cn.lemonit.lemunidrive.ui.theme.StatusColors
import java.time.Instant
import java.time.temporal.ChronoUnit
import java.util.Locale

/**
 * MCP 令牌（docs/spec.md §13.3）：新建（授权范围、有效期，令牌只显示一次）、吊销；
 * 新建后给出 AI 客户端的接入配置（需要先打开 Web 端，AI 经 <对外地址>/mcp 连接）。
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun TokensScreen(navigationIcon: (@Composable () -> Unit)? = null) {
    val ctx = LocalContext.current
    val scope = rememberCoroutineScope()
    var list by remember { mutableStateOf<List<McpToken>?>(null) }
    var server by remember { mutableStateOf<ServerStatus?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var key by remember { mutableIntStateOf(0) }
    var creating by remember { mutableStateOf(false) }
    var created by remember { mutableStateOf<String?>(null) }
    var revoking by remember { mutableStateOf<McpToken?>(null) }

    LaunchedEffect(key) {
        error = null
        try {
            list = io { tokens() }
            server = runCatching { io { this.server() } }.getOrNull()
        } catch (e: Throwable) {
            error = errorText(e)
        }
    }

    Scaffold(
        topBar = {
            TopAppBar(
                title = { Text(stringResource(R.string.nav_tokens)) },
                navigationIcon = { navigationIcon?.invoke() },
                actions = {
                    InfoTip(stringResource(R.string.tokens_info), stringResource(R.string.nav_tokens))
                    IconButton(onClick = { key++ }) { Icon(Icons.Outlined.Refresh, stringResource(R.string.common_refresh)) }
                },
            )
        },
        floatingActionButton = { FloatingActionButton(onClick = { creating = true }) { Icon(Icons.Outlined.Add, stringResource(R.string.tokens_create)) } },
    ) { pad ->
        Column(Modifier.padding(pad).fillMaxSize()) {
            if (server != null && !server!!.running) {
                Surface(color = MaterialTheme.colorScheme.secondaryContainer, modifier = Modifier.fillMaxWidth()) {
                    Row(Modifier.padding(12.dp), verticalAlignment = Alignment.CenterVertically) {
                        Icon(Icons.Outlined.WarningAmber, null, tint = StatusColors.warning)
                        Text(stringResource(R.string.tokens_server_off), style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(start = 10.dp))
                    }
                }
            }
            Box(Modifier.weight(1f)) {
                val l = list
                when {
                    l == null && error != null -> ErrorState(error!!, { key++ })
                    l == null -> Loading()
                    l.isEmpty() -> EmptyState(Icons.Outlined.Key, stringResource(R.string.tokens_empty))
                    else -> LazyColumn(Modifier.fillMaxSize()) {
                        items(l, key = { it.id }) { t ->
                            ListItem(
                                leadingContent = { Icon(Icons.Outlined.Key, null, tint = MaterialTheme.colorScheme.primary) },
                                headlineContent = { Text(t.name, maxLines = 1, overflow = TextOverflow.Ellipsis) },
                                supportingContent = {
                                    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                                        if (t.prefix.isNotEmpty()) Text(t.prefix + "…", style = MonoStyle)
                                        Text(
                                            t.storages.joinToString(", ") { g -> "${g.path} " + (permRes(g.perm)?.let { ctx.getString(it) } ?: g.perm) }.ifEmpty { "—" },
                                            style = MaterialTheme.typography.bodySmall, maxLines = 2, overflow = TextOverflow.Ellipsis,
                                        )
                                        Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                                            if (t.manage) Chip("manage", MaterialTheme.colorScheme.primary)
                                            if (t.purge) Chip("purge", MaterialTheme.colorScheme.error)
                                            val exp = t.expiresAt
                                            Text(
                                                if (exp == null) stringResource(R.string.tokens_never_expires)
                                                else stringResource(R.string.tokens_expires, Format.time(exp, Locale.getDefault())),
                                                style = MaterialTheme.typography.labelSmall,
                                                color = if (exp != null && exp.isBefore(Instant.now())) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant,
                                            )
                                        }
                                        t.lastUsed?.let {
                                            Text(
                                                stringResource(R.string.tokens_last_used, Format.time(it, Locale.getDefault()), t.lastIp),
                                                style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                                            )
                                        }
                                    }
                                },
                                trailingContent = { IconButton(onClick = { revoking = t }) { Icon(Icons.Outlined.Delete, stringResource(R.string.tokens_revoke)) } },
                            )
                        }
                    }
                }
            }
        }
    }

    if (creating) CreateTokenDialog(onDismiss = { creating = false }) { token ->
        creating = false
        created = token
        key++
    }
    created?.let { tok -> CreatedDialog(tok, server) { created = null } }
    revoking?.let { t ->
        ConfirmDialog(
            stringResource(R.string.tokens_revoke_title, t.name), stringResource(R.string.tokens_revoke_text),
            stringResource(R.string.tokens_revoke), danger = true, onDismiss = { revoking = null },
        ) { scope.act { io { revokeToken(t.id) }; key++ } }
    }
}

private val perms = listOf("read", "write", "delete", "manage")

private fun permRes(p: String): Int? = when (p) {
    "read" -> R.string.perm_read
    "write" -> R.string.perm_write
    "delete" -> R.string.perm_delete
    "manage" -> R.string.perm_manage
    else -> null
}

@Composable
private fun permLabel(p: String): String = permRes(p)?.let { stringResource(it) } ?: p

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun CreateTokenDialog(onDismiss: () -> Unit, onCreated: (String) -> Unit) {
    val scope = rememberCoroutineScope()
    var name by remember { mutableStateOf("") }
    var note by remember { mutableStateOf("") }
    val grants = remember { mutableStateListOf(PathGrant("/", "read")) }
    var manage by remember { mutableStateOf(false) }
    var purge by remember { mutableStateOf(false) }
    var days by remember { mutableIntStateOf(90) }
    var busy by remember { mutableStateOf(false) }
    var err by remember { mutableStateOf<String?>(null) }
    val valid = name.isNotBlank() && grants.all { it.path.startsWith("/") }

    Dialog(onDismissRequest = onDismiss, properties = DialogProperties(usePlatformDefaultWidth = false)) {
        Surface(Modifier.fillMaxSize(), color = MaterialTheme.colorScheme.surface) {
            Column {
                TopAppBar(
                    title = { Text(stringResource(R.string.tokens_create)) },
                    navigationIcon = { IconButton(onClick = onDismiss) { Icon(Icons.Outlined.Close, stringResource(R.string.common_close)) } },
                    actions = {
                        TextButton(enabled = valid && !busy, onClick = {
                            busy = true
                            err = null
                            scope.act(onError = { err = errorText(it); busy = false }) {
                                val exp = if (days <= 0) null else Instant.now().plus(days.toLong(), ChronoUnit.DAYS).toString()
                                val (tok, _) = io { createToken(name.trim(), note.trim(), grants.toList(), manage, purge, exp) }
                                onCreated(tok)
                            }
                        }) { Text(stringResource(R.string.common_create)) }
                    },
                )
                FormColumn(Modifier.weight(1f)) {
                    OutlinedTextField(name, { name = it }, label = { Text(stringResource(R.string.tokens_name)) }, singleLine = true, modifier = Modifier.fillMaxWidth())
                    OutlinedTextField(note, { note = it }, label = { Text(stringResource(R.string.tokens_note)) }, singleLine = true, modifier = Modifier.fillMaxWidth())
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Text(stringResource(R.string.tokens_scope), style = MaterialTheme.typography.titleSmall, modifier = Modifier.weight(1f))
                        InfoTip(stringResource(R.string.tokens_scope_info), stringResource(R.string.tokens_scope))
                    }
                    grants.forEachIndexed { i, g ->
                        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                            OutlinedTextField(g.path, { grants[i] = g.copy(path = it.trim()) }, singleLine = true, label = { Text(stringResource(R.string.tokens_path)) }, modifier = Modifier.weight(1f))
                            PermPicker(g.perm) { grants[i] = g.copy(perm = it) }
                            IconButton(enabled = grants.size > 1, onClick = { grants.removeAt(i) }) { Icon(Icons.Outlined.Delete, stringResource(R.string.common_delete)) }
                        }
                    }
                    OutlinedButton(onClick = { grants.add(PathGrant("/", "read")) }) { Text(stringResource(R.string.tokens_add_path)) }
                    SwitchRow(stringResource(R.string.tokens_manage), manage, stringResource(R.string.tokens_manage_info)) { manage = it }
                    SwitchRow(stringResource(R.string.tokens_purge), purge, stringResource(R.string.tokens_purge_info)) { purge = it }
                    Text(stringResource(R.string.tokens_expiry), style = MaterialTheme.typography.titleSmall)
                    Row(Modifier.horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        listOf(30 to "30", 90 to "90", 365 to "365").forEach { (d, label) ->
                            FilterChip(days == d, { days = d }, label = { Text(stringResource(R.string.tokens_days, label)) })
                        }
                        FilterChip(days == 0, { days = 0 }, label = { Text(stringResource(R.string.tokens_never)) })
                    }
                    err?.let { Text(it, color = MaterialTheme.colorScheme.error) }
                }
            }
        }
    }
}

@Composable
private fun PermPicker(perm: String, onChange: (String) -> Unit) {
    var open by remember { mutableStateOf(false) }
    Box {
        OutlinedButton(onClick = { open = true }) { Text(permLabel(perm)) }
        DropdownMenu(open, { open = false }) {
            perms.forEach { p -> DropdownMenuItem(text = { Text(permLabel(p)) }, onClick = { open = false; onChange(p) }) }
        }
    }
}

@Composable
private fun CreatedDialog(token: String, server: ServerStatus?, onDismiss: () -> Unit) {
    val ctx = LocalContext.current
    val url = McpSnippets.mcpUrl(server?.publicUrl.orEmpty(), server?.listen.orEmpty())
    val snippets = McpSnippets.snippets(url, token)
    AlertDialog(
        onDismissRequest = {},
        title = { Text(stringResource(R.string.tokens_created)) },
        text = {
            Column(Modifier.verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(10.dp)) {
                Text(stringResource(R.string.tokens_created_hint), color = StatusColors.warning, style = MaterialTheme.typography.bodySmall)
                CodeBlock(token) { copyText(ctx, token, sensitive = true); Toasts.show(ctx.getString(R.string.common_copied)) }
                Text(stringResource(R.string.tokens_snippets), style = MaterialTheme.typography.titleSmall)
                snippets.forEach { s ->
                    Text("${s.title}  ·  ${s.where}", style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    CodeBlock(s.text) { copyText(ctx, s.text, sensitive = true); Toasts.show(ctx.getString(R.string.common_copied)) }
                }
            }
        },
        confirmButton = { Button(onClick = onDismiss) { Text(stringResource(R.string.common_done)) } },
    )
}

@Composable
private fun CodeBlock(text: String, onCopy: () -> Unit) {
    Surface(color = MaterialTheme.colorScheme.surfaceContainerHighest, shape = RoundedCornerShape(8.dp)) {
        Row(verticalAlignment = Alignment.Top) {
            SelectionContainer(Modifier.weight(1f).horizontalScroll(rememberScrollState()).padding(10.dp)) {
                Text(text, style = MonoStyle, softWrap = false)
            }
            IconButton(onClick = onCopy) { Icon(Icons.Outlined.ContentCopy, stringResource(R.string.common_copy)) }
        }
    }
}
