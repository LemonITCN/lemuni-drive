package cn.lemonit.lemunidrive.ui.player

import androidx.activity.compose.BackHandler
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.ArrowBack
import androidx.compose.material.icons.automirrored.outlined.VolumeOff
import androidx.compose.material.icons.automirrored.outlined.VolumeUp
import androidx.compose.material.icons.outlined.AudioFile
import androidx.compose.material.icons.outlined.Check
import androidx.compose.material.icons.outlined.Fullscreen
import androidx.compose.material.icons.outlined.FullscreenExit
import androidx.compose.material.icons.outlined.Pause
import androidx.compose.material.icons.outlined.PictureInPictureAlt
import androidx.compose.material.icons.outlined.PlayArrow
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Slider
import androidx.compose.material3.SliderDefaults
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.media3.ui.AspectRatioFrameLayout
import androidx.media3.ui.PlayerView
import cn.lemonit.lemunidrive.R
import cn.lemonit.lemunidrive.logic.Format
import cn.lemonit.lemunidrive.logic.PlayChoice
import cn.lemonit.lemunidrive.logic.PlaySource
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive

private val Fg = Color.White
private val Fg2 = Color.White.copy(alpha = 0.72f)

/** 播放窗口界面：黑底画面，点一下显示 / 隐藏控制条；画中画里只留画面。 */
@androidx.annotation.OptIn(androidx.media3.common.util.UnstableApi::class)
@Composable
fun PlayerScreen(a: PlayerActivity) {
    val entry = a.entry
    var controls by remember { mutableStateOf(true) }
    var touched by remember { mutableLongStateOf(0L) }

    BackHandler(enabled = a.fullscreen) { a.switchFullscreen(false) }

    // 播放中 3 秒不操作自动隐藏控制条（音频不隐藏）
    LaunchedEffect(controls, touched, a.isPlaying, a.isVideo) {
        if (controls && a.isPlaying && a.isVideo) {
            delay(3000)
            controls = false
        }
    }

    Box(Modifier.fillMaxSize().background(Color.Black)) {
        val ready = a.state is PlayerUiState.Ready
        if (a.isVideo) {
            AndroidView(
                factory = { c ->
                    PlayerView(c).apply {
                        useController = false
                        resizeMode = AspectRatioFrameLayout.RESIZE_MODE_FIT
                        setShutterBackgroundColor(android.graphics.Color.BLACK)
                        setKeepContentOnPlayerReset(true)
                        player = a.player
                    }
                },
                modifier = Modifier.fillMaxSize(),
            )
        } else if (!a.inPip) {
            Column(Modifier.align(Alignment.Center).padding(32.dp), horizontalAlignment = Alignment.CenterHorizontally) {
                Icon(Icons.Outlined.AudioFile, null, tint = Fg2, modifier = Modifier.size(96.dp))
                Spacer(Modifier.height(16.dp))
                Text(entry?.name.orEmpty(), color = Fg, style = MaterialTheme.typography.titleMedium, textAlign = TextAlign.Center, maxLines = 3, overflow = TextOverflow.Ellipsis)
            }
        }
        // 点画面切换控制条
        Box(
            Modifier.fillMaxSize().clickable(remember { MutableInteractionSource() }, indication = null, enabled = !a.inPip) {
                controls = !controls; touched = System.nanoTime()
            },
        )

        if (a.inPip) return@Box

        when (val s = a.state) {
            PlayerUiState.Loading -> CircularProgressIndicator(Modifier.align(Alignment.Center), color = Fg)
            is PlayerUiState.Failed -> Message(s.message, Modifier.align(Alignment.Center)) {
                OutlinedButton(onClick = a::download) { Text(stringResource(R.string.files_download), color = Fg) }
                Button(onClick = a::load) { Text(stringResource(R.string.common_retry)) }
            }
            is PlayerUiState.Unsupported -> Message(
                stringResource(if (s.transcoding) R.string.player_transcoding else R.string.player_unsupported), Modifier.align(Alignment.Center),
            ) {
                if (s.transcoding) OutlinedButton(onClick = a::load) { Text(stringResource(R.string.common_retry), color = Fg) }
                Button(onClick = a::download) { Text(stringResource(R.string.files_download)) }
            }
            is PlayerUiState.Ready -> {
                val err = a.playError
                if (err != null) {
                    val original = s.sources.firstOrNull { it.isOriginal }
                    Message(err, Modifier.align(Alignment.Center)) {
                        if (original != null && a.current?.isOriginal == false) {
                            OutlinedButton(onClick = { a.select(original) }) { Text(stringResource(R.string.player_use_original), color = Fg) }
                        }
                        OutlinedButton(onClick = a::download) { Text(stringResource(R.string.files_download), color = Fg) }
                        Button(onClick = a::retry) { Text(stringResource(R.string.common_retry)) }
                    }
                } else if (a.buffering) {
                    CircularProgressIndicator(Modifier.align(Alignment.Center), color = Fg)
                }
            }
        }

        AnimatedVisibility(controls || !ready || a.playError != null, enter = fadeIn(), exit = fadeOut(), modifier = Modifier.fillMaxSize()) {
            Box(Modifier.fillMaxSize()) {
                TopBar(a, (a.state as? PlayerUiState.Ready)?.sources.orEmpty(), Modifier.align(Alignment.TopCenter)) { touched = System.nanoTime() }
                if (ready) BottomBar(a, Modifier.align(Alignment.BottomCenter)) { touched = System.nanoTime() }
            }
        }
    }
}

