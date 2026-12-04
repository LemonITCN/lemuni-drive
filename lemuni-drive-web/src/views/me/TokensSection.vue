<script setup lang="ts">
// MCP 令牌（docs/spec.md §13.3）：创建时勾选存储路径与权限、本机路径、manage、purge、有效期；
// 令牌只显示一次，同时给出 Claude Code / Cursor / Codex / stdio 的接入配置片段。
import { computed, onMounted, reactive, ref } from 'vue'
import EmptyState from '@/components/EmptyState.vue'
import Icon from '@/components/icons/Icon.vue'
import IconBtn from '@/components/ui/IconBtn.vue'
import Btn from '@/components/ui/Btn.vue'
import Modal from '@/components/ui/Modal.vue'
import TextField from '@/components/ui/TextField.vue'
import Select from '@/components/ui/Select.vue'
import Switch from '@/components/ui/Switch.vue'
import Segmented from '@/components/ui/Segmented.vue'
import InfoTip from '@/components/ui/InfoTip.vue'
import GrantsEditor from '@/components/GrantsEditor.vue'
import { Api } from '@/api/endpoints'
import type { McpToken, PathGrant } from '@/api/types'
import { useSession } from '@/stores/session'
import { useToast } from '@/stores/toast'
import { confirmDialog } from '@/lib/confirm'
import { withReauth } from '@/lib/reauth'
import { defaultScope, validateGrants } from '@/lib/perms'
import { mcpSnippets, mcpURL } from '@/lib/mcpSnippets'
import { copyText } from '@/lib/clipboard'
import { formatFullTime, formatTime } from '@/lib/format'
import { errorText, t } from '@/i18n'

const session = useSession()
const toast = useToast()
const tokens = ref<McpToken[]>([])
const loading = ref(false)

async function load() {
  loading.value = true
  try {
    tokens.value = await Api.tokens()
  } catch (e) {
    toast.error(errorText(e))
  } finally {
    loading.value = false
  }
}
onMounted(load)

const f = reactive({
  open: false,
  name: '',
  note: '',
  expires: '90' as string,
  customDate: '',
  storages: defaultScope().storages as PathGrant[],
  hostPaths: [] as PathGrant[],
  manage: false,
  purge: false,
  busy: false,
  err: '',
})
const created = ref<{ token: string; item: McpToken } | null>(null)
const snippetTab = ref('claude-code')
const url = computed(() => mcpURL(session.info?.public_url, location.origin))
const snippets = computed(() => (created.value ? mcpSnippets(url.value, created.value.token) : []))
const current = computed(() => snippets.value.find((s) => s.id === snippetTab.value) || snippets.value[0])

function openCreate() {
  Object.assign(f, { open: true, name: '', note: '', expires: '90', customDate: '', storages: defaultScope().storages, hostPaths: [], manage: false, purge: false, err: '' })
  created.value = null
}
function expiresAt(): string | null {
  if (f.expires === 'never') return null
  if (f.expires === 'custom') return f.customDate ? new Date(f.customDate + 'T23:59:59').toISOString() : ''
  return new Date(Date.now() + Number(f.expires) * 86400000).toISOString()
}
async function create() {
  f.err = ''
  if (!f.name.trim()) return (f.err = t('tokens.errName'))
  const s = validateGrants(f.storages)
  const h = validateGrants(f.hostPaths, true)
  if (s.problems.length || h.problems.length) return (f.err = t('grants.fix'))
  if (!s.grants.length && !h.grants.length) return (f.err = t('tokens.errEmpty'))
  const exp = expiresAt()
  if (exp === '') return (f.err = t('tokens.errDate'))
  f.busy = true
  try {
    created.value = await withReauth(() => Api.createToken({ name: f.name.trim(), note: f.note.trim() || undefined, scope: { storages: s.grants, host_paths: h.grants, manage: f.manage, purge: f.purge }, expires_at: exp }))
    snippetTab.value = 'claude-code'
    await load()
  } catch (e) {
    f.err = errorText(e)
  } finally {
    f.busy = false
  }
}
function closeCreate() {
  f.open = false
  // 令牌明文只在内存里停留到关闭对话框
  setTimeout(() => (created.value = null), 300)
}
async function revoke(tk: McpToken) {
  if (!(await confirmDialog({ title: t('tokens.revokeTitle'), message: t('tokens.revokeMsg', { name: tk.name }), danger: true, okText: t('tokens.revoke') }))) return
  try {
    await Api.revokeToken(tk.id)
    await load()
  } catch (e) {
    toast.error(errorText(e))
  }
}
function expired(tk: McpToken) {
  return !!tk.expires_at && new Date(tk.expires_at).getTime() < Date.now()
}
function scopeSummary(tk: McpToken) {
  const parts = tk.scope.storages.map((g) => `${g.path} ${t('perm.' + g.perm)}`)
  if (tk.scope.host_paths.length) parts.push(t('tokens.hostN', { n: tk.scope.host_paths.length }))
  if (tk.scope.manage) parts.push(t('tokens.manage'))
  if (tk.scope.purge) parts.push(t('tokens.purge'))
  return parts.join(' · ')
}
</script>

