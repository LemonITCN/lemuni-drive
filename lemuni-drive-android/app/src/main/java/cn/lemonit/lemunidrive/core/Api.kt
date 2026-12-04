package cn.lemonit.lemunidrive.core

import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import java.net.URLEncoder

/**
 * 接口错误：{"error": {"code", "message", "detail"}}（docs/spec.md §15）。message 已是给人看的话，界面直接显示。
 * status 为 0 表示没有到达接口（内核没运行、参数错误）。
 */
class ApiException(val status: Int, val code: String, override val message: String, val detail: JsonObject? = null) : Exception(message) {
    /** 网络或限流类错误：会话保留、可以重新提交（docs/drivers.md §3.2「结果」）。 */
    val retryable: Boolean get() = status == 0 || code in setOf("unavailable", "rate_limited") || status in setOf(502, 503, 504)

    companion object {
        fun from(status: Int, body: ByteArray): ApiException {
            val j = parseJsonOrNull(body)
            val e = j["error"]
            val code = e["code"].str.ifEmpty { "http_$status" }
            val msg = e["message"].str.ifEmpty { j["message"].str }.ifEmpty { "HTTP $status" }
            return ApiException(status, code, msg, e["detail"] as? JsonObject)
        }
    }
}

/** 查询参数编码：值为 null 或空串的项省略，空格编成 %20。 */
object Url {
    fun enc(s: String): String = URLEncoder.encode(s, "UTF-8").replace("+", "%20")

    fun query(q: Map<String, Any?>): String {
        val parts = q.mapNotNull { (k, v) ->
            when (v) {
                null -> null
                is String -> if (v.isEmpty()) null else "${enc(k)}=${enc(v)}"
                is Boolean -> if (v) "${enc(k)}=1" else null
                else -> "${enc(k)}=${enc(v.toString())}"
            }
        }
        return if (parts.isEmpty()) "" else "?" + parts.joinToString("&")
    }

    fun api(path: String, q: Map<String, Any?> = emptyMap()): String = "/api/v1" + path + query(q)
}

/**
 * /api/v1 的 JSON 调用。所有请求都声明客户端能内嵌官方登录页（X-Lemuni-Client-Caps: webview，docs/drivers.md §3.1）。
 * 阻塞调用：在 Dispatchers.IO 里用。
 */
class Api(private val core: CoreBridge) {
    val bridge: CoreBridge get() = core

    fun request(method: String, path: String, query: Map<String, Any?> = emptyMap(), body: JsonElement? = null, extraHeaders: Map<String, String> = emptyMap()): JsonElement? {
        val headers = HashMap<String, String>(baseHeaders)
        headers.putAll(extraHeaders)
        val bytes = body?.let { headers["Content-Type"] = "application/json"; it.toString().encodeToByteArray() }
        val r = try {
            core.call(method, Url.api(path, query), headers, bytes)
        } catch (e: Exception) {
            throw ApiException(0, "unavailable", e.message ?: e.toString())
        }
        if (r.status >= 400) throw ApiException.from(r.status, r.body)
        return parseJsonOrNull(r.body)
    }

    fun get(path: String, query: Map<String, Any?> = emptyMap()) = request("GET", path, query)
    fun post(path: String, body: JsonElement? = JsonObject(emptyMap()), query: Map<String, Any?> = emptyMap()) = request("POST", path, query, body)
    fun patch(path: String, body: JsonElement) = request("PATCH", path, body = body)
    fun put(path: String, body: JsonElement) = request("PUT", path, body = body)
    fun delete(path: String, query: Map<String, Any?> = emptyMap()) = request("DELETE", path, query)

    /** 流式读取（下载、Range）；状态码不是 2xx 时读出错误并抛出。 */
    fun openRead(path: String, query: Map<String, Any?>, headers: Map<String, String> = emptyMap()): CoreStream {
        val s = try {
            core.openStream("GET", Url.api(path, query), baseHeaders + headers)
        } catch (e: Exception) {
            throw ApiException(0, "unavailable", e.message ?: e.toString())
        }
        if (s.status >= 400) {
            val body = runCatching { readAll(s, 64 * 1024) }.getOrDefault(ByteArray(0))
            s.close()
            throw ApiException.from(s.status, body)
        }
        return s
    }

    /** 流式写入；Finish 后检查状态码。 */
    fun openWrite(method: String, path: String, query: Map<String, Any?>, contentLength: Long, headers: Map<String, String> = emptyMap()): CoreUpload =
        try {
            core.openUpload(method, Url.api(path, query), baseHeaders + mapOf("Content-Type" to "application/octet-stream") + headers, contentLength)
        } catch (e: Exception) {
            throw ApiException(0, "unavailable", e.message ?: e.toString())
        }

    companion object {
        const val CLIENT_CAPS_HEADER = "X-Lemuni-Client-Caps"
        val baseHeaders = mapOf(CLIENT_CAPS_HEADER to "webview")

        fun readAll(s: CoreStream, limit: Int): ByteArray {
            val out = java.io.ByteArrayOutputStream()
            while (out.size() < limit) {
                val b = s.read(minOf(256 * 1024, limit - out.size()))
                if (b.isEmpty()) break
                out.write(b)
            }
            return out.toByteArray()
        }

        /** 写入结束后的响应：2xx 返回 JSON，否则抛错。 */
        fun check(r: RawResponse): JsonElement? {
            if (r.status >= 400) throw ApiException.from(r.status, r.body)
            return parseJsonOrNull(r.body)
        }
    }
}
