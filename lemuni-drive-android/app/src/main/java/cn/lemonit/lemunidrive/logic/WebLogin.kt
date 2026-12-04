package cn.lemonit.lemunidrive.logic

import cn.lemonit.lemunidrive.core.LenientJson
import cn.lemonit.lemunidrive.core.arr
import cn.lemonit.lemunidrive.core.get
import cn.lemonit.lemunidrive.core.int
import cn.lemonit.lemunidrive.core.parseTime
import cn.lemonit.lemunidrive.core.str
import cn.lemonit.lemunidrive.core.strings
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import java.net.URI
import java.time.Instant

/**
 * 内嵌官方登录页（AuthStep kind=webview，docs/drivers.md §3.2）在安卓上的纯逻辑：解析步骤、判定成功、
 * 按地址读 Cookie 后整理成 /login/poll 的 inputs。WebView 部分在界面里，这里不依赖 Android，便于 JVM 单元测试。
 *
 * 安卓 WebView 的 CookieManager.getCookie(url) 只返回「name=value; …」（含 HttpOnly，但没有 domain 等属性），
 * 所以按 cookie_urls 逐个读，每条的 domain 填该地址的主机名。凭据只在内存里交给内核，不写日志、不落盘。
 */
object WebLogin {
    data class CookieRule(val domain: String, val name: String)

    data class Spec(
        val url: String,
        val userAgent: String,
        val successCookies: List<CookieRule>,
        val successJs: String,
        val afterUrls: List<String>,
        val cookieDomains: List<String>,
        val cookieUrls: List<String>,
        val timeoutSec: Int,
        val expiresAt: Instant?,
    ) {
        /** 有地址，且至少有一种成功判定方式。 */
        val isValid get() = url.isNotEmpty() && (successCookies.isNotEmpty() || successJs.isNotEmpty())

        /** 登录页最晚何时关闭：timeout_sec 与 expires_at 取较早者；都没有时 15 分钟。 */
        fun deadline(start: Instant): Instant {
            var d = start.plusSeconds(if (timeoutSec > 0) timeoutSec.toLong() else 15 * 60L)
            if (expiresAt != null && expiresAt.isBefore(d)) d = expiresAt
            return d
        }

        /**
         * 要读 Cookie 的地址：cookie_urls；没有时用 cookie_domains 的 https://<域名>/ 加上登录页与 after_urls
         * （同一地址只读一次）。
         */
        fun readUrls(currentUrl: String?): List<String> {
            val out = LinkedHashSet<String>()
            if (cookieUrls.isNotEmpty()) out += cookieUrls
            else {
                cookieDomains.forEach { out += "https://${it.trimStart('.')}/" }
                currentUrl?.let { webUrl(it) }?.let { out += it }
                out += afterUrls
            }
            return out.toList()
        }

        /** 判定 success_cookies 时要读的地址：规则域名的根地址，加上 cookie_urls 与当前页。 */
        fun ruleUrls(currentUrl: String?): List<String> {
            val out = LinkedHashSet<String>()
            successCookies.forEach { out += "https://${it.domain.trimStart('.')}/" }
            out += cookieUrls
            currentUrl?.let { webUrl(it) }?.let { out += it }
            return out.toList()
        }

        companion object {
            fun from(step: JsonElement?): Spec {
                val w = step["webview"]
                return Spec(
                    url = webUrl(w["url"].str) ?: "",
                    userAgent = w["user_agent"].str.trim(),
                    successCookies = w["success_cookies"].arr.mapNotNull { r ->
                        val d = r["domain"].str
                        val n = r["name"].str
                        if (d.isEmpty() || n.isEmpty()) null else CookieRule(d, n)
                    },
                    successJs = w["success_js"].str.trim(),
                    afterUrls = w["after_urls"].strings.mapNotNull { webUrl(it) },
                    cookieDomains = w["cookie_domains"].strings.filter { it.isNotEmpty() },
                    cookieUrls = w["cookie_urls"].strings.mapNotNull { webUrl(it) },
                    timeoutSec = maxOf(0, w["timeout_sec"].int),
                    expiresAt = parseTime(step["expires_at"].str),
                )
            }
        }
    }

    /** 只接受 http / https 且有主机名的地址。 */
    fun webUrl(s: String): String? {
        val t = s.trim()
        val u = runCatching { URI(t) }.getOrNull() ?: return null
        val sc = u.scheme?.lowercase() ?: return null
        if ((sc != "https" && sc != "http") || u.host.isNullOrEmpty()) return null
        return t
    }

