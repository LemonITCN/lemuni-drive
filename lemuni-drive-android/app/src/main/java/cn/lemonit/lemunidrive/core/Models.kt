package cn.lemonit.lemunidrive.core

import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import java.time.Instant

// 接口数据模型（与 lemuni-drive-web/src/api/types.ts、docs/spec.md §15 对应），只取界面用到的字段。

fun parseTime(s: String?): Instant? {
    if (s.isNullOrEmpty() || s.startsWith("0001-")) return null
    return runCatching { Instant.parse(s) }.getOrNull()
        ?: runCatching { java.time.OffsetDateTime.parse(s).toInstant() }.getOrNull()
}

data class Entry(
    val path: String,
    val name: String,
    val isDir: Boolean,
    val size: Long,
    val modTime: Instant?,
    val mime: String,
    val storage: String,
    val kind: String,
    val driver: String,
    val status: String,
    val hashes: Map<String, String>,
    /** 驱动私有的展示信息（vfs.Entry.Extra）：账号型存储的桶有 region、storage_class、created。只取字符串与数字。 */
    val extra: Map<String, String> = emptyMap(),
) {
    val isStorage get() = kind == "storage" || kind == "remote"
    val needsLogin get() = status == "auth_expired" || status == "needs_login"
    val region get() = extra["region"].orEmpty()
    val storageClass get() = extra["storage_class"].orEmpty()
    val created: Instant? get() = parseTime(extra["created"])

    companion object {
        fun from(j: JsonElement?): Entry = Entry(
            path = j["path"].str,
            name = j["name"].str,
            isDir = j["is_dir"].bool,
            size = j["size"].long,
            modTime = parseTime(j["mod_time"].strOrNull),
            mime = j["mime"].str,
            storage = j["storage"].str,
            kind = j["kind"].str,
            driver = j["driver"].str,
            status = j["status"].str,
            hashes = j["hashes"].obj.mapValues { it.value.str },
            extra = j["extra"].obj.mapNotNull { (k, v) -> (v as? kotlinx.serialization.json.JsonPrimitive)?.let { k to v.str } }.toMap(),
        )
    }
}

data class Page<T>(val items: List<T>, val next: String?)

data class FieldOption(val value: String, val label: String, val labelEn: String)

data class Field(
    val key: String,
    val label: String,
    val labelEn: String,
    val type: String,
    val required: Boolean,
    val secret: Boolean,
    val default: JsonElement?,
    val placeholder: String,
    val help: String,
    val helpEn: String,
    val options: List<FieldOption>,
    val showIf: Map<String, JsonElement>,
    val advanced: Boolean,
    val fromAuth: Boolean,
    val endpoint: Boolean,
) {
    fun label(zh: Boolean) = if (zh) label else labelEn.ifEmpty { label }
    /** 「i」里的说明：英文界面用 help_en，缺哪种语言就用另一种；都没有时为空串（界面不显示「i」）。 */
    fun help(zh: Boolean) = (if (zh) help.ifBlank { helpEn } else helpEn.ifBlank { help }).trim()

    companion object {
        fun from(j: JsonElement?) = Field(
            key = j["key"].str, label = j["label"].str, labelEn = j["label_en"].str, type = j["type"].str.ifEmpty { "text" },
            required = j["required"].bool, secret = j["secret"].bool, default = j["default"], placeholder = j["placeholder"].str,
            help = j["help"].str, helpEn = j["help_en"].str,
            options = j["options"].arr.map { FieldOption(it["value"].str, it["label"].str, it["label_en"].str) },
            showIf = j["show_if"].obj, advanced = j["advanced"].bool, fromAuth = j["from_auth"].bool, endpoint = j["endpoint"].bool,
        )
    }
}

/**
 * 交互授权声明。modeActions：登录方式 → 动作（qrcode / webview / paste_cookie / paste_token / device / authorize / none），
 * 界面用它决定登录按钮的文字与图标；内核还没有这个键时为空，界面按方式名推断。
 */
data class AuthInfo(
    val modes: List<String>,
    val modeField: String,
    val webviewModes: List<String>,
    val modeActions: Map<String, String> = emptyMap(),
)

