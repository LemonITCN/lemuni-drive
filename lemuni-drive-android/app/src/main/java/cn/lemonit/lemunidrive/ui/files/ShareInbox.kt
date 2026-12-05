package cn.lemonit.lemunidrive.ui.files

import android.content.Intent
import android.net.Uri
import android.os.Build
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue

/**
 * 从其他应用分享进来的文件（系统分享面板 → LemuniDrive）：文件页底部显示「上传到这里」，
 * 用户进到目标目录后点它，作为上传传输任务（docs/design.md §7「与系统分享面板互通」）。
 */
object ShareInbox {
    var uris by mutableStateOf<List<Uri>>(emptyList())

    fun clear() {
        uris = emptyList()
    }

    /** 从 ACTION_SEND / ACTION_SEND_MULTIPLE 里取出文件；不是分享时返回 false。 */
    fun accept(i: Intent?): Boolean {
        if (i == null) return false
        val got: List<Uri> = when (i.action) {
            Intent.ACTION_SEND -> listOfNotNull(stream(i))
            Intent.ACTION_SEND_MULTIPLE -> streams(i)
            else -> return false
        }
        if (got.isEmpty()) return false
        uris = (uris + got).distinct()
        return true
    }

    @Suppress("DEPRECATION")
    private fun stream(i: Intent): Uri? =
        if (Build.VERSION.SDK_INT >= 33) i.getParcelableExtra(Intent.EXTRA_STREAM, Uri::class.java) else i.getParcelableExtra(Intent.EXTRA_STREAM)

    @Suppress("DEPRECATION")
    private fun streams(i: Intent): List<Uri> =
        (if (Build.VERSION.SDK_INT >= 33) i.getParcelableArrayListExtra(Intent.EXTRA_STREAM, Uri::class.java) else i.getParcelableArrayListExtra(Intent.EXTRA_STREAM))
            .orEmpty().filterNotNull()
}
