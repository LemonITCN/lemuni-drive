package cn.lemonit.lemunidrive.ui.settings

import android.content.Intent
import android.net.Uri
import android.os.Build
import android.provider.Settings
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Refresh
import androidx.compose.material3.Button
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableLongStateOf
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
import cn.lemonit.lemunidrive.core.bool
import cn.lemonit.lemunidrive.core.get
import cn.lemonit.lemunidrive.core.int
import cn.lemonit.lemunidrive.core.jsonOf
import cn.lemonit.lemunidrive.core.settings
import cn.lemonit.lemunidrive.core.str
import cn.lemonit.lemunidrive.core.updateSettings
import cn.lemonit.lemunidrive.logic.Format
import cn.lemonit.lemunidrive.transfer.FileCache
import cn.lemonit.lemunidrive.ui.common.ErrorState
import cn.lemonit.lemunidrive.ui.common.FormColumn
import cn.lemonit.lemunidrive.ui.common.InfoTip
import cn.lemonit.lemunidrive.ui.common.Loading
import cn.lemonit.lemunidrive.ui.common.act
import cn.lemonit.lemunidrive.ui.common.errorText
import cn.lemonit.lemunidrive.ui.common.io
import cn.lemonit.lemunidrive.ui.storages.SwitchRow
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.JsonObject

/** 设置 → 高级：内核设置（回收站保留天数、并发、日志级别、时区、是否允许账号添加存储）。 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun AdvancedSettingsScreen(navigationIcon: (@Composable () -> Unit)? = null) {
    val ctx = LocalContext.current
    val scope = rememberCoroutineScope()
    var data by remember { mutableStateOf<JsonObject?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var key by remember { mutableIntStateOf(0) }
    var trashDays by remember { mutableStateOf("") }
    var concurrency by remember { mutableStateOf("") }
    var timezone by remember { mutableStateOf("") }
    var logLevel by remember { mutableStateOf("info") }
    var allowUser by remember { mutableStateOf(true) }
    var busy by remember { mutableStateOf(false) }

    LaunchedEffect(key) {
        error = null
        try {
            val d = io { settings() }
            data = d
            trashDays = d["trash_retention_days"].int.toString()
            concurrency = d["task_concurrency"].int.toString()
            timezone = d["timezone"].str
            logLevel = d["log_level"].str.ifEmpty { "info" }
            allowUser = d["allow_user_storages"]?.bool ?: true
        } catch (e: Throwable) {
            error = errorText(e)
        }
    }

    Scaffold(topBar = {
        TopAppBar(
            title = { Text(stringResource(R.string.settings_advanced)) },
            navigationIcon = { navigationIcon?.invoke() },
            actions = { IconButton(onClick = { key++ }) { Icon(Icons.Outlined.Refresh, stringResource(R.string.common_refresh)) } },
        )
    }) { pad ->
        when {
            data == null && error != null -> ErrorState(error!!, { key++ }, Modifier.padding(pad))
            data == null -> Loading(Modifier.padding(pad))
            else -> FormColumn(Modifier.padding(pad)) {
                OutlinedTextField(
                    trashDays, { trashDays = it.filter(Char::isDigit).take(5) }, label = { Text(stringResource(R.string.settings_trash_days)) }, singleLine = true,
                    supportingText = { Text(stringResource(R.string.settings_trash_days_hint)) },
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number), modifier = Modifier.fillMaxWidth(),
                )
                OutlinedTextField(
                    concurrency, { concurrency = it.filter(Char::isDigit).take(2) }, label = { Text(stringResource(R.string.settings_concurrency)) }, singleLine = true,
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number), modifier = Modifier.fillMaxWidth(),
                )
                OutlinedTextField(
                    timezone, { timezone = it.trim() }, label = { Text(stringResource(R.string.settings_timezone)) }, singleLine = true,
                    placeholder = { Text(java.util.TimeZone.getDefault().id) }, modifier = Modifier.fillMaxWidth(),
                )
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Text(stringResource(R.string.settings_log_level), modifier = Modifier.weight(1f), style = MaterialTheme.typography.bodyLarge)
                    var open by remember { mutableStateOf(false) }
                    Box {
                        OutlinedButton(onClick = { open = true }) { Text(logLevel) }
                        DropdownMenu(open, { open = false }) {
                            listOf("debug", "info", "warn", "error").forEach { l -> DropdownMenuItem(text = { Text(l) }, onClick = { open = false; logLevel = l }) }
                        }
                    }
                }
                SwitchRow(stringResource(R.string.settings_allow_user_storages), allowUser, stringResource(R.string.settings_allow_user_storages_info)) { allowUser = it }
                Button(enabled = !busy, modifier = Modifier.fillMaxWidth(), onClick = {
                    busy = true
                    scope.act(ok = ctx.getString(R.string.common_saved), onError = { error = null; busy = false; cn.lemonit.lemunidrive.ui.common.Toasts.show(errorText(it)) }) {
                        val body = jsonOf(
                            "trash_retention_days" to trashDays.toIntOrNull(), "task_concurrency" to concurrency.toIntOrNull()?.coerceIn(1, 16),
                            "timezone" to timezone, "log_level" to logLevel, "allow_user_storages" to allowUser,
                        )
                        data = io { updateSettings(body) }
                        busy = false
                    }
                }) { Text(stringResource(R.string.common_save)) }
            }
        }
    }
}

/** 设置 → 通用：本 App 的预览缓存、语言与通知（跳系统设置）。 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun GeneralSettingsScreen(navigationIcon: (@Composable () -> Unit)? = null) {
    val ctx = LocalContext.current
    val scope = rememberCoroutineScope()
    var cacheSize by remember { mutableLongStateOf(-1L) }
    LaunchedEffect(Unit) { cacheSize = withContext(Dispatchers.IO) { FileCache.size(ctx) } }
    Scaffold(topBar = {
        TopAppBar(title = { Text(stringResource(R.string.settings_general)) }, navigationIcon = { navigationIcon?.invoke() })
    }) { pad ->
        FormColumn(Modifier.padding(pad)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text(
                    stringResource(R.string.settings_cache, if (cacheSize < 0) "…" else Format.size(cacheSize)),
                    modifier = Modifier.weight(1f), style = MaterialTheme.typography.bodyLarge,
                )
                InfoTip(stringResource(R.string.settings_cache_info))
                OutlinedButton(onClick = {
                    scope.act(ok = ctx.getString(R.string.settings_cache_cleared)) {
                        withContext(Dispatchers.IO) { FileCache.clear(ctx) }
                        cacheSize = 0
                    }
                }) { Text(stringResource(R.string.settings_clear)) }
            }
            if (Build.VERSION.SDK_INT >= 33) {
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Text(stringResource(R.string.settings_language), modifier = Modifier.weight(1f), style = MaterialTheme.typography.bodyLarge)
                    OutlinedButton(onClick = {
                        runCatching {
                            ctx.startActivity(Intent(Settings.ACTION_APP_LOCALE_SETTINGS, Uri.fromParts("package", ctx.packageName, null)))
                        }
                    }) { Text(stringResource(R.string.settings_open_system)) }
                }
            }
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text(stringResource(R.string.settings_notifications), modifier = Modifier.weight(1f), style = MaterialTheme.typography.bodyLarge)
                OutlinedButton(onClick = {
                    runCatching {
                        ctx.startActivity(Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS).putExtra(Settings.EXTRA_APP_PACKAGE, ctx.packageName))
                    }
                }) { Text(stringResource(R.string.settings_open_system)) }
            }
        }
    }
}
