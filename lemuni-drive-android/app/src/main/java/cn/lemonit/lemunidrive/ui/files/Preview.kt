package cn.lemonit.lemunidrive.ui.files

import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.ImageDecoder
import android.graphics.SurfaceTexture
import android.graphics.pdf.PdfRenderer
import android.media.MediaDataSource
import android.media.MediaPlayer
import android.os.Build
import android.os.ParcelFileDescriptor
import android.view.Surface
import android.view.TextureView
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.detectTransformGestures
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.OpenInNew
import androidx.compose.material.icons.outlined.Close
import androidx.compose.material.icons.outlined.Download
import androidx.compose.material.icons.outlined.Pause
import androidx.compose.material.icons.outlined.PlayArrow
import androidx.compose.material.icons.outlined.Share
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FilledIconButton
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Slider
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import cn.lemonit.lemunidrive.R
import cn.lemonit.lemunidrive.core.Api
import cn.lemonit.lemunidrive.core.Entry
import cn.lemonit.lemunidrive.core.Kernel
import cn.lemonit.lemunidrive.logic.FileKind
import cn.lemonit.lemunidrive.logic.FileKinds
import cn.lemonit.lemunidrive.logic.Format
import cn.lemonit.lemunidrive.transfer.FileCache
import cn.lemonit.lemunidrive.transfer.RangeReader
import cn.lemonit.lemunidrive.ui.common.ErrorState
import cn.lemonit.lemunidrive.ui.common.errorText
import cn.lemonit.lemunidrive.ui.theme.MonoStyle
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import java.io.File

private const val IMAGE_LIMIT = 100L * 1024 * 1024
private const val PDF_LIMIT = 300L * 1024 * 1024
private const val TEXT_LIMIT = 1024 * 1024

/** 预览窗格：图片、视频、音频、PDF、文本；其他类型显示信息与下载 / 分享 / 用其他应用打开。 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun PreviewPane(
    entry: Entry,
    onClose: () -> Unit,
    onDownload: () -> Unit,
    onShare: () -> Unit,
    onOpenWith: () -> Unit,
    modifier: Modifier = Modifier,
) {
    Column(modifier.fillMaxSize().background(MaterialTheme.colorScheme.surface)) {
        TopAppBar(
            title = {
                Column {
                    Text(entry.name, maxLines = 1, overflow = TextOverflow.Ellipsis, style = MaterialTheme.typography.titleMedium)
                    Text(
                        Format.size(entry.size) + "  ·  " + Format.time(entry.modTime, java.util.Locale.getDefault()),
                        style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                    )
                }
            },
            navigationIcon = { IconButton(onClick = onClose) { Icon(Icons.Outlined.Close, stringResource(R.string.common_close)) } },
            actions = {
                IconButton(onClick = onDownload) { Icon(Icons.Outlined.Download, stringResource(R.string.files_download)) }
                IconButton(onClick = onShare) { Icon(Icons.Outlined.Share, stringResource(R.string.files_share)) }
                IconButton(onClick = onOpenWith) { Icon(Icons.AutoMirrored.Outlined.OpenInNew, stringResource(R.string.files_open_with)) }
            },
        )
        HorizontalDivider()
        Box(Modifier.weight(1f).fillMaxWidth()) {
            when (FileKinds.of(entry.name, entry.mime)) {
                FileKind.IMAGE -> ImagePreview(entry)
                FileKind.VIDEO -> MediaPreview(entry, video = true)
                FileKind.AUDIO -> MediaPreview(entry, video = false)
                FileKind.PDF -> PdfPreview(entry)
                FileKind.TEXT -> TextPreview(entry)
                else -> NoPreview(entry, onDownload, onOpenWith)
            }
        }
    }
}

@Composable
private fun NoPreview(entry: Entry, onDownload: () -> Unit, onOpenWith: () -> Unit) {
    Column(Modifier.fillMaxSize().padding(24.dp), horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.Center) {
        Icon(fileIcon(entry), null, modifier = Modifier.size(56.dp), tint = MaterialTheme.colorScheme.outline)
        Spacer(Modifier.height(12.dp))
        Text(stringResource(R.string.preview_unsupported), color = MaterialTheme.colorScheme.onSurfaceVariant)
        Spacer(Modifier.height(16.dp))
        Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
            OutlinedButton(onClick = onOpenWith) { Text(stringResource(R.string.files_open_with)) }
            Button(onClick = onDownload) { Text(stringResource(R.string.files_download)) }
        }
    }
}

/** 下载到缓存并显示进度。 */
@Composable
private fun CachedFile(entry: Entry, limit: Long, content: @Composable (File) -> Unit) {
    val ctx = LocalContext.current
    var progress by remember(entry.path) { mutableLongStateOf(0L) }
    val result by produceState<Result<File>?>(null, entry.path, entry.size, entry.modTime) {
        value = if (entry.size > limit) Result.failure(IllegalStateException(ctx.getString(R.string.preview_too_large)))
        else runCatching { withContext(Dispatchers.IO) { FileCache.fetch(ctx, entry, progress = { progress = it }) } }
    }
    when (val r = result) {
        null -> Column(Modifier.fillMaxSize(), horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.Center) {
            CircularProgressIndicator()
            if (entry.size > 0) {
                Spacer(Modifier.height(12.dp))
                LinearProgressIndicator(progress = { Format.fraction(progress, entry.size) }, modifier = Modifier.width(200.dp))
                Text("${Format.size(progress)} / ${Format.size(entry.size)}", style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(top = 6.dp))
            }
        }
        else -> r.fold({ content(it) }, { ErrorState(errorText(it), null) })
    }
}

