// 模拟接口：访问链接（docs/spec.md §8.5，/fs/public-link*）与「我的分享」（GET /shares 的 {items, errors}）。
// 固定数据：
// - oss-prod（oss）：存储桶公共读；默认域名、传输加速、自定义源站（static.example.com）、CDN（不可签名）；签名不限时长。
//   其中 config.json 的对象 ACL 是私有读（与桶不一致，带 warning）。
// - 腾讯云（cos_account）/<桶>：权限未知；默认域名 + 静态网站域名；warning「密钥没有 CDN 读权限」。账号根目录（桶列表）报 bad_request。
// - home-server/s3-backup（远程服务器上的 s3）：私有读；签名最长 7 天；手填域名 files.example.net 不可签名。
// - 其他存储：not_supported。
// 「我的分享」：百度网盘-工作两条、夸克一条；百度网盘登录失效 → errors。

export interface Domain {
  host: string
  scheme: string
  kind: string
  signable: boolean
  default?: boolean
  note?: string
  note_en?: string
}
export interface Info {
  public: boolean | null
  public_source?: string
  domains: Domain[]
  max_expires_seconds: number
  warnings?: string[]
  warnings_en?: string[]
}
export type Result<T> = { ok: true; body: T } | { ok: false; status: number; code: string; message: string }

const CDN_NOTE = '只能生成公开地址；私有读的存储桶经 CDN 访问需要在 CDN 控制台开启回源鉴权'
const CDN_NOTE_EN = 'Only public links; a private bucket served through the CDN needs origin authentication enabled in the CDN console'
const SEVEN_DAYS = 7 * 86400

function bad(code: string, message: string, status = 400): Result<never> {
  return { ok: false, status, code, message }
}

/** 路径 → 驱动配置：桶名、桶内路径、域名、权限。 */
interface Target {
  key: string
  info: Info
}

export function resolve(path: string, bucketRegion: (bucket: string) => string | undefined): Result<Target> {
  const segs = path.split('/').filter(Boolean)
  const top = segs[0] || ''
  if (top === 'oss-prod') {
    const key = segs.slice(1).join('/')
    const objPrivate = key === 'config.json'
    return {
      ok: true,
      body: {
        key,
        info: {
          public: !objPrivate,
          public_source: objPrivate ? 'object_acl' : 'bucket_acl',
          domains: [
            { host: 'prod-releases.oss-cn-hangzhou.aliyuncs.com', scheme: 'https', kind: 'default', signable: true, default: true },
            { host: 'prod-releases.oss-accelerate.aliyuncs.com', scheme: 'https', kind: 'accelerate', signable: true },
            { host: 'static.example.com', scheme: 'https', kind: 'custom_origin', signable: true },
            { host: 'cdn.example.com', scheme: 'https', kind: 'cdn', signable: false, note: CDN_NOTE, note_en: CDN_NOTE_EN },
          ],
          max_expires_seconds: 0,
          ...(objPrivate
            ? {
                warnings: ['对象 ACL 与存储桶不一致：经 CDN 或自定义域名访问时以存储桶权限为准'],
                warnings_en: ['The object ACL differs from the bucket: through a CDN or custom domain the bucket permission applies'],
              }
            : {}),
        },
      },
    }
  }
  if (top === '腾讯云') {
    if (segs.length < 2) return bad('bad_request', '请在存储桶里选择文件或文件夹')
    const bucket = segs[1]
    const region = bucketRegion(bucket) || 'ap-guangzhou'
    return {
      ok: true,
      body: {
        key: segs.slice(2).join('/'),
        info: {
          public: null,
          domains: [
            { host: `${bucket}.cos.${region}.myqcloud.com`, scheme: 'https', kind: 'default', signable: true, default: true },
            { host: `${bucket}.cos-website.${region}.myqcloud.com`, scheme: 'https', kind: 'website', signable: false, note: '静态网站域名只能生成公开地址', note_en: 'Static website domains only serve public links' },
          ],
          max_expires_seconds: 0,
          warnings: ['密钥没有 CDN 读权限（cdn:DescribeDomains），未列出 CDN 加速域名', '密钥没有读取存储桶 ACL 的权限，无法判断是否公共读'],
          warnings_en: ['The key has no CDN read permission (cdn:DescribeDomains); CDN domains are not listed', 'The key cannot read the bucket ACL, so public access is unknown'],
        },
      },
    }
  }
  if (top === 'home-server' && segs[1] === 's3-backup') {
    return {
      ok: true,
      body: {
        key: segs.slice(2).join('/'),
        info: {
          public: false,
          public_source: 'bucket_policy',
          domains: [
            { host: 's3-backup.s3.us-east-1.amazonaws.com', scheme: 'https', kind: 'default', signable: true, default: true },
            { host: 'files.example.net', scheme: 'https', kind: 'manual', signable: false, note: 'S3 签名绑定主机，手填域名只能生成不带签名的地址', note_en: 'S3 signatures are bound to the host; manual domains only serve unsigned links' },
          ],
          max_expires_seconds: SEVEN_DAYS,
        },
      },
    }
  }
  return bad('not_supported', '该存储不支持生成访问链接')
}

