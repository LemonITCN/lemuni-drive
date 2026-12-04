package cn.lemonit.lemunidrive

import cn.lemonit.lemunidrive.core.Api
import cn.lemonit.lemunidrive.core.ApiException
import cn.lemonit.lemunidrive.transfer.RangeReader
import cn.lemonit.lemunidrive.transfer.Streams
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Test
import java.io.ByteArrayOutputStream
import kotlin.random.Random

class StreamsTest {
    private val data = Random(7).nextBytes(1_000_003)

    @Test
    fun uploadStreamsWholeFile() {
        val core = FakeCore()
        val progress = mutableListOf<Long>()
        val e = Streams.upload(Api(core), "/s/a b.bin", data.size.toLong(), data.inputStream(), "rename", progress = { progress += it })
        assertArrayEquals(data, core.files["/s/a b.bin"])
        assertEquals(data.size.toLong(), e.size)
        assertEquals(data.size.toLong(), progress.last())
        val req = core.requests.single()
        assertEquals("PUT", req.method)
        assertTrue(req.path.startsWith("/api/v1/fs/content?path=%2Fs%2Fa%20b.bin&conflict=rename"))
        assertEquals("webview", req.headers[Api.CLIENT_CAPS_HEADER])
    }

    @Test
    fun uploadRetriesOnUnavailable() {
        val core = FakeCore()
        core.failUploadsLeft = 2
        var opens = 0
        val sleeps = mutableListOf<Long>()
        Streams.uploadWithRetry(Api(core), "/s/x", data.size.toLong(), { opens++; data.inputStream() }, "overwrite", sleep = { sleeps += it })
        assertEquals(3, opens)
        assertEquals(listOf(2000L, 4000L), sleeps)
        assertArrayEquals(data, core.files["/s/x"])
    }

    @Test
    fun uploadCancel() {
        val core = FakeCore()
        var n = 0
        try {
            Streams.upload(Api(core), "/s/x", data.size.toLong(), data.inputStream(), "error", canceled = { ++n > 2 })
            fail()
        } catch (_: Streams.Canceled) {
        }
        assertTrue("/s/x" !in core.files)
    }

    @Test
    fun uploadSizeMismatch() {
        val core = FakeCore()
        try {
            Streams.upload(Api(core), "/s/x", data.size + 10L, data.inputStream(), "error")
            fail()
        } catch (e: ApiException) {
            assertEquals("size_mismatch", e.code)
        }
    }

    @Test
    fun downloadAndRange() {
        val core = FakeCore()
        core.files["/s/f"] = data
        val out = ByteArrayOutputStream()
        assertEquals(data.size.toLong(), Streams.download(Api(core), "/s/f", out))
        assertArrayEquals(data, out.toByteArray())
        val tail = ByteArrayOutputStream()
        Streams.download(Api(core), "/s/f", tail, offset = 1000)
        assertArrayEquals(data.copyOfRange(1000, data.size), tail.toByteArray())
        assertEquals("bytes=1000-", core.requests.last().headers["Range"])
    }

    @Test
    fun downloadErrorStatus() {
        try {
            Streams.download(Api(FakeCore()), "/s/missing", ByteArrayOutputStream())
            fail()
        } catch (e: ApiException) {
            assertEquals(404, e.status)
            assertEquals("not_found", e.code)
        }
    }

    @Test
    fun rangeReaderRandomAccess() {
        val core = FakeCore()
        core.files["/s/f"] = data
        val r = RangeReader(Api(core), "/s/f", data.size.toLong())
        val buf = ByteArray(5000)
        // 顺序读复用同一条流
        assertEquals(5000, r.readAt(0, buf, 0, 5000))
        assertArrayEquals(data.copyOfRange(0, 5000), buf)
        assertEquals(5000, r.readAt(5000, buf, 0, 5000))
        assertArrayEquals(data.copyOfRange(5000, 10000), buf)
        assertEquals(1, core.opens)
        // 小幅向前跳：读掉，不重开
        assertEquals(100, r.readAt(10100, buf, 0, 100))
        assertArrayEquals(data.copyOfRange(10100, 10200), buf.copyOf(100))
        assertEquals(1, core.opens)
        // 往回跳：重开
        assertEquals(10, r.readAt(3, buf, 7, 10))
        assertArrayEquals(data.copyOfRange(3, 13), buf.copyOfRange(7, 17))
        assertEquals(2, core.opens)
        // 远跳与末尾
        assertEquals(3, r.readAt(data.size - 3L, buf, 0, 100))
        assertEquals(0, r.readAt(data.size.toLong(), buf, 0, 100))
        r.close()
    }
}
