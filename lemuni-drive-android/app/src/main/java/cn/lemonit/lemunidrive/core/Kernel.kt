package cn.lemonit.lemunidrive.core

import android.content.Context
import android.util.Log
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.launch
import kotlinx.serialization.json.JsonElement
import java.io.File
import java.util.TimeZone

/** 事件流里的一条事件（docs/spec.md §15.3）。 */
data class CoreEvent(val type: String, val data: JsonElement?)

sealed interface KernelState {
    data object Starting : KernelState
    data class Running(val version: String) : KernelState
    data class Failed(val message: String) : KernelState
}

/**
 * App 进程里唯一的内核实例（docs/spec.md §3「手机端」）：Application 启动时在后台拉起，
 * 界面、传输服务、DocumentsProvider 都经 [api] 调用同一套 /api/v1。
 */
object Kernel {
    private const val TAG = "LemuniDrive"
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private val lock = Any()

    private val _state = MutableStateFlow<KernelState>(KernelState.Starting)
    val state: StateFlow<KernelState> = _state

    private val _events = MutableSharedFlow<CoreEvent>(extraBufferCapacity = 256)
    val events: SharedFlow<CoreEvent> = _events

    val api = Api(GoCore)

    lateinit var dataDir: File
        private set

    /** 异步启动（Application.onCreate）。 */
    fun startAsync(context: Context) {
        scope.launch { runCatching { ensureStarted(context) } }
    }

    /** 同步确保内核在运行（DocumentsProvider、服务里用）。失败时抛出。 */
    fun ensureStarted(context: Context) {
        synchronized(lock) {
            if (GoCore.isRunning()) {
                if (_state.value !is KernelState.Running) _state.value = KernelState.Running(GoCore.version())
                return
            }
            val app = context.applicationContext
            dataDir = File(app.filesDir, "lemuni-drive").apply { mkdirs() }
            _state.value = KernelState.Starting
            try {
                val masterKey = KeyVault.masterKey(app, dataDir)
                val opts = jsonOf(
                    "log_level" to "info",
                    "timezone" to TimeZone.getDefault().id,
                    "master_key" to masterKey,
                    "temp_dir" to File(app.cacheDir, "core-tmp").apply { mkdirs() }.absolutePath,
                )
                GoCore.start(dataDir.absolutePath, opts.toString())
                _state.value = KernelState.Running(GoCore.version())
                startEventPump()
            } catch (e: Exception) {
                // 不把异常里可能带的配置写进日志，只记类型
                Log.e(TAG, "内核启动失败：${e.javaClass.simpleName}")
                _state.value = KernelState.Failed(e.message ?: e.javaClass.simpleName)
                throw e
            }
        }
    }

    fun retry(context: Context) {
        _state.value = KernelState.Starting
        startAsync(context)
    }

    private var pump: Thread? = null

    /** 一条长期的事件订阅，转成 SharedFlow；内核停止时结束，重启后重新订阅。 */
    private fun startEventPump() {
        if (pump?.isAlive == true) return
        pump = Thread({
            while (GoCore.isRunning()) {
                val sub = try {
                    GoCore.subscribeEvents("")
                } catch (_: Exception) {
                    Thread.sleep(2000)
                    continue
                }
                try {
                    while (true) {
                        val line = sub.next()
                        if (line.isEmpty()) break
                        val j = parseJsonOrNull(line) ?: continue
                        _events.tryEmit(CoreEvent(j["event"].str, j["data"]))
                    }
                } catch (_: Exception) {
                } finally {
                    sub.close()
                }
                Thread.sleep(1000)
            }
        }, "lemuni-events").apply { isDaemon = true; start() }
    }
}
