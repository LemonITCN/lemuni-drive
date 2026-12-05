package cn.lemonit.lemunidrive.ui.shares

import android.content.ActivityNotFoundException
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
import android.net.Uri
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.ArrowBack
import androidx.compose.material.icons.automirrored.outlined.OpenInNew
import androidx.compose.material.icons.outlined.ChevronRight
import androidx.compose.material.icons.outlined.Close
import androidx.compose.material.icons.outlined.ContentPaste
import androidx.compose.material.icons.outlined.ErrorOutline
import androidx.compose.material.icons.outlined.ExpandMore
import androidx.compose.material.icons.outlined.FolderOpen
import androidx.compose.material.icons.outlined.Key
import androidx.compose.material.icons.outlined.LinkOff
import androidx.compose.material.icons.outlined.Lock
import androidx.compose.material.icons.outlined.SwapHoriz
import androidx.compose.material.icons.outlined.TravelExplore
import androidx.compose.material.icons.outlined.VerifiedUser
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TriStateCheckbox
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.state.ToggleableState
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import cn.lemonit.lemunidrive.R
import cn.lemonit.lemunidrive.core.Entry
import cn.lemonit.lemunidrive.core.ShareEntry
import cn.lemonit.lemunidrive.core.Task
import cn.lemonit.lemunidrive.logic.Format
import cn.lemonit.lemunidrive.logic.Paths
import cn.lemonit.lemunidrive.logic.Storages
import cn.lemonit.lemunidrive.ui.files.EntrySmallIcon
import cn.lemonit.lemunidrive.ui.theme.Lemuni
import cn.lemonit.lemunidrive.ui.theme.TabularNums
import java.util.Locale

/**
 * 「打开分享链接」（docs/spec.md §8.4「界面」）：链接与提取码、分享信息、带勾选框的目录树、目标位置、中转提示、冲突策略、转存。
 * 手机上是全屏页面，平板 / 折叠屏展开时放在对话框里（宿主决定，见 MainLayout）。错误都在本页内显示，不弹二级对话框；
 * 选择目标位置也是在本页内切换。
 */
@Composable
fun ShareSavePage(
    state: ShareBrowser,
    onClose: () -> Unit,
    onAddStorage: () -> Unit,
    onSaved: (Task) -> Unit,
    modifier: Modifier = Modifier,
) {
    val c = Lemuni.colors
    Column(modifier.fillMaxSize().background(c.win)) {
        Row(Modifier.fillMaxWidth().height(56.dp).padding(horizontal = 4.dp), verticalAlignment = Alignment.CenterVertically) {
            if (state.picking) IconButton(onClick = { state.cancelPick() }) { Icon(Icons.AutoMirrored.Outlined.ArrowBack, stringResource(R.string.common_back)) }
            else IconButton(onClick = onClose) { Icon(Icons.Outlined.Close, stringResource(R.string.common_close)) }
            Text(
                stringResource(if (state.picking) R.string.shares_pick_target else R.string.shares_open),
                fontSize = 18.sp, fontWeight = FontWeight.SemiBold, color = c.fg, modifier = Modifier.padding(start = 4.dp).weight(1f),
            )
        }
        HorizontalDivider(color = c.line)
        if (state.picking) TargetPicker(state, Modifier.weight(1f))
        else {
            ShareBody(state, onAddStorage, Modifier.weight(1f))
            if (state.phase == SharePhase.READY) SaveBar(state, onSaved)
        }
    }
}

@Composable
private fun ShareBody(state: ShareBrowser, onAddStorage: () -> Unit, modifier: Modifier) {
    val rows = state.rows
    LazyColumn(modifier.fillMaxWidth(), contentPadding = PaddingValues(vertical = 12.dp)) {
        item(key = "input") { LinkInput(state) }
        if (state.links.size > 1) item(key = "links") { LinkChoices(state) }
        when (state.phase) {
            SharePhase.IDLE -> {}
            SharePhase.OPENING -> item(key = "opening") { OpeningState() }
            SharePhase.ERROR -> item(key = "error") { ProblemState(state, onAddStorage) }
            SharePhase.READY -> {
                item(key = "info") { ShareHeader(state) }
                item(key = "tree-head") { TreeHeader(state) }
                if (rows.isEmpty()) item(key = "tree-empty") {
                    CardSlice(bottom = true) {
                        Text(
                            stringResource(R.string.shares_empty), fontSize = 13.sp, color = Lemuni.colors.fg2,
                            modifier = Modifier.fillMaxWidth().padding(vertical = 20.dp), textAlign = TextAlign.Center,
                        )
                    }
                }
                items(rows.size, key = { i -> rowKey(rows[i]) }) { i -> CardSlice(bottom = i == rows.size - 1) { TreeRow(state, rows[i]) } }
                item(key = "target") { TargetSection(state, onAddStorage) }
            }
        }
    }
}

