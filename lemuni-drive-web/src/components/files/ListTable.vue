<script setup lang="ts">
// 列表（详细）视图（docs/design.md §3）：像访达列表 / 资源管理器「详细信息」。
// 点表头排序、拖表头右边缘调列宽、右键表头选择显示的列；行高随密度；斑马纹淡；左侧选择列。
import { computed } from 'vue'
import Icon from '@/components/icons/Icon.vue'
import Checkbox from '@/components/ui/Checkbox.vue'
import Menu, { type MenuItem } from '@/components/ui/Menu.vue'
import ContextMenu from '@/components/ui/ContextMenu.vue'
import type { Entry } from '@/api/types'
import { formatFullTime, formatSize, formatTime } from '@/lib/format'
import { fileCategory, fileIcon, fileTagLabel } from '@/lib/filetype'
import { columnDef, extraStr, firstHash, OPTIONAL_COLUMNS, type ColumnId, type ListContext } from '@/lib/fileList'
import { parentPath } from '@/lib/path'
import { displayName } from '@/lib/prefs'
import type { SortKey } from '@/lib/viewState'
import { t } from '@/i18n'

const props = defineProps<{
  entries: Entry[]
  selected: string[]
  columns: ColumnId[]
  widths: Partial<Record<ColumnId, number>>
  sort: { key: SortKey; desc: boolean }
  context: ListContext
  bucket?: boolean
  coarse?: boolean
  cut?: (path: string) => boolean
  dropTarget?: string
  menuFor: (e: Entry) => MenuItem[]
}>()
const emit = defineEmits<{
  pick: [e: Entry, ev: MouseEvent]
  open: [e: Entry]
  ctx: [e: Entry]
  toggle: [e: Entry]
  toggleAll: []
  sort: [key: SortKey]
  resize: [id: ColumnId, w: number]
  toggleColumn: [id: ColumnId]
  resetColumns: []
  dragstart: [e: Entry, ev: DragEvent]
  dragenterDir: [e: Entry, ev: DragEvent]
  dropDir: [e: Entry, ev: DragEvent]
}>()

const allSelected = computed(() => props.entries.length > 0 && props.entries.every((e) => props.selected.includes(e.path)))
const someSelected = computed(() => props.selected.length > 0 && !allSelected.value)

function widthOf(id: ColumnId) {
  return props.widths[id] ?? columnDef(id).width
}
const template = computed(() => ['36px', ...props.columns.map((c) => (c === 'name' ? `minmax(${widthOf(c)}px, 1fr)` : `${widthOf(c)}px`)), '40px'].join(' '))
const minWidth = computed(() => 76 + props.columns.reduce((n, c) => n + widthOf(c), 0))

const headerMenu = computed<MenuItem[]>(() => [
  { heading: t('browser.showColumns') },
  ...OPTIONAL_COLUMNS[props.context].map((id) => ({ label: t('browser.columns.' + id), checked: props.columns.includes(id), run: () => emit('toggleColumn', id) })),
  { separator: true },
  { label: t('browser.resetColumns'), icon: 'undo', run: () => emit('resetColumns') },
])

function cell(e: Entry, id: ColumnId): string {
  switch (id) {
    case 'mod_time': return formatTime(e.mod_time)
    case 'size': return e.is_dir ? '—' : formatSize(e.size)
    case 'kind': {
      const c = fileCategory(e, props.bucket)
      const ext = fileTagLabel(e.name)
      return c === 'other' && ext ? `${ext} ${t('browser.kinds.other')}` : t('browser.kinds.' + c)
    }
    case 'path': return parentPath(e.path)
    case 'hash': return firstHash(e) || '—'
    case 'region': return extraStr(e, 'region') || '—'
    case 'storage_class': return extraStr(e, 'storage_class') || '—'
    case 'created': return extraStr(e, 'created') ? formatTime(extraStr(e, 'created')) : '—'
  }
  return ''
}
function cellTitle(e: Entry, id: ColumnId): string | undefined {
  if (id === 'mod_time') return formatFullTime(e.mod_time)
  if (id === 'created' && extraStr(e, 'created')) return formatFullTime(extraStr(e, 'created'))
  if (id === 'path' || id === 'hash') return cell(e, id)
  return undefined
}