<template>
  <div>
    <div class="head">
      <span class="ld-faint small">{{ $t('tokens.endpoint') }} <code class="ld-mono">{{ url }}</code></span>
      <span class="ld-spacer" />
      <Btn size="sm" variant="primary" icon="plus" @click="openCreate">{{ $t('tokens.create') }}</Btn>
    </div>
    <div v-if="loading && !tokens.length" class="state"><span class="spin" /></div>
    <EmptyState v-else-if="!tokens.length" icon="ai" :title="$t('tokens.empty')" :text="$t('tokens.emptyHint')" />
    <div v-else class="list">
      <div v-for="tk in tokens" :key="tk.id" class="item" :class="{ off: expired(tk) }">
        <Icon name="key" :size="18" class="ld-faint" />
        <div class="main">
          <div class="r1">
            <span class="nm">{{ tk.name }}</span>
            <span v-if="tk.kind === 'oauth'" class="ld-badge" :title="$t('tokens.oauthHint')">{{ $t('tokens.oauthBadge') }}</span>
            <span v-else-if="tk.prefix" class="ld-mono ld-faint small">{{ tk.prefix }}…</span>
            <span v-if="expired(tk)" class="ld-badge danger">{{ $t('tokens.expired') }}</span>
          </div>
          <div class="r2 ld-ellipsis" :title="scopeSummary(tk)">{{ scopeSummary(tk) }}</div>
          <div class="r3">
            <span>{{ $t('tokens.expires') }}：{{ tk.expires_at ? formatFullTime(tk.expires_at) : $t('expires.never') }}</span>
            <span>{{ $t('tokens.lastUsed') }}：{{ tk.last_used ? formatTime(tk.last_used) : $t('tokens.never') }}<template v-if="tk.last_ip"> · {{ tk.last_ip }}</template></span>
          </div>
          <div v-if="tk.note" class="ld-faint small">{{ tk.note }}</div>
        </div>
        <IconBtn icon="trash" :label="$t('tokens.revoke')" @click="revoke(tk)" />
      </div>
    </div>

    <Modal :open="f.open" :title="created ? $t('tokens.createdTitle') : $t('tokens.create')" :width="640" @update:open="(v: boolean) => !v && closeCreate()">
      <div v-if="created" class="created">
        <div class="once"><Icon name="warning" :size="15" />{{ $t('tokens.once') }}</div>
        <div class="tokrow">
          <code class="tok ld-mono">{{ created.token }}</code>
          <Btn size="sm" icon="copy" @click="copyText(created.token)">{{ $t('common.copy') }}</Btn>
        </div>
        <div class="ld-label mt">{{ $t('tokens.connect') }}</div>
        <Segmented v-model="snippetTab" :options="snippets.map((s) => ({ value: s.id, label: s.id === 'stdio' ? $t('tokens.localStdio') : s.title }))" class="tabs" />
        <div v-if="current" class="snippet">
          <div class="where-row">
            <span class="where ld-faint ld-ellipsis">{{ current.where === 'terminal' ? $t('tokens.runInTerminal') : $t('tokens.writeTo', { file: current.where }) }}</span>
            <Btn size="sm" icon="copy" @click="copyText(current.text)">{{ $t('common.copy') }}</Btn>
          </div>
          <pre class="ld-mono">{{ current.text }}</pre>
        </div>
      </div>
      <form v-else class="form" @submit.prevent="create">
        <div class="ld-form">
          <TextField v-model="f.name" :label="$t('tokens.name')" placeholder="Claude Code" />
          <div class="ld-field">
            <span class="ld-label">{{ $t('tokens.expires') }}</span>
            <Select v-model="f.expires" :options="[{ value: '30', label: $t('expires.d30') }, { value: '90', label: $t('expires.d90') }, { value: '365', label: $t('expires.d365') }, { value: 'never', label: $t('expires.never') }, { value: 'custom', label: $t('expires.custom') }]" />
          </div>
          <TextField v-if="f.expires === 'custom'" v-model="f.customDate" type="date" :label="$t('tokens.expiresOn')" />
          <TextField v-model="f.note" :label="$t('tokens.note')" class="full" />
        </div>
        <div class="ld-label mt">{{ $t('tokens.storages') }}<InfoTip :text="$t('tokens.storagesInfo')" :width="320" /></div>
        <GrantsEditor v-model="f.storages" />
        <div class="ld-label mt">{{ $t('tokens.hostPaths') }}<InfoTip :text="$t('tokens.hostPathsInfo')" :width="320" /></div>
        <GrantsEditor v-model="f.hostPaths" host />
        <label class="flag mt"><span>{{ $t('tokens.manage') }}<InfoTip :text="$t('tokens.manageInfo')" /></span><Switch v-model="f.manage" /></label>
        <label class="flag"><span>{{ $t('tokens.purge') }}<InfoTip :text="$t('tokens.purgeInfo')" /></span><Switch v-model="f.purge" /></label>
        <div v-if="f.purge" class="warn"><Icon name="warning" :size="14" />{{ $t('tokens.purgeWarn') }}</div>
        <p class="ld-faint small">{{ $t('tokens.effective') }}</p>
        <p v-if="f.err" class="err">{{ f.err }}</p>
        <button type="submit" hidden />
      </form>
      <template #footer>
        <template v-if="created"><Btn variant="primary" @click="closeCreate">{{ $t('tokens.savedIt') }}</Btn></template>
        <template v-else>
          <Btn @click="closeCreate">{{ $t('common.cancel') }}</Btn>
          <Btn variant="primary" :loading="f.busy" @click="create">{{ $t('tokens.create') }}</Btn>
        </template>
      </template>
    </Modal>
  </div>
