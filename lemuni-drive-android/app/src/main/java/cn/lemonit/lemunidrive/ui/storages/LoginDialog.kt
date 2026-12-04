package cn.lemonit.lemunidrive.ui.storages

import android.content.ActivityNotFoundException
import android.content.Intent
import android.net.Uri
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.OpenInNew
import androidx.compose.material.icons.outlined.CheckCircle
import androidx.compose.material.icons.outlined.ContentCopy
import androidx.compose.material.icons.outlined.WarningAmber
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import cn.lemonit.lemunidrive.R
import cn.lemonit.lemunidrive.core.AuthStep
import cn.lemonit.lemunidrive.core.loginPoll
import cn.lemonit.lemunidrive.core.loginStart
import cn.lemonit.lemunidrive.logic.DriverForm
import cn.lemonit.lemunidrive.logic.Format
import cn.lemonit.lemunidrive.logic.WebLogin
import cn.lemonit.lemunidrive.ui.common.QrImage
import cn.lemonit.lemunidrive.ui.common.copyText
import cn.lemonit.lemunidrive.ui.common.errorText
import cn.lemonit.lemunidrive.ui.common.io
import cn.lemonit.lemunidrive.ui.theme.StatusColors
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import java.time.Duration
import java.time.Instant

/**
 * 交互授权（扫码、设备码、粘贴 Cookie / 令牌、内嵌官方登录页，vfs.Authenticator）：
 * 按 AuthStep 渲染并按 poll_after 轮询；webview 步骤打开 [WebLoginDialog]，判定成功后提交一次。
 * 粘贴类方式（Cookie、令牌）在 input 步骤里粘贴；input 步骤带 url 时提供「打开授权页」。
 * 已保存的存储给 storageId，新存储给 driver 与登录前的配置（如登录方式）；成功时回调 onDone(session, 账号显示名)。
 */
