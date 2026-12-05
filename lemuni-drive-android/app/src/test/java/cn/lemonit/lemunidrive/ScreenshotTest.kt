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
import androidx.compose.ui.test.onRoot
import androidx.test.core.app.ApplicationProvider
import androidx.test.ext.junit.runners.AndroidJUnit4
import cn.lemonit.lemunidrive.logic.AccentChoice
import cn.lemonit.lemunidrive.logic.AppClip
import cn.lemonit.lemunidrive.logic.Appearance
import cn.lemonit.lemunidrive.logic.MemoryStore
import cn.lemonit.lemunidrive.logic.ThemeMode
import cn.lemonit.lemunidrive.logic.UiDensity
import cn.lemonit.lemunidrive.logic.ViewMode
import cn.lemonit.lemunidrive.ui.MainLayout
import cn.lemonit.lemunidrive.ui.files.LoadPhase
import cn.lemonit.lemunidrive.ui.files.Workspace
import cn.lemonit.lemunidrive.ui.settings.AppearanceContent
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
private const val TABLET_EN = "en-rUS-w1280dp-h800dp-land-mdpi"
private const val FOLD_ZH = "zh-rCN-w841dp-h673dp-land-mdpi"
private const val FOLD_PORT_EN = "en-rUS-w673dp-h841dp-port-mdpi"

/**
 * 界面自测页（docs/design.md）：JVM 上用 Robolectric 离屏渲染 Compose，Roborazzi 存 PNG，只生成不比对。
 * 运行：../scripts/heavy.sh ./gradlew --max-workers=4 :app:testDebugUnitTest --tests '*ScreenshotTest*'
 * 产物：app/build/outputs/roborazzi/<页面>_<zh|en>_<light|dark>.png
 */
@RunWith(AndroidJUnit4::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [35], qualifiers = PHONE_ZH, application = android.app.Application::class)
class ScreenshotTest {
    @get:Rule
    val compose = createComposeRule()

    private val context: Context get() = ApplicationProvider.getApplicationContext()
    private val zh: Boolean get() = context.resources.configuration.locales[0].language == "zh"

    private fun file(name: String, dark: Boolean) = "build/outputs/roborazzi/${name}_${if (zh) "zh" else "en"}_${if (dark) "dark" else "light"}.png"

