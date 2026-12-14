<script setup lang="ts">
const model = defineModel<string>({ default: '' })
defineProps<{ options: { value: string; label: string; icon?: string; disabled?: boolean; title?: string }[] }>()
import Icon from '@/components/icons/Icon.vue'
</script>

<template>
  <div class="ld-seg" role="radiogroup">
    <button v-for="o in options" :key="o.value" type="button" role="radio" :aria-checked="model === o.value" :class="{ on: model === o.value }"
      :disabled="o.disabled" :title="o.title" @click="model = o.value">
      <Icon v-if="o.icon" :name="o.icon" :size="15" /><span>{{ o.label }}</span>
    </button>
  </div>
</template>

<style scoped>
.ld-seg { display: inline-flex; background: var(--bg-sunken); border-radius: var(--radius-m); padding: 2px; gap: 2px; }
.ld-seg button { display: inline-flex; align-items: center; gap: 6px; border: 0; background: transparent; color: var(--text-2); height: 28px; padding: 0 12px; border-radius: 5px; font-size: 13px; }
.ld-seg button:disabled { opacity: .45; cursor: default; }
.ld-seg button.on { background: var(--bg-elev); color: var(--text); box-shadow: var(--shadow-soft); }
</style>
