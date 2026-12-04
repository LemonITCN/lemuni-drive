package cn.lemonit.lemunidrive.ui.files

import android.app.Application
import android.content.Context
import androidx.lifecycle.AndroidViewModel
import androidx.lifecycle.viewModelScope
import cn.lemonit.lemunidrive.core.Kernel
import cn.lemonit.lemunidrive.core.str
import cn.lemonit.lemunidrive.core.get
import cn.lemonit.lemunidrive.logic.KeyValueStore
import cn.lemonit.lemunidrive.logic.Paths
import cn.lemonit.lemunidrive.ui.theme.AppearanceStore
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

/** SharedPreferences 做的键值存储。 */
class PrefsStore(ctx: Context, name: String) : KeyValueStore {
    private val p = ctx.getSharedPreferences(name, Context.MODE_PRIVATE)
    override fun get(key: String): String? = p.getString(key, null)
    override fun put(key: String, value: String?) {
        p.edit().apply { if (value == null) remove(key) else putString(key, value) }.apply()
    }
}

/** 文件页的状态持有者：一个 [Workspace]（侧栏存储 + 窗格 + 剪贴板），并把内核事件转给它。 */
class FilesViewModel(app: Application) : AndroidViewModel(app) {
    val ws = Workspace(viewModelScope, KernelSource, PrefsStore(app, "browser")) { AppearanceStore.state.value }

    init {
        ws.loadStorages()
        viewModelScope.launch {
            Kernel.events.collect { ev ->
                when (ev.type) {
                    "fs.changed" -> {
                        delay(300)
                        ws.onDirChanged(Paths.normalize(ev.data["path"].str))
                    }
                    "storage.status", "storage.added", "storage.removed", "storage.updated" -> ws.onStoragesChanged()
                }
            }
        }
    }
}
