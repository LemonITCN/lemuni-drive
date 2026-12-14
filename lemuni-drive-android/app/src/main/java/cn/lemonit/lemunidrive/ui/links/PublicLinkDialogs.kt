package cn.lemonit.lemunidrive.ui.links

import android.content.ActivityNotFoundException
import android.content.Intent
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Close
import androidx.compose.material.icons.outlined.ContentCopy
import androidx.compose.material.icons.outlined.Info
import androidx.compose.material.icons.outlined.SaveAlt
import androidx.compose.material.icons.outlined.Share
import androidx.compose.material.icons.outlined.WarningAmber
import androidx.compose.material3.Button
import androidx.compose.material3.Checkbox
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.ExposedDropdownMenuBox
import androidx.compose.material3.ExposedDropdownMenuDefaults
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.MenuAnchorType
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.SegmentedButton
import androidx.compose.material3.SegmentedButtonDefaults
import androidx.compose.material3.SingleChoiceSegmentedButtonRow
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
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
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.pluralStringResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import cn.lemonit.lemunidrive.R
import cn.lemonit.lemunidrive.core.Entry
import cn.lemonit.lemunidrive.core.LinkDomain
import cn.lemonit.lemunidrive.core.PublicLinkExport
import cn.lemonit.lemunidrive.core.PublicLinkInfo
import cn.lemonit.lemunidrive.core.PublicLinkRequest
import cn.lemonit.lemunidrive.core.PublicLinkResult
import cn.lemonit.lemunidrive.core.exportPublicLinks
import cn.lemonit.lemunidrive.core.publicLink
import cn.lemonit.lemunidrive.core.publicLinkInfo
import cn.lemonit.lemunidrive.logic.KeyValueStore
import cn.lemonit.lemunidrive.logic.LinkExpiry
import cn.lemonit.lemunidrive.logic.defaultSigned
import cn.lemonit.lemunidrive.transfer.FileCache
import cn.lemonit.lemunidrive.ui.common.ErrorState
import cn.lemonit.lemunidrive.ui.common.InfoTip
import cn.lemonit.lemunidrive.ui.common.QrImage
import cn.lemonit.lemunidrive.ui.common.Toasts
import cn.lemonit.lemunidrive.ui.common.copyText
import cn.lemonit.lemunidrive.ui.common.errorText
import cn.lemonit.lemunidrive.ui.common.io
import cn.lemonit.lemunidrive.ui.files.EntrySmallIcon
import cn.lemonit.lemunidrive.ui.theme.Lemuni
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.io.File
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter

// 访问链接对话框（docs/spec.md §8.5「界面」，仿 COSBrowser「创建临时链接」）：生成访问链接（文件）与导出访问链接（目录）。

/** 对话框读写内核的入口（截图测试里换成假的）。 */
interface LinkSource {
    suspend fun info(path: String): PublicLinkInfo
    suspend fun create(r: PublicLinkRequest): PublicLinkResult
    suspend fun export(r: PublicLinkRequest, csv: Boolean, recursive: Boolean): PublicLinkExport
}

object KernelLinkSource : LinkSource {
    override suspend fun info(path: String) = io { publicLinkInfo(path) }
    override suspend fun create(r: PublicLinkRequest) = io { publicLink(r) }
    override suspend fun export(r: PublicLinkRequest, csv: Boolean, recursive: Boolean) = io { exportPublicLinks(r, csv, recursive) }
}

/** 本机偏好里记住上次选的有效期。 */
private const val PREF_EXPIRY = "expiry"

/** 对话框的公共状态：域名、链接类型、有效期（生成与导出共用）。 */
private class LinkOptions(info: PublicLinkInfo, store: KeyValueStore, initialExpiry: LinkExpiry.Choice? = null) {
    var domain by mutableStateOf(info.defaultDomain)
    var signed by mutableStateOf(defaultSigned(info.public, info.defaultDomain?.signable ?: false))
    var expiry by mutableStateOf(initialExpiry ?: LinkExpiry.initial(store.get(PREF_EXPIRY), info.maxExpiresSeconds))
    val max = info.maxExpiresSeconds

    val canSign get() = domain?.signable ?: false
    val problem get() = if (signed) LinkExpiry.problem(expiry, max) else null