private fun rowKey(r: ShareRow): String = when (r) {
    is ShareRow.Item -> "i:" + r.node.path
    is ShareRow.Loading -> "l:" + (r.parent?.path ?: "/")
    is ShareRow.Failed -> "f:" + (r.parent?.path ?: "/")
    is ShareRow.More -> "m:" + (r.parent?.path ?: "/")
}

/** 页内的卡片：统一外边距与最大宽度。 */
@Composable
private fun Card(modifier: Modifier = Modifier, content: @Composable () -> Unit) {
    val c = Lemuni.colors
    Box(Modifier.fillMaxWidth(), contentAlignment = Alignment.TopCenter) {
        Surface(
            shape = RoundedCornerShape(12.dp), color = c.surface, border = BorderStroke(1.dp, c.line),
            modifier = modifier.widthIn(max = 760.dp).fillMaxWidth().padding(horizontal = 16.dp),
        ) { Box(Modifier.padding(16.dp)) { content() } }
    }
}

/** 目录树是懒加载列表里的多行，用「卡片切片」拼成一张卡片：第一行（表头）圆上角，最后一行圆下角。 */
@Composable
private fun CardSlice(top: Boolean = false, bottom: Boolean = false, content: @Composable () -> Unit) {
    val c = Lemuni.colors
    val shape = RoundedCornerShape(
        topStart = if (top) 12.dp else 0.dp, topEnd = if (top) 12.dp else 0.dp,
        bottomStart = if (bottom) 12.dp else 0.dp, bottomEnd = if (bottom) 12.dp else 0.dp,
    )
    Box(Modifier.fillMaxWidth(), contentAlignment = Alignment.TopCenter) {
        Box(
            Modifier.widthIn(max = 760.dp).fillMaxWidth().padding(horizontal = 16.dp)
                .clip(shape).background(c.surface)
                .drawBehind { sliceOutline(top, bottom, c.line, 1.dp.toPx(), 12.dp.toPx()) }
                .padding(bottom = if (bottom) 4.dp else 0.dp),
        ) { content() }
    }
}

/** 只画卡片外轮廓：中间的切片只有左右两条边，第一片带上边与上圆角，最后一片带下边与下圆角（行与行之间不出现双线）。 */
private fun DrawScope.sliceOutline(top: Boolean, bottom: Boolean, color: Color, w: Float, r: Float) {
    val h = size.height
    val x0 = w / 2
    val x1 = size.width - w / 2
    val y0 = if (top) w / 2 else 0f
    val y1 = if (bottom) h - w / 2 else h
    val path = Path().apply {
        if (top) {
            moveTo(x0, y0 + r)
            arcTo(Rect(x0, y0, x0 + 2 * r, y0 + 2 * r), 180f, 90f, false)
            lineTo(x1 - r, y0)
            arcTo(Rect(x1 - 2 * r, y0, x1, y0 + 2 * r), 270f, 90f, false)
        } else {
            moveTo(x1, y0)
        }
        if (bottom) {
            lineTo(x1, y1 - r)
            arcTo(Rect(x1 - 2 * r, y1 - 2 * r, x1, y1), 0f, 90f, false)
            lineTo(x0 + r, y1)
            arcTo(Rect(x0, y1 - 2 * r, x0 + 2 * r, y1), 90f, 90f, false)
        } else {
            lineTo(x1, y1)
            moveTo(x0, y1)
        }
        lineTo(x0, if (top) y0 + r else y0)
    }
    drawPath(path, color, style = Stroke(width = w))
}

@Composable
private fun LinkInput(state: ShareBrowser) {
    val c = Lemuni.colors
    val ctx = LocalContext.current
    Card {
        Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
            OutlinedTextField(
                state.text, { state.updateText(it) },
                label = { Text(stringResource(R.string.shares_link)) },
                placeholder = { Text(stringResource(R.string.shares_link_hint), color = c.fg3) },
                minLines = 2, maxLines = 4, modifier = Modifier.fillMaxWidth(),
                keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Uri, autoCorrectEnabled = false),
                trailingIcon = {
                    // 只在用户点这里时读剪贴板（Android 10 起只能在有焦点时读，13 起读会有系统提示）
                    IconButton(onClick = {
                        readClipboard(ctx)?.let { t -> state.updateText(t); state.open() }
                    }) { Icon(Icons.Outlined.ContentPaste, stringResource(R.string.shares_paste), tint = c.fg2) }
                },
            )
            Row(verticalAlignment = Alignment.CenterVertically) {
                val auto = !state.passwordEdited && state.password.isEmpty() && state.link?.hasPassword == true
                OutlinedTextField(
                    state.password, { state.updatePassword(it) },
                    label = { Text(stringResource(R.string.shares_password)) },
                    placeholder = if (auto) ({ Text(stringResource(R.string.shares_password_auto), color = c.fg3, maxLines = 1) }) else null,
                    leadingIcon = { Icon(Icons.Outlined.Key, null, tint = c.fg3, modifier = Modifier.size(18.dp)) },
                    singleLine = true, isError = state.passwordProblem,
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Ascii, autoCorrectEnabled = false, imeAction = ImeAction.Go),
                    keyboardActions = KeyboardActions(onGo = { state.open() }),
                    modifier = Modifier.weight(1f),
                )
                Button(
                    onClick = { state.open() }, enabled = state.text.isNotBlank() && state.phase != SharePhase.OPENING,
                    contentPadding = PaddingValues(horizontal = 20.dp), modifier = Modifier.padding(start = 12.dp, top = 6.dp),
                ) { Text(stringResource(R.string.shares_go)) }
            }
        }
    }
}

