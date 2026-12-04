package cn.lemonit.lemunidrive.ui.remotes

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
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.Login
import androidx.compose.material.icons.outlined.Add
import androidx.compose.material.icons.outlined.Delete
import androidx.compose.material.icons.outlined.Dns
import androidx.compose.material.icons.outlined.Refresh
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.Checkbox
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FloatingActionButton
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.ListItem
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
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
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import cn.lemonit.lemunidrive.R
import cn.lemonit.lemunidrive.core.Remote
import cn.lemonit.lemunidrive.core.addRemote
import cn.lemonit.lemunidrive.core.loginRemote
import cn.lemonit.lemunidrive.core.remotes
import cn.lemonit.lemunidrive.core.removeRemote
import cn.lemonit.lemunidrive.logic.DriverForm
import cn.lemonit.lemunidrive.logic.Format
import cn.lemonit.lemunidrive.ui.common.Chip
import cn.lemonit.lemunidrive.ui.common.ConfirmDialog
import cn.lemonit.lemunidrive.ui.common.EmptyState
import cn.lemonit.lemunidrive.ui.common.ErrorState
import cn.lemonit.lemunidrive.ui.common.InfoTip
import cn.lemonit.lemunidrive.ui.common.Loading
import cn.lemonit.lemunidrive.ui.common.SecretField
import cn.lemonit.lemunidrive.ui.common.Toasts
import cn.lemonit.lemunidrive.ui.common.act
import cn.lemonit.lemunidrive.ui.common.errorText
import cn.lemonit.lemunidrive.ui.common.io
import cn.lemonit.lemunidrive.ui.theme.StatusColors
import java.util.Locale

/**
 * 远程服务器（docs/spec.md §11）：添加（地址、账号、密码、两步验证码；明文 http 只允许回环与私有网段并需确认）、
 * 重新登录、删除。服务器上的存储出现在文件根目录 /<服务器名>/ 下。
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun RemotesScreen(navigationIcon: (@Composable () -> Unit)? = null) {
    val ctx = LocalContext.current
    val scope = rememberCoroutineScope()
    var list by remember { mutableStateOf<List<Remote>?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var key by remember { mutableIntStateOf(0) }
    var adding by remember { mutableStateOf(false) }
    var relogin by remember { mutableStateOf<Remote?>(null) }
    var removing by remember { mutableStateOf<Remote?>(null) }

    LaunchedEffect(key) {
        error = null
        try {
            list = io { remotes() }
        } catch (e: Throwable) {
            error = errorText(e)
        }
    }

    Scaffold(
        topBar = {
            TopAppBar(
                title = { Text(stringResource(R.string.nav_remotes)) },
                navigationIcon = { navigationIcon?.invoke() },
                actions = {
                    InfoTip(stringResource(R.string.remotes_info), stringResource(R.string.nav_remotes))
                    IconButton(onClick = { key++ }) { Icon(Icons.Outlined.Refresh, stringResource(R.string.common_refresh)) }
                },
            )
        },
        floatingActionButton = { FloatingActionButton(onClick = { adding = true }) { Icon(Icons.Outlined.Add, stringResource(R.string.remotes_add)) } },
    ) { pad ->
        Box(Modifier.padding(pad).fillMaxSize()) {
            val l = list
            when {
                l == null && error != null -> ErrorState(error!!, { key++ })
                l == null -> Loading()
                l.isEmpty() -> EmptyState(Icons.Outlined.Dns, stringResource(R.string.remotes_empty)) {
                    Button(onClick = { adding = true }) { Text(stringResource(R.string.remotes_add)) }
                }
                else -> LazyColumn(Modifier.fillMaxSize()) {
                    items(l, key = { it.id }) { r ->
                        ListItem(
                            leadingContent = { Icon(Icons.Outlined.Dns, null, tint = MaterialTheme.colorScheme.primary) },
                            headlineContent = { Text(r.name, maxLines = 1, overflow = TextOverflow.Ellipsis) },
                            supportingContent = {
                                Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                                    Text("${r.username} @ ${r.url}", maxLines = 1, overflow = TextOverflow.Ellipsis, style = MaterialTheme.typography.bodySmall)
                                    Row(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
                                        if (r.status == "ok" || r.status.isEmpty()) Chip(stringResource(R.string.storages_ok), StatusColors.success)
                                        else Chip(r.statusMessage.ifEmpty { stringResource(R.string.storages_needs_login) }, MaterialTheme.colorScheme.error)
                                        if (r.isAdmin) Chip(stringResource(R.string.remotes_admin), MaterialTheme.colorScheme.primary)
                                        r.lastSeen?.let { Text(Format.time(it, Locale.getDefault()), style = MaterialTheme.typography.labelSmall) }
                                    }
                                }
                            },
                            trailingContent = {
                                Row {
                                    IconButton(onClick = { relogin = r }) { Icon(Icons.AutoMirrored.Outlined.Login, stringResource(R.string.remotes_relogin)) }
                                    IconButton(onClick = { removing = r }) { Icon(Icons.Outlined.Delete, stringResource(R.string.common_delete)) }
                                }
                            },
                        )
                    }
                }
            }
        }
    }

    if (adding) AddRemoteDialog(onDismiss = { adding = false }) { adding = false; key++ }
    relogin?.let { r ->
        var password by remember { mutableStateOf("") }
        var code by remember { mutableStateOf("") }
        var busy by remember { mutableStateOf(false) }
        AlertDialog(
            onDismissRequest = { relogin = null },
            title = { Text(stringResource(R.string.remotes_relogin) + " · " + r.name) },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    SecretField(password, { password = it }, stringResource(R.string.remotes_password))
                    OutlinedTextField(code, { code = it.filter(Char::isDigit).take(6) }, label = { Text(stringResource(R.string.remotes_code)) }, singleLine = true,
                        keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.NumberPassword), modifier = Modifier.fillMaxWidth())
                }
            },
            confirmButton = {
                TextButton(enabled = !busy && password.isNotEmpty() && code.length == 6, onClick = {
                    busy = true
                    scope.act(ok = ctx.getString(R.string.login_ok), onError = { busy = false; Toasts.show(errorText(it)) }) {
                        io { loginRemote(r.id, password, code) }
                        relogin = null
                        key++
                    }
                }) { Text(stringResource(R.string.storages_login)) }
            },
            dismissButton = { TextButton(onClick = { relogin = null }) { Text(stringResource(R.string.common_cancel)) } },
        )
    }
    removing?.let { r ->
        ConfirmDialog(
            stringResource(R.string.remotes_remove_title, r.name), stringResource(R.string.remotes_remove_text),
            stringResource(R.string.common_delete), danger = true, onDismiss = { removing = null },
        ) { scope.act { io { removeRemote(r.id) }; key++ } }
    }
}

/** 明文 http 只允许回环与私有网段（服务器端再校验一次），并要求用户确认。 */
fun isPlainHttp(url: String) = url.trim().lowercase().startsWith("http://")

