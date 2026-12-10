<script setup lang="ts">
// 设置页里的三个分组共用本组件（docs/desktop.md §6.1）：
//   general 通用（外观与语言；管理员另有时区、回收站、并发、本机目录白名单、升级等内核设置）
//   server  Web 端（管理员）
//   ai      MCP 令牌与 AI 接入（自己的令牌；管理员另有本机默认 AI 权限）
import { computed, onMounted, ref } from 'vue'
import PageHeader from '@/components/PageHeader.vue'
import Icon from '@/components/icons/Icon.vue'
import Btn from '@/components/ui/Btn.vue'
import Switch from '@/components/ui/Switch.vue'
import InfoTip from '@/components/ui/InfoTip.vue'
import TextField from '@/components/ui/TextField.vue'
import Segmented from '@/components/ui/Segmented.vue'
import GrantsEditor from '@/components/GrantsEditor.vue'
import TokensSection from './me/TokensSection.vue'
import { Api } from '@/api/endpoints'
import type { ServerStatus, Settings, TokenScope } from '@/api/types'
import { useSession } from '@/stores/session'
import { useToast } from '@/stores/toast'
import { useUI } from '@/stores/ui'
import { withReauth } from '@/lib/reauth'
import { normalizeScope, validateGrants } from '@/lib/perms'
import { setTheme, themePref, type ThemePref } from '@/lib/theme'
import { errorText, setLocale, t } from '@/i18n'

const props = withDefaults(defineProps<{ section?: 'general' | 'server' | 'ai' }>(), { section: 'general' })
const session = useSession()
const toast = useToast()
const ui = useUI()
const server = ref<ServerStatus | null>(null)
const serverForm = ref({ listen: '', public_url: '', trusted: '', allow_plain_http: false, private_only: true })
const settings = ref<Settings>({})
const rootsText = ref('')
const aiScope = ref<TokenScope>(normalizeScope({}))
const busy = ref('')
const lang = ref(t('lang') === 'en' ? 'en' : 'zh-CN')
const theme = ref<ThemePref>(themePref.value)

const isAdmin = computed(() => session.isAdmin)
const title = computed(() => t(props.section === 'server' ? 'nav.server' : props.section === 'ai' ? 'nav.tokens' : 'nav.general'))

async function load() {
  try {
    const needServer = props.section === 'server'
    const needSettings = props.section !== 'server' && session.isAdmin
    const [s, st] = await Promise.all([needServer ? Api.server().catch(() => null) : null, needSettings ? Api.settings() : null])
    server.value = s
    if (s) serverForm.value = { listen: s.listen || '', public_url: s.public_url || '', trusted: (s.trusted_proxies || []).join('\n'), allow_plain_http: !!s.allow_plain_http, private_only: s.private_only !== false }
    if (!needSettings) return
    settings.value = st || {}
    rootsText.value = (st?.local_allowed_roots || []).join('\n')
    aiScope.value = normalizeScope(st?.ai_default_scope || {})
  } catch (e) {
    toast.error(errorText(e))
  }
}
onMounted(load)

