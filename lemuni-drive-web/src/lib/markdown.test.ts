import { describe, expect, it } from 'vitest'
import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { renderMarkdown, safeHref } from './markdown'

async function html(src: string) {
  return renderToString(createSSRApp({ render: () => h('div', renderMarkdown(src)) }))
}

describe('Markdown 预览（不使用 v-html）', () => {
  it('HTML 只作为文本显示', async () => {
    const out = await html('<script>alert(1)</script>\n\nhi <img src=x onerror=alert(1)>')
    expect(out).not.toContain('<script')
    expect(out).not.toContain('<img')
    expect(out).toContain('&lt;script&gt;')
  })
  it('只允许 http / https / mailto 链接，图片不加载', async () => {
    const out = await html('[ok](https://a.com) [bad](javascript:alert(1)) ![pic](https://a.com/p.png)')
    expect(out).toContain('href="https://a.com"')
    expect(out).toContain('rel="noopener noreferrer"')
    expect(out).not.toMatch(/href="javascript/)
    expect(out).not.toContain('<img')
    expect(safeHref('data:text/html,x')).toBeNull()
  })
  it('基本结构', async () => {
    const out = await html('# T\n\n- a\n- **b**\n\n```\ncode\n```')
    expect(out).toContain('<h1>T</h1>')
    expect(out).toContain('<strong>b</strong>')
    expect(out).toContain('<pre><code>code\n</code></pre>')
  })
})
