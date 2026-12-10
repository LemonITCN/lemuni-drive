package cn.lemonit.lemunidrive.core

import kotlinx.serialization.json.JsonElement

// 在线播放（POST /api/v1/fs/play，docs/spec.md §15.6）。

/** 一个播放地址：url 是内核本机播放端口（127.0.0.1）上的绝对地址，path 是相对路径（网页端拼在对外地址后）。 */
data class PlayUrl(val url: String, val path: String) {
    companion object {
        fun from(j: JsonElement?): PlayUrl = PlayUrl(j["url"].str, j["path"].str)
    }
}

/** 网盘转码后的一档 HLS 清晰度。 */
data class PlayStream(val id: String, val label: String, val width: Int, val height: Int, val src: PlayUrl) {
    companion object {
        fun from(j: JsonElement?): PlayStream = PlayStream(j["id"].str, j["label"].str, j["width"].int, j["height"].int, PlayUrl.from(j))
    }
}

data class PlayInfo(
    val name: String,
    val size: Long,
    val mime: String,
    val original: PlayUrl?,
    /** 按清晰度从高到低。 */
    val streams: List<PlayStream>,
    /** 默认清晰度的 id（streams 为空时为空串）。 */
    val defaultStream: String,
    /** 网盘还在转码，稍后再取会有 streams。 */
    val transcoding: Boolean,
) {
    companion object {
        fun from(j: JsonElement?): PlayInfo = PlayInfo(
            name = j["name"].str,
            size = j["size"].long,
            mime = j["mime"].str,
            original = j["original"]?.let(PlayUrl::from)?.takeIf { it.url.isNotEmpty() || it.path.isNotEmpty() },
            streams = j["streams"].arr.map(PlayStream::from),
            defaultStream = j["default"].str,
            transcoding = j["transcoding"].bool,
        )
    }
}
