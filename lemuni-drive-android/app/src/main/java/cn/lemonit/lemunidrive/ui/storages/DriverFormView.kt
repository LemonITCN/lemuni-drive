package cn.lemonit.lemunidrive.ui.storages

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.CheckCircle
import androidx.compose.material.icons.outlined.ExpandLess
import androidx.compose.material.icons.outlined.WarningAmber
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material.icons.outlined.ExpandMore
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.ExposedDropdownMenuBox
import androidx.compose.material3.ExposedDropdownMenuDefaults
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.MenuAnchorType
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import cn.lemonit.lemunidrive.R
import cn.lemonit.lemunidrive.core.Field
import cn.lemonit.lemunidrive.logic.DriverForm
import cn.lemonit.lemunidrive.ui.common.InfoTip
import cn.lemonit.lemunidrive.ui.common.SecretField
import cn.lemonit.lemunidrive.ui.common.isZh
import cn.lemonit.lemunidrive.ui.theme.StatusColors
import kotlinx.serialization.json.JsonObject

/**
 * 登录按钮与状态（docs/desktop.md §6.1.1）：放在登录方式下拉的右边同一行，文字随方式变化，右边是状态。
 */
class LoginBar(
    val label: String,
    /** 按钮图标（随登录动作：扫码、官方登录页、粘贴、设备码、授权）。 */
    val icon: androidx.compose.ui.graphics.vector.ImageVector? = null,
    val state: DriverForm.LoginState,
    val account: String,
    val busy: Boolean,
    val onClick: () -> Unit,
)

/**
 * 按驱动声明的字段（/drivers 的 fields）通用渲染表单，不为某个驱动写死字段（docs/spec.md §6）。
 * 说明文字进「i」气泡（没有说明的字段不显示「i」）；高级字段折叠；密钥字段已设置时留空表示保持原值。
 * from_auth 字段（Cookie、令牌、账号名等）由登录流程写入，不画输入框（docs/drivers.md §3.3）；
 * 登录步骤里要用户粘贴的字段用 hideFromAuth=false 渲染。
 * [loginKey] 是登录方式字段的 key：[login] 画在它的右边；驱动只有一种登录方式（loginKey 为空）时画在表单最上面。
 */
@Composable
fun DriverFormView(
    fields: List<Field>,
    values: Map<String, Any?>,
    errors: Map<String, DriverForm.FieldError>,
    onChange: (String, Any?) -> Unit,
    original: JsonObject? = null,
    hideFromAuth: Boolean = true,
    loginKey: String = "",
    login: LoginBar? = null,
) {
    val zh = isZh()
    val visible = DriverForm.visibleFields(fields, values).filter { !(hideFromAuth && it.fromAuth) }
    val basic = visible.filter { !it.advanced }
    val advanced = visible.filter { it.advanced }
    var showAdvanced by rememberSaveable { mutableStateOf(false) }

    @Composable
    fun field(f: Field) {
        if (login != null && loginKey.isNotEmpty() && f.key == loginKey) {
            WithLogin(login) { FieldInput(f, values[f.key], errors[f.key], original, zh) { v -> onChange(f.key, v) } }
        } else {
            FieldInput(f, values[f.key], errors[f.key], original, zh) { v -> onChange(f.key, v) }
        }
    }

    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
        if (login != null && (loginKey.isEmpty() || visible.none { it.key == loginKey })) {
            Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                LoginButton(login)
                LoginStatus(login, Modifier.weight(1f))
            }
        }
        basic.forEach { field(it) }
        if (advanced.isNotEmpty()) {
            Row(
                Modifier.fillMaxWidth().clickable { showAdvanced = !showAdvanced }.padding(vertical = 8.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(stringResource(R.string.storages_advanced), style = MaterialTheme.typography.labelLarge, color = MaterialTheme.colorScheme.primary, modifier = Modifier.weight(1f))
                Icon(if (showAdvanced) Icons.Outlined.ExpandLess else Icons.Outlined.ExpandMore, null, tint = MaterialTheme.colorScheme.primary)
            }
            if (showAdvanced) advanced.forEach { field(it) }
        }
    }
}

/** 登录方式下拉 + 登录按钮 + 状态：宽屏同一行；手机上按钮仍紧跟下拉，状态放在下一行右对齐。 */
@Composable
private fun WithLogin(login: LoginBar, field: @Composable () -> Unit) {
    BoxWithConstraints(Modifier.fillMaxWidth()) {
        if (maxWidth >= 520.dp) {
            Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                Box(Modifier.weight(1f)) { field() }
                LoginButton(login)
                LoginStatus(login, Modifier.widthIn(max = 220.dp))
            }
        } else {
            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Box(Modifier.weight(1f)) { field() }
                    LoginButton(login)
                }
                LoginStatus(login, Modifier.fillMaxWidth(), end = true)
            }
        }
    }
}

