package cn.lemonit.lemunidrive.logic

import cn.lemonit.lemunidrive.core.ApiException
import cn.lemonit.lemunidrive.core.PlayInfo

/** 播放器里可选的一路源：原画（原文件）或网盘转码的某档清晰度。 */
data class PlaySource(
    /** 原画为 [ORIGINAL]，其余为 streams 的 id。 */
    val id: String,
    /** 清晰度名；原画为空串（界面显示本地化的「原画」）。 */
    val label: String,
    val url: String,
    val hls: Boolean,
) {
    val isOriginal get() = id == ORIGINAL

    companion object {
        const val ORIGINAL = "original"
    }
}

/** 在线播放的选流规则（docs/spec.md §15.6「客户端选流」）。 */
object PlayChoice {
    // ExoPlayer 自带解封装器能直接打开的格式（编码是否支持取决于设备解码器，播放失败时可改选转码流）
    private val nativeExt = setOf(
        "mp4", "m4v", "mov", "3gp", "3g2", "mkv", "webm", "ts", "m2ts", "mts", "flv", "avi",
        "mp3", "m4a", "m4b", "aac", "flac", "wav", "ogg", "oga", "opus", "amr", "mka",
    )
    private val nativeMime = setOf(
        "video/mp4", "video/quicktime", "video/3gpp", "video/x-matroska", "video/webm", "video/mp2t", "video/x-flv", "video/x-msvideo",
        "audio/mpeg", "audio/mp4", "audio/aac", "audio/flac", "audio/x-flac", "audio/wav", "audio/x-wav", "audio/ogg", "audio/opus", "audio/amr",
    )

    /** 原文件格式本机播放器能否直接播放：先看扩展名，没有扩展名时看 MIME。 */
    fun nativePlayable(name: String, mime: String): Boolean {
        val e = Paths.ext(name)
        if (e.isNotEmpty()) return e in nativeExt
        return mime.substringBefore(';').trim().lowercase() in nativeMime
    }

    /** 清晰度菜单：原画在前，其后是转码流（从高到低）。没有本机可用地址的源不列出。 */
    fun sources(info: PlayInfo): List<PlaySource> = buildList {
        info.original?.url?.takeIf { it.isNotEmpty() }?.let { add(PlaySource(PlaySource.ORIGINAL, "", it, false)) }
        info.streams.filter { it.src.url.isNotEmpty() }.forEach { add(PlaySource(it.id, it.label.ifEmpty { it.id }, it.src.url, true)) }
    }

    /**
     * 默认源：原文件能直接播放时用原画，否则用转码流的默认档（没有默认档时取第一档）；都没有返回 null
     * （界面提示「这个格式不能在线播放」，或网盘正在转码）。
     */
    fun initial(info: PlayInfo, name: String = info.name): PlaySource? {
        val all = sources(info)
        val original = all.firstOrNull { it.isOriginal }
        if (original != null && nativePlayable(name, info.mime)) return original
        val streams = all.filter { !it.isOriginal }
        return streams.firstOrNull { it.id == info.defaultStream } ?: streams.firstOrNull()
    }

    /** 播放端口返回错误时给人看的话：JSON 错误取 message（内核原话，如需要会员），纯文本（如「播放地址已失效」）原样显示。 */
    fun httpErrorText(status: Int, body: ByteArray): String {
        val e = ApiException.from(status, body)
        if (e.code != "http_$status") return e.message
        val text = body.toString(Charsets.UTF_8).trim()
        return if (text.isNotEmpty() && text.length <= 200 && !text.startsWith("<")) text else e.message
    }

    /** 倍速档位。 */
    val speeds = listOf(0.5f, 0.75f, 1f, 1.25f, 1.5f, 2f)

    fun speedLabel(s: Float): String = (if (s == s.toInt().toFloat()) s.toInt().toString() else s.toString().trimEnd('0')) + "x"
}
