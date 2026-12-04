package cn.lemonit.lemunidrive.ui.storages

import android.annotation.SuppressLint
import android.content.ActivityNotFoundException
import android.content.Intent
import android.graphics.Bitmap
import android.os.Message
import android.view.ViewGroup
import android.webkit.CookieManager
import android.webkit.WebChromeClient
import android.webkit.WebResourceRequest
import android.webkit.WebStorage
import android.webkit.WebView
import android.webkit.WebViewClient
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Close
import androidx.compose.material.icons.outlined.Lock
import androidx.compose.material.icons.outlined.LockOpen
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import cn.lemonit.lemunidrive.R
import cn.lemonit.lemunidrive.logic.WebLogin
import cn.lemonit.lemunidrive.ui.theme.StatusColors
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.serialization.json.JsonObject
import java.time.Instant
import kotlin.coroutines.resume

/**
 * 内嵌官方登录页（docs/drivers.md §3.2，安卓）：用户在网盘官方页面里用任意方式登录（账号密码、短信、扫码、第三方），
 * 人机验证由用户自己完成。客户端只做两件事：判定是否已登录成功、读出凭据——不注入其他脚本、不自动填写、不点击。
 *
 * 会话隔离：安卓 WebView 的 Cookie 是整个 App 共用的（本 App 没有别处用 WebView），登录前后都清空 Cookie 与网页存储。
 * 第三方登录：允许第三方 Cookie；window.open 的弹窗在同一界面里叠一层子 WebView；拉起其他 App 的地址交给系统。
 * 取到的 Cookie / 令牌只经内存交给内核（onResult），不写日志、不落盘。
 */
