package cn.lemonit.lemunidrive

import cn.lemonit.lemunidrive.core.Api
import cn.lemonit.lemunidrive.core.ApiException
import cn.lemonit.lemunidrive.core.Entry
import cn.lemonit.lemunidrive.core.RawResponse
import cn.lemonit.lemunidrive.core.ShareInspectRequest
import cn.lemonit.lemunidrive.core.ShareLink
import cn.lemonit.lemunidrive.core.ShareSaveRequest
import cn.lemonit.lemunidrive.core.inspectShare
import cn.lemonit.lemunidrive.core.parseJsonOrNull
import cn.lemonit.lemunidrive.core.parseShares
import cn.lemonit.lemunidrive.core.saveShare
import cn.lemonit.lemunidrive.logic.MemoryStore
import cn.lemonit.lemunidrive.logic.ShareText
import cn.lemonit.lemunidrive.ui.shares.ShareBrowser
import cn.lemonit.lemunidrive.ui.shares.ShareConflict
import cn.lemonit.lemunidrive.ui.shares.SharePhase
import cn.lemonit.lemunidrive.ui.shares.ShareProblem
import cn.lemonit.lemunidrive.ui.shares.ShareRow
import cn.lemonit.lemunidrive.ui.shares.Tri
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.advanceUntilIdle
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** 打开分享链接：提取码识别、接口形状、打开与错误映射、目录树与勾选、目标与中转、转存请求。 */
@OptIn(ExperimentalCoroutinesApi::class)
class ShareBrowserTest {
    private val storages = listOf(
        Entry("/百度网盘", "百度网盘", true, 0, null, "", "百度网盘", "storage", "baidu", "ok", emptyMap()),
        Entry("/百度网盘-2", "百度网盘-2", true, 0, null, "", "百度网盘-2", "storage", "baidu", "ok", emptyMap()),
        Entry("/NAS", "NAS", true, 0, null, "", "NAS", "storage", "smb", "ok", emptyMap()),
    )

    private fun TestScope.browser(src: FakeShareSource, store: MemoryStore = MemoryStore(), text: String = TEXT) =
        ShareBrowser(CoroutineScope(StandardTestDispatcher(testScheduler) + SupervisorJob()), src, store, { storages }, text, { "/NAS/下载" })

    // ---------------- 提取码 ----------------

    @Test
    fun passwordFromText() {
        assertEquals("x7k2", ShareText.password("链接: https://pan.baidu.com/s/1AbCdEf 提取码: x7k2 复制这段内容后打开百度网盘", "1AbCdEf"))
        assertEquals("ab12", ShareText.password("https://pan.baidu.com/s/1AbCdEf?pwd=ab12 提取码: zzzz", "1AbCdEf"))
        assertEquals("Q9w8", ShareText.password("「分享」https://www.alipan.com/s/Xy12 访问码：Q9w8", "Xy12"))
        assertEquals("k3m9", ShareText.password("https://pan.quark.cn/s/abc123提取码:k3m9", "abc123"))
        assertEquals("ef56", ShareText.password("https://cloud.189.cn/t/Ab12Cd（访问码：ef56）", "Ab12Cd"))
        assertEquals("", ShareText.password("https://pan.baidu.com/s/1AbCdEf 这是我的分享", "1AbCdEf"))
        // 离地址超过 60 个字符的不认
        assertEquals("", ShareText.password("https://pan.baidu.com/s/1AbCdEf " + "很".repeat(70) + "提取码 x7k2", "1AbCdEf"))
        // 太短 / 太长的不认
        assertEquals("", ShareText.password("https://pan.baidu.com/s/1AbCdEf 提取码 abc", "1AbCdEf"))
        // 多个链接：按 ID 定位到第二个
        val two = "A https://pan.baidu.com/s/1Aaa 提取码 1111\nB https://pan.quark.cn/s/bbb 提取码 2222"
        assertEquals("1111", ShareText.password(two, "1Aaa"))
        assertEquals("2222", ShareText.password(two, "bbb"))
        // 没有 ID 时用第一个地址
        assertEquals("1111", ShareText.password(two))
    }

    @Test
    fun mightContainLink() {
        assertTrue(ShareText.mightContainLink("pan.baidu.com/s/1abc 提取码 x7k2"))
        assertTrue(ShareText.mightContainLink("看这个 https://t.cn/A6xyz"))
        assertFalse(ShareText.mightContainLink("只是一段普通文字"))
    }

    // ---------------- 接口形状 ----------------