@Composable
private fun LoginButton(login: LoginBar) {
    Button(onClick = login.onClick, enabled = !login.busy, contentPadding = PaddingValues(horizontal = 16.dp)) {
        if (login.busy) CircularProgressIndicator(Modifier.size(16.dp), strokeWidth = 2.dp, color = MaterialTheme.colorScheme.onPrimary)
        else {
            login.icon?.let { Icon(it, null, modifier = Modifier.size(18.dp).padding(end = 6.dp)) }
            Text(login.label, maxLines = 1)
        }
    }
}

@Composable
private fun LoginStatus(login: LoginBar, modifier: Modifier = Modifier, end: Boolean = false) {
    val (icon, color, text) = when (login.state) {
        DriverForm.LoginState.LOGGED_IN -> Triple(
            Icons.Outlined.CheckCircle, StatusColors.success,
            if (login.account.isNotEmpty()) stringResource(R.string.storages_logged_in_as, login.account) else stringResource(R.string.storages_logged_in),
        )
        DriverForm.LoginState.NEEDS_RELOGIN -> Triple(Icons.Outlined.WarningAmber, MaterialTheme.colorScheme.error, stringResource(R.string.storages_needs_login))
        DriverForm.LoginState.NOT_LOGGED_IN -> Triple(null, MaterialTheme.colorScheme.onSurfaceVariant, stringResource(R.string.storages_not_logged_in))
    }
    Row(modifier, verticalAlignment = Alignment.CenterVertically, horizontalArrangement = if (end) Arrangement.End else Arrangement.Start) {
        if (icon != null) Icon(icon, null, tint = color, modifier = Modifier.size(16.dp))
        Text(
            text, color = color, style = MaterialTheme.typography.bodyMedium, maxLines = 1, overflow = TextOverflow.Ellipsis,
            modifier = Modifier.padding(start = if (icon != null) 6.dp else 0.dp),
        )
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun FieldInput(f: Field, value: Any?, error: DriverForm.FieldError?, original: JsonObject?, zh: Boolean, onChange: (Any?) -> Unit) {
    val label = f.label(zh) + if (f.required && f.type != "bool") " *" else ""
    val help = f.help(zh)
    val errText = when (error) {
        DriverForm.FieldError.REQUIRED -> stringResource(R.string.form_required)
        DriverForm.FieldError.NUMBER -> stringResource(R.string.form_number)
        DriverForm.FieldError.REENTER -> stringResource(R.string.form_reenter)
        null -> null
    }
    val trailingInfo: (@Composable () -> Unit)? = if (help.isNotEmpty()) ({ InfoTip(help, f.label(zh)) }) else null
    val str = value as? String ?: value?.toString().orEmpty()
    when {
        f.type == "bool" -> Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
            Text(f.label(zh), modifier = Modifier.weight(1f), style = MaterialTheme.typography.bodyLarge)
            trailingInfo?.invoke()
            Switch(checked = value == true || value == "true", onCheckedChange = { onChange(it) })
        }
        f.type == "select" -> {
            var open by remember { mutableStateOf(false) }
            val selected = f.options.firstOrNull { it.value == str }
            ExposedDropdownMenuBox(expanded = open, onExpandedChange = { open = it }) {
                OutlinedTextField(
                    value = selected?.let { if (zh) it.label else it.labelEn.ifEmpty { it.label } } ?: str,
                    onValueChange = {}, readOnly = true, label = { Text(label) }, isError = errText != null,
                    supportingText = errText?.let { { Text(it) } },
                    trailingIcon = {
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            trailingInfo?.invoke()
                            ExposedDropdownMenuDefaults.TrailingIcon(open)
                        }
                    },
                    modifier = Modifier.fillMaxWidth().menuAnchor(MenuAnchorType.PrimaryNotEditable),
                )
                ExposedDropdownMenu(expanded = open, onDismissRequest = { open = false }) {
                    f.options.forEach { o ->
                        DropdownMenuItem(text = { Text(if (zh) o.label else o.labelEn.ifEmpty { o.label }) }, onClick = { open = false; onChange(o.value) })
                    }
                }
            }
        }
        f.secret || f.type == "password" -> {
            val wasSet = DriverForm.isSecretSet(original?.get(f.key))
            SecretField(
                str, { onChange(it) }, label,
                placeholder = if (wasSet) stringResource(R.string.form_secret_set) else f.placeholder.ifEmpty { null },
                isError = errText != null, supporting = errText, info = trailingInfo,
            )
        }
        else -> OutlinedTextField(
            value = str, onValueChange = { onChange(it) }, label = { Text(label) },
            placeholder = f.placeholder.takeIf { it.isNotEmpty() }?.let { { Text(it) } },
            singleLine = f.type != "textarea", minLines = if (f.type == "textarea") 3 else 1,
            isError = errText != null, supportingText = errText?.let { { Text(it) } },
            trailingIcon = trailingInfo,
            keyboardOptions = KeyboardOptions(keyboardType = if (f.type == "number") KeyboardType.Number else KeyboardType.Text, autoCorrectEnabled = false),
            modifier = Modifier.fillMaxWidth(),
        )
    }
}
