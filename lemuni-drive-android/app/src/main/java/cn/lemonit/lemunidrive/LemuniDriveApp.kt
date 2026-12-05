package cn.lemonit.lemunidrive

import android.app.Application
import cn.lemonit.lemunidrive.core.Kernel
import cn.lemonit.lemunidrive.core.get
import cn.lemonit.lemunidrive.core.str
import cn.lemonit.lemunidrive.provider.LemuniDocumentsProvider
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.launch
import cn.lemonit.lemunidrive.transfer.TasksRepo
import cn.lemonit.lemunidrive.transfer.TransferManager
import cn.lemonit.lemunidrive.transfer.TransferService

/** 进程启动时在后台拉起内核（docs/spec.md §3「手机端」），并初始化传输队列与任务状态。 */
class LemuniDriveApp : Application() {
    override fun onCreate() {
        super.onCreate()
        cn.lemonit.lemunidrive.ui.theme.AppearanceStore.init(this)
        TransferService.ensureChannel(this)
        TransferManager.init(this)
        TasksRepo.init(this)
        Kernel.startAsync(this)
        // 内核里目录有变化时通知系统文件选择器刷新（DocumentsProvider）
        scope.launch {
            Kernel.events.collect { ev ->
                if (ev.type == "fs.changed") LemuniDocumentsProvider.notifyDirChanged(this@LemuniDriveApp, ev.data["path"].str)
            }
        }
    }

    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default)
}
