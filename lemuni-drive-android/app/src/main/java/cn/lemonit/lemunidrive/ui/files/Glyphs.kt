package cn.lemonit.lemunidrive.ui.files

import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.util.LruCache
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.Image
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.size
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Inventory2
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.produceState
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.PlatformTextStyle
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import cn.lemonit.lemunidrive.core.Entry
import cn.lemonit.lemunidrive.core.Kernel
import cn.lemonit.lemunidrive.core.KernelState
import cn.lemonit.lemunidrive.logic.FileKind
import cn.lemonit.lemunidrive.logic.FileKinds
import cn.lemonit.lemunidrive.logic.FileLabel
import cn.lemonit.lemunidrive.transfer.FileCache
import cn.lemonit.lemunidrive.ui.theme.Lemuni
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.sync.Semaphore
import kotlinx.coroutines.sync.withPermit
import kotlinx.coroutines.withContext
import java.io.File

/** 文件夹图形（强调色，后片浅一些）。 */
@Composable
fun FolderGlyph(modifier: Modifier = Modifier) {
    val accent = Lemuni.colors.accent
    val back = accent.copy(alpha = 0.55f)
    Canvas(modifier) {
        val w = size.width
        val h = size.height
        val r = w * 0.07f
        // 后片 + 标签
        val tab = Path().apply {
            moveTo(0f, h * 0.18f + r)
            quadraticTo(0f, h * 0.18f, r, h * 0.18f)
            lineTo(w * 0.36f, h * 0.18f)
            lineTo(w * 0.44f, h * 0.28f)
            lineTo(w - r, h * 0.28f)
            quadraticTo(w, h * 0.28f, w, h * 0.28f + r)
            lineTo(w, h * 0.5f)
            lineTo(0f, h * 0.5f)
            close()
        }
        drawPath(tab, back)
        drawRoundRect(accent, topLeft = Offset(0f, h * 0.36f), size = Size(w, h * 0.64f), cornerRadius = CornerRadius(r, r))
        // 前片上沿的高光线
        drawLine(Color.White.copy(alpha = 0.22f), Offset(r, h * 0.36f + 1.5f), Offset(w - r, h * 0.36f + 1.5f), strokeWidth = 1.5f)
    }
}

/** 其他文件：纸张 + 折角 + 按类型着色的扩展名标签。 */
@Composable
fun FileGlyph(label: FileLabel, badge: String, modifier: Modifier = Modifier) {
    val c = Lemuni.colors
    val tint = Color(label.color)
    BoxWithConstraints(modifier, contentAlignment = Alignment.Center) {
        val w = maxWidth
        Canvas(Modifier.fillMaxSize()) {
            val pw = size.width
            val ph = size.height
            val fold = pw * 0.26f
            val r = pw * 0.08f
            val page = Path().apply {
                moveTo(r, 0f)
                lineTo(pw - fold, 0f)
                lineTo(pw, fold)
                lineTo(pw, ph - r)
                quadraticTo(pw, ph, pw - r, ph)
                lineTo(r, ph)
                quadraticTo(0f, ph, 0f, ph - r)
                lineTo(0f, r)
                quadraticTo(0f, 0f, r, 0f)
                close()
            }
            drawPath(page, c.surface)
            drawPath(page, c.line, style = Stroke(width = 1.2.dp.toPx()))
            val corner = Path().apply {
                moveTo(pw - fold, 0f)
                lineTo(pw - fold, fold - r * 0.5f)
                quadraticTo(pw - fold, fold, pw - fold + r * 0.5f, fold)
                lineTo(pw, fold)
                close()
            }
            drawPath(corner, tint.copy(alpha = 0.22f))
            // 几行示意文字
            val lx = pw * 0.18f
            for (i in 0..2) {
                val y = ph * (0.30f + i * 0.11f)
                drawRoundRect(c.line, Offset(lx, y), Size(pw * (if (i == 2) 0.36f else 0.56f), ph * 0.045f), CornerRadius(4f, 4f))
            }
        }
        if (badge.isNotEmpty()) {
            Box(
                Modifier.align(Alignment.BottomStart).offset(x = -(w * 0.08f), y = -(w * 0.16f)),
            ) {
                Canvas(Modifier.size(width = w * 0.78f, height = w * 0.34f)) {
                    drawRoundRect(tint, cornerRadius = CornerRadius(size.height * 0.28f, size.height * 0.28f))
                }
                val fs = with(LocalDensity.current) { (w * 0.19f).toSp().value.coerceIn(6f, 15f).sp }
                Text(
                    badge, color = Color.White, fontWeight = FontWeight.Bold, maxLines = 1, fontSize = fs, lineHeight = fs,
                    style = TextStyle(platformStyle = PlatformTextStyle(includeFontPadding = false)),
                    modifier = Modifier.align(Alignment.Center),
                )
            }
        } else {
            Canvas(Modifier.size(w * 0.2f).align(Alignment.BottomCenter).offset(y = -(w * 0.18f))) { drawCircle(tint) }
        }
    }
}

