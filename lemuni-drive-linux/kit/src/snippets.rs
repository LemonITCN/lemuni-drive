//! AI 客户端的 MCP 接入片段（spec §13.1）：与内核 internal/cliclient/snippets.go 生成的片段逐字一致，
//! 也就是 `lemuni-drive token create` 与交互式菜单给出的同一份。

use serde_json::{json, Value};

use crate::strings::is_zh;

#[derive(Debug, Clone)]
pub struct Snippet {
    pub client: String,
    pub where_zh: String,
    pub where_en: String,
    pub text: String,
}

impl Snippet {
    pub fn place(&self) -> &str {
        if is_zh() {
            &self.where_zh
        } else {
            &self.where_en
        }
    }
}

const NAME: &str = "lemuni-drive";

fn sn(client: &str, wz: &str, we: &str, text: String) -> Snippet {
    Snippet { client: client.into(), where_zh: wz.into(), where_en: we.into(), text }
}

/// url 非空时生成远程 HTTP 接入（Authorization: Bearer），否则生成本机 stdio 接入（exe 为本机内核路径）。
pub fn make(exe: &str, data_dir: Option<&str>, token: &str, url: Option<&str>) -> Vec<Snippet> {
    if let Some(url) = url.filter(|u| !u.is_empty()) {
        let tok = if token.is_empty() { "<MCP 令牌>" } else { token };
        let auth = format!("Bearer {tok}");
        return vec![
            sn("Claude Code", "终端执行", "Run in a terminal", format!("claude mcp add --transport http {NAME} {} --header {}", shell_quote(url), shell_quote(&format!("Authorization: {auth}")))),
            sn("Cursor", "~/.cursor/mcp.json", "~/.cursor/mcp.json", go_json(&json!({"mcpServers": {NAME: {"url": url, "headers": {"Authorization": auth}}}}))),
            sn(
                "Codex",
                "~/.codex/config.toml（令牌放环境变量 LEMUNI_MCP_TOKEN）",
                "~/.codex/config.toml (token in the LEMUNI_MCP_TOKEN environment variable)",
                format!("[mcp_servers.{NAME}]\nurl = {}\nbearer_token_env_var = \"LEMUNI_MCP_TOKEN\"\n", toml(url)),
            ),
            sn("VS Code", ".vscode/mcp.json", ".vscode/mcp.json", go_json(&json!({"servers": {NAME: {"type": "http", "url": url, "headers": {"Authorization": auth}}}}))),
        ];
    }
    let mut args = vec!["mcp".to_string()];
    if let Some(d) = data_dir.filter(|d| !d.is_empty()) {
        args.push("--data".into());
        args.push(d.into());
    }
    let cmd = if exe.is_empty() { "lemuni-drive" } else { exe };
    let mut stdio = json!({"command": cmd, "args": args});
    let mut vscode = json!({"type": "stdio", "command": cmd, "args": args});
    if !token.is_empty() {
        stdio["env"] = json!({"LEMUNI_MCP_TOKEN": token});
        vscode["env"] = json!({"LEMUNI_MCP_TOKEN": token});
    }
    let mut t = format!("[mcp_servers.{NAME}]\ncommand = {}\nargs = [{}]\n", toml(cmd), args.iter().map(|a| toml(a)).collect::<Vec<_>>().join(", "));
    if !token.is_empty() {
        t.push_str(&format!("env = {{ LEMUNI_MCP_TOKEN = {} }}\n", toml(token)));
    }
    let mut claude = format!("claude mcp add {NAME}");
    if !token.is_empty() {
        claude.push_str(&format!(" -e {}", shell_quote(&format!("LEMUNI_MCP_TOKEN={token}"))));
    }
    claude.push_str(&format!(" -- {} {}", shell_quote(cmd), args.iter().map(|a| shell_quote(a)).collect::<Vec<_>>().join(" ")));
    vec![
        sn("Claude Code", "终端执行", "Run in a terminal", claude),
        sn("Cursor", "~/.cursor/mcp.json", "~/.cursor/mcp.json", go_json(&json!({"mcpServers": {NAME: stdio}}))),
        sn("Codex", "~/.codex/config.toml", "~/.codex/config.toml", t),
        sn("Claude Desktop", "claude_desktop_config.json", "claude_desktop_config.json", go_json(&json!({"mcpServers": {NAME: stdio}}))),
        sn("VS Code", ".vscode/mcp.json", ".vscode/mcp.json", go_json(&json!({"servers": {NAME: vscode}}))),
    ]
}

/// 与 Go 的 json.MarshalIndent(v, "", "  ") 一致：键排序、两个空格缩进、`<` `>` `&` 转义为 < 等。
pub fn go_json(v: &Value) -> String {
    let mut out = String::new();
    write_value(&mut out, v, 0);
    out
}

