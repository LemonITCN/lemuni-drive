<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import Icon from '@/components/icons/Icon.vue'
import IconBtn from '@/components/ui/IconBtn.vue'
import Btn from '@/components/ui/Btn.vue'
import Menu, { type MenuItem } from '@/components/ui/Menu.vue'
import ContextMenu from '@/components/ui/ContextMenu.vue'
import Checkbox from '@/components/ui/Checkbox.vue'
import Progress from '@/components/ui/Progress.vue'
import EmptyState from '@/components/EmptyState.vue'
import DirPicker from '@/components/DirPicker.vue'
import Breadcrumb from './Breadcrumb.vue'
import PreviewDialog from './PreviewDialog.vue'
import LinkDialog from './LinkDialog.vue'
import ShareDialog from './ShareDialog.vue'
import PropertiesDialog from './PropertiesDialog.vue'
import UploadPanel from './UploadPanel.vue'
import { Api } from '@/api/endpoints'
import { downloadURL } from '@/api/client'
import type { Conflict, Entry, Quota } from '@/api/types'
import { filesRoute } from '@/router'
import { baseName, isWithin, joinPath, parentPath, topName, validName } from '@/lib/path'
import { fileIcon, previewKind } from '@/lib/filetype'
import { formatSize, formatTime, percent } from '@/lib/format'
import { permAllows } from '@/lib/perms'
import { filesFromDrop, filesFromInput } from '@/lib/uploader'
import { promptDialog } from '@/lib/prompt'
import { confirmDialog } from '@/lib/confirm'
import { copyText } from '@/lib/clipboard'
import { errorText, isZh, t } from '@/i18n'
import { useStorages } from '@/stores/storages'
import { useTransfers } from '@/stores/transfers'
import { useEvents } from '@/stores/events'
import { useToast } from '@/stores/toast'
import { useUI, type SortKey } from '@/stores/ui'

const route = useRoute()
const router = useRouter()
const storages = useStorages()
const transfers = useTransfers()
const events = useEvents()
const toast = useToast()
const ui = useUI()

const cwd = computed(() => {
  const p = route.params.path
  const segs = Array.isArray(p) ? p : p ? [p] : []
  return '/' + segs.filter(Boolean).join('/')
})
const isRoot = computed(() => cwd.value === '/')

const entries = ref<Entry[]>([])
const cursor = ref<string | undefined>()
const loading = ref(false)
const loadingMore = ref(false)
const error = ref('')
const selected = ref<string[]>([])
let anchor = -1

const query = ref('')
const searching = ref(false)
const searchResults = ref<Entry[] | null>(null)

const preview = ref<Entry | null>(null)
const linkOpen = ref(false)
const linkEntry = ref<Entry | null>(null)
const shareOpen = ref(false)
const shareEntries = ref<Entry[]>([])
const propsOpen = ref(false)
const propsEntry = ref<Entry | null>(null)
const picker = reactive({ open: false, mode: 'copy' as 'copy' | 'move', entries: [] as Entry[] })
const dragOver = ref(false)
const quotas = reactive<Record<string, Quota | null>>({})
const fileInput = ref<HTMLInputElement>()
const folderInput = ref<HTMLInputElement>()
const sentinel = ref<HTMLElement>()
const coarse = typeof window !== 'undefined' && window.matchMedia?.('(pointer: coarse)').matches

// ---- 权限 ----
function storageFor(path: string) {
  return storages.byName.get(topName(path).toLowerCase())
}
/** 当前用户在某路径上的权限。远程服务器下的存储本机不知道权限，交给服务器判断。 */
function can(path: string, need: 'read' | 'write' | 'delete'): boolean {
  if (path === '/' || parentPath(path) === '/' && need !== 'read') return need === 'read'
  const s = storageFor(path)
  if (!s) return true
  if (s.read_only && need !== 'read') return false
  return permAllows(s.my_perm, need)
}
const canWriteHere = computed(() => !isRoot.value && !searchResults.value && can(joinPath(cwd.value, 'x'), 'write'))

// ---- 列表 ----
const shown = computed(() => {
  const list = (searchResults.value ?? entries.value).slice()
  const { key, desc } = ui.sort
  const dir = desc ? -1 : 1
  const coll = new Intl.Collator(isZh() ? 'zh-CN' : 'en', { numeric: true, sensitivity: 'base' })
  list.sort((a, b) => {
    if (a.is_dir !== b.is_dir) return a.is_dir ? -1 : 1
    let r = 0
    if (key === 'size') r = (a.size || 0) - (b.size || 0)
    else if (key === 'mod_time') r = new Date(a.mod_time || 0).getTime() - new Date(b.mod_time || 0).getTime()
    else if (key === 'type') r = coll.compare(a.name.split('.').pop() || '', b.name.split('.').pop() || '')
    return (r || coll.compare(a.name, b.name)) * dir
  })
  return list
})
const selectedEntries = computed(() => shown.value.filter((e) => selected.value.includes(e.path)))
const allSelected = computed(() => shown.value.length > 0 && selected.value.length === shown.value.length)

