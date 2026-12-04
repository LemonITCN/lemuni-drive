<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import PageHeader from '@/components/PageHeader.vue'
import EmptyState from '@/components/EmptyState.vue'
import Icon from '@/components/icons/Icon.vue'
import IconBtn from '@/components/ui/IconBtn.vue'
import Btn from '@/components/ui/Btn.vue'
import Modal from '@/components/ui/Modal.vue'
import TextField from '@/components/ui/TextField.vue'
import Select from '@/components/ui/Select.vue'
import Switch from '@/components/ui/Switch.vue'
import Segmented from '@/components/ui/Segmented.vue'
import InfoTip from '@/components/ui/InfoTip.vue'
import Menu from '@/components/ui/Menu.vue'
import CronEditor from '@/components/CronEditor.vue'
import PathInput from '@/components/PathInput.vue'
import { Api } from '@/api/endpoints'
import type { Job, JobKind, JobRun } from '@/api/types'
import { useToast } from '@/stores/toast'
import { useSession } from '@/stores/session'
import { confirmDialog } from '@/lib/confirm'
import { parseCron } from '@/lib/cron'
import { normalizePath } from '@/lib/path'
import { formatFullTime, formatSize, formatTime } from '@/lib/format'
import { errorText, t } from '@/i18n'

const toast = useToast()
const session = useSession()
const jobs = ref<Job[]>([])
const loading = ref(false)

async function load() {
  loading.value = true
  try {
    jobs.value = await Api.jobs()
  } catch (e) {
    toast.error(errorText(e))
  } finally {
    loading.value = false
  }
}
onMounted(load)

function schedule(j: Job) {
  if (j.cron) return j.cron
  if (j.interval) return t('jobs.every', { n: humanInterval(j.interval) })
  return '—'
}
function humanInterval(s: number) {
  if (s % 86400 === 0) return t('jobs.days', { n: s / 86400 })
  if (s % 3600 === 0) return t('jobs.hours', { n: s / 3600 })
  return t('jobs.minutes', { n: Math.round(s / 60) })
}

async function toggleEnabled(j: Job, v: boolean) {
  try {
    const r = await Api.updateJob(j.id, { enabled: v })
    Object.assign(j, r || { enabled: v })
  } catch (e) {
    toast.error(errorText(e))
  }
}
async function runNow(j: Job) {
  try {
    await Api.runJob(j.id)
    toast.success(t('jobs.started', { name: j.name }))
    setTimeout(load, 1500)
  } catch (e) {
    toast.error(errorText(e))
  }
}
async function remove(j: Job) {
  if (!(await confirmDialog({ title: t('jobs.deleteTitle'), message: t('jobs.deleteMsg', { name: j.name }), danger: true, okText: t('common.delete') }))) return
  try {
    await Api.deleteJob(j.id)
    await load()
  } catch (e) {
    toast.error(errorText(e))
  }
}

// ---- 编辑 ----
const editor = reactive({ open: false, id: 0, busy: false, err: '' })
const scheduleMode = ref<'cron' | 'interval'>('cron')
const intervalValue = ref(60)
const intervalUnit = ref(60)
const form = ref<Partial<Job> & { includeText: string; excludeText: string; minMB: string; maxMB: string }>(blank())
function blank() {
  return { name: '', kind: 'copy' as JobKind, src: '', dst: '', enabled: true, cron: '0 2 * * *', conflict: 'skip' as const, includeText: '', excludeText: '', minMB: '', maxMB: '', modified_within_hours: 0, mirror: false, keep_count: 7, keep_days: 0, delete_source: false }
}
function openEditor(j?: Job) {
  editor.id = j?.id || 0
  editor.err = ''
  form.value = j
    ? { ...blank(), ...j, includeText: (j.include || []).join('\n'), excludeText: (j.exclude || []).join('\n'), minMB: j.min_size ? String(j.min_size / 1048576) : '', maxMB: j.max_size ? String(j.max_size / 1048576) : '' }
    : blank()
  scheduleMode.value = j?.interval && !j.cron ? 'interval' : 'cron'
  if (j?.interval) {
    const unit = j.interval % 86400 === 0 ? 86400 : j.interval % 3600 === 0 ? 3600 : 60
    intervalUnit.value = unit
    intervalValue.value = j.interval / unit
  }
  editor.open = true
}
const isUpload = computed(() => form.value.kind === 'upload')
function lines(s: string) {
  return s.split(/[\n,]/).map((x) => x.trim()).filter(Boolean)
}
async function save() {
  const f = form.value
  editor.err = ''
  if (!f.name?.trim()) return (editor.err = t('jobs.errName'))
  if (!f.src?.trim() || (!isUpload.value && !normalizePath(f.src))) return (editor.err = t('jobs.errSrc'))
  if (!f.dst?.trim() || !normalizePath(f.dst) || f.dst === '/') return (editor.err = t('jobs.errDst'))
  if (scheduleMode.value === 'cron' && !parseCron(f.cron || '')) return (editor.err = t('cron.invalid'))
  const body: Partial<Job> = {
    name: f.name.trim(),
    kind: f.kind,
    src: isUpload.value ? f.src.trim() : normalizePath(f.src)!,
    dst: normalizePath(f.dst)!,
    enabled: f.enabled,
    cron: scheduleMode.value === 'cron' ? f.cron!.trim() : '',
    interval: scheduleMode.value === 'interval' ? Math.max(60, Math.round(intervalValue.value * intervalUnit.value)) : 0,
    conflict: f.conflict,
    include: lines(f.includeText),
    exclude: lines(f.excludeText),
    min_size: f.minMB ? Math.round(Number(f.minMB) * 1048576) : 0,
    max_size: f.maxMB ? Math.round(Number(f.maxMB) * 1048576) : 0,
    modified_within_hours: Number(f.modified_within_hours) || 0,
    mirror: f.kind === 'sync' ? !!f.mirror : false,
    keep_count: f.kind === 'backup' ? Number(f.keep_count) || 0 : 0,
    keep_days: f.kind === 'backup' ? Number(f.keep_days) || 0 : 0,
    delete_source: f.kind === 'upload' ? !!f.delete_source : false,
  }
  editor.busy = true
  try {
    if (editor.id) await Api.updateJob(editor.id, body)
    else await Api.createJob(body)
    editor.open = false
    await load()
  } catch (e) {
    editor.err = errorText(e)
  } finally {
    editor.busy = false
  }
}

