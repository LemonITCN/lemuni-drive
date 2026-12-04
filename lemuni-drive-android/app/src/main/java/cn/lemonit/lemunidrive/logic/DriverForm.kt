package cn.lemonit.lemunidrive.logic

import cn.lemonit.lemunidrive.core.AuthInfo
import cn.lemonit.lemunidrive.core.DriverInfo
import cn.lemonit.lemunidrive.core.Field
import cn.lemonit.lemunidrive.core.bool
import cn.lemonit.lemunidrive.core.get
import cn.lemonit.lemunidrive.core.str
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull

/**
 * 驱动配置表单（vfs.DriverInfo.Fields）的纯逻辑，与 Web 的 lib/driverForm.ts 同一套规则：
 * 显示条件、初始值、校验、提交内容。界面不写死任何驱动的字段（docs/spec.md §6）。
 * 表单值统一为 String（文本、数字、下拉）或 Boolean（开关）。
 *
 * 安卓客户端能内嵌官方登录页（系统装有 WebView 时），这时不像 Web 那样隐藏 webview_modes 里的登录方式（docs/drivers.md §3.1）。
 * 表单规则见 docs/drivers.md §3.3 与 docs/desktop.md §6.1.1：from_auth 字段不画输入框，登录按钮紧跟登录方式。
 */
object DriverForm {
    enum class FieldError { REQUIRED, NUMBER, REENTER }

    fun isSecretSet(v: JsonElement?): Boolean = (v as? JsonObject)?.get("set").bool

    /** 字段默认值：bool 为 false，下拉为第一项，其余为空串。 */
    fun defaultOf(f: Field): Any {
        val d = f.default
        if (d != null && d !is JsonNull) {
            if (f.type == "bool") return (d as? JsonPrimitive)?.booleanOrNull ?: (d.str == "true")
            return d.str
        }
        return when {
            f.type == "bool" -> false
            f.type == "select" && f.options.isNotEmpty() -> f.options[0].value
            else -> ""
        }
    }

    private fun same(a: Any?, b: Any?): Boolean = asString(a) == asString(b)

    private fun asString(v: Any?): String = when (v) {
        null, JsonNull -> ""
        is JsonPrimitive -> v.content
        else -> v.toString()
    }

    /** 按 show_if 判断是否显示；条件值可以是数组（任一相等即可）。 */
    fun visible(f: Field, values: Map<String, Any?>, fields: List<Field>): Boolean {
        for ((k, want) in f.showIf) {
            val dep = fields.firstOrNull { it.key == k }
            val have = if (values.containsKey(k)) values[k] else dep?.let { defaultOf(it) }
            if (want is JsonArray) {
                if (want.none { same(it, have) }) return false
            } else if (!same(want, have)) return false
        }
        return true
    }

    fun visibleFields(fields: List<Field>, values: Map<String, Any?>) = fields.filter { visible(it, values, fields) }

    /** 初始值：编辑时取已有配置（密钥字段一律留空），否则取默认值。 */
    fun initialValues(fields: List<Field>, config: JsonObject? = null): MutableMap<String, Any?> {
        val out = LinkedHashMap<String, Any?>()
        for (f in fields) {
            val have = config?.get(f.key)
            out[f.key] = when {
                f.secret -> ""
                have != null && have !is JsonNull && !isSecretSet(have) ->
                    if (f.type == "bool") (have as? JsonPrimitive)?.booleanOrNull ?: (have.str == "true") else have.str
                else -> defaultOf(f)
            }
        }
        return out
    }

    private fun isEmpty(v: Any?) = v == null || (v is String && v.isBlank())

    /** 转成提交的值：bool → Boolean，number → Long/Double（非法为 NaN），其余字符串（非密钥去首尾空白）。 */
    private fun coerce(f: Field, v: Any?): Any? = when (f.type) {
        "bool" -> v == true || v == "true"
        "number" -> if (isEmpty(v)) null else {
            val s = asString(v).trim()
            s.toLongOrNull() ?: s.toDoubleOrNull()?.takeIf { it.isFinite() } ?: Double.NaN
        }
        else -> if (f.secret || f.type == "password" || f.type == "textarea") asString(v) else asString(v).trim()
    }

