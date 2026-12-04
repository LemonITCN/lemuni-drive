package cn.lemonit.lemunidrive.provider

import android.content.Context
import android.content.res.AssetFileDescriptor
import android.database.Cursor
import android.database.MatrixCursor
import android.graphics.Point
import android.os.CancellationSignal
import android.os.Handler
import android.os.HandlerThread
import android.os.ParcelFileDescriptor
import android.os.ProxyFileDescriptorCallback
import android.os.storage.StorageManager
import android.provider.DocumentsContract
import android.provider.DocumentsContract.Document
import android.provider.DocumentsContract.Root
import android.provider.DocumentsProvider
import android.system.ErrnoException
import android.system.OsConstants
import cn.lemonit.lemunidrive.R
import cn.lemonit.lemunidrive.core.Api
import cn.lemonit.lemunidrive.core.ApiException
import cn.lemonit.lemunidrive.core.Entry
import cn.lemonit.lemunidrive.core.Kernel
import cn.lemonit.lemunidrive.core.find
import cn.lemonit.lemunidrive.core.list
import cn.lemonit.lemunidrive.core.mkdir
import cn.lemonit.lemunidrive.core.remove
import cn.lemonit.lemunidrive.core.rename
import cn.lemonit.lemunidrive.core.stat
import cn.lemonit.lemunidrive.logic.FileKinds
import cn.lemonit.lemunidrive.logic.Paths
import cn.lemonit.lemunidrive.transfer.RangeReader
import cn.lemonit.lemunidrive.transfer.Streams
import java.io.File
import java.io.FileNotFoundException
import java.io.FileOutputStream
import kotlin.concurrent.thread

/**
 * 把全部存储接入系统文件选择器（docs/spec.md §14.3）：一个根「LemuniDrive」，文档 ID 就是统一命名空间路径。
 * 读：StorageManager.openProxyFileDescriptor 按需以 Range 读取，可随机访问，不先整份下载；
 * 写（w / wt）：管道流式写入 PUT /fs/content；读写（rw）：先下载到缓存，关闭后有改动再整份上传。
 */
class LemuniDocumentsProvider : DocumentsProvider() {
    private val ioThread by lazy { HandlerThread("lemuni-documents").apply { start() } }
    private val ioHandler by lazy { Handler(ioThread.looper) }

    override fun onCreate(): Boolean = true

    private val ctx: Context get() = context!!

    private fun api(): Api {
        try {
            Kernel.ensureStarted(ctx)
        } catch (e: Exception) {
            throw FileNotFoundException(e.message)
        }
        return Kernel.api
    }

    private fun <T> wrap(f: () -> T): T = try {
        f()
    } catch (e: ApiException) {
        throw FileNotFoundException(e.message)
    }

    override fun queryRoots(projection: Array<out String>?): Cursor {
        val c = MatrixCursor(projection ?: ROOT_COLUMNS)
        c.newRow().apply {
            add(Root.COLUMN_ROOT_ID, ROOT_ID)
            add(Root.COLUMN_DOCUMENT_ID, "/")
            add(Root.COLUMN_TITLE, ctx.getString(R.string.app_name))
            add(Root.COLUMN_SUMMARY, ctx.getString(R.string.provider_summary))
            add(Root.COLUMN_ICON, R.mipmap.ic_launcher)
            add(Root.COLUMN_FLAGS, Root.FLAG_SUPPORTS_CREATE or Root.FLAG_SUPPORTS_IS_CHILD or Root.FLAG_SUPPORTS_SEARCH)
            add(Root.COLUMN_MIME_TYPES, "*/*")
        }
        return c
    }

    override fun queryDocument(documentId: String, projection: Array<out String>?): Cursor {
        val c = MatrixCursor(projection ?: DOC_COLUMNS)
        if (Paths.isRoot(documentId)) {
            c.newRow().apply {
                add(Document.COLUMN_DOCUMENT_ID, "/")
                add(Document.COLUMN_DISPLAY_NAME, ctx.getString(R.string.app_name))
                add(Document.COLUMN_MIME_TYPE, Document.MIME_TYPE_DIR)
                add(Document.COLUMN_FLAGS, 0)
                add(Document.COLUMN_SIZE, null)
                add(Document.COLUMN_LAST_MODIFIED, null)
            }
            return c
        }
        val e = wrap { api().stat(documentId) }
        addRow(c, e)
        return c
    }

