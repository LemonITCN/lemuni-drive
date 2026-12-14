<script setup lang="ts">
// 「导出访问链接」（docs/spec.md §8.5 第 4 条）：把文件夹里全部文件的访问地址导出成文本或 CSV，浏览器直接下载。
// 截断（超过 100000 个文件）与数量看响应头 X-Lemuni-Truncated / X-Lemuni-Count。
import { computed, ref, watch } from 'vue'
import Modal from '@/components/ui/Modal.vue'
import Btn from '@/components/ui/Btn.vue'
import Checkbox from '@/components/ui/Checkbox.vue'
import Segmented from '@/components/ui/Segmented.vue'
import InfoTip from '@/components/ui/InfoTip.vue'
import Icon from '@/components/icons/Icon.vue'
import LinkOptions, { type LinkChoice } from './LinkOptions.vue'
import { Api } from '@/api/endpoints'
import type { Entry, PublicLinkExport, PublicLinkInfo } from '@/api/types'
import { privateUnsignedWarning } from '@/lib/linkCaps'
import { errorText, isZh, t } from '@/i18n'

const open = defineModel<boolean>('open', { default: false })
const props = defineProps<{ entry: Entry | null }>()

/** 导出上限（内核 engine.MaxPublicLinkExport）。 */
const EXPORT_LIMIT = 100000

const info = ref<PublicLinkInfo | null>(null)
const loading = ref(false)
const loadErr = ref('')
const choice = ref<LinkChoice>({ domain: '', signed: true, expires: 0, error: '' })
const format = ref<'txt' | 'csv'>('txt')
const recursive = ref(true)
const busy = ref(false)
const err = ref('')
const done = ref<PublicLinkExport | null>(null)
let seq = 0

async function loadInfo() {
  const e = props.entry
  if (!e) return
  const my = ++seq
  loading.value = true
  loadErr.value = ''
  info.value = null
  try {
    const r = await Api.publicLinkInfo(e.path)
    if (my === seq) info.value = r
  } catch (x) {
    if (my === seq) loadErr.value = errorText(x)
  } finally {
    if (my === seq) loading.value = false
  }
}

watch(open, (o) => {
  if (!o) return
  done.value = null
  err.value = ''
  void loadInfo()
})
watch([choice, format, recursive], () => {
  done.value = null
  err.value = ''
}, { deep: true })

const warnings = computed(() => {
  const i = info.value
  if (!i) return []
  return (isZh() ? i.warnings || i.warnings_en : i.warnings_en || i.warnings) || []
})
const warnPrivate = computed(() => privateUnsignedWarning(choice.value.signed, info.value?.public))
const canExport = computed(() => !!info.value && !!choice.value.domain && !choice.value.error && (!choice.value.signed || choice.value.expires > 0))
const formatOptions = computed(() => [
  { value: 'txt', label: t('publicLink.formatTxt') },
  { value: 'csv', label: t('publicLink.formatCsv') },
])

function save(r: PublicLinkExport) {
  const url = URL.createObjectURL(r.blob)
  const a = document.createElement('a')
  a.href = url
  a.download = r.filename
  a.rel = 'noopener'
  document.body.appendChild(a)
  a.click()
  a.remove()
  setTimeout(() => URL.revokeObjectURL(url), 30000)
}

async function run() {
  const e = props.entry
  if (!e || !canExport.value) return
  busy.value = true
  err.value = ''
  done.value = null
  try {
    const c = choice.value
    const r = await Api.exportPublicLinks({
      path: e.path,
      domain: c.domain || undefined,
      signed: c.signed,
      expires_seconds: c.signed ? c.expires : undefined,
      format: format.value,
      recursive: recursive.value,
    })
    save(r)
    done.value = r
  } catch (x) {
    err.value = errorText(x)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <Modal v-model:open="open" :title="$t('publicLink.exportTitle')" :width="500">
    <div class="body" data-export-links-dialog>
      <div class="head">
        <Icon name="folder" :size="18" class="ld-faint" />
        <span class="name ld-ellipsis" :title="entry?.path">{{ entry?.name }}</span>
        <InfoTip :text="$t('publicLink.exportInfo')" />
      </div>
      <div v-if="loading" class="state"><span class="spin" /></div>
      <div v-else-if="loadErr" class="state-err" role="alert">
        <span>{{ loadErr }}</span>
        <Btn size="sm" @click="loadInfo">{{ $t('common.retry') }}</Btn>
      </div>
      <template v-else-if="info">
        <LinkOptions v-model="choice" :info="info">
          <div class="ld-field">
            <span class="ld-label">{{ $t('publicLink.format') }}</span>
            <div><Segmented v-model="format" :options="formatOptions" data-export-format /></div>
          </div>
          <Checkbox v-model="recursive" :label="$t('publicLink.recursive')" />
        </LinkOptions>
        <div v-if="warnPrivate" class="warn" role="alert"><Icon name="warning" :size="15" /><span>{{ $t('publicLink.privateWarnExport') }}</span></div>
        <div v-if="done" class="done" role="status" data-export-done>
          <Icon name="success" :size="15" />
          <span>{{ done.count != null ? $t('publicLink.exported', { n: done.count, file: done.filename }) : $t('publicLink.exportedFile', { file: done.filename }) }}</span>
        </div>
        <div v-if="done?.truncated" class="warn" role="alert"><Icon name="warning" :size="15" /><span>{{ $t('publicLink.truncated', { n: done.count ?? EXPORT_LIMIT }) }}</span></div>
        <p v-if="err" class="err">{{ err }}</p>
        <ul v-if="warnings.length" class="warnings">
          <li v-for="(w, i) in warnings" :key="i">{{ w }}</li>
        </ul>
      </template>
    </div>
    <template #footer>
      <Btn @click="open = false">{{ done ? $t('common.close') : $t('common.cancel') }}</Btn>
      <Btn variant="primary" icon="download" :loading="busy" :disabled="!canExport" data-export-run @click="run">{{ $t('publicLink.export') }}</Btn>
    </template>
  </Modal>
</template>

<style scoped>
.body { display: flex; flex-direction: column; gap: 14px; }
.head { display: flex; align-items: center; gap: 8px; min-width: 0; }
.name { font-weight: 550; min-width: 0; flex: 0 1 auto; }
.state { display: flex; justify-content: center; padding: 32px; }
.spin { width: 18px; height: 18px; border-radius: 50%; border: 2px solid var(--text-3); border-right-color: transparent; animation: spin .7s linear infinite; }
@keyframes spin { to { transform: rotate(360deg); } }
.state-err { display: flex; align-items: center; gap: 10px; color: var(--danger); font-size: 13px; }
.warn, .done { display: flex; align-items: flex-start; gap: 6px; padding: 8px 10px; border-radius: var(--radius-m); font-size: 12.5px; line-height: 1.5; }
.warn { background: rgba(194, 124, 14, .13); color: var(--warning); }
.done { background: var(--accent-soft); color: var(--accent-ink, var(--accent)); }
.warn .ld-icon, .done .ld-icon { flex: none; margin-top: 1px; }
.err { color: var(--danger); margin: 0; font-size: 13px; }
.warnings { margin: 0; padding: 0 0 0 16px; color: var(--text-3); font-size: 12px; line-height: 1.55; }
</style>
