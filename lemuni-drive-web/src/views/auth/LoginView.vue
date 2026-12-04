<script setup lang="ts">
import { ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import AuthFrame from './AuthFrame.vue'
import Btn from '@/components/ui/Btn.vue'
import TextField from '@/components/ui/TextField.vue'
import { Api } from '@/api/endpoints'
import type { LoginResult } from '@/api/types'
import { errorText } from '@/i18n'
import { useSession } from '@/stores/session'

const session = useSession()
const router = useRouter()
const route = useRoute()
const username = ref('')
const password = ref('')
const code = ref('')
const useRecovery = ref(false)
const busy = ref(false)
const err = ref('')
// 已在别处完成密码步骤（例如刷新页面）时直接进入两步验证
const stage = ref<'password' | 'totp'>(session.authState === 'totp_required' ? 'totp' : 'password')

function next() {
  const n = route.query.next
  router.replace(typeof n === 'string' && n.startsWith('/') && !n.startsWith('//') ? n : '/')
}

async function after(r: LoginResult) {
  await session.load()
  if (r.state === 'ok') next()
  else if (r.state === 'totp_setup_required') router.replace({ name: 'totp-setup' })
  else stage.value = 'totp'
}

async function login() {
  busy.value = true
  err.value = ''
  try {
    const r = await Api.login({ username: username.value.trim(), password: password.value })
    password.value = ''
    await after(r)
  } catch (e) {
    err.value = errorText(e)
  } finally {
    busy.value = false
  }
}

async function verify() {
  busy.value = true
  err.value = ''
  try {
    const v = code.value.trim()
    const r = await Api.totp(useRecovery.value ? { recovery_code: v } : { code: v.replace(/\s/g, '') })
    await after({ ...r, state: r?.state || 'ok' })
  } catch (e) {
    err.value = errorText(e)
  } finally {
    busy.value = false
  }
}

async function back() {
  await session.logout()
  stage.value = 'password'
  code.value = ''
  err.value = ''
}
</script>

<template>
  <AuthFrame v-if="stage === 'password'" :title="$t('auth.login')">
    <form class="form" @submit.prevent="login">
      <TextField v-model="username" :label="$t('auth.username')" autocomplete="username" autofocus />
      <TextField v-model="password" type="password" :label="$t('auth.password')" autocomplete="current-password" />
      <p v-if="err" class="err" role="alert">{{ err }}</p>
      <Btn type="submit" variant="primary" block :loading="busy" :disabled="!username.trim() || !password">{{ $t('auth.login') }}</Btn>
    </form>
  </AuthFrame>
  <AuthFrame v-else :title="$t('auth.totpTitle')" :subtitle="useRecovery ? $t('auth.recoveryHintLogin') : $t('auth.totpHint')">
    <form class="form" @submit.prevent="verify">
      <TextField v-model="code" :label="useRecovery ? $t('auth.recoveryCode') : $t('auth.code')" autocomplete="one-time-code" mono autofocus />
      <p v-if="err" class="err" role="alert">{{ err }}</p>
      <Btn type="submit" variant="primary" block :loading="busy" :disabled="code.trim().length < 6">{{ $t('auth.verify') }}</Btn>
      <button type="button" class="link" @click="useRecovery = !useRecovery; code = ''">{{ useRecovery ? $t('auth.useTotp') : $t('auth.useRecovery') }}</button>
      <Btn variant="ghost" block @click="back">{{ $t('common.back') }}</Btn>
    </form>
  </AuthFrame>
</template>

<style scoped>
.form { display: flex; flex-direction: column; gap: 14px; }
.err { margin: 0; color: var(--danger); font-size: 13px; }
.link { border: 0; background: none; color: var(--accent); padding: 0; font-size: 13px; align-self: center; }
</style>
