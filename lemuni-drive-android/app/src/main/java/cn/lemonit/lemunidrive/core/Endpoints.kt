package cn.lemonit.lemunidrive.core

import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject

// 每个接口一个函数（docs/spec.md §15.1），与 Web 的 api/endpoints.ts 一一对应。页面只调这里。

private fun Api.enc(s: String) = Url.enc(s)

// ---- 系统 ----
fun Api.info(): JsonElement? = get("/info")

// ---- 驱动与存储 ----
fun Api.drivers(): List<DriverInfo> = get("/drivers").items.map(DriverInfo::from)
fun Api.storages(): List<StorageInfo> = get("/storages").items.map(StorageInfo::from)
fun Api.storage(id: Long): StorageInfo = StorageInfo.from(get("/storages/$id"))
fun Api.addStorage(body: JsonObject): StorageInfo = StorageInfo.from(post("/storages", body))
fun Api.updateStorage(id: Long, body: JsonObject): StorageInfo = StorageInfo.from(patch("/storages/$id", body))
fun Api.removeStorage(id: Long) { delete("/storages/$id") }
fun Api.testStorage(id: Long): JsonElement? = post("/storages/$id/test")

/**
 * 开始交互授权：已保存的存储给 id，新存储给 driver 与登录前需要的配置（如登录方式）。
 * 已保存的存储也可以带 config：表单里尚未保存的改动（例如换了登录方式），内核按它登录，不必先保存。
 */
fun Api.loginStart(id: Long?, driver: String?, config: Map<String, Any?>?): Pair<String, AuthStep> {
    val r = if (id != null && id > 0) post("/storages/$id/login/start", if (config.isNullOrEmpty()) JsonObject(emptyMap()) else jsonOf("config" to config))
    else post("/storages/login/start", jsonOf("driver" to driver, "config" to (config ?: emptyMap<String, Any?>())))
    return r["session"].str to AuthStep.from(r["step"])
}

fun Api.loginPoll(id: Long?, session: String, inputs: JsonObject = JsonObject(emptyMap())): AuthStep {
    val path = if (id != null && id > 0) "/storages/$id/login/poll" else "/storages/login/poll"
    return AuthStep.from(post(path, jsonOf("session" to session, "inputs" to inputs)))
}

// ---- 文件 ----
fun Api.list(path: String, cursor: String? = null, limit: Int = 500, refresh: Boolean = false): Page<Entry> {
    val r = get("/fs/list", mapOf("path" to path, "cursor" to cursor, "limit" to limit, "refresh" to refresh))
    return Page(r.items.map(Entry::from), r["next_cursor"].str.ifEmpty { null })
}

fun Api.stat(path: String): Entry = Entry.from(get("/fs/stat", mapOf("path" to path)))

fun Api.find(path: String, name: String, cursor: String? = null, limit: Int = 200): Page<Entry> {
    val r = get("/fs/find", mapOf("path" to path, "name" to name, "cursor" to cursor, "limit" to limit))
    return Page(r.items.map(Entry::from), r["next_cursor"].str.ifEmpty { null })
}

fun Api.mkdir(path: String): Entry = Entry.from(post("/fs/mkdir", jsonOf("path" to path)))
fun Api.rename(path: String, newName: String): Entry = Entry.from(post("/fs/rename", jsonOf("path" to path, "new_name" to newName)))

/** 复制 / 移动：同步完成返回 entry，转为传输任务时返回 task（跨存储、目录、大文件）。 */
fun Api.transfer(move: Boolean, src: String, dst: String, conflict: String): Task? {
    val r = post(if (move) "/fs/move" else "/fs/copy", jsonOf("src" to src, "dst" to dst, "conflict" to conflict))
    return (r["task"] as? JsonObject)?.let(Task::from)
}

/** 删除确认框打开前调：每个条目「移到回收站」的去向、保留天数、能否彻底删除（只读）。 */
fun Api.deleteInfo(paths: List<String>): DeleteInfo = DeleteInfo.from(post("/fs/delete-info", jsonOf("paths" to paths)))

fun Api.remove(path: String, permanent: Boolean = false) { post("/fs/delete", jsonOf("path" to path, "permanent" to permanent)) }
fun Api.quota(path: String): Quota = Quota.from(get("/quota", mapOf("path" to path)))

