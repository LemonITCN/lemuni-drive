package cn.lemonit.lemunidrive.ui.files

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import cn.lemonit.lemunidrive.core.DeleteInfo
import cn.lemonit.lemunidrive.core.DriverInfo
import cn.lemonit.lemunidrive.core.drivers
import cn.lemonit.lemunidrive.core.Entry
import cn.lemonit.lemunidrive.core.deleteInfo
import cn.lemonit.lemunidrive.core.Page
import cn.lemonit.lemunidrive.core.Quota
import cn.lemonit.lemunidrive.core.Task
import cn.lemonit.lemunidrive.core.find
import cn.lemonit.lemunidrive.core.list
import cn.lemonit.lemunidrive.core.mkdir
import cn.lemonit.lemunidrive.core.quota
import cn.lemonit.lemunidrive.core.remove
import cn.lemonit.lemunidrive.core.rename
import cn.lemonit.lemunidrive.core.transfer
import cn.lemonit.lemunidrive.logic.AppClip
import cn.lemonit.lemunidrive.logic.Appearance
import cn.lemonit.lemunidrive.logic.CardSizes
import cn.lemonit.lemunidrive.logic.ColumnLayout
import cn.lemonit.lemunidrive.logic.DirCache
import cn.lemonit.lemunidrive.logic.DirView
import cn.lemonit.lemunidrive.logic.EntrySort
import cn.lemonit.lemunidrive.logic.KeyValueStore
import cn.lemonit.lemunidrive.logic.LinkCaps
import cn.lemonit.lemunidrive.logic.ListContext
import cn.lemonit.lemunidrive.logic.Paste
import cn.lemonit.lemunidrive.logic.Paths
import cn.lemonit.lemunidrive.logic.SortOrder
import cn.lemonit.lemunidrive.logic.Storages
import cn.lemonit.lemunidrive.logic.ViewMemory
import cn.lemonit.lemunidrive.logic.ViewMode
import cn.lemonit.lemunidrive.ui.common.errorText
import cn.lemonit.lemunidrive.ui.common.io
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

/** 文件页读写内核的入口（界面测试里换成假的）。 */
interface DirSource {
    suspend fun list(path: String, cursor: String?, refresh: Boolean): Page<Entry>
    suspend fun find(path: String, glob: String): Page<Entry>
    suspend fun quota(path: String): Quota
    suspend fun mkdir(path: String)
    suspend fun rename(path: String, name: String)
    /** 删除：permanent 为 true 时彻底删除，不进回收站。 */
    suspend fun remove(path: String, permanent: Boolean)
    /** 删除确认说明（docs/spec.md §8.3）。 */
    suspend fun deleteInfo(paths: List<String>): DeleteInfo
    /** 复制 / 移动；转成内核传输任务时返回任务。 */
    suspend fun transfer(move: Boolean, src: String, dst: String, conflict: String): Task?
    /** 驱动表（GET /drivers）：菜单按驱动的链接能力决定入口（docs/spec.md §8.5）。 */
    suspend fun drivers(): List<DriverInfo> = emptyList()
}

/** 进程内内核（/api/v1）。 */
object KernelSource : DirSource {
    override suspend fun list(path: String, cursor: String?, refresh: Boolean) = io { list(path, cursor, 500, refresh) }
    override suspend fun find(path: String, glob: String) = io { find(path, glob, limit = 500) }
    override suspend fun quota(path: String) = io { quota(path) }
    override suspend fun mkdir(path: String) { io { mkdir(path) } }
    override suspend fun rename(path: String, name: String) { io { rename(path, name) } }
    override suspend fun remove(path: String, permanent: Boolean) { io { remove(path, permanent) } }
    override suspend fun deleteInfo(paths: List<String>) = io { deleteInfo(paths) }
    override suspend fun transfer(move: Boolean, src: String, dst: String, conflict: String) = io { transfer(move, src, dst, conflict) }
    override suspend fun drivers() = io { drivers() }
}

/** 进入目录时的加载阶段（docs/design.md §6）。 */
enum class LoadPhase {
    IDLE,
    /** 没缓存过：显示骨架卡片 / 骨架行与「正在读取」。 */
    SKELETON,
    /** 有缓存或已有内容：先显示，顶部细进度条，后台刷新后替换。 */
    REFRESHING,
}

/** 超过这么久还没读完就提示「网盘响应较慢」并给出取消。 */
const val SLOW_AFTER_MS = 10_000L