let reqSeq = 0
async function load(refresh = false) {
  const seq = ++reqSeq
  loading.value = true
  error.value = ''
  try {
    const r = await Api.list(cwd.value, { limit: 200, refresh })
    if (seq !== reqSeq) return
    entries.value = r.items
    cursor.value = r.next_cursor
    selected.value = selected.value.filter((p) => r.items.some((e) => e.path === p))
    if (isRoot.value) loadQuotas()
  } catch (e) {
    if (seq !== reqSeq) return
    entries.value = []
    error.value = errorText(e)
  } finally {
    if (seq === reqSeq) loading.value = false
  }
}

async function loadMore() {
  if (!cursor.value || loadingMore.value || searchResults.value) return
  loadingMore.value = true
  try {
    const r = await Api.list(cwd.value, { limit: 200, cursor: cursor.value })
    entries.value.push(...r.items)
    cursor.value = r.next_cursor
  } catch (e) {
    toast.error(errorText(e))
  } finally {
    loadingMore.value = false
  }
}

function loadQuotas() {
  for (const e of entries.value) {
    if (e.kind !== 'storage' || e.name in quotas || e.status === 'auth_expired' || e.status === 'disabled') continue
    quotas[e.name] = null
    Api.quota(e.path).then((q) => (quotas[e.name] = q)).catch(() => {})
  }
}

watch(cwd, () => {
  selected.value = []
  anchor = -1
  query.value = ''
  searchResults.value = null
  preview.value = null
  void load()
})

// ---- 搜索 ----
async function search() {
  const q = query.value.trim()
  if (!q) {
    searchResults.value = null
    return
  }
  searching.value = true
  try {
    const r = await Api.find({ path: cwd.value, name: `*${q}*`, limit: 500 })
    searchResults.value = r.items
    selected.value = []
  } catch (e) {
    toast.error(errorText(e))
  } finally {
    searching.value = false
  }
}
function clearSearch() {
  query.value = ''
  searchResults.value = null
}

// ---- 选择 ----
function select(e: Entry, ev?: MouseEvent | KeyboardEvent) {
  const idx = shown.value.findIndex((x) => x.path === e.path)
  if (ev && ev.shiftKey && anchor >= 0) {
    const [a, b] = [Math.min(anchor, idx), Math.max(anchor, idx)]
    selected.value = shown.value.slice(a, b + 1).map((x) => x.path)
    return
  }
  if (ev && (ev.metaKey || ev.ctrlKey)) toggle(e)
  else selected.value = [e.path]
  anchor = idx
}
function toggle(e: Entry) {
  const i = selected.value.indexOf(e.path)
  if (i >= 0) selected.value.splice(i, 1)
  else selected.value.push(e.path)
  anchor = shown.value.findIndex((x) => x.path === e.path)
}
function toggleAll() {
  selected.value = allSelected.value ? [] : shown.value.map((e) => e.path)
}
function onRowClick(e: Entry, ev: MouseEvent) {
  if (coarse && !selected.value.length) return open(e)
  if (coarse) return toggle(e)
  select(e, ev)
}

// ---- 打开 ----
function open(e: Entry) {
  if (e.is_dir) router.push(filesRoute(e.path))
  else preview.value = e
}
function go(p: string) {
  router.push(filesRoute(p))
}

// ---- 操作 ----
async function newFolder() {
  const name = await promptDialog({ title: t('files.newFolder'), label: t('files.folderName'), value: t('files.untitledFolder') })
  if (!name) return
  if (!validName(name)) return toast.error(t('files.invalidName'))
  try {
    await Api.mkdir(joinPath(cwd.value, name))
    await load()
    selected.value = [joinPath(cwd.value, name)]
  } catch (e) {
    toast.error(errorText(e))
  }
}

async function rename(e: Entry) {
  const name = await promptDialog({ title: t('files.rename'), label: t('files.newName'), value: e.name, selectBase: !e.is_dir })
  if (!name || name === e.name) return
  if (!validName(name)) return toast.error(t('files.invalidName'))
  try {
    await Api.rename(e.path, name)
    await load()
    selected.value = [joinPath(parentPath(e.path), name)]
  } catch (err) {
    toast.error(errorText(err))
  }
}

async function remove(list: Entry[]) {
  if (!list.length) return
  const ok = await confirmDialog({
    title: t('files.deleteTitle', { n: list.length }),
    message: list.length === 1 ? t('files.deleteOne', { name: list[0].name }) : t('files.deleteMany', { n: list.length }),
    danger: true,
    okText: t('files.moveToTrash'),
  })
  if (!ok) return
  let failed = 0
  for (const e of list) {
    try {
      await Api.remove(e.path)
    } catch (err) {
      failed++
      toast.error(`${e.name}：${errorText(err)}`)
    }
  }
  if (failed < list.length) toast.success(t('files.deleted', { n: list.length - failed }))
  selected.value = []
  await load()
}

