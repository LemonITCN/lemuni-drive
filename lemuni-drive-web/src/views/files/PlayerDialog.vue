<script setup lang="ts">
// 在线播放（docs/spec.md §15.6）：不先下载整份文件，原文件按区段边下边播，或播网盘转码后的 HLS。
// 默认选流：浏览器能直接播原文件格式时用「原画」，否则用 streams 的 default；都没有时提示不能在线播放并给下载。
// HLS：浏览器原生支持（Safari 等）时直接播，否则按需加载 hls.js。切清晰度时保留播放位置与播放状态。
import { computed, nextTick, onBeforeUnmount, onMounted, ref, shallowRef } from 'vue'
import Icon from '@/components/icons/Icon.vue'
import IconBtn from '@/components/ui/IconBtn.vue'
import Btn from '@/components/ui/Btn.vue'
import { Api } from '@/api/endpoints'
import { downloadURL, getTarget } from '@/api/client'
import type { Entry, PlayInfo } from '@/api/types'
import { previewKind } from '@/lib/filetype'
import { formatSize } from '@/lib/format'
import { ORIGINAL, SPEEDS, canPlayOriginal, formatClock, loadHls, nativeHls, pickDefault, probeError, sourceOf } from '@/lib/player'
import { errorText, t } from '@/i18n'

const props = defineProps<{ entry: Entry }>()
const emit = defineEmits<{ close: [] }>()

const isVideo = computed(() => previewKind(props.entry) !== 'audio')
const media = ref<HTMLMediaElement | null>(null)
const wrap = ref<HTMLElement | null>(null)

const info = shallowRef<PlayInfo | null>(null)
const loading = ref(true)
/** 出错时显示的说明；unplayable 为真时显示「不能在线播放」与下载。 */
const err = ref('')
const unplayable = ref(false)
const current = ref('')
const originalOK = ref(false)
/** 原画是自动选的且还没播起来：出错时自动改用转码流。 */
let originalUntested = false

const playing = ref(false)
const waiting = ref(false)
const time = ref(0)
const duration = ref(0)
const volume = ref(1)
const muted = ref(false)
const rate = ref(1)
const isFs = ref(false)
const isPip = ref(false)
const idle = ref(false)

type HlsInstance = InstanceType<Awaited<ReturnType<typeof loadHls>>>
let hls: HlsInstance | null = null
let seq = 0
let probeCtl: AbortController | null = null

/** 管理远程服务器时播放地址拼在那台服务器的对外地址后；否则用相对地址（当前服务）。 */
// 管理远程服务器时经本机转发接口取远程的 /play/*（页面 CSP 只放行本站，不能直连服务器）
const base = computed(() => { const t = getTarget(); return t != null ? `/api/v1/remotes/${t}/proxy` : '' })

const qualities = computed(() => {
  const i = info.value
  if (!i) return []
  const list: { value: string; label: string }[] = []
  if (i.original?.path) list.push({ value: ORIGINAL, label: t('player.original') })
  for (const s of i.streams || []) list.push({ value: s.id, label: s.label || s.id })
  return list
})
const pipSupported = computed(() => isVideo.value && typeof document !== 'undefined' && !!document.pictureInPictureEnabled)
const fsSupported = computed(() => isVideo.value && typeof document !== 'undefined' && (!!document.fullscreenEnabled || !!(media.value as any)?.webkitEnterFullscreen))
const download = () => downloadURL(Api.contentURL(props.entry.path, true))

async function load() {
  loading.value = true
  err.value = ''
  unplayable.value = false
  try {
    const i = await Api.play(props.entry.path)
    info.value = i
    const el = media.value
    originalOK.value = !!el && !!i.original?.path && canPlayOriginal(i.name || props.entry.name, i.mime || props.entry.mime, (x) => el.canPlayType(x))
    let pick = pickDefault(i, originalOK.value)
    // 浏览器说不准能不能播、又没有转码流：仍试一次原画，播不了再提示
    if (!pick && i.original?.path) pick = ORIGINAL
    if (!pick) {
      showUnplayable()
      return
    }
    originalUntested = pick === ORIGINAL
    await setSource(pick, false, true)
  } catch (e) {
    loading.value = false
    err.value = errorText(e)
  }
}

