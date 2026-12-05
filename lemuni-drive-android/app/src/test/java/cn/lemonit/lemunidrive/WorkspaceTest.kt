package cn.lemonit.lemunidrive

import cn.lemonit.lemunidrive.logic.AppClip
import cn.lemonit.lemunidrive.logic.Appearance
import cn.lemonit.lemunidrive.logic.MemoryStore
import cn.lemonit.lemunidrive.logic.Paste
import cn.lemonit.lemunidrive.logic.ViewMode
import cn.lemonit.lemunidrive.ui.files.LoadPhase
import cn.lemonit.lemunidrive.ui.files.SLOW_AFTER_MS
import cn.lemonit.lemunidrive.ui.files.Workspace
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.advanceUntilIdle
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** 窗格与工作区：存储记住上次目录、缓存先显后刷、骨架与慢提示、取消、分屏、视图记忆、粘贴。 */
@OptIn(ExperimentalCoroutinesApi::class)
class WorkspaceTest {
    private fun TestScope.ws(src: FakeSource, store: MemoryStore = MemoryStore(), a: Appearance = Appearance()) =
        // 不用 backgroundScope：advanceUntilIdle 不会推进只剩后台任务的调度
        Workspace(CoroutineScope(StandardTestDispatcher(testScheduler) + SupervisorJob()), src, store) { a }

    @Test
    fun opensFirstStorageAndRemembersLastDirPerStorage() = runTest {
        val src = FakeSource()
        val w = ws(src)
        w.loadStorages()
        advanceUntilIdle()
        assertEquals(w.storagesError, 5, w.storages.size)
        assertEquals("/百度网盘", w.pane.path) // 没有「全部文件」：直接进第一个存储
        assertTrue(w.pane.raw.isNotEmpty())
        w.pane.open("/百度网盘/工作文档")
        advanceUntilIdle()
        w.openStorage("阿里云盘")
        advanceUntilIdle()
        assertEquals("/阿里云盘", w.pane.path)
        // 切回来：回到上次打开的目录，不是根目录
        w.openStorage("百度网盘")
        assertEquals("/百度网盘/工作文档", w.pane.path)
        assertTrue(w.pane.canBack)
        // 容量与桶数
        assertEquals(4, w.bucketCounts["腾讯云账号"])
        assertTrue(w.quotas.containsKey("NAS"))
        assertFalse(w.quotas.containsKey("OneDrive")) // 需要重新登录的不去读
    }

    @Test
    fun cachedDirShowsImmediatelyThenRefreshes() = runTest {
        val src = FakeSource()
        val w = ws(src)
        w.loadStorages()
        advanceUntilIdle()
        val p = w.pane
        p.open("/百度网盘/工作文档")
        // 没缓存过：骨架
        assertEquals(LoadPhase.SKELETON, p.phase)
        advanceUntilIdle()
        assertEquals(LoadPhase.IDLE, p.phase)
        p.back()
        // 缓存过：立即显示上次内容，顶部细进度条
        assertEquals(LoadPhase.REFRESHING, p.phase)
        assertTrue(p.raw.isNotEmpty())
        advanceUntilIdle()
        assertEquals(LoadPhase.IDLE, p.phase)
    }

    @Test
    fun slowLoadShowsHintAndCanCancel() = runTest {
        val src = FakeSource()
        src.hang += "/阿里云盘"
        val w = ws(src)
        w.loadStorages()
        advanceUntilIdle()
        w.openStorage("阿里云盘")
        runCurrent()
        assertEquals(LoadPhase.SKELETON, w.pane.phase)
        advanceTimeBy(SLOW_AFTER_MS - 100)
        assertFalse(w.pane.slow)
        advanceTimeBy(200)
        assertTrue(w.pane.slow)
        w.pane.cancelLoad()
        assertEquals(LoadPhase.IDLE, w.pane.phase)
        assertTrue(w.pane.canceled)
        assertFalse(w.pane.slow)
    }

    @Test
    fun failureStaysInPane() = runTest {
        val src = FakeSource()
        src.fail["/NAS"] = "连接超时"
        val w = ws(src)
        w.loadStorages()
        advanceUntilIdle()
        w.openStorage("NAS")
        advanceUntilIdle()
        assertEquals("连接超时", w.pane.error)
        assertEquals(LoadPhase.IDLE, w.pane.phase)
        src.fail.clear()
        w.pane.load()
        advanceUntilIdle()
        assertNull(w.pane.error)
    }

