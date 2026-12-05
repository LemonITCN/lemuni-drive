// 「打开分享链接」对话框的纯逻辑（docs/spec.md §8.4）：粘贴文本的预判、提取码识别、
// 目录树勾选（父子联动、按需展开）、已选统计与转存参数。界面在 views/files/ShareOpenDialog.vue。
import type { ShareEntry, ShareInfo } from '@/api/types'
import { readJSON, writeJSON } from './localStore'
import { abbrev } from './brand'

// ---------------- 文本预判 ----------------

// 已知网盘分享 / 短链域名的片段：粘贴的文本里有这些、或有 http(s) 地址时才调 /shares/parse（parse 本身不联网，这里只是少发无关请求）。
const HOST_HINT = /(?:pan\.baidu\.com|alipan\.com|aliyundrive\.com|quark\.cn|drive\.uc\.cn|115\.com|115cdn\.com|123pan\.c(?:om|n)|123\d{3}\.com|cloud\.189\.cn|189\.cn\/t|xunlei\.com|lanzou[a-z]*\.com|t\.cn\/)/i
const URL_HINT = /https?:\/\/[^\s]+/i

/** 粘贴的文本可能含分享链接（宽松判断，最终以 /shares/parse 为准）。 */
export function maybeShareText(text: string | null | undefined): boolean {
  const s = (text || '').trim()
  if (!s || s.length > 8000) return false
  return URL_HINT.test(s) || HOST_HINT.test(s)
}

// ---------------- 提取码 ----------------

const PARAM_KEYS = ['pwd', 'password', 'passcode', 'code']
// 关键字后面 4–8 位字母数字（与内核 internal/sharelink 的规则一致）
const NEAR = /(?:提取码|访问码|密码|提取|code|pwd)\s*[:：=]?\s*([A-Za-z0-9]{4,8})(?![A-Za-z0-9])/i

/**
 * 从文本里识别提取码：地址参数（pwd、password、passcode）优先；否则取链接后 60 个字符内
 * 「提取码 / 访问码 / 密码 / 提取 / code / pwd」后面的 4–8 位字母数字。
 * url 是 /shares/parse 返回的规范化地址（可为空：此时取文本里第一个地址）。只用于预填输入框，内核会再识别一次。
 */