    @Test
    fun endpointsMatchContract() {
        val core = FakeCore()
        core.json = { r ->
            val body = when {
                r.path.startsWith("/api/v1/shares/parse") -> """{"links":[{"provider":"baidu","provider_name":"百度网盘","supported":true,"url":"https://pan.baidu.com/s/1x","id":"1x","has_password":true,"sub_path":""},{"provider":"xunlei","provider_name":"迅雷云盘","supported":false,"url":"https://pan.xunlei.com/s/a","id":"a","has_password":false}]}"""
                r.path.startsWith("/api/v1/shares/inspect") -> """{"provider":"baidu","provider_name":"百度网盘","link":"https://pan.baidu.com/s/1x","info":{"title":"素材","owner":"林","created":"2026-12-01T00:00:00Z","file_count":3,"total_size":300},"path":"/","entries":[{"path":"/a","name":"a","is_dir":true,"size":-1,"id":"9"},{"path":"/b.txt","name":"b.txt","is_dir":false,"size":12,"mod_time":"2026-12-02T00:00:00Z","hashes":{"md5":"x"},"id":"10"}],"next_cursor":"c2","truncated":true,"stats":{"files":1,"dirs":1,"size":12},"opened_via":"百度网盘","can_save_to":["百度网盘"]}"""
                else -> """{"task":{"id":"t9","spec":{"kind":"share_save","src":"https://pan.baidu.com/s/1x","dst":"/百度网盘/来自分享"},"state":"queued"}}"""
            }
            RawResponse(200, emptyMap(), body.toByteArray())
        }
        val api = Api(core)
        val links = api.parseShares("看看 pan.baidu.com/s/1x")
        assertEquals(2, links.size)
        assertEquals(ShareLink("baidu", "百度网盘", true, "https://pan.baidu.com/s/1x", "1x", true, ""), links[0])
        assertFalse(links[1].supported)
        assertEquals("""{"text":"看看 pan.baidu.com/s/1x"}""", core.requests.last().body!!.decodeToString())
        assertEquals("POST", core.requests.last().method)

        val r = api.inspectShare(ShareInspectRequest("t", password = "ab12", index = 1, path = "/a", cursor = "c2"))
        val sent = parseJsonOrNull(core.requests.last().body!!) as JsonObject
        assertEquals(setOf("text", "password", "index", "path", "cursor"), sent.keys)
        assertEquals("/api/v1/shares/inspect", core.requests.last().path)
        assertEquals(3L, r.info.fileCount)
        assertNull(r.info.expires)
        assertTrue(r.entries[0].isDir)
        assertEquals(-1L, r.entries[0].size)
        assertEquals("x", r.entries[1].hashes["md5"])
        assertEquals("c2", r.nextCursor)
        assertTrue(r.truncated)
        assertFalse(r.anonymous)
        assertEquals(listOf("百度网盘"), r.canSaveTo)

        // 不传可选项
        api.inspectShare(ShareInspectRequest("t"))
        assertEquals(setOf("text"), (parseJsonOrNull(core.requests.last().body!!) as JsonObject).keys)

        val t = api.saveShare(ShareSaveRequest("t", paths = listOf("/a", "/b.txt"), target = "/百度网盘/来自分享", conflict = "rename"))
        assertEquals("t9", t.id)
        assertEquals("share_save", t.kind)
        val body = parseJsonOrNull(core.requests.last().body!!) as JsonObject
        assertEquals(setOf("text", "paths", "target", "conflict"), body.keys)
        val all = ShareSaveRequest("t", all = true, paths = listOf("/x"), target = "/NAS", viaStorage = "百度网盘").toJson()
        assertEquals(setOf("text", "all", "target", "via_storage"), all.keys)
    }

    // ---------------- 打开 ----------------

    @Test
    fun opensAndPicksDefaultTarget() = runTest {
        val src = FakeShareSource()
        val store = MemoryStore().apply { put("share.last.百度网盘", "/百度网盘/素材/2026") }
        val b = browser(src, store)
        b.open()
        advanceUntilIdle()
        assertEquals(SharePhase.READY, b.phase)
        assertEquals("x7k2", b.password) // 只为显示
        assertNull(src.inspects.last().password) // 没改过：交给内核自己识别
        assertNull(src.inspects.last().path)
        assertEquals(4, b.roots.size)
        assertEquals("p1", b.rootNext)
        assertEquals("/百度网盘/素材/2026", b.target)
        assertFalse(b.crossDrive)
        assertEquals("百度网盘", b.relay)
    }

    @Test
    fun noSameDriveStorageFallsBackToCurrentDirAndNeedsRelay() = runTest {
        val src = FakeShareSource().apply { canSaveTo = emptyList() }
        val b = browser(src)
        b.open()
        advanceUntilIdle()
        assertEquals("/NAS/下载", b.target)
        assertTrue(b.crossDrive)
        b.selectAll(true)
        assertFalse(b.canSave) // 跨网盘却没有中转存储
    }

