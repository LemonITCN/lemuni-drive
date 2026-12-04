package cn.lemonit.lemunidrive.core

import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.doubleOrNull
import kotlinx.serialization.json.longOrNull

// 接口 JSON 的宽松读取：字段缺失或类型不符时给零值，不抛异常（内核字段只增不改，界面按需取用）。

val LenientJson = Json { ignoreUnknownKeys = true; isLenient = true; explicitNulls = false }

operator fun JsonElement?.get(key: String): JsonElement? = (this as? JsonObject)?.get(key)

val JsonElement?.str: String
    get() = when (this) {
        is JsonPrimitive -> if (this is JsonNull) "" else this.content
        else -> ""
    }

val JsonElement?.strOrNull: String?
    get() = (this as? JsonPrimitive)?.takeIf { it !is JsonNull }?.content

val JsonElement?.long: Long
    get() = (this as? JsonPrimitive)?.let { p -> p.longOrNull ?: p.doubleOrNull?.toLong() ?: p.content.toLongOrNull() } ?: 0L

val JsonElement?.int: Int get() = long.toInt()

val JsonElement?.double: Double
    get() = (this as? JsonPrimitive)?.let { p -> p.doubleOrNull ?: p.content.toDoubleOrNull() } ?: 0.0

val JsonElement?.bool: Boolean
    get() = (this as? JsonPrimitive)?.let { p -> p.booleanOrNull ?: (p.content == "1") } ?: false

val JsonElement?.arr: List<JsonElement> get() = (this as? JsonArray) ?: emptyList()

val JsonElement?.obj: JsonObject get() = (this as? JsonObject) ?: JsonObject(emptyMap())

val JsonElement?.strings: List<String> get() = arr.mapNotNull { it.strOrNull }

/** 列表接口返回 {"items": [...]} 或直接是数组。 */
val JsonElement?.items: List<JsonElement>
    get() = when (this) {
        is JsonArray -> this
        is JsonObject -> this["items"].arr
        else -> emptyList()
    }

fun jsonOf(vararg pairs: Pair<String, Any?>): JsonObject = JsonObject(pairs.filter { it.second != null }.associate { (k, v) -> k to toJson(v) })

/** 把 Kotlin 值转成 JsonElement（String / Number / Boolean / Map / List / JsonElement）。 */
fun toJson(v: Any?): JsonElement = when (v) {
    null -> JsonNull
    is JsonElement -> v
    is String -> JsonPrimitive(v)
    is Number -> JsonPrimitive(v)
    is Boolean -> JsonPrimitive(v)
    is Map<*, *> -> JsonObject(v.entries.associate { (k, x) -> k.toString() to toJson(x) })
    is Iterable<*> -> JsonArray(v.map { toJson(it) })
    is Array<*> -> JsonArray(v.map { toJson(it) })
    else -> JsonPrimitive(v.toString())
}

fun parseJsonOrNull(bytes: ByteArray): JsonElement? =
    if (bytes.isEmpty()) null else runCatching { LenientJson.parseToJsonElement(bytes.decodeToString()) }.getOrNull()

fun parseJsonOrNull(text: String): JsonElement? =
    if (text.isBlank()) null else runCatching { LenientJson.parseToJsonElement(text) }.getOrNull()