@Composable
private fun ImagePreview(entry: Entry) {
    CachedFile(entry, IMAGE_LIMIT) { f ->
        BoxWithConstraints(Modifier.fillMaxSize().background(Color.Black)) {
            val maxPx = with(LocalDensity.current) { maxOf(maxWidth.toPx(), maxHeight.toPx()).toInt() }.coerceIn(512, 4096) * 2
            val bmp by produceState<Result<Bitmap>?>(null, f) { value = runCatching { withContext(Dispatchers.IO) { decodeImage(f, maxPx) } } }
            var scale by remember { mutableFloatStateOf(1f) }
            var ox by remember { mutableFloatStateOf(0f) }
            var oy by remember { mutableFloatStateOf(0f) }
            when (val b = bmp) {
                null -> CircularProgressIndicator(Modifier.align(Alignment.Center))
                else -> b.fold({
                    Image(
                        it.asImageBitmap(), entry.name, contentScale = ContentScale.Fit,
                        modifier = Modifier.fillMaxSize()
                            .pointerInput(Unit) {
                                detectTransformGestures { _, pan, zoom, _ ->
                                    scale = (scale * zoom).coerceIn(1f, 8f)
                                    if (scale == 1f) { ox = 0f; oy = 0f } else { ox += pan.x; oy += pan.y }
                                }
                            }
                            .graphicsLayer(scaleX = scale, scaleY = scale, translationX = ox, translationY = oy),
                    )
                }, { ErrorState(stringResource(R.string.preview_decode_failed), null) })
            }
        }
    }
}

private fun decodeImage(f: File, maxPx: Int): Bitmap {
    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
        return ImageDecoder.decodeBitmap(ImageDecoder.createSource(f)) { d, info, _ ->
            val w = info.size.width
            val h = info.size.height
            val s = maxOf(w, h)
            if (s > maxPx) d.setTargetSize(w * maxPx / s, h * maxPx / s)
            d.allocator = ImageDecoder.ALLOCATOR_SOFTWARE
        }
    }
    val o = BitmapFactory.Options().apply { inJustDecodeBounds = true }
    BitmapFactory.decodeFile(f.path, o)
    var sample = 1
    while (maxOf(o.outWidth, o.outHeight) / sample > maxPx) sample *= 2
    return BitmapFactory.decodeFile(f.path, BitmapFactory.Options().apply { inSampleSize = sample }) ?: error("decode")
}

/** MediaPlayer 的数据源：按偏移经内核 Range 读取，不先整份下载。 */
private class CoreMediaSource(api: Api, path: String, private val total: Long) : MediaDataSource() {
    private val reader = RangeReader(api, path, total)

    @Synchronized
    override fun readAt(position: Long, buffer: ByteArray, offset: Int, size: Int): Int {
        if (position >= total) return -1
        val n = reader.readAt(position, buffer, offset, size)
        return if (n == 0) -1 else n
    }

