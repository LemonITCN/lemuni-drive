package cn.lemonit.lemunidrive

import android.content.Context
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.material3.Surface
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshots.Snapshot
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.test.core.app.ApplicationProvider
import androidx.test.ext.junit.runners.AndroidJUnit4
import cn.lemonit.lemunidrive.core.Entry
import cn.lemonit.lemunidrive.core.LinkDomain
import cn.lemonit.lemunidrive.core.MyShare
import cn.lemonit.lemunidrive.core.MySharesResult
import cn.lemonit.lemunidrive.core.PublicLinkExport
import cn.lemonit.lemunidrive.core.PublicLinkInfo
import cn.lemonit.lemunidrive.core.PublicLinkRequest
import cn.lemonit.lemunidrive.core.PublicLinkResult
import cn.lemonit.lemunidrive.core.ShareListError
import cn.lemonit.lemunidrive.logic.Appearance
import cn.lemonit.lemunidrive.logic.LinkExpiry
import cn.lemonit.lemunidrive.logic.MemoryStore
import cn.lemonit.lemunidrive.logic.ThemeMode
import cn.lemonit.lemunidrive.ui.Dest
import cn.lemonit.lemunidrive.ui.MainLayout
import cn.lemonit.lemunidrive.ui.files.Workspace
import cn.lemonit.lemunidrive.ui.links.ExportLinksDialog
import cn.lemonit.lemunidrive.ui.links.ExportedLinks
import cn.lemonit.lemunidrive.ui.links.LinkSource
import cn.lemonit.lemunidrive.ui.links.PublicLinkDialog
import cn.lemonit.lemunidrive.ui.shares.MySharesScreen
import cn.lemonit.lemunidrive.ui.shares.MySharesSource
import cn.lemonit.lemunidrive.ui.theme.Lemuni
import cn.lemonit.lemunidrive.ui.theme.LemuniTheme
import com.github.takahirom.roborazzi.ExperimentalRoborazziApi
import com.github.takahirom.roborazzi.captureScreenRoboImage
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import java.io.File
import java.time.Instant
import java.time.ZoneId

private const val PHONE_ZH = "zh-rCN-w400dp-h860dp-port-xhdpi"
private const val PHONE_EN = "en-rUS-w400dp-h860dp-port-xhdpi"
/** 加高的手机：对话框生成结果（地址 + 二维码）一屏看全。 */
private const val TALL_ZH = "zh-rCN-w400dp-h1300dp-port-xhdpi"
private const val TALL_EN = "en-rUS-w400dp-h1300dp-port-xhdpi"
private const val TABLET_ZH = "zh-rCN-w1280dp-h800dp-land-mdpi"
private const val TABLET_EN = "en-rUS-w1280dp-h800dp-land-mdpi"

/**
 * 访问链接与「我的分享」的截图自测（docs/spec.md §8.5，Robolectric + Roborazzi 离屏渲染，只生成不比对）。
 * 运行：../scripts/heavy.sh ./gradlew --max-workers=4 :app:testDebugUnitTest --tests '*LinkScreenshotTest*'
 * 产物：app/build/outputs/roborazzi/link_<状态>_<zh|en>_<light|dark>.png
 */
@OptIn(ExperimentalRoborazziApi::class)
@RunWith(AndroidJUnit4::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [35], qualifiers = PHONE_ZH, application = android.app.Application::class)
class LinkScreenshotTest {
    @get:Rule
    val compose = createComposeRule()

    private val context: Context get() = ApplicationProvider.getApplicationContext()
    private val zh: Boolean get() = context.resources.configuration.locales[0].language == "zh"
    private val zone = ZoneId.of("Asia/Shanghai")
    private val now = Instant.parse("2026-12-14T06:40:00Z")

    private fun file(name: String, dark: Boolean) = "build/outputs/roborazzi/link_${name}_${if (zh) "zh" else "en"}_${if (dark) "dark" else "light"}.png"

    /** 一次 setContent 里依次渲染浅色、深色两张（对话框在单独的窗口里，截整屏）。 */
    private fun shots(name: String, content: @Composable () -> Unit) {
        var darkState by mutableStateOf(false)
        compose.setContent {
            key(darkState) {
                val a = Appearance().copy(theme = if (darkState) ThemeMode.DARK else ThemeMode.LIGHT)
                LemuniTheme(a) {
                    Surface(Modifier.fillMaxSize(), color = Lemuni.colors.win) { content() }
                }
            }
        }
        for (d in listOf(false, true)) {
            darkState = d
            Snapshot.sendApplyNotifications()
            compose.waitForIdle()
            captureScreenRoboImage(file(name, d))
        }
    }