    fun endpointChanged(fields: List<Field>, values: Map<String, Any?>, original: JsonObject?): Boolean {
        if (original == null) return false
        return fields.any { f ->
            f.endpoint && visible(f, values, fields) && !same(coerce(f, values[f.key]), original[f.key] ?: JsonPrimitive(asString(defaultOf(f))))
        }
    }

    data class Built(val config: Map<String, Any?>, val errors: Map<String, FieldError>)

    /**
     * 生成提交给接口的 config 并逐字段校验。create 提交全部可见字段；edit 只提交改过的非密钥字段与填写了的密钥字段；
     * 修改了端点类字段（endpoint）时全部已设置的可见密钥字段必须重新输入。
     */
    fun build(fields: List<Field>, values: Map<String, Any?>, edit: Boolean, original: JsonObject? = null, authorized: Boolean = false): Built {
        val config = LinkedHashMap<String, Any?>()
        val errors = LinkedHashMap<String, FieldError>()
        val reenter = edit && endpointChanged(fields, values, original)
        for (f in visibleFields(fields, values)) {
            val raw = values[f.key]
            if (f.fromAuth && isEmpty(raw)) continue
            if (f.secret) {
                val typed = !isEmpty(raw)
                val wasSet = isSecretSet(original?.get(f.key))
                when {
                    typed -> config[f.key] = coerce(f, raw)
                    edit && reenter && wasSet -> errors[f.key] = FieldError.REENTER
                    f.required && !(edit && wasSet) && !(authorized && f.fromAuth) -> errors[f.key] = FieldError.REQUIRED
                }
                continue
            }
            val v = coerce(f, raw)
            if (f.type == "number" && v is Double && v.isNaN()) {
                errors[f.key] = FieldError.NUMBER
                continue
            }
            if (f.required && f.type != "bool" && isEmpty(v)) {
                errors[f.key] = FieldError.REQUIRED
                continue
            }
            if (!edit) {
                if (v != null) config[f.key] = v
            } else {
                val before = original?.get(f.key) ?: JsonPrimitive(asString(defaultOf(f)))
                if (!same(v ?: "", before)) config[f.key] = v
            }
        }
        return Built(config, errors)
    }

    /** 交互授权前要提交的配置：可见的非密钥、非 from_auth 字段（例如登录方式）。 */
    fun authPrefill(fields: List<Field>, values: Map<String, Any?>): Map<String, Any?> {
        val out = LinkedHashMap<String, Any?>()
        for (f in visibleFields(fields, values)) {
            if (f.fromAuth || f.secret) continue
            val v = coerce(f, values[f.key])
            if (v != null && !isEmpty(v)) out[f.key] = v
        }
        return out
    }

    /** 当前登录方式是否需要交互授权（mode_actions 声明为 none 的不需要）。 */
    fun needsInteractiveAuth(auth: AuthInfo?, fields: List<Field>, values: Map<String, Any?>): Boolean {
        if (auth == null || auth.modes.isEmpty()) return false
        if (auth.modeField.isEmpty()) return auth.modeActions[auth.modes.first()] != "none"
        val f = fields.firstOrNull { it.key == auth.modeField }
        val v = asString(values[auth.modeField] ?: f?.let { defaultOf(it) })
        return v in auth.modes && auth.modeActions[v] != "none"
    }

    /** 内核是否支持「已保存的存储带未保存的配置开始登录」（与 mode_actions 同一批加入）。 */
    fun supportsLoginWithConfig(auth: AuthInfo?): Boolean = auth != null && auth.modeActions.isNotEmpty()

