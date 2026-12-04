<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import PageHeader from '@/components/PageHeader.vue'
import EmptyState from '@/components/EmptyState.vue'
import Icon from '@/components/icons/Icon.vue'
import IconBtn from '@/components/ui/IconBtn.vue'
import Btn from '@/components/ui/Btn.vue'
import Modal from '@/components/ui/Modal.vue'
import TextField from '@/components/ui/TextField.vue'
import Select from '@/components/ui/Select.vue'
import Switch from '@/components/ui/Switch.vue'
import InfoTip from '@/components/ui/InfoTip.vue'
import Menu from '@/components/ui/Menu.vue'
import PathInput from '@/components/PathInput.vue'
import { Api } from '@/api/endpoints'
import type { Mount } from '@/api/types'
import { useSession } from '@/stores/session'
import { useEvents } from '@/stores/events'
import { useToast } from '@/stores/toast'
import { confirmDialog } from '@/lib/confirm'
import { normalizePath } from '@/lib/path'
import { formatSize } from '@/lib/format'
import { withReauth } from '@/lib/reauth'
import { errorText, t } from '@/i18n'

const session = useSession()
const events = useEvents()
const toast = useToast()
const mounts = ref<Mount[]>([])
const loading = ref(false)
const os = computed(() => (session.info?.os || '').toLowerCase())

async function load() {
  loading.value = true
  try {
    mounts.value = await Api.mounts()
  } catch (e) {
    toast.error(errorText(e))
  } finally {
    loading.value = false
  }
}
let off: (() => void) | null = null
onMounted(() => {
  void load()
  off = events.on('mount.status', (d) => {
    const m = mounts.value.find((x) => x.id === d?.id)
    if (m) Object.assign(m, d)
    else void load()
  })
})
onBeforeUnmount(() => off?.())

const form = reactive({ open: false, source: '/', mountpoint: '', cache: 'full', readOnly: false, busy: false, err: '' })
function openAdd() {
  Object.assign(form, { open: true, source: '/', mountpoint: '', cache: 'full', readOnly: false, err: '' })
}
const mountpointHint = computed(() => (os.value === 'windows' ? t('mounts.mpWindows') : os.value === 'darwin' ? t('mounts.mpMac') : t('mounts.mpLinux')))
async function create() {
  const src = normalizePath(form.source)
  if (!src) return (form.err = t('mounts.errSource'))
  form.busy = true
  form.err = ''
  try {
    await withReauth(() => Api.createMount({ source: src, mountpoint: form.mountpoint.trim(), cache_mode: form.cache, read_only: form.readOnly }))
    form.open = false
    await load()
  } catch (e) {
    form.err = errorText(e)
  } finally {
    form.busy = false
  }
}
async function unmount(m: Mount) {
  if (!(await confirmDialog({ title: t('mounts.unmountTitle'), message: t('mounts.unmountMsg', { mp: m.mountpoint }), okText: t('mounts.unmount'), danger: true }))) return
  try {
    await Api.removeMount(m.id)
    await load()
  } catch (e) {
    toast.error(errorText(e))
  }
}
async function free(m: Mount) {
  try {
    await Api.freeMount(m.id)
    toast.success(t('mounts.freed'))
    await load()
  } catch (e) {
    toast.error(errorText(e))
  }
}
function statusClass(s: string) {
  return s === 'mounted' || s === 'ok' ? 'success' : s === 'mounting' ? 'accent' : s === 'error' ? 'danger' : ''
}
</script>

