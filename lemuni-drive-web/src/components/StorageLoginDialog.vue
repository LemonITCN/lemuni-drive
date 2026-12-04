<script setup lang="ts">
// 交互授权（扫码 / 设备码 / 验证码，vfs.Authenticator）：按 AuthStep 渲染，按 poll_after 轮询。
// webview 步骤（内嵌官方登录页）只有图形客户端能完成，这里只提示改用客户端或别的登录方式，不轮询。
// 已保存为这类登录方式的存储（webviewSaved 为存储名）点「重新登录」时不发起登录，直接给出专门提示，
// 并提供「改用其他登录方式」（由页面打开编辑表单）。
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import Modal from '@/components/ui/Modal.vue'
import Btn from '@/components/ui/Btn.vue'
import Icon from '@/components/icons/Icon.vue'
import QrCode from './QrCode.vue'
import DriverForm from './DriverForm.vue'
import { Api } from '@/api/endpoints'
import type { AuthStep } from '@/api/types'
import { initialValues } from '@/lib/driverForm'
import { safeHref } from '@/lib/markdown'
import { pollDelayMs } from '@/lib/format'
import { copyText } from '@/lib/clipboard'
import { errorText } from '@/i18n'

const open = defineModel<boolean>('open', { default: false })
const props = defineProps<{ storageId?: number | null; driver?: string; config?: Record<string, unknown>; title?: string; webviewSaved?: string }>()
const emit = defineEmits<{ done: [session: string, step: AuthStep]; switchMode: [] }>()
const session = ref('')
const step = ref<AuthStep | null>(null)
const err = ref('')
const inputs = ref<Record<string, unknown>>({})
const busy = ref(false)
const now = ref(Date.now())
let timer: ReturnType<typeof setTimeout> | null = null
let clock: ReturnType<typeof setInterval> | null = null
let alive = 0

const remaining = computed(() => {
  if (!step.value?.expires_at) return -1
  return Math.max(0, Math.floor((new Date(step.value.expires_at).getTime() - now.value) / 1000))
})
const link = computed(() => safeHref(step.value?.url))

function stop() {
  alive++
  if (timer) clearTimeout(timer)
  timer = null
  if (clock) clearInterval(clock)
  clock = null
}

async function start() {
  stop()
  const gen = alive
  err.value = ''
  step.value = null
  session.value = ''
  try {
    const r = await Api.loginStart(props.storageId || null, props.driver, props.config)
    if (gen !== alive) return
    session.value = r.session
    apply(r.step, gen)
    clock = setInterval(() => (now.value = Date.now()), 1000)
  } catch (e) {
    err.value = errorText(e)
  }
}

function apply(s: AuthStep, gen: number) {
  step.value = s
  if (s.kind === 'input') inputs.value = initialValues(s.fields || [])
  if (s.kind === 'done') {
    stop()
    emit('done', session.value, s)
    setTimeout(() => (open.value = false), 600)
    return
  }
  if (s.kind === 'qrcode' || s.kind === 'url') schedule(gen, pollDelayMs(s.poll_after))
}

function schedule(gen: number, ms: number) {
  if (timer) clearTimeout(timer)
  timer = setTimeout(() => poll(gen), ms)
}

async function poll(gen: number, data?: Record<string, string>) {
  if (gen !== alive || !session.value) return
  try {
    const s = await Api.loginPoll(props.storageId || null, session.value, data)
    if (gen !== alive) return
    apply(s, gen)
  } catch (e) {
    if (gen !== alive) return
    // 网络抖动时继续轮询；会话不存在等错误直接显示
    if ((e as any)?.status === 0) schedule(gen, 3000)
    else err.value = errorText(e)
  }
}

async function submitInputs() {
  busy.value = true
  const data: Record<string, string> = {}
  for (const [k, v] of Object.entries(inputs.value)) data[k] = String(v ?? '')
  await poll(alive, data)
  busy.value = false
}

watch(open, (o) => (o && !props.webviewSaved ? start() : stop()), { immediate: true })

function switchMode() {
  open.value = false
  emit('switchMode')
}
onBeforeUnmount(stop)
</script>

