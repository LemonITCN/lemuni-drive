<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import PageHeader from '@/components/PageHeader.vue'
import EmptyState from '@/components/EmptyState.vue'
import IconBtn from '@/components/ui/IconBtn.vue'
import Btn from '@/components/ui/Btn.vue'
import Modal from '@/components/ui/Modal.vue'
import TextField from '@/components/ui/TextField.vue'
import Switch from '@/components/ui/Switch.vue'
import InfoTip from '@/components/ui/InfoTip.vue'
import Menu from '@/components/ui/Menu.vue'
import GrantsEditor from '@/components/GrantsEditor.vue'
import { Api } from '@/api/endpoints'
import type { PathGrant, User } from '@/api/types'
import { useSession } from '@/stores/session'
import { useToast } from '@/stores/toast'
import { confirmDialog } from '@/lib/confirm'
import { promptDialog } from '@/lib/prompt'
import { withReauth } from '@/lib/reauth'
import { validateGrants } from '@/lib/perms'
import { formatTime } from '@/lib/format'
import { errorText, t } from '@/i18n'

const session = useSession()
const toast = useToast()
const users = ref<User[]>([])
const loading = ref(false)

async function load() {
  loading.value = true
  try {
    users.value = await Api.users()
  } catch (e) {
    toast.error(errorText(e))
  } finally {
    loading.value = false
  }
}
onMounted(load)

// ---- 新建 / 编辑 ----
const ed = reactive({ open: false, id: 0, username: '', display_name: '', password: '', is_admin: false, can_add_storage: true, disabled: false, busy: false, err: '' })
function openAdd() {
  Object.assign(ed, { open: true, id: 0, username: '', display_name: '', password: '', is_admin: false, can_add_storage: true, disabled: false, err: '' })
}
function openEdit(u: User) {
  Object.assign(ed, { open: true, id: u.id, username: u.username, display_name: u.display_name || '', password: '', is_admin: u.is_admin, can_add_storage: u.can_add_storage !== false, disabled: !!u.disabled, err: '' })
}
async function save() {
  ed.err = ''
  if (!ed.id && !/^[A-Za-z0-9_.-]{2,32}$/.test(ed.username.trim())) return (ed.err = t('users.usernameRule'))
  if (!ed.id && ed.password.length < 10) return (ed.err = t('auth.passwordTooShort'))
  ed.busy = true
  try {
    if (ed.id) await withReauth(() => Api.updateUser(ed.id, { display_name: ed.display_name, is_admin: ed.is_admin, can_add_storage: ed.can_add_storage, disabled: ed.disabled }))
    else await withReauth(() => Api.createUser({ username: ed.username.trim(), password: ed.password, display_name: ed.display_name, is_admin: ed.is_admin, can_add_storage: ed.can_add_storage }))
    ed.password = ''
    ed.open = false
    await load()
  } catch (e) {
    ed.err = errorText(e)
  } finally {
    ed.busy = false
  }
}

async function act(u: User, body: Record<string, unknown>, msg: string) {
  try {
    await withReauth(() => Api.updateUser(u.id, body))
    toast.success(msg)
    await load()
  } catch (e) {
    toast.error(errorText(e))
  }
}
async function resetPassword(u: User) {
  const pw = await promptDialog({ title: t('users.resetPassword'), label: t('users.newPasswordFor', { name: u.username }) })
  if (!pw) return
  if (pw.length < 10) return toast.error(t('auth.passwordTooShort'))
  await act(u, { password: pw }, t('users.passwordReset'))
}
async function resetTotp(u: User) {
  if (!(await confirmDialog({ title: t('users.resetTotp'), message: t('users.resetTotpMsg', { name: u.username }), danger: true }))) return
  await act(u, { reset_totp: true }, t('users.totpReset'))
}
async function remove(u: User) {
  if (!(await confirmDialog({ title: t('users.deleteTitle'), message: t('users.deleteMsg', { name: u.username }), danger: true, okText: t('common.delete') }))) return
  try {
    await withReauth(() => Api.deleteUser(u.id))
    await load()
  } catch (e) {
    toast.error(errorText(e))
  }
}

