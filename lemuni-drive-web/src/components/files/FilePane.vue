<script lang="ts">
// 列表视图的列设置在所有窗格之间共享（显示哪些列、列宽），存本浏览器。
import { reactive } from 'vue'
import { loadColumns } from '@/lib/fileList'
const colPrefs = reactive(loadColumns())
/** 各窗格各目录的滚动位置（只在本页面内存里）。 */
const scrolls = new Map<string, number>()
/** 拖放时我们自己的条目路径（JSON 数组）。 */
export const DRAG_MIME = 'application/x-lemuni-paths'
</script>

<script setup lang="ts">
// 一个浏览窗格（docs/design.md §2–§7）：顶栏（前进后退、面包屑、搜索、视图切换、卡片大小、分屏）、
// 卡片 / 列表两种视图、加载骨架与缓存先显后刷、失败与空状态、复制粘贴与拖放。
// 位置由标签页仓库（stores/tabs）管理；同一时刻只有有焦点的窗格响应键盘与粘贴。
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import Icon from '@/components/icons/Icon.vue'
import IconBtn from '@/components/ui/IconBtn.vue'
import Btn from '@/components/ui/Btn.vue'
import Menu, { type MenuItem } from '@/components/ui/Menu.vue'
import ContextMenu from '@/components/ui/ContextMenu.vue'
import Progress from '@/components/ui/Progress.vue'
import DirPicker from '@/components/DirPicker.vue'
import Breadcrumb from '@/views/files/Breadcrumb.vue'
import PreviewDialog from '@/views/files/PreviewDialog.vue'
import PlayerDialog from '@/views/files/PlayerDialog.vue'
import LinkDialog from '@/views/files/LinkDialog.vue'
import ShareDialog from '@/views/files/ShareDialog.vue'
import PublicLinkDialog from '@/views/files/PublicLinkDialog.vue'
import ExportLinksDialog from '@/views/files/ExportLinksDialog.vue'
import PropertiesDialog from '@/views/files/PropertiesDialog.vue'
import CardGrid from './CardGrid.vue'
import ListTable from './ListTable.vue'
import { Api } from '@/api/endpoints'
import { downloadURL } from '@/api/client'
import type { Conflict, DeleteInfo, Entry, OpResult, Quota } from '@/api/types'
import type { Pane } from '@/lib/tabs'
import { baseName, isWithin, joinPath, parentPath, topName, validName } from '@/lib/path'
import { fileIcon, isMedia } from '@/lib/filetype'
import { formatSize, percent } from '@/lib/format'
import { permAllows } from '@/lib/perms'
import { filesFromDrop, filesFromInput } from '@/lib/uploader'
import { promptDialog } from '@/lib/prompt'
import { deleteDialog } from '@/lib/deleteConfirm'
import { copyText } from '@/lib/clipboard'
import { getCached, invalidate, putCached } from '@/lib/dirCache'
import { getDirView, setDirView, type DirView, type SortKey } from '@/lib/viewState'
import { CARD_MAX, CARD_MIN, CARD_STEP, clampCard, prefs, visibleByPrefs } from '@/lib/prefs'
import { clampWidth, DEFAULT_COLUMNS, isBucketDir, saveColumns, sortEntries, toggleColumn, type ColumnId, type ListContext } from '@/lib/fileList'
import { runWithConflicts } from '@/lib/conflict'
import { errorText, isZh, t } from '@/i18n'
import { useStorages } from '@/stores/storages'
import { useTransfers } from '@/stores/transfers'
import { useEvents } from '@/stores/events'
import { useToast } from '@/stores/toast'
import { useTabs } from '@/stores/tabs'
import { useClipboard } from '@/stores/clipboard'
import { useUI } from '@/stores/ui'
import { maybeShareText } from '@/lib/shareLink'

const props = defineProps<{ pane: Pane; focused: boolean; split: boolean }>()
const emit = defineEmits<{ focus: [] }>()

const router = useRouter()
const storages = useStorages()
const transfers = useTransfers()
const events = useEvents()
const toast = useToast()
const tabs = useTabs()
const clip = useClipboard()
const ui = useUI()
const SHARE_KEY = isMacShortcut() ? '⌘⇧O' : 'Ctrl+Shift+O'
function isMacShortcut() {
  return typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent)
}
function openShare(text = '') {
  ui.openShare(text)
}

const isMac = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent)
const MOD = isMac ? '⌘' : 'Ctrl+'
const coarse = typeof window !== 'undefined' && !!window.matchMedia?.('(pointer: coarse)').matches

const cwd = computed(() => props.pane.path)
const isRoot = computed(() => cwd.value === '/')
const storageInfo = computed(() => storages.byName.get(topName(cwd.value).toLowerCase()))
const bucketDir = computed(() => isBucketDir(cwd.value, storageInfo.value?.driver))

// ---- 状态 ----
const entries = ref<Entry[]>([])
const cursor = ref<string | undefined>()
const loading = ref(false)
const refreshing = ref(false)
const slow = ref(false)
const loadingMore = ref(false)
const error = ref('')
const selected = ref<string[]>([])
let anchor = -1
const query = ref('')
const searching = ref(false)
const searchResults = ref<Entry[] | null>(null)
const preview = ref<Entry | null>(null)
/** 在线播放中的音视频文件（§15.6）。 */
const player = ref<Entry | null>(null)
const linkOpen = ref(false)
const linkEntry = ref<Entry | null>(null)
const shareOpen = ref(false)
const shareEntries = ref<Entry[]>([])
/** 访问链接（对象存储，docs/spec.md §8.5）：文件「生成访问链接…」、目录「导出访问链接…」。 */
const pubLink = ref<{ open: boolean; entry: Entry | null }>({ open: false, entry: null })
const exportLinks = ref<{ open: boolean; entry: Entry | null }>({ open: false, entry: null })
const propsOpen = ref(false)
const propsEntry = ref<Entry | null>(null)
const picker = ref({ open: false, mode: 'copy' as 'copy' | 'move', entries: [] as Entry[] })
const dragOver = ref<'' | 'upload' | 'copy' | 'move'>('')
const dropTarget = ref('')
const quotas = ref<Record<string, Quota | null>>({})
const fileInput = ref<HTMLInputElement>()
const folderInput = ref<HTMLInputElement>()
const area = ref<HTMLElement>()
const sentinel = ref<HTMLElement>()

// ---- 视图（按目录记住） ----
const dv = ref<DirView>(getDirView(cwd.value))
function setView(patch: Partial<DirView>) {
  dv.value = setDirView(cwd.value, patch)
}
const listCtx = computed<ListContext>(() => (searchResults.value ? 'search' : bucketDir.value ? 'buckets' : 'files'))
const columns = computed(() => colPrefs.visible[listCtx.value])
function onResize(id: ColumnId, w: number) {
  colPrefs.widths[id] = clampWidth(id, w)
  saveColumns(colPrefs)
}
function onToggleColumn(id: ColumnId) {
  Object.assign(colPrefs, toggleColumn(colPrefs, listCtx.value, id))
  saveColumns(colPrefs)
}
function onResetColumns() {
  colPrefs.visible[listCtx.value] = DEFAULT_COLUMNS[listCtx.value].slice()
  for (const id of DEFAULT_COLUMNS[listCtx.value]) delete colPrefs.widths[id]
  saveColumns(colPrefs)
}
function setSort(k: SortKey) {
  setView({ sort: dv.value.sort.key === k ? { key: k, desc: !dv.value.sort.desc } : { key: k, desc: k === 'mod_time' || k === 'size' || k === 'created' } })
}
function setSize(n: number) {
  setView({ size: clampCard(n) })
}
const sizeModel = computed({ get: () => dv.value.size, set: (v: number) => setSize(Number(v)) })

