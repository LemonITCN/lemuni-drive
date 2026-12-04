<script setup lang="ts">
defineProps<{ value: number; state?: string }>()
</script>

<template>
  <div class="ld-progress" role="progressbar" :aria-valuenow="value" aria-valuemin="0" aria-valuemax="100" :class="state">
    <div class="ld-progress-fill" :style="{ width: Math.max(0, Math.min(100, value)) + '%' }" />
  </div>
</template>

<style scoped>
.ld-progress { height: 4px; border-radius: 2px; background: var(--bg-active); overflow: hidden; }
.ld-progress-fill { height: 100%; background: var(--accent); transition: width .3s var(--ease); }
.failed .ld-progress-fill { background: var(--danger); }
.done .ld-progress-fill { background: var(--success); }
.canceled .ld-progress-fill { background: var(--text-3); }
</style>