fn write_value(out: &mut String, v: &Value, depth: usize) {
    let pad = |n: usize| "  ".repeat(n);
    match v {
        Value::Object(m) => {
            if m.is_empty() {
                out.push_str("{}");
                return;
            }
            let mut keys: Vec<&String> = m.keys().collect();
            keys.sort();
            out.push_str("{\n");
            for (i, k) in keys.iter().enumerate() {
                out.push_str(&pad(depth + 1));
                write_string(out, k);
                out.push_str(": ");
                write_value(out, &m[*k], depth + 1);
                if i + 1 < keys.len() {
                    out.push(',');
                }
                out.push('\n');
            }
            out.push_str(&pad(depth));
            out.push('}');
        }
        Value::Array(a) => {
            if a.is_empty() {
                out.push_str("[]");
                return;
            }
            out.push_str("[\n");
            for (i, x) in a.iter().enumerate() {
                out.push_str(&pad(depth + 1));
                write_value(out, x, depth + 1);
                if i + 1 < a.len() {
                    out.push(',');
                }
                out.push('\n');
            }
            out.push_str(&pad(depth));
            out.push(']');
        }
        Value::String(s) => write_string(out, s),
        other => out.push_str(&other.to_string()),
    }
}

fn write_string(out: &mut String, s: &str) {
    out.push('"');
    for c in s.chars() {
        match c {
            '"' => out.push_str("\\\""),
            '\\' => out.push_str("\\\\"),
            '\n' => out.push_str("\\n"),
            '\r' => out.push_str("\\r"),
            '\t' => out.push_str("\\t"),
            '<' => out.push_str("\\u003c"),
            '>' => out.push_str("\\u003e"),
            '&' => out.push_str("\\u0026"),
            '\u{2028}' => out.push_str("\\u2028"),
            '\u{2029}' => out.push_str("\\u2029"),
            c if (c as u32) < 0x20 => out.push_str(&format!("\\u{:04x}", c as u32)),
            c => out.push(c),
        }
    }
    out.push('"');
}

/// TOML 基本字符串（同 Go 的 json.Marshal 字符串，HTML 字符也转义）。
pub fn toml(s: &str) -> String {
    let mut out = String::new();
    write_string(&mut out, s);
    out
}

/// POSIX shell 单引号（只含安全字符时原样返回）。
pub fn shell_quote(s: &str) -> String {
    if !s.is_empty() && s.chars().all(|c| c.is_ascii_alphanumeric() || "-_./:=@,+".contains(c)) {
        return s.to_string();
    }
    format!("'{}'", s.replace('\'', "'\\''"))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn local_snippets_match_go() {
        let s = make("/opt/lemuni-drive/lemuni-drive-core", Some("/home/u/d"), "lmd_x", None);
        assert_eq!(s.len(), 5);
        assert_eq!(s[0].text, "claude mcp add lemuni-drive -e LEMUNI_MCP_TOKEN=lmd_x -- /opt/lemuni-drive/lemuni-drive-core mcp --data /home/u/d");
        assert_eq!(
            s[1].text,
            "{\n  \"mcpServers\": {\n    \"lemuni-drive\": {\n      \"args\": [\n        \"mcp\",\n        \"--data\",\n        \"/home/u/d\"\n      ],\n      \"command\": \"/opt/lemuni-drive/lemuni-drive-core\",\n      \"env\": {\n        \"LEMUNI_MCP_TOKEN\": \"lmd_x\"\n      }\n    }\n  }\n}"
        );
        assert_eq!(s[2].text, "[mcp_servers.lemuni-drive]\ncommand = \"/opt/lemuni-drive/lemuni-drive-core\"\nargs = [\"mcp\", \"--data\", \"/home/u/d\"]\nenv = { LEMUNI_MCP_TOKEN = \"lmd_x\" }\n");
    }

    #[test]
    fn remote_snippets_escape_like_go() {
        let s = make("", None, "", Some("https://d.example.com/mcp"));
        assert_eq!(s.len(), 4);
        assert_eq!(s[0].text, "claude mcp add --transport http lemuni-drive https://d.example.com/mcp --header 'Authorization: Bearer <MCP 令牌>'");
        assert!(s[1].text.contains("\"Authorization\": \"Bearer \\u003cMCP 令牌\\u003e\""));
    }

    #[test]
    fn quote() {
        assert_eq!(shell_quote("a b"), "'a b'");
        assert_eq!(shell_quote("it's"), "'it'\\''s'");
        assert_eq!(shell_quote(""), "''");
    }
}