const canToggle = computed(() => !!server.value?.can_toggle || (session.localOwner && !ui.managing))
async function toggleServer(v: boolean) {
  busy.value = 'toggle'
  try {
    server.value = await withReauth(() => Api.updateServer({ enabled: v }))
  } catch (e) {
    toast.error(errorText(e))
  } finally {
    busy.value = ''
  }
}
async function saveServer() {
  busy.value = 'server'
  try {
    const f = serverForm.value
    if (f.public_url && !/^https:\/\//i.test(f.public_url.trim())) throw new Error(t('settings.publicURLHttps'))
    server.value = await withReauth(() => Api.updateServer({
      listen: f.listen.trim(),
      public_url: f.public_url.trim(),
      trusted_proxies: f.trusted.split(/[\n,]/).map((x) => x.trim()).filter(Boolean),
      allow_plain_http: f.allow_plain_http,
      private_only: f.private_only,
    }))
    toast.success(t('common.saved'))
  } catch (e) {
    toast.error(errorText(e))
  } finally {
    busy.value = ''
  }
}
async function saveSettings() {
  busy.value = 'settings'
  try {
    settings.value = await withReauth(() => Api.updateSettings({
      timezone: settings.value.timezone,
      trash_retention_days: Number(settings.value.trash_retention_days) || 0,
      allow_user_storages: !!settings.value.allow_user_storages,
      local_allowed_roots: rootsText.value.split('\n').map((x) => x.trim()).filter(Boolean),
      task_concurrency: Number(settings.value.task_concurrency) || undefined,
      update_check: !!settings.value.update_check,
      auto_update: !!settings.value.auto_update,
    }))
    toast.success(t('common.saved'))
  } catch (e) {
    toast.error(errorText(e))
  } finally {
    busy.value = ''
  }
}
async function saveAIScope() {
  const s = validateGrants(aiScope.value.storages)
  const h = validateGrants(aiScope.value.host_paths, true)
  if (s.problems.length || h.problems.length) return toast.error(t('grants.fix'))
  busy.value = 'ai'
  try {
    await withReauth(() => Api.updateSettings({ ai_default_scope: { ...aiScope.value, storages: s.grants, host_paths: h.grants } }))
    toast.success(t('common.saved'))
  } catch (e) {
    toast.error(errorText(e))
  } finally {
    busy.value = ''
  }
}
function onLang(v: string) {
  lang.value = v
  setLocale(v)
}
function onTheme(v: string) {
  theme.value = v as ThemePref
  setTheme(v as ThemePref)
}
</script>

<template>
  <div class="ld-page narrow">
    <PageHeader :title="title" />

    <section v-if="section === 'general'" class="ld-section">
      <h3>{{ $t('settings.appearance') }}<InfoTip :text="$t('settings.appearanceInfo')" /></h3>
      <div class="ld-card box">
        <div class="row"><span>{{ $t('settings.theme') }}</span><Segmented :model-value="theme" :options="[{ value: 'system', label: $t('shell.themeSystem') }, { value: 'light', label: $t('shell.themeLight') }, { value: 'dark', label: $t('shell.themeDark') }]" @update:model-value="onTheme" /></div>
        <div class="row mt"><span>{{ $t('settings.language') }}</span><Segmented :model-value="lang" :options="[{ value: 'zh-CN', label: '中文' }, { value: 'en', label: 'English' }]" @update:model-value="onLang" /></div>
      </div>
    </section>

    <section v-if="section === 'server'" class="ld-section">
      <h3>{{ $t('settings.server') }}<InfoTip :text="$t('settings.serverInfo')" :width="340" /></h3>
      <div class="ld-card box">
        <div class="row">
          <div>
            <div class="b">{{ $t('settings.serverEnabled') }}</div>
            <div class="ld-faint small">
              <template v-if="server?.running">{{ $t('settings.listening', { addr: server.listen }) }}</template>
              <template v-else>{{ $t('settings.notRunning') }}</template>
            </div>
          </div>
          <Switch :model-value="!!server?.enabled" :disabled="!canToggle || busy === 'toggle'" @update:model-value="toggleServer" />
        </div>
        <div v-if="!canToggle" class="note"><Icon name="info" :size="14" />{{ $t('settings.toggleLocalOnly') }}</div>
        <div v-if="server?.error" class="note danger"><Icon name="warning" :size="14" />{{ server.error }}</div>
        <div class="ld-form mt">
          <TextField v-model="serverForm.listen" :label="$t('settings.listen')" placeholder="127.0.0.1:7800" mono>
            <template #label><InfoTip :text="$t('settings.listenInfo')" /></template>
          </TextField>
          <TextField v-model="serverForm.public_url" :label="$t('settings.publicURL')" placeholder="https://drive.example.com" mono>
            <template #label><InfoTip :text="$t('settings.publicURLInfo')" /></template>
          </TextField>
          <div class="ld-field full">
            <span class="ld-label">{{ $t('settings.trustedProxies') }}<InfoTip :text="$t('settings.trustedProxiesInfo')" :width="320" /></span>
            <textarea v-model="serverForm.trusted" class="ld-textarea ld-mono" rows="2" placeholder="127.0.0.1&#10;10.0.0.0/8" />
          </div>
          <label class="flag full">
            <span>{{ $t('settings.allowPlainHttp') }}<InfoTip :text="$t('settings.allowPlainHttpInfo')" :width="320" /></span>
            <Switch v-model="serverForm.allow_plain_http" />
          </label>
          <div v-if="serverForm.allow_plain_http" class="note danger full"><Icon name="warning" :size="14" />{{ $t('settings.plainWarn') }}</div>
          <label v-if="serverForm.allow_plain_http" class="flag full">
            <span>{{ $t('settings.privateOnly') }}<InfoTip :text="$t('settings.privateOnlyInfo')" /></span>
            <Switch v-model="serverForm.private_only" />
          </label>
        </div>
        <div class="foot"><Btn variant="primary" size="sm" :loading="busy === 'server'" @click="saveServer">{{ $t('common.save') }}</Btn></div>
      </div>
    </section>

    <section v-if="section === 'general' && isAdmin" class="ld-section">
      <h3>{{ $t('settings.general') }}</h3>
      <div class="ld-card box">
        <div class="ld-form">
          <TextField :model-value="settings.timezone || ''" @update:model-value="(v: string) => (settings.timezone = v)" :label="$t('settings.timezone')" placeholder="Asia/Shanghai">
            <template #label><InfoTip :text="$t('settings.timezoneInfo')" /></template>
          </TextField>
          <label class="ld-field"><span class="ld-label">{{ $t('settings.trashDays') }}<InfoTip :text="$t('settings.trashDaysInfo')" /></span><input v-model.number="settings.trash_retention_days" type="number" min="0" class="ld-select" /></label>
          <label class="ld-field"><span class="ld-label">{{ $t('settings.concurrency') }}<InfoTip :text="$t('settings.concurrencyInfo')" /></span><input v-model.number="settings.task_concurrency" type="number" min="1" max="32" class="ld-select" /></label>
          <label class="flag full"><span>{{ $t('settings.allowUserStorages') }}<InfoTip :text="$t('settings.allowUserStoragesInfo')" /></span><Switch :model-value="!!settings.allow_user_storages" @update:model-value="(v) => (settings.allow_user_storages = v)" /></label>
          <div class="ld-field full">
            <span class="ld-label">{{ $t('settings.localRoots') }}<InfoTip :text="$t('settings.localRootsInfo')" :width="320" /></span>
            <textarea v-model="rootsText" class="ld-textarea ld-mono" rows="3" placeholder="/srv/data&#10;D:\Share" />
          </div>
          <label class="flag full"><span>{{ $t('settings.updateCheck') }}</span><Switch :model-value="!!settings.update_check" @update:model-value="(v) => (settings.update_check = v)" /></label>
          <label class="flag full"><span>{{ $t('settings.autoUpdate') }}<InfoTip :text="$t('settings.autoUpdateInfo')" /></span><Switch :model-value="!!settings.auto_update" @update:model-value="(v) => (settings.auto_update = v)" /></label>
        </div>
        <div class="foot"><Btn variant="primary" size="sm" :loading="busy === 'settings'" @click="saveSettings">{{ $t('common.save') }}</Btn></div>
      </div>
    </section>

    <section v-if="section === 'ai'" class="ld-section">
      <h3>{{ $t('me.tokens') }}<InfoTip :text="$t('me.tokensInfo')" :width="340" /></h3>
      <TokensSection />
    </section>

    <section v-if="section === 'ai' && isAdmin" class="ld-section">
      <h3>{{ $t('settings.aiDefault') }}<InfoTip :text="$t('settings.aiDefaultInfo')" :width="340" /></h3>
      <div class="ld-card box">
        <div class="ld-label">{{ $t('tokens.storages') }}</div>
        <GrantsEditor v-model="aiScope.storages" />
        <div class="ld-label mt">{{ $t('tokens.hostPaths') }}<InfoTip :text="$t('tokens.hostPathsInfo')" /></div>
        <GrantsEditor v-model="aiScope.host_paths" host />
        <label class="flag mt"><span>{{ $t('tokens.manage') }}<InfoTip :text="$t('tokens.manageInfo')" /></span><Switch v-model="aiScope.manage" /></label>
        <label class="flag mt"><span>{{ $t('tokens.purge') }}<InfoTip :text="$t('tokens.purgeInfo')" /></span><Switch v-model="aiScope.purge" /></label>
        <div class="foot"><Btn variant="primary" size="sm" :loading="busy === 'ai'" @click="saveAIScope">{{ $t('common.save') }}</Btn></div>
      </div>
    </section>

  </div>
</template>

<style scoped>
.narrow { max-width: 860px; }
.ld-section h3 { display: flex; align-items: center; gap: 6px; margin-bottom: 10px; }
.box { padding: 16px 18px; }
.row { display: flex; align-items: center; justify-content: space-between; gap: 12px; flex-wrap: wrap; }
.b { font-weight: 500; }
.small { font-size: 12.5px; }
.mt { margin-top: 14px; }
.note { display: flex; align-items: flex-start; gap: 6px; font-size: 12.5px; color: var(--text-2); margin-top: 10px; line-height: 1.5; }
.note .ld-icon { margin-top: 2px; flex: none; }
.note.danger { color: var(--danger); }
.flag { display: flex; align-items: center; justify-content: space-between; gap: 12px; font-size: 13.5px; }
.flag span { display: inline-flex; align-items: center; gap: 4px; }
.foot { display: flex; justify-content: flex-end; margin-top: 16px; }
</style>