function showUnplayable() {
  loading.value = false
  unplayable.value = true
  err.value = info.value?.transcoding ? t('player.transcoding') : t('player.unplayable')
}

function destroyHls() {
  if (hls) {
    hls.destroy()
    hls = null
  }
}

/** 切到某个清晰度。keep：保留当前位置与播放状态；autoplay：载入后开始播放。 */
async function setSource(id: string, keep: boolean, autoplay = false) {
  const el = media.value
  const i = info.value
  if (!el || !i) return
  const s = sourceOf(i, id, base.value)
  if (!s) return
  const my = ++seq
  probeCtl?.abort()
  probeCtl = null
  const resume = keep ? el.currentTime : 0
  const play = autoplay || (keep && !el.paused)
  current.value = id
  err.value = ''
  unplayable.value = false
  loading.value = true
  destroyHls()
  el.pause()
  const after = () => {
    if (my !== seq) return
    if (resume > 0 && Number.isFinite(resume)) {
      try {
        el.currentTime = resume
      } catch {
        /* 有的流不能跳转 */
      }
    }
    el.playbackRate = rate.value
    if (play) el.play().catch(() => {})
  }
  el.addEventListener('loadedmetadata', after, { once: true })
  if (s.hls && !nativeHls(el)) {
    let Hls: Awaited<ReturnType<typeof loadHls>>
    try {
      Hls = await loadHls()
    } catch (e) {
      if (my === seq) fail(errorText(e))
      return
    }
    if (my !== seq) return
    if (!Hls.isSupported()) {
      el.src = s.src
      return
    }
    let recovered = false
    const h = new Hls({ enableWorker: true })
    hls = h
    h.on(Hls.Events.ERROR, (_ev, d) => {
      if (!d.fatal || my !== seq) return
      if (d.type === Hls.ErrorTypes.MEDIA_ERROR && !recovered) {
        recovered = true
        h.recoverMediaError()
        return
      }
      void onPlaybackError(s.src)
    })
    h.loadSource(s.src)
    h.attachMedia(el)
  } else {
    el.src = s.src
    el.load()
  }
}

function fail(msg: string) {
  loading.value = false
  err.value = msg || t('player.failed')
}

/** 播放出错：自动选的原画播不了时改用转码流；否则取服务端的错误说明显示出来。 */
async function onPlaybackError(src?: string) {
  const my = seq
  const i = info.value
  if (!i) return
  if (current.value === ORIGINAL && originalUntested) {
    originalUntested = false
    const alt = pickDefault(i, false)
    if (alt) return setSource(alt, false, true)
    if (!originalOK.value) return showUnplayable()
  }
  destroyHls()
  loading.value = false
  const s = src || sourceOf(i, current.value, base.value)?.src
  let msg = ''
  if (s) {
    probeCtl = new AbortController()
    msg = await probeError(s, probeCtl.signal)
  }
  if (my !== seq) return
  if (!msg && current.value === ORIGINAL && !originalOK.value) return showUnplayable()
  fail(msg)
}

function onPlaying() {
  waiting.value = false
  loading.value = false
  originalUntested = false
}

function onMediaError() {
  // hls.js 接管时由它的 ERROR 事件处理
  if (hls || !media.value?.getAttribute('src')) return
  void onPlaybackError()
}

function onQuality(ev: Event) {
  const id = (ev.target as HTMLSelectElement).value
  originalUntested = false
  void setSource(id, true)
}
function useOriginal() {
  originalUntested = false
  void setSource(ORIGINAL, true, true)
}

