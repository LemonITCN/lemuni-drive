<script lang="ts">
// Markdown 预览：标记流直接转成虚拟节点（lib/markdown.ts），不使用 v-html。
import { defineComponent, h } from 'vue'
import { renderMarkdown } from '@/lib/markdown'

export default defineComponent({
  name: 'MarkdownView',
  props: { source: { type: String, required: true } },
  setup(props) {
    return () => h('div', { class: 'md' }, renderMarkdown(props.source))
  },
})
</script>

<style>
.md { font-size: 14.5px; line-height: 1.7; color: var(--text); word-wrap: break-word; max-width: 860px; margin: 0 auto; }
.md h1, .md h2, .md h3, .md h4 { line-height: 1.3; margin: 1.4em 0 .6em; font-weight: 600; }
.md h1 { font-size: 1.8em; } .md h2 { font-size: 1.45em; padding-bottom: .3em; border-bottom: 1px solid var(--border); } .md h3 { font-size: 1.2em; }
.md p, .md ul, .md ol, .md blockquote, .md pre, .md table { margin: 0 0 1em; }
.md code { font-family: var(--font-mono); font-size: .88em; background: var(--code-bg); color: var(--code-text); padding: .15em .35em; border-radius: 4px; }
.md pre { background: var(--bg-sunken); border-radius: var(--radius-m); padding: 12px 14px; overflow: auto; }
.md pre code { background: none; color: var(--text); padding: 0; font-size: 13px; }
.md blockquote { border-left: 3px solid var(--border-strong); margin-left: 0; padding-left: 14px; color: var(--text-2); }
.md a { color: var(--accent); text-decoration: none; } .md a:hover { text-decoration: underline; }
.md table { border-collapse: collapse; display: block; overflow: auto; }
.md th, .md td { border: 1px solid var(--border-strong); padding: 6px 10px; }
.md hr { border: 0; border-top: 1px solid var(--border); margin: 1.6em 0; }
.md-raw { color: var(--text-2); }
</style>
