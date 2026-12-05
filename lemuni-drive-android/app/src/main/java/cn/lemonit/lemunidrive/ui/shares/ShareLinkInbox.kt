package cn.lemonit.lemunidrive.ui.shares

import android.content.Intent
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue

/**
 * 打开「打开分享链接」页的请求：菜单 / 快捷键（空白页）、在文件窗格里粘贴的文字、系统分享进来的文字（ACTION_SEND text/plain）。
 * [Request.check] 为 true 时宿主先调 /shares/parse（不联网），识别到链接才打开页面。
 */
object ShareLinkInbox {
    data class Request(val text: String, val check: Boolean)

    var request by mutableStateOf<Request?>(null)

    fun openBlank() {
        request = Request("", false)
    }

    fun offer(text: String) {
        if (text.isNotBlank()) request = Request(text, true)
    }

    /** 系统分享进来的文字（没有附带文件时）。不是文字分享时返回 false。 */
    fun accept(i: Intent?): Boolean {
        if (i?.action != Intent.ACTION_SEND) return false
        val type = i.type.orEmpty()
        if (!type.startsWith("text/")) return false
        val text = i.getCharSequenceExtra(Intent.EXTRA_TEXT)?.toString()?.takeIf { it.isNotBlank() } ?: return false
        val subject = i.getStringExtra(Intent.EXTRA_SUBJECT).orEmpty()
        // 有的应用把链接放在主题里、提取码放在正文里（或反过来）：合在一起交给识别
        offer(if (subject.isNotBlank() && !text.contains(subject)) "$subject\n$text" else text)
        return true
    }
}
