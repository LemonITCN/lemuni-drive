<script setup lang="ts">
// 统一命名空间路径输入：可以直接输入，也可以点「选择」从目录选择器里挑。
import { ref } from 'vue'
import Btn from '@/components/ui/Btn.vue'
import DirPicker from './DirPicker.vue'
const model = defineModel<string>({ default: '' })
withDefaults(defineProps<{ label?: string; placeholder?: string; allowRoot?: boolean; showFiles?: boolean; error?: string }>(), { placeholder: '/' })
const open = ref(false)
</script>

<template>
  <div class="ld-field">
    <span v-if="label" class="ld-label">{{ label }}<slot name="label" /></span>
    <div class="row">
      <input v-model="model" class="ld-select ld-mono" :class="{ bad: !!error }" :placeholder="placeholder" spellcheck="false" />
      <Btn size="sm" @click="open = true">{{ $t('common.choose') }}</Btn>
    </div>
    <span v-if="error" class="err">{{ error }}</span>
    <DirPicker v-model:open="open" :title="label || $t('common.choose')" :start="model && model.startsWith('/') ? model : '/'" :allow-root="allowRoot" :show-files="showFiles" @pick="(p) => (model = p)" />
  </div>
</template>

<style scoped>
.row { display: flex; gap: 8px; align-items: center; }
.row input { flex: 1; min-width: 0; }
.bad { border-color: var(--danger) !important; }
.err { font-size: 12px; color: var(--danger); margin-top: 4px; }
</style>