@Composable
private fun Message(text: String, modifier: Modifier, buttons: @Composable () -> Unit) {
    Column(modifier.padding(32.dp), horizontalAlignment = Alignment.CenterHorizontally) {
        Text(text, color = Fg, textAlign = TextAlign.Center, style = MaterialTheme.typography.bodyLarge)
        Spacer(Modifier.height(20.dp))
        Row(horizontalArrangement = Arrangement.spacedBy(12.dp), verticalAlignment = Alignment.CenterVertically) { buttons() }
    }
}

@Composable
private fun TopBar(a: PlayerActivity, sources: List<PlaySource>, modifier: Modifier, onTouch: () -> Unit) {
    val shade = Brush.verticalGradient(listOf(Color.Black.copy(alpha = 0.6f), Color.Transparent))
    Row(
        modifier.fillMaxWidth().background(shade).windowInsetsPadding(WindowInsets.safeDrawing).padding(horizontal = 4.dp, vertical = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        IconButton(onClick = { if (a.fullscreen) a.switchFullscreen(false) else a.finish() }) {
            Icon(Icons.AutoMirrored.Outlined.ArrowBack, stringResource(R.string.common_back), tint = Fg)
        }
        Text(
            a.entry?.name.orEmpty(), color = Fg, style = MaterialTheme.typography.titleMedium,
            maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f),
        )
        if (sources.size > 1 || (sources.size == 1 && a.current == null)) QualityMenu(a, sources, onTouch)
        if (a.state is PlayerUiState.Ready) SpeedMenu(a, onTouch)
        if (a.isVideo && a.pipSupported && a.state is PlayerUiState.Ready) {
            IconButton(onClick = a::enterPip) { Icon(Icons.Outlined.PictureInPictureAlt, stringResource(R.string.player_pip), tint = Fg) }
        }
    }
}

@Composable
private fun sourceLabel(s: PlaySource): String = if (s.isOriginal) stringResource(R.string.player_quality_original) else s.label

@Composable
private fun QualityMenu(a: PlayerActivity, sources: List<PlaySource>, onTouch: () -> Unit) {
    var open by remember { mutableStateOf(false) }
    Box {
        TextButton(onClick = { open = true; onTouch() }) {
            Text(a.current?.let { sourceLabel(it) } ?: stringResource(R.string.player_quality), color = Fg)
        }
        DropdownMenu(expanded = open, onDismissRequest = { open = false }) {
            sources.forEach { s ->
                DropdownMenuItem(
                    text = { Text(sourceLabel(s)) },
                    trailingIcon = { if (s.id == a.current?.id) Icon(Icons.Outlined.Check, null) },
                    onClick = { open = false; if (s.id != a.current?.id || a.playError != null) a.select(s) },
                )
            }
        }
    }
}

@Composable
private fun SpeedMenu(a: PlayerActivity, onTouch: () -> Unit) {
    var open by remember { mutableStateOf(false) }
    Box {
        TextButton(onClick = { open = true; onTouch() }) {
            Text(if (a.speed == 1f) stringResource(R.string.player_speed) else PlayChoice.speedLabel(a.speed), color = Fg)
        }
        DropdownMenu(expanded = open, onDismissRequest = { open = false }) {
            PlayChoice.speeds.forEach { s ->
                DropdownMenuItem(
                    text = { Text(PlayChoice.speedLabel(s)) },
                    trailingIcon = { if (s == a.speed) Icon(Icons.Outlined.Check, null) },
                    onClick = { open = false; a.changeSpeed(s) },
                )
            }
        }
    }
}