/**
 * 一个浏览窗格：自己的位置、前进后退历史、选择、搜索与视图（docs/design.md §4）。
 * 路径永远在某个存储里（没有「全部文件」）；还没有存储时 [path] 为 "/"，界面显示「添加存储」。
 */
class BrowserPane internal constructor(private val ws: Workspace, initialPath: String) {
    var path by mutableStateOf(Paths.normalize(initialPath))
        private set
    private val backStack = mutableStateListOf<String>()
    private val forwardStack = mutableStateListOf<String>()

    var raw by mutableStateOf<List<Entry>>(emptyList())
        private set
    var next by mutableStateOf<String?>(null)
        private set
    var phase by mutableStateOf(LoadPhase.IDLE)
        private set
    var slow by mutableStateOf(false)
        private set
    var error by mutableStateOf<String?>(null)
        private set
    var canceled by mutableStateOf(false)
        private set
    var loadingMore by mutableStateOf(false)
        private set
    var view by mutableStateOf(ws.memory.view(initialPath, ws.defaultView()))
        private set

    val selected = mutableStateListOf<String>()
    val selecting get() = selected.isNotEmpty()

    var searchQuery by mutableStateOf<String?>(null)
        private set
    var searchResults by mutableStateOf<List<Entry>?>(null)
        private set

    private var job: Job? = null
    private var gen = 0

    val storage: String get() = Storages.storageOf(path)
    val hasStorage get() = storage.isNotEmpty()
    val driver: String get() = ws.driverOf(storage)
    val isBucketList get() = searchResults == null && Storages.isBucketList(path, driver)
    val listContext get() = when {
        searchResults != null -> ListContext.SEARCH
        isBucketList -> ListContext.BUCKETS
        else -> ListContext.DIR
    }
    val canBack get() = backStack.isNotEmpty()
    val canForward get() = forwardStack.isNotEmpty()
    val atStorageRoot get() = Storages.depth(path) <= 0

    /** 显示的条目：按外观设置过滤隐藏文件，再按本目录的排序。 */
    val items: List<Entry> get() = EntrySort.sort(Storages.visible(searchResults ?: raw, ws.appearance().showHidden), view.sort)

    /** 标题：「存储名 · 当前目录名」（在存储根时只有存储名）。 */
    val title: String get() = if (atStorageRoot) storage else "$storage · ${Paths.name(path)}"

    fun open(p: String, push: Boolean = true) {
        val n = Paths.normalize(p)
        if (n != path) {
            if (push && hasStorage) {
                backStack.add(path)
                forwardStack.clear()
            }
            moveTo(n)
        }
        load()
    }

    private fun moveTo(n: String) {
        path = n
        selected.clear()
        searchQuery = null
        searchResults = null
        view = ws.memory.view(n, ws.defaultView())
        if (Storages.storageOf(n).isNotEmpty()) ws.memory.rememberDir(n)
        ws.saveSession()
    }

    fun back(): Boolean {
        val p = backStack.removeLastOrNull() ?: return false
        forwardStack.add(path)
        moveTo(p)
        load()
        return true
    }

    fun forward(): Boolean {
        val p = forwardStack.removeLastOrNull() ?: return false
        backStack.add(path)
        moveTo(p)
        load()
        return true
    }

    /** 返回键：先退出搜索、取消选择，再回上级目录（不越过存储根）。 */
    fun up(): Boolean {
        if (searchQuery != null) {
            clearSearch(); return true
        }
        if (selecting) {
            selected.clear(); return true
        }
        if (atStorageRoot) return false
        open(Paths.parent(path))
        return true
    }

