<script setup lang="ts">
// 文件页右下角的上传进度浮层（完整列表在「传输」页）。
import { computed, ref } from 'vue'
import Icon from '@/components/icons/Icon.vue'
import IconBtn from '@/components/ui/IconBtn.vue'
import Progress from '@/components/ui/Progress.vue'
import { useTransfers } from '@/stores/transfers'
import { formatSize, formatSpeed, percent } from '@/lib/format'

const tr = useTransfers()
const collapsed = ref(false)
const list = computed(() => tr.uploads.slice().reverse().slice(0, 50))
const total = computed(() => tr.uploads.reduce((s, u) => s + u.size, 0))
const loaded = computed(() => tr.uploads.reduce((s, u) => s + (u.state === 'done' ? u.size : u.loaded), 0))
const active = computed(() => tr.activeUploads.length)
const failed = computed(() => tr.uploads.filter((u) => u.state === 'failed').length)
</script>

<template>
  <div v-if="tr.uploads.length" class="panel" :class="{ collapsed }">
    <div class="head">
      <Icon :name="active ? 'upload' : failed ? 'warning' : 'success'" :size="16" :class="{ ok: !active && !failed, bad: failed && !active }" />
      <span class="title">{{ active ? $t('upload.uploading', { n: active }) : failed ? $t('upload.someFailed', { n: failed }) : $t('upload.allDone') }}</span>
      <span class="ld-spacer" />
      <IconBtn :icon="collapsed ? 'chevron-up' : 'chevron-down'" :size="16" :label="$t('common.toggle')" @click="collapsed = !collapsed" />
      <IconBtn v-if="!active" icon="close" :size="16" :label="$t('common.close')" @click="tr.clearFinished()" />
    </div>
    <Progress v-if="active" :value="percent(loaded, total)" />
    <div v-if="!collapsed" class="items">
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
.st { font-size: 12px; color: var(--text-2); white-space: nowrap; }
.st.failed { color: var(--danger); } .st.done { color: var(--success); }
.small { font-size: 11.5px; }
.err { font-size: 11.5px; color: var(--danger); }
@media (max-width: 760px) { .panel { right: 12px; left: 12px; width: auto; bottom: calc(12px + env(safe-area-inset-bottom)); } }
</style>
