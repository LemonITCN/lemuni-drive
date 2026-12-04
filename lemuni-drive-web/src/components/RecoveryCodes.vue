<script setup lang="ts">
import Btn from '@/components/ui/Btn.vue'
import { copyText } from '@/lib/clipboard'
const props = defineProps<{ codes: string[] }>()
function copy() {
  void copyText(props.codes.join('\n'))
}
function download() {
  const blob = new Blob(['LemuniDrive 恢复码 / recovery codes\n\n' + props.codes.join('\n') + '\n'], { type: 'text/plain' })
  const a = document.createElement('a')
  a.href = URL.createObjectURL(blob)
  a.download = 'lemuni-drive-recovery-codes.txt'
  a.click()
  setTimeout(() => URL.revokeObjectURL(a.href), 1000)
}
</script>

<template>
  <div class="codes">
    <code v-for="c in codes" :key="c">{{ c }}</code>
  </div>
  <div class="row">
    <Btn size="sm" icon="copy" @click="copy">{{ $t('common.copy') }}</Btn>
    <Btn size="sm" icon="download" @click="download">{{ $t('common.download') }}</Btn>
  </div>
</template>

<style scoped>
.codes { display: grid; grid-template-columns: 1fr 1fr; gap: 6px; background: var(--bg-soft); border-radius: 8px; padding: 12px; }
.codes code { font-family: var(--font-mono); font-size: 13.5px; text-align: center; user-select: all; }
.row { display: flex; gap: 8px; margin-top: 10px; justify-content: center; }
</style>