function download(list: Entry[]) {
  const files = list.filter((e) => !e.is_dir)
  if (files.length < list.length) toast.info(t('files.dirDownloadHint'))
  files.forEach((e, i) => setTimeout(() => downloadURL(Api.contentURL(e.path, true)), i * 400))
}

function openPicker(mode: 'copy' | 'move', list: Entry[]) {
  picker.mode = mode
  picker.entries = list
  picker.open = true
}

async function onPick(dst: string, conflict: Conflict) {
  const list = picker.entries
  const mode = picker.mode
  let tasks = 0
  let done = 0
  for (const e of list) {
    if (mode === 'move' && parentPath(e.path) === dst) continue
    if (e.is_dir && isWithin(dst, e.path)) {
      toast.error(t('files.intoSelf', { name: e.name }))
      continue
    }
    try {
      const r = mode === 'copy' ? await Api.copy(e.path, joinPath(dst, e.name), conflict) : await Api.move(e.path, joinPath(dst, e.name), conflict)
      if (r?.task) {
        tasks++
        transfers.upsertTask(r.task)
      } else done++
    } catch (err) {
      toast.error(`${e.name}：${errorText(err)}`)
    }
  }
  if (tasks) toast.info(t('files.taskCreated', { n: tasks }), { label: t('common.view'), run: () => router.push({ name: 'transfers' }) })
  else if (done) toast.success(mode === 'copy' ? t('files.copied', { n: done }) : t('files.moved', { n: done }))
  selected.value = []
  await load()
}

function showLink(e: Entry) {
  linkEntry.value = e
  linkOpen.value = true
}
function showShare(list: Entry[]) {
  shareEntries.value = list
  shareOpen.value = true
}
function showProps(e: Entry) {
  propsEntry.value = e
  propsOpen.value = true
}

// ---- 上传 ----
function pickFiles() {
  fileInput.value?.click()
}
function pickFolder() {
  folderInput.value?.click()
}
function onInput(ev: Event) {
  const input = ev.target as HTMLInputElement
  const files = filesFromInput(input.files)
  input.value = ''
  if (files.length) transfers.enqueue(cwd.value, files)
}
let dragDepth = 0
function onDragEnter(ev: DragEvent) {
  if (!canWriteHere.value || !ev.dataTransfer?.types.includes('Files')) return
  dragDepth++
  dragOver.value = true
}
function onDragLeave() {
  if (dragDepth > 0 && --dragDepth === 0) dragOver.value = false
}
async function onDrop(ev: DragEvent) {
  dragDepth = 0
  dragOver.value = false
  if (!canWriteHere.value || !ev.dataTransfer) return
  const dir = cwd.value
  const { files, dirs } = await filesFromDrop(ev.dataTransfer)
  for (const d of dirs) {
    try {
      await Api.mkdir(joinPath(dir, d))
    } catch (e) {
      toast.error(errorText(e))
    }
  }
  if (files.length) transfers.enqueue(dir, files)
  else if (dirs.length) await load()
}

// ---- 菜单 ----
function entryMenu(list: Entry[]): MenuItem[] {
  if (!list.length) {
    if (isRoot.value) return [{ label: t('files.refresh'), icon: 'refresh', run: () => load(true) }, { label: t('storages.add'), icon: 'plus', run: () => router.push({ name: 'storages', query: { add: '1' } }) }]
    return [
      { label: t('files.newFolder'), icon: 'folder-plus', disabled: !canWriteHere.value, run: newFolder },
      { label: t('files.uploadFiles'), icon: 'file-upload', disabled: !canWriteHere.value, run: pickFiles },
      { label: t('files.uploadFolder'), icon: 'folder-upload', disabled: !canWriteHere.value, run: pickFolder },
      { separator: true },
      { label: t('files.refresh'), icon: 'refresh', run: () => load(true) },
    ]
  }
  const one = list.length === 1 ? list[0] : null
  if (one && (one.kind === 'storage' || one.kind === 'remote') && parentPath(one.path) === '/') {
    return [
      { label: t('files.open'), icon: 'folder', run: () => open(one) },
      { label: t('files.copyPath'), icon: 'copy', run: () => copyText(one.path) },
      ...(one.kind === 'storage' ? [{ label: t('files.storageSettings'), icon: 'settings', run: () => router.push({ name: 'storages', query: { edit: one.name } }) }] : []),
    ]
  }
  const anyDir = list.some((e) => e.is_dir)
  const canDel = list.every((e) => can(e.path, 'delete'))
  const canMove = canDel
  const canRename = one ? can(one.path, 'write') : false
  return [
    ...(one ? [{ label: one.is_dir ? t('files.open') : t('files.preview'), icon: one.is_dir ? 'folder' : 'eye', run: () => open(one) }] : []),
    ...(searchResults.value && one ? [{ label: t('files.showInFolder'), icon: 'folder', run: () => go(parentPath(one.path)) }] : []),
    { label: t('files.download'), icon: 'download', disabled: anyDir && list.length === 1, run: () => download(list) },
    ...(one && !one.is_dir ? [{ label: t('files.getLink'), icon: 'link', run: () => showLink(one) }] : []),
    { label: t('files.share'), icon: 'share', run: () => showShare(list) },
    { separator: true },
    { label: t('files.copyTo'), icon: 'duplicate', run: () => openPicker('copy', list) },
    { label: t('files.moveTo'), icon: 'move', disabled: !canMove, run: () => openPicker('move', list) },
    ...(one ? [{ label: t('files.rename'), icon: 'edit', disabled: !canRename, hint: 'F2', run: () => rename(one) }] : []),
    { label: t('files.copyPath'), icon: 'copy', run: () => copyText(list.map((e) => e.path).join('\n')) },
    ...(one ? [{ label: t('files.properties'), icon: 'info', run: () => showProps(one) }] : []),
    { separator: true },
    { label: t('files.delete'), icon: 'trash', danger: true, disabled: !canDel, run: () => remove(list) },
  ]
}
const ctxItems = ref<MenuItem[]>([])
let rowCtx = false
function onRowCtx(e: Entry) {
  rowCtx = true
  if (!selected.value.includes(e.path)) selected.value = [e.path]
}
function onAreaCtx() {
  if (!rowCtx) selected.value = []
  rowCtx = false
  ctxItems.value = entryMenu(selectedEntries.value)
}
function rowMenu(e: Entry) {
  return entryMenu(selected.value.includes(e.path) && selected.value.length > 1 ? selectedEntries.value : [e])
}

