// 统一命名空间路径（docs/spec.md §7）：/<存储名>/<存储内路径>，/ 分隔。
// 与内核 vfs.CleanPath 规则一致：不允许 .、..、反斜杠、控制字符；去掉多余的 / 与结尾 /。

// eslint-disable-next-line no-control-regex
const CONTROL = /[\u0000-\u001f\u007f]/

/** 规范化路径；不合法时返回 null。空串视为根。 */
export function normalizePath(p: string | null | undefined): string | null {
  const s = (p ?? '').trim()
  if (s === '' || s === '/') return '/'
  if (s.includes('\\') || CONTROL.test(s)) return null
  const parts = s.split('/').filter((x) => x !== '')
  for (const x of parts) if (x === '.' || x === '..') return null
  return '/' + parts.join('/')
}

export function joinPath(dir: string, name: string): string {
  const d = dir === '/' ? '' : dir.replace(/\/+$/, '')
  return d + '/' + name.replace(/^\/+/, '')
}

export function parentPath(p: string): string {
  if (!p || p === '/') return '/'
  const i = p.replace(/\/+$/, '').lastIndexOf('/')
  return i <= 0 ? '/' : p.slice(0, i)
}

export function baseName(p: string): string {
  if (!p || p === '/') return ''
  const s = p.replace(/\/+$/, '')
  return s.slice(s.lastIndexOf('/') + 1)
}

export function segments(p: string): string[] {
  return (p || '/').split('/').filter(Boolean)
}

/** 路径所属的根下条目名（存储名或远程服务器名）。 */
export function topName(p: string): string {
  return segments(p)[0] || ''
}

/** a 是否等于 b 或在 b 之下。 */
export function isWithin(a: string, b: string): boolean {
  if (b === '/') return true
  return a === b || a.startsWith(b + '/')
}

/** 文件名是否可用（单段名字）。 */
export function validName(name: string): boolean {
  const n = name.trim()
  if (!n || n === '.' || n === '..') return false
  if (n.includes('/') || n.includes('\\') || CONTROL.test(n)) return false
  return new TextEncoder().encode(n).length <= 255
}

export function extOf(name: string): string {
  const i = name.lastIndexOf('.')
  return i > 0 ? name.slice(i + 1).toLowerCase() : ''
}
