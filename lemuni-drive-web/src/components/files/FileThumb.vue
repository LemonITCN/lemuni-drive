<script setup lang="ts">
// 卡片的缩略图区（4:3，docs/design.md §3）：图片显示缩略图；文件夹显示强调色文件夹图形；
// 存储桶显示桶图形；其他文件显示按类型着色的文件标签（扩展名）。
import { computed, ref, watch } from 'vue'
import Icon from '@/components/icons/Icon.vue'
import type { Entry } from '@/api/types'
import { Api } from '@/api/endpoints'
import { fileCategory, fileTagLabel, hasThumb } from '@/lib/filetype'

const props = defineProps<{ entry: Entry; bucket?: boolean; noThumb?: boolean }>()
const failed = ref(false)
watch(() => props.entry.path, () => (failed.value = false))

const cat = computed(() => fileCategory(props.entry, props.bucket))
const showImg = computed(() => !props.noThumb && !failed.value && hasThumb(props.entry))
const src = computed(() => (showImg.value ? Api.contentURL(props.entry.path) : ''))
const label = computed(() => fileTagLabel(props.entry.name))
const glyph = computed(() => ({ video: 'play', audio: 'audio', image: 'image', code: 'code', archive: 'archive' } as Record<string, string>)[cat.value] || '')
</script>

<template>
  <div class="thumb" :class="'c-' + cat" aria-hidden="true">
    <img v-if="showImg" :src="src" alt="" loading="lazy" decoding="async" draggable="false" @error="failed = true" />
    <svg v-else-if="cat === 'folder'" class="folder" viewBox="0 0 120 90">
      <path class="back" d="M10 18a8 8 0 0 1 8-8h28l10 10h46a8 8 0 0 1 8 8v46a8 8 0 0 1-8 8H18a8 8 0 0 1-8-8z" />
      <path class="front" d="M10 32a8 8 0 0 1 8-8h84a8 8 0 0 1 8 8v42a8 8 0 0 1-8 8H18a8 8 0 0 1-8-8z" />
    </svg>
    <svg v-else-if="cat === 'bucket'" class="bucket" viewBox="0 0 100 90">
      <path class="b-body" d="M18 24h64l-8 54a8 8 0 0 1-8 7H34a8 8 0 0 1-8-7z" />
      <ellipse class="b-top" cx="50" cy="24" rx="32" ry="10" />
      <path class="b-band" d="M22 46c16 6 40 6 56 0" />
    </svg>
    <svg v-else class="paper" viewBox="0 0 72 90">
      <path class="sheet" d="M8 4h40l20 20v58a4 4 0 0 1-4 4H8a4 4 0 0 1-4-4V8a4 4 0 0 1 4-4z" />
      <path class="fold" d="M48 4v16a4 4 0 0 0 4 4h16z" />
      <rect v-if="label" class="band" x="4" y="54" width="64" height="20" rx="0" />
      <text v-if="label" class="ext" x="36" y="68.5" text-anchor="middle">{{ label }}</text>
    </svg>
    <span v-if="glyph && !showImg && cat !== 'folder' && cat !== 'bucket'" class="glyph"><Icon :name="glyph" :size="14" /></span>
  </div>
</template>

<style scoped>
.thumb { position: relative; width: 100%; aspect-ratio: 4 / 3; border-radius: calc(var(--radius-card) - 4px); background: var(--surface-2); display: flex; align-items: center; justify-content: center; overflow: hidden; --ft: var(--ft-other); }
.thumb img { width: 100%; height: 100%; object-fit: cover; display: block; }
.folder { width: 62%; height: auto; }
.folder .back { fill: var(--accent); opacity: .55; }
.folder .front { fill: var(--accent); }
.bucket { width: 50%; height: auto; }
.bucket .b-body { fill: var(--accent); opacity: .85; }
.bucket .b-top { fill: color-mix(in srgb, var(--accent) 55%, var(--surface)); stroke: var(--accent); stroke-width: 2; }
.bucket .b-band { fill: none; stroke: color-mix(in srgb, var(--surface) 55%, transparent); stroke-width: 3; stroke-linecap: round; }
.paper { height: 66%; width: auto; }
.paper .sheet { fill: var(--surface); stroke: color-mix(in srgb, var(--ft) 45%, var(--line)); stroke-width: 2; }
.paper .fold { fill: color-mix(in srgb, var(--ft) 22%, var(--surface)); }
.paper .band { fill: var(--ft); }
.paper .ext { fill: #fff; font: 700 11px var(--font-ui); letter-spacing: .4px; }
.glyph { position: absolute; left: 8px; bottom: 8px; width: 22px; height: 22px; border-radius: 6px; background: color-mix(in srgb, var(--ft) 16%, var(--surface)); color: var(--ft); display: inline-flex; align-items: center; justify-content: center; }
.c-pdf { --ft: var(--ft-pdf); }
.c-doc { --ft: var(--ft-doc); }
.c-sheet { --ft: var(--ft-sheet); }
.c-slide { --ft: var(--ft-slide); }
.c-archive { --ft: var(--ft-archive); }
.c-code { --ft: var(--ft-code); }
.c-image { --ft: var(--ft-image); }
.c-video { --ft: var(--ft-video); }
.c-audio { --ft: var(--ft-audio); }
.c-text { --ft: var(--ft-text); }
</style>
