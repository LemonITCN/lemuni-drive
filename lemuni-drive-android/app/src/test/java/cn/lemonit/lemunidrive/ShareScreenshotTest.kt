package cn.lemonit.lemunidrive

import android.content.Context
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Surface
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshots.Snapshot
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.unit.dp
import androidx.test.core.app.ApplicationProvider
import androidx.test.ext.junit.runners.AndroidJUnit4
import cn.lemonit.lemunidrive.core.ApiException
import cn.lemonit.lemunidrive.core.Entry
import cn.lemonit.lemunidrive.core.ShareLink
import cn.lemonit.lemunidrive.logic.Appearance
import cn.lemonit.lemunidrive.logic.MemoryStore
import cn.lemonit.lemunidrive.logic.ThemeMode
import cn.lemonit.lemunidrive.ui.shares.ShareBrowser
import cn.lemonit.lemunidrive.ui.shares.ShareSavePage
import cn.lemonit.lemunidrive.ui.theme.Lemuni
import cn.lemonit.lemunidrive.ui.theme.LemuniTheme
import com.github.takahirom.roborazzi.captureRoboImage
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

private const val PHONE_ZH = "zh-rCN-w400dp-h860dp-port-xhdpi"
private const val PHONE_EN = "en-rUS-w400dp-h860dp-port-xhdpi"
private const val TABLET_ZH = "zh-rCN-w1280dp-h800dp-land-mdpi"
/** 加高的手机：一屏看到树下面的目标区域。 */
private const val TALL_ZH = "zh-rCN-w400dp-h1400dp-port-xhdpi"
private const val TALL_EN = "en-rUS-w400dp-h1400dp-port-xhdpi"

/**
 * 「打开分享链接」页的截图自测（Robolectric + Roborazzi 离屏渲染，只生成不比对）。
 * 产物：app/build/outputs/roborazzi/share_<状态>_<zh|en>_<light|dark>.png
 */
@RunWith(AndroidJUnit4::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [35], qualifiers = PHONE_ZH, application = android.app.Application::class)
class ShareScreenshotTest {
    @get:Rule
    val compose = createComposeRule()

    private val context: Context get() = ApplicationProvider.getApplicationContext()
    private val zh: Boolean get() = context.resources.configuration.locales[0].language == "zh"

    private fun file(name: String, dark: Boolean) = "build/outputs/roborazzi/share_${name}_${if (zh) "zh" else "en"}_${if (dark) "dark" else "light"}.png"

    private fun storages(zh: Boolean) = listOf(
        Entry("/x", if (zh) "百度网盘" else "Baidu", true, 0, null, "", "", "storage", "baidu", "ok", emptyMap()),
        Entry("/x", "NAS", true, 0, null, "", "", "storage", "smb", "ok", emptyMap()),
    )

    private fun text(zh: Boolean) =
        if (zh) "链接: https://pan.baidu.com/s/1AbCdEf 提取码: x7k2 复制这段内容后打开百度网盘手机App，操作更方便哦"
        else "Link: https://pan.baidu.com/s/1AbCdEf code: x7k2"

    /**
     * 渲染一屏：[configure] 准备假数据源，[setup] 在首帧后摆状态（打开、展开、勾选……）。
     * 每个测试只能 setContent 一次，深浅色在同一次里切换。[tablet] 为 true 时按对话框的样子居中放在遮罩上。
     */
    private fun shots(
        name: String,
        darks: List<Boolean> = listOf(false, true),
        tablet: Boolean = false,
        configure: (FakeShareSource) -> Unit = {},
        setup: (ShareBrowser, FakeShareSource) -> Unit,
    ) {
        var darkState by mutableStateOf(darks[0])
        val holder = arrayOfNulls<ShareBrowser>(1)
        val src = FakeShareSource(zh).also(configure)
        val isZh = zh
        compose.mainClock.autoAdvance = false
        compose.setContent {
            val dark = darkState
            key(dark) {
                val a = Appearance(theme = if (dark) ThemeMode.DARK else ThemeMode.LIGHT)
                val scope = rememberCoroutineScope()
                val b = remember { ShareBrowser(scope, src, MemoryStore(), { storages(isZh) }, text(isZh), { "/NAS" }) }
                holder[0] = b
                LemuniTheme(a) {
                    if (tablet) {
                        Box(Modifier.fillMaxSize().padding(0.dp), contentAlignment = Alignment.Center) {
                            Surface(Modifier.fillMaxSize(), color = Lemuni.colors.bg) {}
                            Box(Modifier.fillMaxSize().padding(0.dp)) { Surface(Modifier.fillMaxSize(), color = Color.Black.copy(alpha = 0.32f)) {} }
                            Surface(
                                shape = RoundedCornerShape(16.dp), color = Lemuni.colors.win, shadowElevation = 12.dp,
                                modifier = Modifier.widthIn(max = 720.dp).padding(24.dp),
                            ) { ShareSavePage(b, {}, {}, {}) }
                        }
                    } else Surface(Modifier.fillMaxSize(), color = Lemuni.colors.win) { ShareSavePage(b, {}, {}, {}) }
                }
            }
        }
        for ((i, d) in darks.withIndex()) {
            val prev = holder[0]
            darkState = d
            Snapshot.sendApplyNotifications()
            if (i > 0) compose.mainClock.advanceTimeUntil(3000) { holder[0] !== prev }
            compose.mainClock.advanceTimeBy(300)
            compose.waitForIdle()
            setup(holder[0]!!, src)
            Snapshot.sendApplyNotifications()
            for (k in 0 until 6) {
                compose.mainClock.advanceTimeBy(200)
                compose.waitForIdle()
            }
            compose.onRoot().captureRoboImage(file(name, d))
        }
    }

