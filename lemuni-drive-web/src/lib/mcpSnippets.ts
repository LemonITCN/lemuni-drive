// MCP 接入配置片段（docs/spec.md §13.1）：远程 HTTP（/mcp + Bearer 令牌）与本机 stdio（lemuni-drive mcp --token）。
// 令牌只在创建后显示一次，片段里直接写入令牌，提醒用户妥善保存。

export interface Snippet {
  id: string
  title: string
  lang: string
  /** 写到哪个文件 / 在哪运行（显示用）。 */
  where: string
  text: string
}

/** 对外地址：优先服务端配置的 public_url，否则当前页面地址。 */
export function mcpURL(publicURL: string | undefined, origin: string): string {
  const base = (publicURL || origin).replace(/\/+$/, '')
  return base + '/mcp'
}

function q(s: string) {
  return JSON.stringify(s)
}

export function mcpSnippets(url: string, token: string, name = 'lemuni-drive'): Snippet[] {
  const auth = `Bearer ${token}`
  return [
    {
      id: 'claude-code',
      title: 'Claude Code',
      lang: 'shell',
      where: 'terminal',
      text: `claude mcp add --transport http ${name} ${url} --header ${q('Authorization: ' + auth)}`,
    },
    {
      id: 'cursor',
      title: 'Cursor',
      lang: 'json',
      where: '~/.cursor/mcp.json',
      text: JSON.stringify({ mcpServers: { [name]: { url, headers: { Authorization: auth } } } }, null, 2),
    },
    {
      id: 'codex',
      title: 'Codex',
      lang: 'toml',
      where: '~/.codex/config.toml',
      text: `[mcp_servers.${name}]\nurl = ${q(url)}\nbearer_token_env_var = "LEMUNI_DRIVE_TOKEN"\n\n# 在启动 Codex 的环境里设置：\n# export LEMUNI_DRIVE_TOKEN=${q(token)}`,
    },
    {
      id: 'stdio',
      title: 'stdio',
      lang: 'json',
      where: 'mcp.json',
      text: JSON.stringify({ mcpServers: { [name]: { command: 'lemuni-drive', args: ['mcp', '--token', token] } } }, null, 2),
    },
  ]
}
