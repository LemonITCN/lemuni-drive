package cn.lemonit.lemunidrive

import cn.lemonit.lemunidrive.core.AuthInfo
import cn.lemonit.lemunidrive.core.DriverInfo
import cn.lemonit.lemunidrive.core.Entry
import cn.lemonit.lemunidrive.core.RawResponse
import cn.lemonit.lemunidrive.core.Api
import cn.lemonit.lemunidrive.core.get
import cn.lemonit.lemunidrive.core.loginStart
import cn.lemonit.lemunidrive.core.parseJsonOrNull
import cn.lemonit.lemunidrive.core.str
import cn.lemonit.lemunidrive.logic.AccentChoice
import cn.lemonit.lemunidrive.logic.AppClip
import cn.lemonit.lemunidrive.logic.Appearance
import cn.lemonit.lemunidrive.logic.CardSizes
import cn.lemonit.lemunidrive.logic.Column
import cn.lemonit.lemunidrive.logic.ColumnLayout
import cn.lemonit.lemunidrive.logic.DirCache
import cn.lemonit.lemunidrive.logic.DirView
import cn.lemonit.lemunidrive.logic.DriverForm
import cn.lemonit.lemunidrive.logic.EntrySort
import cn.lemonit.lemunidrive.logic.FileLabel
import cn.lemonit.lemunidrive.logic.ListContext
import cn.lemonit.lemunidrive.logic.MemoryStore
import cn.lemonit.lemunidrive.logic.Palette
import cn.lemonit.lemunidrive.logic.Paste
import cn.lemonit.lemunidrive.logic.SortKey
import cn.lemonit.lemunidrive.logic.SortOrder
import cn.lemonit.lemunidrive.logic.Storages
import cn.lemonit.lemunidrive.logic.ThemeMode
import cn.lemonit.lemunidrive.logic.UiDensity
import cn.lemonit.lemunidrive.logic.ViewMemory
import cn.lemonit.lemunidrive.logic.ViewMode
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** docs/design.md 的纯逻辑：外观、令牌对比度、视图记忆、列表列、目录缓存、粘贴计划、账号型存储、mode_actions。 */
class DesignLogicTest {
    @Test
    fun appearanceRoundTripAndDefaults() {
        val a = Appearance(AccentChoice.CORAL, ThemeMode.DARK, UiDensity.COMPACT, ViewMode.LIST, 200, showHidden = true, showExtensions = false)
        assertEquals(a, Appearance.decode(a.encode()))
        assertEquals(Appearance(), Appearance.decode(null))
        assertEquals(Appearance(), Appearance.decode("not json"))
        // 未知取值与越界的卡片大小用默认 / 夹到范围内
        val b = Appearance.decode("""{"accent":"PINK","card_size":999,"show_ext":false}""")
        assertEquals(AccentChoice.LEMON, b.accent)
        assertEquals(CardSizes.MAX, b.defaultCardSize)
        assertFalse(b.showExtensions)
    }

    @Test
    fun cardSizesClampAndPinch() {
        assertEquals(96, CardSizes.clamp(10))
        assertEquals(240, CardSizes.clamp(1000))
        assertEquals(192, CardSizes.pinch(96, 2f))
        assertEquals(240, CardSizes.pinch(200, 3f))
        assertEquals(96, CardSizes.pinch(144, 0.2f))
        assertEquals(160, CardSizes.bigger(144))
        assertEquals(128, CardSizes.smaller(144))
    }

    @Test
    fun accentSetsAreReadableInBothThemes() {
        for (dark in listOf(false, true)) {
            val base = if (dark) Palette.dark else Palette.light
            for (ch in AccentChoice.entries) {
                val s = Palette.accent(ch, dark)
                assertTrue("$ch dark=$dark 强调色与底色对比不足", Palette.contrast(s.accent, base.surface) >= 3.0)
                assertTrue("$ch dark=$dark 选中文字不可读", Palette.contrast(s.ink, s.soft) >= 4.5)
            }
            // 系统取色：随便给一个很浅 / 很深的种子也要调到可读
            for (seed in listOf(0xFFFFF59DL, 0xFF0D1B2AL, 0xFF6750A4L)) {
                val s = Palette.accentFrom(seed, dark)
                assertTrue(Palette.contrast(s.accent, base.surface) >= 3.0)
                assertTrue(Palette.contrast(s.ink, s.soft) >= 4.5)
            }
        }
        // 正文与次要文字
        assertTrue(Palette.contrast(Palette.light.fg, Palette.light.surface) >= 7)
        assertTrue(Palette.contrast(Palette.dark.fg2, Palette.dark.surface) >= 4.5)
    }

