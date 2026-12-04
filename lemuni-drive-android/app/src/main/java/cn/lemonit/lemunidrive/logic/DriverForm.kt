package cn.lemonit.lemunidrive.logic

import cn.lemonit.lemunidrive.core.AuthInfo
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
 * 安卓客户端能内嵌官方登录页，所以不像 Web 那样隐藏 webview_modes 里的登录方式。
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

    /** 当前登录方式是否需要交互授权。 */
    fun needsInteractiveAuth(auth: AuthInfo?, fields: List<Field>, values: Map<String, Any?>): Boolean {
        if (auth == null || auth.modes.isEmpty()) return false
        if (auth.modeField.isEmpty()) return true
        val f = fields.firstOrNull { it.key == auth.modeField }
        val v = values[auth.modeField] ?: f?.let { defaultOf(it) }
        return asString(v) in auth.modes
    }

    /** 存储名规则（§7）：字母数字、汉字、_ . -，1~64 个字符。 */
    private val nameRe = Regex("^[A-Za-z0-9\\p{IsHan}_.-]{1,64}$")
    fun validStorageName(n: String) = nameRe.matches(n) && n != "." && n != ".."
}