    fun pickDomain(d: LinkDomain) {
        domain = d
        if (!d.signable) signed = false
    }

    fun request(path: String, download: Boolean) = PublicLinkRequest(
        path = path, domain = domain?.host, signed = signed,
        expiresSeconds = if (signed) LinkExpiry.seconds(expiry) ?: 0 else 0, download = download,
    )
}

/** 对话框外框：圆角卡片，宽度最多 560dp，内容可滚动；标题行右侧关闭按钮。 */
@Composable
private fun LinkDialogFrame(title: String, onDismiss: () -> Unit, content: @Composable () -> Unit) {
    Dialog(onDismissRequest = onDismiss, properties = DialogProperties(usePlatformDefaultWidth = false)) {
        BoxWithConstraints(Modifier.fillMaxSize().padding(horizontal = 16.dp, vertical = 24.dp), contentAlignment = Alignment.Center) {
            Surface(
                shape = RoundedCornerShape(16.dp), color = Lemuni.colors.surface, shadowElevation = 12.dp,
                modifier = Modifier.widthIn(max = 560.dp).fillMaxWidth().heightIn(max = maxHeight),
            ) {
                Column {
                    Row(Modifier.fillMaxWidth().padding(start = 20.dp, end = 8.dp, top = 12.dp), verticalAlignment = Alignment.CenterVertically) {
                        Text(title, style = MaterialTheme.typography.titleLarge, modifier = Modifier.weight(1f))
                        IconButton(onClick = onDismiss) { Icon(Icons.Outlined.Close, stringResource(R.string.common_close)) }
                    }
                    Column(
                        Modifier.verticalScroll(rememberScrollState()).padding(start = 20.dp, end = 20.dp, top = 4.dp, bottom = 20.dp),
                        verticalArrangement = Arrangement.spacedBy(14.dp),
                    ) { content() }
                }
            }
        }
    }
}