fun readClipboard(ctx: Context): String? = runCatching {
    val cm = ctx.getSystemService(ClipboardManager::class.java)
    cm.primaryClip?.takeIf { it.itemCount > 0 }?.getItemAt(0)?.coerceToText(ctx)?.toString()?.takeIf { it.isNotBlank() }
}.getOrNull()

/** 一段文字里有多个链接：逐个列出，点哪个打开哪个。 */
@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun LinkChoices(state: ShareBrowser) {
    val c = Lemuni.colors
    Box(Modifier.fillMaxWidth(), contentAlignment = Alignment.TopCenter) {
        FlowRow(
            Modifier.widthIn(max = 760.dp).fillMaxWidth().padding(start = 16.dp, end = 16.dp, top = 10.dp),
            horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            state.links.forEachIndexed { i, l ->
                val on = i == state.index
                Surface(
                    onClick = { state.choose(i) }, shape = RoundedCornerShape(999.dp),
                    color = if (on) c.accentSoft else c.surface, border = BorderStroke(1.dp, if (on) c.accent.copy(alpha = 0.5f) else c.line),
                ) {
                    Row(Modifier.padding(start = 6.dp, end = 12.dp, top = 5.dp, bottom = 5.dp), verticalAlignment = Alignment.CenterVertically) {
                        BrandSquare(l.provider, l.providerName, 20.dp)
                        Text(
                            stringResource(R.string.shares_link_n, i + 1, l.providerName), fontSize = 13.sp,
                            color = if (!l.supported) c.fg3 else if (on) c.accentInk else c.fg, modifier = Modifier.padding(start = 8.dp),
                        )
                    }
                }
            }
        }
    }
}

/** 网盘品牌色方块（与侧栏存储卡片同一套颜色与缩写）。 */
@Composable
fun BrandSquare(driver: String, name: String, size: Dp) {
    Box(
        Modifier.size(size).clip(RoundedCornerShape(if (size >= 32.dp) 8.dp else 6.dp)).background(Color(Storages.brandColor(driver, name))),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            Storages.abbreviation(name), color = Color.White, fontWeight = FontWeight.Bold, maxLines = 1,
            fontSize = if (size >= 32.dp) 12.sp else if (size >= 24.dp) 10.sp else 8.sp,
        )
    }
}

@Composable
private fun OpeningState() {
    val c = Lemuni.colors
    Card(Modifier.padding(top = 12.dp)) {
        Column(Modifier.fillMaxWidth()) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                CircularProgressIndicator(Modifier.size(18.dp), strokeWidth = 2.dp, color = c.accent)
                Text(stringResource(R.string.shares_opening), fontSize = 14.sp, color = c.fg2, modifier = Modifier.padding(start = 12.dp))
            }
            // 骨架行
            repeat(5) { i ->
                Row(Modifier.padding(top = 14.dp), verticalAlignment = Alignment.CenterVertically) {
                    Box(Modifier.size(18.dp).clip(RoundedCornerShape(4.dp)).background(c.surface2))
                    Box(Modifier.padding(start = 12.dp).size(20.dp).clip(RoundedCornerShape(4.dp)).background(c.surface2))
                    Box(Modifier.padding(start = 12.dp).height(12.dp).fillMaxWidth(listOf(0.62f, 0.45f, 0.7f, 0.38f, 0.55f)[i]).clip(RoundedCornerShape(4.dp)).background(c.surface2))
                }
            }
        }
    }
}

