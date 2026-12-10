package cn.lemonit.lemunidrive.transfer

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.os.Build
import android.os.IBinder
import androidx.core.app.NotificationCompat
import androidx.core.app.ServiceCompat
import androidx.core.content.ContextCompat
import cn.lemonit.lemunidrive.MainActivity
import cn.lemonit.lemunidrive.R
import cn.lemonit.lemunidrive.logic.Format
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.conflate
import kotlinx.coroutines.launch

/**
 * 前台服务：有本机上传下载、内核传输任务进行中，或 Web 端开着时保持进程，并在通知里显示进度。
 * 都结束后自行停止。
 */
class TransferService : Service() {
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main)
    private var foregroundType = 0

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onCreate() {
        super.onCreate()
        ensureChannel(this)
        goForeground(build(Summary(0, 0, 0, 0, 0, false)))
        scope.launch {
            combine(TransferManager.items, TasksRepo.tasks, TasksRepo.serverRunning) { local, tasks, server ->
                val activeLocal = local.filter { it.active }
                val activeTasks = tasks.filter { it.active }
                Summary(
                    count = activeLocal.size + activeTasks.size,
                    done = activeLocal.sumOf { it.done } + activeTasks.sumOf { it.bytesDone },
                    total = activeLocal.sumOf { maxOf(it.total, 0) } + activeTasks.sumOf { it.bytesTotal },
                    speed = activeLocal.sumOf { it.speed } + activeTasks.sumOf { it.speed },
                    unknown = activeLocal.count { it.total < 0 },
                    server = server,
                )
            }.conflate().collect { s ->
                if (s.count == 0 && !s.server) {
                    // 稍等一下，避免连续入队时反复启停
                    delay(1500)
                    if (TransferManager.activeCount() == 0 && TasksRepo.activeCount() == 0 && !TasksRepo.serverRunning.value) {
                        ServiceCompat.stopForeground(this@TransferService, ServiceCompat.STOP_FOREGROUND_REMOVE)
                        stopSelf()
                    }
                    return@collect
                }
                goForeground(build(s))
                delay(800)
            }
        }
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int = START_NOT_STICKY

    override fun onTimeout(startId: Int, fgsType: Int) {
        // Android 15 起 dataSync 类前台服务每天最多 6 小时；到时停止（传输会在 App 回到前台时由用户重试）
        stopSelf()
    }

    override fun onDestroy() {
        scope.cancel()
        super.onDestroy()
    }

    private data class Summary(val count: Int, val done: Long, val total: Long, val speed: Long, val unknown: Int, val server: Boolean)

    private fun goForeground(n: Notification) {
        val type = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE && TasksRepo.serverRunning.value && TransferManager.activeCount() == 0 && TasksRepo.activeCount() == 0) {
            ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE
        } else if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC
        } else 0
        try {
            if (type != foregroundType) {
                ServiceCompat.startForeground(this, NOTIFICATION_ID, n, type)
                foregroundType = type
            } else {
                getSystemService(NotificationManager::class.java).notify(NOTIFICATION_ID, n)
            }
        } catch (_: Exception) {
            stopSelf()
        }
    }

    private fun build(s: Summary): Notification {
        val open = PendingIntent.getActivity(
            this, 0,
            Intent(this, MainActivity::class.java).putExtra(MainActivity.EXTRA_OPEN, MainActivity.OPEN_TRANSFERS)
                .addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
        val b = NotificationCompat.Builder(this, CHANNEL)
            .setSmallIcon(R.drawable.ic_notification)
            .setOngoing(true)
            .setOnlyAlertOnce(true)
            .setSilent(true)
            .setContentIntent(open)
            .setCategory(NotificationCompat.CATEGORY_PROGRESS)
        if (s.count > 0) {
            b.setContentTitle(getString(R.string.notify_transferring, s.count))
            val speed = Format.speed(s.speed)
            val text = if (s.total > 0) "${Format.size(s.done)} / ${Format.size(s.total)}" + (if (speed.isNotEmpty()) "  ·  $speed" else "") else speed
            b.setContentText(text)
            if (s.total > 0 && s.unknown == 0) b.setProgress(1000, (Format.fraction(s.done, s.total) * 1000).toInt(), false)
            else b.setProgress(0, 0, true)
        } else {
            b.setContentTitle(getString(R.string.notify_server_running))
            b.setContentText(getString(R.string.notify_server_text))
        }
        return b.build()
    }

    companion object {
        private const val CHANNEL = "transfers"
        private const val NOTIFICATION_ID = 1001

        fun ensureChannel(ctx: Context) {
            val nm = ctx.getSystemService(NotificationManager::class.java)
            if (nm.getNotificationChannel(CHANNEL) == null) {
                nm.createNotificationChannel(
                    NotificationChannel(CHANNEL, ctx.getString(R.string.notify_channel), NotificationManager.IMPORTANCE_LOW).apply {
                        setShowBadge(false)
                    },
                )
            }
        }

        /** 有活时启动前台服务；系统不允许从后台启动时忽略（App 回到前台后再启动）。 */
        fun ensureRunning(ctx: Context) {
            try {
                ContextCompat.startForegroundService(ctx, Intent(ctx, TransferService::class.java))
            } catch (_: Exception) {
            }
        }
    }
}