// ---- 控制 ----
function toggle() {
  const el = media.value
  if (!el || unplayable.value) return
  if (el.paused) el.play().catch(() => {})
  else el.pause()
}
function onSeek(ev: Event) {
  const el = media.value
  if (!el) return
  el.currentTime = Number((ev.target as HTMLInputElement).value)
  time.value = el.currentTime
}
function onVolume(ev: Event) {
  const el = media.value
  if (!el) return
  el.volume = Number((ev.target as HTMLInputElement).value)
  if (el.volume > 0 && el.muted) el.muted = false
}
function toggleMute() {
  const el = media.value
  if (el) el.muted = !el.muted
}
function onRate(ev: Event) {
  rate.value = Number((ev.target as HTMLSelectElement).value)
  if (media.value) {
    media.value.playbackRate = rate.value
    media.value.defaultPlaybackRate = rate.value
  }
}
async function toggleFs() {
  const el = media.value as (HTMLVideoElement & { webkitEnterFullscreen?: () => void }) | null
  try {
    if (document.fullscreenElement) await document.exitFullscreen()
    else if (document.fullscreenEnabled && wrap.value) await wrap.value.requestFullscreen()
    else el?.webkitEnterFullscreen?.()
  } catch {
    /* 浏览器拒绝 */
  }
}
async function togglePip() {
  const el = media.value as HTMLVideoElement | null
  if (!el) return
  try {
    if (document.pictureInPictureElement) await document.exitPictureInPicture()
    else await el.requestPictureInPicture()
  } catch {
    /* 还没载入元数据或浏览器拒绝 */
  }
}

function sync() {
  const el = media.value
  if (!el) return
  playing.value = !el.paused
  time.value = el.currentTime
  duration.value = Number.isFinite(el.duration) ? el.duration : 0
  volume.value = el.volume
  muted.value = el.muted
}

// 视频播放时鼠标不动 2.5 秒隐藏控制条
let idleTimer: ReturnType<typeof setTimeout> | undefined
function poke() {
  idle.value = false
  clearTimeout(idleTimer)
  idleTimer = setTimeout(() => (idle.value = isVideo.value && playing.value), 2500)
}

function onKey(e: KeyboardEvent) {
  const tgt = e.target as HTMLElement | null
  if (e.key === 'Escape') {
    if (document.fullscreenElement) return
    e.stopPropagation()
    emit('close')
  } else if (e.key === ' ' && !tgt?.closest('input, select, button, textarea')) {
    e.preventDefault()
    toggle()
  }
}
const onFsChange = () => (isFs.value = !!document.fullscreenElement)

onMounted(async () => {
  window.addEventListener('keydown', onKey, true)
  document.addEventListener('fullscreenchange', onFsChange)
  await nextTick()
  void load()
})
onBeforeUnmount(() => {
  seq++
  probeCtl?.abort()
  clearTimeout(idleTimer)
  window.removeEventListener('keydown', onKey, true)
  document.removeEventListener('fullscreenchange', onFsChange)
  const el = media.value
  if (el && document.pictureInPictureElement === el) void document.exitPictureInPicture().catch(() => {})
  if (document.fullscreenElement && wrap.value?.contains(document.fullscreenElement)) void document.exitFullscreen().catch(() => {})
  destroyHls()
  if (el) {
    el.pause()
    el.removeAttribute('src')
    el.load()
  }
})

const sub = computed(() => formatSize(info.value?.size ?? props.entry.size))
</script>