/** 错误状态（在本页内）：需要提取码 / 提取码错误 / 已失效 / 需要人工验证 / 不支持的网盘 / 没有同网盘登录存储 / 其他。 */
@Composable
private fun ProblemState(state: ShareBrowser, onAddStorage: () -> Unit) {
    val c = Lemuni.colors
    val ctx = LocalContext.current
    val e = state.error ?: return
    val name = e.providerName.ifEmpty { state.providerName }
    val supported = stringResource(R.string.shares_supported_list)
    val (icon, tint) = when (e.kind) {
        ShareProblem.NEED_PASSWORD, ShareProblem.WRONG_PASSWORD -> Icons.Outlined.Lock to c.warn
        ShareProblem.VERIFICATION -> Icons.Outlined.VerifiedUser to c.warn
        ShareProblem.UNAVAILABLE, ShareProblem.NO_LINK -> Icons.Outlined.LinkOff to c.fg3
        ShareProblem.UNSUPPORTED -> Icons.Outlined.TravelExplore to c.fg3
        ShareProblem.NO_STORAGE -> Icons.Outlined.SwapHoriz to c.accent
        else -> Icons.Outlined.ErrorOutline to c.danger
    }
    val title = when (e.kind) {
        ShareProblem.NO_LINK -> stringResource(R.string.shares_err_no_link_title)
        ShareProblem.UNSUPPORTED -> stringResource(R.string.shares_err_unsupported_title, name)
        ShareProblem.NEED_PASSWORD -> stringResource(R.string.shares_err_need_password_title)
        ShareProblem.WRONG_PASSWORD -> stringResource(R.string.shares_err_wrong_password_title)
        ShareProblem.UNAVAILABLE -> stringResource(R.string.shares_err_unavailable_title)
        ShareProblem.VERIFICATION -> stringResource(R.string.shares_err_verify_title)
        ShareProblem.NO_STORAGE -> stringResource(R.string.shares_err_no_storage_title, name)
        ShareProblem.RATE_LIMITED -> stringResource(R.string.shares_err_rate_title)
        ShareProblem.OTHER -> stringResource(R.string.shares_err_other_title)
    }
    val body = when (e.kind) {
        ShareProblem.NO_LINK, ShareProblem.UNSUPPORTED -> supported
        ShareProblem.NEED_PASSWORD -> stringResource(R.string.shares_err_need_password)
        ShareProblem.WRONG_PASSWORD -> stringResource(R.string.shares_err_wrong_password)
        ShareProblem.UNAVAILABLE -> stringResource(R.string.shares_err_unavailable)
        ShareProblem.VERIFICATION -> stringResource(R.string.shares_err_verify, name)
        ShareProblem.NO_STORAGE -> stringResource(R.string.shares_err_no_storage, name)
        ShareProblem.RATE_LIMITED, ShareProblem.OTHER -> e.message
    }
    Card(Modifier.padding(top = 12.dp)) {
        Column(Modifier.fillMaxWidth().padding(vertical = 12.dp), horizontalAlignment = Alignment.CenterHorizontally) {
            Box(Modifier.size(52.dp).clip(RoundedCornerShape(999.dp)).background(tint.copy(alpha = 0.12f)), contentAlignment = Alignment.Center) {
                Icon(icon, null, tint = tint, modifier = Modifier.size(26.dp))
            }
            Text(title, fontSize = 16.sp, fontWeight = FontWeight.SemiBold, color = c.fg, textAlign = TextAlign.Center, modifier = Modifier.padding(top = 14.dp))
            if (body.isNotEmpty()) Text(
                body, fontSize = 13.sp, color = c.fg2, textAlign = TextAlign.Center, lineHeight = 19.sp,
                modifier = Modifier.padding(top = 6.dp).widthIn(max = 420.dp),
            )
            Row(Modifier.padding(top = 16.dp), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                when (e.kind) {
                    ShareProblem.VERIFICATION -> {
                        OutlinedButton(onClick = { openInBrowser(ctx, state.link?.url ?: state.inspect?.link.orEmpty()) }) {
                            Icon(Icons.AutoMirrored.Outlined.OpenInNew, null, modifier = Modifier.size(16.dp))
                            Text(stringResource(R.string.shares_open_browser), modifier = Modifier.padding(start = 6.dp))
                        }
                        Button(onClick = { state.open(reparse = false) }) { Text(stringResource(R.string.common_retry)) }
                    }
                    ShareProblem.NO_STORAGE -> Button(onClick = onAddStorage) { Text(stringResource(R.string.shares_add_provider_storage, name)) }
                    ShareProblem.RATE_LIMITED, ShareProblem.OTHER -> Button(onClick = { state.open(reparse = false) }) { Text(stringResource(R.string.common_retry)) }
                    else -> {}
                }
            }
        }
    }
}

private fun openInBrowser(ctx: Context, url: String) {
    if (!url.startsWith("https://") && !url.startsWith("http://")) return
    try {
        ctx.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(url)).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
    } catch (_: ActivityNotFoundException) {
    }
}

