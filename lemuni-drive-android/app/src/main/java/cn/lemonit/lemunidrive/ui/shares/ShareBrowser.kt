package cn.lemonit.lemunidrive.ui.shares

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import cn.lemonit.lemunidrive.core.ApiException
import cn.lemonit.lemunidrive.core.Entry
import cn.lemonit.lemunidrive.core.ShareEntry
import cn.lemonit.lemunidrive.core.ShareInspect
import cn.lemonit.lemunidrive.core.ShareInspectRequest
import cn.lemonit.lemunidrive.core.ShareLink
import cn.lemonit.lemunidrive.core.ShareSaveRequest
import cn.lemonit.lemunidrive.core.Task
import cn.lemonit.lemunidrive.core.inspectShare
import cn.lemonit.lemunidrive.core.list
import cn.lemonit.lemunidrive.core.parseShares
import cn.lemonit.lemunidrive.core.saveShare
import cn.lemonit.lemunidrive.logic.EntrySort
import cn.lemonit.lemunidrive.logic.KeyValueStore
import cn.lemonit.lemunidrive.logic.Paths
import cn.lemonit.lemunidrive.logic.ShareText
import cn.lemonit.lemunidrive.logic.Storages
import cn.lemonit.lemunidrive.ui.common.errorText
import cn.lemonit.lemunidrive.ui.common.io
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch

/** 「打开分享链接」读写内核的入口（界面测试里换成假的）。 */
interface ShareSource {
    suspend fun parse(text: String): List<ShareLink>
    suspend fun inspect(r: ShareInspectRequest): ShareInspect
    suspend fun save(r: ShareSaveRequest): Task
    /** 目标位置选择器：列出目录（"/" 下是存储）。 */
    suspend fun listDirs(path: String): List<Entry>
}

/** 进程内内核（/api/v1/shares 下的接口与 /fs/list）。 */
object KernelShareSource : ShareSource {
    override suspend fun parse(text: String) = io { parseShares(text) }
    override suspend fun inspect(r: ShareInspectRequest) = io { inspectShare(r) }
    override suspend fun save(r: ShareSaveRequest) = io { saveShare(r) }
    override suspend fun listDirs(path: String) = io { list(path, null, 1000) }.items.filter { it.isDir }
}

/** 对话框内显示的问题（docs/spec.md §8.4「打开」的错误），不弹二级对话框。 */
enum class ShareProblem { NO_LINK, UNSUPPORTED, NEED_PASSWORD, WRONG_PASSWORD, UNAVAILABLE, VERIFICATION, NO_STORAGE, RATE_LIMITED, OTHER }

data class ShareError(val kind: ShareProblem, val message: String, val providerName: String = "")

enum class SharePhase { IDLE, OPENING, READY, ERROR }

/** 冲突策略（/shares/save 的 conflict）。 */
enum class ShareConflict(val api: String) { RENAME("rename"), SKIP("skip"), OVERWRITE("overwrite") }

/** 勾选框的三种状态。 */
enum class Tri { ON, OFF, SOME }

/** 目录树的一个节点：目录逐级展开、按需加载、分页「加载更多」。 */
class ShareNode(val entry: ShareEntry, val depth: Int) {
    var expanded by mutableStateOf(false)
    /** null 表示还没读过。 */
    var children by mutableStateOf<List<ShareNode>?>(null)
    var next by mutableStateOf<String?>(null)
    var loading by mutableStateOf(false)
    var error by mutableStateOf<String?>(null)
    val path get() = entry.path
}

/** 树里显示的一行。 */
sealed interface ShareRow {
    data class Item(val node: ShareNode) : ShareRow
    /** parent 为 null 表示根目录。 */
    data class Loading(val parent: ShareNode?, val depth: Int) : ShareRow
    data class Failed(val parent: ShareNode?, val depth: Int, val message: String) : ShareRow
    data class More(val parent: ShareNode?, val depth: Int) : ShareRow
}

/** 已选统计：sizeKnown 为 false 表示选了目录（目录内容大小未计入）。 */
data class ShareSelection(val files: Long, val dirs: Long, val size: Long, val sizeKnown: Boolean) {
    val count get() = files + dirs
}

/**
 * 「打开分享链接」的全部状态（docs/spec.md §8.4「界面」）：链接与提取码、识别出的链接、分享信息、带勾选框的目录树、
 * 目标位置、中转存储、冲突策略、转存。与安卓无关，可在 JVM 上测。
 * [storages] 给出侧栏的存储（名字与驱动），[store] 记住每个存储上次转存到的目录。
 */