    @Test
    fun viewMemoryPerDirInheritsAndPersists() {
        val store = MemoryStore()
        val def = DirView(ViewMode.CARD, SortOrder(), 144)
        val m = ViewMemory(store)
        assertEquals(def, m.view("/baidu/a/b", def))
        val list = DirView(ViewMode.LIST, SortOrder(SortKey.SIZE, false), 200)
        m.remember("/baidu/a", list)
        assertEquals(list, m.view("/baidu/a/b", def)) // 子目录沿用上级
        assertEquals(def, m.view("/baidu", def))
        assertEquals(def, m.view("/quark/a", def))
        m.rememberDir("/baidu/a/b")
        assertEquals("/baidu/a/b", m.lastDir("baidu"))
        assertEquals("/quark", m.lastDir("quark"))
        // 重新读出来一样
        val m2 = ViewMemory(store)
        assertEquals(list, m2.view("/baidu/a", def))
        assertEquals("/baidu/a/b", m2.lastDir("baidu"))
        m2.forgetStorage("baidu")
        assertEquals("/baidu", m2.lastDir("baidu"))
        assertEquals(def, m2.view("/baidu/a", def))
    }

    @Test
    fun viewMemoryIsBounded() {
        val m = ViewMemory(MemoryStore(), max = 3)
        val v = DirView(ViewMode.LIST, SortOrder(), 120)
        val def = DirView(ViewMode.CARD, SortOrder(), 144)
        for (i in 1..5) m.remember("/s/d$i", v)
        assertEquals(def, m.view("/s/d1", def))
        assertEquals(v, m.view("/s/d5", def))
    }

    @Test
    fun columnLayout() {
        val d = ColumnLayout.default(ListContext.DIR)
        assertEquals(listOf(Column.NAME, Column.MODIFIED, Column.SIZE, Column.KIND), d.visible)
        assertEquals(listOf(Column.NAME, Column.REGION, Column.CREATED), ColumnLayout.default(ListContext.BUCKETS).visible)
        assertTrue(Column.PATH in ColumnLayout.default(ListContext.SEARCH).visible)
        // 名称列不能隐藏；加列保持固定顺序
        assertEquals(d, d.toggle(Column.NAME))
        val withHash = d.toggle(Column.HASH).toggle(Column.PATH)
        assertEquals(listOf(Column.NAME, Column.MODIFIED, Column.SIZE, Column.KIND, Column.PATH, Column.HASH), withHash.visible)
        assertEquals(d.visible, withHash.toggle(Column.HASH).toggle(Column.PATH).visible)
        // 调列宽夹在范围内
        assertEquals(Column.SIZE.minWidth, d.resize(Column.SIZE, -500).width(Column.SIZE))
        assertEquals(Column.MAX_WIDTH, d.resize(Column.SIZE, 5000).width(Column.SIZE))
        // 名称列占剩余宽度，放不下时保持最小宽度（表格横向滚动）
        assertEquals(800 - d.fixedWidth(), d.nameWidth(800))
        assertEquals(Column.NAME.defaultWidth, d.nameWidth(300))
        val r = d.resize(Column.MODIFIED, 30).toggle(Column.HASH)
        assertEquals(r, ColumnLayout.decode(r.encode(), ListContext.DIR))
        assertEquals(d, ColumnLayout.decode("garbage", ListContext.DIR))
    }

    private fun e(path: String, dir: Boolean = false, size: Long = 0, extra: Map<String, String> = emptyMap()) =
        Entry(path, path.substringAfterLast('/'), dir, size, null, "", "", "", "", "", emptyMap(), extra)

