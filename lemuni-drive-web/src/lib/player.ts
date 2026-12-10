// 在线播放（docs/spec.md §15.6）：选流、拼播放地址、HLS 播放（Safari 原生，其他浏览器按需加载 hls.js）。
// 网页端一律用 path（相对地址）：本机拼在当前页面所在的服务地址后（即直接用相对地址），
// 管理远程服务器时拼在那台服务器的对外地址后。
import type { PlayInfo } from '@/api/types'
import { extOf } from './path'

/** 清晰度里「原画」的 ID（streams 的 ID 是网盘给的清晰度，不会是这个值）。 */
export const ORIGINAL = '__original__'

/** 扩展名 → 用来问浏览器能不能播的 MIME。 */
const MIME_BY_EXT: Record<string, string> = {
  mp4: 'video/mp4', m4v: 'video/mp4', mov: 'video/quicktime', webm: 'video/webm', ogv: 'video/ogg',
  mkv: 'video/x-matroska', avi: 'video/x-msvideo', wmv: 'video/x-ms-wmv', flv: 'video/x-flv', '3gp': 'video/3gpp',
  mpg: 'video/mpeg', mpeg: 'video/mpeg', m2ts: 'video/mp2t', mts: 'video/mp2t',
  mp3: 'audio/mpeg', m4a: 'audio/mp4', aac: 'audio/aac', wav: 'audio/wav', ogg: 'audio/ogg', oga: 'audio/ogg',
  opus: 'audio/ogg; codecs="opus"', flac: 'audio/flac', wma: 'audio/x-ms-wma', amr: 'audio/amr', aiff: 'audio/aiff', aif: 'audio/aiff',
}

/** 浏览器能否直接播放原文件：按扩展名（其次服务端给的 MIME）问 canPlayType。 */
export function canPlayOriginal(name: string, mime: string | undefined, probe: (type: string) => string): boolean {
  const types: string[] = []
  const byExt = MIME_BY_EXT[extOf(name)]
  if (byExt) types.push(byExt)
  const m = (mime || '').toLowerCase()
  if (m && m !== 'application/octet-stream' && !types.includes(m)) types.push(m)
  return types.some((t) => {
    try {
      return probe(t) !== ''
    } catch {
      return false
    }
  })
}

/**
 * 默认选流：原文件能直接播用原画；否则用 streams 的 default（没有 default 用第一档）；都没有返回 null。
 */
export function pickDefault(info: Pick<PlayInfo, 'streams' | 'default'>, originalOK: boolean): string | null {
  if (originalOK) return ORIGINAL
  const list = info.streams || []
  if (!list.length) return null
  return list.find((s) => s.id === info.default)?.id ?? list[0].id
}

/** 播放地址：base 为空时就是相对地址本身（当前服务）；否则拼在 base（远程服务器对外地址）之后。 */
export function playSrc(path: string, base?: string | null): string {
  if (!base) return path
  return base.replace(/\/+$/, '') + (path.startsWith('/') ? path : '/' + path)
}

/** 某个清晰度的播放地址；找不到返回空。 */
export function sourceOf(info: PlayInfo, id: string, base?: string | null): { src: string; hls: boolean } | null {
  if (id === ORIGINAL) return info.original?.path ? { src: playSrc(info.original.path, base), hls: false } : null
  const s = (info.streams || []).find((x) => x.id === id)
  return s?.path ? { src: playSrc(s.path, base), hls: true } : null
}

/** 倍速档位。 */
export const SPEEDS = [0.5, 0.75, 1, 1.25, 1.5, 2]

/** 秒数显示成 m:ss 或 h:mm:ss。 */
export function formatClock(sec: number): string {
  if (!Number.isFinite(sec) || sec < 0) sec = 0
  const s = Math.floor(sec)
  const h = Math.floor(s / 3600)
  const m = Math.floor((s % 3600) / 60)
  const ss = String(s % 60).padStart(2, '0')
  return h > 0 ? `${h}:${String(m).padStart(2, '0')}:${ss}` : `${m}:${ss}`
}

// ---- HLS ----

type HlsCtor = typeof import('hls.js').default
let hlsMod: Promise<HlsCtor> | null = null
/** 按需加载 hls.js（精简版：不含字幕、DRM，体积小一半）。 */
export function loadHls(): Promise<HlsCtor> {
  if (!hlsMod) {
    hlsMod = import('hls.js/light').then((m) => m.default).catch((e) => {
      hlsMod = null
      throw e
    })
  }
  return hlsMod
}

/** 浏览器原生能播 HLS（Safari、iOS 上的浏览器等）。 */
export function nativeHls(video: HTMLMediaElement): boolean {
  return video.canPlayType('application/vnd.apple.mpegurl') !== ''
}

/**
 * 播放出错后取服务端的错误说明：播放地址失败时内核返回 {"error": {"message"}}（如需要会员、网盘正在转码）。
 * 只读开头一个字节，不拉整份文件；拿不到说明时返回空。
 */
export async function probeError(src: string, signal?: AbortSignal): Promise<string> {
  try {
    const res = await fetch(src, { headers: { Range: 'bytes=0-0' }, credentials: 'same-origin', signal })
    if (res.ok) {
      void res.body?.cancel()
      return ''
    }
    const text = await res.text()
    try {
      const msg = JSON.parse(text)?.error?.message
      if (typeof msg === 'string' && msg) return msg
    } catch {
      /* 不是 JSON（如 /play 的纯文本「播放地址已失效」） */
    }
    return text.trim().slice(0, 200)
  } catch {
    return ''
  }
}
