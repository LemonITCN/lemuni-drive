package cn.lemonit.lemunidrive.core

import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import java.time.Instant

// 访问链接（对象存储）与「我的分享」（docs/spec.md §8.5「接口」）：
// /fs/public-link/info、/fs/public-link、/fs/public-link/export、GET /shares、DELETE /shares/{id}。

/** 一个可用来拼访问地址的域名（vfs.LinkDomain）。kind：default / accelerate / custom_origin / website / cdn / manual。 */
data class LinkDomain(
    val host: String,
    val scheme: String,
    val kind: String,
    val signable: Boolean,
    val isDefault: Boolean,
    val note: String,
    val noteEn: String,
) {
    /** 「i」里的说明：缺哪种语言就用另一种。 */
    fun note(zh: Boolean) = (if (zh) note.ifBlank { noteEn } else noteEn.ifBlank { note }).trim()

    companion object {
        fun from(j: JsonElement?) = LinkDomain(
            host = j["host"].str, scheme = j["scheme"].str.ifEmpty { "https" }, kind = j["kind"].str,
            signable = j["signable"].bool, isDefault = j["default"].bool, note = j["note"].str, noteEn = j["note_en"].str,
        )
    }
}

/** 三态布尔：JSON null / 缺失为 null（判断不了）。 */
internal fun JsonElement?.triBool(): Boolean? = when (this) {
    null, is JsonNull -> null
    is JsonPrimitive -> booleanOrNull
    else -> null
}

/** POST /fs/public-link/info 的返回。public 为 null 表示判断不了；maxExpiresSeconds 为 0 表示不限。 */
data class PublicLinkInfo(
    val public: Boolean?,
    val publicSource: String,
    val domains: List<LinkDomain>,
    val maxExpiresSeconds: Long,
    val warnings: List<String>,
    val warningsEn: List<String>,
) {
    fun warnings(zh: Boolean): List<String> = if (zh) warnings.ifEmpty { warningsEn } else warningsEn.ifEmpty { warnings }

    /** 默认选中的域名：标了 default 的，没有就第一个。 */
    val defaultDomain: LinkDomain? get() = domains.firstOrNull { it.isDefault } ?: domains.firstOrNull()

    companion object {
        fun from(j: JsonElement?) = PublicLinkInfo(
            public = j["public"].triBool(), publicSource = j["public_source"].str,
            domains = j["domains"].arr.map(LinkDomain::from), maxExpiresSeconds = j["max_expires_seconds"].long,
            warnings = j["warnings"].strings, warningsEn = j["warnings_en"].strings,
        )
    }
}

/** 生成 / 导出访问链接的参数（与接口字段一一对应）。expiresSeconds 只在带签名时提交。 */
data class PublicLinkRequest(
    val path: String,
    val domain: String?,
    val signed: Boolean,
    val expiresSeconds: Long,
    val download: Boolean,
) {
    fun toJson(extra: Map<String, Any?> = emptyMap()): JsonObject {
        val base = listOf(
            "path" to path,
            "domain" to domain?.takeIf { it.isNotEmpty() },
            "signed" to signed,
            "expires_seconds" to (if (signed) expiresSeconds else null),
            "download" to (if (signed && download) true else null),
        )
        return jsonOf(*(base + extra.toList()).toTypedArray())
    }
}

/** POST /fs/public-link 的返回。expires 只在带签名时有；public 是这次顺带判断的结果。 */
data class PublicLinkResult(val url: String, val domain: String, val signed: Boolean, val expires: Instant?, val public: Boolean?) {
    companion object {
        fun from(j: JsonElement?) = PublicLinkResult(
            url = j["url"].str, domain = j["domain"].str, signed = j["signed"].bool,
            expires = parseTime(j["expires"].strOrNull), public = j["public"].triBool(),
        )
    }
}

/** 导出结果：正文、文件名（取 Content-Disposition）、数量与是否截断（X-Lemuni-Count / X-Lemuni-Truncated）。 */
class PublicLinkExport(val body: ByteArray, val filename: String, val mime: String, val count: Int?, val truncated: Boolean)

