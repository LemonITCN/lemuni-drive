package cn.lemonit.lemunidrive

import cn.lemonit.lemunidrive.core.CoreBridge
import cn.lemonit.lemunidrive.core.CoreEvents
import cn.lemonit.lemunidrive.core.CoreStream
import cn.lemonit.lemunidrive.core.CoreUpload
import cn.lemonit.lemunidrive.core.RawResponse
import java.io.ByteArrayOutputStream
import java.net.URLDecoder

/**
 * 测试用的假内核：记录请求，按路径返回预设响应；/api/v1/fs/content 用内存里的文件实现读（含 Range）与写。
 */
class FakeCore : CoreBridge {
    data class Req(val method: String, val path: String, val headers: Map<String, String>, val body: ByteArray?)

    val requests = mutableListOf<Req>()
    val files = mutableMapOf<String, ByteArray>()
    var json: (Req) -> RawResponse = { RawResponse(200, emptyMap(), "{}".toByteArray()) }
    /** 读流时每次最多返回多少字节（模拟分块）。 */
    var chunk = 7
    var opens = 0
    var failUploadsLeft = 0

    private fun query(path: String): Map<String, String> =
        path.substringAfter('?', "").split('&').filter { it.contains('=') }.associate {
            URLDecoder.decode(it.substringBefore('='), "UTF-8") to URLDecoder.decode(it.substringAfter('='), "UTF-8")
        }

    override fun call(method: String, path: String, headers: Map<String, String>, body: ByteArray?): RawResponse {
        val r = Req(method, path, headers, body)
        requests += r
        return json(r)
    }

    override fun openStream(method: String, path: String, headers: Map<String, String>): CoreStream {
        requests += Req(method, path, headers, null)
        opens++
        val p = query(path)["path"]
        val data = files[p]
        if (data == null) {
            val body = """{"error":{"code":"not_found","message":"找不到"}}""".toByteArray()
            return stream(404, body)
        }
        val range = headers["Range"]
        var start = 0
        var end = data.size - 1
        if (range != null) {
            val spec = range.removePrefix("bytes=")
            start = spec.substringBefore('-').toInt()
            spec.substringAfter('-').takeIf { it.isNotEmpty() }?.let { end = minOf(it.toInt(), data.size - 1) }
        }
        return stream(if (range != null) 206 else 200, if (start > end) ByteArray(0) else data.copyOfRange(start, end + 1))
    }

    private fun stream(status: Int, body: ByteArray): CoreStream = object : CoreStream {
        var off = 0
        var closed = false
        override val status = status
        override val headers = mapOf("Content-Type" to listOf("application/octet-stream"))
        override fun read(max: Int): ByteArray {
            check(!closed)
            if (off >= body.size) return ByteArray(0)
            val n = minOf(max, chunk, body.size - off)
            return body.copyOfRange(off, off + n).also { off += n }
        }
        override fun close() { closed = true }
    }

    override fun openUpload(method: String, path: String, headers: Map<String, String>, contentLength: Long): CoreUpload {
        requests += Req(method, path, headers, null)
        val p = query(path)["path"]!!
        val buf = ByteArrayOutputStream()
        return object : CoreUpload {
            var aborted = false
            override fun write(chunk: ByteArray) = buf.write(chunk)
            override fun finish(): RawResponse {
                if (failUploadsLeft > 0) {
                    failUploadsLeft--
                    return RawResponse(503, emptyMap(), """{"error":{"code":"unavailable","message":"网络不可用"}}""".toByteArray())
                }
                if (contentLength >= 0 && buf.size().toLong() != contentLength) {
                    return RawResponse(400, emptyMap(), """{"error":{"code":"size_mismatch","message":"大小不符"}}""".toByteArray())
                }
                files[p] = buf.toByteArray()
                val name = p.substringAfterLast('/')
                return RawResponse(200, emptyMap(), """{"path":"$p","name":"$name","is_dir":false,"size":${buf.size()}}""".toByteArray())
            }
            override fun abort() { aborted = true }
        }
    }

    override fun subscribeEvents(query: String): CoreEvents = object : CoreEvents {
        override fun next() = ""
        override fun close() {}
    }
}
