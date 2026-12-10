package cn.lemonit.lemunidrive.ui.server

import android.content.Context
import android.net.ConnectivityManager
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.ContentCopy
import androidx.compose.material.icons.outlined.Refresh
import androidx.compose.material.icons.outlined.WarningAmber
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Surface
import androidx.compose.material3.Switch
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
import androidx.compose.ui.unit.dp
import cn.lemonit.lemunidrive.R
import cn.lemonit.lemunidrive.core.ServerStatus
import cn.lemonit.lemunidrive.core.get
import cn.lemonit.lemunidrive.core.jsonOf
import cn.lemonit.lemunidrive.core.long
import cn.lemonit.lemunidrive.core.server
import cn.lemonit.lemunidrive.core.str
import cn.lemonit.lemunidrive.core.strings
import cn.lemonit.lemunidrive.core.updateServer
import cn.lemonit.lemunidrive.transfer.TasksRepo
import cn.lemonit.lemunidrive.ui.common.ErrorState
import cn.lemonit.lemunidrive.ui.common.FormColumn
import cn.lemonit.lemunidrive.ui.common.InfoTip
import cn.lemonit.lemunidrive.ui.common.Loading
import cn.lemonit.lemunidrive.ui.common.QrImage
import cn.lemonit.lemunidrive.ui.common.SecretField
import cn.lemonit.lemunidrive.ui.common.SectionHeader
import cn.lemonit.lemunidrive.ui.common.Toasts
import cn.lemonit.lemunidrive.ui.common.act
import cn.lemonit.lemunidrive.ui.common.copyText
import cn.lemonit.lemunidrive.ui.common.errorText
import cn.lemonit.lemunidrive.ui.common.io
import cn.lemonit.lemunidrive.ui.storages.SwitchRow
import cn.lemonit.lemunidrive.ui.theme.MonoStyle
import cn.lemonit.lemunidrive.ui.theme.StatusColors
import java.net.Inet4Address

