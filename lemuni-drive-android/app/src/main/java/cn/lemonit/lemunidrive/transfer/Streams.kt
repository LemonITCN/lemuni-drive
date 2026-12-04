package cn.lemonit.lemunidrive.transfer

import cn.lemonit.lemunidrive.core.Api
import cn.lemonit.lemunidrive.core.ApiException
import cn.lemonit.lemunidrive.core.Entry
import java.io.InputStream
import java.io.OutputStream
import java.util.concurrent.CancellationException

/**
 * 进程内的流式上传下载（docs/spec.md §15「上传 / 下载」），不整块进内存。
 * 上传直接 PUT /fs/content：手机上内核与界面在同一进程，断点续传会话只会把文件在 App 目录里多拷一份，
 * 真正的网络传输发生在内核写入存储时，因此失败时整个文件重来（[uploadWithRetry]）。
 */
object Streams {
    const val CHUNK = 256 * 1024

    class Canceled : CancellationException("canceled")

    /** 上传 input 到统一路径 dest。size 未知传 -1。progress 收到累计字节数。 */
    fun upload(
        api: Api,
        dest: String,
        size: Long,
        input: InputStream,
        conflict: String,
        canceled: () -> Boolean = { false },
        progress: (Long) -> Unit = {},
    ): Entry {
        val up = api.openWrite("PUT", "/fs/content", mapOf("path" to dest, "conflict" to conflict), size)
        var sent = 0L
        try {
            val buf = ByteArray(CHUNK)
            while (true) {
                if (canceled()) throw Canceled()
                val n = input.read(buf)
                if (n < 0) break
                if (n == 0) continue
                up.write(if (n == buf.size) buf.copyOf() else buf.copyOf(n))
                sent += n
                progress(sent)
            }
            if (size >= 0 && sent != size) throw ApiException(0, "size_mismatch", "读取到的大小与文件大小不一致")
        } catch (e: Throwable) {
            up.abort()
            throw e
        }
        val r = try {
            up.finish()
        } catch (e: Exception) {
            throw ApiException(0, "unavailable", e.message ?: e.toString())
        }
        return Entry.from(Api.check(r))
    }

    /** 失败时整个文件重传，最多 attempts 次（只对网络或限流类错误重试）。 */
    fun uploadWithRetry(
        api: Api,
        dest: String,
        size: Long,
        open: () -> InputStream,
        conflict: String,
        attempts: Int = 3,
        canceled: () -> Boolean = { false },
        progress: (Long) -> Unit = {},
        sleep: (Long) -> Unit = { Thread.sleep(it) },
    ): Entry {
        var last: Exception? = null
        for (i in 0 until attempts) {
            try {
                return open().use { upload(api, dest, size, it, conflict, canceled, progress) }
            } catch (e: ApiException) {
                last = e
                if (!e.retryable || canceled()) throw e
                progress(0)
                sleep(2000L shl i)
            }
        }
        throw last!!
    }

    /** 下载统一路径 path 写入 out，返回字节数。offset > 0 时用 Range 从中间开始。 */
    fun download(
        api: Api,
        path: String,
        out: OutputStream,
        offset: Long = 0,
        canceled: () -> Boolean = { false },
        progress: (Long) -> Unit = {},
    ): Long {
        val headers = if (offset > 0) mapOf("Range" to "bytes=$offset-") else emptyMap()
        val s = api.openRead("/fs/content", mapOf("path" to path), headers)
        var got = 0L
        s.use {
            while (true) {
                if (canceled()) throw Canceled()
                val b = it.read(CHUNK)
                if (b.isEmpty()) break
                out.write(b)
                got += b.size
                progress(offset + got)
            }
        }
        out.flush()
        return got
    }
}