class ShareBrowser(
    private val scope: CoroutineScope,
    private val source: ShareSource,
    private val store: KeyValueStore,
    private val storages: () -> List<Entry>,
    initialText: String = "",
    /** 没有同网盘存储时的默认目标（一般是当前窗格所在目录）。 */
    private val fallbackTarget: () -> String = { "" },
) {
    var text by mutableStateOf(initialText)
        private set
    var password by mutableStateOf("")
        private set
    /** 用户自己改过提取码：只有改过才把它作为显式提取码交给内核（否则内核用自己从文本里识别的，含地址参数）。 */
    var passwordEdited by mutableStateOf(false)
        private set
    var links by mutableStateOf<List<ShareLink>>(emptyList())
        private set
    var index by mutableStateOf(0)
        private set
    var phase by mutableStateOf(SharePhase.IDLE)
        private set
    var error by mutableStateOf<ShareError?>(null)
        private set
    var inspect by mutableStateOf<ShareInspect?>(null)
        private set

    // 根目录
    var roots by mutableStateOf<List<ShareNode>>(emptyList())
        private set
    var rootNext by mutableStateOf<String?>(null)
        private set
    var rootLoading by mutableStateOf(false)
        private set
    var rootError by mutableStateOf<String?>(null)
        private set

    // 勾选：all 表示整个分享；否则 checked 里是显式勾选的分享内路径（目录表示整个目录）
    var all by mutableStateOf(false)
        private set
    val checked = mutableStateListOf<String>()
    var busy by mutableStateOf(false)
        private set

    // 目标
    var target by mutableStateOf("")
        private set
    private var targetChosen = false
    var relay by mutableStateOf("")
        private set
    var conflict by mutableStateOf(ShareConflict.RENAME)
    var saving by mutableStateOf(false)
        private set
    var saveError by mutableStateOf<String?>(null)
        private set

    // 目标位置选择器（在同一页里切换，不叠二级对话框）
    var picking by mutableStateOf(false)
        private set
    var pickDir by mutableStateOf("/")
        private set
    var pickItems by mutableStateOf<List<Entry>?>(null)
        private set
    var pickError by mutableStateOf<String?>(null)
        private set

    private var openJob: Job? = null
    private var gen = 0

    val link: ShareLink? get() = links.getOrNull(index)
    val providerName: String get() = inspect?.providerName ?: link?.providerName.orEmpty()
    val provider: String get() = inspect?.provider ?: link?.provider.orEmpty()
    val canSaveTo: List<String> get() = inspect?.canSaveTo.orEmpty()
    val targetStorage: String get() = Storages.storageOf(target)
    /** 目标不是能直接转存的同网盘存储：要先转存到中转存储再经本机复制。 */
    val crossDrive: Boolean get() = target.isNotEmpty() && targetStorage !in canSaveTo
    val passwordProblem get() = error?.kind == ShareProblem.NEED_PASSWORD || error?.kind == ShareProblem.WRONG_PASSWORD

    fun driverOf(storage: String): String = storages().firstOrNull { it.name == storage }?.driver.orEmpty()

    fun updateText(t: String) {
        if (t == text) return
        text = t
        if (!passwordEdited) password = ""
        links = emptyList()
        if (phase != SharePhase.IDLE) reset(SharePhase.IDLE)
    }

    fun updatePassword(p: String) {
        password = p.trim()
        passwordEdited = true
    }

    /** 多个链接时切换要打开的那一个。 */
    fun choose(i: Int) {
        if (i == index || i !in links.indices) return
        index = i
        if (!passwordEdited) password = ShareText.password(text, links[i].id)
        open(reparse = false)
    }

    private fun reset(p: SharePhase) {
        openJob?.cancel()
        gen++
        phase = p
        error = null
        inspect = null
        roots = emptyList()
        rootNext = null
        rootLoading = false
        rootError = null
        all = false
        checked.clear()
        saveError = null
    }

    /** 识别并打开（「打开」按钮、带着文字进来、换了提取码后重试）。 */
    fun open(reparse: Boolean = true) {
        if (text.isBlank()) return
        reset(SharePhase.OPENING)
        val g = gen
        openJob = scope.launch {
            try {
                if (reparse || links.isEmpty()) {
                    val got = source.parse(text)
                    if (g != gen) return@launch
                    links = got
                    index = got.indexOfFirst { it.supported }.takeIf { it >= 0 } ?: 0
                    if (!passwordEdited) password = got.getOrNull(index)?.let { ShareText.password(text, it.id) }.orEmpty()
                }
                val l = link
                if (l == null) {
                    fail(ShareError(ShareProblem.NO_LINK, "")); return@launch
                }
                if (!l.supported) {
                    fail(ShareError(ShareProblem.UNSUPPORTED, "", l.providerName)); return@launch
                }
                val r = source.inspect(request())
                if (g != gen) return@launch
                inspect = r
                roots = r.entries.map { ShareNode(it, 0) }
                rootNext = r.nextCursor
                phase = SharePhase.READY
                pickDefaultTarget(r)
            } catch (e: kotlinx.coroutines.CancellationException) {
                throw e
            } catch (e: Throwable) {
                if (g == gen) fail(classify(e))
            }
        }
    }

    private fun fail(e: ShareError) {
        error = e
        phase = SharePhase.ERROR
    }

    /** 接口错误 → 对话框里的问题状态。 */
    fun classify(e: Throwable): ShareError {
        val api = e as? ApiException
        val name = link?.providerName.orEmpty()
        val msg = errorText(e)
        return when (api?.code) {
            "share_password_required" -> ShareError(if (password.isEmpty()) ShareProblem.NEED_PASSWORD else ShareProblem.WRONG_PASSWORD, msg, name)
            "share_unavailable" -> ShareError(ShareProblem.UNAVAILABLE, msg, name)
            "verification_required" -> ShareError(ShareProblem.VERIFICATION, msg, name)
            "not_supported" -> ShareError(if (link?.supported == false) ShareProblem.UNSUPPORTED else ShareProblem.NO_STORAGE, msg, name)
            "rate_limited" -> ShareError(ShareProblem.RATE_LIMITED, msg, name)
            else -> ShareError(ShareProblem.OTHER, msg, name)
        }
    }

    private fun request(path: String? = null, cursor: String? = null) = ShareInspectRequest(
        text = text, password = if (passwordEdited) password else null, index = index.takeIf { links.size > 1 }, path = path, cursor = cursor,
    )

    // ---------------- 目录树 ----------------

    /** 显示的行：展开的目录依次跟着子项、读取中、失败与「加载更多」。 */
    val rows: List<ShareRow>
        get() = buildList {
            fun walk(nodes: List<ShareNode>) {
                for (n in nodes) {
                    add(ShareRow.Item(n))
                    if (!n.entry.isDir || !n.expanded) continue
                    n.children?.let { walk(it) }
                    when {
                        // 刚展开、还没开始读也显示「正在读取」
                        n.loading || (n.children == null && n.error == null) -> add(ShareRow.Loading(n, n.depth + 1))
                        n.error != null -> add(ShareRow.Failed(n, n.depth + 1, n.error!!))
                        n.next != null -> add(ShareRow.More(n, n.depth + 1))
                    }
                }
            }
            walk(roots)
            when {
                rootLoading -> add(ShareRow.Loading(null, 0))
                rootError != null -> add(ShareRow.Failed(null, 0, rootError!!))
                rootNext != null -> add(ShareRow.More(null, 0))
            }
        }

    fun toggleExpand(n: ShareNode) {
        if (!n.entry.isDir) return
        n.expanded = !n.expanded
        if (n.expanded && n.children == null && !n.loading) loadMore(n)
    }

    /** 读下一页（parent 为 null 表示根目录）；目录第一次展开也走这里。 */
    fun loadMore(parent: ShareNode?) {
        scope.launch { runCatching { loadPage(parent) } }
    }

    private suspend fun loadPage(parent: ShareNode?) {
        val g = gen
        if (parent == null) {
            if (rootLoading) return
            rootLoading = true
            rootError = null
            try {
                val r = source.inspect(request(inspect?.path, rootNext))
                if (g != gen) return
                roots = roots + r.entries.map { ShareNode(it, 0) }
                rootNext = r.nextCursor
            } catch (e: kotlinx.coroutines.CancellationException) {
                throw e
            } catch (e: Throwable) {
                if (g == gen) rootError = errorText(e)
                throw e
            } finally {
                rootLoading = false
            }
            return
        }
        if (parent.loading) return
        parent.loading = true
        parent.error = null
        try {
            val r = source.inspect(request(parent.path, parent.next))
            if (g != gen) return
            parent.children = parent.children.orEmpty() + r.entries.map { ShareNode(it, parent.depth + 1) }
            parent.next = r.nextCursor
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (e: Throwable) {
            if (g == gen) parent.error = errorText(e)
            throw e
        } finally {
            parent.loading = false
        }
    }

    /** 读完某个目录的全部分页（取消勾选整目录里的一项时需要知道全部兄弟）。 */
    private suspend fun loadAll(parent: ShareNode?) {
        if (parent == null) {
            while (rootNext != null) loadPage(null)
        } else {
            if (parent.children == null) loadPage(parent)
            while (parent.next != null) loadPage(parent)
        }
    }

    private fun covered(path: String): String? {
        if (path in checked) return path
        return checked.firstOrNull { Paths.isAncestor(it, path) }
    }

    fun isChecked(path: String) = all || covered(path) != null

    fun tri(n: ShareNode): Tri = when {
        isChecked(n.path) -> Tri.ON
        n.entry.isDir && checked.any { Paths.isAncestor(n.path, it) } -> Tri.SOME
        else -> Tri.OFF
    }

    /** 全选框：整个分享、或根目录读完且每项都勾了。 */
    val allTri: Tri
        get() = when {
            all -> Tri.ON
            rootNext == null && roots.isNotEmpty() && roots.all { it.path in checked } -> Tri.ON
            checked.isNotEmpty() -> Tri.SOME
            else -> Tri.OFF
        }

    fun selectAll(on: Boolean) {
        checked.clear()
        all = on
    }

    fun toggle(n: ShareNode) {
        if (busy) return
        if (!isChecked(n.path)) {
            check(n.path)
            return
        }
        // 取消勾选：本身是显式勾选的直接去掉；否则把上层的整体勾选拆成兄弟项
        if (!all && n.path in checked) {
            checked.remove(n.path)
            return
        }
        busy = true
        scope.launch {
            try {
                splitAndUncheck(n)
            } catch (e: kotlinx.coroutines.CancellationException) {
                throw e
            } catch (_: Throwable) {
                // 读兄弟项失败时保持原样（行内已显示错误）
            } finally {
                busy = false
            }
        }
    }

    private fun check(path: String) {
        checked.removeAll { Paths.isAncestor(path, it) }
        checked.add(path)
        // 同一目录的项都勾上了（且该目录已读完）：合并成目录本身
        var p = path
        while (true) {
            val parentPath = Paths.parent(p)
            val parent = findNode(parentPath) ?: break
            val kids = parent.children ?: break
            if (parent.next != null || kids.isEmpty() || !kids.all { it.path in checked }) break
            checked.removeAll { k -> kids.any { it.path == k } }
            checked.add(parent.path)
            p = parent.path
        }
    }

    private suspend fun splitAndUncheck(n: ShareNode) {
        val g = gen
        if (all) {
            loadAll(null)
            if (g != gen) return
            all = false
            checked.clear()
            checked.addAll(roots.map { it.path })
        }
        val top = covered(n.path) ?: return
        // 从整体勾选的目录往下，一级级换成「除了通往 n 的那一项之外的全部兄弟」
        val chain = ancestors(n).dropWhile { it.path != top }
        if (chain.isEmpty() && top != n.path) return
        checked.remove(top)
        for (dir in chain) {
            if (dir.path == n.path) break
            loadAll(dir)
            if (g != gen) return
            val toward = dir.children.orEmpty().firstOrNull { it.path == n.path || Paths.isAncestor(it.path, n.path) }
            checked.addAll(dir.children.orEmpty().filter { it !== toward }.map { it.path })
        }
    }

    /** 从根到 n（含 n）的节点链。 */
    private fun ancestors(n: ShareNode): List<ShareNode> {
        val out = mutableListOf<ShareNode>()
        fun find(nodes: List<ShareNode>): Boolean {
            for (x in nodes) {
                if (x === n) {
                    out.add(x); return true
                }
                if (Paths.isAncestor(x.path, n.path)) {
                    out.add(x)
                    if (find(x.children.orEmpty())) return true
                    out.removeAt(out.size - 1)
                }
            }
            return false
        }
        find(roots)
        return out
    }

    private fun findNode(path: String): ShareNode? {
        fun find(nodes: List<ShareNode>): ShareNode? {
            for (x in nodes) {
                if (x.path == path) return x
                if (Paths.isAncestor(x.path, path)) return find(x.children.orEmpty())
            }
            return null
        }
        return find(roots)
    }

    /** 已选统计。整个分享时用网盘给出的文件数与总大小（没有时按已读到的算）。 */
    val selection: ShareSelection
        get() {
            val info = inspect?.info
            if (all) {
                if (info != null && info.fileCount >= 0 && info.totalSize >= 0) return ShareSelection(info.fileCount, 0, info.totalSize, true)
                return stats(roots.map { it.entry })
            }
            return stats(checked.mapNotNull { findNode(it)?.entry })
        }

    private fun stats(list: List<ShareEntry>): ShareSelection {
        var files = 0L
        var dirs = 0L
        var size = 0L
        for (e in list) if (e.isDir) dirs++ else {
            files++; size += maxOf(e.size, 0)
        }
        return ShareSelection(files, dirs, size, dirs == 0L)
    }

    /** 要转存的分享内路径（最小集合：已被上层目录覆盖的不重复列出）。 */
    fun selectedPaths(): List<String> = checked.filter { p -> checked.none { it != p && Paths.isAncestor(it, p) } }.sorted()

    // ---------------- 目标 ----------------

    private fun lastDirKey(storage: String) = "share.last.$storage"

    /** 默认目标：同网盘第一个可直接转存的存储上次转存到的目录；没有同网盘存储时用上次的目标或当前目录。 */
    private fun pickDefaultTarget(r: ShareInspect) {
        if (relay.isEmpty() || relay !in r.canSaveTo) relay = r.canSaveTo.firstOrNull().orEmpty()
        if (targetChosen && target.isNotEmpty()) return
        val first = r.canSaveTo.firstOrNull()
        target = when {
            first != null -> store.get(lastDirKey(first))?.takeIf { Storages.storageOf(it) == first } ?: "/$first"
            else -> store.get(LAST_TARGET)?.takeIf { t -> storages().any { it.name == Storages.storageOf(t) } }
                ?: fallbackTarget().takeIf { Storages.storageOf(it).isNotEmpty() }
                ?: storages().firstOrNull()?.let { "/${it.name}" }.orEmpty()
        }
    }

    fun chooseRelay(name: String) {
        relay = name
    }

    fun startPick() {
        picking = true
        openPickDir(if (target.isEmpty()) "/" else target)
    }

    fun cancelPick() {
        picking = false
    }

    fun openPickDir(dir: String) {
        val d = Paths.normalize(dir)
        pickDir = d
        pickItems = null
        pickError = null
        scope.launch {
            try {
                val items = source.listDirs(d).sortedWith { a, b -> EntrySort.compareNatural(a.name, b.name) }
                if (pickDir == d) pickItems = items
            } catch (e: kotlinx.coroutines.CancellationException) {
                throw e
            } catch (e: Throwable) {
                if (pickDir == d) pickError = errorText(e)
            }
        }
    }

    fun confirmPick() {
        if (Paths.isRoot(pickDir)) return
        target = pickDir
        targetChosen = true
        picking = false
    }

    // ---------------- 转存 ----------------

    val canSave: Boolean
        get() = phase == SharePhase.READY && !saving && !busy && target.isNotEmpty() && targetStorage.isNotEmpty() &&
            (all || checked.isNotEmpty()) && (!crossDrive || relay.isNotEmpty())

    fun saveRequest() = ShareSaveRequest(
        text = text, password = if (passwordEdited) password else null, index = index.takeIf { links.size > 1 },
        paths = if (all) null else selectedPaths(), all = all, target = target, conflict = conflict.api,
        viaStorage = if (crossDrive) relay else null,
    )

    /** 提交转存；成功后回调任务（界面关闭并进传输页）。失败显示在底部。 */
    fun save(onDone: (Task) -> Unit) {
        if (!canSave) return
        saving = true
        saveError = null
        val req = saveRequest()
        scope.launch {
            try {
                val t = source.save(req)
                store.put(lastDirKey(targetStorage), target)
                store.put(LAST_TARGET, target)
                onDone(t)
            } catch (e: kotlinx.coroutines.CancellationException) {
                throw e
            } catch (e: Throwable) {
                saveError = errorText(e)
            } finally {
                saving = false
            }
        }
    }

    // ---------------- 测试用 ----------------

    /** 截图测试：直接摆出某个状态。 */
    fun setForTest(
        links: List<ShareLink>,
        inspect: ShareInspect? = null,
        error: ShareError? = null,
        phase: SharePhase = if (error != null) SharePhase.ERROR else if (inspect != null) SharePhase.READY else SharePhase.IDLE,
        password: String = "",
    ) {
        openJob?.cancel()
        this.links = links
        this.index = 0
        this.password = password
        this.error = error
        this.phase = phase
        this.inspect = inspect
        if (inspect != null) {
            roots = inspect.entries.map { ShareNode(it, 0) }
            rootNext = inspect.nextCursor
            pickDefaultTarget(inspect)
        }
    }

    fun setTargetForTest(t: String) {
        target = t
        targetChosen = true
    }

    companion object {
        private const val LAST_TARGET = "share.last"
    }
}