// ---- 权限 ----
function storageFor(path: string) {
  return storages.byName.get(topName(path).toLowerCase())
}
function can(path: string, need: 'read' | 'write' | 'delete'): boolean {
  if (path === '/' || (parentPath(path) === '/' && need !== 'read')) return need === 'read'
  const s = storageFor(path)
  if (!s) return true
  if (s.read_only && need !== 'read') return false
  return permAllows(s.my_perm, need)
}
function canWriteIn(dir: string) {
  return dir !== '/' && can(joinPath(dir, 'x'), 'write')
}
const canWriteHere = computed(() => !searchResults.value && !error.value && canWriteIn(cwd.value))

// ---- 列表 ----
const shown = computed(() => {
  const list = (searchResults.value ?? entries.value).filter((e) => visibleByPrefs(e.name, prefs.showHidden))
  return sortEntries(list, dv.value.sort.key, dv.value.sort.desc, isZh() ? 'zh-CN' : 'en')
})
const selectedEntries = computed(() => shown.value.filter((e) => selected.value.includes(e.path)))

let reqSeq = 0
let ctrl: AbortController | null = null
let slowTimer: ReturnType<typeof setTimeout> | null = null
let canceledByUser = false

function stopSlow() {
  if (slowTimer) clearTimeout(slowTimer)
  slowTimer = null
  slow.value = false
}

async function load(refresh = false) {
  const seq = ++reqSeq
  const dir = cwd.value
  ctrl?.abort()
  ctrl = new AbortController()
  canceledByUser = false
  error.value = ''
  stopSlow()
  const cached = refresh ? null : getCached(dir)
  if (cached) {
    entries.value = cached.items
    cursor.value = cached.cursor
    loading.value = false
    refreshing.value = true
  } else if (refresh && entries.value.length) {
    refreshing.value = true
  } else {
    entries.value = []
    cursor.value = undefined
    loading.value = true
    refreshing.value = false
  }
  slowTimer = setTimeout(() => (slow.value = true), 10000)
  ensureRemoteDriver(dir)
  try {
    const r = await Api.list(dir, { limit: 200, refresh, signal: ctrl.signal })
    if (seq !== reqSeq) return
    entries.value = r.items
    storages.noteEntries(r.items)
    cursor.value = r.next_cursor
    putCached(dir, r.items, r.next_cursor)
    selected.value = selected.value.filter((p) => r.items.some((e) => e.path === p))
    if (dir === '/') loadQuotas()
  } catch (e: any) {
    if (seq !== reqSeq) return
    if (e?.name === 'AbortError') {
      if (canceledByUser && !entries.value.length) error.value = t('browser.loadCanceled')
    } else if (!cached) {
      entries.value = []
      error.value = errorText(e)
    } else {
      toast.error(errorText(e))
    }
  } finally {
    if (seq === reqSeq) {
      loading.value = false
      refreshing.value = false
      stopSlow()
    }
  }
}

// 远程服务器下的存储：菜单按远程那边的驱动决定（docs/spec.md §8.5），直接打开深层目录时列表里没有它的条目，补一次 stat。
const remoteStatted = new Set<string>()
function ensureRemoteDriver(dir: string) {
  const p = storages.unknownRemote(dir)
  if (!p || remoteStatted.has(p)) return
  remoteStatted.add(p)
  Api.stat(p).then((e) => storages.noteEntries([e])).catch(() => {})
}

function cancelLoad() {
  canceledByUser = true
  ctrl?.abort()
}

async function loadMore() {
  if (!cursor.value || loadingMore.value || searchResults.value || loading.value) return
  const dir = cwd.value
  loadingMore.value = true
  try {
    const r = await Api.list(dir, { limit: 200, cursor: cursor.value })
    if (dir !== cwd.value) return
    entries.value = entries.value.concat(r.items)
    cursor.value = r.next_cursor
    putCached(dir, entries.value, r.next_cursor)
  } catch (e) {
    toast.error(errorText(e))
  } finally {
    loadingMore.value = false
  }
}

function loadQuotas() {
  for (const e of entries.value) {
    if (e.kind !== 'storage' || e.name in quotas.value || e.status === 'auth_expired' || e.status === 'disabled') continue
    quotas.value[e.name] = null
    Api.quota(e.path).then((q) => (quotas.value[e.name] = q)).catch(() => {})
  }
}

function saveScroll(path: string) {
  if (area.value) scrolls.set(props.pane.id + path.toLowerCase(), area.value.scrollTop)
}
async function restoreScroll() {
  await nextTick()
  if (area.value) area.value.scrollTop = scrolls.get(props.pane.id + cwd.value.toLowerCase()) || 0
}

watch(cwd, (now, before) => {
  saveScroll(before)
  selected.value = []
  anchor = -1
  query.value = ''
  searchResults.value = null
  preview.value = null
  player.value = null
  dv.value = getDirView(now)
  void load().then(restoreScroll)
  void restoreScroll()
})

// ---- 搜索 ----
async function search() {
  const q = query.value.trim()
  if (!q) return clearSearch()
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
  selected.value = selected.value.length === shown.value.length ? [] : shown.value.map((e) => e.path)
}
function onPick(e: Entry, ev: MouseEvent) {
  emit('focus')
  if (coarse && !selected.value.length) return open(e)
  if (coarse) return toggle(e)
  select(e, ev)
}

// ---- 打开 ----
function go(p: string) {
  tabs.navigate(p, { pane: props.pane.id })
}
function open(e: Entry) {
  if (e.is_dir) go(e.path)
  else if (isMedia(e)) {
    preview.value = null
    player.value = e
  } else preview.value = e
}

// ---- 操作 ----
function changed(dir: string) {
  invalidate(dir)
  if (dir.toLowerCase() === cwd.value.toLowerCase()) void load()
}

async function newFolder() {
  const name = await promptDialog({ title: t('files.newFolder'), label: t('files.folderName'), value: t('files.untitledFolder') })
  if (!name) return
  if (!validName(name)) return toast.error(t('files.invalidName'))
  try {
    await Api.mkdir(joinPath(cwd.value, name))
    changed(cwd.value)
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
    changed(parentPath(e.path))
    selected.value = [joinPath(parentPath(e.path), name)]
  } catch (err) {
    toast.error(errorText(err))
  }
}

/** 删除：先问内核回收站方式（失败时照样给两个按钮），再弹确认框；purgeFirst 为 Shift+Delete，默认焦点在「彻底删除」。 */
async function remove(list: Entry[], purgeFirst = false) {
  if (!list.length) return
  let info: DeleteInfo | null = null
  try {
    info = await Api.deleteInfo(list.map((e) => e.path))
  } catch {
    info = null
  }
  const choice = await deleteDialog({
    title: list.length === 1 ? t('files.deleteTitleOne', { name: list[0].name }) : t('files.deleteTitleMany', { n: list.length }),
    info,
    preferPurge: purgeFirst,
  })
  if (!choice) return
  const permanent = choice === 'purge'
  let failed = 0
  for (const e of list) {
    try {
      await Api.remove(e.path, permanent)
    } catch (err) {
      failed++
      toast.error(`${e.name}：${errorText(err)}`)
    }
  }
  if (failed < list.length) toast.success(t(permanent ? 'files.deletedPurge' : 'files.deletedTrash', { n: list.length - failed }))
  selected.value = []
  for (const d of new Set(list.map((e) => parentPath(e.path)))) changed(d)
}