/**
 * Web 端（docs/spec.md §10）：开关（第一次打开走初始化：建管理员 + 绑定两步验证）、监听地址、对外地址、
 * 反向代理、明文 HTTP（红色警告）。打开后 App 以前台服务保持运行，通知里常驻提示。
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ServerScreen(navigationIcon: (@Composable () -> Unit)? = null) {
    val ctx = LocalContext.current
    val scope = rememberCoroutineScope()
    var st by remember { mutableStateOf<ServerStatus?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var key by remember { mutableIntStateOf(0) }
    var setup by remember { mutableStateOf(false) }
    var busy by remember { mutableStateOf(false) }
    var listen by remember { mutableStateOf("") }
    var publicUrl by remember { mutableStateOf("") }
    var proxies by remember { mutableStateOf("") }
    var plain by remember { mutableStateOf(false) }
    var privateOnly by remember { mutableStateOf(true) }

    fun load(s: ServerStatus) {
        st = s
        listen = s.listen
        publicUrl = s.publicUrl
        proxies = s.trustedProxies.joinToString("\n")
        plain = s.allowPlainHttp
        privateOnly = s.privateOnly
        TasksRepo.setServerRunning(s.running)
    }

    LaunchedEffect(key) {
        error = null
        try {
            load(io { server() })
        } catch (e: Throwable) {
            error = errorText(e)
        }
    }

    fun toggle(on: Boolean) {
        val s = st ?: return
        if (on && s.needsSetup) {
            setup = true; return
        }
        busy = true
        scope.act(onError = { Toasts.show(errorText(it)); busy = false; key++ }) {
            load(io { updateServer(jsonOf("enabled" to on)) })
            busy = false
        }
    }

    Scaffold(topBar = {
        TopAppBar(
            title = { Text(stringResource(R.string.nav_server)) },
            navigationIcon = { navigationIcon?.invoke() },
            actions = { IconButton(onClick = { key++ }) { Icon(Icons.Outlined.Refresh, stringResource(R.string.common_refresh)) } },
        )
    }) { pad ->
        val s = st
        when {
            s == null && error != null -> ErrorState(error!!, { key++ }, Modifier.padding(pad))
            s == null -> Loading(Modifier.padding(pad))
            else -> FormColumn(Modifier.padding(pad)) {
                Surface(color = MaterialTheme.colorScheme.surfaceContainer, shape = MaterialTheme.shapes.large) {
                    Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            Column(Modifier.weight(1f)) {
                                Text(stringResource(R.string.server_title), style = MaterialTheme.typography.titleMedium)
                                Text(
                                    stringResource(if (s.running) R.string.server_running else R.string.server_stopped),
                                    color = if (s.running) StatusColors.success else MaterialTheme.colorScheme.onSurfaceVariant,
                                    style = MaterialTheme.typography.bodySmall,
                                )
                            }
                            InfoTip(stringResource(R.string.server_info), stringResource(R.string.server_title))
                            Switch(checked = s.enabled, enabled = !busy && s.canToggle && "enabled" !in s.pinned, onCheckedChange = { toggle(it) })
                        }
                        if (s.error.isNotEmpty()) Text(s.error, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall)
                        if (s.running) {
                            addresses(ctx, s).forEach { a ->
                                Row(verticalAlignment = Alignment.CenterVertically) {
                                    Text(a, style = MonoStyle, modifier = Modifier.weight(1f))
                                    IconButton(onClick = { copyText(ctx, a); Toasts.show(ctx.getString(R.string.common_copied)) }) {
                                        Icon(Icons.Outlined.ContentCopy, stringResource(R.string.common_copy))
                                    }
                                }
                            }
                        }
                    }
                }
                if (s.allowPlainHttp) {
                    Surface(color = MaterialTheme.colorScheme.errorContainer, shape = MaterialTheme.shapes.medium) {
                        Row(Modifier.padding(12.dp), verticalAlignment = Alignment.CenterVertically) {
                            Icon(Icons.Outlined.WarningAmber, null, tint = MaterialTheme.colorScheme.error)
                            Text(stringResource(R.string.server_plain_warning), color = MaterialTheme.colorScheme.onErrorContainer, style = MaterialTheme.typography.bodySmall,
                                modifier = Modifier.padding(start = 10.dp))
                        }
                    }
                }
                SectionHeader(stringResource(R.string.server_network))
                OutlinedTextField(listen, { listen = it.trim() }, label = { Text(stringResource(R.string.server_listen)) }, singleLine = true,
                    enabled = "listen" !in s.pinned, supportingText = { Text(stringResource(R.string.server_listen_hint)) },
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Uri, autoCorrectEnabled = false), modifier = Modifier.fillMaxWidth())
                OutlinedTextField(publicUrl, { publicUrl = it.trim() }, label = { Text(stringResource(R.string.server_public_url)) }, singleLine = true,
                    enabled = "public_url" !in s.pinned, placeholder = { Text("https://drive.example.com") },
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Uri, autoCorrectEnabled = false), modifier = Modifier.fillMaxWidth())
                OutlinedTextField(proxies, { proxies = it }, label = { Text(stringResource(R.string.server_trusted_proxies)) }, minLines = 2,
                    enabled = "trusted_proxies" !in s.pinned, supportingText = { Text(stringResource(R.string.server_trusted_hint)) }, modifier = Modifier.fillMaxWidth())
                SwitchRow(stringResource(R.string.server_allow_plain), plain, stringResource(R.string.server_allow_plain_info)) { plain = it }
                if (plain) SwitchRow(stringResource(R.string.server_private_only), privateOnly, stringResource(R.string.server_private_only_info)) { privateOnly = it }
                Button(enabled = !busy, modifier = Modifier.fillMaxWidth(), onClick = {
                    if (publicUrl.isNotEmpty() && !publicUrl.lowercase().startsWith("https://")) {
                        Toasts.show(ctx.getString(R.string.server_public_https)); return@Button
                    }
                    busy = true
                    scope.act(ok = ctx.getString(R.string.common_saved), onError = { Toasts.show(errorText(it)); busy = false }) {
                        val body = jsonOf(
                            "listen" to listen, "public_url" to publicUrl,
                            "trusted_proxies" to proxies.split('\n', ',').map { it.trim() }.filter { it.isNotEmpty() },
                            "allow_plain_http" to plain, "private_only" to privateOnly,
                        )
                        load(io { updateServer(body) })
                        busy = false
                    }
                }) { Text(stringResource(R.string.common_save)) }
            }
        }
    }

    if (setup) SetupDialog(onDismiss = { setup = false }) {
        setup = false
        busy = true
        scope.act(onError = { Toasts.show(errorText(it)); busy = false; key++ }) {
            load(io { updateServer(jsonOf("enabled" to true)) })
            busy = false
        }
    }
}

/** 访问地址：监听在通配地址时列出本机的局域网 IPv4。 */
private fun addresses(ctx: Context, s: ServerStatus): List<String> {
    if (s.publicUrl.isNotEmpty()) return listOf(s.publicUrl)
    val i = s.listen.lastIndexOf(':')
    val host = if (i >= 0) s.listen.substring(0, i) else s.listen
    val port = if (i >= 0) s.listen.substring(i + 1) else "7800"
    if (host.isNotEmpty() && host != "0.0.0.0" && host != "::" && host != "[::]") return listOf("http://$host:$port")
    val cm = ctx.getSystemService(ConnectivityManager::class.java)
    val lp = cm.getLinkProperties(cm.activeNetwork) ?: return listOf("http://127.0.0.1:$port")
    return lp.linkAddresses.map { it.address }.filterIsInstance<Inet4Address>().map { "http://${it.hostAddress}:$port" }
        .ifEmpty { listOf("http://127.0.0.1:$port") }
}

