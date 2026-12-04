<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import PageHeader from '@/components/PageHeader.vue'
import EmptyState from '@/components/EmptyState.vue'
import Icon from '@/components/icons/Icon.vue'
import IconBtn from '@/components/ui/IconBtn.vue'
import Btn from '@/components/ui/Btn.vue'
import Segmented from '@/components/ui/Segmented.vue'
import Progress from '@/components/ui/Progress.vue'
import Modal from '@/components/ui/Modal.vue'
import TextField from '@/components/ui/TextField.vue'
import Select from '@/components/ui/Select.vue'
import DirPicker from '@/components/DirPicker.vue'
import { Api } from '@/api/endpoints'
import type { Conflict, Task } from '@/api/types'
import { useTransfers } from '@/stores/transfers'
import { useToast } from '@/stores/toast'
import { filesRoute } from '@/router'
import { formatFullTime, formatSize, formatSpeed, formatTime, percent } from '@/lib/format'
import { parentPath } from '@/lib/path'
import { errorText } from '@/i18n'

const tr = useTransfers()
const toast = useToast()
const router = useRouter()
const tab = ref('active')
const loading = ref(false)
const expanded = ref<string | null>(null)

const filtered = computed(() => {
  if (tab.value === 'active') return tr.tasks.filter((x) => x.state === 'queued' || x.state === 'running')
  if (tab.value === 'done') return tr.tasks.filter((x) => x.state === 'done')
  if (tab.value === 'failed') return tr.tasks.filter((x) => x.state === 'failed' || x.state === 'canceled')
  return []
})

async function refresh() {
  loading.value = true
  try {
    await tr.refreshTasks()
  } catch (e) {
    toast.error(errorText(e))
  } finally {
    loading.value = false
  }
}
onMounted(refresh)

async function cancel(x: Task) {
  try {
    await Api.cancelTask(x.id)
    tr.upsertTask({ ...x, state: 'canceled' })
  } catch (e) {
    toast.error(errorText(e))
  }
}
async function retry(x: Task) {
  try {
    tr.upsertTask(await Api.retryTask(x.id))
  } catch (e) {
    toast.error(errorText(e))
  }
}

function progress(x: Task) {
  if (x.bytes_total > 0) return percent(x.bytes_done, x.bytes_total)
  return percent(x.files_done + x.files_skipped + x.files_failed, x.files_total)
}

// 从网址下载到存储（fetch_url）
const fetchOpen = ref(false)
const fetchURL = ref('')
const fetchDst = ref('')
const fetchConflict = ref<Conflict>('rename')
const pickOpen = ref(false)
const busy = ref(false)
async function createFetch() {
  busy.value = true
  try {
    tr.upsertTask(await Api.createTask({ kind: 'fetch_url', src: fetchURL.value.trim(), dst: fetchDst.value, conflict: fetchConflict.value }))
    fetchOpen.value = false
    fetchURL.value = ''
    tab.value = 'active'
  } catch (e) {
    toast.error(errorText(e))
  } finally {
    busy.value = false
  }
}
const urlValid = computed(() => /^https?:\/\/[^\s]+$/i.test(fetchURL.value.trim()))
</script>

