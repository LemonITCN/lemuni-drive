<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import PageHeader from '@/components/PageHeader.vue'
import EmptyState from '@/components/EmptyState.vue'
import IconBtn from '@/components/ui/IconBtn.vue'
import Btn from '@/components/ui/Btn.vue'
import Select from '@/components/ui/Select.vue'
import { Api } from '@/api/endpoints'
import { downloadURL } from '@/api/client'
import type { AuditEntry } from '@/api/types'
import { useToast } from '@/stores/toast'
import { formatFullTime, formatSize } from '@/lib/format'
import { errorText, i18n, t } from '@/i18n'

const toast = useToast()
const items = ref<AuditEntry[]>([])
const cursor = ref<string | undefined>()
const loading = ref(false)
const expanded = ref(0)
const f = reactive({ q: '', user: '', source: '', result: '', from: '', to: '' })

/** 有显示文案的动作（auditAction 词条）显示文案，其余照原样显示动作代码。 */
function actionLabel(action: string) {
  const key = 'auditAction.' + action.replace(/[^a-z0-9_]/gi, '_')
  return action && i18n.global.te(key) ? t(key) : ''
}

function query() {
  return {
    q: f.q.trim() || undefined,
    user: f.user.trim() || undefined,
    source: f.source || undefined,
    result: f.result || undefined,
    from: f.from ? new Date(f.from + 'T00:00:00').toISOString() : undefined,
    to: f.to ? new Date(f.to + 'T23:59:59').toISOString() : undefined,
  }
}
async function load(more = false) {
  loading.value = true
  try {
    const r = await Api.audit({ ...query(), limit: 100, cursor: more ? cursor.value : undefined })
    items.value = more ? items.value.concat(r.items) : r.items
    cursor.value = r.next_cursor
  } catch (e) {
    toast.error(errorText(e))
  } finally {
    loading.value = false
  }
}
onMounted(() => load())
function exportCSV() {
  downloadURL(Api.auditExportURL(query()))
}
const sources = ['', 'local', 'web', 'client', 'mcp', 'job', 'system']
</script>

<template>
  <div class="ld-page">
    <PageHeader :title="$t('nav.audit')" :info="$t('audit.info')">
      <IconBtn icon="refresh" :label="$t('files.refresh')" @click="load()" />
      <Btn size="sm" icon="download" @click="exportCSV">{{ $t('audit.export') }}</Btn>
    </PageHeader>
    <form class="filters" @submit.prevent="load()">
      <input v-model="f.q" class="ld-select" type="search" :placeholder="$t('audit.search')" />
      <input v-model="f.user" class="ld-select" :placeholder="$t('audit.user')" />
      <Select v-model="f.source" :options="sources.map((s) => ({ value: s, label: s ? $t('source.' + s) : $t('audit.allSources') }))" />
      <Select v-model="f.result" :options="[{ value: '', label: $t('audit.allResults') }, { value: 'ok', label: $t('audit.ok') }, { value: 'error', label: $t('audit.error') }, { value: 'denied', label: $t('audit.denied') }]" />
      <input v-model="f.from" class="ld-select" type="date" :aria-label="$t('audit.from')" />
      <input v-model="f.to" class="ld-select" type="date" :aria-label="$t('audit.to')" />
      <Btn type="submit" variant="primary" size="sm" icon="search">{{ $t('audit.query') }}</Btn>
    </form>
    <div v-if="loading && !items.length" class="state"><span class="spin" /></div>
    <EmptyState v-else-if="!items.length" icon="shield" :title="$t('audit.empty')" />
    <div v-else class="ld-card wrap">
      <table class="ld-table">
        <thead>
          <tr>
            <th>{{ $t('audit.time') }}</th>
            <th>{{ $t('audit.user') }}</th>
            <th>{{ $t('audit.action') }}</th>
            <th class="hide-sm">{{ $t('audit.target') }}</th>
            <th class="hide-md">{{ $t('audit.source') }}</th>
            <th class="hide-md">IP</th>
            <th>{{ $t('audit.result') }}</th>
          </tr>
        </thead>
        <tbody>
          <template v-for="a in items" :key="a.id">
            <tr class="clickable" @click="expanded = expanded === a.id ? 0 : a.id">
              <td class="nowrap ld-muted">{{ formatFullTime(a.time) }}</td>
              <td>{{ a.user || '—' }}<span v-if="a.token_id" class="ld-badge">{{ $t('audit.token') }} #{{ a.token_id }}</span></td>
              <td v-if="actionLabel(a.action)" :title="a.action">{{ actionLabel(a.action) }}</td>
              <td v-else class="ld-mono">{{ a.action }}</td>
              <td class="hide-sm ld-mono ld-ellipsis path" :title="a.path">{{ a.path || '' }}<span v-if="a.size" class="ld-faint"> · {{ formatSize(a.size) }}</span></td>
              <td class="hide-md">{{ $t('source.' + a.source) }}</td>
              <td class="hide-md ld-mono ld-muted">{{ a.ip }}</td>
              <td><span class="ld-badge" :class="a.result === 'ok' ? 'success' : 'danger'">{{ a.result === 'ok' ? $t('audit.ok') : a.result === 'denied' ? $t('audit.denied') : $t('audit.error') }}</span></td>
            </tr>
            <tr v-if="expanded === a.id">
              <td colspan="7" class="detail">
                <div><b>ID</b> {{ a.id }}</div>
                <div v-if="a.path" class="ld-mono">{{ a.path }}</div>
                <div class="ld-mono pre">{{ a.detail }}</div>
              </td>
            </tr>
          </template>
        </tbody>
      </table>
      <div v-if="cursor" class="more"><Btn size="sm" variant="ghost" :loading="loading" @click="load(true)">{{ $t('files.loadMore') }}</Btn></div>
    </div>
    <p class="ld-faint small">{{ t('audit.retention') }}</p>
  </div>
</template>

<style scoped>
.filters { display: grid; grid-template-columns: 2fr 1fr 1fr 1fr 1fr 1fr auto; gap: 8px; margin-bottom: 14px; align-items: center; }
.wrap { overflow-x: auto; }
.nowrap { white-space: nowrap; }
.path { max-width: 320px; }
.clickable { cursor: pointer; }
.detail { background: var(--bg-soft); font-size: 12.5px; display: table-cell; }
.detail > div { margin: 2px 0; }
.pre { white-space: pre-wrap; word-break: break-all; }
.more { display: flex; justify-content: center; padding: 8px; }
.small { font-size: 12px; margin-top: 12px; }
td .ld-badge { margin-left: 6px; }
.state { display: flex; justify-content: center; padding: 64px; }
.spin { width: 18px; height: 18px; border-radius: 50%; border: 2px solid var(--text-3); border-right-color: transparent; animation: spin .7s linear infinite; }
@keyframes spin { to { transform: rotate(360deg); } }
@media (max-width: 1100px) { .filters { grid-template-columns: 1fr 1fr 1fr; } }
@media (max-width: 1000px) { .hide-md { display: none; } }
@media (max-width: 760px) { .hide-sm { display: none; } .filters { grid-template-columns: 1fr 1fr; } }
</style>
