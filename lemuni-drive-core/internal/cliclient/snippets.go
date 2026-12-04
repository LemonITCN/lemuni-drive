package cliclient

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Snippet 是某个 AI 客户端的 MCP 接入配置片段（spec §5.1 第 7 项、§13.1）。
type Snippet struct {
	Client string `json:"client"`
	// Where 说明片段放在哪里（命令行 / 配置文件路径）。
	Where string `json:"where"`
	Text  string `json:"text"`
}

// SnippetInput 是生成片段的参数。
type SnippetInput struct {
	// Exe 是本机 lemuni-drive 可执行文件的绝对路径（本机 stdio 接入）。
	Exe string
	// DataDir 非空时在参数里带 --data（非默认数据目录）。
	DataDir string
	// Token 是 MCP 令牌明文；本机接入可以不带（以本机默认 AI 权限运行）。
	Token string
	// URL 是远程 MCP 地址（https://…/mcp）；为空时只生成本机 stdio 片段。
	URL string
}

// Snippets 生成 Claude Code、Cursor、Codex、Claude Desktop、VS Code 的接入片段。
// 远程地址存在时生成 HTTP 接入（Authorization: Bearer 令牌），否则生成本机 stdio 接入。
func Snippets(in SnippetInput) []Snippet {
	const name = "lemuni-drive"
	if in.URL != "" {
		tok := in.Token
		if tok == "" {
			tok = "<MCP 令牌>"
		}
		auth := "Bearer " + tok
		return []Snippet{
			{Client: "Claude Code", Where: "终端执行",
				Text: fmt.Sprintf("claude mcp add --transport http %s %s --header %s", name, shellQuote(in.URL), shellQuote("Authorization: "+auth))},
			{Client: "Cursor", Where: "~/.cursor/mcp.json",
				Text: jsonText(map[string]any{"mcpServers": map[string]any{name: map[string]any{"url": in.URL, "headers": map[string]string{"Authorization": auth}}}})},
			{Client: "Codex", Where: "~/.codex/config.toml（令牌放环境变量 LEMUNI_MCP_TOKEN）",
				Text: fmt.Sprintf("[mcp_servers.%s]\nurl = %s\nbearer_token_env_var = \"LEMUNI_MCP_TOKEN\"\n", name, tomlString(in.URL))},
			{Client: "VS Code", Where: ".vscode/mcp.json",
				Text: jsonText(map[string]any{"servers": map[string]any{name: map[string]any{"type": "http", "url": in.URL, "headers": map[string]string{"Authorization": auth}}}})},
		}
	}
	args := []string{"mcp"}
	if in.DataDir != "" {
		args = append(args, "--data", in.DataDir)
	}
	exe := in.Exe
	if exe == "" {
		exe = "lemuni-drive"
	}
	// 令牌经环境变量 LEMUNI_MCP_TOKEN 传入，不出现在进程参数里
	var env map[string]string
	if in.Token != "" {
		env = map[string]string{"LEMUNI_MCP_TOKEN": in.Token}
	}
	quoted := make([]string, 0, len(args))
	for _, a := range args {
		quoted = append(quoted, shellQuote(a))
	}
	stdio := map[string]any{"command": exe, "args": args}
	vscode := map[string]any{"type": "stdio", "command": exe, "args": args}
	if env != nil {
		stdio["env"] = env
		vscode["env"] = env
	}
	var toml strings.Builder
	fmt.Fprintf(&toml, "[mcp_servers.%s]\ncommand = %s\nargs = [", name, tomlString(exe))
	for i, a := range args {
		if i > 0 {
			toml.WriteString(", ")
		}
		toml.WriteString(tomlString(a))
	}
	toml.WriteString("]\n")
	if in.Token != "" {
		fmt.Fprintf(&toml, "env = { LEMUNI_MCP_TOKEN = %s }\n", tomlString(in.Token))
	}
	claude := fmt.Sprintf("claude mcp add %s", name)
	if in.Token != "" {
		claude += " -e " + shellQuote("LEMUNI_MCP_TOKEN="+in.Token)
	}
	claude += fmt.Sprintf(" -- %s %s", shellQuote(exe), strings.Join(quoted, " "))
	return []Snippet{
		{Client: "Claude Code", Where: "终端执行", Text: claude},
		{Client: "Cursor", Where: "~/.cursor/mcp.json", Text: jsonText(map[string]any{"mcpServers": map[string]any{name: stdio}})},
		{Client: "Codex", Where: "~/.codex/config.toml", Text: toml.String()},
		{Client: "Claude Desktop", Where: "claude_desktop_config.json", Text: jsonText(map[string]any{"mcpServers": map[string]any{name: stdio}})},
		{Client: "VS Code", Where: ".vscode/mcp.json", Text: jsonText(map[string]any{"servers": map[string]any{name: vscode}})},
	}
}

func jsonText(v any) string {
	b, _ := json.MarshalIndent(v, "", "  ")
	return string(b)
}

// tomlString 生成 TOML 基本字符串（JSON 字符串转义与 TOML 基本字符串兼容）。
func tomlString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// shellQuote 给 POSIX shell 加单引号（只含安全字符时原样返回）。
func shellQuote(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./:=@,+", r))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
