<script setup lang="ts">
// 直链 / 预签名地址（§12.3：默认 15 分钟，最长 7 天）。
import { ref, watch } from 'vue'
import Modal from '@/components/ui/Modal.vue'
import Btn from '@/components/ui/Btn.vue'
import Select from '@/components/ui/Select.vue'
import InfoTip from '@/components/ui/InfoTip.vue'
import { Api } from '@/api/endpoints'
import type { Entry, Link } from '@/api/types'
import { formatFullTime } from '@/lib/format'
import { copyText } from '@/lib/clipboard'
import { errorText } from '@/i18n'

const open = defineModel<boolean>('open', { default: false })
const props = defineProps<{ entry: Entry | null }>()
const expires = ref(900)
const link = ref<Link | null>(null)
const busy = ref(false)
const err = ref('')
const options = [
  { value: 900, key: 'm15' },
  { value: 3600, key: 'h1' },
  { value: 86400, key: 'd1' },
  { value: 604800, key: 'd7' },
]
watch(open, (o) => {
  if (o) {
    link.value = null
    err.value = ''
  }
})
async function create() {
  if (!props.entry) return
  busy.value = true
  err.value = ''
  try {
    link.value = await Api.link(props.entry.path, expires.value)
  } catch (e) {
    err.value = errorText(e)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <Modal v-model:open="open" :title="$t('files.getLink')" :width="480">
    <div class="form">
      <div class="ld-field">
        <span class="ld-label">{{ $t('files.linkExpires') }}<InfoTip :text="$t('files.linkInfo')" /></span>
        <Select v-model="expires" :options="options.map((o) => ({ value: o.value, label: $t('expires.' + o.key) }))" />
      </div>
      <template v-if="link">
        <textarea class="ld-textarea ld-mono" readonly rows="4" :value="link.url" @focus="($event.target as HTMLTextAreaElement).select()" />
        <div class="ld-faint small">{{ $t('files.linkUntil', { time: formatFullTime(link.expires) }) }}</div>
        <div v-if="link.header && Object.keys(link.header).length" class="warn small">{{ $t('files.linkHeaders') }}</div>
      </template>
      <p v-if="err" class="err">{{ err }}</p>
    </div>
    <template #footer>
      <Btn @click="open = false">{{ $t('common.close') }}</Btn>
      <Btn v-if="link" variant="primary" icon="copy" @click="copyText(link.url)">{{ $t('common.copy') }}</Btn>
      <Btn v-else variant="primary" :loading="busy" @click="create">{{ $t('files.generate') }}</Btn>
    </template>
  </Modal>
</template>

<style scoped>
.form { display: flex; flex-direction: column; gap: 12px; }
.small { font-size: 12.5px; }
.warn { color: var(--warning); }
.err { color: var(--danger); margin: 0; font-size: 13px; }
textarea { word-break: break-all; }
</style>