const sortItems = computed<MenuItem[]>(() =>
  (['name', 'mod_time', 'size', 'type'] as SortKey[]).map((k) => ({
    label: t('files.sortBy.' + k),
    checked: ui.sort.key === k,
    run: () => setSort(k),
  })).concat([{ separator: true } as any, { label: t('files.sortDesc'), checked: ui.sort.desc, run: () => (ui.sort.desc = !ui.sort.desc) }]),
)
function setSort(k: SortKey) {
  if (ui.sort.key === k) ui.sort.desc = !ui.sort.desc
  else ui.sort = { key: k, desc: k !== 'name' }
}
const uploadItems = computed<MenuItem[]>(() => [
  { label: t('files.uploadFiles'), icon: 'file-upload', run: pickFiles },
  { label: t('files.uploadFolder'), icon: 'folder-upload', run: pickFolder },
])

// ---- 键盘 ----
function onKey(ev: KeyboardEvent) {
  const tgt = ev.target as HTMLElement
  if (preview.value || tgt.closest('input, textarea, select, [role=dialog], [role=menu]')) return
  const list = selectedEntries.value
  if ((ev.metaKey || ev.ctrlKey) && ev.key.toLowerCase() === 'a') {
    ev.preventDefault()
    selected.value = shown.value.map((e) => e.path)
  } else if (ev.key === 'Escape') selected.value = []
  else if ((ev.key === 'Delete' || (ev.key === 'Backspace' && ev.metaKey)) && list.length && !isRoot.value) {
    ev.preventDefault()
    void remove(list)
  } else if (ev.key === 'F2' && list.length === 1 && !isRoot.value) {
    ev.preventDefault()
    void rename(list[0])
  } else if (ev.key === 'Enter' && list.length === 1) open(list[0])
  else if (ev.key === 'Backspace' && !isRoot.value && !list.length) go(parentPath(cwd.value))
  else if (ev.key === 'ArrowDown' || ev.key === 'ArrowUp') {
    ev.preventDefault()
    const i = shown.value.findIndex((e) => e.path === selected.value[selected.value.length - 1])
    const n = shown.value[Math.max(0, Math.min(shown.value.length - 1, i + (ev.key === 'ArrowDown' ? 1 : -1)))]
    if (n) select(n, ev)
  }
}

// ---- 生命周期 ----
let io: IntersectionObserver | null = null
let reloadTimer: ReturnType<typeof setTimeout> | null = null
function scheduleReload(dir: string) {
  if (dir !== cwd.value) return
  if (reloadTimer) clearTimeout(reloadTimer)
  reloadTimer = setTimeout(() => void load(), 600)
}
const offs: (() => void)[] = []
onMounted(async () => {
  if (folderInput.value) (folderInput.value as any).webkitdirectory = true
  window.addEventListener('keydown', onKey)
  offs.push(transfers.onUploaded(scheduleReload))
  offs.push(events.on('fs.changed', (d) => scheduleReload(d?.dir || d?.path || '')))
  offs.push(events.on('task.done', (d) => {
    const dst = d?.spec?.dst
    if (typeof dst === 'string' && (dst === cwd.value || parentPath(dst) === cwd.value)) scheduleReload(cwd.value)
  }))
  void storages.ensure().catch(() => {})
  await load()
  await nextTick()
  if (sentinel.value && 'IntersectionObserver' in window) {
    io = new IntersectionObserver((es) => es.some((e) => e.isIntersecting) && loadMore(), { rootMargin: '400px' })
    io.observe(sentinel.value)
  }
})
onBeforeUnmount(() => {
  window.removeEventListener('keydown', onKey)
  offs.forEach((f) => f())
  io?.disconnect()
  if (reloadTimer) clearTimeout(reloadTimer)
})

