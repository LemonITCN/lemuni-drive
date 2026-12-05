package cn.lemonit.lemunidrive

import android.content.Intent
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.material3.Surface
import androidx.compose.material3.windowsizeclass.ExperimentalMaterial3WindowSizeClassApi
import androidx.compose.material3.windowsizeclass.calculateWindowSizeClass
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import cn.lemonit.lemunidrive.transfer.TransferManager
import cn.lemonit.lemunidrive.transfer.TransferService
import cn.lemonit.lemunidrive.transfer.TasksRepo
import cn.lemonit.lemunidrive.ui.Dest
import cn.lemonit.lemunidrive.ui.files.ShareInbox
import cn.lemonit.lemunidrive.ui.shares.ShareLinkInbox
import cn.lemonit.lemunidrive.ui.LemuniApp
import cn.lemonit.lemunidrive.ui.theme.LemuniTheme

class MainActivity : ComponentActivity() {
    private var openRequest by mutableStateOf<Dest?>(null)

    @OptIn(ExperimentalMaterial3WindowSizeClassApi::class)
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        handle(intent)
        setContent {
            LemuniTheme {
                Surface(Modifier.fillMaxSize(), color = cn.lemonit.lemunidrive.ui.theme.Lemuni.colors.win) {
                    LemuniApp(calculateWindowSizeClass(this), openRequest) { openRequest = null }
                }
            }
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        handle(intent)
    }

    override fun onResume() {
        super.onResume()
        // 回到前台时补启动前台服务（后台时系统不允许启动）
        if (TransferManager.activeCount() > 0 || TasksRepo.activeCount() > 0 || TasksRepo.serverRunning.value) TransferService.ensureRunning(this)
    }

    private fun handle(i: Intent?) {
        if (i?.getStringExtra(EXTRA_OPEN) == OPEN_TRANSFERS) openRequest = Dest.TRANSFERS
        // 从其他应用分享进来的文件：回到文件页，底部出现「上传到这里」
        if (ShareInbox.accept(i)) openRequest = Dest.FILES
        // 分享进来的文字（不带文件）：含网盘分享链接时直接打开「打开分享链接」页（主界面识别后决定）
        else ShareLinkInbox.accept(i)
    }

    companion object {
        const val EXTRA_OPEN = "open"
        const val OPEN_TRANSFERS = "transfers"
    }
}