    /**
     * 读当前目录：有缓存先显示缓存并后台刷新；没有缓存显示骨架。refresh 要求内核绕过它自己的目录缓存（下拉刷新）；
     * quiet 为目录有变化后的静默刷新（保留当前内容）。
     */
    fun load(refresh: Boolean = false, quiet: Boolean = false) {
        job?.cancel()
        val p = path
        val my = ++gen
        error = null
        canceled = false
        slow = false
        if (!hasStorage) {
            raw = emptyList(); next = null; phase = LoadPhase.IDLE
            return
        }
        val cached = if (refresh || quiet) null else ws.cache.get(p)
        when {
            cached != null -> {
                raw = cached.items; next = cached.next; phase = LoadPhase.REFRESHING
            }
            (refresh || quiet) && raw.isNotEmpty() -> phase = LoadPhase.REFRESHING
            else -> {
                raw = emptyList(); next = null; phase = LoadPhase.SKELETON
            }
        }
        job = ws.scope.launch {
            val slowJob = launch {
                delay(SLOW_AFTER_MS)
                if (my == gen) slow = true
            }
            try {
                val page = ws.source.list(p, null, refresh)
                if (my != gen) return@launch
                raw = page.items
                next = page.next
                ws.noteRemoteStorages(page.items)
                ws.cache.put(p, page.items, page.next)
                selected.retainAll(page.items.map { it.path }.toSet())
            } catch (e: kotlinx.coroutines.CancellationException) {
                throw e
            } catch (e: Throwable) {
                if (my == gen) error = errorText(e)
            } finally {
                slowJob.cancel()
                if (my == gen) {
                    phase = LoadPhase.IDLE
                    slow = false
                }
            }
        }
    }

    /** 取消读取（「仍在读取」时）。 */
    fun cancelLoad() {
        gen++
        job?.cancel()
        phase = LoadPhase.IDLE
        slow = false
        if (raw.isEmpty()) canceled = true
    }

    fun loadMore() {
        val c = next ?: return
        if (loadingMore || searchResults != null) return
        loadingMore = true
        val p = path
        ws.scope.launch {
            try {
                val page = ws.source.list(p, c, false)
                if (p == path) {
                    raw = raw + page.items
                    next = page.next
                    ws.cache.put(p, raw, next)
                }
            } catch (_: Throwable) {
            } finally {
                loadingMore = false
            }
        }
    }

    fun search(q: String) {
        val query = q.trim()
        if (query.isEmpty()) {
            clearSearch(); return
        }
        searchQuery = query
        job?.cancel()
        val my = ++gen
        phase = LoadPhase.SKELETON
        error = null
        job = ws.scope.launch {
            try {
                val glob = if (query.contains('*') || query.contains('?')) query else "*$query*"
                val r = ws.source.find(path, glob).items
                if (my == gen) searchResults = r
            } catch (e: kotlinx.coroutines.CancellationException) {
                throw e
            } catch (e: Throwable) {
                if (my == gen) error = errorText(e)
            } finally {
                if (my == gen) phase = LoadPhase.IDLE
            }
        }
    }

    fun clearSearch() {
        if (searchQuery == null) return
        searchQuery = null
        searchResults = null
        if (phase != LoadPhase.IDLE) load()
    }

    // ---- 视图：每个目录记住自己的视图、排序与卡片大小 ----

    fun setMode(m: ViewMode) = remember(view.copy(mode = m))
    fun setSort(o: SortOrder) = remember(view.copy(sort = o))

    /** 双指缩放过程中只改显示，松手后 [commitCardSize] 再保存。 */
    fun previewCardSize(v: Int) {
        view = view.copy(cardSize = CardSizes.clamp(v))
    }

    fun commitCardSize() = remember(view)
    fun setCardSize(v: Int) = remember(view.copy(cardSize = CardSizes.clamp(v)))

    private fun remember(v: DirView) {
        view = v
        if (hasStorage) ws.memory.remember(path, v)
    }

    // ---- 选择 ----

    fun toggle(e: Entry) {
        if (e.isStorage) return
        if (e.path in selected) selected.remove(e.path) else selected.add(e.path)
    }

    fun selectAll() {
        selected.clear()
        selected.addAll(items.filter { !it.isStorage }.map { it.path })
    }

    fun selectedEntries(): List<Entry> = items.filter { it.path in selected }

    /** 测试用：直接放入内容（截图自测）。 */
    internal fun setForTest(items: List<Entry>, phase: LoadPhase = LoadPhase.IDLE, slow: Boolean = false, error: String? = null) {
        gen++
        job?.cancel()
        raw = items
        this.phase = phase
        this.slow = slow
        this.error = error
    }
}

/**
 * 文件页的全部状态：侧栏的存储、一到两个浏览窗格（平板横屏 / 折叠屏展开可左右分屏）、应用内剪贴板。
 * 与安卓无关（界面测试里用假的 [DirSource] 与内存存储构造）。
 */
