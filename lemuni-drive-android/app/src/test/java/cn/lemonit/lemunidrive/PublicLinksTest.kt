package cn.lemonit.lemunidrive

import cn.lemonit.lemunidrive.core.ContentDisposition
import cn.lemonit.lemunidrive.core.DriverInfo
import cn.lemonit.lemunidrive.core.Entry
import cn.lemonit.lemunidrive.core.MySharesResult
import cn.lemonit.lemunidrive.core.PublicLinkInfo
import cn.lemonit.lemunidrive.core.PublicLinkRequest
import cn.lemonit.lemunidrive.core.PublicLinkResult
import cn.lemonit.lemunidrive.core.parseJsonOrNull
import cn.lemonit.lemunidrive.logic.Appearance
import cn.lemonit.lemunidrive.logic.LinkCaps
import cn.lemonit.lemunidrive.logic.LinkExpiry
import cn.lemonit.lemunidrive.logic.MemoryStore
import cn.lemonit.lemunidrive.logic.PublicLinkAction
import cn.lemonit.lemunidrive.logic.ShareDisplay
import cn.lemonit.lemunidrive.logic.defaultSigned
import cn.lemonit.lemunidrive.ui.files.Workspace
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.advanceUntilIdle
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.time.Instant

/** 访问链接与我的分享（docs/spec.md §8.5）：驱动能力、有效期档位与校验、接口解析。 */
@OptIn(ExperimentalCoroutinesApi::class)
class PublicLinksTest {
    private fun drv(id: String, links: List<String>?) = DriverInfo(id, id, id, "", emptyList(), null, false, false, links = links)

    private fun root(name: String, driver: String, kind: String = "storage") =
        Entry("/$name", name, true, 0, null, "", name, kind, driver, "ok", emptyMap())

    @Test
    fun capsFollowDriverTable() {
        val t = LinkCaps.table(listOf(drv("cos", listOf("public_link")), drv("baidu", listOf("share")), drv("smb", null)))!!
        assertEquals(LinkCaps.Caps(share = false, publicLink = true), LinkCaps.of("cos", t))
        assertEquals(LinkCaps.Caps(share = true, publicLink = false), LinkCaps.of("baidu", t))
        assertEquals(LinkCaps.Caps(share = false, publicLink = false), LinkCaps.of("smb", t))
        assertEquals(LinkCaps.Caps(share = false, publicLink = false), LinkCaps.of("unknown", t))
        // 旧服务器：没有任何驱动带 links → 分享照旧，访问链接不出现
        assertNull(LinkCaps.table(listOf(drv("cos", null), drv("baidu", null))))
        assertEquals(LinkCaps.Caps(share = true, publicLink = false), LinkCaps.of("cos", null))
    }

    @Test
    fun driverForRemoteStorageUsesRemoteDriverId() {
        val roots = listOf(root("COS", "cos"), root("公司", "lemuni", kind = "remote"))
        assertEquals("cos", LinkCaps.driverFor("/COS/a/b.txt", roots, emptyMap()))
        assertEquals("/公司/桶", LinkCaps.remoteKey("/公司/桶/x/y.png", roots))
        assertNull(LinkCaps.remoteKey("/公司", roots))
        assertNull(LinkCaps.remoteKey("/COS/a", roots))
        assertEquals("", LinkCaps.driverFor("/公司/桶/x.png", roots, emptyMap()))
        assertEquals("oss", LinkCaps.driverFor("/公司/桶/x.png", roots, mapOf("/公司/桶" to "oss")))
        assertEquals("", LinkCaps.driverFor("/没有/x", roots, emptyMap()))
    }

    @Test
    fun menuActionPerEntry() {
        val on = LinkCaps.Caps(share = false, publicLink = true)
        val file = Entry("/COS/a.txt", "a.txt", false, 1, null, "", "COS", "", "", "", emptyMap())
        val dir = file.copy(path = "/COS/d", name = "d", isDir = true)
        assertEquals(PublicLinkAction.CREATE, LinkCaps.publicLinkAction(file, on))
        assertEquals(PublicLinkAction.EXPORT, LinkCaps.publicLinkAction(dir, on))
        assertNull(LinkCaps.publicLinkAction(file, on.copy(publicLink = false)))
        assertNull(LinkCaps.publicLinkAction(root("COS", "cos"), on)) // 存储本身不给
    }