<template>
  <Teleport to="body">
    <div class="pl" role="dialog" aria-modal="true" :aria-label="entry.name">
      <header class="head">
        <IconBtn icon="close" :label="$t('common.close')" @click="emit('close')" />
        <Icon :name="isVideo ? 'video' : 'audio'" :size="18" class="ficon" />
        <div class="meta">
          <div class="name ld-ellipsis" :title="entry.name">{{ entry.name }}</div>
          <div class="sub">{{ sub }}</div>
        </div>
        <span class="ld-spacer" />
        <IconBtn icon="download" :label="$t('files.download')" @click="download" />
      </header>
      <div ref="wrap" class="stage" :class="{ idle, video: isVideo }" @mousemove="poke" @touchstart.passive="poke">
        <div class="screen" @click="isVideo && toggle()" @dblclick="fsSupported && toggleFs()">
          <video
            v-if="isVideo"
            ref="media"
            playsinline
            preload="metadata"
            :poster="Api.thumbURL(entry.path, 'large', entry.mod_time)"
            @play="sync(); poke()"
            @pause="sync(); poke()"
            @timeupdate="sync"
            @durationchange="sync"
            @volumechange="sync"
            @loadedmetadata="sync"
            @waiting="waiting = true"
            @playing="onPlaying"
            @canplay="waiting = false; loading = false"
            @error="onMediaError"
            @enterpictureinpicture="isPip = true"
            @leavepictureinpicture="isPip = false"
          />
          <template v-else>
            <div class="cover"><Icon name="audio" :size="64" :stroke="1.2" /></div>
            <audio
              ref="media"
              preload="metadata"
              @play="sync"
              @pause="sync"
              @timeupdate="sync"
              @durationchange="sync"
              @volumechange="sync"
              @loadedmetadata="sync"
              @waiting="waiting = true"
              @playing="onPlaying"
              @canplay="waiting = false; loading = false"
              @error="onMediaError"
            />
          </template>
          <div v-if="(loading || waiting) && !err" class="overlay"><span class="spin" /></div>
          <div v-if="err" class="overlay msg" @click.stop>
            <Icon name="warning" :size="36" :stroke="1.4" />
            <div class="text">{{ err }}</div>
            <div class="acts">
              <Btn v-if="!unplayable && current !== ORIGINAL && info?.original?.path" @click="useOriginal">{{ $t('player.useOriginal') }}</Btn>
              <Btn variant="primary" icon="download" @click="download">{{ $t('files.download') }}</Btn>
            </div>
          </div>
        </div>
        <div v-if="!unplayable" class="bar" @click.stop>
          <input
            class="seek"
            type="range"
            min="0"
            :max="duration || 0"
            step="any"
            :value="time"
            :disabled="!duration"
            :aria-label="$t('player.seek')"
            :style="{ '--p': duration ? (time / duration) * 100 + '%' : '0%' }"
            @input="onSeek"
          />
          <div class="row">
            <button type="button" class="cb" :aria-label="playing ? $t('player.pause') : $t('player.play')" :title="playing ? $t('player.pause') : $t('player.play')" @click="toggle">
              <Icon :name="playing ? 'pause' : 'play'" :size="20" />
            </button>
            <span class="clock">{{ formatClock(time) }} / {{ formatClock(duration) }}</span>
            <button type="button" class="cb" :aria-label="muted ? $t('player.unmute') : $t('player.mute')" :title="muted ? $t('player.unmute') : $t('player.mute')" @click="toggleMute">
              <Icon :name="muted || volume === 0 ? 'volume-mute' : 'volume'" :size="19" />
            </button>
            <input class="vol hide-sm" type="range" min="0" max="1" step="0.05" :value="muted ? 0 : volume" :aria-label="$t('player.volume')" @input="onVolume" />
            <span class="ld-spacer" />
            <select class="sel" :value="rate" :aria-label="$t('player.speed')" :title="$t('player.speed')" @change="onRate">
              <option v-for="s in SPEEDS" :key="s" :value="s">{{ s + 'x' }}</option>
            </select>
            <select v-if="qualities.length > 1" class="sel" :value="current" :aria-label="$t('player.quality')" :title="$t('player.quality')" @change="onQuality">
              <option v-for="q in qualities" :key="q.value" :value="q.value">{{ q.label }}</option>
            </select>
            <button v-if="pipSupported" type="button" class="cb" :aria-label="isPip ? $t('player.exitPip') : $t('player.pip')" :title="isPip ? $t('player.exitPip') : $t('player.pip')" @click="togglePip">
              <Icon name="pip" :size="19" />
            </button>
            <button v-if="fsSupported" type="button" class="cb" :aria-label="isFs ? $t('player.exitFullscreen') : $t('player.fullscreen')" :title="isFs ? $t('player.exitFullscreen') : $t('player.fullscreen')" @click="toggleFs">
              <Icon :name="isFs ? 'collapse' : 'expand'" :size="18" />
            </button>
          </div>
        </div>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