    override fun queryChildDocuments(parentDocumentId: String, projection: Array<out String>?, sortOrder: String?): Cursor {
        val c = MatrixCursor(projection ?: DOC_COLUMNS)
        val a = api()
        wrap {
            var cursor: String? = null
            var n = 0
            do {
                val p = a.list(parentDocumentId, cursor, 1000)
                p.items.forEach { addRow(c, it) }
                n += p.items.size
                cursor = p.next
            } while (cursor != null && n < MAX_LIST)
        }
        c.setNotificationUri(ctx.contentResolver, DocumentsContract.buildChildDocumentsUri(AUTHORITY, parentDocumentId))
        return c
    }

    override fun querySearchDocuments(rootId: String, query: String, projection: Array<out String>?): Cursor {
        val c = MatrixCursor(projection ?: DOC_COLUMNS)
        val q = query.trim().replace("*", "").replace("?", "")
        if (q.isEmpty()) return c
        wrap { api().find("/", "*$q*", limit = 200).items.forEach { addRow(c, it) } }
        return c
    }

    override fun isChildDocument(parentDocumentId: String, documentId: String): Boolean =
        Paths.isWithin(documentId, parentDocumentId) && Paths.normalize(documentId) != Paths.normalize(parentDocumentId)

    override fun getDocumentType(documentId: String): String =
        if (Paths.isRoot(documentId)) Document.MIME_TYPE_DIR else wrap { mimeOf(api().stat(documentId)) }

    override fun createDocument(parentDocumentId: String, mimeType: String, displayName: String): String {
        if (Paths.isRoot(parentDocumentId)) throw FileNotFoundException("根目录下只能添加存储")
        val name = displayName.replace('/', '_')
        val a = api()
        return wrap {
            val path = Paths.join(parentDocumentId, name)
            val e = if (mimeType == Document.MIME_TYPE_DIR) a.mkdir(path)
            else Streams.upload(a, path, 0, ByteArray(0).inputStream(), "rename")
            notifyChanged(parentDocumentId)
            e.path.ifEmpty { path }
        }
    }

    override fun deleteDocument(documentId: String) {
        wrap { api().remove(documentId) }
        notifyChanged(Paths.parent(documentId))
    }

    override fun renameDocument(documentId: String, displayName: String): String {
        val e = wrap { api().rename(documentId, displayName.replace('/', '_')) }
        notifyChanged(Paths.parent(documentId))
        return e.path.ifEmpty { Paths.join(Paths.parent(documentId), displayName) }
    }

    override fun openDocument(documentId: String, mode: String, signal: CancellationSignal?): ParcelFileDescriptor {
        val a = api()
        val m = ParcelFileDescriptor.parseMode(mode)
        return when {
            mode == "r" -> openRead(a, documentId)
            mode.startsWith("w") && !mode.contains('r') -> openWrite(a, documentId)
            else -> openReadWrite(a, documentId, m)
        }
    }

    override fun openDocumentThumbnail(documentId: String, sizeHint: Point?, signal: CancellationSignal?): AssetFileDescriptor? = null

    /** 随机读：内核的 Range 读取包装成可 seek 的文件描述符。 */
    private fun openRead(a: Api, path: String): ParcelFileDescriptor {
        val e = wrap { a.stat(path) }
        if (e.isDir) throw FileNotFoundException("是目录")
        val sm = ctx.getSystemService(StorageManager::class.java)
        return sm.openProxyFileDescriptor(ParcelFileDescriptor.MODE_READ_ONLY, RangeCallback(a, path, e.size), ioHandler)
    }

    /** 只写：管道 → PUT /fs/content（覆盖）。 */
    private fun openWrite(a: Api, path: String): ParcelFileDescriptor {
        val (read, write) = ParcelFileDescriptor.createReliablePipe()
        thread(name = "lemuni-doc-write") {
            try {
                ParcelFileDescriptor.AutoCloseInputStream(read).use { Streams.upload(a, path, -1, it, "overwrite") }
                notifyChanged(Paths.parent(path))
            } catch (e: Exception) {
                runCatching { read.closeWithError(e.message ?: "上传失败") }
            }
        }
        return write
    }