/** 原生分享（GET /shares 的一项）。expires 为 null 表示永久有效。paths 是存储内路径。 */
data class MyShare(
    val id: String,
    val url: String,
    val password: String,
    val paths: List<String>,
    val expires: Instant?,
    val created: Instant?,
    val storage: String,
) {
    companion object {
        fun from(j: JsonElement?) = MyShare(
            id = j["id"].str, url = j["url"].str, password = j["password"].str, paths = j["paths"].strings,
            expires = parseTime(j["expires"].strOrNull), created = parseTime(j["created"].strOrNull), storage = j["storage"].str,
        )
    }
}

/** GET /shares（不带 storage）里某个存储列出失败的说明。 */
data class ShareListError(val storage: String, val code: String, val message: String) {
    companion object {
        fun from(j: JsonElement?) = ShareListError(j["storage"].str, j["code"].str, j["message"].str)
    }
}

data class MySharesResult(val items: List<MyShare>, val errors: List<ShareListError>) {
    companion object {
        fun from(j: JsonElement?) = MySharesResult(j.items.map(MyShare::from), j["errors"].arr.map(ShareListError::from))
    }
}

// ---- 接口 ----

fun Api.publicLinkInfo(path: String): PublicLinkInfo = PublicLinkInfo.from(post("/fs/public-link/info", jsonOf("path" to path)))

fun Api.publicLink(r: PublicLinkRequest): PublicLinkResult = PublicLinkResult.from(post("/fs/public-link", r.toJson()))

/** 导出一个目录下所有文件的访问链接（整份读进内存，最多 100000 行）。参数错误时内核在写出前以 JSON 报错。 */
fun Api.exportPublicLinks(r: PublicLinkRequest, csv: Boolean, recursive: Boolean): PublicLinkExport {
    val body = r.toJson(mapOf("format" to (if (csv) "csv" else "txt"), "recursive" to recursive))
    val resp = try {
        bridge.call("POST", Url.api("/fs/public-link/export"), Api.baseHeaders + mapOf("Content-Type" to "application/json"), body.toString().encodeToByteArray())
    } catch (e: Exception) {
        throw ApiException(0, "unavailable", e.message ?: e.toString())
    }
    if (resp.status >= 400) throw ApiException.from(resp.status, resp.body)
    val ext = if (csv) "csv" else "txt"
    val name = ContentDisposition.filename(resp.header("Content-Disposition"))
        ?: "${r.path.trimEnd('/').substringAfterLast('/').ifEmpty { "links" }}-links.$ext"
    return PublicLinkExport(
        resp.body, name, if (csv) "text/csv" else "text/plain",
        resp.header("X-Lemuni-Count")?.trim()?.toIntOrNull(),
        resp.header("X-Lemuni-Truncated")?.trim().equals("true", ignoreCase = true),
    )
}

/** 所有声明了原生分享的本机存储里的分享（每个存储失败单独列在 errors）。 */
fun Api.myShares(): MySharesResult = MySharesResult.from(get("/shares"))

fun Api.cancelShare(id: String, storage: String) { delete("/shares/${Url.enc(id)}", mapOf("storage" to storage)) }

/** Content-Disposition 里的文件名：优先 filename*=UTF-8''…（RFC 5987），其次 filename="…"。 */
object ContentDisposition {
    fun filename(v: String?): String? {
        if (v.isNullOrBlank()) return null
        Regex("filename\\*\\s*=\\s*(?:UTF-8|utf-8)''([^;]+)").find(v)?.let { m ->
            return runCatching { java.net.URLDecoder.decode(m.groupValues[1].trim().replace("+", "%2B"), "UTF-8") }.getOrNull()?.takeIf { it.isNotBlank() }
        }
        Regex("filename\\s*=\\s*\"([^\"]*)\"").find(v)?.let { return it.groupValues[1].takeIf { s -> s.isNotBlank() } }
        Regex("filename\\s*=\\s*([^;]+)").find(v)?.let { return it.groupValues[1].trim().takeIf { s -> s.isNotBlank() } }
        return null
    }
}