    @Test
    fun errorsMapToProblems() = runTest {
        fun err(code: String) = ApiException(400, code, "内核说明")
        val cases = listOf(
            "share_password_required" to ShareProblem.NEED_PASSWORD,
            "share_unavailable" to ShareProblem.UNAVAILABLE,
            "verification_required" to ShareProblem.VERIFICATION,
            "not_supported" to ShareProblem.NO_STORAGE,
            "rate_limited" to ShareProblem.RATE_LIMITED,
            "internal" to ShareProblem.OTHER,
        )
        for ((code, kind) in cases) {
            val src = FakeShareSource().apply { error = err(code) }
            val b = browser(src, text = "https://pan.baidu.com/s/1AbCdEf")
            b.open()
            advanceUntilIdle()
            assertEquals(code, SharePhase.ERROR, b.phase)
            assertEquals(code, kind, b.error!!.kind)
            assertEquals("百度网盘", b.error!!.providerName)
        }
        // 填了提取码仍然报 share_password_required → 提取码错误，并把用户填的提取码显式交给内核
        val src = FakeShareSource().apply { error = err("share_password_required") }
        val b = browser(src, text = "https://pan.baidu.com/s/1AbCdEf")
        b.updatePassword(" abcd ")
        b.open()
        advanceUntilIdle()
        assertEquals(ShareProblem.WRONG_PASSWORD, b.error!!.kind)
        assertEquals("abcd", src.inspects.last().password)
    }

    @Test
    fun unsupportedAndNoLinkDoNotInspect() = runTest {
        val src = FakeShareSource().apply { links = listOf(ShareLink("xunlei", "迅雷云盘", false, "https://pan.xunlei.com/s/a", "a", false, "")) }
        val b = browser(src, text = "https://pan.xunlei.com/s/a")
        b.open()
        advanceUntilIdle()
        assertEquals(ShareProblem.UNSUPPORTED, b.error!!.kind)
        assertEquals("迅雷云盘", b.error!!.providerName)
        assertTrue(src.inspects.isEmpty())

        val src2 = FakeShareSource()
        val b2 = browser(src2, text = "没有链接")
        b2.open()
        advanceUntilIdle()
        assertEquals(ShareProblem.NO_LINK, b2.error!!.kind)
    }

    @Test
    fun multipleLinksPickFirstSupportedAndSendIndex() = runTest {
        val src = FakeShareSource().apply {
            links = listOf(ShareLink("xunlei", "迅雷云盘", false, "https://pan.xunlei.com/s/a", "a", false, ""), link)
        }
        val b = browser(src, text = "https://pan.xunlei.com/s/a https://pan.baidu.com/s/1AbCdEf 提取码 x7k2")
        b.open()
        advanceUntilIdle()
        assertEquals(1, b.index)
        assertEquals(1, src.inspects.last().index)
        assertEquals("x7k2", b.password)
        b.choose(0)
        advanceUntilIdle()
        assertEquals(ShareProblem.UNSUPPORTED, b.error!!.kind)
    }

    @Test
    fun editingTextResets() = runTest {
        val b = browser(FakeShareSource())
        b.open()
        advanceUntilIdle()
        b.updateText("https://pan.baidu.com/s/other")
        assertEquals(SharePhase.IDLE, b.phase)
        assertTrue(b.roots.isEmpty())
    }

    // ---------------- 目录树 ----------------

    @Test
    fun expandAndLoadMore() = runTest {
        val src = FakeShareSource()
        val b = browser(src)
        b.open()
        advanceUntilIdle()
        assertTrue(b.rows.last() is ShareRow.More)
        b.loadMore(null)
        advanceUntilIdle()
        assertEquals(6, b.roots.size)
        assertNull(b.rootNext)
        val design = b.roots.first { it.path == src.design }
        b.toggleExpand(design)
        assertTrue(b.rows.any { it is ShareRow.Loading })
        advanceUntilIdle()
        assertEquals(4, design.children!!.size)
        assertEquals(1, design.children!![0].depth)
        assertEquals(src.design, src.inspects.last().path)
        val rows = b.rows
        val i = rows.indexOfFirst { it is ShareRow.Item && it.node === design }
        assertTrue((rows[i + 1] as ShareRow.Item).node.path.startsWith(src.design + "/"))
        assertTrue(rows.any { it is ShareRow.More && it.parent === design })
        b.toggleExpand(design) // 收起
        assertFalse(b.rows.any { it is ShareRow.Item && it.node.depth > 0 })
    }