    fun host(url: String): String = runCatching { URI(url).host }.getOrNull().orEmpty()

    /** 地址栏显示：主机名与是否 HTTPS。 */
    fun displayHost(url: String?): String = url?.let { host(it).ifEmpty { it } }.orEmpty()

    fun isHttps(url: String?): Boolean = url?.trim()?.lowercase()?.startsWith("https://") == true

    data class Cookie(val name: String, val value: String, val domain: String, val path: String = "/")

    /** 解析 CookieManager.getCookie 的结果「a=1; b=2」。名字或值含非法字符的丢弃。 */
    fun parseCookieHeader(header: String?, domain: String): List<Cookie> {
        if (header.isNullOrBlank()) return emptyList()
        return header.split(';').mapNotNull { part ->
            val i = part.indexOf('=')
            if (i <= 0) return@mapNotNull null
            val name = part.substring(0, i).trim()
            val value = part.substring(i + 1).trim()
            if (name.isEmpty() || !validToken(name) || value.any { it == ';' || it.code < 0x20 || it.code == 0x7f }) null
            else Cookie(name, value, domain)
        }
    }

    private fun validToken(s: String) = s.none { it.isWhitespace() || it.code < 0x21 || it.code == 0x7f || it in "()<>@,;:\\\"/[]?={}" }

    /** Cookie 的域名是否属于 want 或其子域名（同内核 vfs.CookieDomainMatch）。 */
    fun domainMatches(cookieDomain: String, want: String): Boolean {
        val d = cookieDomain.trim().lowercase().trimStart('.')
        val w = want.trim().lowercase().trimStart('.')
        if (d.isEmpty() || w.isEmpty()) return false
        return d == w || d.endsWith(".$w")
    }

    /**
     * 按地址读出全部 Cookie：reader(url) 即 CookieManager.getCookie(url)；每条 domain 填地址主机名。
     * 同名同域只留一条。
     */
    fun readCookies(urls: List<String>, reader: (String) -> String?): List<Cookie> {
        val out = LinkedHashMap<String, Cookie>()
        for (u in urls) {
            val h = host(u)
            if (h.isEmpty()) continue
            for (c in parseCookieHeader(reader(u), h)) out[c.name + "\u0000" + c.domain.lowercase()] = c
        }
        return out.values.toList()
    }

    /** success_cookies 是否全部出现且值非空。没有 Cookie 判定条件时为 false。 */
    fun cookiesSatisfied(rules: List<CookieRule>, cookies: List<Cookie>): Boolean =
        rules.isNotEmpty() && rules.all { r -> cookies.any { it.name == r.name && it.value.isNotEmpty() && domainMatches(it.domain, r.domain) } }

    /** 只保留 cookie_domains 内的 Cookie；cookie_domains 为空时不提交 Cookie。 */
    fun collect(cookies: List<Cookie>, domains: List<String>): List<Cookie> =
        if (domains.isEmpty()) emptyList() else cookies.filter { c -> domains.any { domainMatches(c.domain, it) } }

    /**
     * evaluateJavascript 的回调值是 JSON 编码的结果：字符串要再解码一次；null / undefined / 非字符串一律视为未成功。
     */
    fun scriptResult(raw: String?): String? {
        if (raw.isNullOrBlank() || raw == "null" || raw == "undefined") return null
        val v = runCatching { LenientJson.parseToJsonElement(raw) }.getOrNull() as? JsonPrimitive ?: return null
        if (!v.isString) return null
        return v.content.trim().ifEmpty { null }
    }

    /** POST …/login/poll 的 inputs。会话 Cookie 不带 expires。 */
    fun pollInputs(cookies: List<Cookie>, result: String, url: String): JsonObject = JsonObject(
        mapOf(
            "webview_cookies" to JsonArray(cookies.map { c ->
                JsonObject(
                    mapOf(
                        "name" to JsonPrimitive(c.name), "value" to JsonPrimitive(c.value),
                        "domain" to JsonPrimitive(c.domain), "path" to JsonPrimitive(c.path),
                    ),
                )
            }),
            "webview_result" to JsonPrimitive(result),
            "webview_url" to JsonPrimitive(url),
        ),
    )
}