    @Test
    fun dirCacheLruAndInvalidate() {
        val c = DirCache(max = 2)
        c.put("/a", listOf(e("/a/1")), null)
        c.put("/b/", listOf(e("/b/1")), "x")
        assertEquals("x", c.get("/b")?.next)
        c.get("/a")
        c.put("/c", emptyList(), null)
        assertNull(c.get("/b")) // 最久没用的被挤掉
        assertTrue(c.get("/a") != null)
        c.invalidate("/a")
        assertNull(c.get("/a"))
        c.put("/s/x", emptyList(), null)
        c.invalidateStorage("s")
        assertNull(c.get("/s/x"))
    }

    @Test
    fun pastePlan() {
        val clip = AppClip(listOf("/baidu/docs", "/baidu/a.txt", "/quark/b.txt"), cut = false)
        val (ops, problems) = Paste.plan(clip, "/baidu/docs/sub")
        assertEquals(listOf(Paste.Op("/baidu/a.txt", "/baidu/docs/sub/a.txt"), Paste.Op("/quark/b.txt", "/baidu/docs/sub/b.txt")), ops)
        assertEquals(listOf("/baidu/docs" to Paste.Problem.INTO_ITSELF), problems)
        // 剪切到原目录什么都不做；复制到原目录照常（保留两者时自动改名）
        val cut = Paste.plan(AppClip(listOf("/baidu/a.txt"), cut = true), "/baidu")
        assertTrue(cut.first.isEmpty())
        assertEquals(Paste.Problem.SAME_PLACE_CUT, cut.second.single().second)
        assertEquals(1, Paste.plan(AppClip(listOf("/baidu/a.txt"), cut = false), "/baidu").first.size)
        assertEquals(Paste.Problem.NO_STORAGE, Paste.plan(clip, "/").second.first().second)
        val conflicts = Paste.conflicts(ops, setOf("a.txt", "z"))
        assertEquals(listOf("/baidu/a.txt"), conflicts.map { it.src })
    }

    @Test
    fun storagesDisplayRules() {
        assertEquals("百度", Storages.abbreviation("百度网盘"))
        assertEquals("MS", Storages.abbreviation("my-s3"))
        assertEquals("MD", Storages.abbreviation("MyDrive"))
        assertEquals("Na", Storages.abbreviation("nas"))
        assertEquals("NA", Storages.abbreviation("NAS"))
        assertEquals("?", Storages.abbreviation(" "))
        assertEquals(Storages.brandColor("cos_account", "x"), Storages.brandColor("cos", "y"))
        assertEquals(Storages.brandColor("unknown", "abc"), Storages.brandColor("unknown", "abc"))
        assertTrue(Storages.isAccount("oss_account"))
        assertFalse(Storages.isAccount("oss"))
        assertTrue(Storages.isBucketList("/tx/", "cos_account"))
        assertFalse(Storages.isBucketList("/tx/bucket", "cos_account"))
        assertFalse(Storages.isBucketList("/tx", "cos"))
        assertEquals("baidu", Storages.storageOf("/baidu/a/b"))
        assertEquals("", Storages.storageOf("/"))
        assertEquals(0, Storages.depth("/baidu"))
        assertEquals(2, Storages.depth("/baidu/a/b"))
        assertEquals("report", Storages.displayName("report.pdf", false, false))
        assertEquals("report.pdf", Storages.displayName("report.pdf", false, true))
        assertEquals("a.b", Storages.displayName("a.b", true, false))
        assertEquals(".env", Storages.displayName(".env", false, false))
        val items = listOf(e("/s/.git", true), e("/s/a"))
        assertEquals(listOf("/s/a"), Storages.visible(items, false).map { it.path })
        assertEquals(2, Storages.visible(items, true).size)
    }

