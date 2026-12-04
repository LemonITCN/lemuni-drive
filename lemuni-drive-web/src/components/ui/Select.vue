<script setup lang="ts">
// 原生下拉：手机上调用系统选择器，比自绘更好用。
const model = defineModel<string | number>({ default: '' })
defineProps<{ options: { value: string | number; label: string }[]; size?: 'sm' | 'md'; disabled?: boolean; ariaLabel?: string }>()
</script>

<template>
  <select v-model="model" class="ld-select" :class="size" :disabled="disabled" :aria-label="ariaLabel">
    <option v-for="o in options" :key="o.value" :value="o.value">{{ o.label }}</option>
  </select>
</template>

<style scoped>
.ld-select.sm { height: 30px; font-size: 13px; }
</style>
