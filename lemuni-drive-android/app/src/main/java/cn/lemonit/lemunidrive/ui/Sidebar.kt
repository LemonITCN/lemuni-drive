package cn.lemonit.lemunidrive.ui

import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Add
import androidx.compose.material.icons.outlined.DeleteOutline
import androidx.compose.material.icons.outlined.Dns
import androidx.compose.material.icons.outlined.Settings
import androidx.compose.material.icons.outlined.Share
import androidx.compose.material.icons.outlined.SwapVert
import androidx.compose.material.icons.outlined.WarningAmber
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import cn.lemonit.lemunidrive.R
import cn.lemonit.lemunidrive.core.Entry
import cn.lemonit.lemunidrive.core.Quota
import cn.lemonit.lemunidrive.logic.Format
import cn.lemonit.lemunidrive.logic.Storages
import cn.lemonit.lemunidrive.ui.files.Workspace
import cn.lemonit.lemunidrive.ui.theme.Lemuni
import cn.lemonit.lemunidrive.ui.theme.TabularNums

/**
 * 侧栏（docs/design.md §2）：「存储」分组每个存储一张小卡片（品牌色方块、名称、容量条或「N 个存储桶」、
 * 需要重新登录的徽标），末尾「添加存储」虚线按钮；「活动」分组：传输（进行中数量）、回收站、我的分享（有支持分享的存储时）；底部：身份 + 设置。
 * 没有「全部文件」。
 */
@Composable
fun Sidebar(
    ws: Workspace,
    dest: Dest,
    activeTransfers: Int,
    onStorage: (name: String, otherPane: Boolean) -> Unit,
    onDest: (Dest) -> Unit,
    onAddStorage: () -> Unit,
    modifier: Modifier = Modifier,
    width: androidx.compose.ui.unit.Dp = 248.dp,
) {
    val c = Lemuni.colors
    val compact = Lemuni.compact
    Column(modifier.width(width).fillMaxHeight().background(c.side)) {
        Row(Modifier.padding(start = 20.dp, end = 16.dp, top = 20.dp, bottom = 12.dp), verticalAlignment = Alignment.CenterVertically) {
            Icon(painterResource(R.drawable.ic_logo), null, modifier = Modifier.size(26.dp), tint = Color.Unspecified)
            Text(stringResource(R.string.app_name), fontSize = 16.sp, fontWeight = FontWeight.SemiBold, color = c.fg, modifier = Modifier.padding(start = 10.dp))
        }
        Column(Modifier.weight(1f).verticalScroll(rememberScrollState()).padding(horizontal = 12.dp)) {
            GroupLabel(stringResource(R.string.side_storages))
            val current = if (dest == Dest.FILES) ws.pane.storage else ""
            ws.storages.forEach { s ->
                StorageCard(
                    s, ws.quotas[s.name], ws.bucketCounts[s.name], selected = s.name == current, compact = compact, canSplit = ws.split,
                    onClick = { onStorage(s.name, false) }, onOtherPane = { onStorage(s.name, true) },
                )
                Spacer(Modifier.height(if (compact) 4.dp else 6.dp))
            }
            AddStorageButton(onAddStorage)
            GroupLabel(stringResource(R.string.side_activity), Modifier.padding(top = 16.dp))
            NavRow(stringResource(R.string.nav_transfers), Icons.Outlined.SwapVert, dest == Dest.TRANSFERS, badge = activeTransfers) { onDest(Dest.TRANSFERS) }
            NavRow(stringResource(R.string.nav_trash), Icons.Outlined.DeleteOutline, dest == Dest.TRASH) { onDest(Dest.TRASH) }
            // 只有存在声明了原生分享的存储时才显示（docs/spec.md §8.5）
            if (ws.showMyShares) NavRow(stringResource(R.string.nav_my_shares), Icons.Outlined.Share, dest == Dest.SHARES) { onDest(Dest.SHARES) }
            Spacer(Modifier.height(12.dp))
        }
        Box(Modifier.fillMaxWidth().height(1.dp).background(c.line))
        Row(Modifier.fillMaxWidth().padding(start = 16.dp, end = 8.dp, top = 8.dp, bottom = 8.dp), verticalAlignment = Alignment.CenterVertically) {
            Box(Modifier.size(30.dp).clip(RoundedCornerShape(999.dp)).background(c.accentSoft), contentAlignment = Alignment.Center) {
                Text(stringResource(R.string.side_me_short), fontSize = 12.sp, fontWeight = FontWeight.SemiBold, color = c.accentInk)
            }
            Column(Modifier.padding(start = 10.dp).weight(1f)) {
                Text(stringResource(R.string.side_me), fontSize = 13.sp, fontWeight = FontWeight.Medium, color = c.fg, maxLines = 1)
                Text(stringResource(R.string.side_me_hint), fontSize = 11.sp, color = c.fg3, maxLines = 1)
            }
            IconButton(onClick = { onDest(Dest.SETTINGS) }) {
                Icon(Icons.Outlined.Settings, stringResource(R.string.nav_settings), tint = if (dest == Dest.SETTINGS) c.accent else c.fg2)
            }
        }
    }
}

@Composable
private fun GroupLabel(text: String, modifier: Modifier = Modifier) {
    Text(
        text, fontSize = 12.sp, fontWeight = FontWeight.SemiBold, color = Lemuni.colors.fg3,
        modifier = modifier.padding(start = 8.dp, top = 4.dp, bottom = 8.dp),
    )
}