<template>
  <div class="ld-page">
    <PageHeader :title="$t('nav.mounts')" :info="$t('mounts.info')">
      <IconBtn icon="refresh" :label="$t('files.refresh')" @click="load" />
      <Btn size="sm" variant="primary" icon="plus" @click="openAdd">{{ $t('mounts.add') }}</Btn>
    </PageHeader>
    <div v-if="loading && !mounts.length" class="state"><span class="spin" /></div>
    <EmptyState v-else-if="!mounts.length" icon="hard-drive" :title="$t('mounts.empty')" :text="$t('mounts.emptyHint')">
      <Btn variant="primary" icon="plus" @click="openAdd">{{ $t('mounts.add') }}</Btn>
    </EmptyState>
    <div v-else class="list">
      <div v-for="m in mounts" :key="m.id" class="item ld-card">
        <span class="micon"><Icon name="hard-drive" :size="20" /></span>
        <div class="main">
          <div class="r1">
            <span class="mp ld-mono ld-ellipsis" :title="m.mountpoint">{{ m.mountpoint }}</span>
            <span class="ld-badge" :class="statusClass(m.status)">{{ $t('mountStatus.' + m.status) }}</span>
          </div>
          <div class="r2 ld-mono ld-ellipsis">{{ m.source }}</div>
          <div class="r3">
            <span>{{ $t('mounts.cache') }}：{{ $t('cacheMode.' + m.cache_mode) }}</span>
            <span v-if="m.kind">{{ $t('mounts.kind') }}：{{ m.kind }}</span>
            <span v-if="m.read_only">{{ $t('storages.readOnly') }}</span>
            <span v-if="m.cache_used != null">{{ $t('mounts.cacheUsed') }}：{{ formatSize(m.cache_used) }}</span>
            <span v-if="m.pending_uploads" class="warn">{{ $t('mounts.pending', { n: m.pending_uploads }) }}</span>
          </div>
          <div v-if="m.error" class="errtxt">{{ m.error }}</div>
        </div>
        <Menu :items="[
          { label: $t('mounts.free'), icon: 'cloud', run: () => free(m) },
          { separator: true },
          { label: $t('mounts.unmount'), icon: 'close', danger: true, run: () => unmount(m) },
        ]" align="end"><IconBtn icon="more" :label="$t('common.more')" /></Menu>
      </div>
    </div>

    <Modal v-model:open="form.open" :title="$t('mounts.add')" :width="520">
      <form class="form" @submit.prevent="create">
        <PathInput v-model="form.source" :label="$t('mounts.source')" allow-root>
          <template #label><InfoTip :text="$t('mounts.sourceInfo')" /></template>
        </PathInput>
        <TextField v-model="form.mountpoint" :label="$t('mounts.mountpoint')" :placeholder="mountpointHint" mono>
          <template #label><InfoTip :text="$t('mounts.mountpointInfo')" /></template>
        </TextField>
        <div class="ld-field">
          <span class="ld-label">{{ $t('mounts.cache') }}<InfoTip :text="$t('mounts.cacheInfo')" :width="320" /></span>
          <Select v-model="form.cache" :options="['full', 'writes', 'off'].map((v) => ({ value: v, label: $t('cacheMode.' + v) }))" />
        </div>
        <label class="flag"><span>{{ $t('storages.readOnly') }}</span><Switch v-model="form.readOnly" /></label>
        <p v-if="form.err" class="err">{{ form.err }}</p>
      </form>
      <template #footer>
        <Btn @click="form.open = false">{{ $t('common.cancel') }}</Btn>
        <Btn variant="primary" :loading="form.busy" @click="create">{{ $t('mounts.mount') }}</Btn>
      </template>
    </Modal>
  </div>
</template>

<style scoped>
.list { display: flex; flex-direction: column; gap: 10px; }
.item { display: flex; gap: 12px; padding: 12px 14px; align-items: flex-start; }
.micon { width: 36px; height: 36px; border-radius: 9px; background: var(--bg-sunken); color: var(--text-2); display: inline-flex; align-items: center; justify-content: center; flex: none; }
.main { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 4px; }
.r1 { display: flex; align-items: center; gap: 8px; min-width: 0; }
.mp { font-weight: 600; font-size: 13.5px; }
.r2 { font-size: 12.5px; color: var(--text-2); }
.r3 { display: flex; flex-wrap: wrap; gap: 4px 14px; font-size: 12px; color: var(--text-2); }
.warn { color: var(--warning); }
.errtxt { color: var(--danger); font-size: 12.5px; }
.state { display: flex; justify-content: center; padding: 64px; }
.spin { width: 18px; height: 18px; border-radius: 50%; border: 2px solid var(--text-3); border-right-color: transparent; animation: spin .7s linear infinite; }
@keyframes spin { to { transform: rotate(360deg); } }
.form { display: flex; flex-direction: column; gap: 14px; }
.flag { display: flex; align-items: center; justify-content: space-between; font-size: 13.5px; }
.err { color: var(--danger); margin: 0; font-size: 13px; }
</style>
