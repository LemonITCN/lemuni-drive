<script setup lang="ts">
// 「生成访问链接」（docs/spec.md §8.5 第 4 条，仿 COSBrowser「创建临时链接」）：
// 公共读对象给不带签名的永久地址，可以在桶绑定的各个域名之间切换；任何对象都能生成带有效期的签名地址。
import { computed, ref, watch } from 'vue'
import Modal from '@/components/ui/Modal.vue'
import Btn from '@/components/ui/Btn.vue'
import Checkbox from '@/components/ui/Checkbox.vue'
import InfoTip from '@/components/ui/InfoTip.vue'
import Icon from '@/components/icons/Icon.vue'
import QrCode from '@/components/QrCode.vue'
import LinkOptions, { type LinkChoice } from './LinkOptions.vue'
import { Api } from '@/api/endpoints'
import type { Entry, PublicLinkInfo, PublicLinkResult } from '@/api/types'
import { privateUnsignedWarning } from '@/lib/linkCaps'
import { formatFullTime } from '@/lib/format'
import { copyText } from '@/lib/clipboard'
import { errorText, isZh } from '@/i18n'

const open = defineModel<boolean>('open', { default: false })
const props = defineProps<{ entry: Entry | null }>()

const info = ref<PublicLinkInfo | null>(null)
const loading = ref(false)
const loadErr = ref('')
const choice = ref<LinkChoice>({ domain: '', signed: true, expires: 0, error: '' })
const download = ref(false)
const result = ref<PublicLinkResult | null>(null)
const busy = ref(false)
const err = ref('')
let seq = 0

/** 手机（粗指针 + 系统分享面板）：多一个「分享到…」。 */
const canShare = typeof navigator !== 'undefined' && typeof navigator.share === 'function' &&
  typeof window !== 'undefined' && !!window.matchMedia?.('(pointer: coarse)').matches

async function loadInfo() {
  const e = props.entry
  if (!e) return
  const my = ++seq
  loading.value = true
  loadErr.value = ''
  info.value = null
  try {
    const r = await Api.publicLinkInfo(e.path)
    if (my === seq) info.value = r
  } catch (x) {
    if (my === seq) loadErr.value = errorText(x)
  } finally {
    if (my === seq) loading.value = false
  }
}

watch(open, (o) => {
  if (!o) return
  result.value = null
  err.value = ''
  download.value = false
  void loadInfo()
})

// 改了选项要重新生成：旧地址不再显示，免得复制到与选项不符的地址
watch([() => choice.value.domain, () => choice.value.signed, () => choice.value.expires, download], () => {
  result.value = null
  err.value = ''
})

/** 权限标签：以最近一次生成顺带判断的结果为准。 */
const isPublic = computed(() => (typeof result.value?.public === 'boolean' ? result.value.public : info.value?.public ?? null))
const badge = computed(() => (isPublic.value === true ? 'public' : isPublic.value === false ? 'private' : 'unknown'))
const warnings = computed(() => {
  const i = info.value
  if (!i) return []
  return (isZh() ? i.warnings || i.warnings_en : i.warnings_en || i.warnings) || []
})
const warnPrivate = computed(() => !!result.value && privateUnsignedWarning(result.value.signed, isPublic.value))
const canGenerate = computed(() => !!info.value && !!choice.value.domain && !choice.value.error && (!choice.value.signed || choice.value.expires > 0))

async function generate() {
  const e = props.entry
  if (!e || !canGenerate.value) return
  busy.value = true
  err.value = ''
  try {
    const c = choice.value
    result.value = await Api.publicLink({
      path: e.path,
      domain: c.domain || undefined,
      signed: c.signed,
      expires_seconds: c.signed ? c.expires : undefined,
      download: c.signed && download.value ? true : undefined,
    })
  } catch (x) {
    err.value = errorText(x)
  } finally {
    busy.value = false
  }
}

async function shareTo() {
  if (!result.value) return
  try {
    await navigator.share({ title: props.entry?.name, url: result.value.url })
  } catch {
    /* 用户取消 */
  }
}
</script>