@Composable
fun LoginDialog(storageId: Long?, driver: String?, config: Map<String, Any?>?, title: String, onDismiss: () -> Unit, onDone: (session: String, account: String) -> Unit) {
    val ctx = LocalContext.current
    val scope = rememberCoroutineScope()
    var session by remember { mutableStateOf("") }
    var step by remember { mutableStateOf<AuthStep?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var busy by remember { mutableStateOf(false) }
    var attempt by remember { mutableIntStateOf(0) }
    var webview by remember { mutableStateOf<WebLogin.Spec?>(null) }
    val inputs = remember { mutableStateMapOf<String, Any?>() }
    var now by remember { mutableStateOf(Instant.now()) }
    var tick by remember { mutableIntStateOf(0) }

    fun apply(s: AuthStep) {
        step = s
        tick++
        when (s.kind) {
            "input" -> {
                inputs.clear(); inputs.putAll(DriverForm.initialValues(s.fields))
            }
            "webview" -> {
                val spec = WebLogin.Spec.from(s.raw)
                if (spec.isValid) webview = spec else error = ctx.getString(R.string.login_webview_invalid)
            }
            "done" -> onDone(session, s.account)
        }
    }

    suspend fun poll(data: JsonObject = JsonObject(emptyMap())) {
        try {
            val s = io { loginPoll(storageId, session, data) }
            apply(s)
        } catch (e: Throwable) {
            error = errorText(e)
        }
    }

    // 开始（以及「重新开始」）
    LaunchedEffect(attempt) {
        error = null
        step = null
        session = ""
        webview = null
        try {
            val (sid, s) = io { loginStart(storageId, driver, config) }
            session = sid
            apply(s)
        } catch (e: Throwable) {
            error = errorText(e)
        }
    }

    // 扫码 / 设备码：按 poll_after 轮询
    LaunchedEffect(tick) {
        val s = step ?: return@LaunchedEffect
        if (s.kind != "qrcode" && s.kind != "url") return@LaunchedEffect
        delay(Format.pollDelayMs(s.pollAfter))
        poll()
    }
    LaunchedEffect(Unit) {
        while (true) {
            now = Instant.now(); delay(1000)
        }
    }

    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(title) },
        text = {
            Column(
                Modifier.fillMaxWidth().heightIn(min = 160.dp).verticalScroll(rememberScrollState()),
                horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                val s = step
                when {
                    error != null -> Message(Icons.Outlined.WarningAmber, error!!, MaterialTheme.colorScheme.error)
                    s == null -> CircularProgressIndicator()
                    s.kind == "qrcode" -> {
                        if (s.qrContent.isNotEmpty()) QrImage(s.qrContent, 200)
                        val scanned = s.status == "scanned"
                        Text(
                            stringResource(if (scanned) R.string.login_scanned else R.string.login_scan_hint),
                            color = if (scanned) StatusColors.success else MaterialTheme.colorScheme.onSurface, textAlign = TextAlign.Center,
                        )
                        if (s.message.isNotEmpty()) Text(s.message, style = MaterialTheme.typography.bodySmall, textAlign = TextAlign.Center)
                        // 手机上扫不了自己屏幕上的码：二维码内容是网址时可以直接交给对应 App 打开
                        if (WebLogin.webUrl(s.qrContent) != null) OutlinedButton(onClick = { openUrl(ctx, s.qrContent) }) {
                            Icon(Icons.AutoMirrored.Outlined.OpenInNew, null, Modifier.size(18.dp))
                            Text(stringResource(R.string.login_open_in_app), modifier = Modifier.padding(start = 8.dp))
                        }
                        s.expiresAt?.let { exp ->
                            val left = Duration.between(now, exp).seconds.coerceAtLeast(0)
                            Text(stringResource(R.string.login_expires_in, left), style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                        }
                    }
                    s.kind == "url" -> {
                        Text(s.message.ifEmpty { stringResource(R.string.login_open_url_hint) }, textAlign = TextAlign.Center)
                        if (s.userCode.isNotEmpty()) Row(verticalAlignment = Alignment.CenterVertically) {
                            Text(s.userCode, style = MaterialTheme.typography.headlineSmall)
                            TextButton(onClick = { copyText(ctx, s.userCode) }) { Icon(Icons.Outlined.ContentCopy, stringResource(R.string.common_copy)) }
                        }
                        if (WebLogin.webUrl(s.url) != null) Button(onClick = { openUrl(ctx, s.url) }) { Text(stringResource(R.string.login_open_url)) }
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            CircularProgressIndicator(Modifier.size(14.dp), strokeWidth = 2.dp)
                            Text(stringResource(R.string.login_waiting), style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(start = 8.dp))
                        }
                    }
                    s.kind == "input" -> {
                        if (s.message.isNotEmpty()) Text(s.message, style = MaterialTheme.typography.bodySmall)
                        if (WebLogin.webUrl(s.url) != null) OutlinedButton(onClick = { openUrl(ctx, s.url) }) {
                            Icon(Icons.AutoMirrored.Outlined.OpenInNew, null, Modifier.size(18.dp))
                            Text(stringResource(R.string.login_open_auth_page), modifier = Modifier.padding(start = 8.dp))
                        }
                        DriverFormView(s.fields, inputs, emptyMap(), { k, v -> inputs[k] = v }, hideFromAuth = false)
                    }
                    s.kind == "webview" -> {
                        Text(s.message.ifEmpty { stringResource(R.string.login_webview_hint) }, textAlign = TextAlign.Center)
                        if (webview == null) Button(onClick = { webview = WebLogin.Spec.from(s.raw) }) { Text(stringResource(R.string.login_open_page)) }
                        if (busy) CircularProgressIndicator()
                    }
                    s.kind == "done" -> Message(Icons.Outlined.CheckCircle, stringResource(R.string.login_ok), StatusColors.success)
                    s.kind == "expired" -> Message(Icons.Outlined.WarningAmber, stringResource(R.string.login_expired), MaterialTheme.colorScheme.error)
                    else -> Message(Icons.Outlined.WarningAmber, s.message.ifEmpty { stringResource(R.string.login_failed) }, MaterialTheme.colorScheme.error)
                }
            }
        },
        confirmButton = {
            val s = step
            when {
                s?.kind == "input" -> TextButton(enabled = !busy, onClick = {
                    busy = true
                    scope.launch {
                        val data = JsonObject(inputs.mapValues { (_, v) -> JsonPrimitive(v?.toString().orEmpty()) })
                        poll(data)
                        busy = false
                    }
                }) { Text(stringResource(R.string.common_continue)) }
                error != null || s?.kind in setOf("qrcode", "expired", "failed", "webview") ->
                    TextButton(onClick = { attempt++ }) { Text(stringResource(R.string.login_restart)) }
                else -> {}
            }
        },
        dismissButton = { TextButton(onClick = onDismiss) { Text(stringResource(if (step?.kind == "done") R.string.common_close else R.string.common_cancel)) } },
    )

    webview?.let { spec ->
        WebLoginDialog(
            spec,
            onResult = { data ->
                webview = null
                busy = true
                scope.launch {
                    poll(data)
                    busy = false
                }
            },
            onCancel = { timeout ->
                webview = null
                if (timeout) error = ctx.getString(R.string.login_timeout)
            },
        )
    }
}

@Composable
private fun Message(icon: androidx.compose.ui.graphics.vector.ImageVector, text: String, color: androidx.compose.ui.graphics.Color) {
    Icon(icon, null, tint = color, modifier = Modifier.size(40.dp))
    Text(text, textAlign = TextAlign.Center)
}

private fun openUrl(ctx: android.content.Context, url: String) {
    try {
        ctx.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(url)))
    } catch (_: ActivityNotFoundException) {
    }
}
