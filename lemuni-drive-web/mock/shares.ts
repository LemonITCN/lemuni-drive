// 模拟接口：打开别人的分享链接（docs/spec.md §8.4，POST /shares/parse、/shares/inspect、/shares/save）。
// 只在 npm run dev:mock / selftest 里用。几条固定的「别人分享的链接」覆盖界面要显示的各种情况：
//   - 百度网盘：https://pan.baidu.com/s/1LmDemoCourse2026?pwd=lm8k —— 三层嵌套目录、「03 素材库」136 项分页；
//   - 夸克：https://pan.quark.cn/s/9f3c2a1b7e8d 提取码 q7Zx —— 不带提取码时报 share_password_required，错了也是；
//   - 阿里云盘：https://www.alipan.com/s/Xk2mPq9Wn4T —— 已失效（share_unavailable）；
//   - 123 云盘：https://www.123pan.com/s/abcd-Ef12 —— 网盘要求人工验证（verification_required）；
//   - 115：https://115cdn.com/s/swz8k1a3n7x?password=x9k2 —— 没有已登录的 115 存储（not_supported）；
//   - 迅雷：https://pan.xunlei.com/s/VNdemoXunlei01 —— 识别出网盘但暂不支持（supported: false）。
// 打开分享根目录故意慢 0.9 秒，用来看加载状态。
import { createHash } from 'node:crypto'

type Json = Record<string, any>

interface Provider { id: string; name: string; hosts: RegExp; supported: boolean; anonymous: boolean }

// 驱动 ID 以 internal/vfs/share.go 为准（cloud115、pan123）
const PROVIDERS: Provider[] = [
  { id: 'baidu', name: '百度网盘', hosts: /(^|\.)pan\.baidu\.com$/, supported: true, anonymous: false },
  { id: 'aliyundrive', name: '阿里云盘', hosts: /(^|\.)(alipan|aliyundrive)\.com$/, supported: true, anonymous: true },
  { id: 'quark', name: '夸克网盘', hosts: /(^|\.)pan\.quark\.cn$/, supported: true, anonymous: false },
  { id: 'uc', name: 'UC 网盘', hosts: /(^|\.)drive\.uc\.cn$/, supported: true, anonymous: false },
  { id: 'cloud115', name: '115 网盘', hosts: /(^|\.)(115|115cdn)\.com$/, supported: true, anonymous: false },
  { id: 'pan123', name: '123 云盘', hosts: /(^|\.)(123pan\.com|123pan\.cn|123684\.com|123912\.com)$/, supported: true, anonymous: true },
  { id: 'tianyi', name: '天翼云盘', hosts: /(^|\.)cloud\.189\.cn$/, supported: true, anonymous: true },
  { id: 'xunlei', name: '迅雷云盘', hosts: /(^|\.)pan\.xunlei\.com$/, supported: false, anonymous: false },
  { id: 'lanzou', name: '蓝奏云', hosts: /(^|\.)lanzou[a-z]*\.com$/, supported: false, anonymous: false },
]

interface Link { provider: string; provider_name: string; supported: boolean; url: string; id: string; has_password: boolean; sub_path?: string; password: string }