// ---- 传输任务 ----
fun Api.tasks(state: String? = null, limit: Int = 100): List<Task> = get("/tasks", mapOf("state" to state, "limit" to limit)).items.map(Task::from)
fun Api.cancelTask(id: String) { post("/tasks/${enc(id)}/cancel") }
fun Api.retryTask(id: String) { post("/tasks/${enc(id)}/retry") }

// ---- 分享链接（docs/spec.md §8.4）----
/** 只解析文本，不联网。 */
fun Api.parseShares(text: String): List<ShareLink> = post("/shares/parse", jsonOf("text" to text))["links"].arr.map(ShareLink::from)

/** 打开别人的分享并列出一层（或按 depth 递归）。 */
fun Api.inspectShare(r: ShareInspectRequest): ShareInspect = ShareInspect.from(post("/shares/inspect", r.toJson()))

/** 转存：立即返回 share_save 传输任务。 */
fun Api.saveShare(r: ShareSaveRequest): Task = Task.from(post("/shares/save", r.toJson())["task"])

// ---- 回收站 ----
fun Api.trash(cursor: String? = null, storage: String? = null): Page<TrashItem> {
    val r = get("/trash", mapOf("cursor" to cursor, "storage" to storage, "limit" to 200))
    return Page(r.items.map(TrashItem::from), r["next_cursor"].str.ifEmpty { null })
}
fun Api.restoreTrash(id: String, conflict: String = "rename") { post("/trash/${enc(id)}/restore", jsonOf("conflict" to conflict)) }
fun Api.purgeTrash(id: String) { delete("/trash/${enc(id)}") }

// ---- 远程服务器 ----
fun Api.remotes(): List<Remote> = get("/remotes").items.map(Remote::from)
fun Api.addRemote(name: String, url: String, username: String, password: String, code: String, confirmPlain: Boolean): Remote =
    Remote.from(post("/remotes", jsonOf("name" to name, "url" to url, "username" to username, "password" to password, "code" to code,
        "confirm_plain_http" to (if (confirmPlain) true else null))))
fun Api.loginRemote(id: Long, password: String, code: String): Remote = Remote.from(post("/remotes/$id/login", jsonOf("password" to password, "code" to code)))
fun Api.removeRemote(id: Long) { delete("/remotes/$id") }

// ---- MCP 令牌 ----
fun Api.tokens(): List<McpToken> = get("/me/tokens").items.map(McpToken::from)

/** 返回只显示一次的明文令牌与条目。expiresAt 为 null 表示永不过期。 */
fun Api.createToken(name: String, note: String, storages: List<PathGrant>, manage: Boolean, purge: Boolean, expiresAt: String?): Pair<String, McpToken> {
    val scope = jsonOf(
        "storages" to storages.map { mapOf("path" to it.path, "perm" to it.perm) },
        "host_paths" to emptyList<Any>(),
        "manage" to manage, "purge" to purge,
    )
    val r = post("/me/tokens", jsonOf("name" to name, "note" to note.ifEmpty { null }, "scope" to scope,
        "expires_at" to expiresAt, "never_expire" to (if (expiresAt == null) true else null)))
    return r["token"].str to McpToken.from(r["item"] ?: r)
}
fun Api.revokeToken(id: Long) { delete("/me/tokens/$id") }

// ---- Web 端与设置 ----
fun Api.server(): ServerStatus = ServerStatus.from(get("/server"))
fun Api.updateServer(body: JsonObject): ServerStatus = ServerStatus.from(patch("/server", body))
fun Api.settings(): JsonObject = get("/settings").obj
fun Api.updateSettings(body: JsonObject): JsonObject = patch("/settings", body).obj

// ---- 在线播放与缩略图（docs/spec.md §15.6）----
/** 签发播放地址（原文件 + 网盘转码流）。 */
fun Api.play(path: String): PlayInfo = PlayInfo.from(post("/fs/play", jsonOf("path" to path)))

/** 缩略图（small 长边 320、large 1280）。没有缩略图时抛 404 not_supported。 */
fun Api.thumb(path: String, size: String, limit: Int = 8 * 1024 * 1024): ByteArray =
    openRead("/fs/thumb", mapOf("path" to path, "size" to size)).use { Api.readAll(it, limit) }
