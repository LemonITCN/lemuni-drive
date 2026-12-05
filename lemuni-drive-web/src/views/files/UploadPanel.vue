<script setup lang="ts">
// 文件页右下角的传输浮层：浏览器上传队列 + 本页面发起的服务端任务（如分享转存）。完整列表在「传输」页。
import { computed, ref } from 'vue'
import { useRouter } from 'vue-router'
import Icon from '@/components/icons/Icon.vue'
import IconBtn from '@/components/ui/IconBtn.vue'
import Progress from '@/components/ui/Progress.vue'
import { useTransfers } from '@/stores/transfers'
import { formatSize, formatSpeed, percent } from '@/lib/format'
import type { Task } from '@/api/types'

const tr = useTransfers()
const router = useRouter()
const collapsed = ref(false)
const list = computed(() => tr.uploads.slice().reverse().slice(0, 50))
const tasks = computed(() => tr.followedTasks.slice(0, 20))
const total = computed(() => tr.uploads.reduce((s, u) => s + u.size, 0) + tasks.value.reduce((s, x) => s + Math.max(0, x.bytes_total), 0))
const loaded = computed(() => tr.uploads.reduce((s, u) => s + (u.state === 'done' ? u.size : u.loaded), 0) + tasks.value.reduce((s, x) => s + Math.max(0, x.bytes_done), 0))
const active = computed(() => tr.activeUploads.length + tr.activeFollowed.length)
const failed = computed(() => tr.uploads.filter((u) => u.state === 'failed').length + tasks.value.filter((x) => x.state === 'failed').length)
function taskProgress(x: Task) {
  if (x.bytes_total > 0) return percent(x.bytes_done, x.bytes_total)
  return percent(x.files_done + x.files_skipped + x.files_failed, x.files_total)
}
function taskName(x: Task) {
  const d = x.spec?.dst || ''
  return d.split('/').filter(Boolean).pop() || d
}
</script>

<template>
  <div v-if="tr.uploads.length || tasks.length" class="panel" :class="{ collapsed }" data-transfer-panel>
    <div class="head">
      <Icon :name="active ? (tasks.length ? 'transfer' : 'upload') : failed ? 'warning' : 'success'" :size="16" :class="{ ok: !active && !failed, bad: failed && !active }" />
      <span v-if="tasks.length" class="title">{{ active ? $t('upload.active', { n: active }) : failed ? $t('upload.failed', { n: failed }) : $t('upload.done') }}</span>
      <span v-else class="title">{{ active ? $t('upload.uploading', { n: active }) : failed ? $t('upload.someFailed', { n: failed }) : $t('upload.allDone') }}</span>
      <span class="ld-spacer" />
      <IconBtn :icon="collapsed ? 'chevron-up' : 'chevron-down'" :size="16" :label="$t('common.toggle')" @click="collapsed = !collapsed" />
      <IconBtn v-if="!active" icon="close" :size="16" :label="$t('common.close')" @click="tr.clearFinished()" />
    </div>
    <Progress v-if="active" :value="percent(loaded, total)" />
    <div v-if="!collapsed" class="items">
      <div v-for="x in tasks" :key="x.id" class="it" :data-task="x.spec.kind">
        <div class="row1">
          <Icon :name="x.spec.kind === 'share_save' ? 'link' : 'transfer'" :size="14" class="kind" />
          <span class="name ld-ellipsis" :title="`${x.spec.src} → ${x.spec.dst}`">{{ $t('taskKind.' + x.spec.kind) }} · {{ taskName(x) }}</span>
          <span class="st" :class="x.state">
            <template v-if="x.state === 'running'">{{ taskProgress(x) }}% <span class="ld-faint">{{ formatSpeed(x.speed) }}</span></template>
            <template v-else>{{ $t('taskState.' + x.state) }}</template>
          </span>
          <IconBtn icon="arrow-up-right" :size="14" :label="$t('nav.transfers')" @click="router.push({ name: 'transfers' })" />
        </div>
        <Progress v-if="x.state === 'running' || x.state === 'queued'" :value="taskProgress(x)" />
        <div v-if="x.error" class="err ld-ellipsis" :title="x.error">{{ x.error }}</div>
        <div v-else class="ld-faint small ld-ellipsis">{{ $t('upload.taskFiles', { done: x.files_done, total: x.files_total }) }}<template v-if="x.bytes_total > 0"> · {{ formatSize(x.bytes_total) }}</template></div>
      </div>
      <div v-for="u in list" :key="u.id" class="it">
        <div class="row1">
          <span class="name ld-ellipsis" :title="u.path">{{ u.name }}</span>
          <span class="st" :class="u.state">
            <template v-if="u.state === 'uploading'">{{ percent(u.loaded, u.size) }}% <span class="ld-faint">{{ formatSpeed(u.speed) }}</span></template>
            <template v-else>{{ $t('upload.state.' + u.state) }}</template>
          </span>
          <IconBtn v-if="u.state === 'uploading' || u.state === 'queued'" icon="close" :size="14" :label="$t('common.cancel')" @click="tr.cancelUpload(u.id)" />
          <IconBtn v-else-if="u.state === 'failed' || u.state === 'canceled'" icon="refresh" :size="14" :label="$t('common.retry')" @click="tr.retryUpload(u.id)" />
        </div>
        <Progress v-if="u.state === 'uploading'" :value="percent(u.loaded, u.size)" />
        <div v-if="u.error" class="err ld-ellipsis" :title="u.error">{{ u.error }}</div>
        <div v-else class="ld-faint small">{{ formatSize(u.size) }}</div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.panel { position: fixed; right: 20px; bottom: 20px; width: 360px; max-width: calc(100vw - 24px); background: var(--bg-elev); border-radius: var(--radius-l); box-shadow: var(--shadow-pop); z-index: 800; overflow: hidden; }
.head { display: flex; align-items: center; gap: 8px; height: 44px; padding: 0 8px 0 14px; }
.title { font-weight: 600; font-size: 13.5px; }
.ok { color: var(--success); } .bad { color: var(--danger); }
.items { max-height: 300px; overflow: auto; border-top: 1px solid var(--border); padding: 4px 0; }
.it { padding: 6px 14px; display: flex; flex-direction: column; gap: 4px; }
.row1 { display: flex; align-items: center; gap: 8px; min-height: 24px; }
.name { flex: 1; min-width: 0; font-size: 13px; }
.kind { color: var(--fg-3); }
.st { font-size: 12px; color: var(--text-2); white-space: nowrap; }
.st.failed { color: var(--danger); } .st.done { color: var(--success); }
.small { font-size: 11.5px; }
.err { font-size: 11.5px; color: var(--danger); }
@media (max-width: 760px) { .panel { right: 12px; left: 12px; width: auto; bottom: calc(12px + env(safe-area-inset-bottom)); } }
</style>