// ---- 运行记录 ----
const runs = reactive({ open: false, job: null as Job | null, items: [] as JobRun[], cursor: '' as string | undefined, loading: false, expanded: 0 })
async function openRuns(j: Job) {
  runs.job = j
  runs.items = []
  runs.cursor = undefined
  runs.open = true
  await loadRuns()
}
async function loadRuns(more = false) {
  if (!runs.job) return
  runs.loading = true
  try {
    const r = await Api.jobRuns(runs.job.id, more ? runs.cursor : undefined)
    runs.items = more ? runs.items.concat(r.items) : r.items
    runs.cursor = r.next_cursor
  } catch (e) {
    toast.error(errorText(e))
  } finally {
    runs.loading = false
  }
}
function duration(r: JobRun) {
  if (!r.finished) return ''
  const s = Math.max(0, Math.round((new Date(r.finished).getTime() - new Date(r.started).getTime()) / 1000))
  return s < 60 ? `${s}s` : s < 3600 ? `${Math.floor(s / 60)}m ${s % 60}s` : `${Math.floor(s / 3600)}h ${Math.floor((s % 3600) / 60)}m`
}
</script>

<template>
  <div class="ld-page">
    <PageHeader :title="$t('nav.jobs')" :info="$t('jobs.info')">
      <Btn size="sm" variant="primary" icon="plus" @click="openEditor()">{{ $t('jobs.add') }}</Btn>
    </PageHeader>
    <div v-if="loading && !jobs.length" class="state"><span class="spin" /></div>
    <EmptyState v-else-if="!jobs.length" icon="calendar" :title="$t('jobs.empty')" :text="$t('jobs.emptyHint')">
      <Btn variant="primary" icon="plus" @click="openEditor()">{{ $t('jobs.add') }}</Btn>
    </EmptyState>
    <div v-else class="jobs">
      <div v-for="j in jobs" :key="j.id" class="job ld-card" :class="{ off: !j.enabled }">
        <div class="top">
          <span class="kind ld-badge accent">{{ $t('jobKind.' + j.kind) }}</span>
          <span class="name ld-ellipsis">{{ j.name }}</span>
          <span class="ld-spacer" />
          <Switch :model-value="j.enabled" :aria-label="$t('jobs.enabled')" @update:model-value="(v) => toggleEnabled(j, v)" />
          <Menu :items="[
            { label: $t('jobs.runNow'), icon: 'play', run: () => runNow(j) },
            { label: $t('jobs.runs'), icon: 'history', run: () => openRuns(j) },
            { label: $t('common.edit'), icon: 'edit', run: () => openEditor(j) },
            { separator: true },
            { label: $t('common.delete'), icon: 'trash', danger: true, run: () => remove(j) },
          ]" align="end"><IconBtn icon="more" :label="$t('common.more')" /></Menu>
        </div>
        <div class="paths ld-mono">
          <span class="ld-ellipsis" :title="j.src">{{ j.src }}</span>
          <Icon name="arrow-right" :size="13" class="ld-faint" />
          <span class="ld-ellipsis" :title="j.dst">{{ j.dst }}</span>
        </div>
        <div class="meta">
          <span><Icon name="clock" :size="13" /> <span class="ld-mono">{{ schedule(j) }}</span></span>
          <span v-if="j.next_run && j.enabled">{{ $t('jobs.next') }} {{ formatTime(j.next_run) }}</span>
          <span v-if="j.last_run">
            {{ $t('jobs.last') }} {{ formatTime(j.last_run) }}
            <span v-if="j.last_state" class="ld-badge" :class="j.last_state === 'done' ? 'success' : j.last_state === 'failed' ? 'danger' : ''">{{ $t('taskState.' + j.last_state) }}</span>
          </span>
        </div>
      </div>
    </div>

    <!-- 编辑器 -->
    <Modal v-model:open="editor.open" :title="editor.id ? $t('jobs.edit') : $t('jobs.add')" :width="620">
      <form class="ld-form" @submit.prevent="save">
        <TextField v-model="form.name!" :label="$t('jobs.name')" class="full" />
        <div class="ld-field full">
          <span class="ld-label">{{ $t('jobs.kind') }}<InfoTip :text="$t('jobs.kindInfo')" :width="340" /></span>
          <Segmented v-model="form.kind!" :options="(['copy', 'sync', 'backup', 'upload'] as const).map((k) => ({ value: k, label: $t('jobKind.' + k) }))" />
        </div>
        <TextField v-if="isUpload" v-model="form.src!" :label="$t('jobs.hostSrc')" placeholder="/var/log/app/*.log" mono class="full">
          <template #label><InfoTip :text="session.localOwner || session.isAdmin ? $t('jobs.hostSrcInfo') : $t('jobs.hostSrcAdmin')" /></template>
        </TextField>
        <PathInput v-else v-model="form.src!" :label="$t('jobs.src')" class="full" />
        <PathInput v-model="form.dst!" :label="$t('jobs.dst')" class="full" />
        <div class="ld-field full">
          <span class="ld-label">{{ $t('jobs.schedule') }}</span>
          <Segmented v-model="scheduleMode" :options="[{ value: 'cron', label: 'cron' }, { value: 'interval', label: $t('jobs.interval') }]" class="mb" />
          <CronEditor v-if="scheduleMode === 'cron'" v-model="form.cron!" />
          <div v-else class="ld-row">
            <input v-model.number="intervalValue" type="number" min="1" class="ld-select num" />
            <Select v-model="intervalUnit" :options="[{ value: 60, label: $t('jobs.unitMin') }, { value: 3600, label: $t('jobs.unitHour') }, { value: 86400, label: $t('jobs.unitDay') }]" class="unit" />
          </div>
        </div>
        <div v-if="form.kind !== 'sync'" class="ld-field">
          <span class="ld-label">{{ $t('files.conflict') }}</span>
          <Select v-model="form.conflict!" :options="(['skip', 'overwrite', 'rename', 'error'] as const).map((v) => ({ value: v, label: $t('conflict.' + v) }))" />
        </div>
        <label v-if="form.kind === 'sync'" class="ld-field sw">
          <span class="ld-label">{{ $t('jobs.mirror') }}<InfoTip :text="$t('jobs.mirrorInfo')" /></span>
          <Switch v-model="form.mirror!" />
        </label>
        <template v-if="form.kind === 'backup'">
          <label class="ld-field"><span class="ld-label">{{ $t('jobs.keepCount') }}</span><input v-model.number="form.keep_count" type="number" min="0" class="ld-select" /></label>
          <label class="ld-field"><span class="ld-label">{{ $t('jobs.keepDays') }}</span><input v-model.number="form.keep_days" type="number" min="0" class="ld-select" /></label>
        </template>
        <label v-if="form.kind === 'upload'" class="ld-field sw">
          <span class="ld-label">{{ $t('jobs.deleteSource') }}<InfoTip :text="$t('jobs.deleteSourceInfo')" /></span>
          <Switch v-model="form.delete_source!" />
        </label>
        <details class="full adv">
          <summary>{{ $t('jobs.filters') }}</summary>
          <div class="ld-form inner">
            <div class="ld-field">
              <span class="ld-label">{{ $t('jobs.include') }}<InfoTip :text="$t('jobs.globInfo')" /></span>
              <textarea v-model="form.includeText" class="ld-textarea ld-mono" rows="3" placeholder="*.log" />
            </div>
            <div class="ld-field">
              <span class="ld-label">{{ $t('jobs.exclude') }}</span>
              <textarea v-model="form.excludeText" class="ld-textarea ld-mono" rows="3" placeholder="*.tmp" />
            </div>
            <TextField v-model="form.minMB" type="number" :label="$t('jobs.minSize')" />
            <TextField v-model="form.maxMB" type="number" :label="$t('jobs.maxSize')" />
            <label class="ld-field"><span class="ld-label">{{ $t('jobs.modifiedWithin') }}</span><input v-model.number="form.modified_within_hours" type="number" min="0" class="ld-select" /></label>
          </div>
        </details>
        <label class="ld-field sw">
          <span class="ld-label">{{ $t('jobs.enabled') }}</span>
          <Switch v-model="form.enabled!" />
        </label>
        <p v-if="editor.err" class="err full">{{ editor.err }}</p>
      </form>
      <template #footer>
        <Btn @click="editor.open = false">{{ $t('common.cancel') }}</Btn>
        <Btn variant="primary" :loading="editor.busy" @click="save">{{ $t('common.save') }}</Btn>
      </template>
    </Modal>

    <!-- 运行记录 -->
    <Modal v-model:open="runs.open" :title="$t('jobs.runsOf', { name: runs.job?.name || '' })" :width="680">
      <div v-if="runs.loading && !runs.items.length" class="state"><span class="spin" /></div>
      <EmptyState v-else-if="!runs.items.length" icon="history" :title="$t('jobs.noRuns')" />
      <table v-else class="ld-table">
        <thead><tr><th>{{ $t('jobs.started') }}</th><th>{{ $t('jobs.state') }}</th><th>{{ $t('jobs.filesCol') }}</th><th class="hide-sm">{{ $t('jobs.bytes') }}</th><th class="hide-sm">{{ $t('jobs.duration') }}</th></tr></thead>
        <tbody>
          <template v-for="r in runs.items" :key="r.id">
            <tr class="clickable" @click="runs.expanded = runs.expanded === r.id ? 0 : r.id">
              <td class="nowrap">{{ formatFullTime(r.started) }}</td>
              <td><span class="ld-badge" :class="r.state === 'done' ? 'success' : r.state === 'failed' ? 'danger' : 'accent'">{{ $t('taskState.' + r.state) }}</span></td>
              <td>{{ r.files }}<span v-if="r.failed" class="errtxt"> / {{ $t('transfers.failedN', { n: r.failed }) }}</span></td>
              <td class="hide-sm">{{ formatSize(r.bytes) }}</td>
              <td class="hide-sm">{{ duration(r) }}</td>
            </tr>
            <tr v-if="runs.expanded === r.id && (r.error || r.failures?.length)">
              <td colspan="5" class="detail">
                <div v-if="r.error" class="errtxt">{{ r.error }}</div>
                <div v-for="f in r.failures || []" :key="f.path" class="fail"><span class="ld-mono">{{ f.path }}</span> <span class="errtxt">{{ f.error }}</span></div>
              </td>
            </tr>
          </template>
        </tbody>
      </table>
      <div v-if="runs.cursor" class="more"><Btn size="sm" variant="ghost" :loading="runs.loading" @click="loadRuns(true)">{{ $t('files.loadMore') }}</Btn></div>
    </Modal>
  </div>