function download(list: Entry[]) {
  const files = list.filter((e) => !e.is_dir)
  if (files.length < list.length) toast.info(t('files.dirDownloadHint'))
  files.forEach((e, i) => setTimeout(() => downloadURL(Api.contentURL(e.path, true)), i * 400))
}

/** 复制 / 移动一组条目到目录 dst（粘贴、拖放、「复制到…」共用）；跨存储时内核转为传输任务。 */
async function transfer(mode: 'copy' | 'move', list: Entry[], dst: string, fixed?: Conflict) {
  const items = list
    .filter((e) => !(mode === 'move' && parentPath(e.path).toLowerCase() === dst.toLowerCase()))
    .filter((e) => {
      if (e.is_dir && isWithin(dst, e.path)) {
        toast.error(t('browser.pasteIntoSelf'))
        return false
      }
      return true
    })
  if (!items.length) return
  const run = (e: Entry) => (c: Conflict) => (mode === 'copy' ? Api.copy(e.path, joinPath(dst, e.name), c) : Api.move(e.path, joinPath(dst, e.name), c))
  const res = fixed
    ? await runWithConflicts<OpResult>(items.map((e) => ({ name: e.name, dir: baseName(dst) || dst, run: () => run(e)(fixed) })))
    : await runWithConflicts<OpResult>(items.map((e) => ({ name: e.name, dir: baseName(dst) || dst, run: run(e) })))
  for (const f of res.failed) toast.error(`${f.name}：${errorText(f.error)}`)
  let tasks = 0
  for (const r of res.done) {
    if (r?.task) {
      tasks++
      transfers.upsertTask(r.task)
    }
  }
  const n = res.done.length
  if (n) {
    const msg = mode === 'copy' ? t('browser.pasteStarted', { n }) : t('browser.moveStarted', { n })
    if (tasks) toast.info(msg, { label: t('common.view'), run: () => router.push({ name: 'transfers' }) })
    else toast.success(mode === 'copy' ? t('files.copied', { n }) : t('files.moved', { n }))
  }
  changed(dst)
  if (mode === 'move') for (const d of new Set(items.map((e) => parentPath(e.path)))) changed(d)
}

function openPicker(mode: 'copy' | 'move', list: Entry[]) {
  picker.value = { open: true, mode, entries: list }
}
async function onPickDir(dst: string, conflict: Conflict) {
  await transfer(picker.value.mode, picker.value.entries, dst, conflict)
  selected.value = []
}