export function extractPassword(text: string, url?: string): string {
  const s = text || ''
  const urls = Array.from(s.matchAll(/(?:https?:\/\/)?[a-z0-9.-]+\.[a-z]{2,}\/[^\s"'<>\u0080-\uffff]*/gi))
  // 找到与规范化地址对应的那一段（按分享标识或路径匹配），否则取第一段
  let hit = urls[0]
  if (url) {
    const key = tail(url)
    hit = urls.find((m) => key && m[0].includes(key)) || hit
  }
  if (hit) {
    try {
      const u = new URL(/^https?:/i.test(hit[0]) ? hit[0] : 'https://' + hit[0])
      for (const k of PARAM_KEYS) {
        const v = u.searchParams.get(k)
        if (v && /^[A-Za-z0-9]{4,8}$/.test(v)) return v
      }
    } catch {
      /* 不是合法地址，继续看附近文本 */
    }
    const after = s.slice((hit.index || 0) + hit[0].length, (hit.index || 0) + hit[0].length + 60)
    const m = NEAR.exec(after)
    if (m) return m[1]
    // 「提取码：xxxx 链接：https://…」这种写在前面的
    const before = s.slice(Math.max(0, (hit.index || 0) - 60), hit.index || 0)
    const b = NEAR.exec(before)
    return b ? b[1] : ''
  }
  const m = NEAR.exec(s)
  return m ? m[1] : ''
}

function tail(url: string): string {
  try {
    const u = new URL(url)
    const segs = u.pathname.split('/').filter(Boolean)
    return segs[segs.length - 1] || u.searchParams.get('surl') || ''
  } catch {
    return ''
  }
}

// ---------------- 分享内路径 ----------------

export function shareParent(p: string): string {
  if (!p || p === '/') return '/'
  const i = p.replace(/\/+$/, '').lastIndexOf('/')
  return i <= 0 ? '/' : p.slice(0, i)
}

/** a 是不是 p 的祖先（不含相等）。 */
export function isAncestor(a: string, p: string): boolean {
  if (a === p) return false
  return a === '/' ? p.startsWith('/') : p.startsWith(a + '/')
}

// ---------------- 目录树与勾选 ----------------

/** 已加载的目录：children 是子条目路径（按网盘返回顺序），complete 表示已经读完全部分页。 */
export interface DirNode {
  children: string[]
  complete: boolean
  cursor?: string
}

export interface TreeData {
  /** 根目录（分享内路径，通常是 /，链接指向子目录时是 sub_path）。 */
  root: string
  entries: Map<string, ShareEntry>
  dirs: Map<string, DirNode>
}

export function emptyTree(root = '/'): TreeData {
  return { root, entries: new Map(), dirs: new Map() }
}

/** 把一页列表并入树。first=true 表示这是该目录的第一页（覆盖旧内容）。 */
export function mergePage(tree: TreeData, dir: string, items: ShareEntry[], next: string | undefined, first: boolean) {
  const node = tree.dirs.get(dir)
  const children = first || !node ? [] : node.children.slice()
  for (const e of items) {
    tree.entries.set(e.path, e)
    if (!children.includes(e.path)) children.push(e.path)
  }
  tree.dirs.set(dir, { children, complete: !next, cursor: next || undefined })
}

/** 条目是否被选中（自己或任一祖先在选择集里）。 */
export function isChecked(sel: ReadonlySet<string>, path: string): boolean {
  if (sel.has(path)) return true
  for (const s of sel) if (isAncestor(s, path)) return true
  return false
}

/** 勾选框状态：all / some（子孙有选中，显示半选）/ none。 */
export function checkState(sel: ReadonlySet<string>, path: string): 'all' | 'some' | 'none' {
  if (isChecked(sel, path)) return 'all'
  for (const s of sel) if (isAncestor(path, s)) return 'some'
  return 'none'
}

/**
 * 取消勾选一个「因祖先被选中而选中」的条目时，需要把祖先拆成它的兄弟条目；
 * 为此祖先到该条目之间的每一级目录都要读完全部分页。返回还没读完的目录（为空表示可以直接拆）。
 */
export function dirsToCompleteBeforeUncheck(tree: TreeData, sel: ReadonlySet<string>, path: string): string[] {
  const anc = selectedAncestor(sel, path)
  if (!anc) return []
  const out: string[] = []
  for (let d = shareParent(path); ; d = shareParent(d)) {
    const n = tree.dirs.get(d)
    if (!n || !n.complete) out.push(d)
    if (d === anc || d === '/') break
  }
  return out.reverse()
}

function selectedAncestor(sel: ReadonlySet<string>, path: string): string | undefined {
  let best: string | undefined
  for (const s of sel) if (isAncestor(s, path) && (!best || s.length < best.length)) best = s
  return best
}

/**
 * 切换一个条目的勾选，返回新的选择集（保持「最小集合」：选中的目录不再单列其子孙）。
 * 取消勾选「因祖先被选中而选中」的条目时，调用方须先用 dirsToCompleteBeforeUncheck 确认各级目录已读完。
 */
export function toggleSelect(tree: TreeData, sel: ReadonlySet<string>, path: string): Set<string> {
  const out = new Set(sel)
  if (out.has(path)) {
    out.delete(path)
    return out
  }
  const anc = selectedAncestor(out, path)
  if (anc) {
    // 把祖先拆成「除通往 path 那一支以外的兄弟」，逐级向下
    out.delete(anc)
    let keep = path
    const chain: string[] = []
    for (let d = shareParent(path); ; d = shareParent(d)) {
      chain.push(d)
      if (d === anc || d === '/') break
    }
    for (const d of chain) {
      for (const c of tree.dirs.get(d)?.children || []) if (c !== keep) out.add(c)
      keep = d
    }
    return collapse(tree, out)
  }
  // 勾选：去掉已选的子孙
  for (const s of Array.from(out)) if (isAncestor(path, s)) out.delete(s)
  out.add(path)
  return collapse(tree, out)
}

/** 读完的目录里子条目全被选中时，合并为选中该目录（根目录除外：根由「全选」表示）。 */
export function collapse(tree: TreeData, sel: Set<string>): Set<string> {
  let changed = true
  while (changed) {
    changed = false
    for (const [dir, node] of tree.dirs) {
      if (dir === tree.root || !node.complete || !node.children.length || sel.has(dir) || isChecked(sel, dir)) continue
      if (node.children.every((c) => sel.has(c))) {
        for (const c of node.children) sel.delete(c)
        sel.add(dir)
        changed = true
      }
    }
  }
  return sel
}

/** 根目录是否全选（根已读完且每个子条目都被选中）。 */
export function allSelected(tree: TreeData, sel: ReadonlySet<string>): boolean {
  const n = tree.dirs.get(tree.root)
  return !!n && n.complete && n.children.length > 0 && n.children.every((c) => isChecked(sel, c))
}

/** 全选 / 全不选：全选时选中根目录已加载的全部子条目（根没读完时转存参数用 all，见 saveSelection）。 */
export function selectAll(tree: TreeData, on: boolean): Set<string> {
  if (!on) return new Set()
  return new Set(tree.dirs.get(tree.root)?.children || [])
}

export interface SelectionSummary {
  files: number
  dirs: number
  /** 已知部分的总大小。 */
  size: number
  /** 有目录大小未知（没展开读完）：size 只是下限。 */
  partial: boolean
}

/** 已选的数量与大小。整份分享全选且网盘给了统计时用网盘的统计。 */
export function summarize(tree: TreeData, sel: ReadonlySet<string>, info?: ShareInfo | null, wholeShare = false): SelectionSummary {
  if (wholeShare && info && info.total_size >= 0 && tree.root === '/') {
    let dirs = 0
    let files = 0
    for (const c of tree.dirs.get(tree.root)?.children || []) tree.entries.get(c)?.is_dir ? dirs++ : files++
    return { files: info.file_count >= 0 ? info.file_count : files, dirs: info.file_count >= 0 ? 0 : dirs, size: info.total_size, partial: false }
  }
  const out: SelectionSummary = { files: 0, dirs: 0, size: 0, partial: false }
  for (const p of sel) {
    const e = tree.entries.get(p)
    if (!e) continue
    if (!e.is_dir) {
      out.files++
      out.size += Math.max(0, e.size)
      continue
    }
    out.dirs++
    if (e.size >= 0) {
      out.size += e.size
      continue
    }
    const sub = subtreeSize(tree, p)
    if (sub == null) out.partial = true
    else out.size += sub
  }
  return out
}

/** 目录下全部文件的大小（子树都读完时），否则 null。 */
export function subtreeSize(tree: TreeData, dir: string): number | null {
  const n = tree.dirs.get(dir)
  if (!n || !n.complete) return null
  let sum = 0
  for (const c of n.children) {
    const e = tree.entries.get(c)
    if (!e) continue
    if (!e.is_dir) sum += Math.max(0, e.size)
    else if (e.size >= 0) sum += e.size
    else {
      const s = subtreeSize(tree, c)
      if (s == null) return null
      sum += s
    }
  }
  return sum
}

/** 转存参数：整份分享（根目录全选或用户点了全选而根还没读完）用 all（链接指向子目录时转存该目录），否则列出所选的分享内路径。 */
export function saveSelection(tree: TreeData, sel: ReadonlySet<string>, wholeShare: boolean): { all: true } | { paths: string[] } {
  if (wholeShare || allSelected(tree, sel)) return tree.root === '/' ? { all: true } : { paths: [tree.root] }
  return { paths: Array.from(sel).sort() }
}

// ---------------- 显示 ----------------

/** 网盘图标上的字：名字以两三位字母数字开头再接空格或中文（115 网盘、123 云盘、UC 网盘）时用这一段，否则用两字缩写。 */
export function providerMark(name: string): string {
  const s = (name || '').trim()
  const head = /^([A-Za-z0-9]{2,3})(?=\s|[㐀-鿿]|$)/.exec(s)
  return head ? head[1] : abbrev(s)
}

// ---------------- 目标位置 ----------------

const LAST_DIR_KEY = 'ld.shareSave.lastDir'

/** 每个存储上次转存到的目录（统一路径）。 */
export function lastSaveDir(storage: string): string {
  const m = readJSON<Record<string, string>>(LAST_DIR_KEY, {})
  const v = m[storage.toLowerCase()]
  return typeof v === 'string' && v.toLowerCase().startsWith('/' + storage.toLowerCase()) ? v : '/' + storage
}

export function rememberSaveDir(target: string) {
  const storage = target.split('/').filter(Boolean)[0]
  if (!storage) return
  const m = readJSON<Record<string, string>>(LAST_DIR_KEY, {})
  m[storage.toLowerCase()] = target
  writeJSON(LAST_DIR_KEY, m)
}

/** 默认目标：同网盘第一个可直接转存的存储的上次转存目录；没有时为空（让用户自己选）。 */
export function defaultTarget(canSaveTo: string[]): string {
  return canSaveTo.length ? lastSaveDir(canSaveTo[0]) : ''
}
