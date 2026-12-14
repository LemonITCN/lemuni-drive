<script setup lang="ts">
// 访问链接的公共选项（docs/spec.md §8.5 第 4 条）：域名、链接类型、有效期。「生成访问链接」与「导出访问链接」共用。
// 有效期选择记在本机（lib/linkCaps.ts loadExpiryPref）。
import { computed, ref, watch } from 'vue'
import Select from '@/components/ui/Select.vue'
import Segmented from '@/components/ui/Segmented.vue'
import InfoTip from '@/components/ui/InfoTip.vue'
import type { LinkDomain, PublicLinkInfo } from '@/api/types'
import {
  allowedPresets, checkCustom, defaultDomain, defaultSigned, effectivePreset, loadExpiryPref, saveExpiryPref, splitDuration,
  type ExpiryUnit,
} from '@/lib/linkCaps'
import { isZh, t } from '@/i18n'

export interface LinkChoice {
  domain: string
  signed: boolean
  /** 带签名时的有效期秒数；无效时为 0，error 说明原因。 */
  expires: number
  error: string
}

const props = defineProps<{ info: PublicLinkInfo }>()
const model = defineModel<LinkChoice>({ required: true })

const host = ref('')
const signed = ref(true)
/** 用户自己点过链接类型后，换域名不再改回默认值。 */
let picked = false
const preset = ref(0)
const customValue = ref('')
const customUnit = ref<ExpiryUnit>('m')

const domain = computed<LinkDomain | undefined>(() => props.info.domains.find((d) => d.host === host.value))
const max = computed(() => props.info.max_expires_seconds || 0)

function init() {
  const d = defaultDomain(props.info.domains)
  host.value = d?.host || ''
  signed.value = defaultSigned(props.info, d)
  picked = false
  const pref = loadExpiryPref()
  preset.value = effectivePreset(pref.preset, max.value)
  customValue.value = String(pref.value)
  customUnit.value = pref.unit
}
watch(() => props.info, init, { immediate: true })

watch(host, () => {
  const d = domain.value
  if (d && !d.signable) signed.value = false
  else if (!picked) signed.value = defaultSigned(props.info, d)
})

const typeModel = computed({
  get: () => (signed.value ? 'signed' : 'unsigned'),
  set: (v: string) => {
    picked = true
    signed.value = v === 'signed'
  },
})

/** 域名类别名本地化（未知类别显示原值）。 */
function kindName(kind: string) {
  const k = 'publicLink.kind.' + kind
  const s = t(k)
  return s === k ? kind : s
}
function note(d: LinkDomain | undefined) {
  if (!d) return ''
  return isZh() ? d.note || d.note_en || '' : d.note_en || d.note || ''
}

const domainOptions = computed(() => props.info.domains.map((d) => ({ value: d.host, label: `${kindName(d.kind)} · ${d.host}` })))
const unsignableReason = computed(() => (domain.value && !domain.value.signable ? note(domain.value) || t('publicLink.unsignable') : ''))
const typeOptions = computed(() => [
  { value: 'signed', label: t('publicLink.signed'), disabled: !!unsignableReason.value, title: unsignableReason.value || undefined },
  { value: 'unsigned', label: t('publicLink.unsigned') },
])

function durationText(seconds: number) {
  const { n, unit } = splitDuration(seconds)
  return t('publicLink.unitN.' + unit + (n === 1 ? '1' : ''), { n })
}
const presetOptions = computed(() => [
  ...allowedPresets(max.value).map((s) => ({ value: s, label: durationText(s) })),
  { value: 0, label: t('expires.custom') },
])
const unitOptions = computed(() => (['m', 'h', 'd'] as ExpiryUnit[]).map((u) => ({ value: u, label: t('publicLink.unit.' + u) })))

const custom = computed(() => checkCustom(customValue.value, customUnit.value, max.value))
const expiryError = computed(() => {
  if (!signed.value || preset.value !== 0) return ''
  const c = custom.value
  if (c.ok) return ''
  return c.reason === 'too_long' ? t('publicLink.tooLong', { max: durationText(max.value) }) : t('publicLink.badExpiry')
})

// 记住有效期选择（自定义的数字无效时不记）
watch([preset, customValue, customUnit], () => {
  const v = Number(customValue.value)
  saveExpiryPref({ preset: preset.value, value: Number.isInteger(v) && v > 0 ? v : loadExpiryPref().value, unit: customUnit.value })
})

watch(
  [host, signed, preset, custom, expiryError],
  () => {
    const c = custom.value
    const expires = !signed.value ? 0 : preset.value !== 0 ? preset.value : c.ok ? c.seconds : 0
    model.value = { domain: host.value, signed: signed.value, expires, error: expiryError.value }
  },
  { immediate: true },
)
</script>

<template>
  <div class="opts">
    <div class="ld-field">
      <span class="ld-label">{{ $t('publicLink.domain') }}<InfoTip v-if="note(domain)" :text="note(domain)" /></span>
      <Select v-model="host" :options="domainOptions" :aria-label="$t('publicLink.domain')" data-link-domain />
    </div>
    <div class="ld-field">
      <span class="ld-label">{{ $t('publicLink.type') }}<InfoTip v-if="unsignableReason" :text="unsignableReason" /></span>
      <div><Segmented v-model="typeModel" :options="typeOptions" data-link-type /></div>
    </div>
    <div v-if="signed" class="ld-field">
      <span class="ld-label">{{ $t('publicLink.expires') }}</span>
      <div class="exp">
        <Select v-model="preset" :options="presetOptions" class="preset" data-link-expiry />
        <template v-if="preset === 0">
          <input v-model="customValue" class="num" :class="{ invalid: !!expiryError }" inputmode="numeric" :aria-label="$t('publicLink.customValue')" data-link-custom />
          <Select v-model="customUnit" :options="unitOptions" class="unit" :aria-label="$t('publicLink.customUnit')" data-link-unit />
        </template>
      </div>
      <span v-if="expiryError" class="err">{{ expiryError }}</span>
    </div>
    <slot />
  </div>
</template>

<style scoped>
.opts { display: flex; flex-direction: column; gap: 14px; }
.exp { display: flex; gap: 8px; align-items: center; }
.preset { flex: 1 1 0; min-width: 0; }
.num { width: 88px; height: 34px; padding: 0 10px; border-radius: var(--radius-m); border: 1px solid var(--border-strong); background: var(--surface); outline: none; font-variant-numeric: tabular-nums; }
.num:focus { border-color: var(--accent); box-shadow: 0 0 0 3px var(--accent-soft); }
.num.invalid { border-color: var(--danger); }
.unit { width: 96px; flex: none; }
.err { font-size: 12px; color: var(--danger); margin-top: 6px; }
</style>
