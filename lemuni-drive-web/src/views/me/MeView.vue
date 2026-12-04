<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import PageHeader from '@/components/PageHeader.vue'
import Icon from '@/components/icons/Icon.vue'
import IconBtn from '@/components/ui/IconBtn.vue'
import Btn from '@/components/ui/Btn.vue'
import Modal from '@/components/ui/Modal.vue'
import TextField from '@/components/ui/TextField.vue'
import InfoTip from '@/components/ui/InfoTip.vue'
import QrCode from '@/components/QrCode.vue'
import RecoveryCodes from '@/components/RecoveryCodes.vue'
import TokensSection from './TokensSection.vue'
import { Api } from '@/api/endpoints'
import type { SessionInfo } from '@/api/types'
import { useSession } from '@/stores/session'
import { useToast } from '@/stores/toast'
import { confirmDialog } from '@/lib/confirm'
import { withReauth } from '@/lib/reauth'
import { formatTime } from '@/lib/format'
import { errorText, t } from '@/i18n'

const session = useSession()
const toast = useToast()

// ---- 资料 ----
const displayName = ref(session.user?.display_name || '')
const savingProfile = ref(false)
async function saveProfile() {
  savingProfile.value = true
  try {
    const u = await Api.updateMe({ display_name: displayName.value.trim() })
    if (u && session.user) session.user = { ...session.user, ...u }
    toast.success(t('common.saved'))
  } catch (e) {
    toast.error(errorText(e))
  } finally {
    savingProfile.value = false
  }
}

// ---- 改密码 ----
const pw = reactive({ current: '', next: '', next2: '', busy: false, err: '' })
async function changePassword() {
  pw.err = ''
  if (pw.next.length < 10) return (pw.err = t('auth.passwordTooShort'))
  if (pw.next !== pw.next2) return (pw.err = t('auth.passwordMismatch'))
  pw.busy = true
  try {
    await Api.changePassword({ current_password: pw.current, new_password: pw.next })
    Object.assign(pw, { current: '', next: '', next2: '' })
    toast.success(t('me.passwordChanged'))
    await loadSessions()
  } catch (e) {
    pw.err = errorText(e)
  } finally {
    pw.busy = false
  }
}

// ---- 两步验证（重新绑定） ----
const totp = reactive({ open: false, uri: '', secret: '', code: '', codes: [] as string[], busy: false, err: '', showSecret: false })
async function rebind() {
  try {
    const r = await withReauth(() => Api.totpSetup())
    Object.assign(totp, { open: true, uri: r.otpauth_uri, secret: r.secret, code: '', codes: [], err: '', showSecret: false })
  } catch (e) {
    toast.error(errorText(e))
  }
}
async function confirmTotp() {
  totp.busy = true
  totp.err = ''
  try {
    const r = await Api.totpConfirm(totp.code.replace(/\s/g, ''))
    totp.codes = r.recovery_codes || []
    totp.secret = ''
    totp.uri = ''
    await session.load()
    if (!totp.codes.length) totp.open = false
  } catch (e) {
    totp.err = errorText(e)
  } finally {
    totp.busy = false
  }
}

// ---- 登录设备 ----
const sessions = ref<SessionInfo[]>([])
async function loadSessions() {
  try {
    sessions.value = await Api.sessions()
  } catch {
    sessions.value = []
  }
}
async function revokeSession(s: SessionInfo) {
  if (!(await confirmDialog({ title: t('me.revokeTitle'), message: t('me.revokeMsg', { name: s.client || s.user_agent || s.ip || s.id }), danger: true, okText: t('me.revoke') }))) return
  try {
    await Api.revokeSession(s.id)
    await loadSessions()
  } catch (e) {
    toast.error(errorText(e))
  }
}
function deviceLabel(s: SessionInfo) {
  if (s.client) return s.client
  const ua = s.user_agent || ''
  const os = /Windows/.test(ua) ? 'Windows' : /Mac OS X|Macintosh/.test(ua) ? 'macOS' : /Android/.test(ua) ? 'Android' : /iPhone|iPad/.test(ua) ? 'iOS' : /Linux/.test(ua) ? 'Linux' : ''
  const br = /Edg\//.test(ua) ? 'Edge' : /Chrome\//.test(ua) ? 'Chrome' : /Firefox\//.test(ua) ? 'Firefox' : /Safari\//.test(ua) ? 'Safari' : ''
  return [br, os].filter(Boolean).join(' · ') || t('me.unknownDevice')
}

onMounted(() => {
  if (!session.localOwner) void loadSessions()
})
</script>

