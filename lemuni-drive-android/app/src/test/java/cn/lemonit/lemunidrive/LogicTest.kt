package cn.lemonit.lemunidrive

import cn.lemonit.lemunidrive.core.Entry
import cn.lemonit.lemunidrive.logic.EntrySort
import cn.lemonit.lemunidrive.logic.FileKind
import cn.lemonit.lemunidrive.logic.FileKinds
import cn.lemonit.lemunidrive.logic.Format
import cn.lemonit.lemunidrive.logic.McpSnippets
import cn.lemonit.lemunidrive.logic.Paths
import cn.lemonit.lemunidrive.logic.SortKey
import cn.lemonit.lemunidrive.logic.SortOrder
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import java.time.Instant
import java.time.ZoneId
import java.util.Locale

class LogicTest {
    @Test
    fun sizes() {
        assertEquals("—", Format.size(-1))
        assertEquals("0 B", Format.size(0))
        assertEquals("1023 B", Format.size(1023))
        assertEquals("1.00 KB", Format.size(1024))
        assertEquals("15.0 MB", Format.size(15L * 1024 * 1024))
        assertEquals("120 GB", Format.size(120L * 1024 * 1024 * 1024))
        assertEquals("", Format.speed(0))
        assertEquals("2.00 MB/s", Format.speed(2L * 1024 * 1024))
        assertEquals(50, Format.percent(5, 10))
        assertEquals(0, Format.percent(5, 0))
        assertEquals(10L, Format.etaSeconds(0, 100, 10))
        assertEquals(-1L, Format.etaSeconds(0, 100, 0))
        assertEquals("1:05", Format.duration(65))
        assertEquals("1:01:01", Format.duration(3661))
    }

    @Test
    fun pollDelay() {
        assertEquals(2000, Format.pollDelayMs(0))
        assertEquals(3000, Format.pollDelayMs(3_000_000_000)) // 纳秒
        assertEquals(1500, Format.pollDelayMs(1500)) // 毫秒
        assertEquals(5000, Format.pollDelayMs(5)) // 秒
        assertEquals(10000, Format.pollDelayMs(60_000_000_000))
        assertEquals(1000, Format.pollDelayMs(1))
    }

    @Test
    fun times() {
        val zone = ZoneId.of("Asia/Shanghai")
        val now = Instant.parse("2026-12-04T10:00:00Z")
        assertEquals("—", Format.time(null, Locale.US, zone, now))
        assertEquals("—", Format.time(Instant.EPOCH, Locale.US, zone, now))
        assertTrue(Format.time(Instant.parse("2026-12-04T08:00:00Z"), Locale.US, zone, now).contains("4:00"))
        assertTrue(Format.time(Instant.parse("2026-11-01T08:00:00Z"), Locale.US, zone, now).contains("Nov"))
    }

    @Test
    fun paths() {
        assertEquals("/", Paths.normalize(""))
        assertEquals("/a/b", Paths.normalize("//a/./b/"))
        assertEquals("/a", Paths.join("/", "a"))
        assertEquals("/a/b", Paths.join("/a/", "b"))
        assertEquals("/", Paths.parent("/a"))
        assertEquals("/a", Paths.parent("/a/b"))
        assertEquals("b", Paths.name("/a/b"))
        assertEquals(listOf("/" to "", "/a" to "a", "/a/b" to "b"), Paths.crumbs("/a/b"))
        assertTrue(Paths.isWithin("/a/b", "/a"))
        assertTrue(Paths.isWithin("/a", "/"))
        assertFalse(Paths.isWithin("/ab", "/a"))
        assertTrue(Paths.validName("报告 (1).pdf"))
        assertFalse(Paths.validName("a/b"))
        assertFalse(Paths.validName(".."))
        assertFalse(Paths.validName("a\u0001"))
        assertEquals("gz", Paths.ext("a.tar.gz"))
        assertEquals("", Paths.ext(".bashrc"))
    }

    @Test
    fun kinds() {
        assertEquals(FileKind.IMAGE, FileKinds.of("a.JPG"))
        assertEquals(FileKind.VIDEO, FileKinds.of("a.mkv"))
        assertEquals(FileKind.AUDIO, FileKinds.of("a.flac"))
        assertEquals(FileKind.PDF, FileKinds.of("a.pdf"))
        assertEquals(FileKind.TEXT, FileKinds.of("main.go"))
        assertEquals(FileKind.TEXT, FileKinds.of("Dockerfile"))
        assertEquals(FileKind.IMAGE, FileKinds.of("blob", "image/png"))
        assertEquals(FileKind.OTHER, FileKinds.of("blob"))
        assertEquals(FileKind.DIR, FileKinds.of("a.jpg", isDir = true))
        assertEquals("image/jpeg", FileKinds.mime("a.jpeg"))
        assertEquals("text/plain", FileKinds.mime("a.go"))
        assertEquals("application/octet-stream", FileKinds.mime("a.bin"))
        assertEquals("video/mp4", FileKinds.mime("x", "video/mp4; codecs=avc1"))
    }

    private fun e(name: String, dir: Boolean = false, size: Long = 0, t: Long = 0) =
        Entry("/s/$name", name, dir, size, Instant.ofEpochSecond(t), "", "s", "", "", "", emptyMap())

    @Test
    fun sorting() {
        val items = listOf(e("file10.txt", size = 3, t = 3), e("File2.txt", size = 9, t = 1), e("b", dir = true, t = 2), e("a", dir = true, t = 9))
        assertEquals(listOf("a", "b", "File2.txt", "file10.txt"), EntrySort.sort(items, SortOrder(SortKey.NAME, true)).map { it.name })
        assertEquals(listOf("b", "a", "file10.txt", "File2.txt"), EntrySort.sort(items, SortOrder(SortKey.NAME, false)).map { it.name })
        assertEquals(listOf("a", "b", "File2.txt", "file10.txt"), EntrySort.sort(items, SortOrder(SortKey.SIZE, false)).map { it.name })
        assertEquals(listOf("a", "b", "file10.txt", "File2.txt"), EntrySort.sort(items, SortOrder(SortKey.TIME, false)).map { it.name })
        assertTrue(EntrySort.compareNatural("a2", "a10") < 0)
        assertTrue(EntrySort.compareNatural("a010", "a9") > 0)
        assertEquals(0, EntrySort.compareNatural("ABC", "abc"))
    }

    @Test
    fun mcpSnippets() {
        assertEquals("https://d.example.com/mcp", McpSnippets.mcpUrl("https://d.example.com/", "0.0.0.0:7800"))
        assertEquals("http://192.168.1.9:7800/mcp", McpSnippets.mcpUrl("", "0.0.0.0:7800", "192.168.1.9"))
        assertEquals("http://127.0.0.1:7800/mcp", McpSnippets.mcpUrl("", "127.0.0.1:7800"))
        val s = McpSnippets.snippets("https://d.example.com/mcp", "lmd_abc")
        assertEquals(listOf("claude-code", "cursor", "codex"), s.map { it.id })
        assertEquals(
            "claude mcp add --transport http lemuni-drive https://d.example.com/mcp --header \"Authorization: Bearer lmd_abc\"",
            s[0].text,
        )
        assertTrue(s[1].text.contains("\"Authorization\": \"Bearer lmd_abc\""))
        assertTrue(s[2].text.contains("url = \"https://d.example.com/mcp\""))
    }
}
