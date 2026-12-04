// Markdown 预览：markdown-it 只做解析（关闭 HTML），再把标记流转换成 Vue 虚拟节点。
// 全程不使用 innerHTML / v-html，用户文件里的任何 HTML 都只会作为文本显示。
// 链接只允许 http / https / mailto，且在新窗口以 noopener noreferrer 打开；图片不加载（避免泄露访问记录），显示为链接。
import MarkdownIt from 'markdown-it'
import type { Token } from 'markdown-it'
import { h, type VNode } from 'vue'

const md = new MarkdownIt({ html: false, linkify: true, typographer: false })

export function safeHref(href: string | null | undefined): string | null {
  if (!href) return null
  const s = href.trim()
  if (/^(https?:|mailto:)/i.test(s)) return s
  return null
}

type Child = VNode | string

function renderInline(tokens: Token[]): Child[] {
  const root: Child[] = []
  const stack: { tag: string; attrs: Record<string, any>; children: Child[] }[] = []
  const push = (c: Child) => (stack.length ? stack[stack.length - 1].children : root).push(c)
  for (const t of tokens) {
    switch (t.type) {
      case 'text':
        push(t.content)
        break
      case 'softbreak':
        push('\n')
        break
      case 'hardbreak':
        push(h('br'))
        break
      case 'code_inline':
        push(h('code', t.content))
        break
      case 'image': {
        const src = safeHref(String(t.attrGet('src') ?? ''))
        const alt = t.content || String(t.attrGet('alt') ?? '') || src || ''
        push(src ? h('a', { href: src, target: '_blank', rel: 'noopener noreferrer', class: 'md-img' }, `[${alt}]`) : `[${alt}]`)
        break
      }
      case 'link_open': {
        const href = safeHref(String(t.attrGet('href') ?? ''))
        stack.push({ tag: href ? 'a' : 'span', attrs: href ? { href, target: '_blank', rel: 'noopener noreferrer' } : {}, children: [] })
        break
      }
      case 'strong_open':
      case 'em_open':
      case 's_open':
        stack.push({ tag: t.tag, attrs: {}, children: [] })
        break
      case 'link_close':
      case 'strong_close':
      case 'em_close':
      case 's_close': {
        const top = stack.pop()
        if (top) push(h(top.tag, top.attrs, top.children))
        break
      }
      case 'html_inline':
        push(t.content)
        break
      default:
        if (t.content) push(t.content)
    }
  }
  while (stack.length) {
    const top = stack.pop()!
    push(h(top.tag, top.attrs, top.children))
  }
  return root
}

const BLOCK_TAGS = new Set(['p', 'h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'ul', 'ol', 'li', 'blockquote', 'table', 'thead', 'tbody', 'tr', 'th', 'td'])

/** 把 Markdown 文本渲染成虚拟节点数组。 */
export function renderMarkdown(src: string): VNode[] {
  const tokens = md.parse(src, {})
  const root: Child[] = []
  const stack: { tag: string; attrs: Record<string, any>; children: Child[] }[] = []
  const push = (c: Child) => (stack.length ? stack[stack.length - 1].children : root).push(c)
  for (const t of tokens) {
    // 紧凑列表里的段落标记为 hidden，不生成 <p>
    if (t.hidden && (t.type === 'paragraph_open' || t.type === 'paragraph_close')) continue
    if (t.nesting === 1 && BLOCK_TAGS.has(t.tag)) {
      const attrs: Record<string, any> = {}
      if (t.tag === 'ol') {
        const start = Number(t.attrGet('start'))
        if (start > 1) attrs.start = start
      }
      const style = String(t.attrGet('style') ?? '')
      if (style && /^text-align:(left|center|right)$/.test(style)) attrs.style = style
      stack.push({ tag: t.tag, attrs, children: [] })
    } else if (t.nesting === -1 && BLOCK_TAGS.has(t.tag)) {
      const top = stack.pop()
      if (top) push(h(top.tag, top.attrs, top.children))
    } else if (t.type === 'inline') {
      for (const c of renderInline(t.children || [])) push(c)
    } else if (t.type === 'fence' || t.type === 'code_block') {
      push(h('pre', h('code', t.content)))
    } else if (t.type === 'hr') {
      push(h('hr'))
    } else if (t.type === 'html_block') {
      push(h('pre', { class: 'md-raw' }, t.content))
    }
  }
  return root.map((c) => (typeof c === 'string' ? h('span', c) : c))
}