    @Test
    fun checkUncheckSplitAndMerge() = runTest {
        val src = FakeShareSource()
        val b = browser(src)
        b.open()
        advanceUntilIdle()
        val design = b.roots.first { it.path == src.design }
        b.toggleExpand(design)
        advanceUntilIdle()
        // 勾选整个目录：子项都显示已勾选，统计里是 1 个目录
        b.toggle(design)
        assertEquals(Tri.ON, b.tri(design.children!![1]))
        assertEquals(listOf(src.design), b.selectedPaths())
        assertFalse(b.selection.sizeKnown)
        // 取消其中一项：先读完该目录的第二页，再拆成其余兄弟
        val home = design.children!![1]
        b.toggle(home)
        advanceUntilIdle()
        assertEquals(Tri.OFF, b.tri(home))
        assertEquals(Tri.SOME, b.tri(design))
        assertEquals(5, design.children!!.size)
        assertEquals(4, b.selectedPaths().size)
        assertFalse(src.design in b.selectedPaths())
        // 再勾回来：同目录全勾上后合并回目录本身
        b.toggle(home)
        assertEquals(listOf(src.design), b.selectedPaths())
        // 全选后取消一个根项：读完根目录，换成其余根项
        b.selectAll(true)
        assertEquals(Tri.ON, b.allTri)
        assertEquals(14L, b.selection.files)
        val pdf = b.roots[2]
        b.toggle(pdf)
        advanceUntilIdle()
        assertFalse(b.all)
        assertEquals(5, b.selectedPaths().size)
        assertEquals(Tri.SOME, b.allTri)
    }

    @Test
    fun selectionStats() = runTest {
        val src = FakeShareSource()
        val b = browser(src)
        b.open()
        advanceUntilIdle()
        b.toggle(b.roots[2])
        b.toggle(b.roots[3])
        val s = b.selection
        assertEquals(2L, s.files)
        assertEquals(1_240_000L + 386_000_000L, s.size)
        assertTrue(s.sizeKnown)
    }

    // ---------------- 转存 ----------------

    @Test
    fun saveSameDriveRemembersDir() = runTest {
        val src = FakeShareSource()
        val store = MemoryStore()
        val b = browser(src, store)
        b.open()
        advanceUntilIdle()
        assertFalse(b.canSave) // 还没选
        b.toggle(b.roots[0])
        b.toggle(b.roots[3])
        b.setTargetForTest("/百度网盘-2/收到的分享")
        // 百度网盘-2 不在 can_save_to → 跨网盘（以内核给的名单为准，不按驱动猜）
        assertTrue(b.crossDrive)
        b.setTargetForTest("/百度网盘/收到的分享")
        b.conflict = ShareConflict.SKIP
        var done: String? = null
        b.save { done = it.id }
        advanceUntilIdle()
        assertEquals("t1", done)
        val r = src.saves.single()
        assertEquals(listOf(b.roots[0].path, b.roots[3].path).sorted(), r.paths)
        assertFalse(r.all)
        assertEquals("/百度网盘/收到的分享", r.target)
        assertEquals("skip", r.conflict)
        assertNull(r.viaStorage)
        assertEquals("/百度网盘/收到的分享", store.get("share.last.百度网盘"))
    }

    @Test
    fun saveCrossDriveSendsRelay() = runTest {
        val src = FakeShareSource().apply { canSaveTo = listOf("百度网盘", "百度网盘-2") }
        val b = browser(src)
        b.open()
        advanceUntilIdle()
        b.selectAll(true)
        b.setTargetForTest("/NAS/素材")
        b.chooseRelay("百度网盘-2")
        b.save {}
        advanceUntilIdle()
        val r = src.saves.single()
        assertTrue(r.all)
        assertEquals("百度网盘-2", r.viaStorage)
        assertEquals(setOf("text", "all", "target", "conflict", "via_storage"), r.toJson().keys)
    }

    @Test
    fun saveErrorStaysOnPage() = runTest {
        val src = object : cn.lemonit.lemunidrive.ui.shares.ShareSource by FakeShareSource() {
            override suspend fun save(r: ShareSaveRequest) = throw ApiException(507, "quota_exceeded", "非会员单次最多转存 500 个文件")
        }
        val b = ShareBrowser(CoroutineScope(StandardTestDispatcher(testScheduler) + SupervisorJob()), src, MemoryStore(), { storages }, TEXT)
        b.open()
        advanceUntilIdle()
        b.selectAll(true)
        b.save {}
        advanceUntilIdle()
        assertEquals("非会员单次最多转存 500 个文件", b.saveError)
        assertFalse(b.saving)
    }

    companion object {
        const val TEXT = "链接: https://pan.baidu.com/s/1AbCdEf 提取码: x7k2 复制这段内容后打开百度网盘手机App，操作更方便哦"
    }
}
