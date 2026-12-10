<script setup lang="ts">
// 文件预览：图片 / 视频 / 音频直接引用内容地址（音视频平时走 PlayerDialog 在线播放），图片显示不了时改用服务端大缩略图；PDF 用隔离的预览地址（服务端带 CSP sandbox）；
// 文本 / Markdown / 代码按字节区间读取前 1 MiB，以纯文本或虚拟节点渲染，绝不把文件内容当 HTML 插入页面。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import Icon from '@/components/icons/Icon.vue'
import IconBtn from '@/components/ui/IconBtn.vue'
import Btn from '@/components/ui/Btn.vue'
import Segmented from '@/components/ui/Segmented.vue'
import MarkdownView from './MarkdownView.vue'
import { Api } from '@/api/endpoints'
import { downloadURL } from '@/api/client'
import type { Entry } from '@/api/types'
import { TEXT_PREVIEW_LIMIT, fileIcon, previewKind } from '@/lib/filetype'
import { formatSize, formatTime } from '@/lib/format'
import { errorText } from '@/i18n'

const props = defineProps<{ entry: Entry; list: Entry[] }>()
const emit = defineEmits<{ close: []; navigate: [e: Entry] }>()
const text = ref('')
const truncated = ref(false)
const loading = ref(false)
const err = ref('')
const mdMode = ref('rendered')
const mediaErr = ref(false)
/** 图片先显示原图，浏览器显示不了（如 HEIC）时改用服务端的大缩略图（§15.6），再不行才提示。 */
const imgThumb = ref(false)

const kind = computed(() => previewKind(props.entry))
const src = computed(() => Api.contentURL(props.entry.path))
const files = computed(() => props.list.filter((e) => !e.is_dir))
const idx = computed(() => files.value.findIndex((e) => e.path === props.entry.path))
const lines = computed(() => text.value.split('\n'))

async function load() {
  text.value = ''
  err.value = ''
  truncated.value = false
  mediaErr.value = false
  imgThumb.value = false
  if (!['text', 'code', 'markdown'].includes(kind.value)) return
  loading.value = true
  try {
    const r = await Api.readText(props.entry.path, TEXT_PREVIEW_LIMIT)
    text.value = r.text
    truncated.value = r.truncated
  } catch (e) {
    err.value = errorText(e)
  } finally {
    loading.value = false
  }
}
watch(() => props.entry.path, load, { immediate: true })

function step(d: number) {
  const n = files.value[idx.value + d]
  if (n) emit('navigate', n)
}
function onKey(e: KeyboardEvent) {
  if (e.key === 'Escape') {
    e.stopPropagation()
    emit('close')
  } else if (e.key === 'ArrowLeft' && !(e.target instanceof HTMLInputElement)) step(-1)
  else if (e.key === 'ArrowRight' && !(e.target instanceof HTMLInputElement)) step(1)
}
onMounted(() => window.addEventListener('keydown', onKey, true))
onBeforeUnmount(() => window.removeEventListener('keydown', onKey, true))
</script>

