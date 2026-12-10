import { extOf } from './Format';

/**
 * 在线播放的纯逻辑（docs/spec.md §15.6）：POST /fs/play 的结果、播放地址、清晰度列表与默认选流。
 * 不依赖界面，scripts/test-logic.js 覆盖。
 */

/** 一个播放地址：url 是内核本机播放端口上的绝对地址（进程内内核时直接用），path 是相对地址（管理远程服务器时拼在服务器地址后）。 */
export interface PlayUrl {
  url?: string;
  path: string;
}

/** 网盘转码后的一档 HLS。 */
export interface PlayStream extends PlayUrl {
  id: string;
  label: string;
  width?: number;
  height?: number;
}

export interface PlayInfo {
  name: string;
  size?: number;
  mime?: string;
  expires?: string;
  original?: PlayUrl | null;
  streams?: PlayStream[] | null;
  default?: string;
  transcoding?: boolean;
}

/** 「原画」在清晰度列表里的 ID（网盘的清晰度 ID 是数字或档位名，不会与它相同）。 */
export const ORIGINAL_ID: string = '__original__';

/** 清晰度列表的一项。 */
export class Quality {
  id: string = '';
  label: string = '';
  url: string = '';
  original: boolean = false;
}

// 系统播放器（AVPlayer）能直接解封装、解码的常见格式：MP4 / MKV / MPEG-TS 封装的 H.264 / H.265，与常见音频。
// 其他格式（AVI、FLV、WMV、RMVB、WebM 等）走网盘转码流。
const NATIVE_EXT: string[] = ['mp4', 'm4v', 'mov', 'mkv', 'ts', '3gp',
  'mp3', 'm4a', 'aac', 'wav', 'flac', 'ogg', 'oga', 'amr', 'ape'];
const NATIVE_MIME: string[] = ['video/mp4', 'video/quicktime', 'video/x-matroska', 'video/mp2t', 'video/3gpp',
  'audio/mpeg', 'audio/mp3', 'audio/mp4', 'audio/x-m4a', 'audio/aac', 'audio/wav', 'audio/x-wav', 'audio/wave',
  'audio/flac', 'audio/x-flac', 'audio/ogg', 'audio/amr', 'audio/ape', 'audio/x-ape'];

/** 原文件的格式本端播放器能否直接播放（扩展名优先，没有扩展名时看 MIME）。 */
export function playableNatively(name: string, mime?: string): boolean {
  const ext = extOf(name);
  if (ext.length > 0) {
    return NATIVE_EXT.includes(ext);
  }
  const m = (mime ?? '').toLowerCase().split(';')[0].trim();
  return NATIVE_MIME.includes(m);
}

function trimSlash(s: string): string {
  let out = s.trim();
  while (out.endsWith('/')) {
    out = out.substring(0, out.length - 1);
  }
  return out;
}

/**
 * 播放器用的地址。remoteBase 非空（管理远程服务器）时用 path 拼服务器地址；否则用内核给的 url（没有播放端口时为空）。
 */
export function resolvePlayUrl(u: PlayUrl | null | undefined, remoteBase: string): string {
  if (u === null || u === undefined) {
    return '';
  }
  const base = trimSlash(remoteBase);
  if (base.length > 0) {
    const p = u.path ?? '';
    if (p.length === 0) {
      return '';
    }
    return base + (p.startsWith('/') ? p : '/' + p);
  }
  return u.url ?? '';
}

/** 清晰度列表：「原画」在前（有地址时），然后是网盘转码的各档（按内核给的顺序，从高到低）。 */
export function qualities(info: PlayInfo, remoteBase: string, originalLabel: string): Quality[] {
  const out: Quality[] = [];
  const o = resolvePlayUrl(info.original, remoteBase);
  if (o.length > 0) {
    const q = new Quality();
    q.id = ORIGINAL_ID;
    q.label = originalLabel;
    q.url = o;
    q.original = true;
    out.push(q);
  }
  const list = info.streams ?? [];
  for (let i = 0; i < list.length; i++) {
    const s = list[i];
    const u = resolvePlayUrl(s, remoteBase);
    if (u.length === 0) {
      continue;
    }
    const q = new Quality();
    q.id = s.id;
    q.label = s.label.length > 0 ? s.label : s.id;
    q.url = u;
    out.push(q);
  }
  return out;
}

/**
 * 默认选流：原文件本端能直接播时用「原画」；否则用网盘转码流的 default（没有 default 用第一档）；
 * 都没有时返回空字符串（界面提示「这个格式不能在线播放」）。
 */
export function defaultQuality(info: PlayInfo, list: Quality[]): string {
  const orig = list.find((q: Quality) => q.original);
  if (orig !== undefined && playableNatively(info.name, info.mime)) {
    return orig.id;
  }
  const streams = list.filter((q: Quality) => !q.original);
  if (streams.length === 0) {
    return '';
  }
  const want = info.default ?? '';
  const d = streams.find((q: Quality) => q.id === want);
  return d !== undefined ? d.id : streams[0].id;
}

/** 毫秒 → 「m:ss」或「h:mm:ss」。 */
export function formatClock(ms: number): string {
  const total = Math.max(0, Math.floor(ms / 1000));
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = total % 60;
  const ss = s < 10 ? '0' + s : String(s);
  if (h > 0) {
    return h + ':' + (m < 10 ? '0' + m : String(m)) + ':' + ss;
  }
  return m + ':' + ss;
}

/** 可选的倍速。 */
export const SPEEDS: number[] = [0.5, 0.75, 1, 1.25, 1.5, 1.75, 2];

export function speedLabel(v: number): string {
  return (v === Math.floor(v) ? v.toFixed(1) : String(v)) + 'x';
}