    /** 读写：下载到缓存，关闭时有改动就整份上传。 */
    private fun openReadWrite(a: Api, path: String, mode: Int): ParcelFileDescriptor {
        val dir = File(ctx.cacheDir, "documents").apply { mkdirs() }
        val f = File.createTempFile("doc", ".tmp", dir)
        val exists = runCatching { a.stat(path) }.isSuccess
        if (exists && (mode and ParcelFileDescriptor.MODE_TRUNCATE) == 0) {
            FileOutputStream(f).use { out -> wrap { Streams.download(a, path, out) } }
        }
        val before = f.lastModified() to f.length()
        return ParcelFileDescriptor.open(f, mode, ioHandler) { err ->
            thread(name = "lemuni-doc-sync") {
                try {
                    if (err == null && (f.lastModified() to f.length()) != before) {
                        f.inputStream().use { Streams.upload(a, path, f.length(), it, "overwrite") }
                        notifyChanged(Paths.parent(path))
                    }
                } catch (_: Exception) {
                } finally {
                    f.delete()
                }
            }
        }
    }

    private fun notifyChanged(dir: String) {
        ctx.contentResolver.notifyChange(DocumentsContract.buildChildDocumentsUri(AUTHORITY, dir), null)
    }

    private fun addRow(c: MatrixCursor, e: Entry) {
        var flags = 0
        if (e.isDir) flags = flags or Document.FLAG_DIR_SUPPORTS_CREATE
        if (!e.isStorage) {
            flags = flags or Document.FLAG_SUPPORTS_DELETE or Document.FLAG_SUPPORTS_RENAME
            if (!e.isDir) flags = flags or Document.FLAG_SUPPORTS_WRITE
        }
        c.newRow().apply {
            add(Document.COLUMN_DOCUMENT_ID, e.path)
            add(Document.COLUMN_DISPLAY_NAME, e.name)
            add(Document.COLUMN_MIME_TYPE, mimeOf(e))
            add(Document.COLUMN_FLAGS, flags)
            add(Document.COLUMN_SIZE, if (e.isDir) null else e.size)
            add(Document.COLUMN_LAST_MODIFIED, e.modTime?.toEpochMilli())
        }
    }

    private fun mimeOf(e: Entry) = if (e.isDir) Document.MIME_TYPE_DIR else FileKinds.mime(e.name, e.mime)

    /** openProxyFileDescriptor 的回调：交给 RangeReader 按偏移读取。 */
    private class RangeCallback(a: Api, path: String, private val size: Long) : ProxyFileDescriptorCallback() {
        private val reader = RangeReader(a, path, size)

        override fun onGetSize(): Long = size

        override fun onRead(offset: Long, size: Int, data: ByteArray): Int = try {
            reader.readAt(offset, data, 0, size)
        } catch (_: Exception) {
            throw ErrnoException("read", OsConstants.EIO)
        }

        override fun onRelease() = reader.close()
    }

    companion object {
        const val AUTHORITY = "cn.lemonit.lemunidrive.documents"
        private const val ROOT_ID = "lemuni"
        private const val MAX_LIST = 20000

        private val ROOT_COLUMNS = arrayOf(
            Root.COLUMN_ROOT_ID, Root.COLUMN_DOCUMENT_ID, Root.COLUMN_TITLE, Root.COLUMN_SUMMARY, Root.COLUMN_ICON,
            Root.COLUMN_FLAGS, Root.COLUMN_MIME_TYPES,
        )
        private val DOC_COLUMNS = arrayOf(
            Document.COLUMN_DOCUMENT_ID, Document.COLUMN_DISPLAY_NAME, Document.COLUMN_MIME_TYPE, Document.COLUMN_FLAGS,
            Document.COLUMN_SIZE, Document.COLUMN_LAST_MODIFIED,
        )

        /** 内核里文件有变化时通知系统文件选择器刷新（由 App 订阅 fs.changed 后调用）。 */
        fun notifyDirChanged(ctx: Context, dir: String) {
            ctx.contentResolver.notifyChange(DocumentsContract.buildChildDocumentsUri(AUTHORITY, dir), null)
        }
    }
}