    @Test
    fun fileLabels() {
        assertEquals(FileLabel.PDF, FileLabel.of("a.PDF"))
        assertEquals(FileLabel.DOC, FileLabel.of("a.docx"))
        assertEquals(FileLabel.SHEET, FileLabel.of("a.xlsx"))
        assertEquals(FileLabel.SHEET, FileLabel.of("a.csv"))
        assertEquals(FileLabel.SLIDE, FileLabel.of("a.key"))
        assertEquals(FileLabel.ARCHIVE, FileLabel.of("a.tar.gz"))
        assertEquals(FileLabel.CODE, FileLabel.of("main.go"))
        assertEquals(FileLabel.IMAGE, FileLabel.of("x.heic"))
        assertEquals(FileLabel.APP, FileLabel.of("x.apk"))
        assertEquals(FileLabel.OTHER, FileLabel.of("README"))
        assertEquals(FileLabel.FOLDER, FileLabel.of("x.pdf", isDir = true))
        assertEquals("DOCX", FileLabel.badge("a.docx"))
        assertEquals("", FileLabel.badge("README"))
    }

    @Test
    fun bucketExtraParsedAndSortable() {
        val j = parseJsonOrNull(
            """{"path":"/tx/b1","name":"b1","is_dir":true,"extra":{"region":"ap-shanghai","storage_class":"STANDARD","created":"2025-03-01T08:00:00Z","n":3,"o":{"x":1}}}""",
        )
        val b = Entry.from(j)
        assertEquals("ap-shanghai", b.region)
        assertEquals("STANDARD", b.storageClass)
        assertEquals(java.time.Instant.parse("2025-03-01T08:00:00Z"), b.created)
        assertEquals("3", b.extra["n"])
        assertFalse("o" in b.extra)
        val list = listOf(
            e("/tx/z", true, extra = mapOf("region" to "ap-beijing", "created" to "2024-01-01T00:00:00Z")),
            e("/tx/a", true, extra = mapOf("region" to "ap-shanghai", "created" to "2023-01-01T00:00:00Z")),
        )
        assertEquals(listOf("/tx/z", "/tx/a"), EntrySort.sort(list, SortOrder(SortKey.REGION)).map { it.path })
        assertEquals(listOf("/tx/a", "/tx/z"), EntrySort.sort(list, SortOrder(SortKey.CREATED)).map { it.path })
    }

    @Test
    fun modeActionsDriveLoginButton() {
        val d = DriverInfo.from(
            parseJsonOrNull(
                """{"id":"x","fields":[{"key":"mode","type":"select","options":[{"value":"a"},{"value":"b"},{"value":"c"}]}],
                "auth":{"modes":["a","b","c"],"mode_field":"mode","webview_modes":[],"mode_actions":{"a":"paste_token","b":"webview","c":"none"}}}""",
            ),
        )
        val auth = d.auth!!
        assertEquals(DriverForm.LoginAction.TOKEN, DriverForm.loginAction(auth, "a"))
        // mode_actions 优先于 webview_modes 与名字推断
        assertEquals(DriverForm.LoginAction.WEBVIEW, DriverForm.loginAction(auth, "b"))
        assertTrue(DriverForm.needsInteractiveAuth(auth, d.fields, mapOf("mode" to "a")))
        assertFalse(DriverForm.needsInteractiveAuth(auth, d.fields, mapOf("mode" to "c")))
        assertTrue(DriverForm.supportsLoginWithConfig(auth))
        // 内核没有 mode_actions 时按名字推断，且不带配置登录
        val old = AuthInfo(listOf("web_qrcode"), "mode", emptyList())
        assertEquals(DriverForm.LoginAction.QRCODE, DriverForm.loginAction(old, "web_qrcode"))
        assertFalse(DriverForm.supportsLoginWithConfig(old))
    }

    @Test
    fun loginStartForSavedStorageCarriesUnsavedConfig() {
        val core = FakeCore()
        core.json = { RawResponse(200, emptyMap(), """{"session":"s","step":{"kind":"qrcode"}}""".toByteArray()) }
        val api = Api(core)
        api.loginStart(5, null, mapOf("login_mode" to "web_qrcode"))
        api.loginStart(5, null, null)
        assertEquals("/api/v1/storages/5/login/start", core.requests[0].path)
        assertEquals("web_qrcode", parseJsonOrNull(core.requests[0].body!!)["config"]["login_mode"].str)
        assertEquals("{}", core.requests[1].body!!.decodeToString())
    }
}