<template>
  <div class="ld-page">
    <PageHeader :title="$t('nav.transfers')" :info="$t('transfers.info')">
      <Btn size="sm" icon="globe" @click="fetchOpen = true">{{ $t('transfers.fetchURL') }}</Btn>
      <IconBtn icon="refresh" :label="$t('files.refresh')" @click="refresh" />
    </PageHeader>
    <Segmented v-model="tab" class="tabs" :options="[
      { value: 'active', label: $t('transfers.active') + (tr.activeTasks.length ? ` ${tr.activeTasks.length}` : '') },
      { value: 'uploads', label: $t('transfers.uploads') + (tr.activeUploads.length ? ` ${tr.activeUploads.length}` : '') },
      { value: 'done', label: $t('transfers.done') },
      { value: 'failed', label: $t('transfers.failed') },
    ]" />

    <!-- 浏览器上传 -->
    <template v-if="tab === 'uploads'">
      <EmptyState v-if="!tr.uploads.length" icon="upload" :title="$t('transfers.noUploads')" :text="$t('transfers.noUploadsHint')" />
      <div v-else class="list">
        <div class="list-head"><span class="ld-spacer" /><Btn size="sm" variant="ghost" @click="tr.clearFinished()">{{ $t('transfers.clearFinished') }}</Btn></div>
        <div v-for="u in tr.uploads.slice().reverse()" :key="u.id" class="item">
          <Icon name="upload" :size="18" class="kicon" />
          <div class="main">
            <div class="r1">
              <span class="name ld-ellipsis" :title="u.path">{{ u.name }}</span>
              <span class="ld-badge" :class="u.state === 'done' ? 'success' : u.state === 'failed' ? 'danger' : ''">{{ $t('upload.state.' + u.state) }}</span>
            </div>
            <div class="r2 ld-ellipsis">{{ $t('transfers.to') }} {{ parentPath(u.path) }}</div>
            <Progress v-if="u.state === 'uploading' || u.state === 'queued'" :value="percent(u.loaded, u.size)" />
            <div class="r3">
              <span>{{ formatSize(u.loaded) }} / {{ formatSize(u.size) }}</span>
              <span v-if="u.speed">{{ formatSpeed(u.speed) }}</span>
              <span v-if="u.error" class="errtxt ld-ellipsis">{{ u.error }}</span>
            </div>
          </div>
          <div class="acts">
            <IconBtn v-if="u.state === 'uploading' || u.state === 'queued'" icon="close" :label="$t('common.cancel')" @click="tr.cancelUpload(u.id)" />
            <IconBtn v-else-if="u.state === 'failed' || u.state === 'canceled'" icon="refresh" :label="$t('common.retry')" @click="tr.retryUpload(u.id)" />
            <IconBtn v-else icon="folder" :label="$t('files.showInFolder')" @click="router.push(filesRoute(parentPath(u.path)))" />
          </div>
        </div>
      </div>
    </template>

    <!-- 服务端传输任务 -->
    <template v-else>
      <div v-if="loading && !tr.tasks.length" class="state"><span class="spin" /></div>
      <EmptyState v-else-if="!filtered.length" icon="transfer" :title="$t('transfers.empty')" />
      <div v-else class="list">
        <div v-for="x in filtered" :key="x.id" class="item" :class="{ open: expanded === x.id }">
          <Icon :name="x.spec.kind === 'delete' ? 'trash' : x.spec.kind === 'fetch_url' ? 'globe' : x.spec.kind === 'upload' ? 'upload' : x.spec.kind === 'download' ? 'download' : 'transfer'" :size="18" class="kicon" />
          <div class="main" @click="expanded = expanded === x.id ? null : x.id">
            <div class="r1">
              <span class="name">{{ $t('taskKind.' + x.spec.kind) }}</span>
              <span class="ld-badge" :class="x.state === 'done' ? 'success' : x.state === 'failed' ? 'danger' : x.state === 'running' ? 'accent' : ''">{{ $t('taskState.' + x.state) }}</span>
              <span v-if="x.source && x.source !== 'web'" class="ld-badge">{{ $t('source.' + x.source) }}</span>
            </div>
            <div class="r2 ld-ellipsis" :title="`${x.spec.src} → ${x.spec.dst}`">
              <span class="ld-mono">{{ x.spec.src }}</span><template v-if="x.spec.dst"> <Icon name="arrow-right" :size="12" class="arrow" /> <span class="ld-mono">{{ x.spec.dst }}</span></template>
            </div>
            <Progress v-if="x.state === 'running' || x.state === 'queued'" :value="progress(x)" :state="x.state" />
            <div class="r3">
              <span>{{ $t('transfers.files', { done: x.files_done, total: x.files_total }) }}</span>
              <span v-if="x.bytes_total">{{ formatSize(x.bytes_done) }} / {{ formatSize(x.bytes_total) }}</span>
              <span v-if="x.state === 'running' && x.speed">{{ formatSpeed(x.speed) }}</span>
              <span v-if="x.files_skipped">{{ $t('transfers.skipped', { n: x.files_skipped }) }}</span>
              <span v-if="x.files_failed" class="errtxt">{{ $t('transfers.failedN', { n: x.files_failed }) }}</span>
              <span class="ld-faint">{{ formatTime(x.created) }}</span>
            </div>
            <div v-if="expanded === x.id" class="detail" @click.stop>
              <div v-if="x.error" class="errtxt">{{ x.error }}</div>
              <div class="kv"><span>ID</span><span class="ld-mono">{{ x.id }}</span></div>
              <div class="kv"><span>{{ $t('transfers.created') }}</span><span>{{ formatFullTime(x.created) }}</span></div>
              <div v-if="x.finished" class="kv"><span>{{ $t('transfers.finished') }}</span><span>{{ formatFullTime(x.finished) }}</span></div>
              <div v-if="x.spec.conflict" class="kv"><span>{{ $t('files.conflict') }}</span><span>{{ $t('conflict.' + x.spec.conflict) }}</span></div>
              <div v-if="x.failures?.length" class="fails">
                <div v-for="f in x.failures" :key="f.path" class="fail"><span class="ld-mono ld-ellipsis">{{ f.path }}</span><span class="errtxt">{{ f.error }}</span></div>
              </div>
            </div>
          </div>
          <div class="acts">
            <IconBtn v-if="x.state === 'running' || x.state === 'queued'" icon="close" :label="$t('common.cancel')" @click="cancel(x)" />
            <IconBtn v-if="x.state === 'failed' || x.state === 'canceled'" icon="refresh" :label="$t('common.retry')" @click="retry(x)" />
          </div>
        </div>
      </div>
    </template>

    <Modal v-model:open="fetchOpen" :title="$t('transfers.fetchURL')" :width="480">
      <div class="form">
        <TextField v-model="fetchURL" label="URL" placeholder="https://" mono />
        <div class="ld-field">
          <span class="ld-label">{{ $t('transfers.saveTo') }}</span>
          <div class="ld-row">
            <input class="pathbox ld-mono" :value="fetchDst || $t('transfers.chooseDir')" readonly @click="pickOpen = true" />
            <Btn size="sm" @click="pickOpen = true">{{ $t('common.choose') }}</Btn>
          </div>
        </div>
        <div class="ld-field">
          <span class="ld-label">{{ $t('files.conflict') }}</span>
          <Select v-model="fetchConflict" :options="(['rename', 'overwrite', 'skip', 'error'] as const).map((v) => ({ value: v, label: $t('conflict.' + v) }))" />
        </div>
      </div>
      <template #footer>
        <Btn @click="fetchOpen = false">{{ $t('common.cancel') }}</Btn>
        <Btn variant="primary" :loading="busy" :disabled="!urlValid || !fetchDst" @click="createFetch">{{ $t('transfers.start') }}</Btn>
      </template>
    </Modal>
    <DirPicker v-model:open="pickOpen" :title="$t('transfers.saveTo')" @pick="(p) => (fetchDst = p)" />
  </div>
