import { describe, expect, it } from 'vitest'
import { ORIGINAL, canPlayOriginal, formatClock, pickDefault, playSrc, sourceOf } from './player'
import { acquireThumbSlot, knownNoThumb, markNoThumb, THUMB_CONCURRENCY, thumbKey, thumbSlotStats, wantsServerThumb } from './thumbs'
import { isMedia } from './filetype'
import type { PlayInfo } from '@/api/types'

const info: PlayInfo = {
  name: 'a.mkv', size: 1,
  original: { url: 'http://127.0.0.1:1/play/t/a.mkv', path: '/play/t/a.mkv' },
  streams: [
    { id: '1080', label: '1080P', path: '/play/u/index.m3u8' },
    { id: '480', label: '480P', path: '/play/v/index.m3u8' },
  ],
  default: '480',
}

describe('在线播放选流', () => {
  it('浏览器能播原文件时用原画，否则用 default', () => {
    expect(pickDefault(info, true)).toBe(ORIGINAL)
    expect(pickDefault(info, false)).toBe('480')
    expect(pickDefault({ ...info, default: undefined }, false)).toBe('1080')
    expect(pickDefault({ ...info, streams: [] }, false)).toBeNull()
  })
  it('按扩展名与 MIME 问浏览器', () => {
    const probe = (t: string) => (t === 'video/mp4' || t === 'audio/mpeg' ? 'maybe' : '')
    expect(canPlayOriginal('a.MP4', undefined, probe)).toBe(true)
    expect(canPlayOriginal('a.mkv', 'video/x-matroska', probe)).toBe(false)
    expect(canPlayOriginal('noext', 'audio/mpeg', probe)).toBe(true)
    expect(canPlayOriginal('a.bin', 'application/octet-stream', probe)).toBe(false)
  })
  it('网页端用 path：本机为相对地址，远程拼在服务器地址后', () => {
    expect(playSrc('/play/t/a.mkv')).toBe('/play/t/a.mkv')
    expect(playSrc('/play/t/a.mkv', '/api/v1/remotes/7/proxy')).toBe('/api/v1/remotes/7/proxy/play/t/a.mkv')
    expect(sourceOf(info, ORIGINAL)).toEqual({ src: '/play/t/a.mkv', hls: false })
    expect(sourceOf(info, '480')).toEqual({ src: '/play/v/index.m3u8', hls: true })
    expect(sourceOf(info, 'x')).toBeNull()
  })
  it('时间显示', () => {
    expect(formatClock(0)).toBe('0:00')
    expect(formatClock(65.4)).toBe('1:05')
    expect(formatClock(3725)).toBe('1:02:05')
    expect(formatClock(NaN)).toBe('0:00')
  })
  it('音视频走在线播放，TypeScript 不算视频', () => {
    expect(isMedia({ name: 'a.mkv', is_dir: false })).toBe(true)
    expect(isMedia({ name: 'a.flac', is_dir: false })).toBe(true)
    expect(isMedia({ name: 'a.ts', is_dir: false })).toBe(false)
    expect(isMedia({ name: 'a.png', is_dir: false })).toBe(false)
  })
})

describe('缩略图', () => {
  it('只给图片与视频请求服务端缩略图', () => {
    expect(wantsServerThumb({ name: 'a.jpg', is_dir: false })).toBe(true)
    expect(wantsServerThumb({ name: 'a.mp4', is_dir: false })).toBe(true)
    expect(wantsServerThumb({ name: 'a.mp3', is_dir: false })).toBe(false)
    expect(wantsServerThumb({ name: 'd', is_dir: true })).toBe(false)
  })
  it('记住没有缩略图的文件，文件变了重新请求', () => {
    const k1 = thumbKey({ path: '/a/b.mp4', mod_time: '2026-01-01T00:00:00Z', size: 1 })
    const k2 = thumbKey({ path: '/a/b.mp4', mod_time: '2026-01-02T00:00:00Z', size: 1 })
    markNoThumb(k1)
    expect(knownNoThumb(k1)).toBe(true)
    expect(knownNoThumb(k2)).toBe(false)
  })
  it('并发名额：超出的排队，释放后依次放行，取消的不占位', async () => {
    const rels = await Promise.all(Array.from({ length: THUMB_CONCURRENCY }, () => acquireThumbSlot()))
    expect(thumbSlotStats().active).toBe(THUMB_CONCURRENCY)
    let got = false
    const next = acquireThumbSlot().then((r) => {
      got = true
      return r
    })
    const ctl = new AbortController()
    const canceled = acquireThumbSlot(ctl.signal)
    expect(thumbSlotStats().waiting).toBe(2)
    ctl.abort()
    await expect(canceled).rejects.toThrow()
    expect(thumbSlotStats().waiting).toBe(1)
    rels[0]()
    rels[0]()
    const r = await next
    expect(got).toBe(true)
    expect(thumbSlotStats().active).toBe(THUMB_CONCURRENCY)
    r()
    rels.slice(1).forEach((x) => x())
    expect(thumbSlotStats()).toEqual({ active: 0, waiting: 0 })
  })
})