    @Test
    fun hiddenFilesFollowAppearance() = runTest {
        val src = FakeSource()
        val hidden = ws(src)
        hidden.loadStorages()
        advanceUntilIdle()
        assertFalse(hidden.pane.items.any { it.name == ".config" })
        val shown = ws(src, a = Appearance(showHidden = true))
        shown.loadStorages()
        advanceUntilIdle()
        assertTrue(shown.pane.items.any { it.name == ".config" })
    }

    @Test
    fun viewIsRememberedPerDirAndSessionRestored() = runTest {
        val store = MemoryStore()
        val src = FakeSource()
        val w = ws(src, store)
        w.loadStorages()
        advanceUntilIdle()
        assertEquals(ViewMode.CARD, w.pane.view.mode)
        w.pane.setMode(ViewMode.LIST)
        w.pane.setCardSize(200)
        w.pane.open("/百度网盘/工作文档")
        assertEquals(ViewMode.LIST, w.pane.view.mode) // 子目录沿用
        w.pane.setMode(ViewMode.CARD)
        w.pane.back()
        assertEquals(ViewMode.LIST, w.pane.view.mode)
        w.toggleSplit()
        assertTrue(w.split)
        assertEquals(1, w.focused)
        w.panes[1].open("/NAS")
        // 重开：两个窗格的位置都恢复
        val w2 = ws(src, store)
        assertEquals(listOf("/百度网盘", "/NAS"), w2.panes.map { it.path })
        assertEquals(1, w2.focused)
        assertEquals(200, w2.panes[0].view.cardSize)
        w2.toggleSplit()
        assertEquals(listOf("/NAS"), w2.panes.map { it.path })
    }

    @Test
    fun bucketListContext() = runTest {
        val src = FakeSource()
        val w = ws(src)
        w.loadStorages()
        advanceUntilIdle()
        w.openStorage("腾讯云账号")
        advanceUntilIdle()
        assertTrue(w.pane.isBucketList)
        assertEquals(4, w.pane.items.size)
        w.pane.open(w.pane.items[0].path)
        assertFalse(w.pane.isBucketList)
    }

    @Test
    fun pasteRunsOpsAndClearsCutClip() = runTest {
        val src = FakeSource()
        val w = ws(src)
        w.loadStorages()
        advanceUntilIdle()
        w.clip = AppClip(listOf("/百度网盘/main.go", "/百度网盘/notes.md"), cut = true)
        val (ops, _) = Paste.plan(w.clip!!, "/NAS")
        val (done, tasks) = w.paste(ops, true, "/NAS") { op -> if (op.src.endsWith("notes.md")) null else "overwrite" }
        assertEquals(1, done)
        assertEquals(0, tasks)
        assertEquals(listOf(Triple("/百度网盘/main.go", "/NAS/main.go", "overwrite")), src.transfers)
        assertNull(w.clip)
    }

    @Test
    fun deletePassesPermanentAndDeleteInfoParses() = runTest {
        val src = FakeSource()
        val w = ws(src)
        w.loadStorages()
        advanceUntilIdle()
        w.delete(listOf("/百度网盘/main.go", "/百度网盘/notes.md"), permanent = true)
        w.delete(listOf("/百度网盘/README"))
        assertEquals(listOf("/百度网盘/main.go" to true, "/百度网盘/notes.md" to true, "/百度网盘/README" to false), src.removed)

        val info = cn.lemonit.lemunidrive.core.DeleteInfo.from(
            cn.lemonit.lemunidrive.core.parseJsonOrNull(
                """{"mode":"mixed","days":30,"can_purge":false,"items":[
                  {"path":"/OSS/a","mode":"emulated","days":30,"can_purge":false},
                  {"path":"/OSS/b","mode":"emulated","days":30,"can_purge":false},
                  {"path":"/百度网盘/c","mode":"native","days":30,"can_purge":false}]}""".toByteArray(),
            ),
        )
        assertEquals("mixed", info.mode)
        assertFalse(info.canPurge)
        assertTrue(info.hasEmulated)
        assertEquals(listOf("OSS"), info.emulatedStorages)
        assertEquals(30, info.emulatedDays)
        assertFalse(cn.lemonit.lemunidrive.core.DeleteInfo("native", 30, true, emptyList()).hasEmulated)
    }
}
