<script setup lang="ts">
import { nextTick, ref, watch } from 'vue'
import Modal from './Modal.vue'
import Btn from './Btn.vue'
import TextField from './TextField.vue'
import { usePrompt } from '@/lib/prompt'
const p = usePrompt()
const field = ref<InstanceType<typeof TextField>>()
watch(() => p.state.open, async (o) => {
  if (!o) return
  await nextTick()
  setTimeout(() => {
    const input = (field.value as any)?.$el?.querySelector('input') as HTMLInputElement | null
    if (!input) return
    input.focus()
    // 改名时只选中主文件名，不选扩展名
    const dot = p.state.selectBase ? p.state.value.lastIndexOf('.') : -1
    input.setSelectionRange(0, dot > 0 ? dot : p.state.value.length)
  }, 30)
})
function ok() {
  const v = p.state.value.trim()
  if (v) p.resolve(v)
}
</script>

<template>
  <Modal v-model:open="p.state.open" :title="p.state.title" :width="400" @update:open="(v: boolean) => !v && p.resolve(null)">
    <form @submit.prevent="ok">
      <TextField ref="field" v-model="p.state.value" :label="p.state.label" />
    </form>
    <template #footer>
      <Btn @click="p.resolve(null)">{{ $t('common.cancel') }}</Btn>
      <Btn variant="primary" :disabled="!p.state.value.trim()" @click="ok">{{ p.state.okText || $t('common.ok') }}</Btn>
    </template>
  </Modal>
</template>