// 拖动表头右边缘调列宽
function startResize(id: ColumnId, ev: PointerEvent) {
  ev.preventDefault()
  ev.stopPropagation()
  const startX = ev.clientX
  const startW = widthOf(id)
  const el = ev.target as HTMLElement
  el.setPointerCapture?.(ev.pointerId)
  const move = (m: PointerEvent) => emit('resize', id, startW + m.clientX - startX)
  const up = () => {
    el.removeEventListener('pointermove', move)
    el.removeEventListener('pointerup', up)
    el.removeEventListener('pointercancel', up)
  }
  el.addEventListener('pointermove', move)
  el.addEventListener('pointerup', up)
  el.addEventListener('pointercancel', up)
}
</script>

<template>
  <div class="ltable" role="grid" :aria-label="$t('files.list')" :aria-rowcount="entries.length" :style="{ '--cols': template, minWidth: minWidth + 'px' }">
    <ContextMenu :items="headerMenu" :width="200">
      <div class="thead" role="row" @contextmenu.stop>
        <span class="c-check" role="columnheader"><Checkbox :model-value="allSelected" :indeterminate="someSelected" :aria-label="$t('files.selected', { n: selected.length })" @update:model-value="emit('toggleAll')" /></span>
        <span v-for="id in columns" :key="id" class="th" role="columnheader" :class="['c-' + id, { end: columnDef(id).align === 'end', on: sort.key === columnDef(id).sort }]"
          :aria-sort="sort.key === columnDef(id).sort ? (sort.desc ? 'descending' : 'ascending') : 'none'">
          <button v-if="columnDef(id).sort" type="button" class="thb" :data-sort="id" @click="emit('sort', columnDef(id).sort!)">
            <span class="ld-ellipsis">{{ $t('browser.columns.' + id) }}</span>
            <Icon v-if="sort.key === columnDef(id).sort" :name="sort.desc ? 'chevron-down' : 'chevron-up'" :size="13" />
          </button>
          <span v-else class="thb static ld-ellipsis">{{ $t('browser.columns.' + id) }}</span>
          <span class="grip" role="separator" aria-orientation="vertical" :data-resize="id" @pointerdown="startResize(id, $event)" @click.stop @dblclick.stop="emit('resize', id, columnDef(id).width)" />
        </span>
        <span class="c-more" />
      </div>
    </ContextMenu>
    <div v-for="e in entries" :key="e.path" class="tr" role="row" :data-path="e.path"
      :aria-selected="selected.includes(e.path)"
      :class="{ sel: selected.includes(e.path), cut: cut?.(e.path), drop: dropTarget === e.path, coarse }"
      draggable="true"
      @click="emit('pick', e, $event)" @dblclick="emit('open', e)" @contextmenu="emit('ctx', e)"
      @dragstart="emit('dragstart', e, $event)"
      @dragover="e.is_dir && emit('dragenterDir', e, $event)" @drop="e.is_dir && emit('dropDir', e, $event)">
      <span class="c-check" @click.stop @dblclick.stop><Checkbox :model-value="selected.includes(e.path)" @update:model-value="emit('toggle', e)" /></span>
      <template v-for="id in columns" :key="id">
        <span v-if="id === 'name'" class="td c-name" role="gridcell">
          <span class="ficon" :class="['k-' + fileCategory(e, bucket)]"><Icon :name="bucket ? 'database' : fileIcon(e)" :size="17" /></span>
          <span class="nmw">
            <span class="ld-ellipsis" :title="e.name">{{ displayName(e.name, e.is_dir) }}</span>
            <span class="mmeta ld-ellipsis">{{ bucket ? cell(e, 'region') : e.is_dir ? cell(e, 'mod_time') : cell(e, 'mod_time') + ' · ' + cell(e, 'size') }}</span>
          </span>
          <Icon v-if="e.pinned" name="pin" :size="12" class="pin" />
        </span>
        <span v-else class="td" role="gridcell" :class="['c-' + id, { end: columnDef(id).align === 'end', mono: id === 'hash' }]" :title="cellTitle(e, id)">{{ cell(e, id) }}</span>
      </template>
      <span class="c-more" @click.stop @dblclick.stop>
        <Menu :items="menuFor(e)" align="end" :width="210"><button type="button" class="mb" :aria-label="$t('browser.more')" :title="$t('browser.more')"><Icon name="more" :size="15" /></button></Menu>
      </span>
    </div>
  </div>
