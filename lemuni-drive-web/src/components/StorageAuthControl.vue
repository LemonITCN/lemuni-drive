<script setup lang="ts">
// 存储表单里登录方式下拉右边的登录按钮与状态（docs/desktop.md §6.1.1）：
// 按钮文字随登录方式变化；状态为 未登录 / 已登录：<账号> / 需要重新登录 / 先保存再登录。
import { computed } from 'vue'
import Btn from '@/components/ui/Btn.vue'
import Icon from '@/components/icons/Icon.vue'
import type { AuthState, LoginAction } from '@/lib/driverForm'
import { t } from '@/i18n'

const props = defineProps<{ action: LoginAction; state: AuthState; account?: string; hideButton?: boolean }>()
defineEmits<{ login: [] }>()

const ICONS: Record<LoginAction, string> = { qr: 'qrcode', web: 'globe', cookie: 'paste', token: 'key', device: 'monitor', auth: 'external-link', none: 'check' }
const text = computed(() => {
  if (props.state === 'ok') return props.account ? t('storages.authOkAs', { account: props.account }) : t('storages.authOk')
  if (props.state === 'expired') return t('storages.authExpired')
  if (props.state === 'save_first') return t('storages.authSaveFirst')
  return t('storages.authNone')
})
</script>

<template>
  <div class="sac">
    <Btn v-if="!hideButton && action !== 'none'" size="md" :variant="state === 'none' || state === 'expired' ? 'primary' : 'secondary'" :icon="ICONS[action]"
      :disabled="state === 'save_first'" data-login-btn @click="$emit('login')">
      {{ $t('storages.loginAction.' + action) }}
    </Btn>
    <span class="st" :class="state" data-auth-state :title="text">
      <Icon v-if="state === 'ok'" name="success" :size="14" />
      <Icon v-else-if="state === 'expired'" name="warning" :size="14" />
      <span class="ld-ellipsis">{{ text }}</span>
    </span>
  </div>
</template>

<style scoped>
.sac { display: inline-flex; align-items: center; gap: 10px; min-width: 0; flex: 1 1 auto; }
.st { display: inline-flex; align-items: center; gap: 5px; font-size: 13px; color: var(--text-3); min-width: 0; }
.st.ok { color: var(--success); }
.st.expired { color: var(--warning); }
.st .ld-icon { flex: none; }
</style>