@Composable
private fun BottomBar(a: PlayerActivity, modifier: Modifier, onTouch: () -> Unit) {
    val p = a.player
    var position by remember { mutableLongStateOf(0L) }
    var duration by remember { mutableLongStateOf(0L) }
    var dragging by remember { mutableStateOf<Float?>(null) }
    LaunchedEffect(p) {
        while (isActive) {
            if (dragging == null) position = p.currentPosition.coerceAtLeast(0L)
            duration = p.duration.takeIf { it > 0 } ?: 0L
            delay(500)
        }
    }
    val shade = Brush.verticalGradient(listOf(Color.Transparent, Color.Black.copy(alpha = 0.6f)))
    val sliderColors = SliderDefaults.colors(thumbColor = Fg, activeTrackColor = Fg, inactiveTrackColor = Fg.copy(alpha = 0.3f))
    Row(
        modifier.fillMaxWidth().background(shade).windowInsetsPadding(WindowInsets.safeDrawing).padding(horizontal = 4.dp, vertical = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        IconButton(onClick = { a.togglePlay(); onTouch() }) {
            if (a.isPlaying) Icon(Icons.Outlined.Pause, stringResource(R.string.player_pause), tint = Fg)
            else Icon(Icons.Outlined.PlayArrow, stringResource(R.string.player_play), tint = Fg)
        }
        Text(Format.duration((dragging?.toLong() ?: position) / 1000), color = Fg2, style = MaterialTheme.typography.labelMedium)
        Slider(
            value = (dragging ?: position.toFloat()).coerceIn(0f, maxOf(1f, duration.toFloat())),
            onValueChange = { dragging = it; onTouch() },
            onValueChangeFinished = {
                dragging?.let { p.seekTo(it.toLong()); position = it.toLong() }
                dragging = null
            },
            valueRange = 0f..maxOf(1f, duration.toFloat()),
            enabled = duration > 0 && p.isCurrentMediaItemSeekable,
            colors = sliderColors,
            modifier = Modifier.weight(1f).padding(horizontal = 10.dp),
        )
        Text(Format.duration(duration / 1000), color = Fg2, style = MaterialTheme.typography.labelMedium)
        VolumeButton(a, onTouch)
        if (a.isVideo) {
            IconButton(onClick = { a.switchFullscreen(!a.fullscreen); onTouch() }) {
                if (a.fullscreen) Icon(Icons.Outlined.FullscreenExit, stringResource(R.string.player_exit_fullscreen), tint = Fg)
                else Icon(Icons.Outlined.Fullscreen, stringResource(R.string.player_fullscreen), tint = Fg)
            }
        }
    }
}

@Composable
private fun VolumeButton(a: PlayerActivity, onTouch: () -> Unit) {
    var open by remember { mutableStateOf(false) }
    var volume by remember { mutableFloatStateOf(a.player.volume) }
    var restore by remember { mutableFloatStateOf(1f) }
    Box {
        IconButton(onClick = { open = true; onTouch() }) {
            Icon(if (volume == 0f) Icons.AutoMirrored.Outlined.VolumeOff else Icons.AutoMirrored.Outlined.VolumeUp, stringResource(R.string.player_volume), tint = Fg)
        }
        DropdownMenu(expanded = open, onDismissRequest = { open = false }) {
            Row(Modifier.padding(horizontal = 8.dp), verticalAlignment = Alignment.CenterVertically) {
                IconButton(onClick = {
                    if (volume > 0f) { restore = volume; volume = 0f } else volume = restore.takeIf { it > 0f } ?: 1f
                    a.player.volume = volume
                }) {
                    if (volume == 0f) Icon(Icons.AutoMirrored.Outlined.VolumeOff, stringResource(R.string.player_unmute))
                    else Icon(Icons.AutoMirrored.Outlined.VolumeUp, stringResource(R.string.player_mute))
                }
                Slider(
                    value = volume, onValueChange = { volume = it; a.player.volume = it },
                    valueRange = 0f..1f, modifier = Modifier.width(160.dp),
                )
            }
        }
    }
}