    /**
     * 渲染一屏（每个测试只能 setContent 一次，所以深浅色在同一次里切换）：[setup] 在工作区读完存储后调整状态
     * （打开目录、选择、分屏、设置骨架等）。
     */
    private fun shots(
        name: String,
        darks: List<Boolean>,
        appearance: Appearance = Appearance(),
        permanent: Boolean = false,
        setup: (Workspace) -> Unit = {},
        emptySource: Boolean = false,
        drawerOpen: Boolean = false,
        content: (@Composable (Appearance) -> Unit)? = null,
    ) {
        var darkState by mutableStateOf(darks[0])
        val holder = arrayOfNulls<Workspace>(1)
        val isZh = zh
        compose.mainClock.autoAdvance = false
        compose.setContent {
            val dark = darkState
            key(dark) {
                val a = appearance.copy(theme = if (dark) ThemeMode.DARK else ThemeMode.LIGHT)
                val scope = rememberCoroutineScope()
                val w = remember { Workspace(scope, FakeSource(isZh, emptySource), MemoryStore()) { a }.also { it.loadStorages() } }
                holder[0] = w
                LemuniTheme(a) {
                    Surface(Modifier.fillMaxSize(), color = Lemuni.colors.win) {
                        if (content != null) content(a) else MainLayout(w, permanentSidebar = permanent, drawerOpen = drawerOpen)
                    }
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
            setup(holder[0]!!)
            Snapshot.sendApplyNotifications()
            compose.mainClock.advanceTimeBy(600)
            compose.waitForIdle()
            compose.onRoot().captureRoboImage(file(name, d))
        }
    }

    private fun shot(
        name: String,
        dark: Boolean,
        appearance: Appearance = Appearance(),
        permanent: Boolean = false,
        setup: (Workspace) -> Unit = {},
        emptySource: Boolean = false,
        drawerOpen: Boolean = false,
        content: (@Composable (Appearance) -> Unit)? = null,
    ) = shots(name, listOf(dark), appearance, permanent, setup, emptySource, drawerOpen, content)

    private fun both(name: String, appearance: Appearance = Appearance(), permanent: Boolean = false, drawerOpen: Boolean = false, setup: (Workspace) -> Unit = {}) =
        shots(name, listOf(false, true), appearance, permanent, setup, drawerOpen = drawerOpen)

    // ---------------- 手机 ----------------

    @Test fun phoneCards() = both("phone_cards")

    @Test @Config(qualifiers = PHONE_EN)
    fun phoneCardsEn() = both("phone_cards")

    @Test fun phoneCardsLarge() = shot("phone_cards_large", false, Appearance(defaultCardSize = 200))

    @Test fun phoneCardsSmallCompact() = shot("phone_cards_small_compact", true, Appearance(defaultCardSize = 96, density = UiDensity.COMPACT))

    @Test fun phoneList() = both("phone_list", Appearance(defaultView = ViewMode.LIST))

    @Test @Config(qualifiers = PHONE_EN)
    fun phoneListEn() = both("phone_list", Appearance(defaultView = ViewMode.LIST))

    @Test fun phoneSkeletonCards() = both("phone_skeleton_cards", setup = { w -> w.pane.setForTest(emptyList(), LoadPhase.SKELETON) })

    @Test fun phoneSkeletonRowsSlow() = both("phone_skeleton_rows_slow", Appearance(defaultView = ViewMode.LIST), setup = { w ->
        w.pane.setForTest(emptyList(), LoadPhase.SKELETON, slow = true)
    })

    @Test @Config(qualifiers = PHONE_EN)
    fun phoneSkeletonEn() = shot("phone_skeleton_rows_slow", false, Appearance(defaultView = ViewMode.LIST), setup = { w ->
        w.pane.setForTest(emptyList(), LoadPhase.SKELETON, slow = true)
    })

    @Test fun phoneRefreshingCached() = shot("phone_refreshing", false, setup = { w -> w.pane.setForTest(w.pane.raw, LoadPhase.REFRESHING) })

    @Test fun phoneFailure() = both("phone_failure", setup = { w -> w.pane.setForTest(emptyList(), error = if (zh) "连接 NAS 超时（10.0.0.8:445）" else "Timed out connecting to NAS (10.0.0.8:445)") })

    @Test fun phoneEmpty() = both("phone_empty", setup = { w -> w.openStorage(w.storages[1].name) })

    @Test fun phoneSelection() = both("phone_selection", setup = { w ->
        w.pane.items.filter { !it.isDir }.take(3).forEach { w.pane.toggle(it) }
    })

    @Test fun phoneClipboard() = both("phone_clipboard", Appearance(defaultView = ViewMode.LIST), setup = { w ->
        w.clip = AppClip(w.pane.items.filter { !it.isDir }.take(2).map { it.path }, cut = false)
        w.openStorage("NAS")
    })

    @Test fun phoneBucketsCards() = both("phone_buckets_cards", setup = { w -> w.openStorage(w.storages[3].name) })

    @Test fun phoneBucketsList() = both("phone_buckets_list", Appearance(defaultView = ViewMode.LIST), setup = { w -> w.openStorage(w.storages[3].name) })

    @Test fun phoneNoStorage() = shot("phone_no_storage", false, emptySource = true)

    @Test fun phoneDrawer() = both("phone_drawer", drawerOpen = true)

    @Test fun appearancePage() = appearanceShots()

    @Test @Config(qualifiers = PHONE_EN)
    fun appearancePageEn() = appearanceShots()

    private fun appearanceShots() =
        shots("appearance", listOf(false, true), content = { a -> AppearanceContent(a, null) {} })

    @Test fun appearanceIndigoCompact() {
        val a = Appearance(accent = AccentChoice.INDIGO, density = UiDensity.COMPACT, defaultCardSize = 120)
        shot("appearance_indigo_compact", false, a, content = { x -> AppearanceContent(x, null) {} })
    }

    // ---------------- 平板横屏：常驻侧栏 + 分屏 ----------------

    @Test @Config(qualifiers = TABLET_ZH)
    fun tabletCards() = both("tablet_cards", permanent = true)

    @Test @Config(qualifiers = TABLET_ZH)
    fun tabletSplit() = both("tablet_split", permanent = true, setup = { w ->
        w.pane.setMode(ViewMode.CARD)
        w.toggleSplit()
        w.panes[1].open("/NAS")
        w.panes[1].setMode(ViewMode.LIST)
        w.openStorage(w.storages[3].name, 1)
    })

    @Test @Config(qualifiers = TABLET_EN)
    fun tabletSplitEn() = both("tablet_split", permanent = true, setup = { w ->
        w.toggleSplit()
        w.panes[1].setMode(ViewMode.LIST)
    })

    @Test @Config(qualifiers = TABLET_ZH)
    fun tabletListSkeletonSplit() = shot("tablet_split_loading", false, permanent = true, setup = { w ->
        w.toggleSplit()
        w.panes[0].setMode(ViewMode.LIST)
        w.panes[1].setForTest(emptyList(), LoadPhase.SKELETON)
    })

    @Test @Config(qualifiers = TABLET_ZH)
    fun tabletOcean() = shot("tablet_ocean_list", true, Appearance(accent = AccentChoice.OCEAN, defaultView = ViewMode.LIST), permanent = true)

    @Test @Config(qualifiers = FOLD_ZH)
    fun foldableSplit() = both("fold_split", permanent = true, setup = { w ->
        w.toggleSplit()
        w.panes[1].setMode(ViewMode.LIST)
    })

    @Test @Config(qualifiers = FOLD_PORT_EN)
    fun foldablePortraitSplit() = shot("fold_port_split", true, permanent = true, setup = { w ->
        w.toggleSplit()
        w.panes[1].open("/NAS")
    })
}
