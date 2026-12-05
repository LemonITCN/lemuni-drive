package cn.lemonit.lemunidrive.ui.files

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Info
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import cn.lemonit.lemunidrive.R
import cn.lemonit.lemunidrive.core.DeleteInfo
import cn.lemonit.lemunidrive.logic.Paths

/** 模拟回收站说明里最多列出几个存储名。 */
private const val MAX_STORAGE_NAMES = 3

/**
 * 删除确认框（docs/spec.md §8.3）：「移到回收站」（主）、「彻底删除」、「取消」。
 * [info] 为 null 表示 delete-info 调用失败：照样给两个按钮，但不显示保留天数与说明图标。
 * 回收站关闭（mode=off）时只有「彻底删除」；没有 purge 权限（can_purge=false）时没有「彻底删除」。
 * 有条目走 LemuniDrive 模拟的回收站时，「移到回收站」说明旁显示 i，点按展开说明；网盘自带回收站不显示。
 */
@Composable
fun DeleteConfirmDialog(
    paths: List<String>,
    info: DeleteInfo?,
    onDismiss: () -> Unit,
    onDelete: (permanent: Boolean) -> Unit,
    explainExpanded: Boolean = false,
) {
    val off = info?.trashOff == true
    val canPurge = info?.canPurge ?: true
    val canTrash = !off
    var explain by rememberSaveable { mutableStateOf(explainExpanded) }
    val title = if (paths.size == 1) stringResource(R.string.files_delete_one_title, Paths.name(paths[0]))
    else stringResource(R.string.files_delete_title, paths.size)

    AlertDialog(
        onDismissRequest = onDismiss,
        // 竖排的整宽按钮会把对话框撑到最宽：限制一下，平板上也不至于拉得很长
        modifier = Modifier.widthIn(max = 360.dp),
        title = { Text(title, maxLines = 3, overflow = TextOverflow.Ellipsis) },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                if (off) {
                    Text(stringResource(if (canPurge) R.string.files_delete_off else R.string.files_delete_off_no_purge))
                } else {
                    TrashLine(info, explain) { explain = !explain }
                    if (info != null && info.hasEmulated) {
                        AnimatedVisibility(explain) { EmulatedExplain(info) }
                    }
                    if (canPurge) Text(stringResource(R.string.files_delete_purge_text))
                }
            }
        },
        confirmButton = {
            when {
                // 三个按钮：竖排，避免英文时挤成两行
                canTrash && canPurge -> Column(Modifier.fillMaxWidth(), horizontalAlignment = Alignment.End) {
                    Button(onClick = { onDismiss(); onDelete(false) }, modifier = Modifier.fillMaxWidth()) {
                        Text(stringResource(R.string.files_delete_trash))
                    }
                    TextButton(onClick = { onDismiss(); onDelete(true) }, modifier = Modifier.fillMaxWidth()) {
                        Text(stringResource(R.string.files_delete_purge), color = MaterialTheme.colorScheme.error)
                    }
                    TextButton(onClick = onDismiss, modifier = Modifier.fillMaxWidth()) {
                        Text(stringResource(R.string.common_cancel))
                    }
                }
                canTrash -> Button(onClick = { onDismiss(); onDelete(false) }) { Text(stringResource(R.string.files_delete_trash)) }
                canPurge -> TextButton(onClick = { onDismiss(); onDelete(true) }) {
                    Text(stringResource(R.string.files_delete_purge), color = MaterialTheme.colorScheme.error)
                }
                else -> TextButton(onClick = onDismiss) { Text(stringResource(R.string.common_cancel)) }
            }
        },
        dismissButton = if (canTrash != canPurge) {
            { TextButton(onClick = onDismiss) { Text(stringResource(R.string.common_cancel)) } }
        } else null,
    )
}

/** 「可在回收站恢复，保留 N 天」，模拟回收站时后面跟说明图标 i。 */
@Composable
private fun TrashLine(info: DeleteInfo?, expanded: Boolean, onToggle: () -> Unit) {
    val text = if (info != null && info.days > 0) stringResource(R.string.files_delete_trash_days, info.days)
    else stringResource(R.string.files_delete_trash_text)
    Row(verticalAlignment = Alignment.CenterVertically) {
        Text(text, modifier = Modifier.weight(1f, fill = false))
        if (info != null && info.hasEmulated) {
            IconButton(onClick = onToggle, modifier = Modifier.size(32.dp)) {
                Icon(
                    Icons.Outlined.Info, stringResource(R.string.common_info),
                    tint = if (expanded) MaterialTheme.colorScheme.primary else MaterialTheme.colorScheme.onSurfaceVariant,
                    modifier = Modifier.size(18.dp),
                )
            }
        }
    }
}

/** 模拟回收站的说明：单一存储时说「这个存储」，多个存储（mixed）时列出存储名（最多 3 个）。 */
@Composable
private fun EmulatedExplain(info: DeleteInfo) {
    val zh = LocalConfiguration.current.locales[0].language == "zh"
    val names = info.emulatedStorages
    val days = info.emulatedDays
    val text = if (info.mode == "mixed" && names.isNotEmpty()) {
        val sep = if (zh) "、" else ", "
        val shown = names.take(MAX_STORAGE_NAMES).joinToString(sep)
        val list = if (names.size > MAX_STORAGE_NAMES) {
            stringResource(R.string.files_delete_emulated_more, shown, names.size - MAX_STORAGE_NAMES)
        } else shown
        stringResource(R.string.files_delete_emulated_info_mixed, list, days)
    } else {
        stringResource(R.string.files_delete_emulated_info, days)
    }
    Surface(
        color = MaterialTheme.colorScheme.surfaceVariant,
        shape = MaterialTheme.shapes.small,
        modifier = Modifier.fillMaxWidth(),
    ) {
        Text(
            text, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
            modifier = Modifier.padding(horizontal = 12.dp, vertical = 10.dp),
        )
    }
}