function statusClass(s?: string) {
  return s === 'ok' || !s ? 'success' : s === 'auth_expired' ? 'warning' : s === 'disabled' ? '' : 'danger'
}
function driverName(id?: string) {
  const d = storages.driver(id)
  return d ? (isZh() ? d.name : d.name_en || d.name) : id || ''
}
</script>

<template>
  <div class="files" @dragenter.prevent="onDragEnter" @dragover.prevent @dragleave="onDragLeave" @drop.prevent="onDrop">
    <!-- 工具栏 -->
    <div class="bar">
      <IconBtn class="up" icon="arrow-up" :label="$t('files.up')" :disabled="isRoot" @click="go(parentPath(cwd))" />
      <Breadcrumb :path="cwd" @go="go" />
      <form class="search" role="search" @submit.prevent="search">
        <Icon name="search" :size="15" class="sicon" />
        <input v-model="query" type="search" :placeholder="isRoot ? $t('files.searchAll') : $t('files.searchHere')" :aria-label="$t('files.search')" @keydown.esc="clearSearch" />
        <span v-if="searching" class="spin sm" />
      </form>
    </div>
    <div class="bar2">
      <template v-if="selected.length && !isRoot">
        <IconBtn icon="close" :label="$t('files.clearSelection')" @click="selected = []" />
        <span class="selcount">{{ $t('files.selected', { n: selected.length }) }}</span>
        <span class="ld-spacer" />
        <Btn size="sm" variant="ghost" icon="download" class="hide-xs" @click="download(selectedEntries)">{{ $t('files.download') }}</Btn>
        <Btn size="sm" variant="ghost" icon="share" class="hide-xs" @click="showShare(selectedEntries)">{{ $t('files.share') }}</Btn>
        <Btn size="sm" variant="ghost" icon="duplicate" class="hide-sm" @click="openPicker('copy', selectedEntries)">{{ $t('files.copyTo') }}</Btn>
        <Btn size="sm" variant="ghost" icon="move" class="hide-sm" @click="openPicker('move', selectedEntries)">{{ $t('files.moveTo') }}</Btn>
        <Btn size="sm" variant="ghost" icon="trash" class="danger-text" :disabled="!selectedEntries.every((e) => can(e.path, 'delete'))" @click="remove(selectedEntries)">{{ $t('files.delete') }}</Btn>
        <Menu :items="entryMenu(selectedEntries)" align="end"><IconBtn icon="more" :label="$t('common.more')" /></Menu>
      </template>
      <template v-else>
        <template v-if="!isRoot">
          <Menu :items="uploadItems" :width="180"><Btn size="sm" variant="primary" icon="upload" :disabled="!canWriteHere">{{ $t('files.upload') }}</Btn></Menu>
          <Btn size="sm" icon="folder-plus" :disabled="!canWriteHere" @click="newFolder"><span class="hide-xs">{{ $t('files.newFolder') }}</span></Btn>
        </template>
        <Btn v-else size="sm" variant="primary" icon="plus" @click="router.push({ name: 'storages', query: { add: '1' } })">{{ $t('storages.add') }}</Btn>
        <span v-if="searchResults" class="searchinfo">
          {{ $t('files.searchResults', { n: searchResults.length, q: query }) }}
          <button type="button" class="lnk" @click="clearSearch">{{ $t('files.clearSearch') }}</button>
        </span>
        <span class="ld-spacer" />
        <IconBtn icon="refresh" :label="$t('files.refresh')" @click="load(true)" />
        <template v-if="!isRoot">
          <Menu :items="sortItems" align="end" :width="180"><IconBtn icon="sort" :label="$t('files.sort')" /></Menu>
          <IconBtn :icon="ui.view === 'list' ? 'grid' : 'list'" :label="ui.view === 'list' ? $t('files.gridView') : $t('files.listView')" @click="ui.view = ui.view === 'list' ? 'grid' : 'list'" />
        </template>
      </template>
    </div>

    <ContextMenu :items="ctxItems" :width="210">
      <div class="area" @contextmenu="onAreaCtx" @click.self="selected = []">
        <div v-if="loading && !entries.length" class="state"><span class="spin" /></div>
        <EmptyState v-else-if="error" icon="warning" :title="$t('files.loadFailed')" :text="error">
          <Btn size="sm" icon="refresh" @click="load(true)">{{ $t('common.retry') }}</Btn>
        </EmptyState>

        <!-- 根目录：存储与远程服务器卡片 -->
        <template v-else-if="isRoot">
          <EmptyState v-if="!shown.length" icon="drive" :title="$t('files.noStorages')" :text="$t('files.noStoragesHint')">
            <Btn variant="primary" icon="plus" @click="router.push({ name: 'storages', query: { add: '1' } })">{{ $t('storages.add') }}</Btn>
          </EmptyState>
          <div v-else class="cards">
            <button v-for="e in shown" :key="e.path" type="button" class="card" :class="{ sel: selected.includes(e.path) }"
              @click="coarse ? open(e) : select(e, $event)" @dblclick="open(e)" @contextmenu="onRowCtx(e)">
              <div class="card-top">
                <span class="cicon" :class="e.kind"><Icon :name="fileIcon(e)" :size="22" /></span>
                <span v-if="e.status && e.status !== 'ok'" class="ld-badge" :class="statusClass(e.status)">{{ $t('status.' + e.status) }}</span>
              </div>
              <div class="cname ld-ellipsis" :title="e.name">{{ e.name }}</div>
              <div class="cdrv ld-ellipsis">{{ e.kind === 'remote' ? $t('files.remoteServer') : driverName(e.driver) }}</div>
              <template v-if="quotas[e.name] && quotas[e.name]!.total > 0">
                <Progress :value="percent(quotas[e.name]!.used, quotas[e.name]!.total)" />
                <div class="cquota">{{ formatSize(quotas[e.name]!.used) }} / {{ formatSize(quotas[e.name]!.total) }}</div>
              </template>
            </button>
          </div>
        </template>

        <EmptyState v-else-if="!shown.length" :icon="searchResults ? 'search' : 'folder'" :title="searchResults ? $t('files.noResults') : $t('files.emptyFolder')"
          :text="searchResults ? '' : canWriteHere ? $t('files.dropHint') : ''" />

        <!-- 列表 -->
        <div v-else-if="ui.view === 'list' || searchResults" class="table" role="grid" :aria-label="$t('files.list')">
          <div class="thead" role="row">
            <span class="c-check"><Checkbox :model-value="allSelected" :indeterminate="selected.length > 0 && !allSelected" @update:model-value="toggleAll" /></span>
            <button type="button" class="c-name th" @click="setSort('name')">{{ $t('files.name') }}<Icon v-if="ui.sort.key === 'name'" :name="ui.sort.desc ? 'arrow-down' : 'arrow-up'" :size="13" /></button>
            <button type="button" class="c-time th" @click="setSort('mod_time')">{{ $t('files.modified') }}<Icon v-if="ui.sort.key === 'mod_time'" :name="ui.sort.desc ? 'arrow-down' : 'arrow-up'" :size="13" /></button>
            <button type="button" class="c-size th" @click="setSort('size')">{{ $t('files.size') }}<Icon v-if="ui.sort.key === 'size'" :name="ui.sort.desc ? 'arrow-down' : 'arrow-up'" :size="13" /></button>
            <span class="c-more" />
          </div>
          <div v-for="e in shown" :key="e.path" class="tr" role="row" :class="{ sel: selected.includes(e.path), coarse }" :aria-selected="selected.includes(e.path)"
            @click="onRowClick(e, $event)" @dblclick="open(e)" @contextmenu="onRowCtx(e)">
            <span class="c-check" @click.stop><Checkbox :model-value="selected.includes(e.path)" @update:model-value="toggle(e)" /></span>
            <span class="c-name">
              <Icon :name="fileIcon(e)" :size="20" class="ficon" :class="{ dir: e.is_dir }" />
              <span class="nm">
                <span class="ld-ellipsis" :title="e.name">{{ e.name }}</span>
                <span v-if="searchResults" class="sub ld-ellipsis">{{ parentPath(e.path) }}</span>
                <span class="sub mobile-meta">{{ formatTime(e.mod_time) }}<template v-if="!e.is_dir"> · {{ formatSize(e.size) }}</template></span>
              </span>
              <Icon v-if="e.pinned" name="pin" :size="13" class="ld-faint" />
            </span>
            <span class="c-time">{{ formatTime(e.mod_time) }}</span>
            <span class="c-size">{{ e.is_dir ? '—' : formatSize(e.size) }}</span>
            <span class="c-more" @click.stop>
              <Menu :items="rowMenu(e)" align="end" :width="200"><IconBtn icon="more" :size="16" :label="$t('common.more')" /></Menu>
            </span>
          </div>
        </div>

        <!-- 网格 -->
        <div v-else class="grid">
          <div v-for="e in shown" :key="e.path" class="tile" :class="{ sel: selected.includes(e.path) }" tabindex="0"
            @click="onRowClick(e, $event)" @dblclick="open(e)" @contextmenu="onRowCtx(e)" @keydown.enter="open(e)">
            <span class="tcheck" @click.stop><Checkbox :model-value="selected.includes(e.path)" @update:model-value="toggle(e)" /></span>
            <div class="ticon" :class="[previewKind(e), { dir: e.is_dir }]"><Icon :name="fileIcon(e)" :size="40" :stroke="1.3" /></div>
            <div class="tname" :title="e.name">{{ e.name }}</div>
            <div class="tmeta">{{ e.is_dir ? formatTime(e.mod_time) : formatSize(e.size) }}</div>
          </div>
        </div>

        <div ref="sentinel" class="sentinel">
          <span v-if="loadingMore" class="spin" />
          <Btn v-else-if="cursor && !searchResults" size="sm" variant="ghost" @click="loadMore">{{ $t('files.loadMore') }}</Btn>
        </div>
      </div>
    </ContextMenu>

    <div v-if="dragOver" class="drop">
      <div class="drop-box"><Icon name="upload" :size="28" /><div>{{ $t('files.dropTo', { name: baseName(cwd) }) }}</div></div>
    </div>

    <input ref="fileInput" type="file" multiple hidden @change="onInput" />
    <input ref="folderInput" type="file" multiple hidden @change="onInput" />

    <PreviewDialog v-if="preview" :entry="preview" :list="shown" @close="preview = null" @navigate="(e) => (preview = e)" />
    <LinkDialog v-model:open="linkOpen" :entry="linkEntry" />
    <ShareDialog v-model:open="shareOpen" :entries="shareEntries" />
    <PropertiesDialog v-model:open="propsOpen" :entry="propsEntry" />
    <DirPicker v-model:open="picker.open" :title="picker.mode === 'copy' ? $t('files.copyTo') : $t('files.moveTo')" :start="cwd" conflict
      :ok-text="picker.mode === 'copy' ? $t('files.copyHere') : $t('files.moveHere')" :disabled-paths="picker.mode === 'move' ? picker.entries.filter((e) => e.is_dir).map((e) => e.path) : []" @pick="onPick" />
    <UploadPanel />
  </div>
