<script setup lang="ts">
// 路径授权编辑：账号的存储授权、MCP 令牌的 storages 与 host_paths（docs/spec.md §10.3、§13.3）。
// 校验规则在 lib/perms.ts validateGrants，这里只负责编辑与显示问题。
import { computed, ref } from 'vue'
import Btn from '@/components/ui/Btn.vue'
import IconBtn from '@/components/ui/IconBtn.vue'
import Select from '@/components/ui/Select.vue'
import DirPicker from './DirPicker.vue'
import type { PathGrant, PermName } from '@/api/types'
import { validateGrants } from '@/lib/perms'
import { t } from '@/i18n'

const grants = defineModel<PathGrant[]>({ required: true })
const props = withDefaults(defineProps<{ host?: boolean; perms?: PermName[]; maxPerm?: PermName }>(), { host: false })
const pickIndex = ref(-1)
const pickOpen = computed({ get: () => pickIndex.value >= 0, set: (v) => { if (!v) pickIndex.value = -1 } })

const permList = computed<PermName[]>(() => props.perms || (props.host ? ['read', 'write'] : ['read', 'write', 'delete', 'manage']))
const problems = computed(() => {
  const m = new Map<number, string>()
  for (const p of validateGrants(grants.value, props.host).problems) m.set(p.index, t('grants.' + p.code))
  return m
})

function add() {
  grants.value = [...grants.value, { path: props.host ? '' : '/', perm: 'read' }]
}
function update(i: number, patch: Partial<PathGrant>) {
  grants.value = grants.value.map((g, j) => (j === i ? { ...g, ...patch } : g))
}
function removeAt(i: number) {
  grants.value = grants.value.filter((_, j) => j !== i)
}
</script>

<template>
  <div class="ge">
    <div v-if="!grants.length" class="none">{{ host ? $t('grants.noHost') : $t('grants.none') }}</div>
    <div v-for="(g, i) in grants" :key="i" class="row" :data-row="i">
      <div class="path">
        <input class="ld-select ld-mono" :class="{ bad: problems.has(i) }" :value="g.path" :placeholder="host ? '/home/me/logs' : '/'" spellcheck="false"
          :aria-label="$t('grants.path')" @input="update(i, { path: ($event.target as HTMLInputElement).value })" />
        <IconBtn v-if="!host" icon="folder" :label="$t('common.choose')" @click="pickIndex = i" />
      </div>
      <Select :model-value="g.perm" class="perm" :aria-label="$t('grants.perm')" :options="permList.map((p) => ({ value: p, label: $t('perm.' + p) }))" @update:model-value="(v) => update(i, { perm: v as PermName })" />
      <IconBtn icon="close" :label="$t('common.delete')" @click="removeAt(i)" />
      <div v-if="problems.has(i)" class="prob">{{ problems.get(i) }}</div>
    </div>
    <Btn size="sm" variant="ghost" icon="plus" class="addbtn" @click="add">{{ $t('grants.add') }}</Btn>
    <DirPicker v-if="!host" v-model:open="pickOpen" :title="$t('grants.choosePath')" allow-root
      :start="pickIndex >= 0 && grants[pickIndex]?.path?.startsWith('/') ? grants[pickIndex].path : '/'" @pick="(p) => update(pickIndex, { path: p })" />
  </div>
</template>

<style scoped>
.ge { display: flex; flex-direction: column; gap: 8px; }
.none { font-size: 12.5px; color: var(--text-3); padding: 4px 0; }
.row { display: grid; grid-template-columns: minmax(0, 1fr) 130px 28px; gap: 8px; align-items: center; }
.path { display: flex; gap: 4px; align-items: center; min-width: 0; }
.path input { flex: 1; min-width: 0; }
.bad { border-color: var(--danger) !important; }
.prob { grid-column: 1 / -1; font-size: 12px; color: var(--danger); margin-top: -4px; }
.addbtn { align-self: flex-start; }
@media (max-width: 480px) { .row { grid-template-columns: minmax(0, 1fr) 100px 28px; } }
</style>
