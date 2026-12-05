package cn.lemonit.lemunidrive.ui.storages

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.VerifiedUser
import androidx.compose.material.icons.outlined.Devices
import androidx.compose.material.icons.outlined.ContentPaste
import androidx.compose.material.icons.outlined.Language
import androidx.compose.material.icons.outlined.QrCode2
import androidx.compose.material.icons.automirrored.outlined.ArrowBack
import androidx.compose.material.icons.automirrored.outlined.Login
import androidx.compose.material.icons.outlined.Add
import androidx.compose.material.icons.outlined.Block
import androidx.compose.material.icons.outlined.CheckCircleOutline
import androidx.compose.material.icons.outlined.Close
import androidx.compose.material.icons.outlined.Cloud
import androidx.compose.material.icons.outlined.Delete
import androidx.compose.material.icons.outlined.Edit
import androidx.compose.material.icons.outlined.NetworkCheck
import androidx.compose.material.icons.outlined.Refresh
import androidx.compose.material.icons.outlined.Storage
import androidx.compose.material3.Button
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FloatingActionButton
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.ListItem
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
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
import androidx.compose.runtime.mutableStateMapOf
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
import cn.lemonit.lemunidrive.core.DriverInfo
import cn.lemonit.lemunidrive.core.Kernel
import cn.lemonit.lemunidrive.core.StorageInfo
import cn.lemonit.lemunidrive.core.addStorage
import cn.lemonit.lemunidrive.core.drivers
import cn.lemonit.lemunidrive.core.get
import cn.lemonit.lemunidrive.core.jsonOf
import cn.lemonit.lemunidrive.core.removeStorage
import cn.lemonit.lemunidrive.core.storages
import cn.lemonit.lemunidrive.core.str
import cn.lemonit.lemunidrive.core.testStorage
import cn.lemonit.lemunidrive.core.toJson
import cn.lemonit.lemunidrive.core.updateStorage
import cn.lemonit.lemunidrive.logic.DriverForm
import cn.lemonit.lemunidrive.ui.common.Chip
import cn.lemonit.lemunidrive.ui.common.ConfirmDialog
import cn.lemonit.lemunidrive.ui.common.EmptyState
import cn.lemonit.lemunidrive.ui.common.ErrorState
import cn.lemonit.lemunidrive.ui.common.FormColumn
import cn.lemonit.lemunidrive.ui.common.InfoTip
import cn.lemonit.lemunidrive.ui.common.Loading
import cn.lemonit.lemunidrive.ui.common.SectionHeader
import cn.lemonit.lemunidrive.ui.common.Toasts
import cn.lemonit.lemunidrive.ui.common.act
import cn.lemonit.lemunidrive.ui.common.errorText
import cn.lemonit.lemunidrive.ui.common.io
import cn.lemonit.lemunidrive.ui.common.isZh
import cn.lemonit.lemunidrive.ui.files.OverflowMenu
import cn.lemonit.lemunidrive.ui.files.MenuAction
import cn.lemonit.lemunidrive.ui.theme.StatusColors

/** 从别处（侧栏「添加存储」）请求打开添加存储。 */
object StorageRequests {
    var add by androidx.compose.runtime.mutableStateOf(false)
}

