package cn.lemonit.lemunidrive.ui.files

import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.grid.GridCells
import androidx.compose.foundation.lazy.grid.GridItemSpan
import androidx.compose.foundation.lazy.grid.LazyVerticalGrid
import androidx.compose.foundation.lazy.grid.items
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.ArrowDownward
import androidx.compose.material.icons.outlined.ArrowUpward
import androidx.compose.material.icons.outlined.CheckCircle
import androidx.compose.material.icons.outlined.ErrorOutline
import androidx.compose.material.icons.outlined.MoreHoriz
import androidx.compose.material.icons.outlined.RadioButtonUnchecked
import androidx.compose.material.icons.outlined.ViewColumn
import androidx.compose.material3.Checkbox
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import cn.lemonit.lemunidrive.R
import cn.lemonit.lemunidrive.core.Entry
import cn.lemonit.lemunidrive.logic.CardSizes
import cn.lemonit.lemunidrive.logic.Column
import cn.lemonit.lemunidrive.logic.ColumnLayout
import cn.lemonit.lemunidrive.logic.FileLabel
import cn.lemonit.lemunidrive.logic.Format
import cn.lemonit.lemunidrive.logic.Paths
import cn.lemonit.lemunidrive.logic.SortOrder
import cn.lemonit.lemunidrive.logic.Storages
import cn.lemonit.lemunidrive.ui.theme.Lemuni
import cn.lemonit.lemunidrive.ui.theme.TabularNums
import java.util.Locale
import kotlin.math.roundToInt

/** 条目在卡片 / 列表里的显示名（按外观设置决定是否显示扩展名）。 */
@Composable
fun shownName(e: Entry): String = Storages.displayName(e.name, e.isDir, Lemuni.appearance.showExtensions)

/** 种类列与卡片副标题里的类型名。 */
@Composable
fun kindName(e: Entry, bucket: Boolean): String = when {
    bucket -> stringResource(R.string.kind_bucket)
    e.isDir -> stringResource(R.string.kind_folder)
    else -> stringResource(
        when (FileLabel.of(e.name, e.mime, false)) {
            FileLabel.FOLDER -> R.string.kind_folder
            FileLabel.IMAGE -> R.string.kind_image
            FileLabel.VIDEO -> R.string.kind_video
            FileLabel.AUDIO -> R.string.kind_audio
            FileLabel.PDF -> R.string.kind_pdf
            FileLabel.DOC -> R.string.kind_doc
            FileLabel.SHEET -> R.string.kind_sheet
            FileLabel.SLIDE -> R.string.kind_slide
            FileLabel.ARCHIVE -> R.string.kind_archive
            FileLabel.CODE -> R.string.kind_code
            FileLabel.TEXT -> R.string.kind_text
            FileLabel.APP -> R.string.kind_app
            FileLabel.OTHER -> R.string.kind_file
        },
    )
}

private fun time(t: java.time.Instant?) = Format.shortTime(t, Locale.getDefault())

/** 卡片第二行：文件为「大小 · 修改时间」，文件夹为修改时间，存储桶为「地域 · 存储类别」。 */
@Composable
private fun cardSecondary(e: Entry, bucket: Boolean): String = when {
    bucket -> listOf(e.region, e.storageClass).filter { it.isNotEmpty() }.joinToString(" · ").ifEmpty { stringResource(R.string.kind_bucket) }
    e.isDir -> if (e.modTime != null) time(e.modTime) else stringResource(R.string.kind_folder)
    else -> listOfNotNull(Format.size(e.size), e.modTime?.let { time(it) }).joinToString(" · ")
}

/**
 * 双指缩放改卡片大小（docs/design.md §3：像资源管理器调图标大小）：两指按下时接管手势，
 * 过程中只改显示，松手后保存。单指照常滚动。
 */
fun Modifier.pinchToResize(current: () -> Int, onChange: (Int) -> Unit, onEnd: () -> Unit): Modifier = pointerInput(Unit) {
    awaitEachGesture {
        awaitFirstDown(requireUnconsumed = false)
        var active = false
        var startDist = 0f
        var start = current()
        do {
            val ev = awaitPointerEvent(PointerEventPass.Initial)
            val down = ev.changes.filter { it.pressed }
            if (down.size >= 2) {
                val d = (down[0].position - down[1].position).getDistance()
                if (!active) {
                    active = true; startDist = d; start = current()
                } else if (startDist > 0f) onChange(CardSizes.pinch(start, d / startDist))
                ev.changes.forEach { it.consume() }
            }
        } while (ev.changes.any { it.pressed })
        if (active) onEnd()
    }
}

