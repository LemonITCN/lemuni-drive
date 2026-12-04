// 上传（docs/spec.md §15）：
// - 小文件：PUT /api/v1/fs/content?path=…（流式请求体）；
// - 大文件：断点续传会话 POST /uploads → PUT /uploads/{id}?offset= 分段 → POST /uploads/{id}/complete。
//   会话 ID 按「目标路径 + 大小 + 修改时间」记在 localStorage，页面刷新或断网后重新选择同一文件即可续传。
import { ApiError, api, apiURL, xhrSend } from '@/api/client'
import type { Conflict, Entry, UploadSession } from '@/api/types'

export const SMALL_LIMIT = 8 * 1024 * 1024
export const DEFAULT_PART = 8 * 1024 * 1024
const MAX_RETRY = 5

export interface UploadHooks {
  onProgress: (loaded: number) => void
  signal: AbortSignal
}

function resumeKey(path: string, file: File) {
  return `ld.upload:${path}:${file.size}:${file.lastModified}`
}

function loadSession(key: string): string | null {
  try {
    return localStorage.getItem(key)
  } catch {
    return null
  }
}
function saveSession(key: string, id: string | null) {
  try {
    if (id) localStorage.setItem(key, id)
    else localStorage.removeItem(key)
  } catch {
    /* 隐私模式下 localStorage 不可用：只是不能跨刷新续传 */
  }
}

function sleep(ms: number, signal: AbortSignal) {
  return new Promise<void>((res, rej) => {
    const t = setTimeout(res, ms)
    signal.addEventListener('abort', () => {
      clearTimeout(t)
      rej(new DOMException('已取消', 'AbortError'))
    })
  })
}

function retryable(e: unknown) {
  return e instanceof ApiError && (e.status === 0 || e.status === 408 || e.status === 429 || e.status >= 500)
}

export async function uploadFile(path: string, file: File, conflict: Conflict, hooks: UploadHooks): Promise<Entry> {
  if (file.size <= SMALL_LIMIT) {
    return xhrSend<Entry>('PUT', apiURL('/fs/content', { path, conflict, mod_time: new Date(file.lastModified).toISOString() }), file, {
      onProgress: hooks.onProgress,
      signal: hooks.signal,
    })
  }
  return uploadResumable(path, file, conflict, hooks)
}

async function openSession(path: string, file: File, conflict: Conflict, key: string): Promise<UploadSession> {
  const saved = loadSession(key)
  if (saved) {
    try {
      const s = await api.get<UploadSession>(`/uploads/${encodeURIComponent(saved)}`)
      if (s && s.size === file.size) return s
    } catch {
      /* 会话过期或已被清理：重新建 */
    }
    saveSession(key, null)
  }
  const s = await api.post<UploadSession>('/uploads', { path, size: file.size, conflict, mod_time: new Date(file.lastModified).toISOString() })
  saveSession(key, s.id)
  return s
}

export async function uploadResumable(path: string, file: File, conflict: Conflict, hooks: UploadHooks): Promise<Entry> {
  const key = resumeKey(path, file)
  const s = await openSession(path, file, conflict, key)
  const part = s.part_size && s.part_size > 0 ? s.part_size : DEFAULT_PART
  let offset = s.offset || 0
  hooks.onProgress(offset)
  let failures = 0
  while (offset < file.size) {
    const end = Math.min(file.size, offset + part)
    const chunk = file.slice(offset, end)
    try {
      const base = offset
      const r = await xhrSend<{ offset: number }>('PUT', apiURL(`/uploads/${encodeURIComponent(s.id)}`, { offset }), chunk, {
        onProgress: (n) => hooks.onProgress(base + n),
        signal: hooks.signal,
      })
      offset = typeof r?.offset === 'number' ? r.offset : end
      failures = 0
      hooks.onProgress(offset)
    } catch (e) {
      if ((e as any)?.name === 'AbortError') throw e
      // 服务端已收到的位置与本地不一致（例如上次断在半路）：按服务端的位置继续
      if (e instanceof ApiError && typeof e.detail?.offset === 'number') {
        offset = e.detail.offset
        continue
      }
      if (retryable(e) && failures < MAX_RETRY) {
        failures++
        await sleep(Math.min(30000, 1000 * 2 ** failures), hooks.signal)
        continue
      }
      throw e
    }
  }
  const entry = await api.post<Entry>(`/uploads/${encodeURIComponent(s.id)}/complete`, {})
  saveSession(key, null)
  return entry
}

/** 取消时清理服务端会话（失败无所谓，服务端会按过期时间清理）。 */
export async function abortResumable(path: string, file: File) {
  const key = resumeKey(path, file)
  const id = loadSession(key)
  if (!id) return
  saveSession(key, null)
  try {
    await api.del(`/uploads/${encodeURIComponent(id)}`)
  } catch {
    /* 忽略 */
  }
}

export interface PickedFile {
  file: File
  /** 相对上传目标目录的路径（含子目录），/ 分隔。 */
  rel: string
}

/** 从拖拽数据里展开文件与文件夹（webkitGetAsEntry）；同时返回空目录。 */
export async function filesFromDrop(dt: DataTransfer): Promise<{ files: PickedFile[]; dirs: string[] }> {
  const files: PickedFile[] = []
  const dirs: string[] = []
  const entries: any[] = []
  for (const item of Array.from(dt.items || [])) {
    if (item.kind !== 'file') continue
    const en = (item as any).webkitGetAsEntry?.()
    if (en) entries.push(en)
    else {
      const f = item.getAsFile()
      if (f) files.push({ file: f, rel: f.name })
    }
  }
  if (!entries.length && !files.length) {
    for (const f of Array.from(dt.files || [])) files.push({ file: f, rel: f.name })
    return { files, dirs }
  }
  async function walk(en: any, prefix: string): Promise<void> {
    if (en.isFile) {
      const f: File = await new Promise((res, rej) => en.file(res, rej))
      files.push({ file: f, rel: prefix + f.name })
    } else if (en.isDirectory) {
      const reader = en.createReader()
      const children: any[] = []
      // readEntries 每次最多返回一批，读到空为止
      for (;;) {
        const batch: any[] = await new Promise((res, rej) => reader.readEntries(res, rej))
        if (!batch.length) break
        children.push(...batch)
      }
      if (!children.length) dirs.push(prefix + en.name)
      for (const c of children) await walk(c, prefix + en.name + '/')
    }
  }
  for (const en of entries) await walk(en, '')
  return { files, dirs }
}

/** 从 <input type=file webkitdirectory> 取文件（带相对路径）。 */
export function filesFromInput(list: FileList | null): PickedFile[] {
  return Array.from(list || []).map((f) => ({ file: f, rel: (f as any).webkitRelativePath || f.name }))
}
