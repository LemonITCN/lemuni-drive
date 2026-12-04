package cn.lemonit.lemunidrive.ui.common

import cn.lemonit.lemunidrive.core.Api
import cn.lemonit.lemunidrive.core.ApiException
import cn.lemonit.lemunidrive.core.Kernel
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

/** 全局提示（底部 Snackbar），页面里不连续弹对话框。 */
object Toasts {
    private val _flow = MutableSharedFlow<String>(extraBufferCapacity = 16)
    val flow: SharedFlow<String> = _flow
    fun show(msg: String) {
        _flow.tryEmit(msg)
    }
}

/** 在 IO 线程调用内核接口。 */
suspend fun <T> io(block: Api.() -> T): T = withContext(Dispatchers.IO) { Kernel.api.block() }

fun errorText(e: Throwable): String = (e as? ApiException)?.message ?: e.message ?: e.javaClass.simpleName

/** 执行一个操作：失败时提示错误；成功提示 ok（可选）。 */
fun CoroutineScope.act(ok: String? = null, onError: ((Throwable) -> Unit)? = null, block: suspend () -> Unit) = launch {
    try {
        block()
        ok?.let { Toasts.show(it) }
    } catch (e: kotlinx.coroutines.CancellationException) {
        throw e
    } catch (e: Throwable) {
        if (onError != null) onError(e) else Toasts.show(errorText(e))
    }
}