/** 卡片（图标）视图：网格按卡片宽度自适应列数。 */
@OptIn(ExperimentalFoundationApi::class)
@Composable
fun CardGrid(
    pane: BrowserPane,
    items: List<Entry>,
    onOpen: (Entry) -> Unit,
    onMenu: (Entry) -> Unit,
    modifier: Modifier = Modifier,
) {
    val size = pane.view.cardSize
    val compact = Lemuni.compact
    val gap = if (compact) 8.dp else 12.dp
    val bucket = pane.isBucketList
    LazyVerticalGrid(
        GridCells.Adaptive(size.dp),
        modifier.fillMaxSize().pinchToResize({ pane.view.cardSize }, { pane.previewCardSize(it) }, { pane.commitCardSize() }),
        contentPadding = PaddingValues(start = if (compact) 12.dp else 16.dp, end = if (compact) 12.dp else 16.dp, top = if (compact) 12.dp else 16.dp, bottom = 88.dp),
        verticalArrangement = Arrangement.spacedBy(gap), horizontalArrangement = Arrangement.spacedBy(gap),
    ) {
        items(items, key = { it.path }) { e ->
            FileCard(
                e, bucket = bucket, selected = e.path in pane.selected, selecting = pane.selecting, cardSize = size,
                onClick = { onOpen(e) }, onLongClick = { pane.toggle(e) }, onMenu = { onMenu(e) },
            )
        }
        if (pane.next != null) item(span = { GridItemSpan(maxLineSpan) }) {
            LaunchedEffect(pane.next) { pane.loadMore() }
            Box(Modifier.fillMaxWidth().padding(16.dp), contentAlignment = Alignment.Center) { CircularProgressIndicator(Modifier.size(22.dp), strokeWidth = 2.dp) }
        }
    }
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
fun FileCard(
    e: Entry,
    bucket: Boolean,
    selected: Boolean,
    selecting: Boolean,
    cardSize: Int,
    onClick: () -> Unit,
    onLongClick: () -> Unit,
    onMenu: () -> Unit,
) {
    val c = Lemuni.colors
    val pad = if (Lemuni.compact) 6.dp else 8.dp
    Box {
        Surface(
            shape = RoundedCornerShape(12.dp),
            color = if (selected) c.accentSoft else c.surface,
            border = BorderStroke(if (selected) 1.5.dp else 1.dp, if (selected) c.accent else c.line),
            shadowElevation = if (selected) 0.dp else 1.dp,
            modifier = Modifier.fillMaxWidth().clip(RoundedCornerShape(12.dp)).combinedClickable(onClick = onClick, onLongClick = onLongClick),
        ) {
            Column(Modifier.padding(pad)) {
                BoxWithConstraints(
                    Modifier.fillMaxWidth().aspectRatio(4f / 3f).clip(RoundedCornerShape(8.dp)).background(c.surface2),
                    contentAlignment = Alignment.Center,
                ) { EntryArtwork(e, bucket, maxWidth) }
                Spacer(Modifier.height(if (cardSize < 120) 6.dp else 8.dp))
                Text(
                    shownName(e), maxLines = 1, overflow = TextOverflow.Ellipsis,
                    fontSize = if (cardSize < 120) 12.sp else 13.sp, fontWeight = FontWeight.Medium,
                    color = if (selected) c.accentInk else c.fg,
                )
                Text(
                    cardSecondary(e, bucket), maxLines = 1, overflow = TextOverflow.Ellipsis, fontSize = 11.sp,
                    color = c.fg2, style = TabularNums, modifier = Modifier.padding(top = 1.dp),
                )
            }
        }
        if (selecting) {
            SelectMark(selected, Modifier.align(Alignment.TopEnd).padding(pad + 4.dp))
        } else if (cardSize >= 112 && !e.isStorage) {
            Surface(
                shape = CircleShape, color = c.surface.copy(alpha = 0.86f), border = BorderStroke(1.dp, c.line),
                modifier = Modifier.align(Alignment.TopEnd).padding(pad + 4.dp).size(26.dp),
                onClick = onMenu,
            ) {
                Box(contentAlignment = Alignment.Center) {
                    Icon(Icons.Outlined.MoreHoriz, stringResource(R.string.common_more), tint = c.fg2, modifier = Modifier.size(16.dp))
                }
            }
        }
    }
}

@Composable
private fun SelectMark(selected: Boolean, modifier: Modifier = Modifier) {
    val c = Lemuni.colors
    Box(modifier.size(22.dp).background(c.surface, CircleShape), contentAlignment = Alignment.Center) {
        Icon(
            if (selected) Icons.Outlined.CheckCircle else Icons.Outlined.RadioButtonUnchecked, null,
            tint = if (selected) c.accent else c.fg3, modifier = Modifier.size(22.dp),
        )
    }
}

/** 列表里的小图标：文件夹强调色，文件按类型着色。 */
@Composable
fun EntrySmallIcon(e: Entry, bucket: Boolean, iconSize: Dp = 20.dp) {
    when {
        bucket -> BucketGlyph(Modifier.size(iconSize))
        e.isDir -> FolderGlyph(Modifier.size(width = iconSize, height = iconSize * 0.82f))
        else -> {
            val l = FileLabel.of(e.name, e.mime, false)
            val c = Lemuni.colors
            Box(Modifier.size(iconSize), contentAlignment = Alignment.Center) {
                Canvas(Modifier.size(width = iconSize * 0.78f, height = iconSize)) {
                    val w = size.width
                    val h = size.height
                    val fold = w * 0.32f
                    val r = w * 0.12f
                    val page = androidx.compose.ui.graphics.Path().apply {
                        moveTo(r, 0f); lineTo(w - fold, 0f); lineTo(w, fold); lineTo(w, h - r)
                        quadraticTo(w, h, w - r, h); lineTo(r, h); quadraticTo(0f, h, 0f, h - r); lineTo(0f, r); quadraticTo(0f, 0f, r, 0f); close()
                    }
                    drawPath(page, c.surface)
                    drawPath(page, c.fg3.copy(alpha = 0.7f), style = Stroke(width = 1.2.dp.toPx()))
                    drawRoundRect(Color(l.color), topLeft = Offset(-w * 0.08f, h * 0.56f), size = Size(w * 0.82f, h * 0.3f), cornerRadius = CornerRadius(h * 0.08f))
                }
            }
        }
    }
}

/** 一个单元格的文字。 */
@Composable
private fun cellText(col: Column, e: Entry, bucket: Boolean): String = when (col) {
    Column.NAME -> shownName(e)
    Column.MODIFIED -> if (e.modTime != null) time(e.modTime) else "—"
    Column.SIZE -> if (e.isDir) "—" else Format.size(e.size)
    Column.KIND -> kindName(e, bucket)
    Column.PATH -> Paths.parent(e.path)
    Column.HASH -> e.hashes.entries.firstOrNull()?.let { "${it.key} ${it.value.take(12)}" } ?: "—"
    Column.STORAGE_CLASS -> e.storageClass.ifEmpty { "—" }
    Column.REGION -> e.region.ifEmpty { "—" }
    Column.CREATED -> e.created?.let { time(it) } ?: "—"
}

@Composable
fun columnLabel(col: Column, bucket: Boolean): String = stringResource(
    when (col) {
        Column.NAME -> if (bucket) R.string.col_bucket else R.string.col_name
        Column.MODIFIED -> R.string.col_modified
        Column.SIZE -> R.string.col_size
        Column.KIND -> R.string.col_kind
        Column.PATH -> R.string.col_path
        Column.HASH -> R.string.col_hash
        Column.STORAGE_CLASS -> R.string.col_storage_class
        Column.REGION -> R.string.col_region
        Column.CREATED -> R.string.col_created
    },
)

private val TRAILING = 40.dp

/**
 * 列表（详细）视图：像访达列表 / 资源管理器「详细信息」。点表头排序，拖表头分隔线调列宽，
 * 长按表头或点表头末尾的列按钮选择显示哪些列；行高随密度；斑马纹淡。放不下时整张表横向滚动。
 */
@OptIn(ExperimentalFoundationApi::class)
@Composable
fun ListTable(
    ws: Workspace,
    pane: BrowserPane,
    items: List<Entry>,
    onOpen: (Entry) -> Unit,
    onMenu: (Entry) -> Unit,
    modifier: Modifier = Modifier,
) {
    val c = Lemuni.colors
    val ctx = pane.listContext
    val bucket = pane.isBucketList
    var layout by remember(ws.columnsVersion, ctx) { mutableStateOf(ws.columns(ctx)) }
    val rowH = if (Lemuni.compact) 36.dp else 44.dp
    BoxWithConstraints(modifier.fillMaxSize()) {
        val full = maxWidth
        if (full < NARROW_LIST) {
            NarrowList(pane, items, layout, bucket, ColumnLayout.choices(ctx), onOpen, onMenu) { col -> layout = layout.toggle(col); ws.setColumns(ctx, layout) }
            return@BoxWithConstraints
        }
        val avail = (full - TRAILING - 16.dp).value.roundToInt()
        val nameW = layout.nameWidth(avail)
        val total = (nameW + layout.fixedWidth()).dp + TRAILING + 16.dp
        val scroll = rememberScrollState()
        Box(Modifier.fillMaxSize().then(if (total > full) Modifier.horizontalScroll(scroll) else Modifier)) {
            Column(Modifier.width(maxOf(total, full))) {
                TableHeader(
                    layout, nameW, bucket, pane.view.sort, choices = ColumnLayout.choices(ctx),
                    onSort = { pane.setSort(it) },
                    onResize = { col, d -> layout = layout.resize(col, d) },
                    onCommit = { ws.setColumns(ctx, layout) },
                    onToggle = { col -> layout = layout.toggle(col); ws.setColumns(ctx, layout) },
                )
                HorizontalDivider(color = c.line)
                LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(bottom = 88.dp)) {
                    itemsIndexed(items, key = { _, e -> e.path }) { i, e ->
                        val sel = e.path in pane.selected
                        val bg = when {
                            sel -> c.accentSoft
                            i % 2 == 1 -> c.surface2.copy(alpha = 0.6f)
                            else -> Color.Transparent
                        }
                        Row(
                            Modifier.fillMaxWidth().height(rowH).background(bg)
                                .combinedClickable(onClick = { onOpen(e) }, onLongClick = { pane.toggle(e) })
                                .padding(start = 8.dp, end = 8.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            for (col in layout.visible) {
                                val w = if (col == Column.NAME) nameW.dp else layout.width(col).dp
                                if (col == Column.NAME) {
                                    Row(Modifier.width(w).padding(end = 8.dp), verticalAlignment = Alignment.CenterVertically) {
                                        if (pane.selecting) {
                                            Icon(
                                                if (sel) Icons.Outlined.CheckCircle else Icons.Outlined.RadioButtonUnchecked, null,
                                                tint = if (sel) c.accent else c.fg3, modifier = Modifier.size(20.dp),
                                            )
                                        } else EntrySmallIcon(e, bucket)
                                        Text(
                                            shownName(e), maxLines = 1, overflow = TextOverflow.Ellipsis, fontSize = 14.sp,
                                            color = if (sel) c.accentInk else c.fg, modifier = Modifier.padding(start = 10.dp),
                                        )
                                    }
                                } else {
                                    Text(
                                        cellText(col, e, bucket), maxLines = 1, overflow = TextOverflow.Ellipsis, fontSize = 13.sp,
                                        color = c.fg2, style = TabularNums,
                                        textAlign = if (col == Column.SIZE) TextAlign.End else TextAlign.Start,
                                        modifier = Modifier.width(w).padding(horizontal = 8.dp),
                                    )
                                }
                            }
                            Box(Modifier.width(TRAILING), contentAlignment = Alignment.Center) {
                                if (!pane.selecting && !e.isStorage) IconButton(onClick = { onMenu(e) }, modifier = Modifier.size(32.dp)) {
                                    Icon(Icons.Outlined.MoreHoriz, stringResource(R.string.common_more), tint = c.fg3, modifier = Modifier.size(18.dp))
                                }
                            }
                        }
                    }
                    if (pane.next != null) item {
                        LaunchedEffect(pane.next) { pane.loadMore() }
                        Box(Modifier.fillMaxWidth().padding(16.dp), contentAlignment = Alignment.Center) { CircularProgressIndicator(Modifier.size(22.dp), strokeWidth = 2.dp) }
                    }
                }
            }
        }
    }
}

/** 窄于这个宽度（手机竖屏）时列表改成两行：名称 + 其余显示列的值；表头变成排序标签。 */
private val NARROW_LIST = 520.dp

@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun NarrowList(
    pane: BrowserPane,
    items: List<Entry>,
    layout: ColumnLayout,
    bucket: Boolean,
    choices: List<Column>,
    onOpen: (Entry) -> Unit,
    onMenu: (Entry) -> Unit,
    onToggle: (Column) -> Unit,
) {
    val c = Lemuni.colors
    val sort = pane.view.sort
    var menu by remember { mutableStateOf(false) }
    val rowH = if (Lemuni.compact) 50.dp else 58.dp
    Column(Modifier.fillMaxSize()) {
        Row(Modifier.fillMaxWidth().height(36.dp).background(c.surface).padding(start = 8.dp), verticalAlignment = Alignment.CenterVertically) {
            Row(Modifier.weight(1f).horizontalScroll(rememberScrollState()), verticalAlignment = Alignment.CenterVertically) {
                for (col in layout.visible) {
                    val k = col.sortKey ?: continue
                    val on = sort.key == k
                    Row(
                        Modifier.clip(RoundedCornerShape(999.dp)).background(if (on) c.accentSoft else Color.Transparent)
                            .combinedClickable(onClick = {
                                pane.setSort(if (on) sort.copy(ascending = !sort.ascending) else SortOrder(k, col == Column.NAME || col == Column.KIND || col == Column.PATH))
                            }, onLongClick = { menu = true })
                            .padding(horizontal = 10.dp, vertical = 4.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Text(columnLabel(col, bucket), fontSize = 12.sp, fontWeight = if (on) FontWeight.SemiBold else FontWeight.Medium, color = if (on) c.accentInk else c.fg2)
                        if (on) Icon(
                            if (sort.ascending) Icons.Outlined.ArrowUpward else Icons.Outlined.ArrowDownward, null,
                            tint = c.accentInk, modifier = Modifier.padding(start = 3.dp).size(12.dp),
                        )
                    }
                }
            }
            Box {
                IconButton(onClick = { menu = true }, modifier = Modifier.size(36.dp)) {
                    Icon(Icons.Outlined.ViewColumn, stringResource(R.string.col_choose), tint = c.fg2, modifier = Modifier.size(18.dp))
                }
                ColumnMenu(menu, layout, choices, bucket, onToggle) { menu = false }
            }
        }
        HorizontalDivider(color = c.line)
        LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(bottom = 88.dp)) {
            itemsIndexed(items, key = { _, e -> e.path }) { i, e ->
                val sel = e.path in pane.selected
                val bg = when {
                    sel -> c.accentSoft
                    i % 2 == 1 -> c.surface2.copy(alpha = 0.6f)
                    else -> Color.Transparent
                }
                val second = layout.visible.filter { it != Column.NAME }.map { cellText(it, e, bucket) }.filter { it != "—" }.joinToString(" · ")
                Row(
                    Modifier.fillMaxWidth().height(rowH).background(bg)
                        .combinedClickable(onClick = { onOpen(e) }, onLongClick = { pane.toggle(e) })
                        .padding(start = 16.dp, end = 4.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    if (pane.selecting) Icon(
                        if (sel) Icons.Outlined.CheckCircle else Icons.Outlined.RadioButtonUnchecked, null,
                        tint = if (sel) c.accent else c.fg3, modifier = Modifier.size(24.dp),
                    ) else EntrySmallIcon(e, bucket, 24.dp)
                    Column(Modifier.padding(start = 14.dp).weight(1f)) {
                        Text(shownName(e), maxLines = 1, overflow = TextOverflow.Ellipsis, fontSize = 14.sp, color = if (sel) c.accentInk else c.fg)
                        if (second.isNotEmpty()) Text(second, maxLines = 1, overflow = TextOverflow.Ellipsis, fontSize = 12.sp, color = c.fg2, style = TabularNums)
                    }
                    if (!pane.selecting && !e.isStorage) IconButton(onClick = { onMenu(e) }) {
                        Icon(Icons.Outlined.MoreHoriz, stringResource(R.string.common_more), tint = c.fg3, modifier = Modifier.size(18.dp))
                    }
                }
            }
            if (pane.next != null) item {
                LaunchedEffect(pane.next) { pane.loadMore() }
                Box(Modifier.fillMaxWidth().padding(16.dp), contentAlignment = Alignment.Center) { CircularProgressIndicator(Modifier.size(22.dp), strokeWidth = 2.dp) }
            }
        }
    }
}

/** 选择显示哪些列。 */
@Composable
private fun ColumnMenu(open: Boolean, layout: ColumnLayout, choices: List<Column>, bucket: Boolean, onToggle: (Column) -> Unit, onDismiss: () -> Unit) {
    DropdownMenu(open, onDismiss) {
        Text(
            stringResource(R.string.col_choose), fontSize = 12.sp, color = Lemuni.colors.fg2,
            modifier = Modifier.padding(horizontal = 16.dp, vertical = 6.dp),
        )
        for (col in choices) {
            DropdownMenuItem(
                text = { Text(columnLabel(col, bucket)) },
                leadingIcon = { Checkbox(checked = col in layout.visible, onCheckedChange = null) },
                onClick = { onToggle(col) },
            )
        }
    }
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun TableHeader(
    layout: ColumnLayout,
    nameW: Int,
    bucket: Boolean,
    sort: SortOrder,
    choices: List<Column>,
    onSort: (SortOrder) -> Unit,
    onResize: (Column, Int) -> Unit,
    onCommit: () -> Unit,
    onToggle: (Column) -> Unit,
) {
    val c = Lemuni.colors
    val density = LocalDensity.current
    var menu by remember { mutableStateOf(false) }
    Row(Modifier.fillMaxWidth().height(34.dp).background(c.surface).padding(horizontal = 8.dp), verticalAlignment = Alignment.CenterVertically) {
        for (col in layout.visible) {
            val w = if (col == Column.NAME) nameW.dp else layout.width(col).dp
            val sorted = col.sortKey != null && col.sortKey == sort.key
            Box(Modifier.width(w).fillMaxHeight()) {
                Row(
                    Modifier.fillMaxSize().combinedClickable(
                        enabled = true,
                        onClick = {
                            val k = col.sortKey ?: return@combinedClickable
                            onSort(if (sort.key == k) sort.copy(ascending = !sort.ascending) else SortOrder(k, col == Column.NAME || col == Column.KIND || col == Column.PATH))
                        },
                        onLongClick = { menu = true },
                    ).padding(horizontal = if (col == Column.NAME) 0.dp else 8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = if (col == Column.SIZE) Arrangement.End else Arrangement.Start,
                ) {
                    Text(
                        columnLabel(col, bucket), fontSize = 12.sp, maxLines = 1, overflow = TextOverflow.Ellipsis,
                        fontWeight = if (sorted) FontWeight.SemiBold else FontWeight.Medium, color = if (sorted) c.fg else c.fg2,
                    )
                    if (sorted) Icon(
                        if (sort.ascending) Icons.Outlined.ArrowUpward else Icons.Outlined.ArrowDownward, null,
                        tint = c.accent, modifier = Modifier.padding(start = 4.dp).size(13.dp),
                    )
                }
                // 拖动调列宽：右边缘的把手
                Box(
                    Modifier.align(Alignment.CenterEnd).width(14.dp).fillMaxHeight()
                        .pointerInput(col) {
                            detectHorizontalDragGestures(onDragEnd = onCommit) { ch, dx ->
                                ch.consume()
                                onResize(col, with(density) { dx.toDp().value.roundToInt() })
                            }
                        },
                    contentAlignment = Alignment.CenterEnd,
                ) { Box(Modifier.width(1.dp).height(16.dp).background(c.line)) }
            }
        }
        Box(Modifier.width(TRAILING), contentAlignment = Alignment.Center) {
            IconButton(onClick = { menu = true }, modifier = Modifier.size(30.dp)) {
                Icon(Icons.Outlined.ViewColumn, stringResource(R.string.col_choose), tint = c.fg2, modifier = Modifier.size(18.dp))
            }
            ColumnMenu(menu, layout, choices, bucket, onToggle) { menu = false }
        }
    }
}

// ---------------- 加载、失败、空状态（docs/design.md §6） ----------------

@Composable
private fun shimmer(): Brush {
    val c = Lemuni.colors
    val t = rememberInfiniteTransition(label = "skeleton")
    val x by t.animateFloat(0f, 1f, infiniteRepeatable(tween(1200, easing = LinearEasing), RepeatMode.Restart), label = "x")
    val base = if (c.dark) c.surface2 else c.line.copy(alpha = 0.75f)
    val hi = if (c.dark) c.line else c.surface2
    return Brush.linearGradient(listOf(base, hi, base), start = Offset(-400f + 1200f * x, 0f), end = Offset(-100f + 1200f * x, 200f))
}

/** 没缓存过的目录：骨架卡片。 */
@Composable
fun SkeletonGrid(cardSize: Int, modifier: Modifier = Modifier) {
    val c = Lemuni.colors
    val b = shimmer()
    val gap = if (Lemuni.compact) 8.dp else 12.dp
    LazyVerticalGrid(
        GridCells.Adaptive(cardSize.dp), modifier.fillMaxSize(), userScrollEnabled = false,
        contentPadding = PaddingValues(if (Lemuni.compact) 12.dp else 16.dp),
        verticalArrangement = Arrangement.spacedBy(gap), horizontalArrangement = Arrangement.spacedBy(gap),
    ) {
        items(18) {
            Surface(shape = RoundedCornerShape(12.dp), color = c.surface, border = BorderStroke(1.dp, c.line)) {
                Column(Modifier.padding(8.dp)) {
                    Box(Modifier.fillMaxWidth().aspectRatio(4f / 3f).clip(RoundedCornerShape(8.dp)).background(b))
                    Box(Modifier.padding(top = 10.dp).fillMaxWidth(0.8f).height(10.dp).clip(RoundedCornerShape(5.dp)).background(b))
                    Box(Modifier.padding(top = 6.dp, bottom = 2.dp).fillMaxWidth(0.5f).height(8.dp).clip(RoundedCornerShape(4.dp)).background(b))
                }
            }
        }
    }
}

/** 没缓存过的目录：骨架行。 */
@Composable
fun SkeletonRows(modifier: Modifier = Modifier) {
    val c = Lemuni.colors
    val b = shimmer()
    val rowH = if (Lemuni.compact) 36.dp else 44.dp
    Column(modifier.fillMaxSize()) {
        Box(Modifier.fillMaxWidth().height(34.dp).background(c.surface))
        HorizontalDivider(color = c.line)
        repeat(16) { i ->
            Row(
                Modifier.fillMaxWidth().height(rowH).background(if (i % 2 == 1) c.surface2.copy(alpha = 0.6f) else Color.Transparent).padding(horizontal = 16.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Box(Modifier.size(18.dp).clip(RoundedCornerShape(4.dp)).background(b))
                Box(Modifier.padding(start = 12.dp).weight(1f).height(10.dp).clip(RoundedCornerShape(5.dp)).background(b))
                Spacer(Modifier.width(32.dp))
                Box(Modifier.width(72.dp).height(9.dp).clip(RoundedCornerShape(4.dp)).background(b))
                Spacer(Modifier.width(24.dp))
                Box(Modifier.width(44.dp).height(9.dp).clip(RoundedCornerShape(4.dp)).background(b))
            }
        }
    }
}

/** 骨架上方的「正在读取 <目录>…」；超过 10 秒加「仍在读取，网盘响应较慢」与取消。 */
@Composable
fun LoadingNote(dirName: String, slow: Boolean, onCancel: () -> Unit, modifier: Modifier = Modifier) {
    val c = Lemuni.colors
    Surface(
        shape = RoundedCornerShape(999.dp), color = if (slow) c.warnSoft else c.surface, border = BorderStroke(1.dp, if (slow) c.warn.copy(alpha = 0.4f) else c.line),
        shadowElevation = 2.dp, modifier = modifier,
    ) {
        Row(Modifier.padding(start = 14.dp, end = if (slow) 6.dp else 16.dp, top = 6.dp, bottom = 6.dp), verticalAlignment = Alignment.CenterVertically) {
            CircularProgressIndicator(Modifier.size(14.dp), strokeWidth = 2.dp, color = if (slow) c.warn else c.accent)
            Text(
                if (slow) stringResource(R.string.files_loading_slow) else stringResource(R.string.files_loading_dir, dirName),
                fontSize = 13.sp, color = if (slow) c.warn else c.fg2, maxLines = 2, overflow = TextOverflow.Ellipsis,
                modifier = Modifier.padding(start = 10.dp).weight(1f, fill = false),
            )
            if (slow) TextButton(onClick = onCancel, contentPadding = PaddingValues(horizontal = 10.dp)) {
                Text(stringResource(R.string.common_cancel), color = c.warn)
            }
        }
    }
}

/** 内容区里的失败：原因 + 重试（不弹对话框）。 */
@Composable
fun FailureState(message: String, onRetry: () -> Unit, modifier: Modifier = Modifier) {
    val c = Lemuni.colors
    Box(modifier.fillMaxSize().padding(24.dp), contentAlignment = Alignment.Center) {
        Column(horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(10.dp)) {
            Box(Modifier.size(56.dp).background(c.danger.copy(alpha = 0.10f), CircleShape), contentAlignment = Alignment.Center) {
                Icon(Icons.Outlined.ErrorOutline, null, tint = c.danger, modifier = Modifier.size(28.dp))
            }
            Text(stringResource(R.string.files_load_failed), fontSize = 15.sp, fontWeight = FontWeight.SemiBold, color = c.fg)
            Text(message, fontSize = 13.sp, color = c.fg2, textAlign = TextAlign.Center, modifier = Modifier.width(320.dp))
            OutlinedButton(onClick = onRetry) { Text(stringResource(R.string.common_retry)) }
        }
    }
}

/** 已有内容时刷新失败：内容上方一条提示 + 重试。 */
@Composable
fun InlineError(message: String, onRetry: () -> Unit) {
    val c = Lemuni.colors
    Row(
        Modifier.fillMaxWidth().background(c.danger.copy(alpha = 0.08f)).padding(start = 16.dp, end = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Icon(Icons.Outlined.ErrorOutline, null, tint = c.danger, modifier = Modifier.size(16.dp))
        Text(message, fontSize = 13.sp, color = c.danger, maxLines = 2, overflow = TextOverflow.Ellipsis, modifier = Modifier.padding(start = 8.dp).weight(1f))
        TextButton(onClick = onRetry) { Text(stringResource(R.string.common_retry)) }
    }
}

/** 插图式空状态：虚线框里的文件夹 + 标题 + 提示 + 可选操作。 */
@Composable
fun Illustrated(title: String, hint: String, modifier: Modifier = Modifier, action: (@Composable () -> Unit)? = null) {
    val c = Lemuni.colors
    Box(modifier.fillMaxSize().padding(24.dp), contentAlignment = Alignment.Center) {
        Column(horizontalAlignment = Alignment.CenterHorizontally) {
            Box(Modifier.size(width = 148.dp, height = 112.dp), contentAlignment = Alignment.Center) {
                Canvas(Modifier.fillMaxSize()) {
                    drawRoundRect(
                        c.line, cornerRadius = CornerRadius(16.dp.toPx()),
                        style = Stroke(width = 1.5.dp.toPx(), pathEffect = PathEffect.dashPathEffect(floatArrayOf(10f, 8f))),
                    )
                    drawCircle(c.accentSoft, radius = size.minDimension * 0.34f)
                }
                FolderGlyph(Modifier.size(width = 58.dp, height = 46.dp))
            }
            Text(title, fontSize = 15.sp, fontWeight = FontWeight.SemiBold, color = c.fg, modifier = Modifier.padding(top = 16.dp))
            Text(hint, fontSize = 13.sp, color = c.fg2, textAlign = TextAlign.Center, style = TextStyle(lineHeight = 19.sp), modifier = Modifier.padding(top = 6.dp).width(300.dp))
            if (action != null) Box(Modifier.padding(top = 14.dp)) { action() }
        }
    }
}
