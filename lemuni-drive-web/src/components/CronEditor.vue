<script setup lang="ts">
// cron 编辑器：常用预设 + 5 段表达式 + 下次运行时间预览。
import { computed } from 'vue'
import { CRON_PRESETS, nextRuns, parseCron } from '@/lib/cron'
import { formatFullTime } from '@/lib/format'
import InfoTip from '@/components/ui/InfoTip.vue'

const model = defineModel<string>({ default: '0 2 * * *' })
const valid = computed(() => !!parseCron(model.value))
const runs = computed(() => (valid.value ? nextRuns(model.value, 3) : []))
</script>

<template>
  <div class="cron">
    <div class="presets">
      <button v-for="p in CRON_PRESETS" :key="p.key" type="button" class="chip" :class="{ on: model.trim() === p.expr }" @click="model = p.expr">{{ $t('cron.' + p.key) }}</button>
    </div>
    <div class="ld-field">
      <span class="ld-label">{{ $t('cron.expr') }}<InfoTip :text="$t('cron.help')" :width="320" /></span>
      <input v-model="model" class="ld-select ld-mono" :class="{ bad: !valid }" spellcheck="false" placeholder="0 2 * * *" :aria-invalid="!valid" />
    </div>
    <div class="fields ld-mono"><span>{{ $t('cron.minute') }}</span><span>{{ $t('cron.hour') }}</span><span>{{ $t('cron.day') }}</span><span>{{ $t('cron.month') }}</span><span>{{ $t('cron.weekday') }}</span></div>
    <div v-if="!valid" class="err">{{ $t('cron.invalid') }}</div>
    <div v-else class="next">
      <span class="ld-faint">{{ $t('cron.nextRuns') }}</span>
      <span v-for="(d, i) in runs" :key="i">{{ formatFullTime(d.toISOString()) }}</span>
    </div>
  </div>
</template>

<style scoped>
.cron { display: flex; flex-direction: column; gap: 8px; }
.presets { display: flex; flex-wrap: wrap; gap: 6px; }
.chip { border: 1px solid var(--border-strong); background: var(--surface); border-radius: 14px; height: 28px; padding: 0 12px; font-size: 12.5px; color: var(--text-2); }
.chip:hover { background: var(--bg-hover); }
.chip.on { border-color: var(--accent); color: var(--accent); background: var(--accent-soft); }
.bad { border-color: var(--danger) !important; }
.fields { display: grid; grid-template-columns: repeat(5, 1fr); font-size: 11px; color: var(--text-3); padding: 0 10px; }
.err { color: var(--danger); font-size: 12.5px; }
.next { display: flex; flex-wrap: wrap; gap: 4px 14px; font-size: 12.5px; }
</style>