</template>

<style scoped>
.jobs { display: grid; grid-template-columns: repeat(auto-fill, minmax(340px, 1fr)); gap: 12px; }
.job { padding: 12px 14px; display: flex; flex-direction: column; gap: 8px; min-width: 0; }
.job.off { opacity: .65; }
.top { display: flex; align-items: center; gap: 8px; min-width: 0; }
.name { font-weight: 600; min-width: 0; }
.paths { display: flex; align-items: center; gap: 8px; font-size: 12.5px; color: var(--text-2); min-width: 0; }
.paths > span { min-width: 0; }
.meta { display: flex; flex-wrap: wrap; gap: 4px 16px; font-size: 12.5px; color: var(--text-2); }
.meta .ld-icon { display: inline-block; vertical-align: -2px; }
.state { display: flex; justify-content: center; padding: 48px; }
.spin { width: 18px; height: 18px; border-radius: 50%; border: 2px solid var(--text-3); border-right-color: transparent; animation: spin .7s linear infinite; }
@keyframes spin { to { transform: rotate(360deg); } }
.sw { flex-direction: row; align-items: center; justify-content: space-between; gap: 12px; }
.sw .ld-label { margin: 0; }
.mb { margin-bottom: 10px; align-self: flex-start; }
.num { width: 100px; }
.unit { width: 120px; }
.adv summary { cursor: pointer; color: var(--text-2); font-size: 13px; user-select: none; }
.adv .inner { margin-top: 12px; }
.err { color: var(--danger); margin: 0; font-size: 13px; }
.errtxt { color: var(--danger); }
.nowrap { white-space: nowrap; }
.clickable { cursor: pointer; }
.detail { background: var(--bg-soft); font-size: 12.5px; }
.fail { display: flex; gap: 10px; }
.more { display: flex; justify-content: center; padding: 8px; }
@media (max-width: 760px) { .jobs { grid-template-columns: 1fr; } .hide-sm { display: none; } }
</style>