    private class FakeLinks(val info: PublicLinkInfo) : LinkSource {
        override suspend fun info(path: String) = info
        override suspend fun create(r: PublicLinkRequest) = PublicLinkResult("https://example.com/x", "", r.signed, null, info.public)
        override suspend fun export(r: PublicLinkRequest, csv: Boolean, recursive: Boolean) =
            PublicLinkExport(ByteArray(0), "x-links.txt", "text/plain", 0, false)
    }

    private fun entry(path: String, dir: Boolean = false, size: Long = 2_480_000) =
        Entry(path, path.substringAfterLast('/'), dir, size, null, "", path.trim('/').substringBefore('/'), "", "", "", emptyMap())

    private val bucket = "media-assets-1250000000"
    private val defaultHost = "$bucket.cos.ap-shanghai.myqcloud.com"

    private fun cosDomains() = listOf(
        LinkDomain(defaultHost, "https", "default", true, true, "", ""),
        LinkDomain("$bucket.cos.accelerate.myqcloud.com", "https", "accelerate", true, false, "", ""),
        LinkDomain("static.example.com", "https", "custom_origin", true, false, "", ""),
        LinkDomain(
            "cdn.example.com", "https", "cdn", false, false,
            "只能生成公开地址；私有读的存储桶经 CDN 访问需要在 CDN 控制台开启回源鉴权",
            "Public links only. For a private bucket behind a CDN, enable origin authentication in the CDN console.",
        ),
    )

    private fun cosWarnings() = listOf("密钥没有 CDN 读权限（cdn:DescribeDomains），未列出 CDN 加速域名") to
        listOf("The key cannot read CDN settings (cdn:DescribeDomains); CDN domains are not listed")

    private val imagePath get() = "/${if (zh) "腾讯云账号" else "TencentCloud"}/$bucket/${if (zh) "海报" else "poster"}/2026-launch.png"

    /** 公共读：默认不带签名，已生成永久地址。 */
    private fun publicFile() {
        val info = PublicLinkInfo(true, "bucket_acl", cosDomains(), 0, emptyList(), emptyList())
        val res = PublicLinkResult("https://$defaultHost/${if (zh) "海报" else "poster"}/2026-launch.png", defaultHost, false, null, true)
        shots("create_public") {
            PublicLinkDialog(entry(imagePath), MemoryStore(), onDismiss = {}, source = FakeLinks(info), initialResult = res, zone = zone)
        }
    }

    /** 私有读：默认带签名 1 小时，已生成限时地址（显示过期时间与二维码）；底部列出 warnings。 */
    private fun privateSigned() {
        val (w, we) = cosWarnings()
        val info = PublicLinkInfo(false, "object_acl", cosDomains(), 0, w, we)
        val url = "https://$defaultHost/report.pdf?q-sign-algorithm=sha1&q-ak=AKIDexample&q-sign-time=1765694400%3B1765698000" +
            "&q-key-time=1765694400%3B1765698000&q-header-list=&q-url-param-list=&q-signature=3c0e0bd5c3b3a5f1a0f0b4d7c2c9e0b8a1d2e3f4"
        val res = PublicLinkResult(url, defaultHost, true, Instant.parse("2026-12-14T07:40:00Z"), false)
        shots("create_private") {
            PublicLinkDialog(entry("/COS/report.pdf"), MemoryStore(), onDismiss = {}, source = FakeLinks(info), initialResult = res, zone = zone)
        }
    }

    /** 私有读 + 默认域名是不能签名的静态网站域名：「带签名」置灰并说明，生成的永久地址上方警告。 */
    private fun privateUnsigned() {
        val domains = listOf(
            LinkDomain("$bucket.cos-website.ap-shanghai.myqcloud.com", "https", "website", false, true, "只能生成公开地址", "Public links only"),
            LinkDomain(defaultHost, "https", "default", true, false, "", ""),
        )
        val info = PublicLinkInfo(false, "bucket_acl", domains, 0, emptyList(), emptyList())
        val res = PublicLinkResult("https://$bucket.cos-website.ap-shanghai.myqcloud.com/report.pdf", domains[0].host, false, null, false)
        shots("create_private_unsigned") {
            PublicLinkDialog(entry("/COS/report.pdf"), MemoryStore(), onDismiss = {}, source = FakeLinks(info), initialResult = res, zone = zone)
        }
    }

    /** 权限未知 + S3（最长 7 天）：自定义 10 天超限提示。 */
    private fun unknownCustom() {
        val info = PublicLinkInfo(null, "", listOf(LinkDomain("backup.s3.us-east-1.amazonaws.com", "https", "default", true, true, "", "")), 7 * 86400L, emptyList(), emptyList())
        shots("create_unknown_custom") {
            PublicLinkDialog(
                entry("/S3/backup/db-2026-12-01.sql.gz"), MemoryStore(), onDismiss = {}, source = FakeLinks(info),
                initialExpiry = LinkExpiry.Choice.Custom("10", LinkExpiry.Unit.DAYS),
            )
        }
    }

