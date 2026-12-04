<script setup lang="ts">
// MCP OAuth 授权页（docs/spec.md §13.1）：AI 客户端把用户带到 /oauth/authorize，服务端原样跳到这里。
// 用户已用密码 + 两步验证登录；在这里勾选授权范围（与 MCP 令牌相同），授权需要 10 分钟内验证过身份。
// 授权或拒绝后跳回客户端的回调地址（由后端校验并拼好，前端不自己拼）。
import { computed, onMounted, reactive, ref } from 'vue'
import { useRoute } from 'vue-router'
import AuthFrame from './AuthFrame.vue'
import Btn from '@/components/ui/Btn.vue'
import Select from '@/components/ui/Select.vue'
import Switch from '@/components/ui/Switch.vue'
import InfoTip from '@/components/ui/InfoTip.vue'
import Icon from '@/components/icons/Icon.vue'
import GrantsEditor from '@/components/GrantsEditor.vue'
import { Api } from '@/api/endpoints'
import type { OAuthInfo, OAuthRequest, PathGrant } from '@/api/types'
import { withReauth } from '@/lib/reauth'
import { defaultScope, validateGrants } from '@/lib/perms'
import { errorText, t } from '@/i18n'

const route = useRoute()
const info = ref<OAuthInfo | null>(null)
const loadErr = ref('')
const busy = ref(false)
const err = ref('')
const leaving = ref('')

const f = reactive({
  storages: defaultScope().storages as PathGrant[],
  hostPaths: [] as PathGrant[],
  manage: false,
  purge: false,
  expires: '90',
})

function q(k: string): string {
  const v = route.query[k]
  return typeof v === 'string' ? v : ''
}
const req = computed<OAuthRequest>(() => ({
  response_type: q('response_type'),
  client_id: q('client_id'),
  redirect_uri: q('redirect_uri'),
  state: q('state') || undefined,
  scope: q('scope') || undefined,
  code_challenge: q('code_challenge'),
  code_challenge_method: q('code_challenge_method'),
  resource: q('resource') || undefined,
}))
const client = computed(() => info.value?.client_name || t('oauth.unknownClient'))

onMounted(async () => {
  if (!req.value.client_id || !req.value.redirect_uri) {
    loadErr.value = t('oauth.missing')
    return
  }
  try {
    info.value = await Api.oauthInfo(req.value)
  } catch (e) {
    loadErr.value = errorText(e)
  }
})

function go(url: string) {
  leaving.value = url
  window.location.assign(url)
}

function expiresAt(): string | null {
  if (f.expires === 'never') return null
  return new Date(Date.now() + Number(f.expires) * 86400000).toISOString()
}

async function approve() {
  err.value = ''
  const s = validateGrants(f.storages)
  const h = validateGrants(f.hostPaths, true)
  if (s.problems.length || h.problems.length) return (err.value = t('grants.fix'))
  if (!s.grants.length && !h.grants.length) return (err.value = t('tokens.errEmpty'))
  busy.value = true
  try {
    const grant = { storages: s.grants, host_paths: info.value?.can_host ? h.grants : [], manage: f.manage, purge: f.purge }
    const r = await withReauth(() => Api.oauthConsent(req.value, grant, expiresAt()))
    go(r.redirect)
  } catch (e) {
    err.value = errorText(e)
  } finally {
    busy.value = false
  }
}

