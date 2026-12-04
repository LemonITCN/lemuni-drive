<script setup lang="ts">
import Icon from '@/components/icons/Icon.vue'
defineProps<{ icon?: string; title: string; text?: string }>()
</script>

<template>
  <div class="ld-emptystate">
    <Icon :name="icon || 'inbox'" :size="36" :stroke="1.3" />
    <div class="title">{{ title }}</div>
    <div v-if="text" class="text">{{ text }}</div>
    <div v-if="$slots.default" class="act"><slot /></div>
  </div>
</template>

<style scoped>
.ld-emptystate { display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 6px; padding: 56px 16px; color: var(--text-3); text-align: center; }
.title { color: var(--text-2); font-weight: 500; margin-top: 6px; }
.text { font-size: 13px; max-width: 360px; }
.act { margin-top: 10px; }
</style>
