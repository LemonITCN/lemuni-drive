<script setup lang="ts">
import InfoTip from '@/components/ui/InfoTip.vue'
defineProps<{ title: string; info?: string }>()
</script>

<template>
  <header class="ld-page-header">
    <h1>{{ title }}<InfoTip v-if="info" :text="info" /></h1>
    <span class="ld-spacer" />
    <div class="actions"><slot /></div>
  </header>
</template>

<style scoped>
.ld-page-header { display: flex; align-items: center; gap: 12px; margin-bottom: 18px; flex-wrap: wrap; }
h1 { font-size: 20px; font-weight: 600; margin: 0; display: inline-flex; align-items: center; gap: 6px; }
.actions { display: flex; gap: 8px; flex-wrap: wrap; }
</style>
