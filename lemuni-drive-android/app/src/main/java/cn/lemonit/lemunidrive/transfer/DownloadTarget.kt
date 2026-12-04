package cn.lemonit.lemunidrive.transfer

import android.content.ContentValues
import android.content.Context
import android.net.Uri
import android.os.Build
import android.os.Environment
import android.provider.MediaStore
import androidx.core.content.FileProvider
import java.io.File
import java.io.FileOutputStream
import java.io.OutputStream

/**
 * 下载到本机的落点：Android 10 起写进系统「下载」里的 LemuniDrive 子目录（MediaStore，不需要存储权限）；
 * Android 8 / 9 写进公共下载目录（需要 WRITE_EXTERNAL_STORAGE，清单里只对 28 及以下声明）。
 * [uri] 用于「打开」：可直接交给其他 App。
 */
class DownloadTarget private constructor(private val ctx: Context, val uri: Uri, private val file: File?) {
    fun open(): OutputStream =
        file?.let { FileOutputStream(it) } ?: ctx.contentResolver.openOutputStream(uri, "w") ?: error("无法写入下载目录")

    /** 下载完成：MediaStore 条目取消「待完成」，其他 App 才看得到。 */
    fun commit() {
        if (file == null && Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            ctx.contentResolver.update(uri, ContentValues().apply { put(MediaStore.MediaColumns.IS_PENDING, 0) }, null, null)
        }
    }

    /** 失败或取消：删掉没写完的文件，不留半截。 */
    fun discard() {
        if (file != null) file.delete() else runCatching { ctx.contentResolver.delete(uri, null, null) }
    }

    companion object {
        const val SUBDIR = "LemuniDrive"

        fun create(ctx: Context, name: String, mime: String): DownloadTarget {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                val values = ContentValues().apply {
                    put(MediaStore.MediaColumns.DISPLAY_NAME, name)
                    put(MediaStore.MediaColumns.MIME_TYPE, mime)
                    put(MediaStore.MediaColumns.RELATIVE_PATH, Environment.DIRECTORY_DOWNLOADS + "/" + SUBDIR)
                    put(MediaStore.MediaColumns.IS_PENDING, 1)
                }
                val uri = ctx.contentResolver.insert(MediaStore.Downloads.EXTERNAL_CONTENT_URI, values)
                    ?: error("无法在下载目录里创建文件")
                return DownloadTarget(ctx, uri, null)
            }
            @Suppress("DEPRECATION")
            val dir = File(Environment.getExternalStoragePublicDirectory(Environment.DIRECTORY_DOWNLOADS), SUBDIR).apply { mkdirs() }
            val f = uniqueFile(dir, name)
            f.createNewFile()
            return DownloadTarget(ctx, FileProvider.getUriForFile(ctx, ctx.packageName + ".files", f), f)
        }

        /** 同名文件已存在时加「 (1)」「 (2)」。 */
        fun uniqueFile(dir: File, name: String): File {
            var f = File(dir, name)
            if (!f.exists()) return f
            val dot = name.lastIndexOf('.')
            val base = if (dot > 0) name.substring(0, dot) else name
            val ext = if (dot > 0) name.substring(dot) else ""
            var i = 1
            while (f.exists()) f = File(dir, "$base ($i)$ext").also { i++ }
            return f
        }
    }
}
