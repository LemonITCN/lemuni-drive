<script setup lang="ts">
// 侧栏「存储」分组（docs/design.md §2）：每个存储一张小卡片——品牌色方块、名称、容量条或「N 个存储桶」、状态徽标；
// 末尾「添加存储」虚线按钮。点卡片：当前标签转到该存储上次打开的目录；⌘ / Ctrl 点击在新标签打开。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import Icon from '@/components/icons/Icon.vue'
import { Api } from '@/api/endpoints'
import type { Entry, Quota } from '@/api/types'
import { filesRoute } from '@/router'
import { topName } from '@/lib/path'
import { abbrev, brandColor } from '@/lib/brand'
import { formatSize, percent } from '@/lib/format'
import { isAccountDriver } from '@/lib/fileList'
import { putCached } from '@/lib/dirCache'
import { isZh, t } from '@/i18n'
import { useStorages } from '@/stores/storages'
import { useTabs } from '@/stores/tabs'
import { useEvents } from '@/stores/events'

const emit = defineEmits<{ navigated: [] }>()
const route = useRoute()
const router = useRouter()
const storages = useStorages()
const tabs = useTabs()
const events = useEvents()

const roots = ref<Entry[]>([])
const loaded = ref(false)
const quotas = ref<Record<string, Quota | null>>({})
const buckets = ref<Record<string, number | null>>({})

async function load() {
  try {
    const r = await Api.list('/', { limit: 500 })
    roots.value = r.items
    putCached('/', r.items, r.next_cursor)
    tabs.forgetStorages(r.items.map((e) => e.name))
    for (const e of r.items) extras(e)
  } catch {
    /* 侧栏读不到时保持上次内容；文件页里会显示具体错误 */
  } finally {
    loaded.value = true
  }
}

function extras(e: Entry) {
  if (e.kind !== 'storage' || e.status === 'auth_expired' || e.status === 'disabled') return
  if (isAccountDriver(e.driver)) {
    if (e.name in buckets.value) return
    buckets.value[e.name] = null
    Api.list(e.path, { limit: 1000 }).then((r) => {
      buckets.value[e.name] = r.items.length
      putCached(e.path, r.items, r.next_cursor)
    }).catch(() => {})
    return
  }
  if (e.name in quotas.value) return
  quotas.value[e.name] = null
  Api.quota(e.path).then((q) => (quotas.value[e.name] = q)).catch(() => {})
}

const current = computed(() => (route.name === 'files' ? topName(tabs.focused.path).toLowerCase() : ''))

function driverName(id?: string) {
  const d = storages.driver(id)
  return d ? (isZh() ? d.name : d.name_en || d.name) : id || ''
}
function sub(e: Entry): string {
  if (e.kind === 'remote') return t('files.remoteServer')
  const b = buckets.value[e.name]
  if (isAccountDriver(e.driver) && b != null) return t('browser.buckets', { n: b })
  const q = quotas.value[e.name]
  if (q && q.total > 0) return t('browser.usedOf', { used: formatSize(q.used), total: formatSize(q.total) })
  return driverName(e.driver)
}
function quotaPct(e: Entry) {
  const q = quotas.value[e.name]
  return q && q.total > 0 ? percent(q.used, q.total) : -1
}

function openStorage(e: Entry, ev: MouseEvent) {
  const target = tabs.storageTarget(e.name)
  if (ev.metaKey || ev.ctrlKey) tabs.openTab(target)
  else tabs.navigate(target)
  emit('navigated')
  if (route.name !== 'files') void router.push(filesRoute(target))
}

let off: (() => void) | null = null
onMounted(() => {
  void load()
  off = events.on('storage.status', () => void load())
})
onBeforeUnmount(() => off?.())
// 存储增删改后（存储页刷新了 storages 仓库）重新读
watch(() => storages.items.map((s) => `${s.id}:${s.name}:${s.status}:${s.disabled}`).join('|'), (now, before) => {
  if (before !== undefined && now !== before) {
    quotas.value = {}
    buckets.value = {}
    void load()
  }
})
</script>