// ---- 剪贴板（应用内） ----
function copySel(mode: 'copy' | 'cut', list = selectedEntries.value) {
  if (!list.length || isRoot.value) return
  clip.set(mode, list)
  toast.info(t(mode === 'copy' ? 'browser.copiedN' : 'browser.cutN', { n: list.length, key: MOD + 'V' }))
}
async function pasteInternal() {
  if (!clip.items.length) return toast.info(t('browser.pasteNothing'))
  if (!canWriteHere.value) return toast.error(t('browser.cannotPasteHere'))
  const mode = clip.mode === 'cut' ? 'move' : 'copy'
  const list = clip.items.slice()
  if (mode === 'move') clip.clear()
  await transfer(mode, list, cwd.value)
}
function uploadFiles(files: File[], dir = cwd.value) {
  if (!files.length) return
  if (!canWriteIn(dir)) return toast.error(t('browser.cannotPasteHere'))
  transfers.enqueue(dir, files.map((f) => ({ file: f, rel: f.name })))
  toast.info(t('browser.uploadStarted', { n: files.length }))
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

// ---- 拖放：系统文件 → 上传；本应用条目 → 复制（按住 Alt / ⌥ 为移动） ----
function onDragStart(e: Entry, ev: DragEvent) {
  if (!selected.value.includes(e.path)) selected.value = [e.path]
  const list = selectedEntries.value.length ? selectedEntries.value : [e]
  const dt = ev.dataTransfer
  if (!dt) return
  dt.effectAllowed = 'copyMove'
  dt.setData(DRAG_MIME, JSON.stringify(list))
  dt.setData('text/plain', list.map((x) => x.path).join('\n'))
  // Chrome / Edge：单个文件可以直接拖到桌面下载
  if (list.length === 1 && !list[0].is_dir) {
    const url = new URL(Api.contentURL(list[0].path, true), location.href).href
    dt.setData('DownloadURL', `${list[0].mime || 'application/octet-stream'}:${list[0].name}:${url}`)
  }
}
function dragKind(ev: DragEvent): '' | 'upload' | 'internal' {
  const types = ev.dataTransfer?.types || []
  if (Array.from(types).includes(DRAG_MIME)) return 'internal'
  if (Array.from(types).includes('Files')) return 'upload'
  return ''
}
let dragDepth = 0
function onDragEnter(ev: DragEvent) {
  const k = dragKind(ev)
  if (!k || !canWriteHere.value) return
  dragDepth++
  dragOver.value = k === 'upload' ? 'upload' : ev.altKey ? 'move' : 'copy'
}
function onDragOver(ev: DragEvent) {
  const k = dragKind(ev)
  if (!k || !canWriteHere.value) return
  ev.preventDefault()
  if (ev.dataTransfer) ev.dataTransfer.dropEffect = k === 'upload' ? 'copy' : ev.altKey ? 'move' : 'copy'
  if (k === 'internal') dragOver.value = ev.altKey ? 'move' : 'copy'
  if (!dropTarget.value) return
  const over = (ev.target as HTMLElement).closest?.('[data-path]')
  if (!over) dropTarget.value = ''
}
function onDragLeave() {
  if (dragDepth > 0 && --dragDepth === 0) {
    dragOver.value = ''
    dropTarget.value = ''
  }
}
function onDirDragOver(e: Entry, ev: DragEvent) {
  const k = dragKind(ev)
  if (!k || !canWriteIn(e.path) || selected.value.includes(e.path)) return
  ev.preventDefault()
  ev.stopPropagation()
  if (ev.dataTransfer) ev.dataTransfer.dropEffect = k === 'upload' ? 'copy' : ev.altKey ? 'move' : 'copy'
  dropTarget.value = e.path
}
async function handleDrop(ev: DragEvent, dir: string) {
  dragDepth = 0
  dragOver.value = ''
  dropTarget.value = ''
  const dt = ev.dataTransfer
  if (!dt || !canWriteIn(dir)) return
  const raw = dt.getData(DRAG_MIME)
  if (raw) {
    let list: Entry[] = []
    try {
      list = JSON.parse(raw)
    } catch {
      return
    }
    if (!Array.isArray(list) || !list.length) return
    if (list.every((e) => parentPath(e.path).toLowerCase() === dir.toLowerCase())) return
    await transfer(ev.altKey ? 'move' : 'copy', list, dir)
    return
  }
  const { files, dirs } = await filesFromDrop(dt)
  for (const d of dirs) {
    try {
      await Api.mkdir(joinPath(dir, d))
    } catch (e) {
      toast.error(errorText(e))
    }
  }
  if (files.length) transfers.enqueue(dir, files)
  else if (dirs.length) changed(dir)
}
function onDrop(ev: DragEvent) {
  ev.preventDefault()
  emit('focus')
  void handleDrop(ev, cwd.value)
}
function onDirDrop(e: Entry, ev: DragEvent) {
  ev.preventDefault()
  ev.stopPropagation()
  emit('focus')
  void handleDrop(ev, e.path)
}

// ---- 菜单 ----
function entryMenu(list: Entry[]): MenuItem[] {
  if (!list.length) {
    if (isRoot.value) return [
      { label: t('shareOpen.menu'), icon: 'link', hint: SHARE_KEY, run: () => openShare() },
      { label: t('files.refresh'), icon: 'refresh', run: () => load(true) },
      { label: t('storages.add'), icon: 'plus', run: () => router.push({ name: 'storages', query: { add: '1' } }) },
    ]
    return [
      { label: t('files.newFolder'), icon: 'folder-plus', disabled: !canWriteHere.value, run: newFolder },
      { label: t('files.uploadFiles'), icon: 'file-upload', disabled: !canWriteHere.value, run: pickFiles },
      { label: t('files.uploadFolder'), icon: 'folder-upload', disabled: !canWriteHere.value, run: pickFolder },
      { label: t('browser.paste'), icon: 'paste', hint: MOD + 'V', disabled: !canWriteHere.value || !clip.items.length, run: pasteInternal },
      { label: t('shareOpen.menu'), icon: 'link', hint: SHARE_KEY, run: () => openShare() },
      { separator: true },
      { label: t('browser.cardView'), icon: 'grid', checked: dv.value.view === 'card', run: () => setView({ view: 'card' }) },
      { label: t('browser.listView'), icon: 'list', checked: dv.value.view === 'list', run: () => setView({ view: 'list' }) },
      { separator: true },
      { label: t('files.refresh'), icon: 'refresh', run: () => load(true) },
    ]
  }
  const one = list.length === 1 ? list[0] : null
  if (one && (one.kind === 'storage' || one.kind === 'remote') && parentPath(one.path) === '/') {
    return [
      { label: t('files.open'), icon: 'folder', run: () => open(one) },
      { label: t('browser.openInNewTab'), icon: 'tabs', run: () => tabs.openTab(one.path) },
      { label: t('files.copyPath'), icon: 'copy', run: () => copyText(one.path) },
      ...(one.kind === 'storage' ? [{ label: t('files.storageSettings'), icon: 'settings', run: () => router.push({ name: 'storages', query: { edit: one.name } }) }] : []),
    ]
  }
  const anyDir = list.some((e) => e.is_dir)
  const canDel = list.every((e) => can(e.path, 'delete'))
  const canRename = one ? can(one.path, 'write') : false
  // 分享与访问链接按驱动声明出现（§8.5）：多选时访问链接不出现；生成与导出要写权限（数据会公开出去）。
  const caps = storages.linksFor(list[0].path)
  const linkItems: MenuItem[] = [
    ...(one && caps.publicLink && !one.is_dir ? [{ label: t('publicLink.menu'), icon: 'link', disabled: !can(one.path, 'write'), run: () => showPublicLink(one) }] : []),
    ...(one && caps.publicLink && one.is_dir ? [{ label: t('publicLink.exportMenu'), icon: 'download', disabled: !can(one.path, 'write'), run: () => showExportLinks(one) }] : []),
    ...(caps.share ? [{ label: t('files.share'), icon: 'share', run: () => showShare(list) }] : []),
  ]
  return [
    ...(one && !one.is_dir && isMedia(one)
      ? [{ label: t('player.menu'), icon: 'play', run: () => open(one) }]
      : one ? [{ label: one.is_dir ? t('files.open') : t('files.preview'), icon: one.is_dir ? 'folder' : 'eye', run: () => open(one) }] : []),
    ...(one?.is_dir ? [{ label: t('browser.openInNewTab'), icon: 'tabs', run: () => tabs.openTab(one.path) }] : []),
    ...(searchResults.value && one ? [{ label: t('files.showInFolder'), icon: 'folder', run: () => go(parentPath(one.path)) }] : []),
    { label: t('files.download'), icon: 'download', disabled: anyDir && list.length === 1, run: () => download(list) },
    ...(one && !one.is_dir ? [{ label: t('files.getLink'), icon: 'link', run: () => showLink(one) }] : []),
    ...linkItems,
    { separator: true },
    { label: t('browser.cut'), icon: 'move', hint: MOD + 'X', disabled: !canDel, run: () => copySel('cut', list) },
    { label: t('browser.copy'), icon: 'duplicate', hint: MOD + 'C', run: () => copySel('copy', list) },
    { label: t('files.copyTo'), icon: 'duplicate', run: () => openPicker('copy', list) },
    { label: t('files.moveTo'), icon: 'move', disabled: !canDel, run: () => openPicker('move', list) },
    ...(one ? [{ label: t('files.rename'), icon: 'edit', disabled: !canRename, hint: 'F2', run: () => rename(one) }] : []),
    { label: t('files.copyPath'), icon: 'copy', hint: isMac ? '⌥⌘C' : 'Ctrl+Alt+C', run: () => copyText(list.map((e) => e.path).join('\n')) },
    ...(one ? [{ label: t('files.properties'), icon: 'info', run: () => showProps(one) }] : []),
    { separator: true },
    { label: t('files.delete'), icon: 'trash', danger: true, disabled: !canDel, run: () => remove(list) },
  ]
}
const ctxItems = ref<MenuItem[]>([])
let rowCtx = false
function onRowCtx(e: Entry) {
  rowCtx = true
  emit('focus')
  if (!selected.value.includes(e.path)) selected.value = [e.path]
}
function onAreaCtx() {
  if (!rowCtx) selected.value = []
  rowCtx = false
  ctxItems.value = entryMenu(selectedEntries.value)
}
function menuFor(e: Entry) {
  return entryMenu(selected.value.includes(e.path) && selected.value.length > 1 ? selectedEntries.value : [e])
}
function showLink(e: Entry) {
  linkEntry.value = e
  linkOpen.value = true
}
function showShare(list: Entry[]) {
  shareEntries.value = list
  shareOpen.value = true
}
function showPublicLink(e: Entry) {
  pubLink.value = { open: true, entry: e }
}
function showExportLinks(e: Entry) {
  exportLinks.value = { open: true, entry: e }
}
function showProps(e: Entry) {
  propsEntry.value = e
  propsOpen.value = true
}

const sortItems = computed<MenuItem[]>(() => [
  ...((bucketDir.value ? ['name', 'region', 'storage_class', 'created'] : ['name', 'mod_time', 'size', 'kind']) as SortKey[]).map((k) => ({
    label: t('browser.columns.' + k),
    checked: dv.value.sort.key === k,
    run: () => setSort(k),
  })),
  { separator: true },
  { label: t('files.sortDesc'), checked: dv.value.sort.desc, run: () => setView({ sort: { key: dv.value.sort.key, desc: !dv.value.sort.desc } }) },
])
const uploadItems = computed<MenuItem[]>(() => [
  { label: t('files.uploadFiles'), icon: 'file-upload', run: pickFiles },
  { label: t('files.uploadFolder'), icon: 'folder-upload', run: pickFolder },
])

// ---- 键盘与粘贴（只有有焦点的窗格响应） ----
let pendingPaste: ReturnType<typeof setTimeout> | null = null
function busyElsewhere(tgt: EventTarget | null) {
  return !!preview.value || !!player.value || !!(tgt as HTMLElement | null)?.closest?.('input, textarea, select, [contenteditable=true], [role=dialog], [role=menu]')
}
function onKey(ev: KeyboardEvent) {
  if (!props.focused || busyElsewhere(ev.target)) return
  const mod = ev.metaKey || ev.ctrlKey
  const k = ev.key.toLowerCase()
  const list = selectedEntries.value
  // 视图：⌘1 / ⌘2（浏览器占用时可用 Alt+1 / Alt+2）
  if ((mod || ev.altKey) && !ev.shiftKey && (ev.code === 'Digit1' || ev.code === 'Digit2') && !isRoot.value) {
    ev.preventDefault()
    setView({ view: ev.code === 'Digit1' ? 'card' : 'list' })
    return
  }
  if (mod && (k === '=' || k === '+' || k === '-' || ev.code === 'Equal' || ev.code === 'Minus') && dv.value.view === 'card') {
    ev.preventDefault()
    setSize(dv.value.size + (k === '-' || ev.code === 'Minus' ? -CARD_STEP : CARD_STEP))
    return
  }
  if (mod && ev.altKey && ev.code === 'KeyC') {
    ev.preventDefault()
    if (list.length) void copyText(list.map((e) => e.path).join('\n'))
    return
  }
  if (mod && !ev.altKey && !ev.shiftKey && (k === 'c' || k === 'x') && list.length) {
    if (window.getSelection()?.toString()) return
    ev.preventDefault()
    copySel(k === 'c' ? 'copy' : 'cut', list)
    return
  }
  if (mod && !ev.altKey && k === 'v' && clip.items.length) {
    // 系统剪贴板里有文件时由 paste 事件上传；否则粘贴应用内剪贴板
    if (pendingPaste) clearTimeout(pendingPaste)
    pendingPaste = setTimeout(() => {
      pendingPaste = null
      void pasteInternal()
    }, 80)
    return
  }
  if (mod && k === 'a') {
    ev.preventDefault()
    selected.value = shown.value.map((e) => e.path)
  } else if (ev.key === 'Escape') {
    if (searchResults.value) clearSearch()
    else selected.value = []
  } else if ((ev.key === 'Delete' || (ev.key === 'Backspace' && ev.metaKey)) && list.length && !isRoot.value) {
    ev.preventDefault()
    void remove(list, ev.shiftKey)
  } else if (ev.key === 'F2' && list.length === 1 && !isRoot.value) {
    ev.preventDefault()
    void rename(list[0])
  } else if (ev.key === 'Enter' && list.length === 1) open(list[0])
  else if ((ev.key === 'Backspace' && !list.length) || (ev.altKey && ev.key === 'ArrowUp')) {
    if (!isRoot.value) go(parentPath(cwd.value))
  } else if (ev.altKey && ev.key === 'ArrowLeft') tabs.back(props.pane.id)
  else if (ev.altKey && ev.key === 'ArrowRight') tabs.forward(props.pane.id)
  else if (['ArrowDown', 'ArrowUp', 'ArrowLeft', 'ArrowRight'].includes(ev.key) && shown.value.length) {
    ev.preventDefault()
    const cols = dv.value.view === 'card' ? gridColumns() : 1
    const delta = ev.key === 'ArrowDown' ? cols : ev.key === 'ArrowUp' ? -cols : ev.key === 'ArrowRight' ? 1 : -1
    if (dv.value.view === 'list' && (ev.key === 'ArrowLeft' || ev.key === 'ArrowRight')) return
    const i = shown.value.findIndex((e) => e.path === selected.value[selected.value.length - 1])
    const n = shown.value[Math.max(0, Math.min(shown.value.length - 1, i < 0 ? 0 : i + delta))]
    if (n) {
      select(n, ev)
      area.value?.querySelector(`[data-path="${CSS.escape(n.path)}"]`)?.scrollIntoView({ block: 'nearest' })
    }
  }
}
function gridColumns(): number {
  const g = area.value?.querySelector('.cgrid') as HTMLElement | null
  if (!g) return 1
  return Math.max(1, getComputedStyle(g).gridTemplateColumns.split(' ').filter(Boolean).length)
}
function onPaste(ev: ClipboardEvent) {
  if (!props.focused || busyElsewhere(ev.target)) return
  const text = ev.clipboardData?.getData('text/plain') || ''
  if (!ev.clipboardData?.files?.length && maybeShareText(text)) {
    ev.preventDefault()
    if (pendingPaste) clearTimeout(pendingPaste)
    pendingPaste = null
    void pasteShare(text)
    return
  }
  if (isRoot.value) return
  const files = Array.from(ev.clipboardData?.files || [])
  if (files.length) {
    ev.preventDefault()
    if (pendingPaste) clearTimeout(pendingPaste)
    pendingPaste = null
    uploadFiles(files)
    return
  }
  if (!pendingPaste && clip.items.length) void pasteInternal()
}
/** 粘贴的文本里有分享链接时打开「打开分享链接」对话框；不是分享链接时按原逻辑粘贴应用内剪贴板。 */
async function pasteShare(text: string) {
  let found = false
  try {
    found = (await Api.parseShare(text)).length > 0
  } catch {
    found = false
  }
  if (found) openShare(text)
  else if (clip.items.length && !isRoot.value) void pasteInternal()
}
// 按住 ⌘ / Ctrl 滚动滚轮调卡片大小
function onWheel(ev: WheelEvent) {
  if (!(ev.ctrlKey || ev.metaKey) || dv.value.view !== 'card' || isRoot.value) return
  ev.preventDefault()
  setSize(dv.value.size - Math.sign(ev.deltaY) * 8)
}

// ---- 生命周期 ----
let io: IntersectionObserver | null = null
let reloadTimer: ReturnType<typeof setTimeout> | null = null
function scheduleReload(dir: string) {
  invalidate(dir)
  if (dir.toLowerCase() !== cwd.value.toLowerCase()) return
  if (reloadTimer) clearTimeout(reloadTimer)
  reloadTimer = setTimeout(() => void load(), 600)
}
const offs: (() => void)[] = []
onMounted(async () => {
  if (folderInput.value) (folderInput.value as any).webkitdirectory = true
  window.addEventListener('keydown', onKey)
  window.addEventListener('paste', onPaste)
  area.value?.addEventListener('wheel', onWheel, { passive: false })
  offs.push(transfers.onUploaded(scheduleReload))
  offs.push(events.on('fs.changed', (d) => scheduleReload(d?.dir || d?.path || '')))
  offs.push(events.on('task.done', (d) => {
    const dst = d?.spec?.dst
    if (typeof dst === 'string') {
      scheduleReload(dst)
      scheduleReload(parentPath(dst))
    }
  }))
  void storages.ensure().catch(() => {})
  await load()
  await restoreScroll()
  if (sentinel.value && 'IntersectionObserver' in window) {
    io = new IntersectionObserver((es) => es.some((e) => e.isIntersecting) && loadMore(), { root: area.value, rootMargin: '400px' })
    io.observe(sentinel.value)
  }
})
onBeforeUnmount(() => {
  saveScroll(cwd.value)
  window.removeEventListener('keydown', onKey)
  window.removeEventListener('paste', onPaste)
  area.value?.removeEventListener('wheel', onWheel)
  offs.forEach((f) => f())
  io?.disconnect()
  ctrl?.abort()
  stopSlow()
  if (reloadTimer) clearTimeout(reloadTimer)
  if (pendingPaste) clearTimeout(pendingPaste)
})

const dirName = computed(() => baseName(cwd.value) || t('browser.root'))
const skeletonCount = computed(() => (dv.value.view === 'card' ? 12 : 10))
const canBack = computed(() => props.pane.back.length > 0)
const canForward = computed(() => props.pane.fwd.length > 0)
function statusClass(s?: string) {
  return s === 'ok' || !s ? 'success' : s === 'auth_expired' ? 'warning' : s === 'disabled' ? '' : 'danger'
}
function driverName(id?: string) {
  const d = storages.driver(id)
  return d ? (isZh() ? d.name : d.name_en || d.name) : id || ''
}
const isCut = (p: string) => clip.isCut(p)

defineExpose({ load, setView, cwd })
</script>

<template>
  <section class="pane" :class="{ focused, split }" :aria-label="$t('browser.pane')" @mousedown.capture="emit('focus')"
    @dragenter="onDragEnter" @dragover="onDragOver" @dragleave="onDragLeave" @drop="onDrop">
    <!-- 顶栏：导航与位置 -->
    <header class="bar">
      <div class="nav">
        <IconBtn icon="chevron-left" :size="17" :label="$t('browser.back')" :disabled="!canBack" @click="tabs.back(pane.id)" />
        <IconBtn icon="chevron-right" :size="17" :label="$t('browser.forward')" :disabled="!canForward" @click="tabs.forward(pane.id)" />
        <IconBtn icon="arrow-up" :size="16" class="hide-xs" :label="$t('browser.up')" :disabled="isRoot" @click="go(parentPath(cwd))" />
      </div>
      <Breadcrumb :path="cwd" @go="go" />
      <form v-if="!isRoot" class="search" role="search" @submit.prevent="search">
        <Icon name="search" :size="14" class="sicon" />
        <input v-model="query" type="search" :placeholder="$t('browser.searchIn', { name: dirName })" :aria-label="$t('browser.search')" @keydown.esc="clearSearch" />
        <span v-if="searching" class="spin sm" />
      </form>
      <div v-if="!isRoot" class="viewctl">
        <label v-if="dv.view === 'card'" class="sizer hide-sm" :title="$t('browser.cardSize') + '（' + MOD + '+ / ' + MOD + '-）'">
          <Icon name="zoom-out" :size="14" />
          <input v-model.number="sizeModel" type="range" :min="CARD_MIN" :max="CARD_MAX" step="4" :aria-label="$t('browser.cardSize')" />
          <Icon name="zoom-in" :size="14" />
        </label>
        <div class="seg" role="radiogroup" :aria-label="$t('browser.viewMode')">
          <button type="button" role="radio" :aria-checked="dv.view === 'card'" :class="{ on: dv.view === 'card' }" :title="$t('browser.cardView') + '（' + MOD + '1）'" data-view="card" @click="setView({ view: 'card' })"><Icon name="grid" :size="15" /></button>
          <button type="button" role="radio" :aria-checked="dv.view === 'list'" :class="{ on: dv.view === 'list' }" :title="$t('browser.listView') + '（' + MOD + '2）'" data-view="list" @click="setView({ view: 'list' })"><Icon name="list" :size="15" /></button>
        </div>
      </div>
      <IconBtn class="hide-split-sm" :icon="split ? 'panel-right' : 'columns'" :size="16" :active="split" :label="(split ? $t('browser.unsplit') : $t('browser.split')) + '（' + MOD + '\\）'" data-split @click="tabs.toggleSplit()" />
    </header>
    <div class="bar2">
      <template v-if="selected.length && !isRoot">
        <IconBtn icon="close" :size="16" :label="$t('files.clearSelection')" @click="selected = []" />
        <span class="selcount">{{ $t('browser.selectedN', { n: selected.length }) }}</span>
        <span class="ld-spacer" />
        <Btn size="sm" variant="ghost" icon="download" class="hide-sm" @click="download(selectedEntries)">{{ $t('files.download') }}</Btn>
        <Btn size="sm" variant="ghost" icon="duplicate" class="hide-sm" @click="copySel('copy')">{{ $t('browser.copy') }}</Btn>
        <Btn size="sm" variant="ghost" icon="move" class="hide-md" :disabled="!selectedEntries.every((e) => can(e.path, 'delete'))" @click="copySel('cut')">{{ $t('browser.cut') }}</Btn>
        <Btn size="sm" variant="ghost" icon="trash" class="danger-text" :disabled="!selectedEntries.every((e) => can(e.path, 'delete'))" @click="remove(selectedEntries)"><span class="hide-xs">{{ $t('files.delete') }}</span></Btn>
        <Menu :items="entryMenu(selectedEntries)" align="end" :width="220"><IconBtn icon="more" :size="16" :label="$t('common.more')" /></Menu>
      </template>
      <template v-else>
        <template v-if="!isRoot">
          <Menu :items="uploadItems" :width="180"><Btn size="sm" variant="primary" icon="upload" :disabled="!canWriteHere">{{ $t('files.upload') }}</Btn></Menu>
          <Btn size="sm" variant="ghost" icon="folder-plus" :disabled="!canWriteHere" @click="newFolder"><span class="hide-xs">{{ $t('files.newFolder') }}</span></Btn>
          <Btn v-if="clip.items.length" size="sm" variant="ghost" icon="paste" class="hide-sm" :disabled="!canWriteHere" @click="pasteInternal">{{ $t('browser.paste') }}</Btn>
        </template>
        <span v-if="searchResults" class="searchinfo">
          {{ $t('browser.searchResults', { n: searchResults.length }) }}
          <button type="button" class="lnk" @click="clearSearch">{{ $t('browser.clearSearch') }}</button>
        </span>
        <span class="ld-spacer" />
        <span v-if="refreshing" class="spin sm" :title="$t('browser.refreshing')" />
        <template v-if="!isRoot">
          <Menu v-if="dv.view === 'card'" :items="sortItems" align="end" :width="180"><IconBtn icon="sort" :size="16" :label="$t('files.sort')" /></Menu>
        </template>
        <IconBtn icon="link" :size="16" :label="$t('shareOpen.title') + '（' + SHARE_KEY + '）'" data-open-share @click="openShare()" />
        <IconBtn icon="refresh" :size="16" :label="$t('browser.refresh')" @click="load(true)" />
      </template>
    </div>

    <div class="progress" :class="{ on: refreshing || (loading && !entries.length) }"><span /></div>

    <ContextMenu :items="ctxItems" :width="220">
      <div ref="area" class="area" :class="{ list: dv.view === 'list' }" tabindex="-1" @contextmenu="onAreaCtx" @click.self="selected = []">
        <!-- 加载中：骨架 -->
        <div v-if="loading && !entries.length" class="loadbox" aria-busy="true">
          <div class="loadmsg">
            <span class="spin sm" />
            <span>{{ slow ? $t('browser.slow') : $t('browser.loadingDir', { name: dirName }) }}</span>
            <button v-if="slow" type="button" class="lnk" @click="cancelLoad">{{ $t('browser.cancelLoad') }}</button>
          </div>
          <div v-if="dv.view === 'card' || isRoot" class="sk-grid" :style="{ '--card-w': (isRoot ? 220 : dv.size) + 'px' }">
            <div v-for="i in skeletonCount" :key="i" class="sk-card"><div class="sk sk-thumb" /><div class="sk sk-line" /><div class="sk sk-line short" /></div>
          </div>
          <div v-else class="sk-rows">
            <div v-for="i in skeletonCount" :key="i" class="sk-row"><div class="sk sk-ico" /><div class="sk sk-line" :style="{ width: 30 + ((i * 37) % 40) + '%' }" /><div class="sk sk-line short" /></div>
          </div>
        </div>

        <!-- 失败 -->
        <div v-else-if="error" class="state">
          <div class="state-ico danger"><Icon name="warning" :size="26" :stroke="1.5" /></div>
          <div class="state-title">{{ $t('files.loadFailed') }}</div>
          <div class="state-text">{{ error }}</div>
          <div class="state-act">
            <Btn size="sm" icon="refresh" @click="load(true)">{{ $t('common.retry') }}</Btn>
            <Btn v-if="storageInfo?.status === 'auth_expired'" size="sm" variant="ghost" icon="key" @click="router.push({ name: 'storages', query: { edit: storageInfo.name } })">{{ $t('shell.relogin') }}</Btn>
          </div>
        </div>

        <!-- 根目录：选择存储 -->
        <template v-else-if="isRoot">
          <div v-if="!shown.length" class="state">
            <div class="state-ico"><Icon name="drive" :size="28" :stroke="1.4" /></div>
            <div class="state-title">{{ $t('browser.noStoragesTitle') }}</div>
            <div class="state-text">{{ $t('browser.noStoragesHint') }}</div>
            <div class="state-act"><Btn variant="primary" icon="plus" @click="router.push({ name: 'storages', query: { add: '1' } })">{{ $t('browser.addStorage') }}</Btn></div>
          </div>
          <template v-else>
            <div class="roothead">
              <div class="state-title">{{ $t('browser.chooseStorage') }}</div>
              <div class="state-text">{{ $t('browser.chooseStorageHint', { key: isMac ? '⌘' : 'Ctrl' }) }}</div>
            </div>
            <div class="cards">
              <button v-for="e in shown" :key="e.path" type="button" class="scard" :data-path="e.path" @click="(ev) => (ev.metaKey || ev.ctrlKey) ? tabs.openTab(e.path) : go(tabs.storageTarget(e.name))" @contextmenu="onRowCtx(e)">
                <div class="scard-top">
                  <span class="cicon" :class="e.kind"><Icon :name="fileIcon(e)" :size="20" /></span>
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
        </template>

        <!-- 空目录 / 没有搜索结果 -->
        <div v-else-if="!shown.length" class="state empty">
          <svg class="illus" viewBox="0 0 160 110" aria-hidden="true">
            <rect x="22" y="26" width="116" height="74" rx="12" class="i-back" />
            <path d="M22 44a10 10 0 0 1 10-10h34l10 10h52a10 10 0 0 1 10 10v36a10 10 0 0 1-10 10H32a10 10 0 0 1-10-10z" class="i-front" />
            <path d="M80 56v24M68 68l12-12 12 12" class="i-arrow" />
          </svg>
          <div class="state-title">{{ searchResults ? $t('files.noResults') : $t('browser.emptyTitle') }}</div>
          <div v-if="!searchResults" class="state-text">{{ canWriteHere ? $t('browser.emptyHint', { key: MOD + 'V' }) : $t('browser.emptyNoWrite') }}</div>
        </div>

        <ListTable v-else-if="dv.view === 'list'" :entries="shown" :selected="selected" :columns="columns" :widths="colPrefs.widths" :sort="dv.sort" :context="listCtx"
          :bucket="bucketDir && !searchResults" :coarse="coarse" :cut="isCut" :drop-target="dropTarget" :menu-for="menuFor"
          @pick="onPick" @open="open" @ctx="onRowCtx" @toggle="toggle" @toggle-all="toggleAll" @sort="setSort" @resize="onResize"
          @toggle-column="onToggleColumn" @reset-columns="onResetColumns" @dragstart="onDragStart" @dragenter-dir="onDirDragOver" @drop-dir="onDirDrop" />

        <CardGrid v-else :entries="shown" :selected="selected" :size="dv.size" :bucket="bucketDir && !searchResults" :cut="isCut" :drop-target="dropTarget" :menu-for="menuFor"
          @pick="onPick" @open="open" @ctx="onRowCtx" @download="(e) => download([e])" @dragstart="onDragStart" @dragenter-dir="onDirDragOver" @drop-dir="onDirDrop" />

        <div ref="sentinel" class="sentinel">
          <span v-if="loadingMore" class="spin" />
          <Btn v-else-if="cursor && !searchResults && !loading" size="sm" variant="ghost" @click="loadMore">{{ $t('files.loadMore') }}</Btn>
        </div>
      </div>
    </ContextMenu>

    <div v-if="dragOver && !dropTarget" class="drop">
      <div class="drop-box">
        <Icon :name="dragOver === 'upload' ? 'upload' : dragOver === 'move' ? 'move' : 'duplicate'" :size="24" />
        <div>{{ $t(dragOver === 'upload' ? 'browser.dropUpload' : dragOver === 'move' ? 'browser.dropMove' : 'browser.dropCopy', { name: dirName }) }}</div>
      </div>
    </div>

    <input ref="fileInput" type="file" multiple hidden @change="onInput" />
    <input ref="folderInput" type="file" multiple hidden @change="onInput" />

    <PreviewDialog v-if="preview" :entry="preview" :list="shown" @close="preview = null" @navigate="(e) => open(e)" />
    <PlayerDialog v-if="player" :key="player.path" :entry="player" @close="player = null" />
    <LinkDialog v-model:open="linkOpen" :entry="linkEntry" />
    <ShareDialog v-model:open="shareOpen" :entries="shareEntries" />
    <PublicLinkDialog v-model:open="pubLink.open" :entry="pubLink.entry" />
    <ExportLinksDialog v-model:open="exportLinks.open" :entry="exportLinks.entry" />
    <PropertiesDialog v-model:open="propsOpen" :entry="propsEntry" />
    <DirPicker v-model:open="picker.open" :title="picker.mode === 'copy' ? $t('files.copyTo') : $t('files.moveTo')" :start="cwd" conflict
      :ok-text="picker.mode === 'copy' ? $t('files.copyHere') : $t('files.moveHere')" :disabled-paths="picker.mode === 'move' ? picker.entries.filter((e) => e.is_dir).map((e) => e.path) : []" @pick="onPickDir" />
  </section>
</template>

<style scoped>
.pane { flex: 1 1 0; min-width: 0; min-height: 0; display: flex; flex-direction: column; position: relative; background: var(--surface); container-type: inline-size; container-name: pane; }
.viewctl { display: flex; align-items: center; gap: 6px; flex: none; }
.pane.split { border-radius: var(--radius-card); border: 1px solid var(--line); overflow: hidden; }
.pane.split.focused { border-color: color-mix(in srgb, var(--accent) 35%, var(--line)); }
.pane.split.focused::before { content: ''; position: absolute; left: 0; right: 0; top: 0; height: 2px; background: var(--accent); z-index: 5; }
.bar { display: flex; align-items: center; gap: 6px; padding: 10px 14px 6px 10px; min-width: 0; }
.nav { display: flex; align-items: center; gap: 0; flex: none; }
.bar2 { display: flex; align-items: center; gap: 6px; padding: 2px 14px 8px; min-height: 42px; flex-wrap: nowrap; min-width: 0; }
.selcount { font-weight: 600; font-size: 13px; }
.searchinfo { font-size: 12.5px; color: var(--fg-2); margin-left: 6px; white-space: nowrap; }
.lnk { border: 0; background: none; color: var(--accent-ink); padding: 0 4px; font-size: 12.5px; }
.danger-text { color: var(--danger) !important; }
.search { position: relative; display: flex; align-items: center; width: 240px; flex: 0 1 240px; min-width: 120px; }
.search input { width: 100%; height: 30px; border-radius: var(--radius-pill); border: 1px solid transparent; background: var(--surface-2); padding: 0 28px 0 30px; outline: none; font-size: 13px; }
.search input:focus { border-color: var(--accent); background: var(--surface); box-shadow: 0 0 0 3px var(--accent-soft); }
.sicon { position: absolute; left: 11px; color: var(--fg-3); pointer-events: none; }
.search .spin.sm { position: absolute; right: 10px; }
.seg { display: inline-flex; background: var(--surface-2); border-radius: var(--radius-btn); padding: 2px; gap: 2px; flex: none; }
.seg button { width: 30px; height: 26px; border: 0; border-radius: 6px; background: transparent; color: var(--fg-2); display: inline-flex; align-items: center; justify-content: center; }
.seg button.on { background: var(--surface); color: var(--accent-ink); box-shadow: var(--shadow-soft); }
.sizer { display: inline-flex; align-items: center; gap: 6px; color: var(--fg-3); padding: 0 4px; flex: none; }
.sizer input { width: 96px; accent-color: var(--accent); }
.progress { height: 2px; flex: none; position: relative; overflow: hidden; }
.progress span { position: absolute; top: 0; bottom: 0; width: 30%; left: -30%; background: var(--accent); border-radius: 2px; opacity: 0; }
.progress.on span { opacity: 1; animation: indet 1.1s var(--ease) infinite; }
@keyframes indet { from { left: -30%; } to { left: 100%; } }
.area { flex: 1; min-height: 0; overflow: auto; padding: 6px 14px 96px; outline: none; }
.area.list { padding-top: 0; }
.spin { display: inline-block; width: 18px; height: 18px; border-radius: 50%; border: 2px solid var(--fg-3); border-right-color: transparent; animation: spin .7s linear infinite; flex: none; }
.spin.sm { width: 13px; height: 13px; }
@keyframes spin { to { transform: rotate(360deg); } }

/* 骨架 */
.loadmsg { display: flex; align-items: center; gap: 8px; color: var(--fg-2); font-size: 13px; padding: 6px 4px 12px; }
.sk-grid { display: grid; grid-template-columns: repeat(auto-fill, var(--card-w)); gap: 12px; padding: 4px; }
.sk-card { border: 1px solid var(--line); border-radius: var(--radius-card); padding: var(--card-pad); display: flex; flex-direction: column; gap: 8px; }
.sk { background: linear-gradient(90deg, var(--skeleton) 25%, var(--skeleton-hi) 50%, var(--skeleton) 75%); background-size: 200% 100%; animation: shimmer 1.4s linear infinite; border-radius: 6px; }
.sk-thumb { aspect-ratio: 4 / 3; border-radius: calc(var(--radius-card) - 4px); }
.sk-line { height: 10px; width: 80%; }
.sk-line.short { width: 45%; }
.sk-rows { display: flex; flex-direction: column; }
.sk-row { height: var(--row-h); display: grid; grid-template-columns: 22px 1fr 120px; gap: 12px; align-items: center; padding: 0 10px 0 44px; }
.sk-row .sk-line.short { width: 100%; }
.sk-ico { width: 18px; height: 18px; border-radius: 5px; }
@keyframes shimmer { from { background-position: 200% 0; } to { background-position: -200% 0; } }

/* 状态（失败、空、选择存储） */
.state { display: flex; flex-direction: column; align-items: center; text-align: center; padding: 64px 16px; gap: 6px; }
.state-ico { width: 56px; height: 56px; border-radius: 16px; background: var(--surface-2); color: var(--fg-2); display: flex; align-items: center; justify-content: center; margin-bottom: 6px; }
.state-ico.danger { background: var(--danger-soft); color: var(--danger); }
.state-title { font-size: 15px; font-weight: 600; }
.state-text { font-size: 13px; color: var(--fg-2); max-width: 420px; line-height: 1.55; }
.state-act { display: flex; gap: 8px; margin-top: 10px; }
.illus { width: 150px; height: auto; margin-bottom: 8px; }
.i-back { fill: var(--surface-2); }
.i-front { fill: var(--accent-soft); stroke: color-mix(in srgb, var(--accent) 40%, transparent); stroke-width: 1.5; }
.i-arrow { fill: none; stroke: var(--accent); stroke-width: 3; stroke-linecap: round; stroke-linejoin: round; }

/* 根目录存储卡片 */
.roothead { padding: 18px 6px 10px; }
.roothead .state-text { max-width: none; }
.cards { display: grid; grid-template-columns: repeat(auto-fill, minmax(220px, 1fr)); gap: 12px; padding: 6px; }
.scard { text-align: left; border: 1px solid var(--line); background: var(--surface); border-radius: var(--radius-card); padding: 14px 16px; display: flex; flex-direction: column; gap: 4px; min-width: 0; transition: box-shadow .14s, border-color .14s; }
.scard:hover { box-shadow: var(--shadow-card); border-color: transparent; }
.scard-top { display: flex; align-items: center; justify-content: space-between; margin-bottom: 6px; }
.cicon { width: 36px; height: 36px; border-radius: 10px; display: inline-flex; align-items: center; justify-content: center; background: var(--accent-soft); color: var(--accent-ink); }
.cicon.remote { background: var(--surface-2); color: var(--fg-2); }
.cname { font-weight: 600; font-size: 14px; }
.cdrv { font-size: 12px; color: var(--fg-3); margin-bottom: 6px; }
.cquota { font-size: 11.5px; color: var(--fg-3); margin-top: 2px; font-variant-numeric: tabular-nums; }

.sentinel { display: flex; justify-content: center; padding: 16px; min-height: 8px; }
.drop { position: absolute; inset: 6px; background: color-mix(in srgb, var(--accent-soft) 70%, transparent); border: 2px dashed var(--accent); border-radius: var(--radius-card); display: flex; align-items: center; justify-content: center; pointer-events: none; z-index: 50; }
.drop-box { display: flex; flex-direction: column; align-items: center; gap: 8px; background: var(--surface); color: var(--accent-ink); padding: 16px 24px; border-radius: var(--radius-card); box-shadow: var(--shadow-pop); font-weight: 500; font-size: 13.5px; }

/* 窗格变窄（分屏、小窗口）时收起次要控件 */
@container pane (max-width: 820px) { .hide-md { display: none !important; } .sizer input { width: 72px; } .search { flex-basis: 160px; } }
@container pane (max-width: 640px) { .sizer, .hide-sm { display: none !important; } .search { min-width: 96px; } }
@media (max-width: 760px) {
  .bar { flex-wrap: wrap; padding: 8px 10px 4px; }
  .search { width: 100%; flex: 1 1 100%; order: 3; }
  .bar2 { padding: 4px 10px 8px; }
  .area { padding: 4px 8px 96px; }
  .hide-split-sm { display: none !important; }
  .cards { grid-template-columns: 1fr 1fr; gap: 8px; }
}
@media (max-width: 480px) { .hide-xs { display: none !important; } .cards { grid-template-columns: 1fr; } }
</style>