</template>

<style scoped>
.head { display: flex; align-items: center; gap: 8px; margin-bottom: 10px; flex-wrap: wrap; }
.head code { background: var(--bg-soft); padding: 1px 6px; border-radius: 4px; word-break: break-all; }
.small { font-size: 12.5px; }
.list { display: flex; flex-direction: column; border: 1px solid var(--border); border-radius: var(--radius-l); overflow: hidden; }
.item { display: flex; gap: 12px; padding: 12px 14px; border-bottom: 1px solid var(--border); align-items: flex-start; }
.item:last-child { border-bottom: 0; }
.item.off { opacity: .6; }
.main { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 3px; }
.r1 { display: flex; align-items: center; gap: 8px; }
.nm { font-weight: 500; }
.r2 { font-size: 12.5px; color: var(--text-2); }
.r3 { display: flex; flex-wrap: wrap; gap: 2px 14px; font-size: 12px; color: var(--text-3); }
.state { display: flex; justify-content: center; padding: 40px; }
.spin { width: 18px; height: 18px; border-radius: 50%; border: 2px solid var(--text-3); border-right-color: transparent; animation: spin .7s linear infinite; }
@keyframes spin { to { transform: rotate(360deg); } }
.form { display: flex; flex-direction: column; gap: 10px; }
.mt { margin-top: 12px; }
.flag { display: flex; align-items: center; justify-content: space-between; gap: 12px; font-size: 13.5px; }
.flag span { display: inline-flex; align-items: center; gap: 4px; }
.warn { display: flex; gap: 6px; align-items: flex-start; color: var(--danger); font-size: 12.5px; }
.err { color: var(--danger); margin: 0; font-size: 13px; }
.created { display: flex; flex-direction: column; gap: 10px; }
.once { display: flex; align-items: center; gap: 6px; color: var(--warning); font-size: 13px; }
.tokrow { display: flex; gap: 8px; align-items: center; }
.tok { flex: 1; min-width: 0; padding: 8px 10px; background: var(--bg-soft); border-radius: 6px; word-break: break-all; user-select: all; font-size: 13px; }
.tabs { align-self: flex-start; max-width: 100%; overflow-x: auto; }
.where-row { display: flex; align-items: center; gap: 8px; margin-bottom: 6px; }
.where { font-size: 12px; flex: 1; min-width: 0; }
.snippet pre { margin: 0; padding: 12px 14px; background: var(--bg-sunken); border-radius: var(--radius-m); font-size: 12.5px; white-space: pre-wrap; word-break: break-all; max-height: 260px; overflow: auto; }
</style>
