<script setup lang="ts">
// 卡片（图标）视图（docs/design.md §3）：网格自适应列数，卡片宽度 = size（96–240）。
// 卡片 = 缩略图区 + 名称（单行省略）+ 次要信息（大小 · 修改时间；桶为地域 · 存储类别）。
// 悬停右上角出现快捷操作（下载 / 更多）；触屏上一直显示「更多」。
import Icon from '@/components/icons/Icon.vue'
import Menu, { type MenuItem } from '@/components/ui/Menu.vue'
import FileThumb from './FileThumb.vue'
import type { Entry } from '@/api/types'
import { formatSize, formatTime } from '@/lib/format'
import { extraStr } from '@/lib/fileList'
import { displayName } from '@/lib/prefs'

const props = defineProps<{
  entries: Entry[]
  selected: string[]
  size: number
  bucket?: boolean
  cut?: (path: string) => boolean
  dropTarget?: string
  menuFor: (e: Entry) => MenuItem[]
}>()
const emit = defineEmits<{
  pick: [e: Entry, ev: MouseEvent]
  open: [e: Entry]
  ctx: [e: Entry]
  download: [e: Entry]
  dragstart: [e: Entry, ev: DragEvent]
  dragenterDir: [e: Entry, ev: DragEvent]
  dropDir: [e: Entry, ev: DragEvent]
}>()

function meta(e: Entry): string {
  if (props.bucket) return [extraStr(e, 'region'), extraStr(e, 'storage_class')].filter(Boolean).join(' · ')
  if (e.is_dir) return formatTime(e.mod_time)
  return `${formatSize(e.size)} · ${formatTime(e.mod_time)}`
}
</script>

<template>
  <div class="cgrid" role="listbox" aria-multiselectable="true" :style="{ '--card-w': size + 'px' }" :class="{ small: size < 128 }">
    <div v-for="e in entries" :key="e.path" class="card" role="option" tabindex="-1" :data-path="e.path"
      :aria-selected="selected.includes(e.path)"
      :class="{ sel: selected.includes(e.path), cut: cut?.(e.path), drop: dropTarget === e.path }"
      draggable="true"
      @click="emit('pick', e, $event)" @dblclick="emit('open', e)" @contextmenu="emit('ctx', e)"
      @dragstart="emit('dragstart', e, $event)"
      @dragover="e.is_dir && emit('dragenterDir', e, $event)" @drop="e.is_dir && emit('dropDir', e, $event)">
      <FileThumb :entry="e" :bucket="bucket" />
      <div class="nm" :title="e.name">{{ displayName(e.name, e.is_dir) }}</div>
      <div v-if="size >= 120" class="meta">{{ meta(e) }}</div>
      <div class="quick" @click.stop @dblclick.stop>
        <button v-if="!e.is_dir" type="button" class="qb" :title="$t('browser.quickDownload')" :aria-label="$t('browser.quickDownload')" @click="emit('download', e)"><Icon name="download" :size="14" /></button>
        <Menu :items="menuFor(e)" align="end" :width="210"><button type="button" class="qb" :title="$t('browser.more')" :aria-label="$t('browser.more')"><Icon name="more" :size="14" /></button></Menu>
      </div>
    </div>
  </div>
</template>

<style scoped>
.cgrid { display: grid; grid-template-columns: repeat(auto-fill, var(--card-w)); gap: 12px; padding: 4px; justify-content: start; }
.small { gap: 8px; }
.card { position: relative; display: flex; flex-direction: column; gap: 6px; padding: var(--card-pad); border-radius: var(--radius-card); background: var(--surface); border: 1px solid var(--line); cursor: default; user-select: none; outline: none; min-width: 0; transition: box-shadow .14s var(--ease), border-color .14s, transform .14s var(--ease); }
.card:hover { box-shadow: var(--shadow-card); border-color: transparent; }
.card.sel { border-color: var(--accent); background: var(--accent-soft); box-shadow: 0 0 0 1px var(--accent); }
.card.sel .nm { color: var(--accent-ink); }
.card.cut { opacity: .5; }
.card.drop { border-color: var(--accent); box-shadow: 0 0 0 3px var(--accent-soft); }
.nm { font-size: 13px; font-weight: 500; line-height: 1.3; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; padding: 0 2px; }
.meta { font-size: 11.5px; color: var(--fg-3); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; padding: 0 2px; margin-top: -3px; font-variant-numeric: tabular-nums; }
.small .nm { font-size: 12px; }
.quick { position: absolute; top: calc(var(--card-pad) + 6px); right: calc(var(--card-pad) + 6px); display: flex; gap: 4px; opacity: 0; transition: opacity .12s; }
.card:hover .quick, .card.sel .quick, .quick:focus-within { opacity: 1; }
.qb { width: 26px; height: 26px; border-radius: var(--radius-btn); border: 0; background: color-mix(in srgb, var(--surface) 88%, transparent); color: var(--fg-2); display: inline-flex; align-items: center; justify-content: center; box-shadow: var(--shadow-soft); backdrop-filter: blur(6px); }
.qb:hover { color: var(--fg); background: var(--surface); }
@media (pointer: coarse) { .quick { opacity: 1; } .quick .qb:first-child:not(:last-child) { display: none; } }
@media (max-width: 760px) { .cgrid { grid-template-columns: repeat(auto-fill, minmax(min(var(--card-w), 42vw), 1fr)); gap: 8px; } }
</style>