</template>

<style scoped>
.files { flex: 1; min-height: 0; display: flex; flex-direction: column; position: relative; }
.bar { display: flex; align-items: center; gap: 8px; padding: 10px 20px 4px; }
.bar2 { display: flex; align-items: center; gap: 6px; padding: 6px 20px 10px; border-bottom: 1px solid var(--border); min-height: 48px; }
.selcount { font-weight: 500; font-size: 13.5px; }
.searchinfo { font-size: 13px; color: var(--text-2); margin-left: 8px; }
.lnk { border: 0; background: none; color: var(--accent); padding: 0 4px; font-size: 13px; }
.danger-text { color: var(--danger) !important; }
.search { position: relative; display: flex; align-items: center; width: 260px; flex: none; }
.search input { width: 100%; height: 32px; border-radius: 16px; border: 1px solid var(--border); background: var(--bg-soft); padding: 0 30px 0 32px; outline: none; font-size: 13.5px; }
.search input:focus { border-color: var(--accent); background: var(--bg); box-shadow: 0 0 0 3px var(--accent-soft); }
.sicon { position: absolute; left: 11px; color: var(--text-3); pointer-events: none; }
.search .spin.sm { position: absolute; right: 10px; }
.area { flex: 1; min-height: 0; overflow: auto; padding: 8px 12px 96px; }
.state { display: flex; justify-content: center; padding: 64px; }
.spin { display: inline-block; width: 18px; height: 18px; border-radius: 50%; border: 2px solid var(--text-3); border-right-color: transparent; animation: spin .7s linear infinite; }
.spin.sm { width: 13px; height: 13px; }
@keyframes spin { to { transform: rotate(360deg); } }