const URL_RE = /(?:https?:\/\/)?(?:[a-z0-9-]+\.)+[a-z]{2,}(?:\/[^\s"'<>\u0080-\uffff]*)?/gi
const NEAR = /(?:提取码|访问码|密码|提取|code|pwd)\s*[:：=]?\s*([A-Za-z0-9]{4,8})(?![A-Za-z0-9])/i

export function parseText(text: string): Link[] {
  const out: Link[] = []
  for (const m of String(text || '').matchAll(URL_RE)) {
    let u: URL
    try {
      u = new URL(/^https?:/i.test(m[0]) ? m[0] : 'https://' + m[0])
    } catch {
      continue
    }
    const host = u.hostname.toLowerCase()
    const p = PROVIDERS.find((x) => x.hosts.test(host))
    if (!p) continue
    const segs = u.pathname.split('/').filter(Boolean)
    const sid = u.searchParams.get('surl') || (['s', 't'].includes(segs[0]) ? segs[1] : '') || ''
    if (!sid) continue
    let password = ''
    for (const k of ['pwd', 'password', 'passcode']) if (u.searchParams.get(k)) password = u.searchParams.get(k)!
    if (!password) {
      const after = text.slice((m.index || 0) + m[0].length, (m.index || 0) + m[0].length + 60)
      password = NEAR.exec(after)?.[1] || ''
    }
    const clean = `https://${host}${u.pathname}`
    if (out.some((x) => x.url === clean)) continue
    out.push({ provider: p.id, provider_name: p.name, supported: p.supported, url: clean, id: sid, has_password: !!password, password })
  }
  return out
}

// ---------------- 固定的分享内容 ----------------

interface SEntry { path: string; name: string; is_dir: boolean; size: number; mod_time: string; id: string; hashes?: Record<string, string> }
interface Share { provider: string; id: string; password?: string; title: string; owner: string; created: string; expires?: string; entries: Map<string, SEntry>; children: Map<string, string[]> }

const day = 864e5
function iso(daysAgo: number) {
  return new Date(Date.UTC(2026, 11, 5, 10, 0, 0) - daysAgo * day).toISOString()
}
function sid(s: string) {
  return createHash('md5').update(s).digest('hex').slice(0, 12)
}

function build(provider: string, id: string, meta: Omit<Share, 'provider' | 'id' | 'entries' | 'children'>, spec: [string, number?][]): Share {
  const sh: Share = { provider, id, ...meta, entries: new Map(), children: new Map([['/', []]]) }
  const ensureDir = (p: string) => {
    if (p === '/' || sh.entries.has(p)) return
    const parent = p.slice(0, p.lastIndexOf('/')) || '/'
    ensureDir(parent)
    sh.entries.set(p, { path: p, name: p.slice(p.lastIndexOf('/') + 1), is_dir: true, size: -1, mod_time: iso(20), id: sid(provider + p) })
    sh.children.get(parent)!.push(p)
    sh.children.set(p, [])
  }
  spec.forEach(([p, size], i) => {
    if (p.endsWith('/')) return ensureDir(p.slice(0, -1))
    const parent = p.slice(0, p.lastIndexOf('/')) || '/'
    ensureDir(parent)
    sh.entries.set(p, { path: p, name: p.slice(p.lastIndexOf('/') + 1), is_dir: false, size: Math.round(size ?? 1024), mod_time: iso(10 + (i % 40)), id: sid(provider + p), hashes: { md5: createHash('md5').update(p).digest('hex') } })
    sh.children.get(parent)!.push(p)
  })
  return sh
}

const MB = 1024 * 1024
const GB = 1024 * MB
const baidu = build('baidu', '1LmDemoCourse2026', { password: 'lm8k', title: '2026 产品设计课程（完整版）', owner: '林**', created: iso(15), expires: iso(-45) }, [
  ['/01 课程视频/第一章 设计基础/01 课程导入.mp4', 420 * MB],
  ['/01 课程视频/第一章 设计基础/02 设计思维.mp4', 612 * MB],
  ['/01 课程视频/第一章 设计基础/03 用户研究方法.mp4', 735 * MB],
  ['/01 课程视频/第一章 设计基础/本章课件.pdf', 18 * MB],
  ['/01 课程视频/第二章 交互设计/04 信息架构.mp4', 688 * MB],
  ['/01 课程视频/第二章 交互设计/05 原型与流程.mp4', 802 * MB],
  ['/01 课程视频/第二章 交互设计/06 可用性测试.mp4', 559 * MB],
  ['/01 课程视频/第三章 视觉规范/07 栅格与排版.mp4', 641 * MB],
  ['/01 课程视频/第三章 视觉规范/08 色彩系统.mp4', 597 * MB],
  ['/01 课程视频/第三章 视觉规范/示例素材/配色板-浅色.png', 2.4 * MB],
  ['/01 课程视频/第三章 视觉规范/示例素材/配色板-深色.png', 2.6 * MB],
  ['/01 课程视频/第三章 视觉规范/示例素材/图标规范.svg', 0.3 * MB],
  ['/02 课件与讲义/第一章讲义.pdf', 12 * MB],
  ['/02 课件与讲义/第二章讲义.pdf', 15 * MB],
  ['/02 课件与讲义/第三章讲义.pdf', 9 * MB],
  ['/02 课件与讲义/课堂演示.pptx', 86 * MB],
  ['/02 课件与讲义/参考书目.xlsx', 0.2 * MB],
  ...Array.from({ length: 136 }, (_, i) => [`/03 素材库/参考图-${String(i + 1).padStart(3, '0')}.jpg`, Math.round((1.8 + (i % 7) * 0.35) * MB)] as [string, number]),
  ['/04 作业模板/作业一-用户访谈.docx', 0.4 * MB],
  ['/04 作业模板/作业二-竞品分析.xlsx', 0.3 * MB],
  ['/04 作业模板/作业三-设计稿源文件.zip', 240 * MB],
  ['/README.txt', 3 * 1024],
  ['/课程目录.pdf', 1.2 * MB],
  ['/结课证书模板.docx', 0.6 * MB],
])
const quark = build('quark', '9f3c2a1b7e8d', { password: 'q7Zx', title: '自然纪录片合集 4K', owner: '夸克用户_8a2', created: iso(3) }, [
  ...Array.from({ length: 6 }, (_, i) => [`/第一季/S01E0${i + 1}.mkv`, Math.round((3.6 + i * 0.2) * GB)] as [string, number]),
  ...Array.from({ length: 6 }, (_, i) => [`/第二季/S02E0${i + 1}.mkv`, Math.round((3.9 + i * 0.15) * GB)] as [string, number]),
  ['/字幕/第一季中英双语.zip', 4 * MB],
  ['/字幕/第二季中英双语.zip', 5 * MB],
  ['/说明.txt', 1024],
])
const SHARES = [baidu, quark]

function findShare(l: Link) {
  return SHARES.find((s) => s.provider === l.provider && s.id === l.id)
}

function subtree(sh: Share, p: string): { files: number; size: number } {
  const e = sh.entries.get(p)
  if (e && !e.is_dir) return { files: 1, size: e.size }
  let files = 0
  let size = 0
  for (const c of sh.children.get(p) || []) {
    const r = subtree(sh, c)
    files += r.files
    size += r.size
  }
  return { files, size }
}

// ---------------- 接口 ----------------

export interface ShareDeps {
  storages: () => Json[]
  createTask: (t: Json) => Json
  fail: (status: number, code: string, message: string) => void
  send: (body: unknown) => void
}

function writable(s: Json) {
  return s.status === 'ok' && !s.disabled && !s.read_only && ['write', 'delete', 'manage'].includes(s.my_perm)
}

/** 处理 /shares/parse、/shares/inspect、/shares/save；不是这三个时返回 false。 */
export async function handleShares(p: string, m: string, body: Json, d: ShareDeps): Promise<boolean> {
  if (m !== 'POST' || !['/shares/parse', '/shares/inspect', '/shares/save'].includes(p)) return false
  const links = parseText(String(body.text || ''))
  if (p === '/shares/parse') {
    d.send({ links: links.map(({ password: _pw, ...l }) => l) })
    return true
  }
  if (!links.length) {
    d.fail(400, 'invalid_argument', '没有识别到分享链接')
    return true
  }
  const idx = Number.isInteger(body.index) ? body.index : Math.max(0, links.findIndex((l) => l.supported))
  const link = links[idx] || links[0]
  const prov = PROVIDERS.find((x) => x.id === link.provider)!
  if (!link.supported) {
    d.fail(400, 'not_supported', `暂不支持${link.provider_name}的分享链接`)
    return true
  }
  if (p === '/shares/inspect') await new Promise((r) => setTimeout(r, !body.path || body.path === '/' ? 900 : 350))

  // 打开身份
  const own = d.storages().filter((s) => s.driver === link.provider && s.status === 'ok' && !s.disabled)
  const canSaveTo = own.filter(writable).map((s) => s.name).sort()
  if (link.provider === 'aliyundrive') {
    d.fail(410, 'share_unavailable', '分享已失效：分享者已取消分享或链接已过期')
    return true
  }
  if (link.provider === 'pan123') {
    d.fail(403, 'verification_required', '123 云盘要求完成安全验证（滑块），请在浏览器里打开链接完成验证后重试')
    return true
  }
  const viaStorage = typeof body.via_storage === 'string' && body.via_storage ? own.find((s) => s.name === body.via_storage) : own.sort((a, b) => a.name.localeCompare(b.name))[0]
  if (!viaStorage && !prov.anonymous) {
    d.fail(400, 'not_supported', `${link.provider_name}的分享需要登录后才能浏览，请先添加一个已登录的${link.provider_name}存储`)
    return true
  }
  const sh = findShare(link)
  if (!sh) {
    d.fail(410, 'share_unavailable', '分享不存在或已被取消')
    return true
  }
  const pwd = String(body.password || link.password || '')
  if (sh.password && pwd !== sh.password) {
    d.fail(403, 'share_password_required', pwd ? '提取码不正确' : '这个分享需要提取码')
    return true
  }

  if (p === '/shares/inspect') {
    const path = typeof body.path === 'string' && body.path ? body.path : '/'
    if (!sh.children.has(path)) {
      d.fail(404, 'not_found', '分享里没有这个目录')
      return true
    }
    const depth = Math.min(10, Math.max(1, Number(body.depth) || 1))
    const max = Math.min(5000, Math.max(1, Number(body.max_entries) || 500))
    // 按深度优先展开，再按游标（偏移）分页
    const all: SEntry[] = []
    const walk = (dir: string, lvl: number) => {
      for (const c of sh.children.get(dir) || []) {
        const e = sh.entries.get(c)!
        all.push(e)
        if (e.is_dir && lvl < depth) walk(c, lvl + 1)
      }
    }
    walk(path, 1)
    const start = Number(body.cursor) || 0
    const page = all.slice(start, start + max)
    const next = start + max < all.length ? String(start + max) : ''
    const total = subtree(sh, '/')
    d.send({
      provider: link.provider, provider_name: link.provider_name, link: link.url,
      info: { title: sh.title, owner: sh.owner, created: sh.created, expires: sh.expires || null, file_count: total.files, total_size: total.size },
      path, entries: page, next_cursor: next || undefined, truncated: !!next,
      stats: { files: page.filter((e) => !e.is_dir).length, dirs: page.filter((e) => e.is_dir).length, size: page.reduce((s, e) => s + Math.max(0, e.size), 0) },
      opened_via: viaStorage ? viaStorage.name : 'anonymous', can_save_to: canSaveTo,
    })
    return true
  }

  // ---- 转存 ----
  const target = String(body.target || '')
  const tname = target.split('/').filter(Boolean)[0] || ''
  const ts = d.storages().find((s) => s.name === tname)
  if (!ts) {
    d.fail(400, 'invalid_argument', '目标路径要以存储名开头，如 /百度网盘-工作/转存')
    return true
  }
  if (!writable(ts)) {
    d.fail(403, 'permission_denied', '对目标位置没有写入权限')
    return true
  }
  const paths: string[] = body.all ? ['/'] : Array.isArray(body.paths) ? body.paths.filter((x: unknown) => typeof x === 'string') : []
  if (!paths.length || paths.some((x) => x !== '/' && !sh.entries.has(x))) {
    d.fail(400, 'invalid_argument', '请选择要转存的条目')
    return true
  }
  const cross = ts.driver !== link.provider
  let via = ''
  if (cross) {
    via = typeof body.via_storage === 'string' ? body.via_storage : canSaveTo[0] || ''
    if (!via || !canSaveTo.includes(via)) {
      d.fail(400, 'not_supported', `跨网盘转存需要一个可写的${link.provider_name}存储作为中转`)
      return true
    }
  }
  let files = 0
  let size = 0
  for (const x of paths) {
    const r = subtree(sh, x)
    files += r.files
    size += r.size
  }
  const top = paths.flatMap((x) => (x === '/' ? sh.children.get('/')! : [x])).map((x) => sh.entries.get(x)!).map((e) => ({ name: e.name, is_dir: e.is_dir, size: e.size }))
  const t = d.createTask({
    spec: { kind: 'share_save', src: link.url, dst: target, conflict: body.conflict || 'rename', via_storage: via || undefined },
    files_total: files, bytes_total: size, speed: cross ? 12 * MB : Math.max(size / 4, 1), mock_items: top,
  })
  d.send({ task: t })
  return true
}
