package cn.lemonit.lemunidrive.transfer

import android.annotation.SuppressLint
import android.content.Context
import android.net.Uri
import android.provider.OpenableColumns
import cn.lemonit.lemunidrive.core.ApiException
import cn.lemonit.lemunidrive.core.Entry
import cn.lemonit.lemunidrive.core.Kernel
import cn.lemonit.lemunidrive.logic.FileKinds
import cn.lemonit.lemunidrive.logic.Paths
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import java.util.UUID
import java.util.concurrent.ConcurrentHashMap

enum class TransferKind { UPLOAD, DOWNLOAD }
enum class TransferState { QUEUED, RUNNING, DONE, FAILED, CANCELED }

/** App 自己做的上传 / 下载（本机文件 ⇄ 存储）。跨存储复制移动是内核的传输任务，见 [TasksRepo]。 */
data class LocalTransfer(
    val id: String,
    val kind: TransferKind,
    val name: String,
    /** 统一命名空间路径：上传为目标，下载为来源。 */
    val remotePath: String,
    val total: Long,
    val done: Long = 0,
    val state: TransferState = TransferState.QUEUED,
    val error: String = "",
    val speed: Long = 0,
    /** 下载完成后的本机地址（可交给其他 App 打开）。 */
    val localUri: Uri? = null,
) {
    val active get() = state == TransferState.QUEUED || state == TransferState.RUNNING
}

/**
 * 本机传输队列：同时最多 2 个。运行期间由 [TransferService] 以前台服务保活并在通知里显示进度。
 * 上传来源是系统文件选择器给的 content:// 地址；下载落到系统「下载 / LemuniDrive」。
 */
@SuppressLint("StaticFieldLeak")
object TransferManager {
    @OptIn(ExperimentalCoroutinesApi::class)
    private val io = Dispatchers.IO.limitedParallelism(2)
    private val scope = CoroutineScope(SupervisorJob() + io)
    private val jobs = ConcurrentHashMap<String, Job>()
    private val sources = ConcurrentHashMap<String, () -> Unit>()
    private lateinit var app: Context

    private val _items = MutableStateFlow<List<LocalTransfer>>(emptyList())
    val items: StateFlow<List<LocalTransfer>> = _items

    fun init(context: Context) {
        app = context.applicationContext
    }

    private fun put(t: LocalTransfer) = _items.update { list -> listOf(t) + list }
    private fun edit(id: String, f: (LocalTransfer) -> LocalTransfer) = _items.update { list -> list.map { if (it.id == id) f(it) else it } }
    private fun get(id: String) = _items.value.firstOrNull { it.id == id }

    /** 上传系统文件选择器选中的文件到目录 dir；同名时自动改名（加 (1)）。 */
    fun enqueueUploads(uris: List<Uri>, dir: String) {
        for (u in uris) {
            val (name, size) = describe(u)
            val t = LocalTransfer(UUID.randomUUID().toString(), TransferKind.UPLOAD, name, Paths.join(dir, name), size)
            put(t)
            sources[t.id] = { startUpload(t.id, u) }
            startUpload(t.id, u)
        }
        TransferService.ensureRunning(app)
    }

    fun enqueueDownloads(entries: List<Entry>) {
        for (e in entries.filter { !it.isDir }) {
            val t = LocalTransfer(UUID.randomUUID().toString(), TransferKind.DOWNLOAD, e.name, e.path, e.size)
            put(t)
            sources[t.id] = { startDownload(t.id, e) }
            startDownload(t.id, e)
        }
        TransferService.ensureRunning(app)
    }

    fun cancel(id: String) {
        jobs.remove(id)?.cancel()
        edit(id) { if (it.active) it.copy(state = TransferState.CANCELED, speed = 0) else it }
    }

    fun retry(id: String) {
        val t = get(id) ?: return
        if (t.active) return
        edit(id) { it.copy(state = TransferState.QUEUED, done = 0, error = "", speed = 0) }
        sources[id]?.invoke()
        TransferService.ensureRunning(app)
    }

    fun clearFinished() {
        _items.update { list -> list.filter { it.active } }
        sources.keys.retainAll(_items.value.map { it.id }.toSet())
    }

    fun activeCount() = _items.value.count { it.active }

    private fun describe(u: Uri): Pair<String, Long> {
        var name = u.lastPathSegment?.substringAfterLast('/') ?: "file"
        var size = -1L
        runCatching {
            app.contentResolver.query(u, arrayOf(OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE), null, null, null)?.use { c ->
                if (c.moveToFirst()) {
                    c.getString(0)?.takeIf { it.isNotBlank() }?.let { name = it }
                    if (!c.isNull(1)) size = c.getLong(1)
                }
            }
        }
        return name.replace('/', '_') to size
    }

    /** 每秒刷新一次速度（字节 / 秒）。 */
    private class Meter {
        private var lastT = System.nanoTime()
        private var lastB = 0L
        var speed = 0L
        fun tick(b: Long): Boolean {
            val now = System.nanoTime()
            val dt = now - lastT
            if (dt < 500_000_000L) return false
            speed = ((b - lastB) * 1_000_000_000L / dt).coerceAtLeast(0)
            lastT = now
            lastB = b
            return true
        }
    }

    private fun startUpload(id: String, uri: Uri) {
        jobs[id] = scope.launch {
            val t = get(id) ?: return@launch
            edit(id) { it.copy(state = TransferState.RUNNING) }
            val m = Meter()
            try {
                Kernel.ensureStarted(app)
                val entry = Streams.uploadWithRetry(
                    Kernel.api, t.remotePath, t.total,
                    open = { app.contentResolver.openInputStream(uri) ?: error("无法读取所选文件") },
                    conflict = "rename",
                    canceled = { get(id)?.state != TransferState.RUNNING },
                    progress = { b -> if (m.tick(b)) edit(id) { it.copy(done = b, speed = m.speed) } },
                )
                edit(id) { it.copy(state = TransferState.DONE, done = maxOf(it.total, entry.size), name = entry.name.ifEmpty { it.name }, speed = 0) }
            } catch (e: Throwable) {
                fail(id, e)
            } finally {
                jobs.remove(id)
            }
        }
    }

    private fun startDownload(id: String, e: Entry) {
        jobs[id] = scope.launch {
            edit(id) { it.copy(state = TransferState.RUNNING) }
            val m = Meter()
            var target: DownloadTarget? = null
            try {
                Kernel.ensureStarted(app)
                val tg = DownloadTarget.create(app, e.name, FileKinds.mime(e.name, e.mime)).also { target = it }
                tg.open().use { out ->
                    Streams.download(
                        Kernel.api, e.path, out,
                        canceled = { get(id)?.state != TransferState.RUNNING },
                        progress = { b -> if (m.tick(b)) edit(id) { it.copy(done = b, speed = m.speed) } },
                    )
                }
                tg.commit()
                edit(id) { it.copy(state = TransferState.DONE, done = it.total, speed = 0, localUri = tg.uri) }
            } catch (ex: Throwable) {
                target?.discard()
                fail(id, ex)
            } finally {
                jobs.remove(id)
            }
        }
    }

    private fun fail(id: String, e: Throwable) {
        edit(id) {
            when {
                it.state == TransferState.CANCELED || e is Streams.Canceled || e is kotlinx.coroutines.CancellationException ->
                    it.copy(state = TransferState.CANCELED, speed = 0)
                else -> it.copy(state = TransferState.FAILED, error = (e as? ApiException)?.message ?: e.message ?: e.javaClass.simpleName, speed = 0)
            }
        }
    }
}