data class DriverInfo(
    val id: String,
    val name: String,
    val nameEn: String,
    val group: String,
    val fields: List<Field>,
    val auth: AuthInfo?,
    val adminOnly: Boolean,
    val hidden: Boolean,
    /** 存放账号显示名的配置键（from_auth 的非密钥字段）；空表示驱动给不出账号名，界面只显示「已登录」。 */
    val accountField: String = "",
    /**
     * 链接能力（docs/spec.md §8.5）：share（原生分享）、public_link（访问链接）。
     * 为 null 表示接口没有这个字段（旧服务器），界面保持原来的行为。
     */
    val links: List<String>? = null,
) {
    fun name(zh: Boolean) = if (zh) name else nameEn.ifEmpty { name }

    companion object {
        fun from(j: JsonElement?) = DriverInfo(
            id = j["id"].str, name = j["name"].str, nameEn = j["name_en"].str, group = j["group"].str,
            fields = j["fields"].arr.map(Field::from),
            auth = (j["auth"] as? JsonObject)?.let {
                AuthInfo(it["modes"].strings, it["mode_field"].str, it["webview_modes"].strings, it["mode_actions"].obj.mapValues { a -> a.value.str })
            },
            adminOnly = j["admin_only"].bool, hidden = j["hidden"].bool, accountField = j["account_field"].str,
            // 内核对没有链接能力的驱动省略 links（omitempty）：只要表里有任何驱动带了 links，就说明是新内核，见 LinkCaps.table
            links = (j["links"] as? kotlinx.serialization.json.JsonArray)?.mapNotNull { it.strOrNull },
        )
    }
}

data class StorageInfo(
    val id: Long,
    val name: String,
    val driver: String,
    val config: JsonObject,
    val readOnly: Boolean,
    val hiddenFromAi: Boolean,
    val disabled: Boolean,
    val status: String,
    val statusMessage: String,
    val remoteId: Long,
) {
    val needsLogin get() = status == "auth_expired" || status == "needs_login"

    companion object {
        fun from(j: JsonElement?) = StorageInfo(
            id = j["id"].long, name = j["name"].str, driver = j["driver"].str, config = j["config"].obj,
            readOnly = j["read_only"].bool, hiddenFromAi = j["hidden_from_ai"].bool, disabled = j["disabled"].bool,
            status = j["status"].str, statusMessage = j["status_message"].str, remoteId = j["remote_id"].long,
        )
    }
}

/** 交互授权的一步（vfs.AuthStep）。 */
data class AuthStep(
    val kind: String,
    val qrContent: String,
    val qrImage: String,
    val url: String,
    val userCode: String,
    val fields: List<Field>,
    val message: String,
    val status: String,
    val expiresAt: Instant?,
    val pollAfter: Long,
    val raw: JsonElement?,
    /** 登录成功（kind=done）时的账号显示名，引擎按 DriverInfo.account_field 回填；可能为空。 */
    val account: String = "",
) {
    companion object {
        fun from(j: JsonElement?): AuthStep {
            val s = j["step"] ?: j
            return AuthStep(
                kind = s["kind"].str, qrContent = s["qr_content"].str, qrImage = s["qr_image"].str, url = s["url"].str,
                userCode = s["user_code"].str, fields = s["fields"].arr.map(Field::from), message = s["message"].str,
                status = s["status"].str, expiresAt = parseTime(s["expires_at"].strOrNull), pollAfter = s["poll_after"].long, raw = s,
                account = s["account"].str,
            )
        }
    }
}

data class Task(
    val id: String,
    val kind: String,
    val src: String,
    val dst: String,
    val state: String,
    val error: String,
    val filesTotal: Long,
    val filesDone: Long,
    val filesFailed: Long,
    val bytesTotal: Long,
    val bytesDone: Long,
    val speed: Long,
    val created: Instant?,
    val finished: Instant?,
) {
    val active get() = state == "queued" || state == "running"

    companion object {
        fun from(j: JsonElement?) = Task(
            id = j["id"].str, kind = j["spec"]["kind"].str, src = j["spec"]["src"].str, dst = j["spec"]["dst"].str,
            state = j["state"].str, error = j["error"].str, filesTotal = j["files_total"].long, filesDone = j["files_done"].long,
            filesFailed = j["files_failed"].long, bytesTotal = j["bytes_total"].long, bytesDone = j["bytes_done"].long,
            speed = j["speed"].long, created = parseTime(j["created"].strOrNull), finished = parseTime(j["finished"].strOrNull),
        )
    }
}

data class TrashItem(
    val id: String,
    val path: String,
    val isDir: Boolean,
    val size: Long,
    val deletedBy: String,
    val deletedAt: Instant?,
    val expiresAt: Instant?,
) {
    companion object {
        fun from(j: JsonElement?) = TrashItem(
            id = j["id"].str, path = j["path"].str, isDir = j["is_dir"].bool, size = j["size"].long,
            deletedBy = j["deleted_by"].str, deletedAt = parseTime(j["deleted_at"].strOrNull), expiresAt = parseTime(j["expires_at"].strOrNull),
        )
    }
}

data class PathGrant(val path: String, val perm: String)