<template>
  <div class="sgroup" :aria-label="$t('browser.storages')">
    <div class="ghead">{{ $t('browser.storages') }}</div>
    <template v-if="!loaded && !roots.length">
      <div v-for="i in 3" :key="i" class="scard sk-card"><span class="sq sk" /><span class="sk sk-line" /></div>
    </template>
    <button v-for="e in roots" :key="e.path" type="button" class="scard" :class="{ on: current === e.name.toLowerCase() }" :title="e.name" :data-storage="e.name"
      @click="openStorage(e, $event)">
      <span class="sq" :style="{ background: brandColor(e.kind === 'remote' ? 'lemuni' : e.driver, e.name) }">
        <Icon v-if="e.kind === 'remote'" name="server" :size="15" />
        <template v-else>{{ abbrev(e.name) }}</template>
      </span>
      <span class="body">
        <span class="nm-row">
          <span class="nm">{{ e.name }}</span>
          <span v-if="e.status === 'auth_expired'" class="warnb" :title="$t('status.auth_expired')"><Icon name="key" :size="11" /></span>
          <span v-else-if="e.status && e.status !== 'ok' && e.status !== 'disabled'" class="errb" :title="$t('status.' + e.status)"><Icon name="warning" :size="11" /></span>
        </span>
        <span class="sub">{{ e.status === 'auth_expired' ? $t('status.auth_expired') : sub(e) }}</span>
        <span v-if="quotaPct(e) >= 0" class="bar"><span :style="{ width: quotaPct(e) + '%' }" :class="{ high: quotaPct(e) > 90 }" /></span>
      </span>
    </button>
    <button type="button" class="add" :title="$t('browser.addStorage')" data-add-storage @click="router.push({ name: 'storages', query: { add: '1' } }); emit('navigated')">
      <Icon name="plus" :size="15" /><span class="label">{{ $t('browser.addStorage') }}</span>
    </button>
  </div>
</template>

<style scoped>
.sgroup { display: flex; flex-direction: column; gap: 4px; }
.ghead { font-size: 11.5px; font-weight: 600; color: var(--fg-3); padding: 6px 8px 4px; letter-spacing: .3px; }
.scard { display: flex; align-items: center; gap: 10px; width: 100%; padding: var(--side-card-pad) 10px; border: 1px solid transparent; border-radius: var(--radius-card); background: transparent; text-align: left; color: var(--fg); min-width: 0; }
.scard:hover { background: var(--hover); }
.scard.on { background: var(--surface); border-color: var(--line); box-shadow: var(--shadow-soft); }
.sq { width: 32px; height: 32px; border-radius: 9px; flex: none; color: #fff; font-size: 12px; font-weight: 650; display: inline-flex; align-items: center; justify-content: center; letter-spacing: .3px; }
.body { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 2px; }
.nm-row { display: flex; align-items: center; gap: 6px; min-width: 0; }
.nm { font-size: 13px; font-weight: 550; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.sub { font-size: 11.5px; color: var(--fg-3); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-variant-numeric: tabular-nums; }
.scard.on .sub { color: var(--fg-2); }
.warnb, .errb { width: 16px; height: 16px; border-radius: 5px; display: inline-flex; align-items: center; justify-content: center; flex: none; }
.warnb { background: var(--warn-soft); color: var(--warn); }
.errb { background: var(--danger-soft); color: var(--danger); }
.bar { height: 3px; border-radius: 3px; background: var(--line); overflow: hidden; margin-top: 2px; }
.bar span { display: block; height: 100%; background: var(--accent); border-radius: 3px; }
.bar span.high { background: var(--warn); }
.add { display: flex; align-items: center; justify-content: center; gap: 6px; height: 36px; margin-top: 4px; border: 1px dashed color-mix(in srgb, var(--line) 50%, var(--fg-3)); border-radius: var(--radius-card); background: transparent; color: var(--fg-2); font-size: 12.5px; }
.add:hover { border-color: var(--accent); color: var(--accent-ink); background: var(--accent-soft); }
.sk-card { pointer-events: none; }
.sk { background: var(--skeleton); }
.sk-line { height: 10px; flex: 1; border-radius: 5px; }
@media (max-width: 1100px) and (min-width: 761px) {
  .ghead, .body, .add .label { display: none; }
  .scard { justify-content: center; padding: 6px 0; }
  .add { height: 32px; }
}
</style>