/** 分享信息：网盘图标与名称、标题、分享者、创建 / 过期时间、文件数与总大小、打开身份。 */
@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun ShareHeader(state: ShareBrowser) {
    val c = Lemuni.colors
    val r = state.inspect ?: return
    val info = r.info
    val loc = Locale.getDefault()
    Card(Modifier.padding(top = 12.dp)) {
        Column {
            Row(verticalAlignment = Alignment.CenterVertically) {
                BrandSquare(r.provider, r.providerName, 40.dp)
                Column(Modifier.padding(start = 12.dp).weight(1f)) {
                    Text(
                        info.title.ifEmpty { Paths.name(r.path).ifEmpty { r.providerName } }, fontSize = 16.sp, fontWeight = FontWeight.SemiBold,
                        color = c.fg, maxLines = 2, overflow = TextOverflow.Ellipsis,
                    )
                    val sub = listOfNotNull(r.providerName, info.owner.takeIf { it.isNotEmpty() }?.let { stringResource(R.string.shares_by, it) })
                    Text(sub.joinToString(" · "), fontSize = 12.sp, color = c.fg2, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.padding(top = 2.dp))
                }
            }
            FlowRow(Modifier.padding(top = 12.dp), horizontalArrangement = Arrangement.spacedBy(6.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                if (info.fileCount >= 0) Meta(
                    if (info.totalSize >= 0) stringResource(R.string.shares_files_size, info.fileCount.toInt(), Format.size(info.totalSize))
                    else stringResource(R.string.shares_files, info.fileCount.toInt()),
                )
                info.created?.let { Meta(stringResource(R.string.shares_created, Format.shortTime(it, loc))) }
                val exp = info.expires
                if (exp == null) Meta(stringResource(R.string.shares_permanent))
                else Meta(stringResource(R.string.shares_expires, Format.shortTime(exp, loc)), warn = exp.epochSecond - System.currentTimeMillis() / 1000 < 3 * 86400)
                Meta(if (r.anonymous) stringResource(R.string.shares_anonymous) else stringResource(R.string.shares_via, r.openedVia))
            }
        }
    }
}

@Composable
private fun Meta(text: String, warn: Boolean = false) {
    val c = Lemuni.colors
    Text(
        text, fontSize = 12.sp, color = if (warn) c.warn else c.fg2, style = TabularNums, maxLines = 1,
        modifier = Modifier.clip(RoundedCornerShape(999.dp)).background(if (warn) c.warnSoft else c.surface2).padding(horizontal = 10.dp, vertical = 4.dp),
    )
}

private fun Tri.toggleable() = when (this) {
    Tri.ON -> ToggleableState.On
    Tri.OFF -> ToggleableState.Off
    Tri.SOME -> ToggleableState.Indeterminate
}

/** 树的表头：全选 + 已选数量与大小。 */
@Composable
private fun TreeHeader(state: ShareBrowser) {
    val c = Lemuni.colors
    Column {
    Spacer(Modifier.height(12.dp))
    CardSlice(top = true) {
        Column {
            Row(
                Modifier.fillMaxWidth().clickable(enabled = !state.busy) { state.selectAll(state.allTri != Tri.ON) }.padding(start = 4.dp, end = 16.dp, top = 4.dp, bottom = 4.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                TriStateCheckbox(state.allTri.toggleable(), onClick = { state.selectAll(state.allTri != Tri.ON) }, enabled = !state.busy)
                Text(stringResource(R.string.shares_select_all), fontSize = 14.sp, fontWeight = FontWeight.Medium, color = c.fg, modifier = Modifier.weight(1f))
                Text(selectionText(state), fontSize = 13.sp, color = if (state.all || state.checked.isNotEmpty()) c.accentInk else c.fg3, style = TabularNums)
            }
            HorizontalDivider(color = c.line)
        }
    }
    }
}

@Composable
fun selectionText(state: ShareBrowser): String {
    if (!state.all && state.checked.isEmpty()) return stringResource(R.string.shares_selected_none)
    val s = state.selection
    val n = s.count.toInt()
    return when {
        s.sizeKnown -> stringResource(R.string.shares_selected, n, Format.size(s.size))
        s.size > 0 -> stringResource(R.string.shares_selected_min, n, Format.size(s.size))
        else -> stringResource(R.string.shares_selected_count, n)
    }
}

@Composable
private fun TreeRow(state: ShareBrowser, row: ShareRow) {
    val c = Lemuni.colors
    val compact = Lemuni.compact
    val indent = 4.dp
    when (row) {
        is ShareRow.Item -> {
            val n = row.node
            val e = n.entry
            Row(
                Modifier.fillMaxWidth().heightIn(min = if (compact) 40.dp else 48.dp)
                    .clickable { if (e.isDir) state.toggleExpand(n) else state.toggle(n) }
                    .padding(start = indent + 20.dp * n.depth, end = 12.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                if (e.isDir) IconButton(onClick = { state.toggleExpand(n) }, modifier = Modifier.size(32.dp)) {
                    Icon(
                        Icons.Outlined.ChevronRight, null, tint = c.fg3,
                        modifier = Modifier.size(18.dp).rotate(if (n.expanded) 90f else 0f),
                    )
                } else Spacer(Modifier.width(32.dp))
                TriStateCheckbox(state.tri(n).toggleable(), onClick = { state.toggle(n) }, enabled = !state.busy)
                EntrySmallIcon(asEntry(e), false, 22.dp)
                Column(Modifier.padding(start = 10.dp).weight(1f)) {
                    Text(e.name, fontSize = 14.sp, color = c.fg, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    val meta = listOfNotNull(
                        if (e.isDir) null else Format.size(e.size),
                        e.modTime?.let { Format.shortTime(it, Locale.getDefault()) },
                    )
                    if (meta.isNotEmpty()) Text(meta.joinToString(" · "), fontSize = 11.sp, color = c.fg3, style = TabularNums, maxLines = 1)
                }
            }
        }
        is ShareRow.Loading -> Row(
            Modifier.fillMaxWidth().height(40.dp).padding(start = indent + 20.dp * row.depth + 40.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            CircularProgressIndicator(Modifier.size(14.dp), strokeWidth = 2.dp, color = c.accent)
            Text(stringResource(R.string.shares_loading), fontSize = 13.sp, color = c.fg2, modifier = Modifier.padding(start = 10.dp))
        }
        is ShareRow.Failed -> Row(
            Modifier.fillMaxWidth().heightIn(min = 40.dp).padding(start = indent + 20.dp * row.depth + 40.dp, end = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Icon(Icons.Outlined.ErrorOutline, null, tint = c.danger, modifier = Modifier.size(16.dp))
            Text(row.message, fontSize = 13.sp, color = c.danger, maxLines = 2, overflow = TextOverflow.Ellipsis, modifier = Modifier.padding(start = 8.dp).weight(1f))
            TextButton(onClick = { state.loadMore(row.parent) }) { Text(stringResource(R.string.common_retry)) }
        }
        is ShareRow.More -> Row(
            Modifier.fillMaxWidth().height(40.dp).clickable { state.loadMore(row.parent) }.padding(start = indent + 20.dp * row.depth + 40.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Icon(Icons.Outlined.ExpandMore, null, tint = c.accent, modifier = Modifier.size(18.dp))
            Text(stringResource(R.string.shares_load_more), fontSize = 13.sp, color = c.accentInk, fontWeight = FontWeight.Medium, modifier = Modifier.padding(start = 8.dp))
        }
    }
}

private fun asEntry(e: ShareEntry) = Entry(e.path, e.name, e.isDir, e.size, e.modTime, "", "", "", "", "", e.hashes)

/** 目标位置、跨网盘中转提示与中转存储、冲突策略。 */
@Composable
private fun TargetSection(state: ShareBrowser, onAddStorage: () -> Unit) {
    val c = Lemuni.colors
    Card(Modifier.padding(top = 12.dp)) {
        Column {
            Text(stringResource(R.string.shares_save_to), fontSize = 12.sp, fontWeight = FontWeight.SemiBold, color = c.fg3)
            Surface(
                onClick = { state.startPick() }, shape = RoundedCornerShape(8.dp), color = c.surface2,
                modifier = Modifier.fillMaxWidth().padding(top = 8.dp),
            ) {
                Row(Modifier.padding(horizontal = 12.dp, vertical = 10.dp), verticalAlignment = Alignment.CenterVertically) {
                    if (state.target.isEmpty()) {
                        Icon(Icons.Outlined.FolderOpen, null, tint = c.fg3, modifier = Modifier.size(22.dp))
                        Text(stringResource(R.string.shares_pick_target), fontSize = 14.sp, color = c.fg2, modifier = Modifier.padding(start = 10.dp).weight(1f))
                    } else {
                        val st = state.targetStorage
                        BrandSquare(state.driverOf(st), st, 30.dp)
                        Column(Modifier.padding(start = 10.dp).weight(1f)) {
                            Text(st, fontSize = 14.sp, fontWeight = FontWeight.Medium, color = c.fg, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            val inner = state.target.removePrefix("/$st").ifEmpty { "/" }
                            Text(inner, fontSize = 12.sp, color = c.fg2, maxLines = 1, overflow = TextOverflow.Ellipsis)
                        }
                    }
                    Text(stringResource(R.string.shares_change), fontSize = 13.sp, color = c.accentInk, fontWeight = FontWeight.Medium)
                }
            }
            if (state.target.isNotEmpty() && !state.crossDrive) Text(
                stringResource(R.string.shares_direct, state.providerName), fontSize = 12.sp, color = c.fg2, modifier = Modifier.padding(top = 8.dp),
            )
            if (state.crossDrive) RelayNotice(state, onAddStorage)
            Text(stringResource(R.string.shares_conflict), fontSize = 12.sp, fontWeight = FontWeight.SemiBold, color = c.fg3, modifier = Modifier.padding(top = 16.dp))
            Segmented(
                listOf(
                    ShareConflict.RENAME to stringResource(R.string.shares_conflict_rename),
                    ShareConflict.SKIP to stringResource(R.string.shares_conflict_skip),
                    ShareConflict.OVERWRITE to stringResource(R.string.shares_conflict_overwrite),
                ),
                state.conflict, Modifier.padding(top = 8.dp),
            ) { state.conflict = it }
        }
    }
}

@Composable
private fun RelayNotice(state: ShareBrowser, onAddStorage: () -> Unit) {
    val c = Lemuni.colors
    val name = state.providerName
    Column(
        Modifier.padding(top = 10.dp).fillMaxWidth().clip(RoundedCornerShape(8.dp)).background(c.warnSoft).padding(12.dp),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Icon(Icons.Outlined.SwapHoriz, null, tint = c.warn, modifier = Modifier.size(18.dp))
            Text(stringResource(R.string.shares_relay_title), fontSize = 13.sp, fontWeight = FontWeight.SemiBold, color = c.warn, modifier = Modifier.padding(start = 8.dp))
        }
        val s = state.selection
        val traffic = when {
            !state.all && state.checked.isEmpty() -> null
            s.sizeKnown -> Format.size(s.size)
            s.size > 0 -> "≥ " + Format.size(s.size)
            else -> null
        }
        Text(
            if (traffic != null) stringResource(R.string.shares_relay_text, name, traffic) else stringResource(R.string.shares_relay_text_unknown, name),
            fontSize = 12.sp, color = c.fg, lineHeight = 18.sp, modifier = Modifier.padding(top = 6.dp),
        )
        if (state.canSaveTo.isEmpty()) {
            Text(stringResource(R.string.shares_relay_none, name), fontSize = 12.sp, color = c.danger, modifier = Modifier.padding(top = 8.dp))
            OutlinedButton(onClick = onAddStorage, modifier = Modifier.padding(top = 8.dp)) { Text(stringResource(R.string.shares_add_provider_storage, name)) }
        } else {
            var open by remember { mutableStateOf(false) }
            Row(Modifier.padding(top = 10.dp), verticalAlignment = Alignment.CenterVertically) {
                Text(stringResource(R.string.shares_relay_storage), fontSize = 12.sp, color = c.fg2)
                Box(Modifier.padding(start = 10.dp)) {
                    Surface(onClick = { open = true }, shape = RoundedCornerShape(8.dp), color = c.surface, border = BorderStroke(1.dp, c.line)) {
                        Row(Modifier.padding(start = 6.dp, end = 4.dp, top = 4.dp, bottom = 4.dp), verticalAlignment = Alignment.CenterVertically) {
                            BrandSquare(state.driverOf(state.relay), state.relay, 20.dp)
                            Text(state.relay, fontSize = 13.sp, color = c.fg, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.padding(start = 8.dp).widthIn(max = 180.dp))
                            Icon(Icons.Outlined.ExpandMore, null, tint = c.fg3, modifier = Modifier.size(18.dp))
                        }
                    }
                    DropdownMenu(open, { open = false }) {
                        state.canSaveTo.forEach { s ->
                            DropdownMenuItem(
                                text = { Text(s) }, leadingIcon = { BrandSquare(state.driverOf(s), s, 22.dp) },
                                onClick = { open = false; state.chooseRelay(s) },
                            )
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun <T> Segmented(options: List<Pair<T, String>>, value: T, modifier: Modifier = Modifier, onChange: (T) -> Unit) {
    val c = Lemuni.colors
    Row(modifier.clip(RoundedCornerShape(8.dp)).background(c.surface2).padding(2.dp)) {
        options.forEach { (v, label) ->
            val on = v == value
            Surface(
                onClick = { onChange(v) }, shape = RoundedCornerShape(6.dp), color = if (on) c.surface else Color.Transparent,
                shadowElevation = if (on) 1.dp else 0.dp, modifier = Modifier.weight(1f, fill = false),
            ) {
                Text(
                    label, fontSize = 13.sp, color = if (on) c.accentInk else c.fg2, fontWeight = if (on) FontWeight.Medium else FontWeight.Normal,
                    maxLines = 1, modifier = Modifier.padding(horizontal = 14.dp, vertical = 6.dp),
                )
            }
        }
    }
}

/** 底部：已选与目标摘要 +「转存」；提交失败的原因显示在这里。 */
@Composable
private fun SaveBar(state: ShareBrowser, onSaved: (Task) -> Unit) {
    val c = Lemuni.colors
    Surface(color = c.surface, shadowElevation = 8.dp, border = BorderStroke(1.dp, c.line)) {
        Column(Modifier.fillMaxWidth().navigationBarsPadding().padding(horizontal = 16.dp, vertical = 10.dp)) {
            state.saveError?.let {
                Text(it, fontSize = 12.sp, color = c.danger, maxLines = 3, overflow = TextOverflow.Ellipsis, modifier = Modifier.padding(bottom = 8.dp))
            }
            Row(verticalAlignment = Alignment.CenterVertically) {
                Column(Modifier.weight(1f)) {
                    Text(selectionText(state), fontSize = 14.sp, fontWeight = FontWeight.Medium, color = c.fg, style = TabularNums, maxLines = 1)
                    if (state.target.isNotEmpty()) Text(
                        "→ " + state.target, fontSize = 12.sp, color = c.fg2, maxLines = 1, overflow = TextOverflow.Ellipsis,
                    )
                }
                Button(
                    onClick = { state.save(onSaved) }, enabled = state.canSave,
                    contentPadding = PaddingValues(horizontal = 24.dp), modifier = Modifier.padding(start = 12.dp),
                ) {
                    if (state.saving) CircularProgressIndicator(Modifier.size(16.dp), strokeWidth = 2.dp, color = c.onAccent)
                    else Text(stringResource(R.string.shares_save))
                }
            }
        }
    }
}

/** 目标位置选择器（本页内）：根目录列出存储（能直接转存的标出），往下只列目录。 */
@Composable
private fun TargetPicker(state: ShareBrowser, modifier: Modifier) {
    val c = Lemuni.colors
    val dir = state.pickDir
    Column(modifier.fillMaxWidth()) {
        Row(Modifier.fillMaxWidth().padding(horizontal = 8.dp, vertical = 4.dp), verticalAlignment = Alignment.CenterVertically) {
            IconButton(enabled = !Paths.isRoot(dir), onClick = { state.openPickDir(Paths.parent(dir)) }) {
                Icon(Icons.AutoMirrored.Outlined.ArrowBack, stringResource(R.string.common_back), tint = if (Paths.isRoot(dir)) c.fg3 else c.fg2)
            }
            Text(
                if (Paths.isRoot(dir)) stringResource(R.string.side_storages) else dir, fontSize = 13.sp, color = c.fg2,
                maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f),
            )
        }
        HorizontalDivider(color = c.line)
        Box(Modifier.weight(1f).fillMaxWidth()) {
            val list = state.pickItems
            val err = state.pickError
            when {
                err != null -> Column(Modifier.align(Alignment.Center).padding(24.dp), horizontalAlignment = Alignment.CenterHorizontally) {
                    Text(err, fontSize = 13.sp, color = c.fg2, textAlign = TextAlign.Center)
                    OutlinedButton(onClick = { state.openPickDir(dir) }, modifier = Modifier.padding(top = 12.dp)) { Text(stringResource(R.string.common_retry)) }
                }
                list == null -> CircularProgressIndicator(Modifier.align(Alignment.Center).size(28.dp), color = c.accent)
                list.isEmpty() -> Text(stringResource(R.string.files_no_subfolders), fontSize = 13.sp, color = c.fg3, modifier = Modifier.align(Alignment.Center))
                else -> LazyColumn(Modifier.fillMaxSize()) {
                    items(list, key = { it.path }) { e ->
                        Row(
                            Modifier.fillMaxWidth().clickable { state.openPickDir(e.path) }.padding(horizontal = 16.dp, vertical = 10.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            if (e.isStorage) BrandSquare(e.driver, e.name, 30.dp) else EntrySmallIcon(e, false, 24.dp)
                            Text(e.name, fontSize = 14.sp, color = c.fg, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.padding(start = 12.dp).weight(1f))
                            if (e.isStorage && e.name in state.canSaveTo) Text(
                                stringResource(R.string.shares_direct_tag), fontSize = 11.sp, color = c.accentInk,
                                modifier = Modifier.clip(RoundedCornerShape(999.dp)).background(c.accentSoft).padding(horizontal = 8.dp, vertical = 2.dp),
                            )
                            Icon(Icons.Outlined.ChevronRight, null, tint = c.fg3, modifier = Modifier.padding(start = 6.dp).size(18.dp))
                        }
                    }
                }
            }
        }
        Surface(color = c.surface, border = BorderStroke(1.dp, c.line)) {
            Row(
                Modifier.fillMaxWidth().navigationBarsPadding().padding(horizontal = 12.dp, vertical = 8.dp),
                horizontalArrangement = Arrangement.End, verticalAlignment = Alignment.CenterVertically,
            ) {
                TextButton(onClick = { state.cancelPick() }) { Text(stringResource(R.string.common_cancel)) }
                Button(enabled = !Paths.isRoot(dir), onClick = { state.confirmPick() }, modifier = Modifier.padding(start = 8.dp)) {
                    Text(stringResource(R.string.files_choose_here))
                }
            }
        }
    }
}

/** 平板 / 折叠屏展开：对话框里的同一页（宽 720、高随窗口）。 */
@Composable
fun ShareSaveDialogFrame(onDismiss: () -> Unit, content: @Composable (Modifier) -> Unit) {
    androidx.compose.ui.window.Dialog(
        onDismissRequest = onDismiss,
        properties = androidx.compose.ui.window.DialogProperties(usePlatformDefaultWidth = false, dismissOnClickOutside = false),
    ) {
        BoxWithConstraints(Modifier.fillMaxSize().padding(24.dp), contentAlignment = Alignment.Center) {
            Surface(
                shape = RoundedCornerShape(16.dp), color = Lemuni.colors.win, shadowElevation = 12.dp,
                modifier = Modifier.widthIn(max = 720.dp).fillMaxWidth().heightIn(max = 860.dp).fillMaxHeight(),
            ) { content(Modifier.fillMaxSize()) }
        }
    }
}
