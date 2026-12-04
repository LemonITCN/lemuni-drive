package cn.lemonit.lemunidrive

import cn.lemonit.lemunidrive.core.LenientJson
import cn.lemonit.lemunidrive.core.arr
import cn.lemonit.lemunidrive.core.get
import cn.lemonit.lemunidrive.core.str
import cn.lemonit.lemunidrive.logic.WebLogin
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.time.Instant

/** docs/drivers.md §3.2 在安卓上的读法：按 cookie_urls 逐个读、domain 填主机名、脚本结果要 JSON 解码。 */
class WebLoginTest {
    private val baidu = WebLogin.Spec.from(
        LenientJson.parseToJsonElement(
            """
            {"kind":"webview","expires_at":"2026-12-04T10:10:00Z","webview":{
              "url":"https://wappass.baidu.com/passport/?login",
              "success_cookies":[{"domain":"baidu.com","name":"BDUSS"}],
              "after_urls":["https://pan.baidu.com/disk/main","javascript:alert(1)"],
              "cookie_domains":["baidu.com"],
              "cookie_urls":["https://pan.baidu.com/","https://passport.baidu.com/","https://www.baidu.com/"],
              "timeout_sec":600}}
            """,
        ),
    )

    @Test
    fun parseSpec() {
        assertTrue(baidu.isValid)
        assertEquals(listOf("https://pan.baidu.com/disk/main"), baidu.afterUrls) // 非 http(s) 丢弃
        assertEquals(3, baidu.cookieUrls.size)
        assertEquals(Instant.parse("2026-12-04T10:10:00Z"), baidu.deadline(Instant.parse("2026-12-04T10:00:00Z")))
        assertEquals(Instant.parse("2026-12-04T10:05:00Z"), baidu.copy(timeoutSec = 300).deadline(Instant.parse("2026-12-04T10:00:00Z")))
        assertFalse(WebLogin.Spec.from(LenientJson.parseToJsonElement("""{"webview":{"url":"file:///etc/passwd","success_js":"1"}}""")).isValid)
        assertFalse(WebLogin.Spec.from(LenientJson.parseToJsonElement("""{"webview":{"url":"https://a.com/"}}""")).isValid)
    }

    @Test
    fun readUrls() {
        assertEquals(baidu.cookieUrls, baidu.readUrls("https://pan.baidu.com/x"))
        val noUrls = baidu.copy(cookieUrls = emptyList())
        assertEquals(
            listOf("https://baidu.com/", "https://pan.baidu.com/x", "https://pan.baidu.com/disk/main"),
            noUrls.readUrls("https://pan.baidu.com/x"),
        )
        assertTrue("https://baidu.com/" in baidu.ruleUrls(null))
    }

    @Test
    fun cookieParsingAndSuccess() {
        val jar = mapOf(
            "https://pan.baidu.com/" to "STOKEN=s1; BDUSS=b1; PANPSC=p",
            "https://passport.baidu.com/" to "PTOKEN=t; BDUSS=b1",
            "https://www.baidu.com/" to "BAIDUID=x; bad name=1; e=",
            "https://baidu.com/" to null,
        )
        val cookies = WebLogin.readCookies(baidu.ruleUrls("https://wappass.baidu.com/")) { jar[it] }
        assertTrue(WebLogin.cookiesSatisfied(baidu.successCookies, cookies))
        assertFalse(WebLogin.cookiesSatisfied(baidu.successCookies, cookies.filter { it.name != "BDUSS" }))
        assertFalse(WebLogin.cookiesSatisfied(emptyList(), cookies))
        // 空值不算
        assertFalse(WebLogin.cookiesSatisfied(listOf(WebLogin.CookieRule("baidu.com", "e")), WebLogin.parseCookieHeader("e=", "www.baidu.com")))

        val all = WebLogin.readCookies(baidu.readUrls(null)) { jar[it] }
        assertTrue(all.none { it.name.contains(' ') })
        assertEquals(setOf("pan.baidu.com", "passport.baidu.com", "www.baidu.com"), all.map { it.domain }.toSet())
        val kept = WebLogin.collect(all + WebLogin.Cookie("evil", "1", "evil.com"), baidu.cookieDomains)
        assertTrue(kept.none { it.domain == "evil.com" })
        assertTrue(WebLogin.collect(all, emptyList()).isEmpty())
    }

    @Test
    fun domainMatch() {
        assertTrue(WebLogin.domainMatches(".baidu.com", "baidu.com"))
        assertTrue(WebLogin.domainMatches("pan.baidu.com", "baidu.com"))
        assertFalse(WebLogin.domainMatches("notbaidu.com", "baidu.com"))
        assertFalse(WebLogin.domainMatches("", "baidu.com"))
    }

    @Test
    fun scriptResult() {
        assertNull(WebLogin.scriptResult(null))
        assertNull(WebLogin.scriptResult("null"))
        assertNull(WebLogin.scriptResult("\"\""))
        assertNull(WebLogin.scriptResult("42"))
        assertNull(WebLogin.scriptResult("{\"a\":1}"))
        assertEquals("{\"refresh_token\":\"r\"}", WebLogin.scriptResult("\"{\\\"refresh_token\\\":\\\"r\\\"}\""))
    }

    @Test
    fun pollInputs() {
        val j = WebLogin.pollInputs(listOf(WebLogin.Cookie("BDUSS", "v", "pan.baidu.com")), "res", "https://pan.baidu.com/")
        assertEquals("BDUSS", j["webview_cookies"].arr[0]["name"].str)
        assertEquals("pan.baidu.com", j["webview_cookies"].arr[0]["domain"].str)
        assertEquals("/", j["webview_cookies"].arr[0]["path"].str)
        assertEquals("res", j["webview_result"].str)
        assertEquals("https://pan.baidu.com/", j["webview_url"].str)
    }

    @Test
    fun hosts() {
        assertEquals("pan.baidu.com", WebLogin.displayHost("https://pan.baidu.com/a?b"))
        assertTrue(WebLogin.isHttps("HTTPS://a"))
        assertFalse(WebLogin.isHttps("http://a"))
        assertNull(WebLogin.webUrl("intent://x"))
    }
}