@SuppressLint("SetJavaScriptEnabled")
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun WebLoginDialog(spec: WebLogin.Spec, onResult: (JsonObject) -> Unit, onCancel: (timeout: Boolean) -> Unit) {
    val ctx = LocalContext.current
    val scope = rememberCoroutineScope()
    var url by remember { mutableStateOf(spec.url) }
    var progress by remember { mutableFloatStateOf(0f) }
    var collecting by remember { mutableStateOf(false) }
    var main by remember { mutableStateOf<WebView?>(null) }
    var popup by remember { mutableStateOf<WebView?>(null) }
    var finished by remember { mutableStateOf(false) }
    val pageLoaded = remember { mutableStateOf(CompletableDeferred<Unit>()) }
    val deadline = remember { spec.deadline(Instant.now()) }

    fun clearSession() {
        val cm = CookieManager.getInstance()
        cm.removeAllCookies(null)
        cm.flush()
        WebStorage.getInstance().deleteAllData()
    }

    // 登录前清空，等清完再打开登录页（removeAllCookies 是异步的）
    var ready by remember { mutableStateOf(false) }
    LaunchedEffect(Unit) {
        suspendCancellableCoroutine { c -> CookieManager.getInstance().removeAllCookies { if (c.isActive) c.resume(Unit) } }
        CookieManager.getInstance().flush()
        WebStorage.getInstance().deleteAllData()
        ready = true
    }

    fun readCookies(urls: List<String>) = WebLogin.readCookies(urls) { CookieManager.getInstance().getCookie(it) }

    suspend fun evalJs(w: WebView, js: String): String? = suspendCancellableCoroutine { c ->
        w.evaluateJavascript(js) { raw -> if (c.isActive) c.resume(WebLogin.scriptResult(raw)) }
    }

    /** 判定成功后：依次打开 after_urls 拿补充 Cookie，再按 cookie_domains 收集并提交。 */
    suspend fun complete(w: WebView, result: String) {
        if (finished) return
        finished = true
        collecting = true
        for (u in spec.afterUrls) {
            val d = CompletableDeferred<Unit>()
            pageLoaded.value = d
            w.loadUrl(u)
            withTimeoutOrNull(20_000) { d.await() }
        }
        CookieManager.getInstance().flush()
        val cookies = WebLogin.collect(readCookies(spec.readUrls(w.url)), spec.cookieDomains)
        val inputs = WebLogin.pollInputs(cookies, result, w.url ?: url)
        onResult(inputs)
    }

    suspend fun check() {
        val w = main ?: return
        if (finished) return
        if (spec.successCookies.isNotEmpty() && WebLogin.cookiesSatisfied(spec.successCookies, readCookies(spec.ruleUrls(w.url)))) {
            complete(w, ""); return
        }
        if (spec.successJs.isNotEmpty()) {
            val r = evalJs(w, spec.successJs)
            if (r != null) complete(w, r)
        }
    }

    // 每秒检查一次，并在超时后关闭
    LaunchedEffect(main) {
        if (main == null) return@LaunchedEffect
        while (!finished) {
            if (Instant.now().isAfter(deadline)) {
                finished = true
                onCancel(true)
                return@LaunchedEffect
            }
            check()
            delay(1000)
        }
    }

    DisposableEffect(Unit) {
        onDispose {
            popup?.destroy()
            main?.let { it.stopLoading(); it.destroy() }
            clearSession()
        }
    }

    fun configure(w: WebView, isPopup: Boolean) {
        w.layoutParams = ViewGroup.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT)
        w.settings.apply {
            javaScriptEnabled = true
            domStorageEnabled = true
            javaScriptCanOpenWindowsAutomatically = true
            setSupportMultipleWindows(true)
            loadWithOverviewMode = true
            useWideViewPort = true
            allowFileAccess = false
            allowContentAccess = false
            if (spec.userAgent.isNotEmpty()) userAgentString = spec.userAgent
        }
        CookieManager.getInstance().setAcceptCookie(true)
        CookieManager.getInstance().setAcceptThirdPartyCookies(w, true)
        w.webViewClient = object : WebViewClient() {
            override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean {
                val u = request.url
                val sc = u.scheme?.lowercase()
                if (sc == "http" || sc == "https") return false
                if (sc == "javascript" || sc == "file" || sc == "content" || sc == "data") return true
                // 第三方登录拉起对应 App（微信、支付宝等），交给系统
                try {
                    ctx.startActivity(Intent(Intent.ACTION_VIEW, u).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
                } catch (_: ActivityNotFoundException) {
                }
                return true
            }

            override fun onPageStarted(view: WebView, u: String?, favicon: Bitmap?) {
                if (!isPopup) u?.let { url = it }
            }

            override fun onPageFinished(view: WebView, u: String?) {
                if (!isPopup) {
                    u?.let { url = it }
                    pageLoaded.value.complete(Unit)
                }
                scope.launch { check() }
            }
        }
        w.webChromeClient = object : WebChromeClient() {
            override fun onProgressChanged(view: WebView, newProgress: Int) {
                if (!isPopup) progress = newProgress / 100f
            }

            override fun onCreateWindow(view: WebView, isDialog: Boolean, isUserGesture: Boolean, resultMsg: Message): Boolean {
                val child = WebView(view.context)
                configure(child, true)
                popup?.destroy()
                popup = child
                (resultMsg.obj as WebView.WebViewTransport).webView = child
                resultMsg.sendToTarget()
                return true
            }

            override fun onCloseWindow(window: WebView) {
                if (window == popup) {
                    popup = null
                    window.destroy()
                    scope.launch { check() }
                }
            }
        }
    }

    Dialog(onDismissRequest = { if (!collecting) onCancel(false) }, properties = DialogProperties(usePlatformDefaultWidth = false, dismissOnClickOutside = false)) {
        Surface(Modifier.fillMaxSize(), color = MaterialTheme.colorScheme.surface) {
            Column(Modifier.fillMaxSize()) {
                TopAppBar(
                    navigationIcon = {
                        IconButton(onClick = {
                            if (popup != null) { popup?.destroy(); popup = null } else { finished = true; onCancel(false) }
                        }) { Icon(Icons.Outlined.Close, stringResource(R.string.common_close)) }
                    },
                    title = {
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            val https = WebLogin.isHttps(popup?.url ?: url)
                            Icon(
                                if (https) Icons.Outlined.Lock else Icons.Outlined.LockOpen, null, modifier = Modifier.size(16.dp),
                                tint = if (https) StatusColors.success else MaterialTheme.colorScheme.error,
                            )
                            Text(
                                WebLogin.displayHost(popup?.url ?: url), style = MaterialTheme.typography.titleSmall,
                                maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.padding(start = 6.dp),
                            )
                        }
                    },
                )
                if (progress in 0.01f..0.99f) LinearProgressIndicator(progress = { progress }, modifier = Modifier.fillMaxWidth())
                Box(Modifier.weight(1f).fillMaxWidth()) {
                    if (!ready) CircularProgressIndicator(Modifier.align(Alignment.Center))
                    else AndroidView(
                        factory = { c ->
                            WebView(c).also { w ->
                                configure(w, false)
                                main = w
                                w.loadUrl(spec.url)
                            }
                        },
                        modifier = Modifier.fillMaxSize(),
                    )
                    popup?.let { p ->
                        key(p) { AndroidView(factory = { (p.parent as? ViewGroup)?.removeView(p); p }, modifier = Modifier.fillMaxSize()) }
                    }
                    if (collecting) {
                        Surface(Modifier.fillMaxSize(), color = MaterialTheme.colorScheme.surface.copy(alpha = 0.92f)) {
                            Column(Modifier.fillMaxSize(), horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = androidx.compose.foundation.layout.Arrangement.Center) {
                                CircularProgressIndicator()
                                Text(stringResource(R.string.login_verifying), modifier = Modifier.padding(top = 12.dp))
                            }
                        }
                    }
                }
            }
        }
    }
}

/**
 * 本机能否内嵌官方登录页：系统里要有可用的 WebView 实现（个别精简系统或被停用时没有）。
 * 不能时登录方式下拉里不出现 webview_modes 的方式（docs/drivers.md §3.1）。
 */
fun webViewAvailable(ctx: android.content.Context): Boolean = runCatching {
    android.webkit.WebView.getCurrentWebViewPackage() != null &&
        ctx.packageManager.hasSystemFeature(android.content.pm.PackageManager.FEATURE_WEBVIEW)
}.getOrDefault(false)
