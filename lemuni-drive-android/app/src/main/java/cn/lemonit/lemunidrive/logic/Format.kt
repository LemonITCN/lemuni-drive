package cn.lemonit.lemunidrive.logic

import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.time.format.FormatStyle
import java.util.Locale
import kotlin.math.roundToLong

/** 数字、时间的显示格式（与 Web 的 lib/format.ts 一致）。 */
object Format {
    private val units = listOf("B", "KB", "MB", "GB", "TB", "PB")

    fun size(n: Long?): String {
        if (n == null || n < 0) return "—"
        if (n < 1024) return "$n B"
        var v = n.toDouble()
        var i = 0
        while (v >= 1024 && i < units.size - 1) {
            v /= 1024; i++
        }
        val s = when {
            v >= 100 -> String.format(Locale.ROOT, "%.0f", v)
            v >= 10 -> String.format(Locale.ROOT, "%.1f", v)
            else -> String.format(Locale.ROOT, "%.2f", v)
        }
        return "$s ${units[i]}"
    }

    fun speed(bytesPerSec: Long): String = if (bytesPerSec <= 0) "" else size(bytesPerSec) + "/s"

    fun percent(done: Long, total: Long): Int = if (total <= 0) 0 else ((done * 100.0 / total).roundToLong().coerceIn(0, 100)).toInt()

    fun fraction(done: Long, total: Long): Float = if (total <= 0) 0f else (done.toFloat() / total).coerceIn(0f, 1f)

    /** 剩余时间（秒）；速度未知时为 -1。 */
    fun etaSeconds(done: Long, total: Long, speed: Long): Long = if (speed <= 0 || total <= 0 || done >= total) -1 else (total - done) / speed

    fun duration(sec: Long): String {
        if (sec < 0) return ""
        val h = sec / 3600
        val m = (sec % 3600) / 60
        val s = sec % 60
        return if (h > 0) String.format(Locale.ROOT, "%d:%02d:%02d", h, m, s) else String.format(Locale.ROOT, "%d:%02d", m, s)
    }

    fun time(t: Instant?, locale: Locale, zone: ZoneId = ZoneId.systemDefault(), now: Instant = Instant.now()): String {
        if (t == null || t.epochSecond < 315532800) return "—"
        val d = t.atZone(zone)
        val n = now.atZone(zone)
        return when {
            d.toLocalDate() == n.toLocalDate() -> d.format(DateTimeFormatter.ofLocalizedTime(FormatStyle.SHORT).withLocale(locale))
            else -> d.format(DateTimeFormatter.ofLocalizedDateTime(FormatStyle.MEDIUM, FormatStyle.SHORT).withLocale(locale))
        }
    }

    /**
     * 卡片与列表里的短时间：今天只显示时间，今年显示「月日 时间」，更早显示「年月日」。
     */
    fun shortTime(t: Instant?, locale: Locale, zone: ZoneId = ZoneId.systemDefault(), now: Instant = Instant.now()): String {
        if (t == null || t.epochSecond < 315532800) return "—"
        val d = t.atZone(zone)
        val n = now.atZone(zone)
        val zh = locale.language == "zh"
        val pattern = when {
            d.toLocalDate() == n.toLocalDate() -> "HH:mm"
            d.year == n.year -> if (zh) "M月d日 HH:mm" else "MMM d, HH:mm"
            else -> if (zh) "yyyy年M月d日" else "MMM d, yyyy"
        }
        return d.format(DateTimeFormatter.ofPattern(pattern, locale))
    }

    /**
     * 交互授权的轮询间隔（vfs.AuthStep.PollAfter）：Go 的 time.Duration 是纳秒；兼容秒与毫秒，夹在 1~10 秒。
     */
    fun pollDelayMs(v: Long): Long {
        var ms = 2000L
        if (v > 0) ms = when {
            v >= 1_000_000 -> v / 1_000_000
            v >= 100 -> v
            else -> v * 1000
        }
        return ms.coerceIn(1000, 10000)
    }
}