/** 存储管理：列表与状态、添加（选驱动 → 按驱动表单填写 → 需要时交互登录）、编辑、测试、重新登录、停用、删除。 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun StoragesScreen(navigationIcon: (@Composable () -> Unit)? = null) {
    val ctx = LocalContext.current
    val scope = rememberCoroutineScope()
    var list by remember { mutableStateOf<List<StorageInfo>?>(null) }
    var drivers by remember { mutableStateOf<List<DriverInfo>>(emptyList()) }
    var error by remember { mutableStateOf<String?>(null) }
    var key by remember { mutableIntStateOf(0) }
    var editor by remember { mutableStateOf<EditorTarget?>(null) }
    var picking by remember { mutableStateOf(false) }
    var removing by remember { mutableStateOf<StorageInfo?>(null) }
    var relogin by remember { mutableStateOf<StorageInfo?>(null) }

    LaunchedEffect(key) {
        error = null
        try {
            if (drivers.isEmpty()) drivers = io { this.drivers() }
            list = io { storages() }
        } catch (e: Throwable) {
            error = errorText(e)
        }
    }
    LaunchedEffect(Unit) { Kernel.events.collect { if (it.type == "storage.status") key++ } }
    // 侧栏「添加存储」跳到这里时直接打开驱动选择
    LaunchedEffect(StorageRequests.add) {
        if (StorageRequests.add) {
            picking = true
            StorageRequests.add = false
        }
    }

    val zh = isZh()
    fun driverOf(id: String) = drivers.firstOrNull { it.id == id }

    Scaffold(
        topBar = {
            TopAppBar(
                title = { Text(stringResource(R.string.nav_storages)) },
                navigationIcon = { navigationIcon?.invoke() },
                actions = { IconButton(onClick = { key++ }) { Icon(Icons.Outlined.Refresh, stringResource(R.string.common_refresh)) } },
            )
        },
        floatingActionButton = { FloatingActionButton(onClick = { picking = true }) { Icon(Icons.Outlined.Add, stringResource(R.string.storages_add)) } },
    ) { pad ->
        val l = list
        Box(Modifier.padding(pad).fillMaxSize()) {
            when {
                l == null && error != null -> ErrorState(error!!, { key++ })
                l == null -> Loading()
                l.isEmpty() -> EmptyState(Icons.Outlined.Storage, stringResource(R.string.storages_empty)) {
                    Button(onClick = { picking = true }) { Text(stringResource(R.string.storages_add)) }
                }
                else -> LazyColumn(Modifier.fillMaxSize()) {
                    items(l, key = { it.id }) { s ->
                        val d = driverOf(s.driver)
                        ListItem(
                            modifier = Modifier.clickable { editor = EditorTarget(d ?: return@clickable, s) },
                            leadingContent = { Icon(if (d?.group == "netdisk" || d?.group == "object") Icons.Outlined.Cloud else Icons.Outlined.Storage, null, tint = MaterialTheme.colorScheme.primary) },
                            headlineContent = { Text(s.name, maxLines = 1, overflow = TextOverflow.Ellipsis) },
                            supportingContent = {
                                Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                                    val acc = d?.let { DriverForm.accountOf(it, s.config) }.orEmpty()
                                    Text((d?.name(zh) ?: s.driver) + if (acc.isNotEmpty()) " · $acc" else "", style = MaterialTheme.typography.bodySmall)
                                    Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                                        when {
                                            s.disabled -> Chip(stringResource(R.string.storages_disabled), MaterialTheme.colorScheme.outline)
                                            s.needsLogin -> Chip(stringResource(R.string.storages_needs_login), MaterialTheme.colorScheme.error)
                                            s.status == "ok" || s.status.isEmpty() -> Chip(stringResource(R.string.storages_ok), StatusColors.success)
                                            else -> Chip(s.statusMessage.ifEmpty { s.status }, StatusColors.warning)
                                        }
                                        if (s.readOnly) Chip(stringResource(R.string.storages_read_only), MaterialTheme.colorScheme.onSurfaceVariant)
                                        if (s.hiddenFromAi) Chip(stringResource(R.string.storages_hidden_ai), MaterialTheme.colorScheme.onSurfaceVariant)
                                    }
                                }
                            },
                            trailingContent = {
                                OverflowMenu(
                                    listOfNotNull(
                                        d?.let { MenuAction(stringResource(R.string.common_edit), Icons.Outlined.Edit) { editor = EditorTarget(it, s) } },
                                        if (d?.auth != null) MenuAction(stringResource(R.string.storages_relogin), Icons.AutoMirrored.Outlined.Login) { relogin = s } else null,
                                        MenuAction(stringResource(R.string.storages_test), Icons.Outlined.NetworkCheck) {
                                            scope.act {
                                                val r = io { testStorage(s.id) }
                                                Toasts.show(r["message"].str.ifEmpty { ctx.getString(R.string.storages_test_ok) })
                                                key++
                                            }
                                        },
                                        MenuAction(
                                            stringResource(if (s.disabled) R.string.storages_enable else R.string.storages_disable),
                                            if (s.disabled) Icons.Outlined.CheckCircleOutline else Icons.Outlined.Block,
                                        ) { scope.act { io { updateStorage(s.id, jsonOf("disabled" to !s.disabled)) }; key++ } },
                                        MenuAction(stringResource(R.string.common_delete), Icons.Outlined.Delete) { removing = s },
                                    ),
                                )
                            },
                        )
                    }
                }
            }
        }
    }

    if (picking) DriverPicker(drivers, onDismiss = { picking = false }) { d -> picking = false; editor = EditorTarget(d, null) }
    editor?.let { t ->
        StorageEditor(
            t, existingNames = list.orEmpty().filter { it.id != t.storage?.id }.map { it.name.lowercase() }.toSet(),
            onDismiss = { editor = null }, onChanged = { key++ },
        ) {
            editor = null
            key++
        }
    }
    removing?.let { s ->
        ConfirmDialog(
            stringResource(R.string.storages_remove_title, s.name), stringResource(R.string.storages_remove_text),
            stringResource(R.string.common_delete), danger = true, onDismiss = { removing = null },
        ) { scope.act { io { removeStorage(s.id) }; key++ } }
    }
    relogin?.let { s ->
        LoginDialog(s.id, null, null, stringResource(R.string.storages_relogin) + " · " + s.name, onDismiss = { relogin = null }) { _, _ ->
            relogin = null
            Toasts.show(ctx.getString(R.string.login_ok))
            key++
        }
    }
}

private data class EditorTarget(val driver: DriverInfo, val storage: StorageInfo?)

private val groupOrder = listOf("netdisk", "object", "protocol", "local")

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun DriverPicker(drivers: List<DriverInfo>, onDismiss: () -> Unit, onPick: (DriverInfo) -> Unit) {
    val zh = isZh()
    var q by remember { mutableStateOf("") }
    val addable = drivers.filter { !it.hidden && it.id != "lemuni" }
    val filtered = addable.filter { q.isBlank() || (it.name + it.nameEn + it.id).contains(q.trim(), ignoreCase = true) }
    val groups = (groupOrder + filtered.map { it.group }.distinct().filter { it !in groupOrder }).mapNotNull { g ->
        filtered.filter { it.group == g }.takeIf { it.isNotEmpty() }?.let { g to it }
    }
    Dialog(onDismissRequest = onDismiss, properties = DialogProperties(usePlatformDefaultWidth = false)) {
        Surface(Modifier.fillMaxSize(), color = MaterialTheme.colorScheme.surface) {
            Column {
                TopAppBar(
                    title = { Text(stringResource(R.string.storages_choose_driver)) },
                    navigationIcon = { IconButton(onClick = onDismiss) { Icon(Icons.Outlined.Close, stringResource(R.string.common_close)) } },
                )
                OutlinedTextField(
                    q, { q = it }, singleLine = true, placeholder = { Text(stringResource(R.string.storages_search_driver)) },
                    modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 4.dp),
                )
                LazyColumn(Modifier.fillMaxSize()) {
                    groups.forEach { (g, ds) ->
                        item(key = "g-$g") {
                            SectionHeader(
                                when (g) {
                                    "netdisk" -> stringResource(R.string.driver_group_netdisk)
                                    "object" -> stringResource(R.string.driver_group_object)
                                    "protocol" -> stringResource(R.string.driver_group_protocol)
                                    "local" -> stringResource(R.string.driver_group_local)
                                    else -> stringResource(R.string.driver_group_other)
                                },
                            )
                        }
                        items(ds, key = { it.id }) { d ->
                            ListItem(
                                modifier = Modifier.clickable { onPick(d) },
                                leadingContent = { Icon(if (g == "netdisk" || g == "object") Icons.Outlined.Cloud else Icons.Outlined.Storage, null, tint = MaterialTheme.colorScheme.primary) },
                                headlineContent = { Text(d.name(zh)) },
                                supportingContent = { Text(d.id, style = MaterialTheme.typography.bodySmall) },
                            )
                        }
                    }
                }
            }
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun StorageEditor(t: EditorTarget, existingNames: Set<String>, onDismiss: () -> Unit, onChanged: () -> Unit, onSaved: () -> Unit) {
    val ctx = LocalContext.current
    val zh = isZh()
    val scope = rememberCoroutineScope()
    val d = t.driver
    val s = t.storage
    val editing = s != null
    val auth = d.auth
    var name by remember {
        mutableStateOf(s?.name ?: run {
            var n = d.id
            var i = 2
            while (n.lowercase() in existingNames) n = "${d.id}-${i++}"
            n
        })
    }
    var readOnly by remember { mutableStateOf(s?.readOnly ?: false) }
    var hiddenAi by remember { mutableStateOf(s?.hiddenFromAi ?: false) }
    // 本端没有 WebView 时不提供「官方登录页」这种方式（编辑时保留已保存的那一种）
    val savedMode = remember { if (s != null && auth != null) DriverForm.currentMode(auth, d.fields, DriverForm.initialValues(d.fields, s.config)) else "" }
    val fields = remember { DriverForm.formFields(d, webViewAvailable(ctx), savedMode.ifEmpty { null }) }
    val values = remember { mutableStateMapOf<String, Any?>().apply { putAll(DriverForm.initialValues(fields, s?.config)) } }
    var errors by remember { mutableStateOf<Map<String, DriverForm.FieldError>>(emptyMap()) }
    var nameErr by remember { mutableStateOf<String?>(null) }
    var err by remember { mutableStateOf<String?>(null) }
    var busy by remember { mutableStateOf(false) }
    // 新建：添加前登录完成的会话；编辑：本次已重新登录
    var authSession by remember { mutableStateOf("") }
    var loggedInNow by remember { mutableStateOf(false) }
    var account by remember { mutableStateOf(s?.let { DriverForm.accountOf(d, it.config) }.orEmpty()) }
    var login by remember { mutableStateOf(false) }
    var loginBusy by remember { mutableStateOf(false) }
    val needAuth = DriverForm.needsInteractiveAuth(auth, fields, values)
    val mode = DriverForm.currentMode(auth, fields, values)
    val modeChanged = editing && auth != null && mode != savedMode
    BackHandler(onBack = onDismiss)

    fun save() {
        err = null
        nameErr = if (DriverForm.validStorageName(name.trim())) null else ctx.getString(R.string.storages_name_rule)
        val built = DriverForm.build(fields, values, edit = editing, original = s?.config, authorized = authSession.isNotEmpty() || loggedInNow)
        errors = built.errors
        if (nameErr != null || built.errors.isNotEmpty()) return
        if (!editing && needAuth && authSession.isEmpty()) {
            err = ctx.getString(R.string.storages_need_login); return
        }
        busy = true
        scope.act(onError = { e -> err = errorText(e); busy = false }) {
            if (s != null) {
                val body = jsonOf(
                    "name" to name.trim().takeIf { it != s.name },
                    "config" to built.config.takeIf { it.isNotEmpty() }?.let { toJson(it) },
                    "read_only" to readOnly, "hidden_from_ai" to hiddenAi,
                )
                io { updateStorage(s.id, body) }
            } else {
                val body = jsonOf(
                    "name" to name.trim(), "driver" to d.id, "config" to toJson(built.config),
                    "read_only" to readOnly, "hidden_from_ai" to hiddenAi, "auth_session" to authSession.ifEmpty { null },
                )
                io { addStorage(body) }
            }
            busy = false
            Toasts.show(ctx.getString(R.string.common_saved))
            onSaved()
        }
    }

    fun startLogin() {
        err = null
        // 内核支持带未保存配置登录时（mode_actions 同批加入），换了方式也直接登录，不必先保存
        if (s == null || !modeChanged || DriverForm.supportsLoginWithConfig(auth)) {
            login = true; return
        }
        // 编辑时换了登录方式：重新登录按已保存的配置进行，先只保存登录方式
        loginBusy = true
        scope.act(onError = { e -> err = errorText(e); loginBusy = false }) {
            io { updateStorage(s.id, jsonOf("config" to toJson(mapOf(auth!!.modeField to mode)))) }
            loginBusy = false
            login = true
        }
    }

    val loginBar = if (needAuth) LoginBar(
        label = loginLabel(DriverForm.loginAction(auth, mode)), icon = loginIcon(DriverForm.loginAction(auth, mode)),
        state = DriverForm.loginState(editing, loggedInNow || authSession.isNotEmpty(), modeChanged, s?.needsLogin == true),
        account = account, busy = loginBusy, onClick = { startLogin() },
    ) else null

    Dialog(onDismissRequest = onDismiss, properties = DialogProperties(usePlatformDefaultWidth = false)) {
        Surface(Modifier.fillMaxSize(), color = MaterialTheme.colorScheme.surface) {
            Column {
                TopAppBar(
                    title = { Text(if (editing) s!!.name else stringResource(R.string.storages_add_title, d.name(zh))) },
                    navigationIcon = { IconButton(onClick = onDismiss) { Icon(Icons.AutoMirrored.Outlined.ArrowBack, stringResource(R.string.common_back)) } },
                    actions = { TextButton(enabled = !busy, onClick = { save() }) { Text(stringResource(R.string.common_save)) } },
                )
                HorizontalDivider()
                FormColumn(Modifier.weight(1f)) {
                    OutlinedTextField(
                        name, { name = it }, label = { Text(stringResource(R.string.storages_name)) }, singleLine = true,
                        isError = nameErr != null, supportingText = nameErr?.let { { Text(it) } },
                        trailingIcon = { InfoTip(stringResource(R.string.storages_name_hint), stringResource(R.string.storages_name)) },
                        modifier = Modifier.fillMaxWidth(),
                    )
                    DriverFormView(
                        fields, values, errors,
                        { k, v ->
                            values[k] = v
                            // 换了登录方式，之前的登录结果作废
                            if (k == auth?.modeField) {
                                authSession = ""; loggedInNow = false
                                if (s == null) account = ""
                            }
                        },
                        original = s?.config, loginKey = auth?.modeField.orEmpty(), login = loginBar,
                    )
                    SwitchRow(stringResource(R.string.storages_read_only), readOnly) { readOnly = it }
                    SwitchRow(stringResource(R.string.storages_hidden_ai), hiddenAi, info = stringResource(R.string.storages_hidden_ai_info)) { hiddenAi = it }
                    err?.let { Text(it, color = MaterialTheme.colorScheme.error) }
                    Button(onClick = { save() }, enabled = !busy, modifier = Modifier.fillMaxWidth()) { Text(stringResource(R.string.common_save)) }
                }
            }
        }
    }
    if (login) {
        LoginDialog(
            storageId = s?.id, driver = d.id,
            config = if (s == null || (modeChanged && DriverForm.supportsLoginWithConfig(auth))) DriverForm.authPrefill(fields, values) else null,
            title = loginLabel(DriverForm.loginAction(auth, mode)) + " · " + d.name(zh),
            onDismiss = { login = false },
        ) { sid, acc ->
            login = false
            if (acc.isNotEmpty()) account = acc
            if (s == null) authSession = sid else {
                loggedInNow = true
                Toasts.show(ctx.getString(R.string.login_ok))
                onChanged()
            }
        }
    }
}

/** 登录按钮文字（随登录方式变化）。 */
@Composable
fun loginLabel(a: DriverForm.LoginAction): String = stringResource(
    when (a) {
        DriverForm.LoginAction.QRCODE -> R.string.login_btn_qrcode
        DriverForm.LoginAction.WEBVIEW -> R.string.login_btn_webview
        DriverForm.LoginAction.COOKIE -> R.string.login_btn_cookie
        DriverForm.LoginAction.TOKEN -> R.string.login_btn_token
        DriverForm.LoginAction.DEVICE -> R.string.login_btn_device
        DriverForm.LoginAction.AUTHORIZE -> R.string.login_btn_authorize
    },
)

/** 登录按钮图标（与文字同一套动作）。 */
fun loginIcon(a: DriverForm.LoginAction): androidx.compose.ui.graphics.vector.ImageVector = when (a) {
    DriverForm.LoginAction.QRCODE -> androidx.compose.material.icons.Icons.Outlined.QrCode2
    DriverForm.LoginAction.WEBVIEW -> androidx.compose.material.icons.Icons.Outlined.Language
    DriverForm.LoginAction.COOKIE, DriverForm.LoginAction.TOKEN -> androidx.compose.material.icons.Icons.Outlined.ContentPaste
    DriverForm.LoginAction.DEVICE -> androidx.compose.material.icons.Icons.Outlined.Devices
    DriverForm.LoginAction.AUTHORIZE -> androidx.compose.material.icons.Icons.Outlined.VerifiedUser
}

@Composable
fun SwitchRow(label: String, checked: Boolean, info: String? = null, onChange: (Boolean) -> Unit) {
    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
        Text(label, modifier = Modifier.weight(1f), style = MaterialTheme.typography.bodyLarge)
        info?.let { InfoTip(it, label) }
        Switch(checked = checked, onCheckedChange = onChange)
    }
}
