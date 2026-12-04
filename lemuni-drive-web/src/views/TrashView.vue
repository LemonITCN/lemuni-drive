<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import PageHeader from '@/components/PageHeader.vue'
import EmptyState from '@/components/EmptyState.vue'
import Icon from '@/components/icons/Icon.vue'
import IconBtn from '@/components/ui/IconBtn.vue'
import Btn from '@/components/ui/Btn.vue'
import Select from '@/components/ui/Select.vue'
import Checkbox from '@/components/ui/Checkbox.vue'
import { Api } from '@/api/endpoints'
import type { TrashItem } from '@/api/types'
import { useStorages } from '@/stores/storages'
import { useToast } from '@/stores/toast'
import { confirmDialog } from '@/lib/confirm'
import { baseName, parentPath } from '@/lib/path'
import { fileIcon } from '@/lib/filetype'
import { formatSize, formatTime } from '@/lib/format'
import { errorText, t } from '@/i18n'

const storages = useStorages()
const toast = useToast()
const items = ref<TrashItem[]>([])
const cursor = ref<string | undefined>()
const storage = ref('')
const loading = ref(false)
const selected = ref<string[]>([])

const storageOptions = computed(() => [{ value: '', label: t('trash.allStorages') }, ...storages.items.map((s) => ({ value: s.name, label: s.name }))])

async function load(more = false) {
  loading.value = true
  try {
    const r = await Api.trash({ storage: storage.value || undefined, limit: 200, cursor: more ? cursor.value : undefined })
    items.value = more ? items.value.concat(r.items) : r.items
    cursor.value = r.next_cursor
    if (!more) selected.value = []
  } catch (e) {
    toast.error(errorText(e))
  } finally {
    loading.value = false
  }
}
onMounted(() => {
  void storages.ensure().catch(() => {})
  void load()
})
watch(storage, () => load())

function toggle(id: string) {
  const i = selected.value.indexOf(id)
  if (i >= 0) selected.value.splice(i, 1)
  else selected.value.push(id)
}
const targets = (one?: TrashItem) => (one ? [one] : items.value.filter((x) => selected.value.includes(x.id)))

async function restore(one?: TrashItem) {
  let ok = 0
  for (const x of targets(one)) {
    try {
      await Api.restoreTrash(x.id, 'rename')
      ok++
    } catch (e) {
      toast.error(`${baseName(x.path)}：${errorText(e)}`)
    }
  }
  if (ok) toast.success(t('trash.restored', { n: ok }))
  await load()
}

async function purge(one?: TrashItem) {
  const list = targets(one)
  if (!list.length) return
  const yes = await confirmDialog({ title: t('trash.purgeTitle'), message: t('trash.purgeMsg', { n: list.length }), danger: true, okText: t('trash.purge') })
  if (!yes) return
  for (const x of list) {
    try {
      await Api.purgeTrash(x.id)
    } catch (e) {
      toast.error(`${baseName(x.path)}：${errorText(e)}`)
    }
  }
  await load()
}
</script>

<template>
  <div class="ld-page">
    <PageHeader :title="$t('nav.trash')" :info="$t('trash.info')">
      <Select v-model="storage" size="sm" :options="storageOptions" class="sel" />
      <IconBtn icon="refresh" :label="$t('files.refresh')" @click="load()" />
    </PageHeader>
    <div v-if="selected.length" class="selbar">
      <span>{{ $t('files.selected', { n: selected.length }) }}</span>
      <span class="ld-spacer" />
      <Btn size="sm" icon="restore" @click="restore()">{{ $t('trash.restore') }}</Btn>
      <Btn size="sm" variant="danger" icon="trash" @click="purge()">{{ $t('trash.purge') }}</Btn>
    </div>
    <div v-if="loading && !items.length" class="state"><span class="spin" /></div>
    <EmptyState v-else-if="!items.length" icon="trash" :title="$t('trash.empty')" />
    <div v-else class="ld-card wrap">
      <table class="ld-table">
        <thead>
          <tr>
            <th class="w-check"><Checkbox :model-value="selected.length === items.length" :indeterminate="selected.length > 0 && selected.length < items.length" @update:model-value="(v) => (selected = v ? items.map((x) => x.id) : [])" /></th>
            <th>{{ $t('files.name') }}</th>
            <th class="hide-sm">{{ $t('trash.from') }}</th>
            <th class="hide-sm">{{ $t('files.size') }}</th>
            <th>{{ $t('trash.deletedAt') }}</th>
            <th class="hide-md">{{ $t('trash.deletedBy') }}</th>
            <th class="hide-md">{{ $t('trash.expires') }}</th>
            <th />
          </tr>
        </thead>
        <tbody>
          <tr v-for="x in items" :key="x.id">
            <td class="w-check"><Checkbox :model-value="selected.includes(x.id)" @update:model-value="toggle(x.id)" /></td>
            <td><span class="nm"><Icon :name="fileIcon({ name: baseName(x.path), is_dir: x.is_dir })" :size="17" class="ld-faint" /><span class="ld-ellipsis">{{ baseName(x.path) }}</span></span></td>
            <td class="hide-sm ld-mono ld-muted path ld-ellipsis" :title="x.path">{{ parentPath(x.path) }}</td>
            <td class="hide-sm ld-muted">{{ x.is_dir ? '—' : formatSize(x.size) }}</td>
            <td class="ld-muted nowrap">{{ formatTime(x.deleted_at) }}</td>
            <td class="hide-md ld-muted">{{ x.deleted_by }}<span v-if="x.source" class="ld-badge src">{{ $t('source.' + x.source) }}</span></td>
            <td class="hide-md ld-muted nowrap">{{ formatTime(x.expires_at) }}</td>
            <td class="acts">
              <IconBtn icon="restore" :label="$t('trash.restore')" @click="restore(x)" />
              <IconBtn icon="trash" :label="$t('trash.purge')" @click="purge(x)" />
            </td>
          </tr>
        </tbody>
      </table>
      <div v-if="cursor" class="more"><Btn size="sm" variant="ghost" :loading="loading" @click="load(true)">{{ $t('files.loadMore') }}</Btn></div>
    </div>
  </div>
</template>

<style scoped>
.sel { width: 180px; }
.selbar { display: flex; align-items: center; gap: 8px; padding: 8px 12px; background: var(--select-bg); border-radius: var(--radius-m); margin-bottom: 12px; font-size: 13px; }
.wrap { overflow-x: auto; }
.w-check { width: 36px; }
.nm { display: flex; align-items: center; gap: 8px; min-width: 0; max-width: 360px; }
.path { max-width: 260px; }
.nowrap { white-space: nowrap; }
.src { margin-left: 6px; }
.acts { white-space: nowrap; text-align: right; width: 80px; }
.more { display: flex; justify-content: center; padding: 8px; }
.state { display: flex; justify-content: center; padding: 64px; }
.spin { width: 18px; height: 18px; border-radius: 50%; border: 2px solid var(--text-3); border-right-color: transparent; animation: spin .7s linear infinite; }
@keyframes spin { to { transform: rotate(360deg); } }
@media (max-width: 1000px) { .hide-md { display: none; } }
@media (max-width: 760px) { .hide-sm { display: none; } .sel { width: 130px; } }
</style>