<template>
  <div class="ld-page narrow">
    <PageHeader :title="$t('nav.me')" />

    <section v-if="session.user" class="ld-section">
      <h3>{{ $t('me.profile') }}</h3>
      <div class="ld-card box">
        <div class="ld-form">
          <TextField :model-value="session.user.username" :label="$t('auth.username')" disabled />
          <TextField v-model="displayName" :label="$t('users.displayName')" />
        </div>
        <div class="foot"><Btn size="sm" variant="primary" :loading="savingProfile" @click="saveProfile">{{ $t('common.save') }}</Btn></div>
      </div>
    </section>

    <section v-if="session.user" class="ld-section">
      <h3>{{ $t('me.password') }}<InfoTip :text="$t('me.passwordInfo')" /></h3>
      <form class="ld-card box" @submit.prevent="changePassword">
        <div class="ld-form">
          <TextField v-model="pw.current" type="password" :label="$t('me.currentPassword')" autocomplete="current-password" class="full" />
          <TextField v-model="pw.next" type="password" :label="$t('me.newPassword')" autocomplete="new-password" />
          <TextField v-model="pw.next2" type="password" :label="$t('auth.passwordConfirm')" autocomplete="new-password" />
        </div>
        <p v-if="pw.err" class="err">{{ pw.err }}</p>
        <div class="foot"><Btn type="submit" size="sm" variant="primary" :loading="pw.busy" :disabled="!pw.current || !pw.next">{{ $t('me.changePassword') }}</Btn></div>
      </form>
    </section>

    <section v-if="session.user" class="ld-section">
      <h3>{{ $t('me.totp') }}<InfoTip :text="$t('me.totpInfo')" /></h3>
      <div class="ld-card box row">
        <Icon name="shield" :size="20" :class="session.user.totp_enabled ? 'ok' : 'bad'" />
        <div class="grow">
          <div class="b">{{ session.user.totp_enabled ? $t('me.totpOn') : $t('me.totpOff') }}</div>
          <div v-if="session.user.recovery_left != null" class="ld-faint small">{{ $t('me.recoveryLeft', { n: session.user.recovery_left }) }}</div>
        </div>
        <Btn size="sm" icon="qrcode" @click="rebind">{{ $t('me.rebind') }}</Btn>
      </div>
    </section>

    <section v-if="session.user" class="ld-section">
      <h3>{{ $t('me.sessions') }}<InfoTip :text="$t('me.sessionsInfo')" /></h3>
      <div class="ld-card">
        <div v-if="!sessions.length" class="ld-empty">{{ $t('me.noSessions') }}</div>
        <div v-for="s in sessions" :key="s.id" class="sess">
          <Icon :name="s.kind === 'device' ? 'monitor' : 'globe'" :size="18" class="ld-faint" />
          <div class="grow">
            <div class="b">{{ deviceLabel(s) }}<span v-if="s.current" class="ld-badge accent">{{ $t('me.thisDevice') }}</span><span class="ld-badge">{{ $t('me.kind.' + (s.kind === 'device' ? 'device' : 'web')) }}</span></div>
            <div class="ld-faint small">{{ s.ip }} · {{ $t('me.lastSeen') }} {{ formatTime(s.last_seen || s.created) }}</div>
          </div>
          <IconBtn v-if="!s.current" icon="logout" :label="$t('me.revoke')" @click="revokeSession(s)" />
        </div>
      </div>
    </section>

    <section class="ld-section">
      <h3>{{ $t('me.tokens') }}<InfoTip :text="$t('me.tokensInfo')" :width="340" /></h3>
      <TokensSection />
    </section>

    <Modal v-model:open="totp.open" :title="totp.codes.length ? $t('auth.recoveryTitle') : $t('me.rebind')" :width="420">
      <template v-if="!totp.codes.length">
        <p class="hint">{{ $t('me.rebindHint') }}</p>
        <div class="qr"><QrCode v-if="totp.uri" :content="totp.uri" :size="184" /></div>
        <button class="lnk" type="button" @click="totp.showSecret = !totp.showSecret">{{ $t('auth.bindManual') }}</button>
        <code v-if="totp.showSecret" class="secret">{{ totp.secret }}</code>
        <form class="tform" @submit.prevent="confirmTotp">
          <TextField v-model="totp.code" :label="$t('auth.code')" mono autocomplete="one-time-code" />
          <p v-if="totp.err" class="err">{{ totp.err }}</p>
          <Btn type="submit" variant="primary" block :loading="totp.busy" :disabled="totp.code.replace(/\s/g, '').length !== 6">{{ $t('auth.bind') }}</Btn>
        </form>
      </template>
      <template v-else>
        <p class="hint">{{ $t('auth.recoveryHint') }}</p>
        <RecoveryCodes :codes="totp.codes" />
        <Btn variant="primary" block class="mt" @click="totp.open = false; totp.codes = []">{{ $t('auth.recoverySaved') }}</Btn>
      </template>
    </Modal>
  </div>
</template>

<style scoped>
.narrow { max-width: 860px; }
.ld-section h3 { display: flex; align-items: center; gap: 6px; margin-bottom: 10px; }
.box { padding: 16px 18px; }
.row { display: flex; align-items: center; gap: 12px; }
.grow { flex: 1; min-width: 0; }
.b { font-weight: 500; display: flex; align-items: center; gap: 6px; flex-wrap: wrap; }
.small { font-size: 12.5px; }
.ok { color: var(--success); } .bad { color: var(--warning); }
.foot { display: flex; justify-content: flex-end; margin-top: 14px; }
.err { color: var(--danger); margin: 10px 0 0; font-size: 13px; }
.sess { display: flex; align-items: center; gap: 12px; padding: 12px 16px; border-bottom: 1px solid var(--border); }
.sess:last-child { border-bottom: 0; }
.hint { margin: 0 0 12px; color: var(--text-2); font-size: 13px; line-height: 1.6; }
.qr { display: flex; justify-content: center; margin-bottom: 8px; }
.lnk { border: 0; background: none; color: var(--accent); padding: 0; font-size: 13px; display: block; margin: 0 auto 8px; }
.secret { display: block; text-align: center; font-family: var(--font-mono); font-size: 13px; background: var(--bg-soft); border-radius: 6px; padding: 8px; margin-bottom: 12px; word-break: break-all; user-select: all; }
.tform { display: flex; flex-direction: column; gap: 12px; }
.mt { margin-top: 16px; }
</style>