    @Test
    fun mySharesEntryOnlyWithLocalShareStorage() {
        val t = mapOf("baidu" to setOf("share"), "cos" to setOf("public_link"), "lemuni" to setOf("share"))
        assertTrue(LinkCaps.showMyShares(listOf(root("百度", "baidu"), root("COS", "cos")), t))
        assertFalse(LinkCaps.showMyShares(listOf(root("COS", "cos")), t))
        // 远程服务器不算（GET /shares 只遍历本机存储）
        assertFalse(LinkCaps.showMyShares(listOf(root("公司", "lemuni", kind = "remote")), t))
        assertFalse(LinkCaps.showMyShares(listOf(root("百度", "baidu")), null))
    }

    @Test
    fun expiryPresetsAndValidation() {
        assertEquals(9, LinkExpiry.presets(0).size)
        // S3：最长 7 天
        val s3 = 7 * 86400L
        assertEquals(listOf(600L, 1800L, 3600L, 7200L, 43200L, 86400L, 604800L), LinkExpiry.presets(s3))
        assertEquals(LinkExpiry.Problem.TOO_LONG, LinkExpiry.problem(LinkExpiry.Choice.Custom("8", LinkExpiry.Unit.DAYS), s3))
        assertNull(LinkExpiry.problem(LinkExpiry.Choice.Custom("40", LinkExpiry.Unit.MINUTES), s3))
        assertEquals(2400L, LinkExpiry.seconds(LinkExpiry.Choice.Custom("40", LinkExpiry.Unit.MINUTES)))
        assertEquals(LinkExpiry.Problem.INVALID, LinkExpiry.problem(LinkExpiry.Choice.Custom("", LinkExpiry.Unit.HOURS), 0))
        assertEquals(LinkExpiry.Problem.INVALID, LinkExpiry.problem(LinkExpiry.Choice.Custom("0", LinkExpiry.Unit.HOURS), 0))
        assertNull(LinkExpiry.problem(LinkExpiry.Choice.Custom("3", LinkExpiry.Unit.DAYS), 0))
    }

    @Test
    fun expiryRemembersLastChoiceWithinLimit() {
        assertEquals(LinkExpiry.Choice.Preset(3600), LinkExpiry.initial(null, 0))
        val y = LinkExpiry.encode(LinkExpiry.Choice.Preset(365 * 86400L))
        assertEquals(LinkExpiry.Choice.Preset(365 * 86400L), LinkExpiry.initial(y, 0))
        // 换到最长 7 天的存储：上次的 1 年超限，回到 1 小时
        assertEquals(LinkExpiry.Choice.Preset(3600), LinkExpiry.initial(y, 7 * 86400L))
        val c = LinkExpiry.Choice.Custom("40", LinkExpiry.Unit.MINUTES)
        assertEquals(c, LinkExpiry.initial(LinkExpiry.encode(c), 7 * 86400L))
        assertNull(LinkExpiry.decode("p:123"))
        assertNull(LinkExpiry.decode("garbage"))
    }

    @Test
    fun durationSplit() {
        assertEquals(10L to "minute", LinkExpiry.split(600))
        assertEquals(12L to "hour", LinkExpiry.split(43200))
        assertEquals(7L to "day", LinkExpiry.split(604800))
        assertEquals(30L to "day", LinkExpiry.split(30 * 86400L))
        assertEquals(1L to "year", LinkExpiry.split(365 * 86400L))
    }

    @Test
    fun defaultLinkType() {
        assertFalse(defaultSigned(true, true)) // 公共读 → 不带签名
        assertTrue(defaultSigned(false, true))
        assertTrue(defaultSigned(null, true))
        assertFalse(defaultSigned(false, false)) // 域名不能签名
    }

    @Test
    fun parsesInfoAndResult() {
        val info = PublicLinkInfo.from(
            parseJsonOrNull(
                """{"public":null,"domains":[{"host":"b.cos.ap-shanghai.myqcloud.com","scheme":"https","kind":"default","signable":true,"default":true},
                {"host":"cdn.example.com","scheme":"https","kind":"cdn","signable":false,"note":"只能生成公开地址","note_en":"Public only"}],
                "max_expires_seconds":0,"warnings":["密钥没有 CDN 读权限"],"warnings_en":["No CDN permission"]}""",
            ),
        )
        assertNull(info.public)
        assertEquals(2, info.domains.size)
        assertEquals("b.cos.ap-shanghai.myqcloud.com", info.defaultDomain?.host)
        assertEquals("Public only", info.domains[1].note(false))
        assertEquals(listOf("No CDN permission"), info.warnings(false))
        assertEquals(false, PublicLinkInfo.from(parseJsonOrNull("""{"public":false,"domains":[]}""")).public)

        val r = PublicLinkResult.from(parseJsonOrNull("""{"url":"https://x/a","domain":"x","signed":true,"expires":"2026-12-14T07:40:00Z","public":true}"""))
        assertEquals(Instant.parse("2026-12-14T07:40:00Z"), r.expires)
        assertEquals(true, r.public)
        assertNull(PublicLinkResult.from(parseJsonOrNull("""{"url":"u","signed":false,"public":null}""")).expires)
    }