/* 根目录卡片 */
.cards { display: grid; grid-template-columns: repeat(auto-fill, minmax(220px, 1fr)); gap: 12px; padding: 8px; }
.card { text-align: left; border: 1px solid var(--border); background: var(--bg); border-radius: var(--radius-l); padding: 14px 16px; display: flex; flex-direction: column; gap: 4px; min-width: 0; transition: border-color .12s, box-shadow .12s; }
.card:hover { border-color: var(--border-strong); box-shadow: var(--shadow-soft); }
.card.sel { border-color: var(--accent); box-shadow: 0 0 0 3px var(--accent-soft); }
.card-top { display: flex; align-items: center; justify-content: space-between; margin-bottom: 6px; }
.cicon { width: 38px; height: 38px; border-radius: 10px; display: inline-flex; align-items: center; justify-content: center; background: var(--accent-soft); color: var(--accent); }
.cicon.remote { background: var(--bg-sunken); color: var(--text-2); }
.cname { font-weight: 600; font-size: 14.5px; }
.cdrv { font-size: 12.5px; color: var(--text-3); margin-bottom: 6px; }
.cquota { font-size: 11.5px; color: var(--text-3); margin-top: 2px; }

/* 列表 */
.table { font-size: 13.5px; }
.thead, .tr { display: grid; grid-template-columns: 36px minmax(0, 1fr) 170px 110px 40px; align-items: center; }
.thead { height: 34px; color: var(--text-2); font-size: 12.5px; border-bottom: 1px solid var(--border); position: sticky; top: -8px; background: var(--bg); z-index: 1; }
.th { border: 0; background: none; color: inherit; text-align: left; display: inline-flex; align-items: center; gap: 4px; padding: 0 8px; height: 100%; font-size: 12.5px; }
.th:hover { color: var(--text); }
.tr { min-height: 40px; border-radius: var(--radius-m); cursor: default; user-select: none; }
.tr:hover { background: var(--bg-hover); }
.tr.sel { background: var(--select-bg); }
.c-check { display: flex; justify-content: center; }
.tr:not(.sel):not(.coarse) .c-check :deep(input:not(:checked)) { opacity: 0; }
.tr:hover .c-check :deep(input) { opacity: 1 !important; }
.table:has(.tr.sel) .c-check :deep(input) { opacity: 1 !important; }
.c-name { display: flex; align-items: center; gap: 10px; min-width: 0; padding: 4px 8px; }
.ficon { color: var(--text-2); flex: none; }
.ficon.dir { color: var(--accent); }
.nm { display: flex; flex-direction: column; min-width: 0; }
.sub { font-size: 11.5px; color: var(--text-3); }
.mobile-meta { display: none; }
.c-time, .c-size { color: var(--text-2); padding: 0 8px; white-space: nowrap; font-size: 13px; }
.c-size { text-align: right; }
.thead .c-size { justify-content: flex-end; }
.c-more { display: flex; justify-content: center; opacity: 0; }
.tr:hover .c-more, .tr.sel .c-more, .tr.coarse .c-more { opacity: 1; }