    private fun openAndWait(b: ShareBrowser) {
        b.open()
        Snapshot.sendApplyNotifications()
        repeat(4) {
            compose.mainClock.advanceTimeBy(100)
            compose.waitForIdle()
        }
    }

    private fun step() {
        Snapshot.sendApplyNotifications()
        repeat(3) {
            compose.mainClock.advanceTimeBy(100)
            compose.waitForIdle()
        }
    }

    // ---------------- 各状态 ----------------

    @Test fun blank() = shots("blank", listOf(false)) { b, _ -> b.updateText("") }

    @Test fun loading() = shots("loading", configure = { it.hang = true }) { b, _ -> b.open() }

    @Test fun tree() = shots("tree") { b, src ->
        openAndWait(b)
        b.toggleExpand(b.roots.first { it.path == src.design })
        step()
    }

    @Test @Config(qualifiers = PHONE_EN)
    fun treeEn() = shots("tree") { b, src ->
        openAndWait(b)
        b.toggleExpand(b.roots.first { it.path == src.design })
        step()
    }

    /** 已选：展开目录，勾整个目录后取消其中一项（拆成兄弟项），再勾一个根文件；页面滚到底看目标与底栏。 */
    @Test @Config(qualifiers = TALL_ZH)
    fun selected() = shots("selected") { b, src ->
        openAndWait(b)
        val design = b.roots.first { it.path == src.design }
        b.toggleExpand(design)
        step()
        b.toggle(design)
        step()
        b.toggle(design.children!![1])
        step()
        b.toggle(b.roots[3])
        step()
    }

    /** 跨网盘：目标在 NAS，显示中转提示与中转存储。 */
    @Test @Config(qualifiers = TALL_ZH)
    fun crossDrive() = shots("cross") { b, _ ->
        openAndWait(b)
        b.toggle(b.roots[2])
        b.toggle(b.roots[3])
        b.setTargetForTest("/NAS/素材")
        step()
    }

    @Test @Config(qualifiers = TALL_EN)
    fun crossDriveEn() = shots("cross", listOf(true)) { b, _ ->
        openAndWait(b)
        b.selectAll(true)
        b.setTargetForTest("/NAS/Assets")
        step()
    }

    /** 跨网盘且没有同网盘的登录存储：不能转存，引导添加。 */
    @Test @Config(qualifiers = TALL_ZH)
    fun crossNoRelay() = shots("cross_no_relay", listOf(false), configure = { it.canSaveTo = emptyList() }) { b, _ ->
        openAndWait(b)
        b.selectAll(true)
        step()
    }

    @Test fun needPassword() = shots("need_password", configure = {
        it.error = ApiException(400, "share_password_required", "需要提取码")
    }) { b, _ ->
        b.updateText("https://pan.baidu.com/s/1AbCdEf")
        openAndWait(b)
    }

    @Test fun wrongPassword() = shots("wrong_password", listOf(false), configure = {
        it.error = ApiException(400, "share_password_required", "提取码错误")
    }) { b, _ -> openAndWait(b) }

    @Test fun unavailable() = shots("unavailable", configure = {
        it.error = ApiException(410, "share_unavailable", "分享已过期")
    }) { b, _ -> openAndWait(b) }

    @Test @Config(qualifiers = PHONE_EN)
    fun unavailableEn() = shots("unavailable", listOf(false), configure = {
        it.error = ApiException(410, "share_unavailable", "expired")
    }) { b, _ -> openAndWait(b) }

    @Test fun verification() = shots("verification", configure = {
        it.error = ApiException(403, "verification_required", "需要验证")
    }) { b, _ -> openAndWait(b) }

    @Test fun unsupported() = shots("unsupported", configure = {
        it.links = listOf(ShareLink("xunlei", if (zh) "迅雷云盘" else "Xunlei", false, "https://pan.xunlei.com/s/VNa", "VNa", false, ""))
    }) { b, _ ->
        b.updateText("https://pan.xunlei.com/s/VNa 提取码：ab12")
        openAndWait(b)
    }

    @Test fun noStorage() = shots("no_storage", configure = {
        it.error = ApiException(400, "not_supported", "请先添加一个已登录的百度网盘存储")
    }) { b, _ -> openAndWait(b) }

    @Test fun multipleLinks() = shots("multi", listOf(false), configure = {
        it.links = listOf(
            it.link,
            ShareLink("quark", if (zh) "夸克网盘" else "Quark", true, "https://pan.quark.cn/s/abc", "abc", false, ""),
            ShareLink("xunlei", if (zh) "迅雷云盘" else "Xunlei", false, "https://pan.xunlei.com/s/VNa", "VNa", false, ""),
        )
    }) { b, _ -> openAndWait(b) }

    @Test @Config(qualifiers = TABLET_ZH)
    fun tablet() = shots("tablet", tablet = true) { b, src ->
        openAndWait(b)
        val design = b.roots.first { it.path == src.design }
        b.toggleExpand(design)
        step()
        b.toggle(design)
        b.setTargetForTest("/NAS/素材")
        step()
    }
}
