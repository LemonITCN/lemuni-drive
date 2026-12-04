<script setup lang="ts">
// 按驱动声明的字段（vfs.DriverInfo.Fields）动态渲染配置表单。逻辑在 lib/driverForm.ts。
import { computed } from 'vue'
import InfoTip from '@/components/ui/InfoTip.vue'
import Switch from '@/components/ui/Switch.vue'
import Select from '@/components/ui/Select.vue'
import type { Field } from '@/api/types'
import { fieldHelp, fieldLabel, isSecretSet, visibleFields, type FieldError, type FormValues } from '@/lib/driverForm'
import { isZh } from '@/i18n'

// authKey：登录方式字段的 Key（DriverInfo.auth.mode_field）。该字段整行显示，下拉右边同一行放插槽 auth（登录按钮与状态）。
// from_auth 字段（Cookie、令牌、账号名等）由登录流程写入，存储表单里一律不画（hideFromAuth 默认开）；
// 登录步骤（input）里的粘贴框才需要显示，由登录对话框传 hideFromAuth=false。
const props = withDefaults(defineProps<{ fields: Field[]; original?: Record<string, unknown>; errors?: Record<string, FieldError>; hideFromAuth?: boolean; idPrefix?: string; authKey?: string }>(), {
  hideFromAuth: true,
  idPrefix: 'f',
})
const values = defineModel<FormValues>({ required: true })
const zh = computed(() => isZh())
const shown = computed(() => visibleFields(props.fields, values.value).filter((f) => !(props.hideFromAuth && f.from_auth)))
const basic = computed(() => shown.value.filter((f) => !f.advanced))
const advanced = computed(() => shown.value.filter((f) => f.advanced))

function set(key: string, v: unknown) {
  values.value = { ...values.value, [key]: v }
}
function secretSet(f: Field) {
  return !!f.secret && isSecretSet(props.original?.[f.key])
}
function placeholder(f: Field, setText: string) {
  if (secretSet(f)) return setText
  return f.placeholder || ''
}
function opts(f: Field) {
  return (f.options || []).map((o) => ({ value: o.value, label: fieldLabel(o, zh.value) }))
}
</script>

<template>
  <div class="df">
    <template v-for="group in [basic, advanced]" :key="group === basic ? 'b' : 'a'">
      <component :is="group === basic ? 'div' : 'details'" v-if="group.length" :class="group === basic ? 'ld-form' : 'adv'">
        <summary v-if="group !== basic">{{ $t('storages.advanced') }}</summary>
        <div :class="group === basic ? 'contents' : 'ld-form inner'">
          <div v-for="f in group" :key="f.key" class="ld-field" :class="{ full: f.type === 'textarea' || f.type === 'bool' || (authKey && f.key === authKey) }" :data-field="f.key">
            <template v-if="f.type === 'bool'">
              <div class="sw">
                <label class="ld-label" :for="`${idPrefix}-${f.key}`">{{ fieldLabel(f, zh) }}<InfoTip v-if="fieldHelp(f, zh)" :text="fieldHelp(f, zh)" /></label>
                <Switch :id="`${idPrefix}-${f.key}`" :model-value="values[f.key] === true || values[f.key] === 'true'" @update:model-value="(v) => set(f.key, v)" />
              </div>
            </template>
            <template v-else>
              <label class="ld-label" :for="`${idPrefix}-${f.key}`">
                {{ fieldLabel(f, zh) }}<span v-if="f.required && !secretSet(f)" class="req">*</span>
                <InfoTip v-if="fieldHelp(f, zh)" :text="fieldHelp(f, zh)" />
                <span v-if="secretSet(f)" class="ld-badge success">{{ $t('storages.secretSet') }}</span>
              </label>
              <div v-if="authKey && f.key === authKey" class="authrow">
                <Select v-if="f.type === 'select'" :id="`${idPrefix}-${f.key}`" class="authsel" :model-value="String(values[f.key] ?? '')" :options="opts(f)" @update:model-value="(v) => set(f.key, v)" />
                <slot name="auth" />
              </div>
              <Select v-else-if="f.type === 'select'" :id="`${idPrefix}-${f.key}`" :model-value="String(values[f.key] ?? '')" :options="opts(f)" @update:model-value="(v) => set(f.key, v)" />
              <textarea v-else-if="f.type === 'textarea'" :id="`${idPrefix}-${f.key}`" class="ld-textarea ld-mono" :class="{ invalid: errors?.[f.key] }" rows="4" spellcheck="false"
                :placeholder="placeholder(f, $t('storages.secretKeep'))" :value="String(values[f.key] ?? '')" :autocomplete="f.secret ? 'off' : undefined"
                @input="set(f.key, ($event.target as HTMLTextAreaElement).value)" />
              <input v-else :id="`${idPrefix}-${f.key}`" class="ld-select" :class="{ invalid: errors?.[f.key], 'ld-mono': f.type === 'path' || f.secret }"
                :type="f.secret || f.type === 'password' ? 'password' : f.type === 'number' ? 'number' : 'text'" spellcheck="false"
                :autocomplete="f.secret || f.type === 'password' ? 'new-password' : 'off'" :placeholder="placeholder(f, $t('storages.secretKeep'))"
                :value="values[f.key] ?? ''" @input="set(f.key, ($event.target as HTMLInputElement).value)" />
            </template>
            <span v-if="errors?.[f.key]" class="ferr">{{ $t('formErr.' + errors[f.key]) }}</span>
          </div>
        </div>
      </component>
    </template>
  </div>
</template>

<style scoped>
.df { display: flex; flex-direction: column; gap: 14px; }
.contents { display: contents; }
.req { color: var(--danger); margin-left: 2px; }
.sw { display: flex; align-items: center; justify-content: space-between; gap: 12px; }
.sw .ld-label { margin: 0; }
.invalid { border-color: var(--danger) !important; }
.ferr { font-size: 12px; color: var(--danger); margin-top: 4px; }
.adv summary { cursor: pointer; color: var(--text-2); font-size: 13px; user-select: none; }
.adv .inner { margin-top: 12px; }
.ld-badge { margin-left: 6px; }
.authrow { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; }
.authsel { flex: 1 1 240px; min-width: 0; max-width: 360px; }
</style>