/** 先读 /fs/public-link/info：加载中、失败（可重试）、成功后显示 [content]。 */
@Composable
private fun WithInfo(path: String, source: LinkSource, content: @Composable (PublicLinkInfo) -> Unit) {
    var info by remember(path) { mutableStateOf<PublicLinkInfo?>(null) }
    var err by remember(path) { mutableStateOf<String?>(null) }
    var key by remember { mutableIntStateOf(0) }
    LaunchedEffect(path, key) {
        err = null
        try {
            info = source.info(path)
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (e: Throwable) {
            err = errorText(e)
        }
    }
    val i = info
    when {
        i != null -> content(i)
        err != null -> Box(Modifier.fillMaxWidth().heightIn(min = 180.dp)) { ErrorState(err!!, { key++ }) }
        else -> Box(Modifier.fillMaxWidth().heightIn(min = 180.dp), contentAlignment = Alignment.Center) { CircularProgressIndicator() }
    }
}

/** 文件名 + 权限标签（公共读 / 私有读 / 权限未知，未知时「i」说明原因）。 */
@Composable
private fun Header(e: Entry, public: Boolean?) {
    val c = Lemuni.colors
    Surface(shape = RoundedCornerShape(12.dp), color = c.surface2, modifier = Modifier.fillMaxWidth()) {
        Row(Modifier.padding(start = 12.dp, end = 4.dp, top = 10.dp, bottom = 10.dp), verticalAlignment = Alignment.CenterVertically) {
            EntrySmallIcon(e, false, 24.dp)
            Text(
                e.name, fontWeight = FontWeight.Medium, color = c.fg, maxLines = 2, overflow = TextOverflow.Ellipsis,
                modifier = Modifier.padding(start = 10.dp).weight(1f),
            )
            val (label, fg, bg) = when (public) {
                true -> Triple(stringResource(R.string.links_public), c.accentInk, c.accentSoft)
                false -> Triple(stringResource(R.string.links_private), c.warn, c.warnSoft)
                null -> Triple(stringResource(R.string.links_unknown), c.fg2, c.line)
            }
            Text(
                label, fontSize = 12.sp, fontWeight = FontWeight.Medium, color = fg, maxLines = 1,
                modifier = Modifier.padding(start = 8.dp, end = if (public == null) 0.dp else 8.dp)
                    .clip(RoundedCornerShape(999.dp)).background(bg).padding(horizontal = 8.dp, vertical = 2.dp),
            )
            if (public == null) InfoTip(stringResource(R.string.links_unknown_info))
        }
    }
}

/** 域名类别的本地化名称。 */
@Composable
fun domainKindLabel(kind: String): String = stringResource(
    when (kind) {
        "accelerate" -> R.string.links_kind_accelerate
        "custom_origin" -> R.string.links_kind_custom_origin
        "website" -> R.string.links_kind_website
        "cdn" -> R.string.links_kind_cdn
        "manual" -> R.string.links_kind_manual
        else -> R.string.links_kind_default
    },
)

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun DomainPicker(info: PublicLinkInfo, o: LinkOptions, onChange: () -> Unit) {
    val zh = LocalConfiguration.current.locales[0].language == "zh"
    var open by remember { mutableStateOf(false) }
    val d = o.domain
    Row(verticalAlignment = Alignment.CenterVertically) {
        ExposedDropdownMenuBox(expanded = open, onExpandedChange = { open = it }, modifier = Modifier.weight(1f)) {
            OutlinedTextField(
                value = d?.let { "${domainKindLabel(it.kind)} · ${it.host}" }.orEmpty(), onValueChange = {}, readOnly = true, maxLines = 2,
                label = { Text(stringResource(R.string.links_domain)) },
                trailingIcon = { ExposedDropdownMenuDefaults.TrailingIcon(open) },
                modifier = Modifier.fillMaxWidth().menuAnchor(MenuAnchorType.PrimaryNotEditable),
            )
            ExposedDropdownMenu(expanded = open, onDismissRequest = { open = false }) {
                info.domains.forEach { x ->
                    DropdownMenuItem(
                        text = {
                            Column {
                                Text(domainKindLabel(x.kind), fontSize = 12.sp, color = Lemuni.colors.fg2)
                                Text(x.host, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            }
                        },
                        onClick = { open = false; o.pickDomain(x); onChange() },
                    )
                }
            }
        }
        val note = d?.note(zh).orEmpty()
        if (note.isNotEmpty()) InfoTip(note, d?.let { domainKindLabel(it.kind) })
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun TypePicker(o: LinkOptions, onChange: () -> Unit) {
    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
        FieldLabel(stringResource(R.string.links_type))
        SingleChoiceSegmentedButtonRow(Modifier.fillMaxWidth()) {
            SegmentedButton(
                selected = o.signed, enabled = o.canSign, onClick = { o.signed = true; onChange() },
                shape = SegmentedButtonDefaults.itemShape(0, 2), icon = {}, colors = segColors(),
            ) { Text(stringResource(R.string.links_signed), maxLines = 1, overflow = TextOverflow.Ellipsis) }
            SegmentedButton(
                selected = !o.signed, onClick = { o.signed = false; onChange() },
                shape = SegmentedButtonDefaults.itemShape(1, 2), icon = {}, colors = segColors(),
            ) { Text(stringResource(R.string.links_unsigned), maxLines = 1, overflow = TextOverflow.Ellipsis) }
        }
        if (!o.canSign) Text(stringResource(R.string.links_not_signable), fontSize = 12.sp, color = Lemuni.colors.fg3)
    }
}

/** 分段控件配色：不显示勾选图标（文字更宽），置灰项用弱化文字色。 */
@Composable
private fun segColors() = SegmentedButtonDefaults.colors(
    activeContainerColor = Lemuni.colors.accentSoft, activeContentColor = Lemuni.colors.accentInk,
    inactiveContainerColor = Lemuni.colors.surface, inactiveContentColor = Lemuni.colors.fg,
    disabledInactiveContainerColor = Lemuni.colors.surface2, disabledInactiveContentColor = Lemuni.colors.fg3,
    activeBorderColor = Lemuni.colors.line, inactiveBorderColor = Lemuni.colors.line, disabledInactiveBorderColor = Lemuni.colors.line,
)

@Composable
private fun FieldLabel(text: String) {
    Text(text, fontSize = 13.sp, fontWeight = FontWeight.Medium, color = Lemuni.colors.fg2)
}

/** 时长的本地化文字（10 分钟、2 小时、7 天、1 年）。 */
@Composable
fun durationText(seconds: Long): String {
    val (n, unit) = LinkExpiry.split(seconds)
    val id = when (unit) {
        "year" -> R.plurals.links_dur_year
        "day" -> R.plurals.links_dur_day
        "hour" -> R.plurals.links_dur_hour
        else -> R.plurals.links_dur_minute
    }
    return pluralStringResource(id, n.toInt(), n.toInt())
}

@Composable
private fun unitText(u: LinkExpiry.Unit): String = stringResource(
    when (u) {
        LinkExpiry.Unit.MINUTES -> R.string.links_unit_minutes
        LinkExpiry.Unit.HOURS -> R.string.links_unit_hours
        LinkExpiry.Unit.DAYS -> R.string.links_unit_days
    },
)

/** 有效期：常用档位 + 自定义（数字 + 单位）。超过上限的档位不出现；自定义超限时提示「最长 N」。 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun ExpiryPicker(o: LinkOptions, onChange: () -> Unit) {
    var open by remember { mutableStateOf(false) }
    val presets = LinkExpiry.presets(o.max)
    val e = o.expiry
    val customLabel = stringResource(R.string.links_custom)
    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
        ExposedDropdownMenuBox(expanded = open, onExpandedChange = { open = it }) {
            OutlinedTextField(
                value = if (e is LinkExpiry.Choice.Preset) durationText(e.seconds) else customLabel,
                onValueChange = {}, readOnly = true, singleLine = true,
                label = { Text(stringResource(R.string.links_expires)) },
                trailingIcon = { ExposedDropdownMenuDefaults.TrailingIcon(open) },
                modifier = Modifier.fillMaxWidth().menuAnchor(MenuAnchorType.PrimaryNotEditable),
            )
            ExposedDropdownMenu(expanded = open, onDismissRequest = { open = false }) {
                presets.forEach { s ->
                    DropdownMenuItem(text = { Text(durationText(s)) }, onClick = { open = false; o.expiry = LinkExpiry.Choice.Preset(s); onChange() })
                }
                DropdownMenuItem(text = { Text(customLabel) }, onClick = {
                    open = false
                    if (o.expiry !is LinkExpiry.Choice.Custom) {
                        val (n, unit) = LinkExpiry.split(LinkExpiry.seconds(o.expiry) ?: LinkExpiry.DEFAULT)
                        o.expiry = when (unit) {
                            "minute" -> LinkExpiry.Choice.Custom(n.toString(), LinkExpiry.Unit.MINUTES)
                            "hour" -> LinkExpiry.Choice.Custom(n.toString(), LinkExpiry.Unit.HOURS)
                            "day" -> LinkExpiry.Choice.Custom(n.toString(), LinkExpiry.Unit.DAYS)
                            else -> LinkExpiry.Choice.Custom((n * 365).toString(), LinkExpiry.Unit.DAYS)
                        }
                    }
                    onChange()
                })
            }
        }
        if (e is LinkExpiry.Choice.Custom) {
            val problem = o.problem
            val err = when (problem) {
                LinkExpiry.Problem.INVALID -> stringResource(R.string.links_invalid_amount)
                LinkExpiry.Problem.TOO_LONG -> stringResource(R.string.links_max, durationText(o.max))
                null -> null
            }
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.Top) {
                OutlinedTextField(
                    value = e.amount, onValueChange = { v -> o.expiry = e.copy(amount = v.filter { it.isDigit() }.take(9)); onChange() },
                    singleLine = true, label = { Text(stringResource(R.string.links_custom_amount)) }, isError = err != null,
                    supportingText = err?.let { { Text(it) } },
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number),
                    modifier = Modifier.weight(1f),
                )
                var unitOpen by remember { mutableStateOf(false) }
                ExposedDropdownMenuBox(expanded = unitOpen, onExpandedChange = { unitOpen = it }, modifier = Modifier.width(140.dp)) {
                    OutlinedTextField(
                        value = unitText(e.unit), onValueChange = {}, readOnly = true, singleLine = true,
                        trailingIcon = { ExposedDropdownMenuDefaults.TrailingIcon(unitOpen) },
                        modifier = Modifier.menuAnchor(MenuAnchorType.PrimaryNotEditable),
                    )
                    ExposedDropdownMenu(expanded = unitOpen, onDismissRequest = { unitOpen = false }) {
                        LinkExpiry.Unit.entries.forEach { u ->
                            DropdownMenuItem(text = { Text(unitText(u)) }, onClick = { unitOpen = false; o.expiry = e.copy(unit = u); onChange() })
                        }
                    }
                }
            }
        }
    }
}

/** 底部小号提示：查询域名或权限时遇到的、不影响生成地址的问题。 */
@Composable
private fun Warnings(info: PublicLinkInfo) {
    val zh = LocalConfiguration.current.locales[0].language == "zh"
    val list = info.warnings(zh)
    if (list.isEmpty()) return
    HorizontalDivider(color = Lemuni.colors.line)
    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        list.forEach { w ->
            Row {
                Icon(Icons.Outlined.Info, null, tint = Lemuni.colors.fg3, modifier = Modifier.padding(top = 1.dp, end = 6.dp).size(14.dp))
                Text(w, fontSize = 12.sp, color = Lemuni.colors.fg3, lineHeight = 16.sp)
            }
        }
    }
}

/** 醒目的警告条（warn-soft 底）。 */
@Composable
private fun WarnBar(text: String) {
    val c = Lemuni.colors
    Surface(color = c.warnSoft, shape = RoundedCornerShape(8.dp), modifier = Modifier.fillMaxWidth()) {
        Row(Modifier.padding(horizontal = 12.dp, vertical = 10.dp), verticalAlignment = Alignment.CenterVertically) {
            Icon(Icons.Outlined.WarningAmber, null, tint = c.warn, modifier = Modifier.size(18.dp))
            Text(text, fontSize = 13.sp, color = c.fg, modifier = Modifier.padding(start = 8.dp))
        }
    }
}

private fun formatExpiry(t: Instant, zone: ZoneId = ZoneId.systemDefault()): String =
    t.atZone(zone).format(DateTimeFormatter.ofPattern("yyyy-MM-dd HH:mm"))

/**
 * 生成访问链接（文件）。[initialResult]、[initialExpiry] 只给截图测试用：直接显示一次生成结果 / 指定有效期的初始选择。
 */
@Composable
fun PublicLinkDialog(
    e: Entry,
    store: KeyValueStore,
    onDismiss: () -> Unit,
    source: LinkSource = KernelLinkSource,
    initialResult: PublicLinkResult? = null,
    zone: ZoneId = ZoneId.systemDefault(),
    initialExpiry: LinkExpiry.Choice? = null,
) {
    LinkDialogFrame(stringResource(R.string.links_create_title), onDismiss) {
        WithInfo(e.path, source) { info ->
            val ctx = LocalContext.current
            val scope = rememberCoroutineScope()
            val o = remember(info) { LinkOptions(info, store, initialExpiry) }
            var download by remember { mutableStateOf(false) }
            var result by remember { mutableStateOf(initialResult) }
            var busy by remember { mutableStateOf(false) }
            var err by remember { mutableStateOf<String?>(null) }
            // 改了选项要重新点「生成」
            val changed = { result = null; err = null }

            Header(e, info.public)
            DomainPicker(info, o, changed)
            TypePicker(o, changed)
            if (o.signed) {
                ExpiryPicker(o, changed)
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Checkbox(download, { download = it; changed() })
                    Text(stringResource(R.string.links_download))
                }
            }
            Button(
                enabled = !busy && o.domain != null && o.problem == null, modifier = Modifier.fillMaxWidth(),
                onClick = {
                    busy = true
                    err = null
                    if (o.signed) store.put(PREF_EXPIRY, LinkExpiry.encode(o.expiry))
                    scope.launch {
                        try {
                            result = source.create(o.request(e.path, download && o.signed))
                        } catch (ex: kotlinx.coroutines.CancellationException) {
                            throw ex
                        } catch (ex: Throwable) {
                            err = errorText(ex)
                        } finally {
                            busy = false
                        }
                    }
                },
            ) {
                if (busy) CircularProgressIndicator(Modifier.size(18.dp), strokeWidth = 2.dp, color = MaterialTheme.colorScheme.onPrimary)
                else Text(stringResource(R.string.links_generate))
            }
            err?.let { Text(it, color = Lemuni.colors.danger, fontSize = 13.sp) }
            result?.let { r ->
                if (!r.signed && r.public == false) WarnBar(stringResource(R.string.links_private_warning))
                OutlinedTextField(
                    value = r.url, onValueChange = {}, readOnly = true, label = { Text(stringResource(R.string.links_url)) },
                    minLines = 2, maxLines = 5, modifier = Modifier.fillMaxWidth(),
                    supportingText = {
                        Text(if (r.signed && r.expires != null) stringResource(R.string.links_expires_at, formatExpiry(r.expires, zone)) else stringResource(R.string.links_never_expires))
                    },
                )
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Button(onClick = { copyText(ctx, r.url); Toasts.show(ctx.getString(R.string.common_copied)) }, modifier = Modifier.weight(1f)) {
                        Icon(Icons.Outlined.ContentCopy, null, modifier = Modifier.size(18.dp))
                        Text(stringResource(R.string.common_copy), modifier = Modifier.padding(start = 6.dp))
                    }
                    OutlinedButton(onClick = { shareText(ctx, r.url) }, modifier = Modifier.weight(1f)) {
                        Icon(Icons.Outlined.Share, null, modifier = Modifier.size(18.dp))
                        Text(stringResource(R.string.links_share_to), modifier = Modifier.padding(start = 6.dp), maxLines = 1)
                    }
                }
                Box(Modifier.fillMaxWidth(), contentAlignment = Alignment.Center) { QrImage(r.url, 180) }
            }
            Warnings(info)
        }
    }
}