/* 网格 */
.grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(128px, 1fr)); gap: 8px; padding: 4px; }
.tile { position: relative; display: flex; flex-direction: column; align-items: center; padding: 14px 8px 10px; border-radius: var(--radius-l); cursor: default; user-select: none; outline: none; min-width: 0; }
.tile:hover { background: var(--bg-hover); }
.tile.sel { background: var(--select-bg); }
.tile:focus-visible { box-shadow: 0 0 0 2px var(--accent); }
.tcheck { position: absolute; top: 6px; left: 8px; opacity: 0; }
.tile:hover .tcheck, .tile.sel .tcheck { opacity: 1; }
.ticon { width: 72px; height: 64px; display: flex; align-items: center; justify-content: center; color: var(--text-2); }
.ticon.dir { color: var(--accent); }
.ticon.image { color: var(--c-green, #448361); }
.ticon.video { color: #9065b0; }
.ticon.pdf { color: var(--danger); }
.tname { font-size: 13px; text-align: center; word-break: break-all; line-height: 1.35; max-height: 2.7em; overflow: hidden; display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical; margin-top: 6px; }
.tmeta { font-size: 11.5px; color: var(--text-3); margin-top: 2px; }

.sentinel { display: flex; justify-content: center; padding: 16px; min-height: 8px; }
.drop { position: absolute; inset: 0; background: var(--accent-soft); border: 2px dashed var(--accent); border-radius: var(--radius-l); display: flex; align-items: center; justify-content: center; pointer-events: none; z-index: 50; margin: 4px; }
.drop-box { display: flex; flex-direction: column; align-items: center; gap: 8px; background: var(--bg-elev); color: var(--accent); padding: 18px 28px; border-radius: var(--radius-l); box-shadow: var(--shadow-pop); font-weight: 500; }

@media (max-width: 1100px) { .search { width: 200px; } }
@media (max-width: 900px) { .hide-sm { display: none !important; } }
@media (max-width: 760px) {
  .bar { flex-wrap: wrap; padding: 8px 12px 4px; }
  .bar .up { display: none; }
  .search { width: 100%; order: 3; }
  .bar2 { padding: 6px 12px 8px; }
  .area { padding: 4px 4px 96px; }
  .thead, .tr { grid-template-columns: 0 minmax(0, 1fr) 40px; }
  .c-check { visibility: hidden; width: 0; overflow: hidden; }
  .table:has(.tr.sel) .thead, .table:has(.tr.sel) .tr { grid-template-columns: 36px minmax(0, 1fr) 40px; }
  .table:has(.tr.sel) .c-check { visibility: visible; width: auto; }
  .c-time, .c-size { display: none; }
  .mobile-meta { display: block; }
  .tr { min-height: 54px; }
  .cards { grid-template-columns: 1fr 1fr; gap: 8px; padding: 4px; }
  .grid { grid-template-columns: repeat(auto-fill, minmax(104px, 1fr)); }
}
@media (max-width: 480px) { .hide-xs { display: none !important; } .cards { grid-template-columns: 1fr; } }
</style>
