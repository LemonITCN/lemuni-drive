package cn.lemonit.lemunidrive.core

import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import java.time.Instant

// 分享链接（docs/spec.md §8.4「接口」）：/shares/parse、/shares/inspect、/shares/save 的请求与返回。
// 提取码只在请求体里交给内核，不写日志、不落盘。

/** 从文本里识别出的一个分享链接（parse 返回的 links 之一）。 */
data class ShareLink(
    val provider: String,
    val providerName: String,
    val supported: Boolean,
    val url: String,
    val id: String,
    val hasPassword: Boolean,
    val subPath: String,
) {
    companion object {
        fun from(j: JsonElement?) = ShareLink(
            provider = j["provider"].str, providerName = j["provider_name"].str.ifEmpty { j["provider"].str },
            supported = j["supported"].bool, url = j["url"].str, id = j["id"].str,
            hasPassword = j["has_password"].bool, subPath = j["sub_path"].str,
        )
    }
}

/** 分享本身的信息。fileCount / totalSize 为 -1 表示网盘没给出。 */
data class ShareInfo(
    val title: String,
    val owner: String,
    val created: Instant?,
    val expires: Instant?,
    val fileCount: Long,
    val totalSize: Long,
) {
    companion object {
        fun from(j: JsonElement?) = ShareInfo(
            title = j["title"].str, owner = j["owner"].str,
            created = parseTime(j["created"].strOrNull), expires = parseTime(j["expires"].strOrNull),
            fileCount = j["file_count"]?.let { it.long } ?: -1, totalSize = j["total_size"]?.let { it.long } ?: -1,
        )
    }
}

/** 分享里的一个条目。path 是分享内路径（以 / 开头）；目录的 size 为 -1。 */
data class ShareEntry(
    val path: String,
    val name: String,
    val isDir: Boolean,
    val size: Long,
    val modTime: Instant?,
    val hashes: Map<String, String> = emptyMap(),
    val id: String = "",
    val thumb: String = "",
) {
    companion object {
        fun from(j: JsonElement?) = ShareEntry(
            path = j["path"].str, name = j["name"].str, isDir = j["is_dir"].bool,
            size = if (j["is_dir"].bool) -1 else j["size"].long, modTime = parseTime(j["mod_time"].strOrNull),
            hashes = j["hashes"].obj.mapValues { it.value.str }, id = j["id"].str, thumb = j["thumb"].str,
        )
    }
}

/** 本次返回的统计。 */
data class ShareStats(val files: Long, val dirs: Long, val size: Long)

/** /shares/inspect 的返回。 */
data class ShareInspect(
    val provider: String,
    val providerName: String,
    val link: String,
    val info: ShareInfo,
    val path: String,
    val entries: List<ShareEntry>,
    val nextCursor: String?,
    val truncated: Boolean,
    val stats: ShareStats,
    /** 打开所用的存储名，匿名打开时为 anonymous。 */
    val openedVia: String,
    /** 调用者有写权限、能直接转存（网盘服务端转存）的同网盘存储名。 */
    val canSaveTo: List<String>,
) {
    val anonymous get() = openedVia.isEmpty() || openedVia == "anonymous"

    companion object {
        fun from(j: JsonElement?) = ShareInspect(
            provider = j["provider"].str, providerName = j["provider_name"].str.ifEmpty { j["provider"].str }, link = j["link"].str,
            info = ShareInfo.from(j["info"]), path = j["path"].str.ifEmpty { "/" },
            entries = j["entries"].arr.map(ShareEntry::from), nextCursor = j["next_cursor"].str.ifEmpty { null },
            truncated = j["truncated"].bool,
            stats = ShareStats(j["stats"]["files"].long, j["stats"]["dirs"].long, j["stats"]["size"].long),
            openedVia = j["opened_via"].str, canSaveTo = j["can_save_to"].strings,
        )
    }
}

/** /shares/inspect 的请求。path 为 null 时由内核按链接决定（链接指向子目录时从那里开始）。 */
data class ShareInspectRequest(
    val text: String,
    val password: String? = null,
    val index: Int? = null,
    val path: String? = null,
    val cursor: String? = null,
    val depth: Int? = null,
    val maxEntries: Int? = null,
    val viaStorage: String? = null,
) {
    fun toJson(): JsonObject = jsonOf(
        "text" to text, "password" to password?.takeIf { it.isNotEmpty() }, "index" to index, "path" to path,
        "cursor" to cursor?.takeIf { it.isNotEmpty() }, "depth" to depth, "max_entries" to maxEntries,
        "via_storage" to viaStorage?.takeIf { it.isNotEmpty() },
    )
}

/** /shares/save 的请求：paths（分享内路径）与 all 二选一。target 是统一路径 /<存储>/<目录>。 */
data class ShareSaveRequest(
    val text: String,
    val password: String? = null,
    val index: Int? = null,
    val paths: List<String>? = null,
    val all: Boolean = false,
    val include: List<String>? = null,
    val exclude: List<String>? = null,
    val target: String,
    val conflict: String? = null,
    val viaStorage: String? = null,
) {
    fun toJson(): JsonObject = jsonOf(
        "text" to text, "password" to password?.takeIf { it.isNotEmpty() }, "index" to index,
        "paths" to (if (all) null else paths), "all" to (if (all) true else null),
        "include" to include?.takeIf { it.isNotEmpty() }, "exclude" to exclude?.takeIf { it.isNotEmpty() },
        "target" to target, "conflict" to conflict, "via_storage" to viaStorage?.takeIf { it.isNotEmpty() },
    )
}
