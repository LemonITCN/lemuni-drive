package cn.lemonit.lemunidrive.transfer

import cn.lemonit.lemunidrive.core.Api
import cn.lemonit.lemunidrive.core.CoreStream

/**
 * 按偏移随机读取一个文件（GET /fs/content + Range）：顺序读复用同一条流，跳读时按新偏移重新打开。
 * 给系统文件选择器的可 seek 描述符与音视频播放（MediaDataSource）共用。不是线程安全的，调用方串行调用。
 */
class RangeReader(private val api: Api, private val path: String, val size: Long) : AutoCloseable {
    private var stream: CoreStream? = null
    private var pos = -1L
    private var pending = ByteArray(0)
    private var pendingOff = 0

    /** 从 offset 读最多 len 字节到 buf[off..]，返回实际字节数；到文件末尾返回 0。 */
    fun readAt(offset: Long, buf: ByteArray, off: Int, len: Int): Int {
        if (len <= 0 || (size in 0..offset)) return 0
        try {
            if (stream == null || offset != pos) {
                // 小幅向前跳（例如播放器跳过一点）就读掉，不重开流
                val skip = offset - pos
                if (stream != null && skip in 1..SKIP_LIMIT) {
                    val tmp = ByteArray(minOf(skip, 64 * 1024).toInt())
                    var left = skip
                    while (left > 0) {
                        val n = readSeq(tmp, 0, minOf(left, tmp.size.toLong()).toInt())
                        if (n <= 0) break
                        left -= n
                    }
                }
                if (stream == null || offset != pos) reopen(offset)
            }
            return readSeq(buf, off, len)
        } catch (e: Exception) {
            close()
            throw e
        }
    }

    private fun reopen(offset: Long) {
        stream?.close()
        pending = ByteArray(0)
        pendingOff = 0
        stream = api.openRead("/fs/content", mapOf("path" to path), mapOf("Range" to "bytes=$offset-"))
        pos = offset
    }

    private fun readSeq(buf: ByteArray, off: Int, len: Int): Int {
        var n = 0
        while (n < len) {
            if (pendingOff >= pending.size) {
                pending = stream!!.read(Streams.CHUNK)
                pendingOff = 0
                if (pending.isEmpty()) break
            }
            val k = minOf(len - n, pending.size - pendingOff)
            System.arraycopy(pending, pendingOff, buf, off + n, k)
            pendingOff += k
            n += k
        }
        pos += n
        return n
    }

    override fun close() {
        stream?.close()
        stream = null
        pos = -1
    }

    companion object {
        private const val SKIP_LIMIT = 512 * 1024L
    }
}
