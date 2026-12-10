package cn.lemonit.lemunidrive.transfer

import android.annotation.SuppressLint
import android.content.Context
import cn.lemonit.lemunidrive.core.Kernel
import cn.lemonit.lemunidrive.core.KernelState
import cn.lemonit.lemunidrive.core.Task
import cn.lemonit.lemunidrive.core.bool
import cn.lemonit.lemunidrive.core.get
import cn.lemonit.lemunidrive.core.long
import cn.lemonit.lemunidrive.core.server
import cn.lemonit.lemunidrive.core.str
import cn.lemonit.lemunidrive.core.tasks
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.filterIsInstance
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch

/**
 * 内核的传输任务（跨存储复制 / 移动、目录操作，docs/spec.md §8.2）与 Web 端的运行状态，
 * 由事件流（task.progress / task.done / server.status）驱动，供传输页与前台服务通知使用。
 */
@SuppressLint("StaticFieldLeak")
object TasksRepo {
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private lateinit var app: Context

    private val _tasks = MutableStateFlow<List<Task>>(emptyList())
    val tasks: StateFlow<List<Task>> = _tasks

    private val _serverRunning = MutableStateFlow(false)
    val serverRunning: StateFlow<Boolean> = _serverRunning

    fun init(context: Context) {
        app = context.applicationContext
        scope.launch {
            Kernel.state.filterIsInstance<KernelState.Running>().first()
            refresh()
            runCatching { _serverRunning.value = Kernel.api.server().running }
            if (_serverRunning.value) TransferService.ensureRunning(app)
        }
        scope.launch {
            Kernel.events.collect { ev ->
                when (ev.type) {
                    "task.progress" -> {
                        val id = ev.data["id"].str
                        val known = _tasks.value.any { it.id == id }
                        if (!known) refresh() else _tasks.update { list ->
                            list.map {
                                if (it.id != id) it else it.copy(
                                    state = ev.data["state"].str.ifEmpty { it.state },
                                    filesTotal = ev.data["files_total"].long, filesDone = ev.data["files_done"].long,
                                    filesFailed = ev.data["files_failed"].long, bytesTotal = ev.data["bytes_total"].long,
                                    bytesDone = ev.data["bytes_done"].long, speed = ev.data["speed"].long,
                                )
                            }
                        }
                        TransferService.ensureRunning(app)
                    }
                    "task.done" -> refresh()
                    "server.status" -> {
                        _serverRunning.value = ev.data["running"].bool
                        if (_serverRunning.value) TransferService.ensureRunning(app)
                    }
                }
            }
        }
    }

    suspend fun refresh() {
        runCatching { Kernel.api.tasks() }.onSuccess { _tasks.value = it }
    }

    /** 有进行中的任务时每 3 秒刷新一次（事件丢失时兜底）。 */
    fun pollWhileActive() {
        scope.launch {
            while (_tasks.value.any { it.active }) {
                delay(3000)
                refresh()
            }
        }
    }

    fun setServerRunning(running: Boolean) {
        _serverRunning.value = running
        if (running) TransferService.ensureRunning(app)
    }

    fun activeCount() = _tasks.value.count { it.active }
}