// ---- 授权 ----
const gr = reactive({ open: false, user: null as User | null, items: [] as PathGrant[], busy: false, err: '' })
async function openGrants(u: User) {
  Object.assign(gr, { open: true, user: u, items: [], err: '' })
  try {
    gr.items = await Api.grants(u.id)
  } catch (e) {
    gr.err = errorText(e)
  }
}
async function saveGrants() {
  if (!gr.user) return
  const { grants, problems } = validateGrants(gr.items)
  if (problems.length) return (gr.err = t('grants.fix'))
  gr.busy = true
  gr.err = ''
  try {
    await withReauth(() => Api.setGrants(gr.user!.id, grants))
    toast.success(t('common.saved'))
    gr.open = false
  } catch (e) {
    gr.err = errorText(e)
  } finally {
    gr.busy = false
  }
}

function locked(u: User) {
  return !!u.locked_until && new Date(u.locked_until).getTime() > Date.now()
}
function menu(u: User) {
  const self = u.id === session.user?.id
  return [
    { label: t('common.edit'), icon: 'edit', run: () => openEdit(u) },
    { label: t('users.grants'), icon: 'key', disabled: u.is_admin, run: () => openGrants(u) },
    { separator: true },
    { label: t('users.resetPassword'), icon: 'lock', run: () => resetPassword(u) },
    { label: t('users.resetTotp'), icon: 'shield', disabled: self, run: () => resetTotp(u) },
    ...(locked(u) ? [{ label: t('users.unlock'), icon: 'unlock', run: () => act(u, { unlock: true }, t('users.unlocked')) }] : []),
    { separator: true },
    { label: t('common.delete'), icon: 'trash', danger: true, disabled: self, run: () => remove(u) },
  ]
}
</script>