    /** 当前选中的登录方式；驱动只有一种方式（没有 mode_field）时就是那一种。 */
    fun currentMode(auth: AuthInfo?, fields: List<Field>, values: Map<String, Any?>): String {
        if (auth == null) return ""
        if (auth.modeField.isEmpty()) return auth.modes.firstOrNull().orEmpty()
        val f = fields.firstOrNull { it.key == auth.modeField }
        return asString(values[auth.modeField] ?: f?.let { defaultOf(it) })
    }

    /** 登录按钮的动作（决定按钮文字）。 */
    enum class LoginAction { QRCODE, WEBVIEW, COOKIE, TOKEN, DEVICE, AUTHORIZE }

    /**
     * 登录按钮的动作。内核给了 mode_actions 时直接用；没有时按登录方式的取值推断：webview_modes 里的为「打开官方登录页」，其余按取值的惯用写法
     * （*qrcode*、*cookie*、*token*、*device*），都不像时为「授权」（开放平台、授权码、OAuth）。
     */
    fun loginAction(auth: AuthInfo?, mode: String): LoginAction {
        // 内核声明了 mode_actions 时以它为准
        when (auth?.modeActions?.get(mode)) {
            "qrcode" -> return LoginAction.QRCODE
            "webview" -> return LoginAction.WEBVIEW
            "paste_cookie" -> return LoginAction.COOKIE
            "paste_token" -> return LoginAction.TOKEN
            "device" -> return LoginAction.DEVICE
            "authorize" -> return LoginAction.AUTHORIZE
        }
        val m = mode.lowercase()
        return when {
            auth != null && mode in auth.webviewModes -> LoginAction.WEBVIEW
            "qrcode" in m || m.endsWith("_qr") || m == "qr" -> LoginAction.QRCODE
            "cookie" in m -> LoginAction.COOKIE
            "token" in m -> LoginAction.TOKEN
            "device" in m -> LoginAction.DEVICE
            else -> LoginAction.AUTHORIZE
        }
    }

    /**
     * 本端要显示的字段：本端不能内嵌官方登录页时，从登录方式下拉里去掉 webview_modes 的选项
     * （编辑已有存储时保留已保存的那一种，只是不能在这里重新登录）。
     */
    fun formFields(driver: DriverInfo, webviewSupported: Boolean, keepMode: String? = null): List<Field> {
        val auth = driver.auth ?: return driver.fields
        if (webviewSupported || auth.modeField.isEmpty() || auth.webviewModes.isEmpty()) return driver.fields
        return driver.fields.map { f ->
            if (f.key != auth.modeField) f
            else f.copy(options = f.options.filter { it.value !in auth.webviewModes || it.value == keepMode })
        }
    }

    /** 已保存配置里的账号显示名（DriverInfo.account_field 对应的值；密钥对象或空都算没有）。 */
    fun accountOf(driver: DriverInfo, config: JsonObject?): String {
        if (driver.accountField.isEmpty() || config == null) return ""
        val v = config[driver.accountField]
        if (v == null || v is JsonNull || v is JsonObject || v is JsonArray) return ""
        return v.str.trim()
    }

    /** 登录按钮右边的状态。 */
    enum class LoginState { NOT_LOGGED_IN, LOGGED_IN, NEEDS_RELOGIN }

    /**
     * 新建：本次登录完成才算已登录。编辑：本次重新登录完成为已登录；换了登录方式（还没保存）为未登录；
     * 存储状态要求重新登录时为需要重新登录；其余为已登录。
     */
    fun loginState(editing: Boolean, loggedInNow: Boolean, modeChanged: Boolean, storageNeedsLogin: Boolean): LoginState = when {
        loggedInNow -> LoginState.LOGGED_IN
        !editing || modeChanged -> LoginState.NOT_LOGGED_IN
        storageNeedsLogin -> LoginState.NEEDS_RELOGIN
        else -> LoginState.LOGGED_IN
    }

    /** 存储名规则（§7）：字母数字、汉字、_ . -，1~64 个字符。 */
    private val nameRe = Regex("^[A-Za-z0-9\\p{IsHan}_.-]{1,64}$")
    fun validStorageName(n: String) = nameRe.matches(n) && n != "." && n != ".."
}