data class McpToken(
    val id: Long,
    val name: String,
    val note: String,
    val prefix: String,
    val storages: List<PathGrant>,
    val manage: Boolean,
    val purge: Boolean,
    val expiresAt: Instant?,
    val created: Instant?,
    val lastUsed: Instant?,
    val lastIp: String,
) {
    companion object {
        private val permNames = listOf("none", "read", "write", "delete", "manage")
        fun perm(j: JsonElement?): String {
            val s = j.str
            return s.toIntOrNull()?.let { permNames.getOrElse(it) { "none" } } ?: s.ifEmpty { "none" }
        }

        fun from(j: JsonElement?) = McpToken(
            id = j["id"].long, name = j["name"].str, note = j["note"].str,
            prefix = j["prefix"].str.ifEmpty { j["token_hint"].str },
            storages = j["scope"]["storages"].arr.map { PathGrant(it["path"].str, perm(it["perm"])) },
            manage = j["scope"]["manage"].bool, purge = j["scope"]["purge"].bool,
            expiresAt = parseTime((j["expires_at"] ?: j["expires"]).strOrNull),
            created = parseTime(j["created"].strOrNull), lastUsed = parseTime(j["last_used"].strOrNull),
            lastIp = j["last_ip"].str.ifEmpty { j["last_used_ip"].str },
        )
    }
}

data class Remote(
    val id: Long,
    val name: String,
    val url: String,
    val username: String,
    val status: String,
    val statusMessage: String,
    val isAdmin: Boolean,
    val lastSeen: Instant?,
) {
    companion object {
        fun from(j: JsonElement?) = Remote(
            id = j["id"].long, name = j["name"].str, url = j["url"].str, username = j["username"].str, status = j["status"].str,
            statusMessage = j["status_message"].str, isAdmin = j["is_admin"].bool, lastSeen = parseTime(j["last_seen"].strOrNull),
        )
    }
}

data class ServerStatus(
    val enabled: Boolean,
    val running: Boolean,
    val listen: String,
    val publicUrl: String,
    val trustedProxies: List<String>,
    val allowPlainHttp: Boolean,
    val privateOnly: Boolean,
    val error: String,
    val needsSetup: Boolean,
    val canToggle: Boolean,
    val hasUi: Boolean,
    val pinned: List<String>,
) {
    companion object {
        fun from(j: JsonElement?) = ServerStatus(
            enabled = j["enabled"].bool, running = j["running"].bool, listen = j["listen"].str, publicUrl = j["public_url"].str,
            trustedProxies = j["trusted_proxies"].strings, allowPlainHttp = j["allow_plain_http"].bool,
            privateOnly = j["private_only"]?.bool ?: true, error = j["error"].str, needsSetup = j["needs_setup"].bool,
            canToggle = j["can_toggle"].bool, hasUi = j["has_ui"].bool, pinned = j["pinned"].strings,
        )
    }
}

data class Quota(val total: Long, val used: Long, val free: Long) {
    companion object {
        fun from(j: JsonElement?) = Quota(j["total"].long, j["used"].long, j["free"].long)
    }
}

/**
 * 删除确认说明（POST /fs/delete-info，docs/spec.md §8.3）：「移到回收站」进网盘自带回收站（native）
 * 还是 LemuniDrive 模拟的回收站（emulated，存储里的隐藏目录 .lemuni-trash），回收站已关闭（off），或多个条目不同（mixed）。
 */
data class DeleteInfo(
    val mode: String,
    val days: Int,
    val canPurge: Boolean,
    val items: List<DeleteInfoItem>,
) {
    val trashOff get() = mode == "off"

    /** 有条目走模拟回收站：「移到回收站」旁显示说明图标 i。 */
    val hasEmulated get() = mode == "emulated" || items.any { it.mode == "emulated" }

    /** 走模拟回收站的存储名（去重、按出现顺序）。 */
    val emulatedStorages get() = items.filter { it.mode == "emulated" }.map { it.storage }.filter { it.isNotEmpty() }.distinct()

    /** 模拟回收站的保留天数：取这些条目里最长的，没有时用整体天数。 */
    val emulatedDays get() = items.filter { it.mode == "emulated" }.maxOfOrNull { it.days }?.takeIf { it > 0 } ?: days

    companion object {
        fun from(j: JsonElement?) = DeleteInfo(
            mode = j["mode"].str,
            days = j["days"].int,
            canPurge = j["can_purge"].bool,
            items = j["items"].arr.map(DeleteInfoItem::from),
        )
    }
}

data class DeleteInfoItem(val path: String, val mode: String, val days: Int, val canPurge: Boolean) {
    /** 条目所在存储名：统一路径的第一段。 */
    val storage get() = path.trim('/').substringBefore('/')

    companion object {
        fun from(j: JsonElement?) = DeleteInfoItem(j["path"].str, j["mode"].str, j["days"].int, j["can_purge"].bool)
    }
}