    override fun getSize(): Long = total

    @Synchronized
    override fun close() = reader.close()
}

@Composable
private fun MediaPreview(entry: Entry, video: Boolean) {
    val ctx = LocalContext.current
    var prepared by remember(entry.path) { mutableStateOf(false) }
    var error by remember(entry.path) { mutableStateOf<String?>(null) }
    var playing by remember(entry.path) { mutableStateOf(false) }
    var duration by remember(entry.path) { mutableLongStateOf(0L) }
    var position by remember(entry.path) { mutableLongStateOf(0L) }
    var aspect by remember(entry.path) { mutableFloatStateOf(16f / 9f) }
    var dragging by remember { mutableStateOf<Float?>(null) }
    val player = remember(entry.path) { MediaPlayer() }
    var surface by remember { mutableStateOf<Surface?>(null) }

    DisposableEffect(entry.path) {
        val src = try {
            Kernel.ensureStarted(ctx)
            CoreMediaSource(Kernel.api, entry.path, entry.size)
        } catch (e: Exception) {
            error = errorText(e); null
        }
        if (src != null) {
            player.setOnPreparedListener {
                prepared = true
                duration = it.duration.toLong()
                it.start()
                playing = true
            }
            player.setOnVideoSizeChangedListener { _, w, h -> if (w > 0 && h > 0) aspect = w.toFloat() / h }
            player.setOnCompletionListener { playing = false }
            player.setOnErrorListener { _, _, _ -> error = ctx.getString(R.string.preview_play_failed); true }
            runCatching {
                player.setDataSource(src)
                player.prepareAsync()
            }.onFailure { error = ctx.getString(R.string.preview_play_failed) }
        }
        onDispose {
            runCatching { player.stop() }
            player.release()
            src?.close()
        }
    }
    LaunchedEffect(surface) { surface?.let { runCatching { player.setSurface(it) } } }
    LaunchedEffect(prepared) {
        while (isActive && prepared) {
            if (dragging == null) position = runCatching { player.currentPosition.toLong() }.getOrDefault(position)
            delay(400)
        }
    }

    if (error != null) {
        ErrorState(error!!, null); return
    }
    Column(Modifier.fillMaxSize().background(if (video) Color.Black else MaterialTheme.colorScheme.surface)) {
        Box(Modifier.weight(1f).fillMaxWidth(), contentAlignment = Alignment.Center) {
            if (video) {
                AndroidView(
                    factory = { c ->
                        TextureView(c).apply {
                            surfaceTextureListener = object : TextureView.SurfaceTextureListener {
                                override fun onSurfaceTextureAvailable(st: SurfaceTexture, w: Int, h: Int) { surface = Surface(st) }
                                override fun onSurfaceTextureSizeChanged(st: SurfaceTexture, w: Int, h: Int) {}
                                override fun onSurfaceTextureDestroyed(st: SurfaceTexture): Boolean {
                                    runCatching { player.setSurface(null) }
                                    surface?.release(); surface = null
                                    return true
                                }
                                override fun onSurfaceTextureUpdated(st: SurfaceTexture) {}
                            }
                        }
                    },
                    modifier = Modifier.fillMaxWidth().aspectRatio(aspect),
                )
            } else {
                Icon(fileIcon(entry), null, modifier = Modifier.size(96.dp), tint = MaterialTheme.colorScheme.outline)
            }
            if (!prepared) CircularProgressIndicator()
        }
        Surface(color = MaterialTheme.colorScheme.surfaceContainer) {
            Row(Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 8.dp), verticalAlignment = Alignment.CenterVertically) {
                FilledIconButton(enabled = prepared, onClick = {
                    if (player.isPlaying) { player.pause(); playing = false } else { player.start(); playing = true }
                }) { Icon(if (playing) Icons.Outlined.Pause else Icons.Outlined.PlayArrow, null) }
                Text(Format.duration((dragging?.toLong() ?: position) / 1000), style = MaterialTheme.typography.labelMedium, modifier = Modifier.padding(horizontal = 8.dp))
                Slider(
                    value = dragging ?: position.toFloat(),
                    onValueChange = { dragging = it },
                    onValueChangeFinished = { dragging?.let { runCatching { player.seekTo(it.toInt()) }; position = it.toLong() }; dragging = null },
                    valueRange = 0f..maxOf(1f, duration.toFloat()),
                    enabled = prepared && duration > 0,
                    modifier = Modifier.weight(1f),
                )
                Text(Format.duration(duration / 1000), style = MaterialTheme.typography.labelMedium, modifier = Modifier.padding(start = 8.dp))
            }
        }
    }
}