private fun shareText(ctx: android.content.Context, text: String) {
    val i = Intent(Intent.ACTION_SEND).setType("text/plain").putExtra(Intent.EXTRA_TEXT, text)
    try {
        ctx.startActivity(Intent.createChooser(i, null))
    } catch (_: ActivityNotFoundException) {
        Toasts.show(ctx.getString(R.string.files_no_app))
    }
}

/** 导出的结果：写进缓存的文件 + 数量与是否截断。 */
class ExportedLinks(val file: File, val mime: String, val count: Int?, val truncated: Boolean)

/**
 * 导出访问链接（目录）：域名、链接类型、有效期 + 格式（文本 / CSV）+ 包括子文件夹（默认勾）。
 * 导出后走系统分享或「保存到文件」（存储访问框架）。[initialResult] 只给截图测试用。
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ExportLinksDialog(
    e: Entry,
    store: KeyValueStore,
    onDismiss: () -> Unit,
    source: LinkSource = KernelLinkSource,
    initialResult: ExportedLinks? = null,
    initialExpiry: LinkExpiry.Choice? = null,
) {
    LinkDialogFrame(stringResource(R.string.links_export_title), onDismiss) {
        WithInfo(e.path, source) { info ->
            val ctx = LocalContext.current
            val scope = rememberCoroutineScope()
            val o = remember(info) { LinkOptions(info, store, initialExpiry) }
            var csv by remember { mutableStateOf(false) }
            var recursive by remember { mutableStateOf(true) }
            var result by remember { mutableStateOf(initialResult) }
            var busy by remember { mutableStateOf(false) }
            var err by remember { mutableStateOf<String?>(null) }
            val changed = { result = null; err = null }
            val saver = rememberLauncherForActivityResult(ActivityResultContracts.CreateDocument("*/*")) { uri ->
                val r = result ?: return@rememberLauncherForActivityResult
                if (uri == null) return@rememberLauncherForActivityResult
                scope.launch {
                    try {
                        withContext(Dispatchers.IO) {
                            ctx.contentResolver.openOutputStream(uri)?.use { out -> r.file.inputStream().use { it.copyTo(out) } }
                                ?: error(ctx.getString(R.string.links_save_failed))
                        }
                        Toasts.show(ctx.getString(R.string.common_saved))
                    } catch (ex: Throwable) {
                        Toasts.show(errorText(ex))
                    }
                }
            }

            Header(e, info.public)
            DomainPicker(info, o, changed)
            TypePicker(o, changed)
            if (o.signed) ExpiryPicker(o, changed)
            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                FieldLabel(stringResource(R.string.links_format))
                SingleChoiceSegmentedButtonRow(Modifier.fillMaxWidth()) {
                    SegmentedButton(selected = !csv, onClick = { csv = false; changed() }, shape = SegmentedButtonDefaults.itemShape(0, 2), icon = {}, colors = segColors()) {
                        Text(stringResource(R.string.links_format_txt))
                    }
                    SegmentedButton(selected = csv, onClick = { csv = true; changed() }, shape = SegmentedButtonDefaults.itemShape(1, 2), icon = {}, colors = segColors()) {
                        Text(stringResource(R.string.links_format_csv))
                    }
                }
            }
            Row(verticalAlignment = Alignment.CenterVertically) {
                Checkbox(recursive, { recursive = it; changed() })
                Text(stringResource(R.string.links_recursive))
            }
            Button(
                enabled = !busy && o.domain != null && o.problem == null, modifier = Modifier.fillMaxWidth(),
                onClick = {
                    busy = true
                    err = null
                    if (o.signed) store.put(PREF_EXPIRY, LinkExpiry.encode(o.expiry))
                    scope.launch {
                        try {
                            val x = source.export(o.request(e.path, false), csv, recursive)
                            val f = withContext(Dispatchers.IO) {
                                val dir = File(ctx.cacheDir, "preview/links").apply { mkdirs() }
                                File(dir, x.filename.replace('/', '_')).apply { writeBytes(x.body) }
                            }
                            result = ExportedLinks(f, x.mime, x.count, x.truncated)
                        } catch (ex: kotlinx.coroutines.CancellationException) {
                            throw ex
                        } catch (ex: Throwable) {
                            err = errorText(ex)
                        } finally {
                            busy = false
                        }
                    }
                },
            ) {
                if (busy) {
                    CircularProgressIndicator(Modifier.size(18.dp), strokeWidth = 2.dp, color = MaterialTheme.colorScheme.onPrimary)
                    Text(stringResource(R.string.links_exporting), modifier = Modifier.padding(start = 8.dp))
                } else Text(stringResource(R.string.links_export))
            }
            err?.let { Text(it, color = Lemuni.colors.danger, fontSize = 13.sp) }
            result?.let { r ->
                val c = Lemuni.colors
                if (r.truncated) WarnBar(stringResource(R.string.links_truncated, r.count ?: 100000))
                Surface(shape = RoundedCornerShape(12.dp), color = c.surface2, border = BorderStroke(1.dp, c.line), modifier = Modifier.fillMaxWidth()) {
                    Column(Modifier.padding(12.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                        Text(r.file.name, fontWeight = FontWeight.Medium, color = c.fg, maxLines = 2, overflow = TextOverflow.Ellipsis)
                        Text(
                            r.count?.let { pluralStringResource(R.plurals.links_exported, it, it) } ?: stringResource(R.string.links_exported_unknown),
                            fontSize = 12.sp, color = c.fg2,
                        )
                    }
                }
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Button(onClick = {
                        val i = Intent(Intent.ACTION_SEND).setType(r.mime).putExtra(Intent.EXTRA_STREAM, FileCache.uriFor(ctx, r.file))
                            .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
                        try {
                            ctx.startActivity(Intent.createChooser(i, null))
                        } catch (_: ActivityNotFoundException) {
                            Toasts.show(ctx.getString(R.string.files_no_app))
                        }
                    }, modifier = Modifier.weight(1f)) {
                        Icon(Icons.Outlined.Share, null, modifier = Modifier.size(18.dp))
                        Text(stringResource(R.string.links_share_to), modifier = Modifier.padding(start = 6.dp), maxLines = 1)
                    }
                    OutlinedButton(onClick = { saver.launch(r.file.name) }, modifier = Modifier.weight(1f)) {
                        Icon(Icons.Outlined.SaveAlt, null, modifier = Modifier.size(18.dp))
                        Text(stringResource(R.string.links_save_file), modifier = Modifier.padding(start = 6.dp), maxLines = 1)
                    }
                }
            }
            Warnings(info)
            Spacer(Modifier.size(0.dp))
        }
    }
}