async function deny() {
  err.value = ''
  busy.value = true
  try {
    const r = await Api.oauthConsent(req.value, null, null)
    go(r.redirect)
  } catch (e) {
    err.value = errorText(e)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <AuthFrame v-if="leaving" :title="$t('oauth.redirecting')">
    <a class="manual" :href="leaving" rel="noreferrer">{{ $t('oauth.manualReturn') }}</a>
  </AuthFrame>

  <AuthFrame v-else-if="loadErr || (info && !info.ok)" :title="$t('oauth.invalidTitle')" :width="480">
    <p class="msg">{{ loadErr || info?.error_description || info?.error }}</p>
    <div class="actions">
      <Btn v-if="info?.redirect" variant="primary" @click="go(info.redirect)">{{ $t('oauth.backToApp') }}</Btn>
      <RouterLink v-else to="/" class="home">{{ $t('oauth.home') }}</RouterLink>
    </div>
  </AuthFrame>

  <AuthFrame v-else-if="info" :title="$t('oauth.title', { client })" :subtitle="$t('oauth.sub', { client })" :width="600">
    <dl class="meta">
      <dt>{{ $t('oauth.signedInAs') }}</dt><dd>{{ info.username }}</dd>
      <template v-if="info.redirect_host"><dt>{{ $t('oauth.redirectTo') }}</dt><dd class="ld-mono">{{ info.redirect_host }}</dd></template>
    </dl>

    <form class="form" @submit.prevent>
      <div class="ld-label">{{ $t('oauth.storages') }}<InfoTip :text="$t('tokens.storagesInfo')" :width="320" /></div>
      <GrantsEditor v-model="f.storages" />

      <template v-if="info.can_host">
        <div class="ld-label mt">{{ $t('oauth.hostPaths') }}<InfoTip :text="$t('tokens.hostPathsInfo')" :width="320" /></div>
        <GrantsEditor v-model="f.hostPaths" host />
        <div v-if="f.hostPaths.length" class="warn"><Icon name="warning" :size="14" />{{ $t('oauth.warnHost') }}</div>
      </template>

      <label class="flag mt"><span>{{ $t('tokens.manage') }}<InfoTip :text="$t('tokens.manageInfo')" /></span><Switch v-model="f.manage" /></label>
      <label class="flag"><span>{{ $t('tokens.purge') }}<InfoTip :text="$t('tokens.purgeInfo')" /></span><Switch v-model="f.purge" /></label>
      <div v-if="f.purge" class="warn"><Icon name="warning" :size="14" />{{ $t('tokens.purgeWarn') }}</div>

      <div class="ld-field mt">
        <span class="ld-label">{{ $t('oauth.expires') }}</span>
        <Select v-model="f.expires" :options="[{ value: '30', label: $t('expires.d30') }, { value: '90', label: $t('expires.d90') }, { value: '365', label: $t('expires.d365') }, { value: 'never', label: $t('expires.never') }]" />
      </div>
      <p class="ld-faint small">{{ $t('tokens.effective') }} {{ $t('oauth.revokeHint') }}</p>
      <p v-if="err" class="err" role="alert">{{ err }}</p>
      <div class="actions">
        <Btn :disabled="busy" @click="deny">{{ $t('oauth.deny') }}</Btn>
        <Btn variant="primary" :loading="busy" @click="approve">{{ $t('oauth.approve') }}</Btn>
      </div>
    </form>
  </AuthFrame>

  <AuthFrame v-else :title="$t('oauth.redirecting')"><div class="spin" /></AuthFrame>
</template>

<style scoped>
.meta { display: grid; grid-template-columns: auto 1fr; gap: 4px 14px; margin: 0 0 18px; font-size: 13px; }
.meta dt { color: var(--text-3); }
.meta dd { margin: 0; word-break: break-all; }
.form { display: flex; flex-direction: column; gap: 10px; }
.mt { margin-top: 10px; }
.flag { display: flex; align-items: center; justify-content: space-between; gap: 12px; font-size: 13.5px; }
.flag span { display: inline-flex; align-items: center; gap: 4px; }
.warn { display: flex; gap: 6px; align-items: flex-start; color: var(--danger); font-size: 12.5px; }
.small { font-size: 12.5px; margin: 4px 0 0; line-height: 1.6; }
.err { color: var(--danger); margin: 0; font-size: 13px; }
.msg { margin: 0 0 16px; font-size: 13.5px; line-height: 1.6; color: var(--text-2); word-break: break-word; }
.actions { display: flex; justify-content: flex-end; gap: 8px; margin-top: 8px; }
.home, .manual { font-size: 13.5px; color: var(--accent); }
.spin { width: 18px; height: 18px; border-radius: 50%; border: 2px solid var(--text-3); border-right-color: transparent; animation: spin .7s linear infinite; }
@keyframes spin { to { transform: rotate(360deg); } }
</style>
