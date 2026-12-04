<script setup lang="ts">
import { ref } from 'vue'
import { useRouter } from 'vue-router'
import AuthFrame from './AuthFrame.vue'
import Btn from '@/components/ui/Btn.vue'
import TextField from '@/components/ui/TextField.vue'
import InfoTip from '@/components/ui/InfoTip.vue'
import { Api } from '@/api/endpoints'
import { errorText, t } from '@/i18n'
import { useSession } from '@/stores/session'

const session = useSession()
const router = useRouter()
const f = ref({ token: '', username: 'admin', password: '', password2: '' })
const busy = ref(false)
const err = ref('')

async function submit() {
  err.value = ''
  if (f.value.password.length < 10) {
    err.value = t('auth.passwordTooShort')
    return
  }
  if (f.value.password !== f.value.password2) {
    err.value = t('auth.passwordMismatch')
    return
  }
  busy.value = true
  try {
    await Api.setup({ token: f.value.token.trim(), username: f.value.username.trim(), password: f.value.password })
    f.value.password = f.value.password2 = ''
    await session.load()
    router.replace({ name: 'totp-setup' })
  } catch (e) {
    err.value = errorText(e)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <AuthFrame :title="$t('auth.setupTitle')" :subtitle="$t('auth.setupHint')" :width="440">
    <form class="form" @submit.prevent="submit">
      <TextField v-model="f.token" :label="$t('auth.setupToken')" mono autofocus autocomplete="off">
        <template #label><InfoTip :text="$t('auth.setupTokenInfo')" /></template>
      </TextField>
      <TextField v-model="f.username" :label="$t('auth.adminUsername')" autocomplete="username" />
      <TextField v-model="f.password" type="password" :label="$t('auth.password')" autocomplete="new-password">
        <template #label><InfoTip :text="$t('auth.passwordRule')" /></template>
      </TextField>
      <TextField v-model="f.password2" type="password" :label="$t('auth.passwordConfirm')" autocomplete="new-password" />
      <p v-if="err" class="err" role="alert">{{ err }}</p>
      <Btn type="submit" variant="primary" block :loading="busy" :disabled="!f.token.trim() || !f.username.trim() || !f.password">{{ $t('auth.setupNext') }}</Btn>
    </form>
  </AuthFrame>
</template>

<style scoped>
.form { display: flex; flex-direction: column; gap: 14px; }
.err { margin: 0; color: var(--danger); font-size: 13px; }
</style>
