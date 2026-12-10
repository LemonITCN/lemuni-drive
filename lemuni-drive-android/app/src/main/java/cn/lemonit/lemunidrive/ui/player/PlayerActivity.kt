package cn.lemonit.lemunidrive.ui.player

import android.Manifest
import android.app.PendingIntent
import android.app.PictureInPictureParams
import android.app.RemoteAction
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.ActivityInfo
import android.content.pm.PackageManager
import android.content.res.Configuration
import android.graphics.drawable.Icon
import android.os.Build
import android.os.Bundle
import android.util.Rational
import android.widget.Toast
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.core.content.ContextCompat
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.WindowInsetsControllerCompat
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.lifecycleScope
import androidx.media3.common.AudioAttributes
import androidx.media3.common.C
import androidx.media3.common.MediaItem
import androidx.media3.common.MimeTypes
import androidx.media3.common.PlaybackException
import androidx.media3.common.PlaybackParameters
import androidx.media3.common.Player
import androidx.media3.common.VideoSize
import androidx.media3.datasource.HttpDataSource
import androidx.media3.exoplayer.ExoPlayer
import cn.lemonit.lemunidrive.R
import cn.lemonit.lemunidrive.core.Entry
import cn.lemonit.lemunidrive.core.Kernel
import cn.lemonit.lemunidrive.core.parseTime
import cn.lemonit.lemunidrive.core.play
import cn.lemonit.lemunidrive.logic.FileKind
import cn.lemonit.lemunidrive.logic.FileKinds
import cn.lemonit.lemunidrive.logic.PlayChoice
import cn.lemonit.lemunidrive.logic.PlaySource
import cn.lemonit.lemunidrive.transfer.TransferManager
import cn.lemonit.lemunidrive.ui.common.errorText
import cn.lemonit.lemunidrive.ui.theme.LemuniTheme
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

/** 播放窗口的状态。 */
sealed interface PlayerUiState {
    data object Loading : PlayerUiState
    /** 取播放地址失败（内核返回的错误信息原样显示）。 */
    data class Failed(val message: String) : PlayerUiState
    /** 原文件本机不能直接播、也没有转码流；transcoding 为真表示网盘还在转码。 */
    data class Unsupported(val transcoding: Boolean, val sources: List<PlaySource>) : PlayerUiState
    data class Ready(val sources: List<PlaySource>) : PlayerUiState
}

/**
 * 在线播放窗口（docs/spec.md §15.6）：ExoPlayer 直接连内核在本进程起的 127.0.0.1 播放端口，边下边播，
 * 原画走 Range，转码流走 HLS。独立任务（manifest 里 taskAffinity），支持画中画与全屏。
 */
@androidx.annotation.OptIn(androidx.media3.common.util.UnstableApi::class)
class PlayerActivity : ComponentActivity() {
    lateinit var player: ExoPlayer
        private set

    var entry by mutableStateOf<Entry?>(null)
        private set
    var state by mutableStateOf<PlayerUiState>(PlayerUiState.Loading)
        private set
    var current by mutableStateOf<PlaySource?>(null)
        private set
    /** 播放出错时给人看的话（内核返回的错误信息优先）。 */
    var playError by mutableStateOf<String?>(null)
        private set
    var fullscreen by mutableStateOf(false)
        private set
    var inPip by mutableStateOf(false)
        private set
    var speed by mutableFloatStateOf(1f)
        private set
    var isPlaying by mutableStateOf(false)
        private set
    var buffering by mutableStateOf(false)
        private set
    var videoSize by mutableStateOf(VideoSize.UNKNOWN)
        private set

    val isVideo: Boolean get() = entry?.let { FileKinds.of(it.name, it.mime) != FileKind.AUDIO } ?: true
    val pipSupported: Boolean get() = packageManager.hasSystemFeature(PackageManager.FEATURE_PICTURE_IN_PICTURE)

    private var loadJob: Job? = null
    private var pendingDownload: Entry? = null
    private val storagePerm = registerForActivityResult(ActivityResultContracts.RequestPermission()) { ok ->
        val e = pendingDownload
        pendingDownload = null
        if (ok && e != null) enqueueDownload(e)
    }