<template>
  <div class="ld-page">
    <PageHeader :title="$t('nav.users')" :info="$t('users.info')">
      <IconBtn icon="refresh" :label="$t('files.refresh')" @click="load" />
      <Btn size="sm" variant="primary" icon="plus" @click="openAdd">{{ $t('users.add') }}</Btn>
    </PageHeader>
    <div v-if="loading && !users.length" class="state"><span class="spin" /></div>
    <EmptyState v-else-if="!users.length" icon="users" :title="$t('users.empty')" />
    <div v-else class="ld-card wrap">
      <table class="ld-table">
        <thead>
          <tr>
            <th>{{ $t('auth.username') }}</th>
            <th>{{ $t('users.role') }}</th>
            <th class="hide-sm">{{ $t('users.totp') }}</th>
            <th class="hide-sm">{{ $t('users.status') }}</th>
            <th class="hide-md">{{ $t('users.lastLogin') }}</th>
            <th />
          </tr>
        </thead>
        <tbody>
          <tr v-for="u in users" :key="u.id">
            <td>
              <div class="un">{{ u.username }}<span v-if="u.id === session.user?.id" class="ld-badge">{{ $t('users.you') }}</span></div>
              <div v-if="u.display_name" class="ld-faint small">{{ u.display_name }}</div>
            </td>
            <td><span class="ld-badge" :class="u.is_admin ? 'accent' : ''">{{ u.is_admin ? $t('users.admin') : $t('users.user') }}</span></td>
            <td class="hide-sm"><span class="ld-badge" :class="u.totp_enabled ? 'success' : 'warning'">{{ u.totp_enabled ? $t('users.totpOn') : $t('users.totpOff') }}</span></td>
            <td class="hide-sm">
              <span v-if="u.disabled" class="ld-badge danger">{{ $t('users.disabled') }}</span>
              <span v-else-if="locked(u)" class="ld-badge warning">{{ $t('users.locked') }}</span>
              <span v-else class="ld-badge success">{{ $t('users.active') }}</span>
            </td>
            <td class="hide-md ld-muted nowrap">{{ formatTime(u.last_login) }}</td>
            <td class="acts">
              <Btn v-if="!u.is_admin" size="sm" variant="ghost" icon="key" class="hide-sm" @click="openGrants(u)">{{ $t('users.grants') }}</Btn>
              <Menu :items="menu(u)" align="end"><IconBtn icon="more" :label="$t('common.more')" /></Menu>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <Modal v-model:open="ed.open" :title="ed.id ? $t('users.edit', { name: ed.username }) : $t('users.add')" :width="460">
      <form class="form" @submit.prevent="save">
        <TextField v-if="!ed.id" v-model="ed.username" :label="$t('auth.username')" autocomplete="off" />
        <TextField v-model="ed.display_name" :label="$t('users.displayName')" />
        <TextField v-if="!ed.id" v-model="ed.password" type="password" :label="$t('users.initialPassword')" autocomplete="new-password">
          <template #label><InfoTip :text="$t('users.initialPasswordInfo')" /></template>
        </TextField>
        <label class="flag"><span>{{ $t('users.isAdmin') }}<InfoTip :text="$t('users.isAdminInfo')" /></span><Switch v-model="ed.is_admin" /></label>
        <label class="flag"><span>{{ $t('users.canAddStorage') }}<InfoTip :text="$t('users.canAddStorageInfo')" /></span><Switch v-model="ed.can_add_storage" :disabled="ed.is_admin" /></label>
        <label v-if="ed.id" class="flag"><span>{{ $t('users.disabled') }}<InfoTip :text="$t('users.disabledInfo')" /></span><Switch v-model="ed.disabled" :disabled="ed.id === session.user?.id" /></label>
        <p v-if="ed.err" class="err">{{ ed.err }}</p>
        <button type="submit" hidden />
      </form>
      <template #footer>
        <Btn @click="ed.open = false">{{ $t('common.cancel') }}</Btn>
        <Btn variant="primary" :loading="ed.busy" @click="save">{{ $t('common.save') }}</Btn>
      </template>
    </Modal>

    <Modal v-model:open="gr.open" :title="$t('users.grantsOf', { name: gr.user?.username || '' })" :width="600">
      <p class="hint">{{ $t('users.grantsHint') }}</p>
      <GrantsEditor v-model="gr.items" />
      <p v-if="gr.err" class="err">{{ gr.err }}</p>
      <template #footer>
        <Btn @click="gr.open = false">{{ $t('common.cancel') }}</Btn>
        <Btn variant="primary" :loading="gr.busy" @click="saveGrants">{{ $t('common.save') }}</Btn>
      </template>
    </Modal>
  </div>
</template>

<style scoped>
.wrap { overflow-x: auto; }
.un { display: flex; align-items: center; gap: 6px; font-weight: 500; }
.small { font-size: 12px; }
.nowrap { white-space: nowrap; }
.acts { text-align: right; white-space: nowrap; }
.state { display: flex; justify-content: center; padding: 64px; }
.spin { width: 18px; height: 18px; border-radius: 50%; border: 2px solid var(--text-3); border-right-color: transparent; animation: spin .7s linear infinite; }
@keyframes spin { to { transform: rotate(360deg); } }
.form { display: flex; flex-direction: column; gap: 14px; }
.flag { display: flex; align-items: center; justify-content: space-between; gap: 12px; font-size: 13.5px; }
.flag span { display: inline-flex; align-items: center; gap: 4px; }
.hint { margin: 0 0 12px; font-size: 13px; color: var(--text-2); line-height: 1.6; }
.err { color: var(--danger); margin: 8px 0 0; font-size: 13px; }
@media (max-width: 1000px) { .hide-md { display: none; } }
@media (max-width: 760px) { .hide-sm { display: none; } }
</style>
