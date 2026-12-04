<script setup lang="ts">
import Icon from '@/components/icons/Icon.vue'
withDefaults(defineProps<{ icon: string; label?: string; size?: number; active?: boolean; disabled?: boolean }>(), { size: 18 })
</script>

<template>
  <button type="button" class="ld-icon-btn" :class="{ active }" :title="label" :aria-label="label" :disabled="disabled">
    <Icon :name="icon" :size="size" />
  </button>
</template>

<style scoped>
.ld-icon-btn { display: inline-flex; align-items: center; justify-content: center; width: 28px; height: 28px; border: 0; border-radius: var(--radius-m);
  background: transparent; color: var(--text-2); flex: none; transition: background .12s, color .12s; }
.ld-icon-btn:hover:not(:disabled) { background: var(--bg-hover); color: var(--text); }
.ld-icon-btn.active { background: var(--bg-active); color: var(--text); }
.ld-icon-btn:disabled { opacity: .4; cursor: default; }
</style>
