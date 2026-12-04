package cn.lemonit.lemunidrive

import cn.lemonit.lemunidrive.core.Api
import cn.lemonit.lemunidrive.core.ApiException
import cn.lemonit.lemunidrive.core.HeaderCodec
import cn.lemonit.lemunidrive.core.RawResponse
import cn.lemonit.lemunidrive.core.Url
import cn.lemonit.lemunidrive.core.createToken
import cn.lemonit.lemunidrive.core.list
import cn.lemonit.lemunidrive.core.loginPoll
import cn.lemonit.lemunidrive.core.loginStart
import cn.lemonit.lemunidrive.core.PathGrant
import cn.lemonit.lemunidrive.core.parseJsonOrNull
import cn.lemonit.lemunidrive.core.get
import cn.lemonit.lemunidrive.core.str
import cn.lemonit.lemunidrive.core.bool
import cn.lemonit.lemunidrive.core.arr
import cn.lemonit.lemunidrive.logic.WebLogin
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Test

class ApiTest {
    @Test
    fun queryEncoding() {
        assertEquals("", Url.query(mapOf("a" to null, "b" to "", "c" to false)))
        assertEquals("?path=%2F%E7%99%BE%E5%BA%A6%2Fa%20b%2Bc&limit=5&refresh=1", Url.query(mapOf("path" to "/百度/a b+c", "limit" to 5, "refresh" to true)))
        assertEquals("/api/v1/fs/list?path=%2F", Url.api("/fs/list", mapOf("path" to "/")))
    }

    @Test
    fun headerCodec() {
        assertEquals("", HeaderCodec.encode(emptyMap()))
        val h = HeaderCodec.decode("""{"Content-Type":["application/json"],"X":"y"}""")
        assertEquals(listOf("application/json"), h["Content-Type"])
        assertEquals(listOf("y"), h["X"])
        assertTrue(HeaderCodec.decode("not json").isEmpty())
    }

    @Test
    fun everyCallDeclaresWebviewCapability() {
        val core = FakeCore()
        val api = Api(core)
        api.get("/info")
        api.post("/storages/login/start", parseJsonOrNull("{}"))
        assertTrue(core.requests.all { it.headers[Api.CLIENT_CAPS_HEADER] == "webview" })
        assertEquals("application/json", core.requests[1].headers["Content-Type"])
    }

    @Test
    fun errorsBecomeApiException() {
        val core = FakeCore()
        core.json = { RawResponse(409, emptyMap(), """{"error":{"code":"conflict","message":"已存在同名文件","detail":{"offset":12}}}""".toByteArray()) }
        try {
            Api(core).post("/fs/mkdir")
            fail()
        } catch (e: ApiException) {
            assertEquals(409, e.status)
            assertEquals("conflict", e.code)
            assertEquals("已存在同名文件", e.message)
            assertEquals("12", e.detail["offset"].str)
            assertFalse(e.retryable)
        }
        core.json = { RawResponse(503, emptyMap(), "".toByteArray()) }
        try {
            Api(core).get("/x")
            fail()
        } catch (e: ApiException) {
            assertEquals("http_503", e.code)
            assertTrue(e.retryable)
        }
    }

    @Test
    fun bridgeFailureIsUnavailable() {
        val core = object : cn.lemonit.lemunidrive.core.CoreBridge by FakeCore() {
            override fun call(method: String, path: String, headers: Map<String, String>, body: ByteArray?): RawResponse = throw IllegalStateException("内核没有运行")
        }
        try {
            Api(core).get("/info")
            fail()
        } catch (e: ApiException) {
            assertEquals(0, e.status)
            assertTrue(e.retryable)
        }
    }

    @Test
    fun listParsesPage() {
        val core = FakeCore()
        core.json = {
            RawResponse(200, emptyMap(), """{"items":[{"path":"/oss","name":"oss","is_dir":true,"kind":"storage","driver":"oss","status":"auth_expired"},
                {"path":"/oss/a.txt","name":"a.txt","is_dir":false,"size":5,"mod_time":"2026-12-04T10:00:00Z"}],"next_cursor":"c2"}""".toByteArray())
        }
        val p = Api(core).list("/", null, 10)
        assertEquals("c2", p.next)
        assertTrue(p.items[0].isStorage)
        assertTrue(p.items[0].needsLogin)
        assertEquals(5, p.items[1].size)
        assertEquals(1796378400000L, p.items[1].modTime!!.toEpochMilli())
        assertTrue(core.requests[0].path.startsWith("/api/v1/fs/list?path=%2F"))
    }

    @Test
    fun loginFlowBodies() {
        val core = FakeCore()
        core.json = { r ->
            if (r.path.endsWith("/login/start")) RawResponse(200, emptyMap(), """{"session":"s1","step":{"kind":"webview","webview":{"url":"https://pan.baidu.com/","success_cookies":[{"domain":"baidu.com","name":"BDUSS"}]}}}""".toByteArray())
            else RawResponse(200, emptyMap(), """{"step":{"kind":"done"}}""".toByteArray())
        }
        val api = Api(core)
        val (sid, step) = api.loginStart(null, "baidu", mapOf("login_mode" to "web_login"))
        assertEquals("s1", sid)
        assertEquals("webview", step.kind)
        val start = parseJsonOrNull(core.requests[0].body!!)
        assertEquals("baidu", start["driver"].str)
        assertEquals("web_login", start["config"]["login_mode"].str)
        assertEquals("/api/v1/storages/login/start", core.requests[0].path)

        val inputs = WebLogin.pollInputs(listOf(WebLogin.Cookie("BDUSS", "v", "pan.baidu.com")), "", "https://pan.baidu.com/")
        val done = api.loginPoll(7, sid, inputs)
        assertEquals("done", done.kind)
        assertEquals("/api/v1/storages/7/login/poll", core.requests[1].path)
        val body = parseJsonOrNull(core.requests[1].body!!)
        assertEquals("s1", body["session"].str)
        assertEquals("BDUSS", body["inputs"]["webview_cookies"].arr[0]["name"].str)
    }

    @Test
    fun tokenCreateNeverExpire() {
        val core = FakeCore()
        core.json = { RawResponse(201, emptyMap(), """{"token":"lmd_x","item":{"id":3,"name":"n","token_hint":"lmd_ab","scope":{"storages":[{"path":"/","perm":1}]}}}""".toByteArray()) }
        val (tok, item) = Api(core).createToken("n", "", listOf(PathGrant("/", "read")), manage = false, purge = false, expiresAt = null)
        assertEquals("lmd_x", tok)
        assertEquals("lmd_ab", item.prefix)
        assertEquals("read", item.storages[0].perm)
        val body = parseJsonOrNull(core.requests[0].body!!)
        assertTrue(body["never_expire"].bool)
        assertNull(body["expires_at"])
        assertNull(body["note"])
        assertEquals(0, body["scope"]["host_paths"].arr.size)
    }
}