</template>

<style scoped>
.ltable { font-size: 13px; }
.thead, .tr { display: grid; grid-template-columns: var(--cols); align-items: center; }
.thead { height: 32px; position: sticky; top: 0; z-index: 2; background: var(--surface); border-bottom: 1px solid var(--line); color: var(--fg-2); font-size: 12px; }
.th { position: relative; height: 100%; display: flex; align-items: center; min-width: 0; }
.th.end { justify-content: flex-end; }
.thb { border: 0; background: none; color: inherit; height: 100%; display: inline-flex; align-items: center; gap: 4px; padding: 0 10px; font-size: 12px; font-weight: 500; min-width: 0; max-width: 100%; }
.th.end .thb { flex-direction: row-reverse; }
.thb.static { display: block; line-height: 32px; }
.th.on .thb { color: var(--fg); }
button.thb:hover { color: var(--fg); }
.grip { position: absolute; right: -4px; top: 6px; bottom: 6px; width: 9px; cursor: col-resize; z-index: 1; touch-action: none; }
.grip::after { content: ''; position: absolute; left: 4px; top: 0; bottom: 0; width: 1px; background: var(--line); }
.grip:hover::after { background: var(--accent); width: 2px; left: 3.5px; }
.tr { height: var(--row-h); border-radius: var(--radius-btn); cursor: default; user-select: none; }
.tr:nth-child(odd) { background: var(--zebra); }
.tr:hover { background: var(--hover); }
.tr.sel { background: var(--accent-soft); color: var(--accent-ink); }
.tr.cut { opacity: .5; }
.tr.drop { box-shadow: inset 0 0 0 2px var(--accent); }
.c-check { display: flex; justify-content: center; }
.tr:not(.sel):not(.coarse) .c-check :deep(input:not(:checked)) { opacity: 0; }
.tr:hover .c-check :deep(input) { opacity: 1 !important; }
.ltable:has(.tr.sel) .c-check :deep(input) { opacity: 1 !important; }
.td { padding: 0 10px; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; color: var(--fg-2); font-variant-numeric: tabular-nums; min-width: 0; }
.tr.sel .td { color: inherit; }
.td.end { text-align: right; }
.td.mono { font-family: var(--font-mono); font-size: 11.5px; }
.c-name { display: flex; align-items: center; gap: 8px; color: var(--fg); }
.ficon { flex: none; display: inline-flex; color: var(--ft-other); }
.ficon.k-folder, .ficon.k-bucket { color: var(--accent); }
.ficon.k-pdf { color: var(--ft-pdf); }
.ficon.k-doc { color: var(--ft-doc); }
.ficon.k-sheet { color: var(--ft-sheet); }
.ficon.k-slide { color: var(--ft-slide); }
.ficon.k-archive { color: var(--ft-archive); }
.ficon.k-code { color: var(--ft-code); }
.ficon.k-image { color: var(--ft-image); }
.ficon.k-video { color: var(--ft-video); }
.ficon.k-audio { color: var(--ft-audio); }
.ficon.k-text { color: var(--ft-text); }
.pin { color: var(--fg-3); flex: none; }
.nmw { display: flex; flex-direction: column; min-width: 0; }
.mmeta { display: none; font-size: 11.5px; color: var(--fg-3); }
/* 窄窗格（手机、分屏很窄）：只留名称列，修改时间与大小放到名称下面一行 */
@container pane (max-width: 560px) {
  .ltable { min-width: 0 !important; }
  .thead, .tr { grid-template-columns: 36px minmax(0, 1fr) 40px !important; }
  .th:not(.c-name), .td:not(.c-name) { display: none; }
  .tr { height: auto; min-height: 52px; }
  .mmeta { display: block; }
}
.c-more { display: flex; justify-content: center; opacity: 0; }
.tr:hover .c-more, .tr.sel .c-more, .tr.coarse .c-more { opacity: 1; }
.mb { width: 26px; height: 24px; border: 0; background: transparent; color: var(--fg-2); border-radius: var(--radius-btn); display: inline-flex; align-items: center; justify-content: center; }
.mb:hover { background: var(--press); color: var(--fg); }
</style>