<template>
  <Teleport to="body">
    <div class="pv" role="dialog" aria-modal="true" :aria-label="entry.name">
      <header class="head">
        <IconBtn icon="close" :label="$t('common.close')" @click="emit('close')" />
        <Icon :name="fileIcon(entry)" :size="18" class="ficon" />
        <div class="meta">
          <div class="name ld-ellipsis" :title="entry.name">{{ entry.name }}</div>
          <div class="sub">{{ formatSize(entry.size) }} · {{ formatTime(entry.mod_time) }}</div>
        </div>
        <span class="ld-spacer" />
        <Segmented v-if="kind === 'markdown'" v-model="mdMode" class="hide-sm" :options="[{ value: 'rendered', label: $t('preview.rendered') }, { value: 'source', label: $t('preview.source') }]" />
        <IconBtn icon="chevron-left" :label="$t('preview.prev')" :disabled="idx <= 0" @click="step(-1)" />
        <IconBtn icon="chevron-right" :label="$t('preview.next')" :disabled="idx < 0 || idx >= files.length - 1" @click="step(1)" />
        <IconBtn icon="download" :label="$t('files.download')" @click="downloadURL(Api.contentURL(entry.path, true))" />
      </header>
      <div class="body" :class="kind">
        <img v-if="kind === 'image' && !mediaErr" :src="imgThumb ? Api.thumbURL(entry.path, 'large', entry.mod_time) : src" :alt="entry.name" @error="imgThumb ? (mediaErr = true) : (imgThumb = true)" />
        <video v-else-if="kind === 'video' && !mediaErr" :src="src" controls playsinline preload="metadata" @error="mediaErr = true" />
        <div v-else-if="kind === 'audio' && !mediaErr" class="audio">
          <Icon name="audio" :size="56" :stroke="1.2" />
          <audio :src="src" controls preload="metadata" @error="mediaErr = true" />
        </div>
        <div v-else-if="kind === 'pdf'" class="pdf">
          <iframe :src="src" :title="entry.name" referrerpolicy="no-referrer" />
          <a class="newtab" :href="src" target="_blank" rel="noopener noreferrer"><Icon name="external-link" :size="14" />{{ $t('preview.openTab') }}</a>
        </div>
        <template v-else-if="kind === 'text' || kind === 'code' || kind === 'markdown'">
          <div v-if="loading" class="state"><span class="spin" /></div>
          <div v-else-if="err" class="state err">{{ err }}</div>
          <div v-else class="textwrap">
            <div v-if="truncated" class="trunc">{{ $t('preview.truncated') }}</div>
            <MarkdownView v-if="kind === 'markdown' && mdMode === 'rendered'" :source="text" class="mdpad" />
            <pre v-else class="code"><code><span v-for="(l, i) in lines" :key="i" class="ln"><span class="no">{{ i + 1 }}</span>{{ l }}
</span></code></pre>
          </div>
        </template>
        <div v-else class="state none">
          <Icon :name="fileIcon(entry)" :size="56" :stroke="1.2" />
          <div>{{ mediaErr ? $t('preview.mediaError') : $t('preview.unsupported') }}</div>
          <Btn variant="primary" icon="download" @click="downloadURL(Api.contentURL(entry.path, true))">{{ $t('files.download') }}</Btn>
        </div>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
.pv { position: fixed; inset: 0; z-index: 980; background: var(--surface); display: flex; flex-direction: column; }
.head { height: 52px; display: flex; align-items: center; gap: 8px; padding: 0 12px; padding-top: env(safe-area-inset-top); border-bottom: 1px solid var(--border); flex: none; }
.ficon { color: var(--text-2); }
.meta { min-width: 0; }
.name { font-weight: 600; font-size: 14px; max-width: 50vw; }
.sub { font-size: 12px; color: var(--text-3); }
.body { flex: 1; min-height: 0; display: flex; align-items: center; justify-content: center; overflow: auto; background: var(--bg-sunken); }
.body.text, .body.code, .body.markdown { align-items: stretch; justify-content: stretch; background: var(--surface); }
img, video { max-width: 100%; max-height: 100%; object-fit: contain; }
.audio { display: flex; flex-direction: column; align-items: center; gap: 24px; color: var(--text-3); }
.audio audio { width: min(480px, 90vw); }
.pdf { width: 100%; height: 100%; display: flex; flex-direction: column; }
.pdf iframe { flex: 1; border: 0; width: 100%; background: #fff; }
.newtab { display: inline-flex; align-items: center; gap: 6px; font-size: 12.5px; color: var(--text-2); padding: 6px 12px; text-decoration: none; }
.textwrap { flex: 1; overflow: auto; }
.trunc { padding: 8px 16px; font-size: 12.5px; color: var(--warning); background: rgba(194, 124, 14, .1); }
.mdpad { padding: 24px 20px 64px; }
.code { margin: 0; padding: 12px 0 48px; font-family: var(--font-mono); font-size: 12.5px; line-height: 1.6; white-space: pre-wrap; word-break: break-all; tab-size: 4; }
.ln { display: block; padding-right: 16px; }
.no { display: inline-block; width: 56px; padding-right: 14px; text-align: right; color: var(--text-3); user-select: none; }
.state { display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 14px; color: var(--text-2); padding: 40px; width: 100%; }
.state.err { color: var(--danger); }
.state.none { color: var(--text-3); }
.spin { width: 20px; height: 20px; border-radius: 50%; border: 2px solid var(--text-3); border-right-color: transparent; animation: spin .7s linear infinite; }
@keyframes spin { to { transform: rotate(360deg); } }
@media (max-width: 760px) { .hide-sm { display: none; } .name { max-width: 40vw; } }
</style>
