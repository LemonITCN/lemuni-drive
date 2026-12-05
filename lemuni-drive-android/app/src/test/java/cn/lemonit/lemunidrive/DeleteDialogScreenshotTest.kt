package cn.lemonit.lemunidrive

import android.content.Context
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.material3.Surface
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshots.Snapshot
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.test.core.app.ApplicationProvider
import androidx.test.ext.junit.runners.AndroidJUnit4
import cn.lemonit.lemunidrive.core.DeleteInfo
import cn.lemonit.lemunidrive.core.DeleteInfoItem
import cn.lemonit.lemunidrive.logic.Appearance
import cn.lemonit.lemunidrive.logic.ThemeMode
import cn.lemonit.lemunidrive.ui.files.DeleteConfirmDialog
import cn.lemonit.lemunidrive.ui.theme.Lemuni
import cn.lemonit.lemunidrive.ui.theme.LemuniTheme
import com.github.takahirom.roborazzi.ExperimentalRoborazziApi
import com.github.takahirom.roborazzi.captureScreenRoboImage
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

private const val PHONE_ZH = "zh-rCN-w400dp-h860dp-port-xhdpi"
private const val PHONE_EN = "en-rUS-w400dp-h860dp-port-xhdpi"

/**
 * 删除确认框截图（docs/spec.md §8.3）：网盘自带回收站、模拟回收站（说明展开）、多存储混合、回收站关闭、delete-info 失败。
 * 运行：../scripts/heavy.sh ./gradlew --max-workers=4 :app:testDebugUnitTest --tests '*DeleteDialogScreenshotTest*'
 * 产物：app/build/outputs/roborazzi/delete_<状态>_<zh|en>_<light|dark>.png
 */
@OptIn(ExperimentalRoborazziApi::class)
@RunWith(AndroidJUnit4::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [35], qualifiers = PHONE_ZH, application = android.app.Application::class)
class DeleteDialogScreenshotTest {
    @get:Rule
    val compose = createComposeRule()

    private val context: Context get() = ApplicationProvider.getApplicationContext()
    private val zh: Boolean get() = context.resources.configuration.locales[0].language == "zh"

    private fun file(name: String, dark: Boolean) = "build/outputs/roborazzi/delete_${name}_${if (zh) "zh" else "en"}_${if (dark) "dark" else "light"}.png"

    private fun item(path: String, mode: String) = DeleteInfoItem(path, mode, 30, true)

    /** 一次 setContent 里依次渲染浅色、深色两张。 */
    private fun shots(name: String, paths: List<String>, info: DeleteInfo?, expanded: Boolean = false) {
        var darkState by mutableStateOf(false)
        compose.setContent {
            key(darkState) {
                val a = Appearance().copy(theme = if (darkState) ThemeMode.DARK else ThemeMode.LIGHT)
                LemuniTheme(a) {
                    Surface(Modifier.fillMaxSize(), color = Lemuni.colors.win) {
                        DeleteConfirmDialog(paths, info, onDismiss = {}, onDelete = {}, explainExpanded = expanded)
                    }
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

    private val one get() = listOf(if (zh) "/百度网盘/季度报告.pdf" else "/Baidu/Quarterly report.pdf")

    private fun native() = shots("native", one, DeleteInfo("native", 30, true, one.map { item(it, "native") }))

    private fun emulated() {
        val p = listOf("/OSS/backup/2026-11.tar.gz")
        shots("emulated", p, DeleteInfo("emulated", 30, true, p.map { item(it, "emulated") }), expanded = true)
    }

    private fun mixed() {
        val p = listOf(
            "/OSS/a.txt", "/NAS/b.txt", "/S3/c.txt", "/COS/d.txt", if (zh) "/百度网盘/e.txt" else "/Baidu/e.txt",
        )
        val items = p.map { item(it, if (it.contains("e.txt")) "native" else "emulated") }
        shots("mixed", p, DeleteInfo("mixed", 30, true, items), expanded = true)
    }

    private fun off() = shots("off", listOf("/NAS/a.txt", "/NAS/b.txt"), DeleteInfo("off", 0, true, emptyList()))

    private fun failed() = shots("failed", one, null)

    @Test fun nativeZh() = native()
    @Test @Config(qualifiers = PHONE_EN)
    fun nativeEn() = native()

    @Test fun emulatedZh() = emulated()
    @Test @Config(qualifiers = PHONE_EN)
    fun emulatedEn() = emulated()

    @Test fun mixedZh() = mixed()
    @Test @Config(qualifiers = PHONE_EN)
    fun mixedEn() = mixed()

    @Test fun offZh() = off()
    @Test @Config(qualifiers = PHONE_EN)
    fun offEn() = off()

    @Test fun failedZh() = failed()
    @Test @Config(qualifiers = PHONE_EN)
    fun failedEn() = failed()
}
