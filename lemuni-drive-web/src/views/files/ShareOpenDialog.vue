<script setup lang="ts">
// 「打开分享链接」对话框（docs/spec.md §8.4「界面」）：粘贴别人分享的网盘链接，看里面有什么，勾选后转存到自己的存储。
// - 链接与提取码：文本里的提取码自动识别（地址参数优先，其次链接附近的「提取码：xxxx」），内核会再识别一次；
// - 分享信息：网盘图标与名称、标题、分享者、过期时间、文件数与总大小、以哪个存储的身份打开；
// - 目录树：带勾选框，逐级展开按需加载，分页「加载更多」，全选，显示已选数量与大小；
// - 目标：默认同网盘第一个可直接转存的存储的上次转存目录，可选任意存储任意目录；与分享不是同一网盘时提示经本机中转并选中转存储；
// - 所有错误（需要提取码 / 提取码错误 / 已失效 / 需要人工验证 / 不支持的网盘 / 没有可用的同网盘存储）都在对话框内显示，不弹二级对话框；
// - 「转存」创建 share_save 传输任务后关闭，进度进右下角传输浮层与传输页。
// 分享里的文件名、标题是外部数据：只当文本显示（插值转义），不渲染 HTML。
import { computed, nextTick, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import Modal from '@/components/ui/Modal.vue'
import Btn from '@/components/ui/Btn.vue'
import Icon from '@/components/icons/Icon.vue'
import Select from '@/components/ui/Select.vue'
import DirPicker from '@/components/DirPicker.vue'
import { Api } from '@/api/endpoints'
import { ApiError } from '@/api/client'
import type { Conflict, ShareEntry, ShareInspect, ShareLinkRef } from '@/api/types'
import {
  checkState, collapse, defaultTarget, dirsToCompleteBeforeUncheck, emptyTree, extractPassword, mergePage, providerMark, rememberSaveDir,
  saveSelection, selectAll, summarize, toggleSelect, type TreeData,
} from '@/lib/shareLink'
import { abbrev, brandColor } from '@/lib/brand'
import { fileCategory, fileIcon } from '@/lib/filetype'
import { formatSize, formatTime } from '@/lib/format'
import { permAllows } from '@/lib/perms'
import { topName } from '@/lib/path'
import { errorText, t } from '@/i18n'
import { useUI } from '@/stores/ui'
import { useStorages } from '@/stores/storages'
import { useTransfers } from '@/stores/transfers'
import { useToast } from '@/stores/toast'

/** 每次列目录取的条目数（网盘一页通常 100 左右）。 */
const PAGE = 100

const ui = useUI()
const router = useRouter()
const storages = useStorages()
const transfers = useTransfers()
const toast = useToast()

const open = computed({ get: () => ui.share.open, set: (v: boolean) => (ui.share.open = v) })

// ---- 链接与提取码 ----
const text = ref('')
const password = ref('')
const pwdTouched = ref(false)
const links = ref<ShareLinkRef[]>([])
const index = ref(0)
const link = computed<ShareLinkRef | undefined>(() => links.value[index.value])
const pwdInput = ref<HTMLInputElement>()
const textInput = ref<HTMLInputElement>()

type Phase = 'idle' | 'parsing' | 'loading' | 'ready' | 'error'
type ErrKind = 'none_found' | 'unsupported' | 'password' | 'password_wrong' | 'unavailable' | 'verify' | 'no_storage' | 'rate_limited' | 'auth_expired' | 'other'
const phase = ref<Phase>('idle')
const errKind = ref<ErrKind | ''>('')
const errMsg = ref('')

// ---- 浏览 ----
const result = ref<ShareInspect | null>(null)
const tree = ref<TreeData>(emptyTree())
const expanded = ref<Set<string>>(new Set())
const busyDirs = ref<Set<string>>(new Set())
const dirErr = ref<Record<string, string>>({})
const sel = ref<Set<string>>(new Set())
/** 用户点了「全选」：整份分享（根目录还有没加载的分页时也包括在内）。任何单项勾选后失效。 */
const whole = ref(false)
/** 发出的请求序号：重新打开链接后丢弃旧响应。 */
let gen = 0

// ---- 目标 ----
const target = ref('')
const via = ref('')
const conflict = ref<Conflict>('rename')
const pickOpen = ref(false)
const saving = ref(false)
const saveErr = ref('')

const providerName = computed(() => result.value?.provider_name || link.value?.provider_name || '')
const provider = computed(() => result.value?.provider || link.value?.provider || '')

function reset() {
  gen++
  result.value = null
  tree.value = emptyTree()
  expanded.value = new Set()
  busyDirs.value = new Set()
  dirErr.value = {}
  sel.value = new Set()
  whole.value = false
  errKind.value = ''
  errMsg.value = ''
  saveErr.value = ''
}

// 每次打开（含已打开时再粘贴一个新链接）：用传进来的文本重新开始
watch(() => ui.share.seq, () => {
  if (!ui.share.open) return
  reset()
  text.value = ui.share.text || ''
  password.value = ''
  pwdTouched.value = false
  links.value = []
  index.value = 0
  phase.value = 'idle'
  conflict.value = 'rename'
  if (text.value.trim()) void openLink()
  // 弹窗打开时默认把焦点放到第一个可聚焦元素（关闭按钮）上，这里改到链接输入框
  setTimeout(() => { if (ui.share.open && !pwdInvalid.value) textInput.value?.focus() }, 30)
})

/** 只解析文本（不联网）：识别网盘与提取码。 */
async function parse(): Promise<boolean> {
  const my = ++gen
  phase.value = 'parsing'
  let found: ShareLinkRef[]
  try {
    found = await Api.parseShare(text.value)
  } catch (e) {
    if (my !== gen) return false
    return fail(e)
  }
  if (my !== gen) return false
  links.value = found
  if (!found.length) {
    setErr('none_found')
    return false
  }
  if (index.value >= found.length || !found[index.value]) index.value = Math.max(0, found.findIndex((l) => l.supported))
  const detected = extractPassword(text.value, found[index.value].url)
  if (detected && !pwdTouched.value) password.value = detected
  if (!found[index.value].supported) {
    setErr('unsupported')
    return false
  }
  return true
}

/** 打开链接：解析后读取分享根目录。 */
async function openLink() {
  reset()
  if (!text.value.trim()) {
    textInput.value?.focus()
    return
  }
  if (!(await parse())) return
  await inspectRoot()
}

async function inspectRoot() {
  const my = ++gen
  phase.value = 'loading'
  errKind.value = ''
  try {
    const r = await Api.inspectShare({ text: text.value, password: password.value.trim() || undefined, index: index.value, depth: 1, max_entries: PAGE })
    if (my !== gen) return
    const tr = emptyTree(r.path || '/')
    mergePage(tr, tr.root, r.entries, r.next_cursor, true)
    tree.value = tr
    result.value = r
    sel.value = new Set()
    whole.value = false
    target.value = defaultTarget(r.can_save_to)
    via.value = r.can_save_to[0] || ''
    phase.value = 'ready'
  } catch (e) {
    if (my !== gen) return
    fail(e)
  }
}

function setErr(k: ErrKind, msg = '') {
  phase.value = 'error'
  errKind.value = k
  errMsg.value = msg
  if (k === 'password' || k === 'password_wrong') void nextTick(() => pwdInput.value?.focus())
}

function fail(e: unknown): false {
  const code = e instanceof ApiError ? e.code : ''
  const msg = errorText(e)
  if (code === 'share_password_required') setErr(password.value.trim() ? 'password_wrong' : 'password', msg)
  else if (code === 'share_unavailable') setErr('unavailable', msg)
  else if (code === 'verification_required') setErr('verify', msg)
  else if (code === 'not_supported') setErr('no_storage', msg)
  else if (code === 'rate_limited') setErr('rate_limited', msg)
  else if (code === 'auth_expired') setErr('auth_expired', msg)
  else setErr('other', msg)
  return false
}

// 改了文本：等用户停下来再解析（只识别网盘与提取码，不联网），按回车或「打开」才读取
let parseTimer: ReturnType<typeof setTimeout> | null = null
function onTextInput() {
  if (parseTimer) clearTimeout(parseTimer)
  parseTimer = setTimeout(() => {
    parseTimer = null
    if (!text.value.trim()) {
      links.value = []
      return
    }
    Api.parseShare(text.value).then((found) => {
      links.value = found
      if (index.value >= found.length) index.value = 0
      const l = found[index.value]
      const detected = l ? extractPassword(text.value, l.url) : ''
      if (detected && !pwdTouched.value) password.value = detected
    }).catch(() => {})
  }, 400)
}
function onTextPaste() {
  // 粘贴进来的一般就是完整链接：直接打开
  setTimeout(() => void openLink(), 0)
}
function onPwdInput() {
  // 清空后重新允许从文本里自动识别
  pwdTouched.value = !!password.value
}
function chooseLink(i: number | string) {
  index.value = Number(i)
  pwdTouched.value = false
  void openLink()
}

// ---- 目录树 ----
interface Row { kind: 'entry'; e: ShareEntry; depth: number }
interface AuxRow { kind: 'loading' | 'more' | 'error'; dir: string; depth: number }
const rows = computed<(Row | AuxRow)[]>(() => {
  const out: (Row | AuxRow)[] = []
  const tr = tree.value
  const walk = (dir: string, depth: number) => {
    const node = tr.dirs.get(dir)
    if (!node) return
    for (const p of node.children) {
      const e = tr.entries.get(p)
      if (!e) continue
      out.push({ kind: 'entry', e, depth })
      if (e.is_dir && expanded.value.has(p)) {
        if (tr.dirs.has(p)) walk(p, depth + 1)
        if (busyDirs.value.has(p)) out.push({ kind: 'loading', dir: p, depth: depth + 1 })
        else if (dirErr.value[p]) out.push({ kind: 'error', dir: p, depth: depth + 1 })
        else if (tr.dirs.get(p)?.cursor) out.push({ kind: 'more', dir: p, depth: depth + 1 })
        else if (tr.dirs.get(p)?.children.length === 0) out.push({ kind: 'error', dir: p, depth: depth + 1 })
      }
    }
  }
  walk(tr.root, 0)
  const root = tr.dirs.get(tr.root)
  if (busyDirs.value.has(tr.root)) out.push({ kind: 'loading', dir: tr.root, depth: 0 })
  else if (dirErr.value[tr.root]) out.push({ kind: 'error', dir: tr.root, depth: 0 })
  else if (root?.cursor) out.push({ kind: 'more', dir: tr.root, depth: 0 })
  return out
})
const rootEmpty = computed(() => phase.value === 'ready' && !(tree.value.dirs.get(tree.value.root)?.children.length))

/** 读目录的一页（first=true 为第一页）。 */
async function loadDir(dir: string, first: boolean) {
  if (busyDirs.value.has(dir)) return
  const node = tree.value.dirs.get(dir)
  if (!first && !node?.cursor) return
  const my = gen
  busyDirs.value = new Set(busyDirs.value).add(dir)
  const { [dir]: _drop, ...rest } = dirErr.value
  dirErr.value = rest
  try {
    const r = await Api.inspectShare({
      text: text.value, password: password.value.trim() || undefined, index: index.value, path: dir, cursor: first ? undefined : node?.cursor, depth: 1, max_entries: PAGE,
    })
    if (my !== gen) return
    mergePage(tree.value, dir, r.entries, r.next_cursor, first)
    // 新读到的子条目若都已被选中（父目录已选）不需要处理；若父目录未选、选择集里有这些子条目则可能需要合并
    sel.value = collapse(tree.value, new Set(sel.value))
  } catch (e) {
    if (my !== gen) return
    dirErr.value = { ...dirErr.value, [dir]: errorText(e) }
  } finally {
    if (my === gen) {
      const b = new Set(busyDirs.value)
      b.delete(dir)
      busyDirs.value = b
    }
  }
}

function toggleExpand(e: ShareEntry) {
  if (!e.is_dir) return
  const s = new Set(expanded.value)
  if (s.has(e.path)) s.delete(e.path)
  else {
    s.add(e.path)
    if (!tree.value.dirs.has(e.path)) void loadDir(e.path, true)
  }
  expanded.value = s
}

/** 读完一个目录的全部分页（取消勾选需要拆分已选的父目录时）。 */
async function loadAll(dir: string) {
  if (!tree.value.dirs.has(dir)) await loadDir(dir, true)
  for (let i = 0; i < 50 && tree.value.dirs.get(dir)?.cursor; i++) await loadDir(dir, false)
}

const splitting = ref(false)
async function toggle(e: ShareEntry) {
  const need = dirsToCompleteBeforeUncheck(tree.value, sel.value, e.path)
  if (need.length) {
    splitting.value = true
    try {
      for (const d of need) await loadAll(d)
    } finally {
      splitting.value = false
    }
    if (dirsToCompleteBeforeUncheck(tree.value, sel.value, e.path).length) return toast.error(t('shareOpen.splitFailed'))
  }
  whole.value = false
  sel.value = toggleSelect(tree.value, sel.value, e.path)
}

const rootNode = computed(() => tree.value.dirs.get(tree.value.root))
const allState = computed<'all' | 'some' | 'none'>(() => {
  if (whole.value) return 'all'
  const kids = rootNode.value?.children || []
  if (!kids.length) return 'none'
  const st = kids.map((k) => checkState(sel.value, k))
  if (st.every((x) => x === 'all') && rootNode.value?.complete) return 'all'
  return st.some((x) => x !== 'none') ? 'some' : 'none'
})
function toggleAll() {
  const on = allState.value !== 'all'
  sel.value = selectAll(tree.value, on)
  whole.value = on
}

const summary = computed(() => summarize(tree.value, sel.value, result.value?.info, whole.value || allState.value === 'all'))
const hasSelection = computed(() => whole.value || sel.value.size > 0)
const summaryText = computed(() => {
  if (!hasSelection.value) return t('shareOpen.noneSelected')
  const s = summary.value
  const n = whole.value && !rootNode.value?.complete && s.files + s.dirs === 0 ? t('shareOpen.whole') : t('shareOpen.selectedN', { n: s.files + s.dirs })
  const size = s.size > 0 || !s.partial ? (s.partial ? t('shareOpen.atLeast', { size: formatSize(s.size) }) : formatSize(s.size)) : ''
  return size ? `${n} · ${size}` : n
})

// ---- 目标与中转 ----
const targetStorage = computed(() => storages.byName.get(topName(target.value).toLowerCase()))
const sameDrive = computed(() => !!targetStorage.value && targetStorage.value.driver === provider.value)
const cross = computed(() => !!target.value && !!targetStorage.value && !sameDrive.value)
const canSaveTo = computed(() => result.value?.can_save_to || [])
const targetWritable = computed(() => {
  const s = targetStorage.value
  if (!target.value || target.value === '/' || !s) return !!target.value && target.value !== '/' && !s
  return !s.read_only && !s.disabled && permAllows(s.my_perm, 'write')
})
const traffic = computed(() => formatSize(summary.value.size))
const saveBlock = computed(() => {
  if (!hasSelection.value) return t('shareOpen.pickItems')
  if (!target.value) return t('shareOpen.pickTarget')
  if (!targetWritable.value) return t('shareOpen.targetReadOnly')
  if (cross.value && !via.value) return t('shareOpen.needVia', { name: providerName.value })
  return ''
})

function addStorage() {
  open.value = false
  void router.push({ name: 'storages', query: { add: '1', driver: provider.value } })
}
function relogin() {
  open.value = false
  void router.push({ name: 'storages' })
}
function openInBrowser() {
  const url = result.value?.link || link.value?.url
  if (url && /^https:\/\//i.test(url)) window.open(url, '_blank', 'noopener,noreferrer')
}

async function save() {
  if (saveBlock.value || !result.value) return
  saving.value = true
  saveErr.value = ''
  try {
    const pick = saveSelection(tree.value, sel.value, whole.value)
    const task = await Api.saveShare({
      text: text.value,
      password: password.value.trim() || undefined,
      index: index.value,
      ...pick,
      target: target.value,
      conflict: conflict.value,
      via_storage: cross.value ? via.value : undefined,
    })
    rememberSaveDir(target.value)
    if (task?.id) transfers.follow(task)
    open.value = false
    toast.info(t(cross.value ? 'shareOpen.startedVia' : 'shareOpen.started', { name: providerName.value }), { label: t('common.view'), run: () => router.push({ name: 'transfers' }) })
  } catch (e) {
    // 转存时的错误（提取码过期、容量不足、权限、需要人工验证）显示在对话框里，不另弹
    saveErr.value = errorText(e)
  } finally {
    saving.value = false
  }
}

// ---- 显示 ----
const brand = computed(() => ({ color: brandColor(provider.value, providerName.value), text: providerMark(providerName.value || '?') }))
const openedVia = computed(() => {
  const v = result.value?.opened_via
  if (!v) return ''
  return v === 'anonymous' ? t('shareOpen.anonymous') : t('shareOpen.openedVia', { name: v })
})
const meta = computed(() => {
  const r = result.value
  if (!r) return [] as string[]
  const out: string[] = [r.provider_name]
  if (r.info.owner) out.push(t('shareOpen.owner', { name: r.info.owner }))
  if (r.info.created) out.push(t('shareOpen.created', { time: formatTime(r.info.created) }))
  out.push(r.info.expires ? t('shareOpen.expires', { time: formatTime(r.info.expires) }) : t('shareOpen.noExpiry'))
  if (r.info.file_count >= 0) out.push(t('shareOpen.fileCount', { n: r.info.file_count }))
  if (r.info.total_size >= 0) out.push(formatSize(r.info.total_size))
  return out
})
const title = computed(() => result.value?.info.title || (result.value ? t('shareOpen.untitled') : ''))
const conflictOptions = computed(() => (['rename', 'skip', 'overwrite', 'error'] as const).map((v) => ({ value: v, label: t('conflict.' + v) })))
const linkOptions = computed(() => links.value.map((l, i) => ({ value: i, label: `${i + 1}. ${l.provider_name}${l.supported ? '' : '（' + t('shareOpen.unsupportedShort') + '）'} ${l.url}` })))
const iconColor = (e: ShareEntry) => (e.is_dir ? 'var(--accent)' : `var(--ft-${fileCategory({ name: e.name, is_dir: false })})`)
const errTitle = computed(() => {
  switch (errKind.value) {
    case 'none_found': return t('shareOpen.err.noneFound')
    case 'unsupported': return t('shareOpen.err.unsupported', { name: link.value?.provider_name || '' })
    case 'password': return t('shareOpen.err.password')
    case 'password_wrong': return t('shareOpen.err.passwordWrong')
    case 'unavailable': return t('shareOpen.err.unavailable')
    case 'verify': return t('shareOpen.err.verify', { name: providerName.value })
    case 'no_storage': return t('shareOpen.err.noStorage', { name: providerName.value })
    case 'rate_limited': return t('shareOpen.err.rateLimited')
    case 'auth_expired': return t('shareOpen.err.authExpired')
    default: return t('shareOpen.err.other')
  }
})
const errHint = computed(() => {
  switch (errKind.value) {
    case 'none_found': return t('shareOpen.hint.noneFound')
    case 'unsupported': return t('shareOpen.hint.unsupported')
    case 'password': return t('shareOpen.hint.password')
    case 'password_wrong': return t('shareOpen.hint.passwordWrong')
    case 'verify': return t('shareOpen.hint.verify')
    case 'no_storage': return t('shareOpen.hint.noStorage', { name: providerName.value })
    default: return errMsg.value
  }
})
const errIcon = computed(() => (errKind.value === 'password' || errKind.value === 'password_wrong' ? 'key' : errKind.value === 'verify' ? 'shield' : errKind.value === 'no_storage' ? 'drive' : errKind.value === 'unsupported' || errKind.value === 'none_found' ? 'link' : 'warning'))
const errTone = computed(() => (errKind.value === 'unavailable' || errKind.value === 'other' ? 'danger' : errKind.value === 'password_wrong' || errKind.value === 'verify' ? 'warn' : ''))
const pwdInvalid = computed(() => errKind.value === 'password' || errKind.value === 'password_wrong')
const pickerStart = computed(() => target.value || (canSaveTo.value[0] ? '/' + canSaveTo.value[0] : '/'))
</script>

<template>
  <Modal v-model:open="open" :title="$t('shareOpen.title')" :width="760">
    <div class="sod" data-share-dialog>
      <!-- 链接与提取码 -->
      <form class="linkbar" @submit.prevent="openLink">
        <label class="fld grow">
          <span class="lbl">{{ $t('shareOpen.link') }}</span>
          <span class="inbox">
            <span v-if="link" class="pchip" :style="{ background: brandColor(link.provider, link.provider_name) }" :title="link.provider_name">{{ providerMark(link.provider_name) }}</span>
            <Icon v-else name="link" :size="15" class="lead" />
            <input ref="textInput" v-model="text" class="in" type="text" spellcheck="false" autocomplete="off" :placeholder="$t('shareOpen.linkPh')"
              data-share-text @input="onTextInput" @paste="onTextPaste" />
          </span>
        </label>
        <label class="fld pwd">
          <span class="lbl">{{ $t('shareOpen.password') }}</span>
          <span class="inbox" :class="{ invalid: pwdInvalid }">
            <Icon name="key" :size="14" class="lead" />
            <input ref="pwdInput" v-model="password" class="in mono" type="text" spellcheck="false" autocomplete="off" maxlength="16"
              :placeholder="$t('shareOpen.passwordPh')" data-share-pwd @input="onPwdInput" />
          </span>
        </label>
        <Btn type="submit" variant="primary" class="go" :loading="phase === 'parsing' || phase === 'loading'">{{ $t('shareOpen.open') }}</Btn>
      </form>
      <div v-if="links.length > 1" class="multi">
        <span class="ld-muted">{{ $t('shareOpen.multi', { n: links.length }) }}</span>
        <Select :model-value="index" size="sm" :options="linkOptions" :aria-label="$t('shareOpen.whichLink')" @update:model-value="chooseLink" />
      </div>

      <!-- 分享信息 -->
      <div v-if="result && phase === 'ready'" class="info">
        <span class="brand" :style="{ background: brand.color }">{{ brand.text }}</span>
        <div class="itext">
          <div class="ititle ld-ellipsis" :title="title">{{ title }}</div>
          <div class="imeta">
            <template v-for="(m, i) in meta" :key="i"><span v-if="i" class="dotsep">·</span><span>{{ m }}</span></template>
          </div>
        </div>
        <span class="via" :title="openedVia"><Icon :name="result.opened_via === 'anonymous' ? 'globe' : 'user'" :size="13" />{{ openedVia }}</span>
      </div>

      <!-- 目录树 / 加载 / 错误 -->
      <div class="treebox" :class="{ msg: phase !== 'ready' }">
        <div v-if="phase === 'idle'" class="state">
          <div class="sico"><Icon name="link" :size="24" :stroke="1.5" /></div>
          <div class="stitle">{{ $t('shareOpen.idleTitle') }}</div>
          <div class="stext">{{ $t('shareOpen.idleHint') }}</div>
        </div>
        <div v-else-if="phase === 'parsing' || phase === 'loading'" class="skel" aria-busy="true">
          <div class="loadmsg"><span class="spin" />{{ phase === 'parsing' ? $t('shareOpen.parsing') : $t('shareOpen.loading', { name: link?.provider_name || '' }) }}</div>
          <div v-for="i in 7" :key="i" class="skrow"><span class="sk sq" /><span class="sk sq" /><span class="sk line" :style="{ width: 28 + ((i * 29) % 38) + '%' }" /><span class="sk line short" /></div>
        </div>
        <div v-else-if="phase === 'error'" class="state" :data-share-error="errKind">
          <div class="sico" :class="errTone"><Icon :name="errIcon" :size="24" :stroke="1.5" /></div>
          <div class="stitle">{{ errTitle }}</div>
          <div v-if="errHint" class="stext">{{ errHint }}</div>
          <div v-if="errKind === 'verify' && errMsg" class="sdetail">{{ errMsg }}</div>
          <div class="sact">
            <template v-if="errKind === 'password' || errKind === 'password_wrong'">
              <Btn variant="primary" icon="key" :disabled="!password.trim()" @click="inspectRoot">{{ $t('shareOpen.submitPassword') }}</Btn>
            </template>
            <template v-else-if="errKind === 'verify'">
              <Btn variant="primary" icon="external-link" @click="openInBrowser">{{ $t('shareOpen.openInBrowser') }}</Btn>
              <Btn icon="refresh" @click="inspectRoot">{{ $t('shareOpen.verifiedRetry') }}</Btn>
            </template>
            <template v-else-if="errKind === 'no_storage'">
              <Btn variant="primary" icon="plus" @click="addStorage">{{ $t('shareOpen.addStorage', { name: providerName }) }}</Btn>
            </template>
            <template v-else-if="errKind === 'unsupported' || errKind === 'none_found'" />
            <template v-else-if="errKind === 'auth_expired'">
              <Btn icon="refresh" @click="inspectRoot">{{ $t('common.retry') }}</Btn>
              <Btn variant="ghost" icon="key" @click="relogin">{{ $t('shell.relogin') }}</Btn>
            </template>
            <Btn v-else icon="refresh" @click="inspectRoot">{{ $t('common.retry') }}</Btn>
          </div>
        </div>
        <template v-else>
          <div class="thead" role="row">
            <span class="cb"><input type="checkbox" :checked="allState === 'all'" :indeterminate.prop="allState === 'some'" :aria-label="$t('shareOpen.selectAll')" data-share-all @change="toggleAll" /></span>
            <span class="hname">{{ $t('browser.columns.name') }}</span>
            <span class="hsize">{{ $t('browser.columns.size') }}</span>
            <span class="htime">{{ $t('browser.columns.mod_time') }}</span>
          </div>
          <div class="rows" role="tree" :aria-busy="splitting">
            <div v-if="rootEmpty" class="empty">{{ $t('shareOpen.emptyShare') }}</div>
            <template v-for="r in rows" :key="r.kind === 'entry' ? r.e.path : r.kind + ':' + r.dir">
              <div v-if="r.kind === 'entry'" class="row" role="treeitem" :aria-expanded="r.e.is_dir ? expanded.has(r.e.path) : undefined"
                :class="{ on: checkState(sel, r.e.path) === 'all' || whole }" :data-share-path="r.e.path" :style="{ '--d': r.depth }">
                <span class="cb"><input type="checkbox" :checked="whole || checkState(sel, r.e.path) === 'all'" :indeterminate.prop="!whole && checkState(sel, r.e.path) === 'some'"
                  :disabled="splitting" :aria-label="r.e.name" @change="toggle(r.e)" /></span>
                <span class="name" @click="r.e.is_dir ? toggleExpand(r.e) : toggle(r.e)">
                  <span class="indent" />
                  <button v-if="r.e.is_dir" type="button" class="chev" :class="{ open: expanded.has(r.e.path) }" :aria-label="$t('common.toggle')" @click.stop="toggleExpand(r.e)"><Icon name="chevron-right" :size="14" /></button>
                  <span v-else class="chev ph" />
                  <Icon :name="fileIcon({ name: r.e.name, is_dir: r.e.is_dir })" :size="17" :style="{ color: iconColor(r.e) }" />
                  <span class="nm ld-ellipsis" :title="r.e.name">{{ r.e.name }}</span>
                </span>
                <span class="size">{{ r.e.is_dir && r.e.size < 0 ? '' : formatSize(r.e.size) }}</span>
                <span class="time">{{ r.e.mod_time ? formatTime(r.e.mod_time) : '' }}</span>
              </div>
              <div v-else class="row aux" :style="{ '--d': r.depth }">
                <span class="cb" />
                <span class="name"><span class="indent" /><span class="chev ph" />
                  <template v-if="r.kind === 'loading'"><span class="spin sm" /><span class="ld-muted">{{ $t('shareOpen.loadingDir') }}</span></template>
                  <template v-else-if="r.kind === 'more'"><button type="button" class="lnk" data-share-more @click="loadDir(r.dir, false)">{{ $t('files.loadMore') }}</button></template>
                  <template v-else-if="dirErr[r.dir]"><span class="errtxt ld-ellipsis">{{ dirErr[r.dir] }}</span><button type="button" class="lnk" @click="loadDir(r.dir, !tree.dirs.has(r.dir))">{{ $t('common.retry') }}</button></template>
                  <template v-else><span class="ld-faint">{{ $t('files.emptyFolder') }}</span></template>
                </span>
              </div>
            </template>
          </div>
        </template>
      </div>

      <!-- 保存位置 -->
      <div v-if="phase === 'ready'" class="dest">
        <div class="drow">
          <span class="dl">{{ $t('shareOpen.saveTo') }}</span>
          <button type="button" class="dpath" data-share-target @click="pickOpen = true">
            <template v-if="target">
              <span class="pchip sm" :style="{ background: brandColor(targetStorage?.driver, topName(target)) }">{{ abbrev(topName(target)) }}</span>
              <span class="ld-ellipsis ld-mono">{{ target }}</span>
            </template>
            <span v-else class="ld-faint">{{ $t('shareOpen.chooseTarget') }}</span>
            <Icon name="chevron-down" :size="14" class="dchev" />
          </button>
          <span class="dl second">{{ $t('files.conflict') }}</span>
          <Select v-model="conflict" size="sm" :options="conflictOptions" :aria-label="$t('files.conflict')" />
        </div>
        <div v-if="!canSaveTo.length" class="note warn" data-share-nostorage>
          <Icon name="info" :size="15" />
          <span class="ntext">{{ $t('shareOpen.noSameDrive', { name: providerName }) }}</span>
          <button type="button" class="lnk" @click="addStorage">{{ $t('shareOpen.addStorage', { name: providerName }) }}</button>
        </div>
        <div v-else-if="cross" class="note" data-share-cross>
          <Icon name="transfer" :size="15" />
          <span class="ntext">{{ $t('shareOpen.crossHint', { name: providerName, size: summary.partial ? $t('shareOpen.atLeast', { size: traffic }) : $t('shareOpen.approx', { size: traffic }) }) }}</span>
          <span class="vsel"><span class="ld-muted">{{ $t('shareOpen.via') }}</span>
            <Select v-model="via" size="sm" :options="canSaveTo.map((n) => ({ value: n, label: n }))" :aria-label="$t('shareOpen.via')" /></span>
        </div>
        <div v-if="saveErr" class="note bad" role="alert" data-share-save-error>
          <Icon name="warning" :size="15" />
          <span class="ntext">{{ saveErr }}</span>
        </div>
        <div v-else-if="sameDrive" class="note ok">
          <Icon name="cloud" :size="15" />
          <span class="ntext">{{ $t('shareOpen.serverSide', { name: providerName }) }}</span>
        </div>
      </div>
    </div>
    <template v-if="phase === 'ready'" #footer>
      <span class="sum" data-share-summary>{{ summaryText }}</span>
      <span class="ld-spacer" />
      <span v-if="saveBlock && hasSelection" class="block ld-ellipsis" :title="saveBlock">{{ saveBlock }}</span>
      <Btn @click="open = false">{{ $t('common.cancel') }}</Btn>
      <Btn variant="primary" icon="download" :disabled="!!saveBlock" :loading="saving" data-share-save @click="save">{{ $t('shareOpen.save') }}</Btn>
    </template>
  </Modal>
  <DirPicker v-model:open="pickOpen" :title="$t('shareOpen.pickTitle')" :start="pickerStart" :ok-text="$t('shareOpen.saveHere')" @pick="(p) => (target = p)" />
</template>

<style scoped>
.sod { display: flex; flex-direction: column; gap: 12px; padding-top: 4px; min-height: 0; }
.linkbar { display: flex; align-items: flex-end; gap: 8px; }
.fld { display: flex; flex-direction: column; gap: 6px; min-width: 0; }
.fld.grow { flex: 1; }
.fld.pwd { width: 150px; flex: none; }
.lbl { font-size: 12px; font-weight: 500; color: var(--fg-2); }
.inbox { display: flex; align-items: center; gap: 8px; height: 34px; padding: 0 10px; border-radius: var(--radius-btn); border: 1px solid var(--border-strong); background: var(--surface); transition: border-color .12s, box-shadow .12s; }
.inbox:focus-within { border-color: var(--accent); box-shadow: 0 0 0 3px var(--accent-soft); }
.inbox.invalid { border-color: var(--warn); box-shadow: 0 0 0 3px var(--warn-soft); }
.lead { color: var(--fg-3); }
.in { flex: 1; min-width: 0; border: 0; outline: none; background: transparent; height: 100%; font-size: 13.5px; color: var(--fg); padding: 0; }
.in.mono { font-family: var(--font-mono); font-size: 13px; letter-spacing: .5px; }
.in.mono::placeholder { font-family: var(--font-ui); letter-spacing: 0; }
.go { height: 34px; flex: none; min-width: 72px; }
.go :deep(.spin) { flex: none; }
.pchip { width: 22px; height: 22px; border-radius: 6px; color: #fff; font-size: 10.5px; font-weight: 650; display: inline-flex; align-items: center; justify-content: center; flex: none; letter-spacing: 0; }
.pchip.sm { width: auto; min-width: 20px; height: 20px; padding: 0 4px; border-radius: 5px; font-size: 10px; white-space: nowrap; }
.multi { display: flex; align-items: center; gap: 8px; font-size: 12.5px; margin-top: -4px; }
.multi :deep(select) { flex: 1; min-width: 0; }

.info { display: flex; align-items: center; gap: 12px; padding: 10px 12px; border-radius: var(--radius-card); background: var(--surface-2); min-width: 0; }
.brand { width: 36px; height: 36px; border-radius: 10px; color: #fff; font-weight: 650; font-size: 13px; display: inline-flex; align-items: center; justify-content: center; flex: none; }
.itext { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 3px; }
.ititle { font-size: 14px; font-weight: 600; }
.imeta { font-size: 12px; color: var(--fg-2); display: flex; flex-wrap: wrap; gap: 2px 0; font-variant-numeric: tabular-nums; }
.dotsep { margin: 0 6px; color: var(--fg-3); }
.via { display: inline-flex; align-items: center; gap: 5px; font-size: 11.5px; color: var(--fg-2); background: var(--surface); border: 1px solid var(--line); border-radius: var(--radius-pill); padding: 2px 9px; white-space: nowrap; max-width: 200px; overflow: hidden; text-overflow: ellipsis; flex: none; }

.treebox { border: 1px solid var(--line); border-radius: var(--radius-card); height: min(284px, 34vh); flex: none; display: flex; flex-direction: column; overflow: hidden; background: var(--surface); }
.thead, .row { display: grid; grid-template-columns: 34px minmax(0, 1fr) 88px 128px; align-items: center; }
.thead { height: 32px; font-size: 12px; color: var(--fg-3); font-weight: 500; border-bottom: 1px solid var(--line); flex: none; background: var(--surface); }
.hsize, .size { text-align: right; padding-right: 16px; }
.rows { flex: 1; overflow: auto; padding: 2px 0 6px; }
.row { height: var(--row-h); font-size: 13px; border-radius: 0; }
.row:not(.aux):hover { background: var(--hover); }
.row.on { background: color-mix(in srgb, var(--accent-soft) 55%, transparent); }
.cb { display: flex; align-items: center; justify-content: center; }
.cb input { width: 15px; height: 15px; margin: 0; accent-color: var(--accent); cursor: pointer; }
.name { display: flex; align-items: center; gap: 6px; min-width: 0; cursor: default; height: 100%; }
.indent { width: calc(var(--d, 0) * 18px); flex: none; }
.chev { width: 18px; height: 18px; border: 0; background: none; padding: 0; color: var(--fg-3); display: inline-flex; align-items: center; justify-content: center; border-radius: 4px; flex: none; transition: transform .12s; }
.chev:hover { background: var(--press); color: var(--fg); }
.chev.open { transform: rotate(90deg); }
.chev.ph { visibility: hidden; }
.nm { min-width: 0; }
.size, .time { font-size: 12px; color: var(--fg-2); font-variant-numeric: tabular-nums; white-space: nowrap; overflow: hidden; }
.time { padding-right: 12px; }
.aux { color: var(--fg-2); font-size: 12.5px; }
.lnk { border: 0; background: none; color: var(--accent-ink); padding: 0 4px; font-size: 12.5px; white-space: nowrap; }
.lnk:hover { text-decoration: underline; }
.errtxt { color: var(--danger); font-size: 12px; min-width: 0; }
.empty { padding: 40px 16px; text-align: center; color: var(--fg-3); font-size: 13px; }

.state { flex: 1; display: flex; flex-direction: column; align-items: center; justify-content: center; text-align: center; gap: 6px; padding: 20px 24px; }
.sico { width: 52px; height: 52px; border-radius: 15px; background: var(--surface-2); color: var(--fg-2); display: flex; align-items: center; justify-content: center; margin-bottom: 6px; }
.sico.danger { background: var(--danger-soft); color: var(--danger); }
.sico.warn { background: var(--warn-soft); color: var(--warn); }
.stitle { font-size: 15px; font-weight: 600; }
.stext { font-size: 13px; color: var(--fg-2); max-width: 460px; line-height: 1.55; }
.sdetail { font-size: 12px; color: var(--fg-3); max-width: 460px; line-height: 1.5; }
.sact { display: flex; gap: 8px; margin-top: 10px; flex-wrap: wrap; justify-content: center; }
.skel { padding: 10px 12px; display: flex; flex-direction: column; gap: 2px; }
.loadmsg { display: flex; align-items: center; gap: 8px; font-size: 13px; color: var(--fg-2); padding: 2px 4px 8px; }
.skrow { display: grid; grid-template-columns: 22px 22px 1fr 80px; gap: 10px; align-items: center; height: var(--row-h); padding: 0 4px; }
.sk { display: block; height: 10px; border-radius: 5px; background: linear-gradient(90deg, var(--skeleton) 25%, var(--skeleton-hi) 50%, var(--skeleton) 75%); background-size: 200% 100%; animation: shimmer 1.4s linear infinite; }
.sk.sq { width: 14px; height: 14px; border-radius: 4px; }
.sk.short { width: 100%; }
@keyframes shimmer { from { background-position: 200% 0; } to { background-position: -200% 0; } }
.spin { display: inline-block; width: 15px; height: 15px; border-radius: 50%; border: 2px solid var(--fg-3); border-right-color: transparent; animation: spin .7s linear infinite; flex: none; }
.spin.sm { width: 12px; height: 12px; }
@keyframes spin { to { transform: rotate(360deg); } }

.dest { display: flex; flex-direction: column; gap: 8px; }
.drow { display: flex; align-items: center; gap: 8px; min-width: 0; }
.drow :deep(select) { width: auto; flex: none; }
.dl { font-size: 12.5px; color: var(--fg-2); white-space: nowrap; }
.dl.second { margin-left: 8px; }
.dpath { flex: 1; min-width: 0; height: 32px; display: flex; align-items: center; gap: 8px; padding: 0 10px; border: 1px solid var(--border-strong); border-radius: var(--radius-btn); background: var(--surface); text-align: left; color: var(--fg); }
.dpath:hover { background: var(--hover); }
.dchev { margin-left: auto; color: var(--fg-3); }
.note { display: flex; align-items: center; gap: 8px; padding: 8px 12px; border-radius: var(--radius-btn); background: var(--surface-2); color: var(--fg-2); font-size: 12.5px; line-height: 1.5; flex-wrap: wrap; }
.note.warn { background: var(--warn-soft); color: var(--warn); }
.note.warn .lnk { color: inherit; font-weight: 600; }
.note.bad { background: var(--danger-soft); color: var(--danger); }
.note.ok { color: var(--accent-ink); background: var(--accent-soft); }
.note .ld-icon { flex: none; }
.ntext { flex: 1; min-width: 200px; }
.vsel { display: inline-flex; align-items: center; gap: 6px; white-space: nowrap; }
.sum { font-size: 13px; color: var(--fg-2); font-variant-numeric: tabular-nums; white-space: nowrap; align-self: center; }
.block { font-size: 12px; color: var(--fg-3); max-width: 260px; align-self: center; }

@media (max-width: 760px) {
  .linkbar { flex-wrap: wrap; }
  .fld.grow { flex: 1 1 100%; }
  .fld.pwd { flex: 1; width: auto; }
  .thead, .row { grid-template-columns: 34px minmax(0, 1fr) 76px; }
  .htime, .time { display: none; }
  .via { display: none; }
  .drow { flex-wrap: wrap; }
  .dpath { flex: 1 1 100%; }
  .dl.second { margin-left: 0; }
  .block { display: none; }
}
</style>
