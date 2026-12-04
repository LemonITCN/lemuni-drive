<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import AuthFrame from './AuthFrame.vue'
import Btn from '@/components/ui/Btn.vue'
import TextField from '@/components/ui/TextField.vue'
import QrCode from '@/components/QrCode.vue'
import RecoveryCodes from '@/components/RecoveryCodes.vue'
import { Api } from '@/api/endpoints'
import { errorText } from '@/i18n'
import { useSession } from '@/stores/session'

const session = useSession()
const router = useRouter()
const uri = ref('')
const secret = ref('')
const showSecret = ref(false)
const code = ref('')
const busy = ref(false)
const err = ref('')
const codes = ref<string[]>([])

onMounted(async () => {
  try {
    const r = await Api.totpSetup()
    secret.value = r.secret
    uri.value = r.otpauth_uri
  } catch (e) {
    err.value = errorText(e)
  }
})

async function confirm() {
  busy.value = true
  err.value = ''
  try {
    const r = await Api.totpConfirm(code.value.replace(/\s/g, ''))
    codes.value = r.recovery_codes || []
    if (!codes.value.length) await done()
  } catch (e) {
    err.value = errorText(e)
  } finally {
    busy.value = false
  }
}

async function done() {
  await session.load()
  router.replace('/')
}

async function logout() {
  await session.logout()
  router.replace({ name: 'login' })
}
</script>

<template>
  <AuthFrame v-if="!codes.length" :title="$t('auth.bindTitle')" :subtitle="$t('auth.bindHint')" :width="420">
    <div class="qr"><QrCode v-if="uri" :content="uri" :size="184" /></div>
    <button class="link" type="button" @click="showSecret = !showSecret">{{ $t('auth.bindManual') }}</button>
    <code v-if="showSecret" class="secret">{{ secret }}</code>
    <form class="form" @submit.prevent="confirm">
      <TextField v-model="code" :label="$t('auth.code')" autocomplete="one-time-code" mono autofocus />
      <p v-if="err" class="err" role="alert">{{ err }}</p>
      <Btn type="submit" variant="primary" block :loading="busy" :disabled="code.replace(/\s/g, '').length !== 6">{{ $t('auth.bind') }}</Btn>
      <Btn variant="ghost" block @click="logout">{{ $t('auth.logout') }}</Btn>
    </form>
  </AuthFrame>
  <AuthFrame v-else :title="$t('auth.recoveryTitle')" :subtitle="$t('auth.recoveryHint')" :width="420">
    <RecoveryCodes :codes="codes" />
    <Btn variant="primary" block class="mt" @click="done">{{ $t('auth.recoverySaved') }}</Btn>
  </AuthFrame>
</template>

<style scoped>
.qr { display: flex; justify-content: center; margin: 4px 0 10px; min-height: 202px; }
.link { border: 0; background: none; color: var(--accent); padding: 0; font-size: 13px; display: block; margin: 0 auto 8px; }
.secret { display: block; text-align: center; font-family: var(--font-mono); font-size: 13px; background: var(--bg-soft); border-radius: 6px; padding: 8px; margin-bottom: 12px; word-break: break-all; user-select: all; }
.form { display: flex; flex-direction: column; gap: 12px; margin-top: 8px; }
.err { margin: 0; color: var(--danger); font-size: 13px; }
.mt { margin-top: 16px; }
</style>
