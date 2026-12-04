<script setup lang="ts">
import { ref, watch } from 'vue'
import Modal from '@/components/ui/Modal.vue'
import Btn from '@/components/ui/Btn.vue'
import Select from '@/components/ui/Select.vue'
import { Api } from '@/api/endpoints'
import type { Entry } from '@/api/types'
import { formatFullTime, formatSize } from '@/lib/format'
import { copyText } from '@/lib/clipboard'
import { errorText } from '@/i18n'

const open = defineModel<boolean>('open', { default: false })
const props = defineProps<{ entry: Entry | null }>()
const detail = ref<Entry | null>(null)
const algo = ref('sha256')
const hash = ref('')
const busy = ref(false)
const err = ref('')
watch(open, async (o) => {
  if (!o || !props.entry) return
  detail.value = props.entry
  hash.value = ''
  err.value = ''
  try {
    detail.value = await Api.stat(props.entry.path)
  } catch {
    /* 用列表里的信息 */
  }
})
async function compute() {
  if (!props.entry) return
  busy.value = true
  err.value = ''
  try {
    hash.value = (await Api.hash(props.entry.path, algo.value)).hash
  } catch (e) {
    err.value = errorText(e)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <Modal v-model:open="open" :title="$t('files.properties')" :width="520">
    <dl v-if="detail" class="props">
      <dt>{{ $t('files.name') }}</dt><dd class="ld-mono">{{ detail.name }}</dd>
      <dt>{{ $t('files.path') }}</dt><dd class="ld-mono path">{{ detail.path }} <button type="button" class="lnk" @click="copyText(detail.path)">{{ $t('common.copy') }}</button></dd>
      <template v-if="!detail.is_dir"><dt>{{ $t('files.size') }}</dt><dd>{{ formatSize(detail.size) }}<span v-if="detail.size >= 1024" class="ld-faint">（{{ detail.size.toLocaleString() }} B）</span></dd></template>
      <dt>{{ $t('files.modified') }}</dt><dd>{{ formatFullTime(detail.mod_time) }}</dd>
      <template v-if="detail.mime"><dt>MIME</dt><dd class="ld-mono">{{ detail.mime }}</dd></template>
      <template v-if="detail.id"><dt>ID</dt><dd class="ld-mono">{{ detail.id }}</dd></template>
      <template v-for="(v, k) in detail.hashes || {}" :key="k"><dt>{{ String(k).toUpperCase() }}</dt><dd class="ld-mono hash">{{ v }}</dd></template>
    </dl>
    <div v-if="detail && !detail.is_dir" class="hashrow">
      <Select v-model="algo" size="sm" :options="['md5', 'sha1', 'sha256'].map((v) => ({ value: v, label: v.toUpperCase() }))" />
      <Btn size="sm" :loading="busy" @click="compute">{{ $t('files.computeHash') }}</Btn>
    </div>
    <div v-if="hash" class="ld-mono hash out">{{ hash }}</div>
    <p v-if="err" class="err">{{ err }}</p>
  </Modal>
</template>

<style scoped>
.props { display: grid; grid-template-columns: auto 1fr; gap: 8px 16px; margin: 0; font-size: 13px; }
dt { color: var(--text-2); white-space: nowrap; }
dd { margin: 0; min-width: 0; word-break: break-all; }
.lnk { border: 0; background: none; color: var(--accent); font-size: 12px; padding: 0 4px; }
.hashrow { display: flex; gap: 8px; margin-top: 16px; align-items: center; }
.hashrow :deep(select) { width: 120px; }
.out { margin-top: 10px; padding: 8px 10px; background: var(--bg-soft); border-radius: 6px; user-select: all; word-break: break-all; }
.err { color: var(--danger); font-size: 13px; }
</style>
