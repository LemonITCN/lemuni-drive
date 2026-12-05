<script setup lang="ts">
import Modal from '@/components/ui/Modal.vue'
import Btn from '@/components/ui/Btn.vue'
import Checkbox from '@/components/ui/Checkbox.vue'
import { useConflict } from '@/lib/conflict'
const c = useConflict()
</script>

<template>
  <Modal v-model:open="c.state.open" :title="$t('browser.conflictTitle')" :width="440" @update:open="(v: boolean) => !v && c.resolve('cancel')">
    <p class="msg">{{ $t('browser.conflictMsg', { name: c.state.name, dir: c.state.dir }) }}</p>
    <Checkbox v-if="c.state.rest > 0" v-model="c.state.applyRest" :label="$t('browser.applyRest')" />
    <template #footer>
      <Btn @click="c.resolve('skip')">{{ $t('browser.skip') }}</Btn>
      <Btn @click="c.resolve('rename')">{{ $t('browser.keepBoth') }}</Btn>
      <Btn variant="primary" @click="c.resolve('overwrite')">{{ $t('browser.replace') }}</Btn>
    </template>
  </Modal>
</template>

<style scoped>
.msg { margin: 0 0 12px; color: var(--fg-2); line-height: 1.6; }
</style>