<template>
  <Modal v-model:open="open" :title="$t('publicLink.title')" :width="520">
    <div class="body" data-public-link-dialog>
      <div class="head">
        <Icon name="file" :size="18" class="ld-faint" />
        <span class="name ld-ellipsis" :title="entry?.path">{{ entry?.name }}</span>
        <span v-if="info" class="ld-badge" :class="{ success: badge === 'public', warning: badge === 'private' }" data-link-acl>
          {{ $t('publicLink.acl.' + badge) }}
        </span>
        <InfoTip v-if="info && badge === 'unknown'" :text="$t('publicLink.aclUnknownInfo')" />
      </div>

      <div v-if="loading" class="state"><span class="spin" /></div>
      <div v-else-if="loadErr" class="state-err" role="alert">
        <span>{{ loadErr }}</span>
        <Btn size="sm" @click="loadInfo">{{ $t('common.retry') }}</Btn>
      </div>
      <template v-else-if="info">
        <LinkOptions v-model="choice" :info="info">
          <Checkbox v-model="download" :disabled="!choice.signed" :label="$t('publicLink.download')" />
        </LinkOptions>

        <div v-if="result" class="result" data-link-result>
          <div v-if="warnPrivate" class="warn" role="alert"><Icon name="warning" :size="15" /><span>{{ $t('publicLink.privateWarn') }}</span></div>
          <div class="row">
            <div class="addr">
              <textarea class="ld-textarea ld-mono" readonly rows="4" :value="result.url" :aria-label="$t('publicLink.address')" @focus="($event.target as HTMLTextAreaElement).select()" />
              <div class="ld-faint small">
                {{ result.signed && result.expires ? $t('publicLink.expiresAt', { time: formatFullTime(result.expires) }) : $t('publicLink.permanent') }}
              </div>
            </div>
            <QrCode :content="result.url" :size="112" />
          </div>
        </div>
        <p v-if="err" class="err">{{ err }}</p>
        <ul v-if="warnings.length" class="warnings" data-link-warnings>
          <li v-for="(w, i) in warnings" :key="i">{{ w }}</li>
        </ul>
      </template>
    </div>
    <template #footer>
      <Btn @click="open = false">{{ $t('common.close') }}</Btn>
      <Btn v-if="result && canShare" icon="share" @click="shareTo">{{ $t('publicLink.shareTo') }}</Btn>
      <Btn v-if="result" variant="primary" icon="copy" data-link-copy @click="copyText(result.url)">{{ $t('common.copy') }}</Btn>
      <Btn v-else variant="primary" :loading="busy" :disabled="!canGenerate" data-link-generate @click="generate">{{ $t('files.generate') }}</Btn>
    </template>
  </Modal>
</template>

<style scoped>
.body { display: flex; flex-direction: column; gap: 14px; }
.head { display: flex; align-items: center; gap: 8px; min-width: 0; }
.name { font-weight: 550; min-width: 0; flex: 0 1 auto; }
.state { display: flex; justify-content: center; padding: 32px; }
.spin { width: 18px; height: 18px; border-radius: 50%; border: 2px solid var(--text-3); border-right-color: transparent; animation: spin .7s linear infinite; }
@keyframes spin { to { transform: rotate(360deg); } }
.state-err { display: flex; align-items: center; gap: 10px; color: var(--danger); font-size: 13px; }
.result { display: flex; flex-direction: column; gap: 10px; border-top: 1px solid var(--border); padding-top: 14px; }
.row { display: flex; gap: 12px; align-items: flex-start; }
.addr { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 6px; }
textarea { word-break: break-all; }
.warn { display: flex; align-items: flex-start; gap: 6px; padding: 8px 10px; border-radius: var(--radius-m); background: rgba(194, 124, 14, .13); color: var(--warning); font-size: 12.5px; line-height: 1.5; }
.warn .ld-icon { flex: none; margin-top: 1px; }
.small { font-size: 12.5px; }
.err { color: var(--danger); margin: 0; font-size: 13px; }
.warnings { margin: 0; padding: 0 0 0 16px; color: var(--text-3); font-size: 12px; line-height: 1.55; }
@media (max-width: 520px) { .row { flex-direction: column; align-items: center; } .addr { width: 100%; } }
</style>