.pl { position: fixed; inset: 0; z-index: 980; background: var(--surface); display: flex; flex-direction: column; }
.head { height: 52px; display: flex; align-items: center; gap: 8px; padding: 0 12px; padding-top: env(safe-area-inset-top); border-bottom: 1px solid var(--border); flex: none; }
.ficon { color: var(--text-2); }
.meta { min-width: 0; }
.name { font-weight: 600; font-size: 14px; max-width: 50vw; }
.sub { font-size: 12px; color: var(--text-3); }
.stage { position: relative; flex: 1; min-height: 0; display: flex; flex-direction: column; background: #000; color: #fff; }
.screen { position: relative; flex: 1; min-height: 0; display: flex; align-items: center; justify-content: center; }
video { width: 100%; height: 100%; object-fit: contain; display: block; background: #000; }
.cover { width: 160px; height: 160px; border-radius: 24px; display: flex; align-items: center; justify-content: center; background: rgba(255, 255, 255, .08); color: rgba(255, 255, 255, .7); }
.overlay { position: absolute; inset: 0; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 14px; pointer-events: none; }
.overlay.msg { pointer-events: auto; background: rgba(0, 0, 0, .72); padding: 24px; text-align: center; color: rgba(255, 255, 255, .85); }
.msg .text { max-width: 480px; font-size: 14px; line-height: 1.5; }
.msg .acts { display: flex; gap: 10px; flex-wrap: wrap; justify-content: center; }
.spin { width: 28px; height: 28px; border-radius: 50%; border: 2.5px solid rgba(255, 255, 255, .75); border-right-color: transparent; animation: spin .7s linear infinite; }
@keyframes spin { to { transform: rotate(360deg); } }

.bar { flex: none; padding: 6px 12px calc(8px + env(safe-area-inset-bottom)); background: linear-gradient(transparent, rgba(0, 0, 0, .55)); transition: opacity .2s; }
.stage.video .bar { position: absolute; left: 0; right: 0; bottom: 0; padding-top: 28px; }
.stage.idle { cursor: none; }
.stage.idle .bar { opacity: 0; pointer-events: none; }
.row { display: flex; align-items: center; gap: 6px; }
.cb { width: 34px; height: 34px; border: 0; border-radius: var(--radius-m); background: transparent; color: #fff; display: inline-flex; align-items: center; justify-content: center; flex: none; }
.cb:hover { background: rgba(255, 255, 255, .14); }
.clock { font-size: 12.5px; font-variant-numeric: tabular-nums; color: rgba(255, 255, 255, .85); padding: 0 6px; white-space: nowrap; }
.sel { height: 28px; border: 1px solid rgba(255, 255, 255, .25); border-radius: var(--radius-m); background: rgba(0, 0, 0, .35); color: #fff; font-size: 12.5px; padding: 0 6px; }
.sel option { color: initial; }
input[type=range] { -webkit-appearance: none; appearance: none; background: transparent; margin: 0; cursor: pointer; }
input[type=range]:disabled { cursor: default; opacity: .5; }
.seek { width: 100%; height: 16px; display: block; }
.vol { width: 84px; height: 16px; }
input[type=range]::-webkit-slider-runnable-track { height: 4px; border-radius: 2px; background: rgba(255, 255, 255, .3); }
.seek::-webkit-slider-runnable-track { background: linear-gradient(to right, var(--accent) var(--p), rgba(255, 255, 255, .3) var(--p)); }
input[type=range]::-webkit-slider-thumb { -webkit-appearance: none; width: 12px; height: 12px; margin-top: -4px; border-radius: 50%; background: #fff; border: 0; }
input[type=range]::-moz-range-track { height: 4px; border-radius: 2px; background: rgba(255, 255, 255, .3); }
input[type=range]::-moz-range-progress { height: 4px; border-radius: 2px; background: var(--accent); }
input[type=range]::-moz-range-thumb { width: 12px; height: 12px; border-radius: 50%; background: #fff; border: 0; }
@media (max-width: 760px) { .hide-sm { display: none; } .name { max-width: 40vw; } }
</style>
