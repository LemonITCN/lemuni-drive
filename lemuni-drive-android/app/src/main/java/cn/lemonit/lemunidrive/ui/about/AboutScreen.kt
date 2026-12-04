package cn.lemonit.lemunidrive.ui.about

import android.content.Intent
import android.net.Uri
import androidx.compose.foundation.Image
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.OpenInNew
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.ListItem
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.unit.dp
import cn.lemonit.lemunidrive.BuildConfig
import cn.lemonit.lemunidrive.R
import cn.lemonit.lemunidrive.core.Kernel
import cn.lemonit.lemunidrive.core.KernelState
import cn.lemonit.lemunidrive.ui.common.FormColumn
import cn.lemonit.lemunidrive.ui.theme.MonoStyle

/** 关于：界面与内核版本、数据目录、开源许可与项目地址。手机端随应用商店 / 安装包升级，不做内核自升级。 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun AboutScreen(navigationIcon: (@Composable () -> Unit)? = null) {
    val ctx = LocalContext.current
    val state by Kernel.state.collectAsState()
    fun open(url: String) = runCatching { ctx.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(url))) }

    Scaffold(topBar = {
        TopAppBar(title = { Text(stringResource(R.string.nav_about)) }, navigationIcon = { navigationIcon?.invoke() })
    }) { pad ->
        FormColumn(Modifier.padding(pad)) {
            Column(Modifier.fillMaxWidth().padding(vertical = 16.dp), horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(6.dp)) {
                Image(painterResource(R.drawable.ic_logo), null, modifier = Modifier.size(72.dp))
                Text(stringResource(R.string.app_name), style = MaterialTheme.typography.headlineSmall)
                Text(stringResource(R.string.about_tagline), color = MaterialTheme.colorScheme.onSurfaceVariant, style = MaterialTheme.typography.bodyMedium)
            }
            HorizontalDivider()
            Row2(stringResource(R.string.about_app_version), BuildConfig.VERSION_NAME + " (" + BuildConfig.VERSION_CODE + ")")
            Row2(
                stringResource(R.string.about_core_version),
                when (val s = state) {
                    is KernelState.Running -> s.version
                    is KernelState.Failed -> stringResource(R.string.kernel_failed)
                    KernelState.Starting -> "…"
                },
            )
            if (state is KernelState.Running) Row2(stringResource(R.string.about_data_dir), Kernel.dataDir.absolutePath, mono = true)
            Row2(stringResource(R.string.about_license), "MIT")
            HorizontalDivider()
            ListItem(
                headlineContent = { Text(stringResource(R.string.about_source)) },
                supportingContent = { Text("github.com/LemonITCN/lemuni-drive") },
                trailingContent = { Icon(Icons.AutoMirrored.Outlined.OpenInNew, null) },
                modifier = Modifier.clickableRow { open("https://github.com/LemonITCN/lemuni-drive") },
            )
            ListItem(
                headlineContent = { Text(stringResource(R.string.about_releases)) },
                supportingContent = { Text(stringResource(R.string.about_releases_hint)) },
                trailingContent = { Icon(Icons.AutoMirrored.Outlined.OpenInNew, null) },
                modifier = Modifier.clickableRow { open("https://github.com/LemonITCN/lemuni-drive/releases") },
            )
        }
    }
}

private fun Modifier.clickableRow(f: () -> Unit) = this.clickable(onClick = f)

@Composable
private fun Row2(label: String, value: String, mono: Boolean = false) {
    Row(Modifier.fillMaxWidth().padding(vertical = 6.dp), verticalAlignment = Alignment.Top) {
        Text(label, color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.weight(0.4f))
        Text(value, style = if (mono) MonoStyle else MaterialTheme.typography.bodyMedium, modifier = Modifier.weight(0.6f))
    }
}
