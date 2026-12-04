import Foundation

/// AI 客户端的 MCP 接入片段（spec §13.1；与内核 internal/cliclient/snippets.go 生成的片段逐字一致，
/// 也就是 `lemuni-drive token create` 与交互式菜单给出的同一份）。
public struct MCPSnippet: Sendable {
    public var client: String
    /// 片段放在哪里（命令行 / 配置文件路径）。
    public var whereZh: String
    public var whereEn: String
    public var text: String
}

public enum MCPSnippets {
    static let name = "lemuni-drive"

    /// url 非空时生成远程 HTTP 接入（Authorization: Bearer），否则生成本机 stdio 接入（exe 为本机内核路径）。
    public static func make(exe: String, dataDir: String? = nil, token: String, url: String? = nil) -> [MCPSnippet] {
        if let url, !url.isEmpty {
            let tok = token.isEmpty ? "<MCP 令牌>" : token
            let auth = "Bearer " + tok
            return [
                MCPSnippet(client: "Claude Code", whereZh: "终端执行", whereEn: "Run in a terminal",
                           text: "claude mcp add --transport http \(name) \(shellQuote(url)) --header \(shellQuote("Authorization: " + auth))"),
                MCPSnippet(client: "Cursor", whereZh: "~/.cursor/mcp.json", whereEn: "~/.cursor/mcp.json",
                           text: json(["mcpServers": [name: ["url": url, "headers": ["Authorization": auth]]]])),
                MCPSnippet(client: "Codex", whereZh: "~/.codex/config.toml（令牌放环境变量 LEMUNI_MCP_TOKEN）",
                           whereEn: "~/.codex/config.toml (token in the LEMUNI_MCP_TOKEN environment variable)",
                           text: "[mcp_servers.\(name)]\nurl = \(toml(url))\nbearer_token_env_var = \"LEMUNI_MCP_TOKEN\"\n"),
                MCPSnippet(client: "VS Code", whereZh: ".vscode/mcp.json", whereEn: ".vscode/mcp.json",
                           text: json(["servers": [name: ["type": "http", "url": url, "headers": ["Authorization": auth]]]])),
            ]
        }
        var args = ["mcp"]
        if let d = dataDir, !d.isEmpty { args += ["--data", d] }
        let cmd = exe.isEmpty ? "lemuni-drive" : exe
        var stdio: [String: Any] = ["command": cmd, "args": args]
        var vscode: [String: Any] = ["type": "stdio", "command": cmd, "args": args]
        if !token.isEmpty {
            stdio["env"] = ["LEMUNI_MCP_TOKEN": token]
            vscode["env"] = ["LEMUNI_MCP_TOKEN": token]
        }
        var t = "[mcp_servers.\(name)]\ncommand = \(toml(cmd))\nargs = [" + args.map(toml).joined(separator: ", ") + "]\n"
        if !token.isEmpty { t += "env = { LEMUNI_MCP_TOKEN = \(toml(token)) }\n" }
        var claude = "claude mcp add \(name)"
        if !token.isEmpty { claude += " -e " + shellQuote("LEMUNI_MCP_TOKEN=" + token) }
        claude += " -- \(shellQuote(cmd)) " + args.map(shellQuote).joined(separator: " ")
        return [
            MCPSnippet(client: "Claude Code", whereZh: "终端执行", whereEn: "Run in a terminal", text: claude),
            MCPSnippet(client: "Cursor", whereZh: "~/.cursor/mcp.json", whereEn: "~/.cursor/mcp.json", text: json(["mcpServers": [name: stdio]])),
            MCPSnippet(client: "Codex", whereZh: "~/.codex/config.toml", whereEn: "~/.codex/config.toml", text: t),
            MCPSnippet(client: "Claude Desktop", whereZh: "claude_desktop_config.json", whereEn: "claude_desktop_config.json", text: json(["mcpServers": [name: stdio]])),
            MCPSnippet(client: "VS Code", whereZh: ".vscode/mcp.json", whereEn: ".vscode/mcp.json", text: json(["servers": [name: vscode]])),
        ]
    }

    /// 与 Go 的 json.MarshalIndent(v, "", "  ") 一致：键排序、两个空格缩进、不转义斜杠。
    static func json(_ v: Any) -> String {
        let d = (try? JSONSerialization.data(withJSONObject: v, options: [.prettyPrinted, .sortedKeys, .withoutEscapingSlashes])) ?? Data()
        // JSONSerialization 的缩进是两个空格，冒号写成 " : "：换成 Go 的 ": "
        return String(decoding: d, as: UTF8.self).replacingOccurrences(of: "\" : ", with: "\": ")
    }

    static func toml(_ s: String) -> String {
        let d = (try? JSONSerialization.data(withJSONObject: s, options: [.fragmentsAllowed, .withoutEscapingSlashes])) ?? Data()
        return String(decoding: d, as: UTF8.self)
    }

    /// POSIX shell 单引号（只含安全字符时原样返回）。
    public static func shellQuote(_ s: String) -> String {
        let safe = CharacterSet(charactersIn: "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./:=@,+")
        if !s.isEmpty && s.unicodeScalars.allSatisfy({ safe.contains($0) }) { return s }
        return "'" + s.replacingOccurrences(of: "'", with: "'\\''") + "'"
    }
}

/// 给人看的大小、速度、时间。
public enum Fmt {
    /// 界面语言对应的区域（日期、时长的写法跟界面语言走，而不是系统语言）。
    nonisolated(unsafe) public static var locale = Locale.current

    public static func bytes(_ n: Int64) -> String {
        // 与 Finder 一致按 1000 进位；不用 ByteCountFormatter，它跟系统语言走而不是界面语言
        if n < 0 { return "—" }
        if n < 1000 { return "\(n) B" }
        let units = ["KB", "MB", "GB", "TB", "PB"]
        var v = Double(n) / 1000
        var i = 0
        while v >= 1000 && i < units.count - 1 { v /= 1000; i += 1 }
        let s = v >= 100 ? String(format: "%.0f", v) : (v >= 10 ? String(format: "%.1f", v) : String(format: "%.2f", v))
        return s + " " + units[i]
    }
    public static func speed(_ bps: Double) -> String { bps > 0 ? bytes(Int64(bps)) + "/s" : "" }
    public static func duration(_ s: Double) -> String {
        guard s.isFinite, s > 0 else { return "" }
        let f = DateComponentsFormatter()
        f.allowedUnits = s >= 3600 ? [.hour, .minute] : [.minute, .second]
        f.unitsStyle = .abbreviated
        f.maximumUnitCount = 2
        var cal = Calendar.current
        cal.locale = locale
        f.calendar = cal
        return f.string(from: s) ?? ""
    }
    public static func date(_ d: Date?) -> String {
        guard let d else { return "—" }
        let f = DateFormatter()
        f.dateStyle = .medium
        f.timeStyle = .short
        f.doesRelativeDateFormatting = true
        f.locale = locale
        return f.string(from: d)
    }
}
