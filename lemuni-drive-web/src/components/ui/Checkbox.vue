<script setup lang="ts">
const model = defineModel<boolean>({ default: false })
defineProps<{ label?: string; disabled?: boolean; indeterminate?: boolean }>()
</script>

<template>
  <label class="ld-cb" :class="{ disabled }">
    <input v-model="model" type="checkbox" :disabled="disabled" :indeterminate.prop="indeterminate" />
    <span v-if="label || $slots.default" class="txt"><slot>{{ label }}</slot></span>
  </label>
</template>

<style scoped>
.ld-cb { display: inline-flex; align-items: center; gap: 8px; cursor: pointer; user-select: none; min-height: 24px; }
.ld-cb.disabled { opacity: .5; cursor: default; }
input { width: 16px; height: 16px; margin: 0; accent-color: var(--accent); cursor: inherit; flex: none; }
.txt { font-size: 13.5px; }
</style>
