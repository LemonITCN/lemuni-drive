package cn.lemonit.lemunidrive.core

import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive

/**
 * 进程内调用内核 /api/v1 的最小接口（docs/spec.md §14.3）。真实实现是 [GoCore]（gomobile 绑定层），
 * 单元测试用假实现。所有方法都会阻塞，只能在后台线程调用。
 */
interface CoreBridge {
    fun call(method: String, path: String, headers: Map<String, String> = emptyMap(), body: ByteArray? = null): RawResponse
    fun openStream(method: String, path: String, headers: Map<String, String> = emptyMap()): CoreStream
    fun openUpload(method: String, path: String, headers: Map<String, String> = emptyMap(), contentLength: Long = -1): CoreUpload
    fun subscribeEvents(query: String = ""): CoreEvents
}

class RawResponse(val status: Int, val headers: Map<String, List<String>>, val body: ByteArray) {
    fun header(name: String): String? = headers.entries.firstOrNull { it.key.equals(name, ignoreCase = true) }?.value?.firstOrNull()
}

interface CoreStream : AutoCloseable {
    val status: Int
    val headers: Map<String, List<String>>
    /** 读最多 max 字节；返回空数组表示读完。 */
    fun read(max: Int): ByteArray
    override fun close()
    fun header(name: String): String? = headers.entries.firstOrNull { it.key.equals(name, ignoreCase = true) }?.value?.firstOrNull()
}

interface CoreUpload {
    fun write(chunk: ByteArray)
    fun finish(): RawResponse
    fun abort()
}

interface CoreEvents : AutoCloseable {
    /** 阻塞到下一条事件，返回 {"event","data"} 的 JSON；返回空字符串表示已结束。 */
    fun next(): String
    override fun close()
}

/** 请求头与响应头的 JSON 编解码（绑定层约定：值为字符串或字符串数组）。 */
object HeaderCodec {
    fun encode(h: Map<String, String>): String =
        if (h.isEmpty()) "" else JsonObject(h.mapValues { JsonPrimitive(it.value) }).toString()

    fun decode(s: String?): Map<String, List<String>> {
        val o = parseJsonOrNull(s.orEmpty()) as? JsonObject ?: return emptyMap()
        return o.mapValues { (_, v) ->
            when (v) {
                is JsonArray -> v.mapNotNull { it.strOrNull }
                else -> listOfNotNull(v.strOrNull)
            }
        }
    }
}