@Composable
private fun PdfPreview(entry: Entry) {
    CachedFile(entry, PDF_LIMIT) { f ->
        val doc by produceState<Result<PdfRenderer>?>(null, f) {
            value = runCatching { withContext(Dispatchers.IO) { PdfRenderer(ParcelFileDescriptor.open(f, ParcelFileDescriptor.MODE_READ_ONLY)) } }
        }
        val d = doc
        when {
            d == null -> Box(Modifier.fillMaxSize()) { CircularProgressIndicator(Modifier.align(Alignment.Center)) }
            d.isFailure -> ErrorState(stringResource(R.string.preview_decode_failed), null)
            else -> PdfPages(d.getOrThrow())
        }
    }
}

@Composable
private fun PdfPages(renderer: PdfRenderer) {
    val lock = remember { Mutex() }
    DisposableEffect(renderer) { onDispose { runCatching { renderer.close() } } }
    BoxWithConstraints(Modifier.fillMaxSize().background(MaterialTheme.colorScheme.surfaceContainerHighest)) {
        val widthPx = with(LocalDensity.current) { maxWidth.toPx().toInt() }.coerceIn(320, 2000)
        LazyColumn(Modifier.fillMaxSize(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            items(renderer.pageCount) { i ->
                val page by produceState<Bitmap?>(null, i, widthPx) {
                    value = withContext(Dispatchers.IO) {
                        lock.withLock {
                            runCatching {
                                renderer.openPage(i).use { p ->
                                    val h = (p.height.toLong() * widthPx / p.width).toInt().coerceAtLeast(1)
                                    Bitmap.createBitmap(widthPx, h, Bitmap.Config.ARGB_8888).also { b ->
                                        b.eraseColor(android.graphics.Color.WHITE)
                                        p.render(b, null, null, PdfRenderer.Page.RENDER_MODE_FOR_DISPLAY)
                                    }
                                }
                            }.getOrNull()
                        }
                    }
                }
                val b = page
                if (b != null) Image(b.asImageBitmap(), null, modifier = Modifier.fillMaxWidth().aspectRatio(b.width.toFloat() / b.height))
                else Box(Modifier.fillMaxWidth().aspectRatio(0.707f).background(Color.White))
            }
        }
    }
}

@Composable
private fun TextPreview(entry: Entry) {
    val text by produceState<Result<Pair<List<String>, Boolean>>?>(null, entry.path, entry.modTime) {
        value = runCatching {
            withContext(Dispatchers.IO) {
                val s = Kernel.api.openRead("/fs/content", mapOf("path" to entry.path), mapOf("Range" to "bytes=0-${TEXT_LIMIT - 1}"))
                val bytes = s.use { Api.readAll(it, TEXT_LIMIT) }
                val truncated = entry.size > bytes.size
                bytes.toString(Charsets.UTF_8).replace("\r\n", "\n").split('\n').take(50_000) to truncated
            }
        }
    }
    when (val t = text) {
        null -> Box(Modifier.fillMaxSize()) { CircularProgressIndicator(Modifier.align(Alignment.Center)) }
        else -> t.fold({ (lines, truncated) ->
            SelectionContainer {
                LazyColumn(Modifier.fillMaxSize().horizontalScroll(rememberScrollState()).padding(12.dp)) {
                    itemsIndexed(lines) { _, l -> Text(l.ifEmpty { " " }, style = MonoStyle, softWrap = false) }
                    if (truncated) item {
                        Text(
                            stringResource(R.string.preview_truncated, Format.size(TEXT_LIMIT.toLong())),
                            style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                            modifier = Modifier.padding(top = 12.dp),
                        )
                    }
                }
            }
        }, { ErrorState(errorText(it), null) })
    }
}
