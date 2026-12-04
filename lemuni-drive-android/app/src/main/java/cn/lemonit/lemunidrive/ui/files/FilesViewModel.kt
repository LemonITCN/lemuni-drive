package cn.lemonit.lemunidrive.ui.files

import android.app.Application
import android.content.Context
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.lifecycle.AndroidViewModel
import androidx.lifecycle.viewModelScope
import cn.lemonit.lemunidrive.core.Entry
import cn.lemonit.lemunidrive.core.Kernel
import cn.lemonit.lemunidrive.core.Quota
import cn.lemonit.lemunidrive.core.find
import cn.lemonit.lemunidrive.core.list
import cn.lemonit.lemunidrive.core.mkdir
import cn.lemonit.lemunidrive.core.quota
import cn.lemonit.lemunidrive.core.remove
import cn.lemonit.lemunidrive.core.rename
import cn.lemonit.lemunidrive.core.str
import cn.lemonit.lemunidrive.core.get
import cn.lemonit.lemunidrive.core.transfer
import cn.lemonit.lemunidrive.logic.EntrySort
import cn.lemonit.lemunidrive.logic.Paths
import cn.lemonit.lemunidrive.logic.SortKey
import cn.lemonit.lemunidrive.logic.SortOrder
import cn.lemonit.lemunidrive.transfer.TasksRepo
import cn.lemonit.lemunidrive.ui.common.errorText
import cn.lemonit.lemunidrive.ui.common.io
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

/** 文件页的状态：当前目录、分页、排序、视图、多选、搜索。 */
class FilesViewModel(app: Application) : AndroidViewModel(app) {
    private val prefs = app.getSharedPreferences("ui", Context.MODE_PRIVATE)

    var path by mutableStateOf("/")
        private set
    var raw by mutableStateOf<List<Entry>>(emptyList())
        private set
    var loading by mutableStateOf(false)
        private set
    var loadingMore by mutableStateOf(false)
        private set
    var error by mutableStateOf<String?>(null)
        private set
    var next by mutableStateOf<String?>(null)
        private set
    var quota by mutableStateOf<Quota?>(null)
        private set

    var grid by mutableStateOf(prefs.getBoolean("grid", false))
        private set
    var sort by mutableStateOf(SortOrder(runCatching { SortKey.valueOf(prefs.getString("sort", "NAME")!!) }.getOrDefault(SortKey.NAME), prefs.getBoolean("asc", true)))
        private set

    val selected = mutableStateListOf<String>()
    val selecting get() = selected.isNotEmpty()

    var searchQuery by mutableStateOf<String?>(null)
        private set
    var searchResults by mutableStateOf<List<Entry>?>(null)
        private set

    /** 当前预览的文件（平板右侧窗格 / 手机全屏）。 */
    var preview by mutableStateOf<Entry?>(null)

    val items: List<Entry> get() = EntrySort.sort(searchResults ?: raw, sort)

    private var loadJob: Job? = null

    init {
        viewModelScope.launch {
            Kernel.events.collect { ev ->
                if (ev.type == "fs.changed") {
                    val dir = ev.data["path"].str
                    if (Paths.normalize(dir) == Paths.normalize(path) && searchResults == null) {
                        delay(300)
                        reload(quiet = true)
                    }
                }
                if (ev.type == "storage.status" && Paths.isRoot(path)) reload(quiet = true)
            }
        }
    }

    fun open(p: String) {
        val n = Paths.normalize(p)
        if (n != path) {
            path = n
            raw = emptyList()
            selected.clear()
            clearSearch()
            quota = null
        }
        reload()
    }

    fun up(): Boolean {
        if (searchQuery != null) {
            clearSearch(); return true
        }
        if (selecting) {
            selected.clear(); return true
        }
        if (Paths.isRoot(path)) return false
        open(Paths.parent(path))
        return true
    }

    fun reload(quiet: Boolean = false, refresh: Boolean = false) {
        loadJob?.cancel()
        loadJob = viewModelScope.launch {
            if (!quiet) loading = true
            error = null
            try {
                val p = path
                val page = io { this.list(p, null, 500, refresh) }
                if (p != path) return@launch
                raw = page.items
                next = page.next
                selected.retainAll(page.items.map { it.path }.toSet())
                if (!Paths.isRoot(p) && quota == null) quota = runCatching { io { this.quota(p) } }.getOrNull()
            } catch (e: kotlinx.coroutines.CancellationException) {
                throw e
            } catch (e: Throwable) {
                error = errorText(e)
            } finally {
                loading = false
            }
        }
    }

    fun loadMore() {
        val c = next ?: return
        if (loadingMore || searchResults != null) return
        loadingMore = true
        viewModelScope.launch {
            try {
                val p = path
                val page = io { this.list(p, c, 500) }
                if (p == path) {
                    raw = raw + page.items
                    next = page.next
                }
            } catch (_: Throwable) {
            } finally {
                loadingMore = false
            }
        }
    }

    fun changeGrid(v: Boolean) {
        grid = v
        prefs.edit().putBoolean("grid", v).apply()
    }

    fun changeSort(o: SortOrder) {
        sort = o
        prefs.edit().putString("sort", o.key.name).putBoolean("asc", o.ascending).apply()
    }

    fun toggle(e: Entry) {
        if (e.isStorage) return
        if (e.path in selected) selected.remove(e.path) else selected.add(e.path)
    }

    fun selectAll() {
        selected.clear()
        selected.addAll(items.filter { !it.isStorage }.map { it.path })
    }

    fun selectedEntries(): List<Entry> = items.filter { it.path in selected }

    fun search(q: String) {
        val query = q.trim()
        if (query.isEmpty()) {
            clearSearch(); return
        }
        searchQuery = query
        loadJob?.cancel()
        loadJob = viewModelScope.launch {
            loading = true
            error = null
            try {
                val glob = if (query.contains('*') || query.contains('?')) query else "*$query*"
                searchResults = io { this.find(path, glob, limit = 500) }.items
            } catch (e: kotlinx.coroutines.CancellationException) {
                throw e
            } catch (e: Throwable) {
                error = errorText(e)
            } finally {
                loading = false
            }
        }
    }

    fun clearSearch() {
        searchQuery = null
        searchResults = null
    }

    suspend fun mkdir(name: String) {
        io { this.mkdir(Paths.join(path, name)) }
        reload(quiet = true)
    }

    suspend fun rename(e: Entry, name: String) {
        io { this.rename(e.path, name) }
        reload(quiet = true)
    }

    suspend fun delete(paths: List<String>) {
        for (p in paths) io { this.remove(p) }
        selected.clear()
        reload(quiet = true)
    }

    /** 复制 / 移动到目录 dst；返回转成内核传输任务的个数。 */
    suspend fun transfer(move: Boolean, paths: List<String>, dst: String): Int {
        var tasks = 0
        for (p in paths) {
            val t = io { this.transfer(move, p, Paths.join(dst, Paths.name(p)), "rename") }
            if (t != null) tasks++
        }
        selected.clear()
        if (tasks > 0) {
            TasksRepo.refresh()
            TasksRepo.pollWhileActive()
        }
        reload(quiet = true)
        return tasks
    }
}