/**
 * Web 端初始化（spec §10.3）：本机所有者经进程内通道 POST /setup 直接拿到两步验证密钥（不需要初始化令牌），
 * 用验证器 App 绑定后 POST /setup/confirm 得到恢复码（只显示一次）。
 */
@Composable
private fun SetupDialog(onDismiss: () -> Unit, onFinished: () -> Unit) {
    val ctx = LocalContext.current
    val scope = rememberCoroutineScope()
    var stage by remember { mutableIntStateOf(0) }
    var username by remember { mutableStateOf("admin") }
    var password by remember { mutableStateOf("") }
    var password2 by remember { mutableStateOf("") }
    var userId by remember { mutableStateOf(0L) }
    var secret by remember { mutableStateOf("") }
    var uri by remember { mutableStateOf("") }
    var code by remember { mutableStateOf("") }
    var codes by remember { mutableStateOf<List<String>>(emptyList()) }
    var busy by remember { mutableStateOf(false) }
    var err by remember { mutableStateOf<String?>(null) }

    AlertDialog(
        onDismissRequest = {},
        title = { Text(stringResource(R.string.setup_title)) },
        text = {
            Column(Modifier.verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(10.dp), horizontalAlignment = Alignment.CenterHorizontally) {
                when (stage) {
                    0 -> {
                        Text(stringResource(R.string.setup_account_hint), style = MaterialTheme.typography.bodySmall)
                        OutlinedTextField(username, { username = it.trim() }, label = { Text(stringResource(R.string.remotes_username)) }, singleLine = true, modifier = Modifier.fillMaxWidth())
                        SecretField(password, { password = it }, stringResource(R.string.setup_password), supporting = stringResource(R.string.setup_password_rule))
                        SecretField(password2, { password2 = it }, stringResource(R.string.setup_password2),
                            isError = password2.isNotEmpty() && password2 != password)
                    }
                    1 -> {
                        Text(stringResource(R.string.setup_totp_hint), style = MaterialTheme.typography.bodySmall)
                        if (uri.isNotEmpty()) QrImage(uri, 180)
                        Text(secret.chunked(4).joinToString(" "), style = MonoStyle)
                        TextButton(onClick = { copyText(ctx, secret, sensitive = true); Toasts.show(ctx.getString(R.string.common_copied)) }) {
                            Text(stringResource(R.string.setup_copy_secret))
                        }
                        OutlinedTextField(code, { code = it.filter(Char::isDigit).take(6) }, label = { Text(stringResource(R.string.remotes_code)) }, singleLine = true,
                            keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.NumberPassword), modifier = Modifier.fillMaxWidth())
                    }
                    else -> {
                        Text(stringResource(R.string.setup_codes_hint), style = MaterialTheme.typography.bodySmall, color = StatusColors.warning)
                        Text(codes.joinToString("\n"), style = MonoStyle)
                        TextButton(onClick = { copyText(ctx, codes.joinToString("\n"), sensitive = true); Toasts.show(ctx.getString(R.string.common_copied)) }) {
                            Text(stringResource(R.string.common_copy))
                        }
                    }
                }
                err?.let { Text(it, color = MaterialTheme.colorScheme.error) }
            }
        },
        confirmButton = {
            TextButton(enabled = !busy && when (stage) {
                0 -> username.isNotEmpty() && password.length >= 10 && password == password2
                1 -> code.length == 6
                else -> true
            }, onClick = {
                err = null
                if (stage == 2) {
                    onFinished(); return@TextButton
                }
                busy = true
                scope.act(onError = { err = errorText(it); busy = false }) {
                    if (stage == 0) {
                        val r = io { post("/setup", jsonOf("username" to username, "password" to password)) }
                        userId = r["user_id"].long
                        secret = r["secret"].str
                        uri = r["otpauth_uri"].str
                        stage = 1
                    } else {
                        val r = io { post("/setup/confirm", jsonOf("user_id" to userId, "code" to code)) }
                        codes = r["recovery_codes"].strings
                        stage = 2
                    }
                    busy = false
                }
            }) { Text(stringResource(if (stage == 2) R.string.setup_finish else R.string.common_continue)) }
        },
        dismissButton = { if (stage < 2) TextButton(onClick = onDismiss) { Text(stringResource(R.string.common_cancel)) } },
    )
}