/** 存储卡片。长按（分屏时）在另一侧窗格打开。 */
@OptIn(ExperimentalFoundationApi::class)
@Composable
fun StorageCard(
    s: Entry,
    quota: Quota?,
    buckets: Int?,
    selected: Boolean,
    compact: Boolean,
    canSplit: Boolean,
    onClick: () -> Unit,
    onOtherPane: () -> Unit,
) {
    val c = Lemuni.colors
    var menu by remember { mutableStateOf(false) }
    Box {
        Surface(
            shape = RoundedCornerShape(12.dp),
            color = if (selected) c.accentSoft else c.surface,
            border = BorderStroke(1.dp, if (selected) c.accent.copy(alpha = 0.5f) else c.line),
            modifier = Modifier.fillMaxWidth().clip(RoundedCornerShape(12.dp))
                .combinedClickable(onClick = onClick, onLongClick = { if (canSplit) menu = true }),
        ) {
            Row(Modifier.padding(horizontal = 10.dp, vertical = if (compact) 7.dp else 10.dp), verticalAlignment = Alignment.CenterVertically) {
                Box(
                    Modifier.size(if (compact) 28.dp else 34.dp).clip(RoundedCornerShape(8.dp)).background(Color(Storages.brandColor(s.driver, s.name))),
                    contentAlignment = Alignment.Center,
                ) {
                    if (s.kind == "remote") Icon(Icons.Outlined.Dns, null, tint = Color.White, modifier = Modifier.size(16.dp))
                    else Text(Storages.abbreviation(s.name), color = Color.White, fontSize = if (compact) 11.sp else 12.sp, fontWeight = FontWeight.Bold, maxLines = 1)
                }
                Column(Modifier.padding(start = 10.dp).weight(1f)) {
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Text(
                            s.name, fontSize = 13.sp, fontWeight = FontWeight.SemiBold, color = if (selected) c.accentInk else c.fg,
                            maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f, fill = false),
                        )
                        if (s.needsLogin) Icon(Icons.Outlined.WarningAmber, null, tint = c.warn, modifier = Modifier.padding(start = 4.dp).size(14.dp))
                    }
                    when {
                        s.needsLogin -> Badge(stringResource(R.string.storages_needs_login), c.warn, c.warnSoft)
                        Storages.isAccount(s.driver) -> Sub(if (buckets != null) stringResource(R.string.side_buckets, buckets) else stringResource(R.string.side_account))
                        quota != null && quota.total > 0 -> {
                            val f = Format.fraction(quota.used, quota.total)
                            Box(Modifier.padding(top = 6.dp).fillMaxWidth().height(4.dp).clip(RoundedCornerShape(2.dp)).background(c.line)) {
                                Box(Modifier.fillMaxWidth(f).height(4.dp).clip(RoundedCornerShape(2.dp)).background(if (f > 0.9f) c.warn else c.accent))
                            }
                            Text(
                                stringResource(R.string.files_quota, Format.size(quota.used), Format.size(quota.total)),
                                fontSize = 11.sp, color = c.fg3, style = TabularNums, maxLines = 1, modifier = Modifier.padding(top = 3.dp),
                            )
                        }
                        !compact -> Sub(if (s.kind == "remote") stringResource(R.string.files_remote_server) else s.driver)
                    }
                }
            }
        }
        DropdownMenu(menu, { menu = false }) {
            DropdownMenuItem(text = { Text(stringResource(R.string.side_open_other_pane)) }, onClick = { menu = false; onOtherPane() })
        }
    }
}

@Composable
private fun Sub(text: String) {
    Text(text, fontSize = 11.sp, color = Lemuni.colors.fg3, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.padding(top = 2.dp))
}

@Composable
private fun Badge(text: String, fg: Color, bg: Color) {
    Text(
        text, fontSize = 10.sp, fontWeight = FontWeight.Medium, color = fg, maxLines = 1,
        modifier = Modifier.padding(top = 3.dp).clip(RoundedCornerShape(999.dp)).background(bg).padding(horizontal = 6.dp, vertical = 1.dp),
    )
}

/** 「添加存储」虚线按钮。 */
@Composable
private fun AddStorageButton(onClick: () -> Unit) {
    val c = Lemuni.colors
    Box(
        Modifier.fillMaxWidth().height(40.dp).clip(RoundedCornerShape(12.dp)).clickable(onClick = onClick),
        contentAlignment = Alignment.Center,
    ) {
        Canvas(Modifier.matchParentSize()) {
            drawRoundRect(
                c.fg3.copy(alpha = 0.6f), cornerRadius = CornerRadius(12.dp.toPx()),
                style = Stroke(width = 1.dp.toPx(), pathEffect = PathEffect.dashPathEffect(floatArrayOf(8f, 6f))),
            )
        }
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.Center) {
            Icon(Icons.Outlined.Add, null, tint = c.fg2, modifier = Modifier.size(16.dp))
            Text(stringResource(R.string.storages_add), fontSize = 13.sp, color = c.fg2, modifier = Modifier.padding(start = 6.dp))
        }
    }
}

@Composable
private fun NavRow(label: String, icon: ImageVector, selected: Boolean, badge: Int = 0, onClick: () -> Unit) {
    val c = Lemuni.colors
    Row(
        Modifier.fillMaxWidth().height(40.dp).clip(RoundedCornerShape(8.dp)).background(if (selected) c.accentSoft else Color.Transparent)
            .clickable(onClick = onClick).padding(horizontal = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Icon(icon, null, tint = if (selected) c.accentInk else c.fg2, modifier = Modifier.size(18.dp))
        Text(label, fontSize = 14.sp, color = if (selected) c.accentInk else c.fg, modifier = Modifier.padding(start = 12.dp).weight(1f))
        if (badge > 0) Text(
            badge.toString(), fontSize = 11.sp, fontWeight = FontWeight.SemiBold, color = c.onAccent, style = TabularNums,
            modifier = Modifier.clip(RoundedCornerShape(999.dp)).background(c.accent).padding(horizontal = 7.dp, vertical = 1.dp),
        )
    }
}