<template>
  <Modal v-model:open="open" :title="title || $t('storages.login')" :width="420">
    <div class="login">
      <div v-if="webviewSaved" class="center saved">
        <Icon name="warning" :size="36" class="warn" />
        <div class="b">{{ $t('storages.webviewSavedTitle') }}</div>
        <div class="msg">{{ $t('storages.webviewSaved', { name: webviewSaved }) }}</div>
      </div>
      <p v-else-if="err" class="err">{{ err }}</p>
      <div v-else-if="!step" class="center"><span class="spin" /></div>
      <template v-else-if="step.kind === 'qrcode'">
        <QrCode :content="step.qr_content" :image="step.qr_image" :size="200" />
        <div class="status" :class="step.status">
          <Icon v-if="step.status === 'scanned'" name="success" :size="16" />
          {{ step.status === 'scanned' ? $t('storages.scanned') : $t('storages.scanHint') }}
        </div>
        <p v-if="step.message" class="msg">{{ step.message }}</p>
        <div v-if="remaining >= 0" class="ld-faint small">{{ $t('storages.expiresIn', { s: remaining }) }}</div>
      </template>
      <template v-else-if="step.kind === 'url'">
        <p class="msg">{{ step.message || $t('storages.openURLHint') }}</p>
        <div v-if="step.user_code" class="code ld-mono" @click="copyText(step.user_code!)">{{ step.user_code }}</div>
        <a v-if="link" class="openlink" :href="link" target="_blank" rel="noopener noreferrer"><Icon name="external-link" :size="15" />{{ $t('storages.openURL') }}</a>
        <div class="ld-faint small"><span class="spin sm" /> {{ $t('storages.waiting') }}</div>
      </template>
      <form v-else-if="step.kind === 'input'" class="inputs" @submit.prevent="submitInputs">
        <p v-if="step.message" class="msg">{{ step.message }}</p>
        <!-- 授权码类：input 步骤带授权页地址，先打开授权页，再把回调地址或授权码粘贴到下面 -->
        <a v-if="link" class="openlink btnlink" :href="link" target="_blank" rel="noopener noreferrer" data-open-auth><Icon name="external-link" :size="15" />{{ $t('storages.openURL') }}</a>
        <DriverForm v-model="inputs" :fields="step.fields || []" :hide-from-auth="false" id-prefix="auth" />
        <Btn type="submit" variant="primary" block :loading="busy">{{ $t('common.continue') }}</Btn>
      </form>
      <div v-else-if="step.kind === 'webview'" class="center">
        <Icon name="warning" :size="36" class="warn" />
        <div class="msg">{{ $t('storages.webviewOnly') }}</div>
      </div>
      <div v-else-if="step.kind === 'done'" class="center ok"><Icon name="success" :size="40" /><div>{{ step.account ? $t('storages.authOkAs', { account: step.account }) : $t('storages.loginOk') }}</div></div>
      <div v-else class="center">
        <Icon name="warning" :size="36" class="warn" />
        <div>{{ step.kind === 'expired' ? $t('storages.qrExpired') : step.message || $t('storages.loginFailed') }}</div>
      </div>
    </div>
    <template #footer>
      <Btn @click="open = false">{{ webviewSaved ? $t('common.close') : $t('common.cancel') }}</Btn>
      <Btn v-if="webviewSaved" variant="primary" @click="switchMode">{{ $t('storages.switchMode') }}</Btn>
      <Btn v-else-if="err || step?.kind === 'expired' || step?.kind === 'failed' || step?.kind === 'qrcode'" icon="refresh" @click="start">{{ $t('storages.refreshQR') }}</Btn>
    </template>
  </Modal>
</template>

<style scoped>
.login { display: flex; flex-direction: column; align-items: center; gap: 12px; min-height: 200px; justify-content: center; text-align: center; }
.status { display: flex; align-items: center; gap: 6px; font-weight: 500; }
.status.scanned { color: var(--success); }
.msg { margin: 0; color: var(--text-2); font-size: 13px; line-height: 1.6; }
.small { font-size: 12px; display: flex; align-items: center; gap: 6px; }
.code { font-size: 24px; letter-spacing: 4px; padding: 8px 16px; background: var(--bg-soft); border-radius: 8px; cursor: copy; }
.openlink { display: inline-flex; align-items: center; gap: 6px; color: var(--accent); text-decoration: none; font-weight: 500; }
.btnlink { align-self: flex-start; }
.inputs { width: 100%; display: flex; flex-direction: column; gap: 14px; text-align: left; }
.center { display: flex; flex-direction: column; align-items: center; gap: 10px; color: var(--text-2); }
.ok { color: var(--success); }
.saved .b { font-weight: 600; color: var(--text); }
.warn { color: var(--warning); }
.err { color: var(--danger); font-size: 13px; }
.spin { display: inline-block; width: 20px; height: 20px; border-radius: 50%; border: 2px solid var(--text-3); border-right-color: transparent; animation: spin .7s linear infinite; }
.spin.sm { width: 12px; height: 12px; }
@keyframes spin { to { transform: rotate(360deg); } }
</style>
