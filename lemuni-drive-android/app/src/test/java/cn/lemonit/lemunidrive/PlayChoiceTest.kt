package cn.lemonit.lemunidrive

import cn.lemonit.lemunidrive.core.PlayInfo
import cn.lemonit.lemunidrive.core.parseJsonOrNull
import cn.lemonit.lemunidrive.logic.PlayChoice
import cn.lemonit.lemunidrive.logic.PlaySource
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** 在线播放的选流规则与错误文案（docs/spec.md §15.6）。 */
class PlayChoiceTest {
    private fun info(json: String) = PlayInfo.from(parseJsonOrNull(json))

    private val withStreams = """
        {"name":"a.rmvb","size":123,"mime":"application/vnd.rn-realmedia","expires":"2026-12-08T12:00:00Z",
         "original":{"url":"http://127.0.0.1:53211/play/t0/a.rmvb","path":"/play/t0/a.rmvb"},
         "streams":[{"id":"1080","label":"1080P","url":"http://127.0.0.1:53211/play/t1/index.m3u8","path":"/play/t1/index.m3u8"},
                    {"id":"480","label":"480P","url":"http://127.0.0.1:53211/play/t2/index.m3u8","path":"/play/t2/index.m3u8"}],
         "default":"480","transcoding":false}
    """

    @Test
    fun parsesResponse() {
        val i = info(withStreams)
        assertEquals("a.rmvb", i.name)
        assertEquals(2, i.streams.size)
        assertEquals("480", i.defaultStream)
        assertEquals("/play/t0/a.rmvb", i.original?.path)
    }

    @Test
    fun sourcesListOriginalFirst() {
        val s = PlayChoice.sources(info(withStreams))
        assertEquals(listOf(PlaySource.ORIGINAL, "1080", "480"), s.map { it.id })
        assertFalse(s[0].hls)
        assertTrue(s[1].hls)
    }

    @Test
    fun unplayableOriginalUsesDefaultStream() {
        assertEquals("480", PlayChoice.initial(info(withStreams))?.id)
    }

    @Test
    fun playableOriginalPreferred() {
        val i = info(withStreams).copy(name = "a.mp4", mime = "video/mp4")
        assertEquals(PlaySource.ORIGINAL, PlayChoice.initial(i)?.id)
    }

    @Test
    fun missingDefaultFallsBackToFirstStream() {
        val i = info(withStreams).copy(defaultStream = "")
        assertEquals("1080", PlayChoice.initial(i)?.id)
    }

    @Test
    fun nothingPlayable() {
        val i = info("""{"name":"a.wmv","original":{"url":"http://127.0.0.1:1/play/t/a.wmv","path":"/play/t/a.wmv"},"streams":[],"transcoding":true}""")
        assertNull(PlayChoice.initial(i))
        assertTrue(i.transcoding)
        // 没有本机播放端口（url 为空）时原画不可选
        val noPort = info("""{"name":"a.mp4","original":{"path":"/play/t/a.mp4"},"streams":[]}""")
        assertNull(PlayChoice.initial(noPort))
    }

    @Test
    fun nativeFormats() {
        assertTrue(PlayChoice.nativePlayable("x.MKV", ""))
        assertTrue(PlayChoice.nativePlayable("x.flac", ""))
        assertFalse(PlayChoice.nativePlayable("x.wmv", "video/x-ms-wmv"))
        assertTrue(PlayChoice.nativePlayable("noext", "video/mp4"))
    }

    @Test
    fun errorText() {
        val json = """{"error":{"code":"forbidden","message":"需要网盘会员才能播放这个清晰度"}}""".toByteArray()
        assertEquals("需要网盘会员才能播放这个清晰度", PlayChoice.httpErrorText(403, json))
        assertEquals("播放地址已失效", PlayChoice.httpErrorText(404, "播放地址已失效\n".toByteArray()))
        assertEquals("HTTP 502", PlayChoice.httpErrorText(502, ByteArray(0)))
    }

    @Test
    fun speedLabels() {
        assertEquals(listOf("0.5x", "0.75x", "1x", "1.25x", "1.5x", "2x"), PlayChoice.speeds.map(PlayChoice::speedLabel))
    }
}
