package cn.lemonit.lemunidrive.logic

import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive

/**
 * MCP 接入配置片段（docs/spec.md §13.1，与 Web 的 lib/mcpSnippets.ts 相同）。手机上只有远程 HTTP 方式：
 * Web 端打开后，AI 客户端经 <对外地址>/mcp + Bearer 令牌连接。令牌只在创建后显示一次。
 */
object McpSnippets {
    data class Snippet(val id: String, val title: String, val where: String, val text: String)

    private val pretty = Json { prettyPrint = true }

    /** 对外地址：优先 public_url，否则 http://<监听地址>（0.0.0.0 等通配地址换成 hostHint）。 */
    fun mcpUrl(publicUrl: String, listen: String, hostHint: String? = null): String {
        if (publicUrl.isNotBlank()) return publicUrl.trim().trimEnd('/') + "/mcp"
        var hp = listen.trim().ifEmpty { "127.0.0.1:7800" }
        val i = hp.lastIndexOf(':')
        val host = if (i >= 0) hp.substring(0, i) else hp
        val port = if (i >= 0) hp.substring(i + 1) else "7800"
        val h = if (host.isEmpty() || host == "0.0.0.0" || host == "[::]" || host == "::") (hostHint ?: "127.0.0.1") else host
        hp = "$h:$port"
        return "http://$hp/mcp"
    }

    private fun q(s: String) = JsonPrimitive(s).toString()

    fun snippets(url: String, token: String, name: String = "lemuni-drive"): List<Snippet> {
        val auth = "Bearer $token"
        val cursor = JsonObject(mapOf("mcpServers" to JsonObject(mapOf(name to JsonObject(mapOf(
            "url" to JsonPrimitive(url), "headers" to JsonObject(mapOf("Authorization" to JsonPrimitive(auth))),
        ))))))
        return listOf(
            Snippet("claude-code", "Claude Code", "terminal", "claude mcp add --transport http $name $url --header ${q("Authorization: $auth")}"),
            Snippet("cursor", "Cursor", "~/.cursor/mcp.json", pretty.encodeToString(JsonObject.serializer(), cursor)),
            Snippet(
                "codex", "Codex", "~/.codex/config.toml",
                "[mcp_servers.$name]\nurl = ${q(url)}\nbearer_token_env_var = \"LEMUNI_DRIVE_TOKEN\"\n\n" +
                    "# 在启动 Codex 的环境里设置：\n# export LEMUNI_DRIVE_TOKEN=${q(token)}",
            ),
        )
    }
}