/** 存储桶图形（账号型存储的第一层）。 */
@Composable
fun BucketGlyph(modifier: Modifier = Modifier) {
    Icon(Icons.Outlined.Inventory2, null, tint = Lemuni.colors.accent, modifier = modifier)
}

/**
 * 卡片缩略图区里的图形：文件夹、存储桶、图片缩略图（小于 8 MB 的图片按需取回解码）、其余文件为类型标签。
 * [size] 是缩略图区宽度，图形按比例缩放。
 */
@Composable
fun EntryArtwork(e: Entry, bucket: Boolean, size: Dp) {
    val glyph = size * 0.46f
    when {
        bucket -> BucketGlyph(Modifier.size(glyph))
        e.isDir -> FolderGlyph(Modifier.size(width = glyph * 1.12f, height = glyph * 0.9f))
        else -> {
            val label = FileLabel.of(e.name, e.mime, false)
            val thumb = if (label == FileLabel.IMAGE) rememberThumb(e, size) else null
            if (thumb != null) {
                Image(thumb, e.name, contentScale = ContentScale.Crop, modifier = Modifier.fillMaxSize())
            } else {
                FileGlyph(label, FileLabel.badge(e.name), Modifier.size(width = glyph * 0.82f, height = glyph))
            }
        }
    }
}

private object Thumbs {
    val mem = object : LruCache<String, ImageBitmap>(48 * 1024 * 1024) {
        override fun sizeOf(key: String, value: ImageBitmap) = value.width * value.height * 4
    }
    val gate = Semaphore(3)
    const val MAX_BYTES = 8L * 1024 * 1024
}

/** 图片缩略图：内核在运行且文件不大时取回到预览缓存并按卡片尺寸降采样；失败或不适用时为 null。 */
@Composable
private fun rememberThumb(e: Entry, size: Dp): ImageBitmap? {
    val ctx = LocalContext.current
    val px = with(LocalDensity.current) { size.roundToPx() }.coerceAtLeast(64)
    val key = "${e.path}|${e.size}|${e.modTime?.toEpochMilli()}"
    val running = Kernel.state.value is KernelState.Running
    val ok = running && e.size in 1..Thumbs.MAX_BYTES && FileKinds.of(e.name, e.mime) == FileKind.IMAGE
    val v by produceState(Thumbs.mem.get(key), key, ok) {
        if (value != null || !ok) return@produceState
        value = runCatching {
            Thumbs.gate.withPermit {
                withContext(Dispatchers.IO) {
                    val f = FileCache.fetch(ctx, e)
                    decode(f, px)?.asImageBitmap()?.also { Thumbs.mem.put(key, it) }
                }
            }
        }.getOrNull()
    }
    return v
}

private fun decode(f: File, target: Int): Bitmap? {
    val o = BitmapFactory.Options().apply { inJustDecodeBounds = true }
    BitmapFactory.decodeFile(f.path, o)
    if (o.outWidth <= 0) return null
    var s = 1
    while (minOf(o.outWidth, o.outHeight) / (s * 2) >= target) s *= 2
    return BitmapFactory.decodeFile(f.path, BitmapFactory.Options().apply { inSampleSize = s })
}