</template>

<style scoped>
.tabs { margin-bottom: 14px; max-width: 100%; overflow-x: auto; }
.list { display: flex; flex-direction: column; border: 1px solid var(--border); border-radius: var(--radius-l); overflow: hidden; }
.list-head { display: flex; padding: 6px 8px; border-bottom: 1px solid var(--border); }
.item { display: flex; gap: 12px; padding: 12px 14px; border-bottom: 1px solid var(--border); align-items: flex-start; }
.item:last-child { border-bottom: 0; }
.kicon { color: var(--text-2); margin-top: 2px; flex: none; }
.main { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 5px; cursor: default; }
.r1 { display: flex; align-items: center; gap: 8px; min-width: 0; }
.name { font-weight: 500; min-width: 0; }
.r2 { font-size: 12.5px; color: var(--text-2); }
.arrow { display: inline-block; vertical-align: middle; color: var(--text-3); }
.r3 { display: flex; flex-wrap: wrap; gap: 4px 14px; font-size: 12px; color: var(--text-2); }
.errtxt { color: var(--danger); font-size: 12.5px; }
.acts { display: flex; gap: 2px; flex: none; }
.detail { margin-top: 6px; padding: 10px 12px; background: var(--bg-soft); border-radius: var(--radius-m); display: flex; flex-direction: column; gap: 4px; font-size: 12.5px; }
.kv { display: flex; gap: 12px; } .kv > span:first-child { color: var(--text-3); width: 80px; flex: none; }
.fails { max-height: 200px; overflow: auto; margin-top: 4px; display: flex; flex-direction: column; gap: 3px; }
.fail { display: flex; gap: 10px; } .fail > span:first-child { flex: 1; min-width: 0; }
.state { display: flex; justify-content: center; padding: 64px; }
.spin { width: 18px; height: 18px; border-radius: 50%; border: 2px solid var(--text-3); border-right-color: transparent; animation: spin .7s linear infinite; }
@keyframes spin { to { transform: rotate(360deg); } }
.form { display: flex; flex-direction: column; gap: 14px; }
.pathbox { flex: 1; min-width: 0; height: 34px; border: 1px solid var(--border-strong); border-radius: var(--radius-m); background: var(--bg-soft); padding: 0 10px; cursor: pointer; }
</style>
