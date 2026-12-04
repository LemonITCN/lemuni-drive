package cn.lemonit.lemunidrive

import cn.lemonit.lemunidrive.core.DriverInfo
import cn.lemonit.lemunidrive.core.LenientJson
import cn.lemonit.lemunidrive.logic.DriverForm
import cn.lemonit.lemunidrive.logic.DriverForm.FieldError
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/** 与 Web 的 lib/driverForm.test.ts 同一套规则。 */
class DriverFormTest {
    private val driver = DriverInfo.from(
        LenientJson.parseToJsonElement(
            """
            {"id":"baidu","name":"百度网盘","name_en":"Baidu","group":"netdisk",
             "auth":{"modes":["web_qrcode","web_login","paste_cookie"],"mode_field":"login_mode","webview_modes":["web_login"]},
             "fields":[
              {"key":"login_mode","label":"登录方式","label_en":"Sign-in","type":"select","options":[
                {"value":"web_qrcode","label":"扫码","label_en":"QR"},{"value":"web_login","label":"官方登录页","label_en":"Page"},
                {"value":"paste_cookie","label":"粘贴 Cookie","label_en":"Cookie"},{"value":"open","label":"开放平台","label_en":"Open"}]},
              {"key":"cookie","label":"Cookie","label_en":"Cookie","type":"password","secret":true,"from_auth":true,"required":true,
               "show_if":{"login_mode":["web_qrcode","web_login","paste_cookie"]}},
              {"key":"app_key","label":"AppKey","label_en":"AppKey","type":"text","required":true,"show_if":{"login_mode":"open"}},
              {"key":"root","label":"根目录","label_en":"Root","type":"text","default":"/"},
              {"key":"endpoint","label":"端点","label_en":"Endpoint","type":"text","endpoint":true},
              {"key":"secret","label":"密钥","label_en":"Secret","type":"password","secret":true,"required":true,"show_if":{"login_mode":"open"}},
              {"key":"part","label":"分片","label_en":"Part","type":"number","advanced":true},
              {"key":"fast","label":"秒传","label_en":"Fast","type":"bool","default":true}
             ]}
            """,
        ),
    )
    private val fields = driver.fields

    @Test
    fun defaultsAndVisibility() {
        val v = DriverForm.initialValues(fields)
        assertEquals("web_qrcode", v["login_mode"])
        assertEquals("/", v["root"])
        assertEquals(true, v["fast"])
        assertEquals("", v["cookie"])
        val vis = DriverForm.visibleFields(fields, v).map { it.key }
        assertTrue("cookie" in vis)
        assertFalse("app_key" in vis)
        v["login_mode"] = "open"
        val vis2 = DriverForm.visibleFields(fields, v).map { it.key }
        assertTrue("app_key" in vis2 && "secret" in vis2)
        assertFalse("cookie" in vis2)
    }

    @Test
    fun interactiveAuthByMode() {
        val v = DriverForm.initialValues(fields)
        assertTrue(DriverForm.needsInteractiveAuth(driver.auth, fields, v))
        v["login_mode"] = "open"
        assertFalse(DriverForm.needsInteractiveAuth(driver.auth, fields, v))
        assertEquals(listOf("web_login"), driver.auth!!.webviewModes)
    }

    @Test
    fun createSkipsFromAuthAndValidates() {
        val v = DriverForm.initialValues(fields)
        v["part"] = "abc"
        val b = DriverForm.build(fields, v, edit = false)
        assertEquals(FieldError.NUMBER, b.errors["part"])
        assertFalse("cookie" in b.errors) // from_auth：由登录写入
        v["part"] = "8"
        v["login_mode"] = "open"
        val b2 = DriverForm.build(fields, v, edit = false)
        assertEquals(FieldError.REQUIRED, b2.errors["app_key"])
        assertEquals(FieldError.REQUIRED, b2.errors["secret"])
        v["app_key"] = " k "
        v["secret"] = "s"
        val b3 = DriverForm.build(fields, v, edit = false)
        assertTrue(b3.errors.isEmpty())
        assertEquals("k", b3.config["app_key"])
        assertEquals(8L, b3.config["part"])
        assertEquals(true, b3.config["fast"])
        assertEquals("open", b3.config["login_mode"])
    }

    @Test
    fun editOnlyChangedAndSecretsKept() {
        val original = LenientJson.parseToJsonElement(
            """{"login_mode":"open","app_key":"k","secret":{"set":true},"root":"/","endpoint":"a.example.com","fast":true}""",
        ).jsonObject
        val v = DriverForm.initialValues(fields, original)
        assertEquals("", v["secret"])
        assertEquals("k", v["app_key"])
        val b = DriverForm.build(fields, v, edit = true, original = original)
        assertTrue(b.errors.isEmpty())
        assertTrue(b.config.isEmpty())
        v["root"] = "/data"
        assertEquals(mapOf<String, Any?>("root" to "/data"), DriverForm.build(fields, v, edit = true, original = original).config)
        // 改了端点：已设置的密钥必须重新输入
        v["endpoint"] = "b.example.com"
        assertTrue(DriverForm.endpointChanged(fields, v, original))
        assertEquals(FieldError.REENTER, DriverForm.build(fields, v, edit = true, original = original).errors["secret"])
        v["secret"] = "new"
        val b2 = DriverForm.build(fields, v, edit = true, original = original)
        assertEquals("new", b2.config["secret"])
        assertEquals("b.example.com", b2.config["endpoint"])
    }

    @Test
    fun authPrefillOnlyPlainVisible() {
        val v = DriverForm.initialValues(fields)
        v["login_mode"] = "web_login"
        v["cookie"] = "should-not-leak"
        val p = DriverForm.authPrefill(fields, v)
        assertEquals("web_login", p["login_mode"])
        assertFalse("cookie" in p)
        assertEquals("/", p["root"])
    }

    @Test
    fun storageNames() {
        assertTrue(DriverForm.validStorageName("百度网盘"))
        assertTrue(DriverForm.validStorageName("oss-prod_1.2"))
        assertFalse(DriverForm.validStorageName("a b"))
        assertFalse(DriverForm.validStorageName(".."))
        assertFalse(DriverForm.validStorageName(""))
        assertFalse(DriverForm.validStorageName("x".repeat(65)))
    }

    @Suppress("unused")
    private fun obj(s: String): JsonObject = LenientJson.parseToJsonElement(s).jsonObject
}