    private val pipReceiver = object : BroadcastReceiver() {
        override fun onReceive(c: Context, i: Intent) {
            if (i.action != ACTION_PIP_TOGGLE) return
            togglePlay()
        }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        player = ExoPlayer.Builder(this).build().apply {
            setAudioAttributes(
                AudioAttributes.Builder().setUsage(C.USAGE_MEDIA).setContentType(C.AUDIO_CONTENT_TYPE_MOVIE).build(),
                /* handleAudioFocus = */ true,
            )
            setHandleAudioBecomingNoisy(true)
            addListener(listener)
        }
        ContextCompat.registerReceiver(this, pipReceiver, IntentFilter(ACTION_PIP_TOGGLE), ContextCompat.RECEIVER_NOT_EXPORTED)
        handle(intent)
        setContent {
            LemuniTheme {
                PlayerScreen(this)
            }
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        handle(intent)
    }

    override fun onStop() {
        super.onStop()
        // 画中画里 onStop 只在小窗被关掉时到来；离开前台时不在后台继续出声
        player.pause()
    }

    override fun onDestroy() {
        super.onDestroy()
        runCatching { unregisterReceiver(pipReceiver) }
        player.removeListener(listener)
        player.release()
    }

    override fun onPictureInPictureModeChanged(isInPictureInPictureMode: Boolean, newConfig: Configuration) {
        super.onPictureInPictureModeChanged(isInPictureInPictureMode, newConfig)
        inPip = isInPictureInPictureMode
        // 用户把小窗关掉：Activity 已停止，结束这个播放任务
        if (!isInPictureInPictureMode && lifecycle.currentState == Lifecycle.State.CREATED) finishAndRemoveTask()
    }

    private fun handle(i: Intent?) {
        val path = i?.getStringExtra(EXTRA_PATH).orEmpty()
        if (path.isEmpty()) {
            finish(); return
        }
        entry = Entry(
            path = path,
            name = i?.getStringExtra(EXTRA_NAME).orEmpty(),
            isDir = false,
            size = i?.getLongExtra(EXTRA_SIZE, -1L) ?: -1L,
            modTime = parseTime(i?.getStringExtra(EXTRA_MTIME)),
            mime = i?.getStringExtra(EXTRA_MIME).orEmpty(),
            storage = "", kind = "file", driver = "", status = "", hashes = emptyMap(),
        )
        load()
    }

    /** 取播放地址并按默认规则选源。 */
    fun load() {
        val e = entry ?: return
        loadJob?.cancel()
        player.stop()
        player.clearMediaItems()
        current = null
        playError = null
        state = PlayerUiState.Loading
        loadJob = lifecycleScope.launch {
            try {
                val info = withContext(Dispatchers.IO) {
                    Kernel.ensureStarted(this@PlayerActivity)
                    Kernel.api.play(e.path)
                }
                val sources = PlayChoice.sources(info)
                val first = PlayChoice.initial(info, e.name)
                if (first == null) {
                    state = PlayerUiState.Unsupported(info.transcoding, sources)
                } else {
                    state = PlayerUiState.Ready(sources)
                    select(first, 0L)
                }
            } catch (ex: CancellationException) {
                throw ex
            } catch (ex: Throwable) {
                state = PlayerUiState.Failed(errorText(ex))
            }
        }
    }

    /** 切到另一路源；startMs 为空时保持当前播放位置。 */
    fun select(src: PlaySource, startMs: Long? = null) {
        val pos = startMs ?: player.currentPosition.coerceAtLeast(0L)
        val wasReady = current != null
        current = src
        playError = null
        (state as? PlayerUiState.Unsupported)?.let { state = PlayerUiState.Ready(it.sources) }
        val item = MediaItem.Builder().setUri(src.url).apply { if (src.hls) setMimeType(MimeTypes.APPLICATION_M3U8) }.build()
        player.setMediaItem(item, pos)
        player.prepare()
        if (!wasReady || player.playWhenReady || startMs != null) player.play()
    }

    fun retry() {
        val c = current
        if (c == null) load() else select(c)
    }

    fun togglePlay() {
        if (player.isPlaying) player.pause()
        else {
            if (player.playbackState == Player.STATE_ENDED) player.seekTo(0L)
            player.play()
        }
    }

    fun changeSpeed(s: Float) {
        speed = s
        player.playbackParameters = PlaybackParameters(s)
    }

    fun switchFullscreen(on: Boolean) {
        fullscreen = on
        val ctl = WindowCompat.getInsetsController(window, window.decorView)
        if (on) {
            ctl.systemBarsBehavior = WindowInsetsControllerCompat.BEHAVIOR_SHOW_TRANSIENT_BARS_BY_SWIPE
            ctl.hide(WindowInsetsCompat.Type.systemBars())
            val v = videoSize
            // 横向视频在竖屏手机上转成横屏；竖向视频保持竖屏
            if (v.width <= 0 || v.width >= v.height) requestedOrientation = ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE
        } else {
            ctl.show(WindowInsetsCompat.Type.systemBars())
            requestedOrientation = ActivityInfo.SCREEN_ORIENTATION_UNSPECIFIED
        }
    }

    fun enterPip() {
        if (!pipSupported) return
        runCatching { enterPictureInPictureMode(pipParams()) }
    }

    private fun pipParams(): PictureInPictureParams {
        val v = videoSize
        val b = PictureInPictureParams.Builder()
        if (v.width > 0 && v.height > 0) {
            // 系统只接受 1:2.39 到 2.39:1 之间的比例
            val w = v.width * v.pixelWidthHeightRatio
            val r = (w / v.height).coerceIn(1f / 2.39f, 2.39f)
            b.setAspectRatio(Rational((r * 1000).toInt(), 1000))
        }
        val playing = player.isPlaying
        val pi = PendingIntent.getBroadcast(
            this, 0, Intent(ACTION_PIP_TOGGLE).setPackage(packageName),
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )
        val label = getString(if (playing) R.string.player_pause else R.string.player_play)
        val icon = Icon.createWithResource(this, if (playing) R.drawable.ic_pip_pause else R.drawable.ic_pip_play)
        b.setActions(listOf(RemoteAction(icon, label, label, pi)))
        return b.build()
    }

    private fun updatePip() {
        if (pipSupported) runCatching { setPictureInPictureParams(pipParams()) }
    }

    fun download() {
        val e = entry ?: return
        if (Build.VERSION.SDK_INT <= 28 &&
            ContextCompat.checkSelfPermission(this, Manifest.permission.WRITE_EXTERNAL_STORAGE) != PackageManager.PERMISSION_GRANTED
        ) {
            pendingDownload = e
            storagePerm.launch(Manifest.permission.WRITE_EXTERNAL_STORAGE)
            return
        }
        enqueueDownload(e)
    }

    private fun enqueueDownload(e: Entry) {
        TransferManager.enqueueDownloads(listOf(e))
        Toast.makeText(this, getString(R.string.files_download_queued, 1), Toast.LENGTH_SHORT).show()
    }

    private val listener = object : Player.Listener {
        override fun onIsPlayingChanged(playing: Boolean) {
            isPlaying = playing
            updatePip()
        }

        override fun onPlaybackStateChanged(s: Int) {
            buffering = s == Player.STATE_BUFFERING
        }

        override fun onVideoSizeChanged(v: VideoSize) {
            videoSize = v
            updatePip()
        }

        override fun onPlayerError(error: PlaybackException) {
            playError = playErrorText(error) ?: getString(R.string.preview_play_failed)
        }
    }

    companion object {
        private const val EXTRA_PATH = "path"
        private const val EXTRA_NAME = "name"
        private const val EXTRA_SIZE = "size"
        private const val EXTRA_MIME = "mime"
        private const val EXTRA_MTIME = "mtime"
        private const val ACTION_PIP_TOGGLE = "cn.lemonit.lemunidrive.player.PIP_TOGGLE"

        /** 打开播放窗口（音频、视频文件）。 */
        fun start(ctx: Context, e: Entry) {
            ctx.startActivity(
                Intent(ctx, PlayerActivity::class.java)
                    .putExtra(EXTRA_PATH, e.path)
                    .putExtra(EXTRA_NAME, e.name)
                    .putExtra(EXTRA_SIZE, e.size)
                    .putExtra(EXTRA_MIME, e.mime)
                    .putExtra(EXTRA_MTIME, e.modTime?.toString())
                    .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK),
            )
        }

        /** 播放端口返回的错误（需要会员、转码未完成、地址失效等）：取内核给人看的那句话。 */
        fun playErrorText(error: Throwable): String? {
            var t: Throwable? = error
            while (t != null) {
                if (t is HttpDataSource.InvalidResponseCodeException) return PlayChoice.httpErrorText(t.responseCode, t.responseBody)
                t = t.cause
            }
            return null
        }
    }
}
