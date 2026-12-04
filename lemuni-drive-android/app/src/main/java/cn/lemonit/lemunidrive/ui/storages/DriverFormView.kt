package cn.lemonit.lemunidrive.ui.storages

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.ExpandLess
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
import androidx.compose.ui.unit.dp
import cn.lemonit.lemunidrive.R
import cn.lemonit.lemunidrive.core.Field
import cn.lemonit.lemunidrive.logic.DriverForm
import cn.lemonit.lemunidrive.ui.common.InfoTip
import cn.lemonit.lemunidrive.ui.common.SecretField
import cn.lemonit.lemunidrive.ui.common.isZh
import kotlinx.serialization.json.JsonObject

/**
 * 按驱动声明的字段（/drivers 的 fields）通用渲染表单，不为某个驱动写死字段（docs/spec.md §6）。
 * 说明文字进「i」气泡；高级字段折叠；密钥字段已设置时留空表示保持原值。
 */
@Composable
fun DriverFormView(
    fields: List<Field>,
    values: Map<String, Any?>,
    errors: Map<String, DriverForm.FieldError>,
    onChange: (String, Any?) -> Unit,
    original: JsonObject? = null,
    hideFromAuth: Boolean = true,
) {
    val zh = isZh()
    val visible = DriverForm.visibleFields(fields, values).filter { !(hideFromAuth && it.fromAuth) }
    val basic = visible.filter { !it.advanced }
    val advanced = visible.filter { it.advanced }
    var showAdvanced by rememberSaveable { mutableStateOf(false) }
    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
        basic.forEach { FieldInput(it, values[it.key], errors[it.key], original, zh) { v -> onChange(it.key, v) } }
        if (advanced.isNotEmpty()) {
            Row(
                Modifier.fillMaxWidth().clickable { showAdvanced = !showAdvanced }.padding(vertical = 8.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(stringResource(R.string.storages_advanced), style = MaterialTheme.typography.labelLarge, color = MaterialTheme.colorScheme.primary, modifier = Modifier.weight(1f))
                Icon(if (showAdvanced) Icons.Outlined.ExpandLess else Icons.Outlined.ExpandMore, null, tint = MaterialTheme.colorScheme.primary)
            }
            if (showAdvanced) advanced.forEach { FieldInput(it, values[it.key], errors[it.key], original, zh) { v -> onChange(it.key, v) } }
        }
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
                isError = errText != null, supporting = errText,
            )
            if (trailingInfo != null) Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.End) { trailingInfo() }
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