    @Test
    fun requestBodyOnlySendsExpiryWhenSigned() {
        val signed = PublicLinkRequest("/COS/a", "cdn.example.com", true, 2400, true).toJson().toString()
        assertTrue(signed, signed.contains("\"expires_seconds\":2400") && signed.contains("\"download\":true"))
        val unsigned = PublicLinkRequest("/COS/a", null, false, 2400, true).toJson(mapOf("format" to "csv")).toString()
        assertFalse(unsigned.contains("expires_seconds"))
        assertFalse(unsigned.contains("download"))
        assertFalse(unsigned.contains("domain"))
        assertTrue(unsigned.contains("\"format\":\"csv\""))
    }

    @Test
    fun parsesSharesAndErrors() {
        val r = MySharesResult.from(
            parseJsonOrNull(
                """{"items":[{"id":"1","url":"https://pan.baidu.com/s/1x","password":"ab12","paths":["/a/报告.pdf","/a/b"],
                "expires":"0001-01-01T00:00:00Z","created":"2026-12-01T02:00:00Z","storage":"百度"}],
                "errors":[{"storage":"夸克","code":"auth_expired","message":"登录已过期"}]}""",
            ),
        )
        assertEquals(1, r.items.size)
        assertNull(r.items[0].expires) // 零值时间 = 永久有效
        assertEquals("百度", r.items[0].storage)
        assertEquals("报告.pdf" to 1, ShareDisplay.name(r.items[0].paths))
        assertEquals("夸克", r.errors.single().storage)
    }

    @Test
    fun contentDispositionFilename() {
        assertEquals("媒体-links.csv", ContentDisposition.filename("attachment; filename*=utf-8''%E5%AA%92%E4%BD%93-links.csv"))
        assertEquals("a b-links.txt", ContentDisposition.filename("attachment; filename=\"a b-links.txt\""))
        assertEquals("a-links.txt", ContentDisposition.filename("attachment; filename=a-links.txt"))
        assertNull(ContentDisposition.filename(null))
    }

    @Test
    fun workspaceLooksUpCapsIncludingRemoteStorages() = runTest {
        val src = FakeSource()
        src.put("/", src.storage("公司", "lemuni", kind = "remote"))
        src.put("/公司", src.storage("公司/素材桶", "cos"))
        val w = Workspace(CoroutineScope(StandardTestDispatcher(testScheduler) + SupervisorJob()), src, MemoryStore()) { Appearance() }
        w.loadStorages()
        advanceUntilIdle()
        assertTrue(w.showMyShares)
        assertTrue(w.linkCaps("/腾讯云账号/media-assets-1250000000/a.png").publicLink)
        assertFalse(w.linkCaps("/百度网盘/a.txt").publicLink)
        assertTrue(w.linkCaps("/百度网盘/a.txt").share)
        // 远程服务器下的存储：先不知道驱动，列一次远程服务器这一层后按远程那边的驱动判断
        assertFalse(w.linkCaps("/公司/素材桶/a.png").publicLink)
        w.ensureRemoteDriver("/公司/素材桶/a.png")
        assertTrue(w.linkCaps("/公司/素材桶/a.png").publicLink)

        // 旧服务器：没有 links 字段
        val old = FakeSource().apply { driverLinks = null }
        val w2 = Workspace(CoroutineScope(StandardTestDispatcher(testScheduler) + SupervisorJob()), old, MemoryStore()) { Appearance() }
        w2.loadStorages()
        advanceUntilIdle()
        assertFalse(w2.showMyShares)
        assertFalse(w2.linkCaps("/腾讯云账号/b/a.png").publicLink)
        assertTrue(w2.linkCaps("/百度网盘/a.txt").share)
    }
}