export interface LinkInput {
  domain?: string
  signed?: boolean
  expires_seconds?: number
  download?: boolean
}

/** 校验选项并生成地址（模拟签名）。 */
export function makeLink(target: Target, name: string, in_: LinkInput, now = Date.now()): Result<{ url: string; domain: string; signed: boolean; expires?: string; public: boolean | null }> {
  const { info, key } = target
  const d = in_.domain ? info.domains.find((x) => x.host === in_.domain) : info.domains.find((x) => x.default) || info.domains[0]
  if (!d) return bad('bad_request', '域名不属于这个存储桶')
  const signed = !!in_.signed
  const secs = Number(in_.expires_seconds) || 0
  if (signed && !d.signable) return bad('bad_request', '这个域名不能生成带签名的地址')
  if (signed && secs <= 0) return bad('bad_request', '带签名的地址需要 expires_seconds')
  if (signed && info.max_expires_seconds > 0 && secs > info.max_expires_seconds) return bad('bad_request', '有效期超过上限（最长 7 天）')
  const base = `${d.scheme}://${d.host}/${key.split('/').map(encodeURIComponent).join('/')}`
  if (!signed) return { ok: true, body: { url: base, domain: d.host, signed: false, public: info.public } }
  const exp = Math.floor(now / 1000) + secs
  const q = new URLSearchParams({ Expires: String(exp), Signature: 'mock' + (exp % 9973) })
  if (in_.download) q.set('response-content-disposition', `attachment; filename="${name}"`)
  return { ok: true, body: { url: `${base}?${q}`, domain: d.host, signed: true, expires: new Date(exp * 1000).toISOString(), public: info.public } }
}

export interface ExportFile {
  path: string
  name: string
  size: number
}

/** 导出文本：txt 每行一个地址；csv 带 BOM 与表头 path,name,size,url,expires。 */
export function exportText(target: (path: string) => Result<Target>, files: ExportFile[], format: 'txt' | 'csv', in_: LinkInput, limit: number, now = Date.now()) {
  const truncated = files.length > limit
  const list = files.slice(0, limit)
  const lines: string[] = []
  for (const f of list) {
    const t = target(f.path)
    if (!t.ok) continue
    const r = makeLink(t.body, f.name, in_, now)
    if (!r.ok) return r
    if (format === 'txt') lines.push(r.body.url)
    else lines.push([f.path, f.name, String(f.size), r.body.url, r.body.expires || ''].map(csvCell).join(','))
  }
  const text = format === 'csv' ? '﻿path,name,size,url,expires\n' + lines.map((l) => l + '\n').join('') : lines.map((l) => l + '\n').join('')
  return { ok: true as const, body: { text, count: lines.length, truncated } }
}

function csvCell(s: string) {
  return /[",\n\r]/.test(s) ? '"' + s.replace(/"/g, '""') + '"' : s
}

// ---------------- 我的分享 ----------------

export interface MockShare {
  id: string
  url: string
  password?: string
  paths: string[]
  expires?: string
  created: string
  storage: string
}

export function seedShares(now = Date.now()): MockShare[] {
  const ago = (h: number) => new Date(now - h * 3600e3).toISOString()
  const after = (d: number) => new Date(now + d * 864e5).toISOString()
  return [
    { id: 's-course', url: 'https://pan.baidu.com/s/1LmMyCourse2026', password: 'k8m2', paths: ['/我的资源/课程/往期课程.zip'], expires: after(6), created: ago(20), storage: '百度网盘-工作' },
    { id: 's-docs', url: 'https://pan.baidu.com/s/1LmTeamDocs', password: 'q3zx', paths: ['/工作文档/季度报告.docx', '/工作文档/预算.xlsx', '/工作文档/合同.pdf'], created: ago(72), storage: '百度网盘-工作' },
    { id: 's-movie', url: 'https://pan.quark.cn/s/7c1e2d3f4a5b', paths: ['/影视'], expires: after(29), created: ago(5), storage: '夸克' },
  ]
}

/** GET /shares：storage 为空时遍历声明 share 的存储，登录失效的进 errors。 */
export function listShares(all: MockShare[], storages: { name: string; driver: string; status: string; disabled?: boolean }[], shareDrivers: Set<string>, storage?: string) {
  if (storage) return { items: all.filter((s) => s.storage === storage), errors: [] as { storage: string; code: string; message: string }[] }
  const items: MockShare[] = []
  const errors: { storage: string; code: string; message: string }[] = []
  for (const st of storages) {
    if (st.disabled || !shareDrivers.has(st.driver)) continue
    if (st.status === 'auth_expired') {
      errors.push({ storage: st.name, code: 'auth_expired', message: '登录已失效，请在存储设置里重新登录' })
      continue
    }
    items.push(...all.filter((s) => s.storage === st.name))
  }
  return { items, errors }
}