class Workspace(
    val scope: CoroutineScope,
    val source: DirSource,
    private val store: KeyValueStore,
    val appearance: () -> Appearance,
) {
    val cache = DirCache()
    val memory = ViewMemory(store)

    var storages by mutableStateOf<List<Entry>>(emptyList())
        private set
    var storagesLoaded by mutableStateOf(false)
        private set
    var storagesError by mutableStateOf<String?>(null)
        private set
    val quotas = mutableStateMapOf<String, Quota>()
    val bucketCounts = mutableStateMapOf<String, Int>()

    val panes = mutableStateListOf<BrowserPane>()
    var focused by mutableIntStateOf(0)
        private set
    val split get() = panes.size > 1
    val pane: BrowserPane get() = panes[focused.coerceIn(0, panes.size - 1)]

    var clip by mutableStateOf<AppClip?>(null)

    init {
        val saved = store.get(SESSION)?.split('\n')?.filter { it.isNotBlank() }.orEmpty()
        panes.add(BrowserPane(this, saved.getOrNull(0) ?: "/"))
        if (saved.size > 1) panes.add(BrowserPane(this, saved[1]))
        focused = store.get(FOCUSED)?.toIntOrNull()?.coerceIn(0, panes.size - 1) ?: 0
    }

    fun defaultView() = DirView(appearance().defaultView, SortOrder(), appearance().defaultCardSize)

    fun driverOf(storage: String): String = storages.firstOrNull { it.name == storage }?.driver.orEmpty()

    /** 驱动 ID → 链接能力；null 表示还没读到或旧服务器（见 [LinkCaps.table]）。 */
    var linkTable by mutableStateOf<Map<String, Set<String>>?>(null)
        private set

    /** 远程服务器下各存储在远程那边的驱动 ID（键 /远程服务器名/存储名）。 */
    val remoteDrivers = mutableStateMapOf<String, String>()

    /** 列出过远程服务器这一层时记下其中存储的驱动。 */
    fun noteRemoteStorages(items: List<Entry>) {
        for (e in items) {
            if (e.kind == "storage" && e.driver.isNotEmpty() && Paths.normalize(e.path).trim('/').count { it == '/' } == 1) {
                remoteDrivers[Paths.normalize(e.path)] = e.driver
            }
        }
    }

    /** 路径所在存储的链接能力（远程服务器下的存储按远程那边的驱动 ID 查驱动表）。 */
    fun linkCaps(path: String): LinkCaps.Caps = LinkCaps.of(LinkCaps.driverFor(path, storages, remoteDrivers), linkTable)

    /** 「我的分享」入口是否显示。 */
    val showMyShares: Boolean get() = LinkCaps.showMyShares(storages, linkTable)

    /** 路径在远程服务器下、还不知道那个存储的驱动时，列一次远程服务器这一层。 */
    suspend fun ensureRemoteDriver(path: String) {
        val key = LinkCaps.remoteKey(path, storages) ?: return
        if (key in remoteDrivers) return
        runCatching { source.list(Paths.parent(key), null, false).items }.getOrNull()?.let { noteRemoteStorages(it) }
    }

    private var driversLoaded = false

    private fun loadDrivers() {
        if (driversLoaded) return
        driversLoaded = true
        scope.launch {
            val d = runCatching { source.drivers() }.getOrNull()
            if (d == null) driversLoaded = false else linkTable = LinkCaps.table(d)
        }
    }

    fun focus(i: Int) {
        if (i in panes.indices && i != focused) {
            focused = i
            store.put(FOCUSED, i.toString())
        }
    }

    /** 读存储列表（根目录），并在后台补每个存储的容量与账号型存储的桶数。 */
    fun loadStorages(refresh: Boolean = false) {
        scope.launch {
            try {
                val list = source.list("/", null, refresh).items.filter { it.isStorage }
                storages = list
                loadDrivers()
                storagesError = null
                storagesLoaded = true
                // 窗格还没进任何存储，或所在存储已经没了：进第一个存储上次打开的目录
                panes.forEach { p ->
                    if (!p.hasStorage || list.none { it.name == p.storage }) {
                        val first = list.firstOrNull()
                        if (first != null) p.open(memory.lastDir(first.name), push = false) else p.open("/", push = false)
                    } else if (p.phase == LoadPhase.IDLE && p.raw.isEmpty() && p.error == null) p.load()
                }
                for (s in list) {
                    if (s.needsLogin) continue
                    if (Storages.isAccount(s.driver)) launch {
                        runCatching { source.list("/${s.name}", null, false).items.count { it.isDir } }.getOrNull()?.let { bucketCounts[s.name] = it }
                    } else if (s.kind == "storage") launch {
                        runCatching { source.quota("/${s.name}") }.getOrNull()?.takeIf { it.total > 0 }?.let { quotas[s.name] = it }
                    }
                }
            } catch (e: kotlinx.coroutines.CancellationException) {
                throw e
            } catch (e: Throwable) {
                storagesError = errorText(e)
                storagesLoaded = true
            }
        }
    }

    /** 点侧栏的存储：在窗格 [index]（默认有焦点的那个）切到该存储上次打开的目录。 */
    fun openStorage(name: String, index: Int = focused) {
        val i = index.coerceIn(0, panes.size - 1)
        focus(i)
        panes[i].open(memory.lastDir(name))
    }

    /** 左右分屏开关：打开时右侧复制当前位置，关闭时保留有焦点的窗格。 */
    fun toggleSplit() {
        if (split) {
            val keep = pane
            panes.retainAll { it === keep }
            focused = 0
        } else {
            val p = BrowserPane(this, pane.path)
            panes.add(p)
            focused = 1
            p.load()
        }
        store.put(FOCUSED, focused.toString())
        saveSession()
    }

    /** 关闭或退出后重开恢复窗格位置。 */
    fun saveSession() {
        store.put(SESSION, panes.joinToString("\n") { it.path })
    }

    fun columns(ctx: ListContext): ColumnLayout = ColumnLayout.decode(store.get("columns_${ctx.name}"), ctx)
    fun setColumns(ctx: ListContext, c: ColumnLayout) {
        store.put("columns_${ctx.name}", c.encode())
        columnsVersion++
    }

    /** 列设置变化时让表格重组。 */
    var columnsVersion by mutableIntStateOf(0)
        private set

    /** 目录有变化（内核 fs.changed 事件或本端操作后）：作废缓存，正在看它的窗格静默刷新。 */
    fun onDirChanged(dir: String) {
        val d = Paths.normalize(dir)
        cache.invalidate(d)
        panes.forEach { if (Paths.normalize(it.path) == d && it.searchQuery == null) it.load(quiet = true) }
    }

    fun onStoragesChanged() {
        loadStorages()
    }

    // ---- 文件操作 ----

    suspend fun mkdir(p: BrowserPane, name: String) {
        source.mkdir(Paths.join(p.path, name))
        onDirChanged(p.path)
    }

    suspend fun rename(e: Entry, name: String) {
        source.rename(e.path, name)
        onDirChanged(Paths.parent(e.path))
    }

    suspend fun deleteInfo(paths: List<String>): DeleteInfo = source.deleteInfo(paths)

    /** 逐个删除；permanent 为 true 时彻底删除，不进回收站。 */
    suspend fun delete(paths: List<String>, permanent: Boolean = false) {
        for (x in paths) source.remove(x, permanent)
        panes.forEach { it.selected.removeAll(paths) }
        paths.map { Paths.parent(it) }.toSet().forEach { onDirChanged(it) }
    }

    /** 复制 / 移动若干项到目录 dst；返回转成内核传输任务的个数。 */
    suspend fun transfer(move: Boolean, paths: List<String>, dst: String, conflict: String = "rename"): Int {
        var tasks = 0
        for (x in paths) if (source.transfer(move, x, Paths.join(dst, Paths.name(x)), conflict) != null) tasks++
        afterTransfer(move, paths, dst)
        return tasks
    }

    /**
     * 「粘贴到这里」：按计划逐项复制 / 移动，冲突项用各自选定的处理方式（[conflictOf]），其余用「保留两者」。
     * 返回 (完成的项数, 转成传输任务的项数)。剪切粘贴后清空剪贴板。
     */
    suspend fun paste(ops: List<Paste.Op>, move: Boolean, dst: String, conflictOf: (Paste.Op) -> String?): Pair<Int, Int> {
        var done = 0
        var tasks = 0
        for (op in ops) {
            val c = conflictOf(op) ?: continue
            if (source.transfer(move, op.src, op.dst, c) != null) tasks++
            done++
        }
        if (move) clip = null
        afterTransfer(move, ops.map { it.src }, dst)
        return done to tasks
    }

    private fun afterTransfer(move: Boolean, paths: List<String>, dst: String) {
        panes.forEach { it.selected.clear() }
        onDirChanged(dst)
        if (move) paths.map { Paths.parent(it) }.toSet().forEach { onDirChanged(it) }
    }

    private companion object {
        const val SESSION = "session_panes"
        const val FOCUSED = "session_focused"
    }
}
