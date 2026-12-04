package cn.lemonit.lemunidrive.transfer

import android.content.Context
import android.content.Intent
import android.net.Uri
import androidx.core.content.FileProvider
import cn.lemonit.lemunidrive.core.Entry
import cn.lemonit.lemunidrive.core.Kernel
import cn.lemonit.lemunidrive.logic.FileKinds
import java.io.File
import java.security.MessageDigest

/**
 * 预览与分享用的本机缓存（cacheDir，系统空间紧张时可清掉）：同一文件（路径 + 大小 + 修改时间）只下载一次，
 * 总量超过上限时删最久没用的。分享给其他 App 时经 FileProvider 给只读地址。
 */
object FileCache {
    private const val LIMIT = 512L * 1024 * 1024

    private fun dir(ctx: Context, sub: String) = File(ctx.cacheDir, sub).apply { mkdirs() }

    private fun key(e: Entry): String {
        val md = MessageDigest.getInstance("SHA-1")
        md.update("${e.path}|${e.size}|${e.modTime?.toEpochMilli() ?: 0}".toByteArray())
        return md.digest().joinToString("") { "%02x".format(it) }
    }

    /** 下载到缓存（已有则直接返回）。阻塞，在 IO 线程调用。 */
    fun fetch(ctx: Context, e: Entry, canceled: () -> Boolean = { false }, progress: (Long) -> Unit = {}): File {
        val d = File(dir(ctx, "preview"), key(e)).apply { mkdirs() }
        val f = File(d, e.name.replace('/', '_'))
        if (f.isFile && (e.size < 0 || f.length() == e.size)) {
            f.setLastModified(System.currentTimeMillis())
            return f
        }
        Kernel.ensureStarted(ctx)
        val part = File(d, ".part")
        try {
            part.outputStream().use { Streams.download(Kernel.api, e.path, it, canceled = canceled, progress = progress) }
            check(part.renameTo(f)) { "缓存写入失败" }
        } catch (ex: Throwable) {
            part.delete()
            throw ex
        }
        trim(ctx)
        return f
    }

    fun uriFor(ctx: Context, f: File): Uri = FileProvider.getUriForFile(ctx, ctx.packageName + ".files", f)

    /** 分享给其他 App（单个或多个文件）。 */
    fun shareIntent(ctx: Context, files: List<Pair<File, Entry>>): Intent {
        val uris = ArrayList(files.map { uriFor(ctx, it.first) })
        val mime = files.map { FileKinds.mime(it.second.name, it.second.mime) }.distinct().singleOrNull() ?: "*/*"
        val i = if (uris.size == 1) Intent(Intent.ACTION_SEND).putExtra(Intent.EXTRA_STREAM, uris[0])
        else Intent(Intent.ACTION_SEND_MULTIPLE).putParcelableArrayListExtra(Intent.EXTRA_STREAM, uris)
        i.type = mime
        i.addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
        return Intent.createChooser(i, null)
    }

    /** 用其他 App 打开。 */
    fun viewIntent(ctx: Context, f: File, e: Entry): Intent =
        Intent(Intent.ACTION_VIEW).setDataAndType(uriFor(ctx, f), FileKinds.mime(e.name, e.mime))
            .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)

    fun clear(ctx: Context) {
        File(ctx.cacheDir, "preview").deleteRecursively()
        File(ctx.cacheDir, "documents").deleteRecursively()
    }

    fun size(ctx: Context): Long = File(ctx.cacheDir, "preview").walkBottomUp().filter { it.isFile }.sumOf { it.length() }

    private fun trim(ctx: Context) {
        val files = File(ctx.cacheDir, "preview").walkBottomUp().filter { it.isFile }.sortedBy { it.lastModified() }.toMutableList()
        var total = files.sumOf { it.length() }
        while (total > LIMIT && files.size > 1) {
            val f = files.removeAt(0)
            total -= f.length()
            f.delete()
            f.parentFile?.delete()
        }
    }
}