    /** 导出：CSV、包括子文件夹，结果被截断。 */
    private fun exportTruncated() {
        val (w, we) = cosWarnings()
        val info = PublicLinkInfo(false, "bucket_acl", cosDomains(), 0, w, we)
        val f = File(context.cacheDir, "${if (zh) "素材" else "assets"}-links.csv")
        shots("export_truncated") {
            ExportLinksDialog(
                entry("/${if (zh) "腾讯云账号" else "TencentCloud"}/$bucket/${if (zh) "素材" else "assets"}", dir = true), MemoryStore(), onDismiss = {},
                source = FakeLinks(info), initialResult = ExportedLinks(f, "text/csv", 100000, true),
            )
        }
    }

    /** 导出：打开时（公共读，默认不带签名）。 */
    private fun exportOptions() {
        val info = PublicLinkInfo(true, "bucket_policy", cosDomains(), 0, emptyList(), emptyList())
        shots("export_options") {
            ExportLinksDialog(entry("/COS/site", dir = true), MemoryStore(), onDismiss = {}, source = FakeLinks(info))
        }
    }

    private inner class FakeShares : MySharesSource {
        override suspend fun list(): MySharesResult {
            val b = if (zh) "百度网盘" else "Baidu"
            val a = if (zh) "阿里云盘" else "AliDrive"
            return MySharesResult(
                listOf(
                    MyShare("1", "https://pan.baidu.com/s/1AbCdEfGh", "x7k2", listOf("/${if (zh) "季度报告" else "Quarterly report"}.pdf"),
                        Instant.parse("2026-12-21T06:00:00Z"), Instant.parse("2026-12-14T02:10:00Z"), b),
                    MyShare("2", "https://pan.baidu.com/s/1ZyXwVu", "m3q9", listOf("/${if (zh) "照片" else "Photos"}/IMG_0001.jpg", "/${if (zh) "照片" else "Photos"}/IMG_0002.jpg", "/${if (zh) "照片" else "Photos"}/IMG_0003.jpg"),
                        null, Instant.parse("2026-11-30T09:00:00Z"), b),
                    MyShare("3", "https://www.alipan.com/s/8FkPq2W", "", listOf("/${if (zh) "发布会" else "Keynote"}.pptx"),
                        Instant.parse("2026-12-10T00:00:00Z"), Instant.parse("2026-12-03T01:00:00Z"), a),
                ),
                listOf(ShareListError(if (zh) "夸克网盘" else "Quark", "auth_expired", if (zh) "登录已过期，请重新登录" else "Sign-in expired. Sign in again.")),
            )
        }

        override suspend fun cancel(s: MyShare) {}
    }

    private fun myShares() = shots("my_shares") { MySharesScreen(source = FakeShares(), now = now) }

    /** 平板：侧栏「活动」分组里的「我的分享」（选中）+ 列表。 */
    private fun tabletShares() {
        val isZh = zh
        shots("tablet_my_shares") {
            val scope = rememberCoroutineScope()
            val w = remember { Workspace(scope, FakeSource(isZh), MemoryStore()) { Appearance() }.also { it.loadStorages() } }
            MainLayout(w, permanentSidebar = true, initialDest = Dest.SHARES, mySharesSource = FakeShares())
        }
    }

    @Test @Config(qualifiers = TALL_ZH)
    fun publicZh() = publicFile()
    @Test @Config(qualifiers = TALL_EN)
    fun publicEn() = publicFile()

    @Test @Config(qualifiers = TALL_ZH)
    fun privateZh() = privateSigned()
    @Test @Config(qualifiers = TALL_EN)
    fun privateEn() = privateSigned()

    @Test @Config(qualifiers = TALL_ZH)
    fun privateUnsignedZh() = privateUnsigned()
    @Test @Config(qualifiers = TALL_EN)
    fun privateUnsignedEn() = privateUnsigned()

    @Test fun unknownCustomZh() = unknownCustom()
    @Test @Config(qualifiers = PHONE_EN)
    fun unknownCustomEn() = unknownCustom()

    @Test fun exportTruncatedZh() = exportTruncated()
    @Test @Config(qualifiers = PHONE_EN)
    fun exportTruncatedEn() = exportTruncated()

    @Test fun exportOptionsZh() = exportOptions()

    @Test fun mySharesZh() = myShares()
    @Test @Config(qualifiers = PHONE_EN)
    fun mySharesEn() = myShares()

    @Test @Config(qualifiers = TABLET_ZH)
    fun tabletSharesZh() = tabletShares()
    @Test @Config(qualifiers = TABLET_EN)
    fun tabletSharesEn() = tabletShares()
}