@Composable
private fun AddRemoteDialog(onDismiss: () -> Unit, onAdded: () -> Unit) {
    val ctx = LocalContext.current
    val scope = rememberCoroutineScope()
    var name by remember { mutableStateOf("") }
    var url by remember { mutableStateOf("https://") }
    var username by remember { mutableStateOf("") }
    var password by remember { mutableStateOf("") }
    var code by remember { mutableStateOf("") }
    var confirmPlain by remember { mutableStateOf(false) }
    var busy by remember { mutableStateOf(false) }
    var err by remember { mutableStateOf<String?>(null) }
    val plain = isPlainHttp(url)
    val valid = DriverForm.validStorageName(name.trim()) && url.trim().length > 8 && username.isNotBlank() && password.isNotEmpty() &&
        code.length == 6 && (!plain || confirmPlain)
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(stringResource(R.string.remotes_add)) },
        text = {
            Column(Modifier.verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                OutlinedTextField(name, { name = it }, label = { Text(stringResource(R.string.remotes_name)) }, singleLine = true,
                    supportingText = { Text(stringResource(R.string.remotes_name_hint)) }, modifier = Modifier.fillMaxWidth())
                OutlinedTextField(url, { url = it.trim() }, label = { Text(stringResource(R.string.remotes_url)) }, singleLine = true,
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Uri, autoCorrectEnabled = false), modifier = Modifier.fillMaxWidth())
                OutlinedTextField(username, { username = it }, label = { Text(stringResource(R.string.remotes_username)) }, singleLine = true,
                    keyboardOptions = KeyboardOptions(autoCorrectEnabled = false), modifier = Modifier.fillMaxWidth())
                SecretField(password, { password = it }, stringResource(R.string.remotes_password))
                OutlinedTextField(code, { code = it.filter(Char::isDigit).take(6) }, label = { Text(stringResource(R.string.remotes_code)) }, singleLine = true,
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.NumberPassword), modifier = Modifier.fillMaxWidth())
                if (plain) Row(verticalAlignment = Alignment.CenterVertically) {
                    Checkbox(confirmPlain, { confirmPlain = it })
                    Text(stringResource(R.string.remotes_plain_confirm), color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall)
                }
                err?.let { Text(it, color = MaterialTheme.colorScheme.error) }
            }
        },
        confirmButton = {
            TextButton(enabled = valid && !busy, onClick = {
                busy = true
                err = null
                scope.act(ok = ctx.getString(R.string.remotes_added), onError = { err = errorText(it); busy = false }) {
                    io { addRemote(name.trim(), url.trim(), username.trim(), password, code, plain && confirmPlain) }
                    onAdded()
                }
            }) { Text(stringResource(R.string.common_add)) }
        },
        dismissButton = { TextButton(onClick = onDismiss) { Text(stringResource(R.string.common_cancel)) } },
    )
}
