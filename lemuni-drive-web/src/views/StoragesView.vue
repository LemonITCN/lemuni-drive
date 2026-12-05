<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import PageHeader from '@/components/PageHeader.vue'
import EmptyState from '@/components/EmptyState.vue'
import Icon from '@/components/icons/Icon.vue'
import IconBtn from '@/components/ui/IconBtn.vue'
import Btn from '@/components/ui/Btn.vue'
import Modal from '@/components/ui/Modal.vue'
import TextField from '@/components/ui/TextField.vue'
import Switch from '@/components/ui/Switch.vue'
import InfoTip from '@/components/ui/InfoTip.vue'
import Menu from '@/components/ui/Menu.vue'
import DriverForm from '@/components/DriverForm.vue'
import StorageLoginDialog from '@/components/StorageLoginDialog.vue'
import { Api } from '@/api/endpoints'
import type { DriverInfo, StorageInfo } from '@/api/types'
import { useStorages } from '@/stores/storages'
import { useSession } from '@/stores/session'
import { useToast } from '@/stores/toast'
import { useEvents } from '@/stores/events'
import { filesRoute } from '@/router'
import StorageAuthControl from '@/components/StorageAuthControl.vue'
import type { AuthStep } from '@/api/types'
import { authPrefill, authState, buildConfig, currentMode, endpointChanged, initialValues, isWebViewMode, loginAction, needsInteractiveAuth, savedAccount, validStorageName, webFields, type FieldError, type FormValues } from '@/lib/driverForm'
import { confirmDialog } from '@/lib/confirm'
import { withReauth } from '@/lib/reauth'
import { formatTime } from '@/lib/format'
import { errorText, isZh, t } from '@/i18n'

const st = useStorages()
const session = useSession()
const toast = useToast()
const events = useEvents()
const route = useRoute()
const router = useRouter()
const zh = computed(() => isZh())

const GROUPS = ['netdisk', 'object', 'protocol', 'local'] as const
const addable = computed(() => st.drivers.filter((d) => !d.hidden && (!d.admin_only || session.isAdmin)))
const grouped = computed(() => GROUPS.map((g) => ({ g, list: addable.value.filter((d) => d.group === g) })).concat([{ g: 'other' as any, list: addable.value.filter((d) => !(GROUPS as readonly string[]).includes(d.group)) }]).filter((x) => x.list.length))
const driverQuery = ref('')
const visibleGroups = computed(() => {
  const q = driverQuery.value.trim().toLowerCase()
  if (!q) return grouped.value
  return grouped.value.map((x) => ({ ...x, list: x.list.filter((d) => (d.name + d.name_en + d.id).toLowerCase().includes(q)) })).filter((x) => x.list.length)
})

function dname(d?: DriverInfo, id?: string) {
  return d ? (zh.value ? d.name : d.name_en || d.name) : id || ''
}

async function refresh() {
  try {
    await st.refresh()
  } catch (e) {
    toast.error(errorText(e))
  }
}

// ---- 编辑器 ----
const ed = reactive({
  open: false,
  step: 'driver' as 'driver' | 'form',
  editing: null as StorageInfo | null,
  driver: null as DriverInfo | null,
  name: '',
  readOnly: false,
  hiddenAI: false,
  disabled: false,
  values: {} as FormValues,
  errors: {} as Record<string, FieldError>,
  nameErr: '',
  err: '',
  busy: false,
  authSession: '',
  // 本次在表单里完成登录后得到的账号显示名（AuthStep.account）；relogged 表示编辑时刚重新登录过
  account: '',
  relogged: false,
})
const loginOpen = ref(false)
const loginFor = ref<{ id: number | null; driver?: string; config?: Record<string, unknown>; webviewSaved?: string; storage?: StorageInfo }>({ id: null })

function openAdd() {
  Object.assign(ed, { open: true, step: 'driver', editing: null, driver: null, name: '', readOnly: false, hiddenAI: false, disabled: false, values: {}, errors: {}, nameErr: '', err: '', authSession: '', account: '', relogged: false })
  driverQuery.value = ''
}
function chooseDriver(d: DriverInfo) {
  ed.driver = d
  ed.values = initialValues(webFields(d))
  ed.authSession = ''
  ed.account = ''
  ed.step = 'form'
  if (!ed.name) {
    const base = d.id
    let n = base
    let i = 2
    while (st.byName.has(n.toLowerCase())) n = `${base}-${i++}`
    ed.name = n
  }
}
function openEdit(s: StorageInfo) {
  const d = st.driver(s.driver)
  if (!d) return toast.error(t('storages.unknownDriver', { id: s.driver }))
  Object.assign(ed, {
    open: true, step: 'form', editing: s, driver: d, name: s.name, readOnly: s.read_only, hiddenAI: s.hidden_from_ai, disabled: s.disabled,
    values: initialValues(webFields(d, modeOf(d, s.config)), s.config), errors: {}, nameErr: '', err: '', authSession: '', account: '', relogged: false,
  })
}

// Web 界面不能内嵌别人的登录页：登录方式里去掉只有客户端能用的方式（编辑时保留已保存的那一种）。
function modeOf(d: DriverInfo, config?: Record<string, unknown>): unknown {
  const mf = d.auth?.mode_field
  return mf && config ? config[mf] : undefined
}
const formFields = computed(() => (ed.driver ? webFields(ed.driver, ed.editing ? modeOf(ed.driver, ed.editing.config) : undefined) : []))
const needAuth = computed(() => !!ed.driver && needsInteractiveAuth(ed.driver.auth, formFields.value, ed.values))
const webviewOnly = computed(() => !!ed.driver?.auth?.mode_field && isWebViewMode(ed.driver.auth, ed.values[ed.driver.auth.mode_field]))
const reenter = computed(() => !!ed.editing && !!ed.driver && endpointChanged(formFields.value, ed.values, ed.editing.config))

// 登录按钮与状态（docs/desktop.md §6.1.1）：有 mode_field 时放在登录方式下拉右边，只有一种方式时单独一行。
const authKey = computed(() => (ed.driver?.auth?.modes?.length ? ed.driver.auth.mode_field || '' : ''))
const mode = computed(() => (ed.driver ? currentMode(ed.driver.auth, formFields.value, ed.values) : ''))
const action = computed(() => loginAction(ed.driver?.auth, mode.value))
const modeChanged = computed(() => {
  if (!ed.editing || !ed.driver?.auth?.mode_field) return false
  const saved = modeOf(ed.driver, ed.editing.config)
  return saved !== undefined && saved !== null && String(saved) !== mode.value
})
const auth = computed(() => authState({
  mode: ed.editing ? 'edit' : 'create',
  authorized: ed.editing ? ed.relogged : !!ed.authSession,
  account: ed.account,
  storageStatus: ed.editing?.status,
  savedAccount: ed.editing ? savedAccount(ed.driver, ed.editing.config) : '',
  modeChanged: modeChanged.value,
}))
// 添加时换了登录方式：之前那次登录作废
watch(mode, (now, before) => {
  if (!ed.editing && before && now !== before) {
    ed.authSession = ''
    ed.account = ''
  }
})

// 已保存的登录方式需要内嵌浏览器（如 web_login）：Web 界面不能重新登录，给专门提示（重新登录总是用已保存的配置）。
function savedWebview(s: StorageInfo): string {
  const d = st.driver(s.driver)
  return d && isWebViewMode(d.auth, modeOf(d, s.config)) ? s.name : ''
}
function startLogin() {
  if (!ed.driver) return
  // 编辑时换了登录方式：带上表单里尚未保存的配置直接登录（内核 login/start 接受 config），不必先保存
  loginFor.value = ed.editing
    ? modeChanged.value
      ? { id: ed.editing.id, config: authPrefill(formFields.value, ed.values) }
      : { id: ed.editing.id, webviewSaved: savedWebview(ed.editing) }
    : { id: null, driver: ed.driver.id, config: authPrefill(formFields.value, ed.values) }
  loginOpen.value = true
}
function onSwitchMode() {
  // 从列表进来时打开编辑表单；已经在编辑表单里时关掉对话框即可
  const s = loginFor.value.storage
  if (s && !ed.open) openEdit(s)
}
function onLoginDone(sessionId: string, step?: AuthStep) {
  const account = (step?.account || '').trim()
  if (ed.open && ed.editing && loginFor.value.id === ed.editing.id) {
    ed.relogged = true
    ed.account = account
  }
  if (loginFor.value.id) {
    toast.success(account ? t('storages.authOkAs', { account }) : t('storages.loginOk'))
    void refresh()
  } else {
    ed.authSession = sessionId
    ed.account = account
  }
}

async function save() {
  if (!ed.driver) return
  ed.err = ''
  ed.nameErr = validStorageName(ed.name.trim()) ? '' : t('storages.nameRule')
  const { config, errors } = buildConfig(formFields.value, ed.values, { mode: ed.editing ? 'edit' : 'create', original: ed.editing?.config, authorized: !!ed.authSession })
  ed.errors = errors
  if (ed.nameErr || Object.keys(errors).length) return
  if (!ed.editing && needAuth.value && !ed.authSession) return (ed.err = t('storages.needLogin'))
  ed.busy = true
  try {
    if (ed.editing) {
      const s = ed.editing
      await withReauth(() => Api.updateStorage(s.id, {
        name: ed.name.trim() !== s.name ? ed.name.trim() : undefined,
        config: Object.keys(config).length ? config : undefined,
        read_only: ed.readOnly !== s.read_only ? ed.readOnly : undefined,
        hidden_from_ai: ed.hiddenAI !== s.hidden_from_ai ? ed.hiddenAI : undefined,
        disabled: ed.disabled !== s.disabled ? ed.disabled : undefined,
      }))
      toast.success(t('common.saved'))
    } else {
      await withReauth(() => Api.addStorage({ name: ed.name.trim(), driver: ed.driver!.id, config, read_only: ed.readOnly, hidden_from_ai: ed.hiddenAI, auth_session: ed.authSession || undefined }))
      toast.success(t('storages.added', { name: ed.name.trim() }))
    }
    ed.open = false
    await refresh()
  } catch (e) {
    ed.err = errorText(e)
  } finally {
    ed.busy = false
  }
}

// ---- 列表操作 ----
const testing = ref<number | null>(null)
async function test(s: StorageInfo) {
  testing.value = s.id
  try {
    const r = await Api.testStorage(s.id)
    toast.success(r?.message || t('storages.testOk', { name: s.name }))
  } catch (e) {
    toast.error(`${s.name}：${errorText(e)}`)
  } finally {
    testing.value = null
    void refresh()
  }
}
function relogin(s: StorageInfo) {
  loginFor.value = { id: s.id, webviewSaved: savedWebview(s), storage: s }
  loginOpen.value = true
}
async function remove(s: StorageInfo) {
  const ok = await confirmDialog({ title: t('storages.removeTitle'), message: t('storages.removeMsg', { name: s.name }), danger: true, okText: t('common.delete') })
  if (!ok) return
  try {
    await withReauth(() => Api.removeStorage(s.id))
    await refresh()
  } catch (e) {
    toast.error(errorText(e))
  }
}
function menu(s: StorageInfo) {
  const d = st.driver(s.driver)
  const manage = s.my_perm === 'manage'
  return [
    { label: t('files.open'), icon: 'folder', run: () => router.push(filesRoute('/' + s.name)) },
    { label: t('storages.test'), icon: 'activity', run: () => test(s) },
    ...(d?.auth ? [{ label: t('storages.relogin'), icon: 'qrcode', disabled: !manage, run: () => relogin(s) }] : []),
    { label: t('common.edit'), icon: 'edit', disabled: !manage || !!s.remote_id, run: () => openEdit(s) },
    { separator: true },
    { label: t('common.delete'), icon: 'trash', danger: true, disabled: !manage || !!s.remote_id, run: () => remove(s) },
  ]
}
function statusClass(s: string) {
  return s === 'ok' ? 'success' : s === 'auth_expired' ? 'warning' : s === 'disabled' ? '' : 'danger'
}

let off: (() => void) | null = null
onMounted(async () => {
  await refresh()
  off = events.on('storage.status', () => void refresh())
  handleQuery()
})
onBeforeUnmount(() => off?.())
function handleQuery() {
  if (route.query.add) {
    openAdd()
    // ?driver=baidu：直接进该驱动的表单（「打开分享链接」引导添加同网盘存储时用）；不认识的驱动停在选择页
    const d = typeof route.query.driver === 'string' ? addable.value.find((x) => x.id === route.query.driver) : undefined
    if (d) chooseDriver(d)
  } else if (typeof route.query.edit === 'string') {
    const s = st.byName.get(route.query.edit.toLowerCase())
    if (s) openEdit(s)
  }
  if (route.query.add || route.query.edit) router.replace({ query: {} })
}
watch(() => route.query, () => st.items.length && handleQuery())
</script>

<template>
  <div class="ld-page">
    <PageHeader :title="$t('nav.storages')" :info="$t('storages.info')">
      <IconBtn icon="refresh" :label="$t('files.refresh')" @click="refresh" />
      <Btn size="sm" variant="primary" icon="plus" @click="openAdd">{{ $t('storages.add') }}</Btn>
    </PageHeader>

    <div v-if="st.loading && !st.items.length" class="state"><span class="spin" /></div>
    <EmptyState v-else-if="!st.items.length" icon="drive" :title="$t('files.noStorages')" :text="$t('files.noStoragesHint')">
      <Btn variant="primary" icon="plus" @click="openAdd">{{ $t('storages.add') }}</Btn>
    </EmptyState>
    <div v-else class="ld-card wrap">
      <table class="ld-table">
        <thead>
          <tr>
            <th>{{ $t('storages.name') }}</th>
            <th class="hide-sm">{{ $t('storages.driver') }}</th>
            <th>{{ $t('storages.status') }}</th>
            <th class="hide-md">{{ $t('storages.myPerm') }}</th>
            <th class="hide-md">{{ $t('storages.flags') }}</th>
            <th class="hide-md">{{ $t('storages.updated') }}</th>
            <th />
          </tr>
        </thead>
        <tbody>
          <tr v-for="s in st.items" :key="s.id">
            <td>
              <button type="button" class="nm" @click="router.push(filesRoute('/' + s.name))">
                <Icon :name="s.remote_id ? 'server' : 'drive'" :size="17" class="ld-faint" /><span class="ld-ellipsis">{{ s.name }}</span>
              </button>
            </td>
            <td class="hide-sm ld-muted">{{ dname(st.driver(s.driver), s.driver) }}</td>
            <td>
              <span class="ld-badge" :class="statusClass(s.status)" :title="s.status_message">{{ $t('status.' + (s.status || 'ok')) }}</span>
              <button v-if="s.status === 'auth_expired' && s.my_perm === 'manage'" type="button" class="lnk" @click="relogin(s)">{{ $t('storages.relogin') }}</button>
            </td>
            <td class="hide-md ld-muted">{{ $t('perm.' + s.my_perm) }}</td>
            <td class="hide-md">
              <span v-if="s.read_only" class="ld-badge">{{ $t('storages.readOnly') }}</span>
              <span v-if="s.hidden_from_ai" class="ld-badge">{{ $t('storages.hiddenAI') }}</span>
              <span v-if="s.disabled" class="ld-badge">{{ $t('storages.disabled') }}</span>
              <span v-if="s.remote_id" class="ld-badge">{{ $t('storages.fromRemote') }}</span>
            </td>
            <td class="hide-md ld-muted nowrap">{{ formatTime(s.updated) }}</td>
            <td class="acts">
              <span v-if="testing === s.id" class="spin sm" />
              <Menu :items="menu(s)" align="end"><IconBtn icon="more" :label="$t('common.more')" /></Menu>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <!-- 添加 / 编辑 -->
    <Modal v-model:open="ed.open" :title="ed.editing ? $t('storages.editTitle', { name: ed.editing.name }) : $t('storages.add')" :width="ed.step === 'driver' ? 720 : 640">
      <template v-if="ed.step === 'driver'">
        <input v-model="driverQuery" class="ld-select dq" type="search" :placeholder="$t('storages.searchDriver')" />
        <div v-for="grp in visibleGroups" :key="grp.g" class="dgroup">
          <div class="dgtitle">{{ $t('driverGroup.' + grp.g) }}</div>
          <div class="dgrid">
            <button v-for="d in grp.list" :key="d.id" type="button" class="dcard" @click="chooseDriver(d)">
              <span class="dicon"><Icon :name="d.group === 'netdisk' ? 'cloud' : d.group === 'object' ? 'archive' : d.group === 'local' ? 'hard-drive' : 'server'" :size="20" /></span>
              <span class="dname ld-ellipsis">{{ dname(d) }}</span>
            </button>
          </div>
        </div>
      </template>
      <form v-else-if="ed.driver" class="edform" @submit.prevent="save">
        <div class="drow">
          <span class="dicon sm"><Icon name="drive" :size="16" /></span>
          <span>{{ dname(ed.driver) }}</span>
          <button v-if="!ed.editing" type="button" class="lnk" @click="ed.step = 'driver'">{{ $t('storages.changeDriver') }}</button>
        </div>
        <TextField v-model="ed.name" :label="$t('storages.name')" :error="ed.nameErr">
          <template #label><InfoTip :text="$t('storages.nameInfo')" /></template>
        </TextField>
        <div v-if="reenter" class="notice warning"><Icon name="warning" :size="15" />{{ $t('storages.reenterSecrets') }}</div>
        <DriverForm v-model="ed.values" :fields="formFields" :original="ed.editing?.config" :errors="ed.errors" :auth-key="authKey">
          <template #auth>
            <StorageAuthControl v-if="needAuth" :action="action" :state="auth.state" :account="auth.account" :hide-button="webviewOnly" @login="startLogin" />
          </template>
        </DriverForm>
        <!-- 只有一种登录方式（没有登录方式下拉）：登录按钮单独一行 -->
        <div v-if="needAuth && !authKey" class="ld-field authline" data-field="__login">
          <span class="ld-label">{{ $t('storages.login') }}</span>
          <StorageAuthControl :action="action" :state="auth.state" :account="auth.account" :hide-button="webviewOnly" @login="startLogin" />
        </div>
        <div v-if="webviewOnly" class="notice warning"><Icon name="warning" :size="15" />{{ $t('storages.webviewOnly') }}</div>
        <div class="flags">
          <label class="flag"><span>{{ $t('storages.readOnly') }}<InfoTip :text="$t('storages.readOnlyInfo')" /></span><Switch v-model="ed.readOnly" /></label>
          <label class="flag"><span>{{ $t('storages.hiddenAI') }}<InfoTip :text="$t('storages.hiddenAIInfo')" /></span><Switch v-model="ed.hiddenAI" /></label>
          <label v-if="ed.editing" class="flag"><span>{{ $t('storages.disabled') }}</span><Switch v-model="ed.disabled" /></label>
        </div>
        <p v-if="ed.err" class="err">{{ ed.err }}</p>
        <button type="submit" hidden />
      </form>
      <template #footer>
        <Btn @click="ed.open = false">{{ $t('common.cancel') }}</Btn>
        <Btn v-if="ed.step === 'form'" variant="primary" :loading="ed.busy" @click="save">{{ ed.editing ? $t('common.save') : $t('storages.addBtn') }}</Btn>
      </template>
    </Modal>

    <StorageLoginDialog v-model:open="loginOpen" :storage-id="loginFor.id" :driver="loginFor.driver" :config="loginFor.config" :webview-saved="loginFor.webviewSaved" @done="onLoginDone" @switch-mode="onSwitchMode" />
  </div>
</template>

<style scoped>
.wrap { overflow-x: auto; }
.nm { border: 0; background: none; padding: 0; display: inline-flex; align-items: center; gap: 8px; font-weight: 500; max-width: 260px; text-align: left; }
.nm:hover span { color: var(--accent); }
.lnk { border: 0; background: none; color: var(--accent); padding: 0 6px; font-size: 12.5px; }
.acts { text-align: right; white-space: nowrap; width: 60px; }
.nowrap { white-space: nowrap; }
td .ld-badge + .ld-badge { margin-left: 4px; }
.state { display: flex; justify-content: center; padding: 64px; }
.spin { display: inline-block; width: 18px; height: 18px; border-radius: 50%; border: 2px solid var(--text-3); border-right-color: transparent; animation: spin .7s linear infinite; vertical-align: middle; }
.spin.sm { width: 13px; height: 13px; margin-right: 4px; }
@keyframes spin { to { transform: rotate(360deg); } }
.dq { margin-bottom: 14px; }
.dgroup + .dgroup { margin-top: 16px; }
.dgtitle { font-size: 12px; font-weight: 600; color: var(--text-3); margin-bottom: 8px; }
.dgrid { display: grid; grid-template-columns: repeat(auto-fill, minmax(150px, 1fr)); gap: 8px; }
.dcard { display: flex; align-items: center; gap: 10px; padding: 10px 12px; border: 1px solid var(--border); border-radius: var(--radius-l); background: var(--surface); text-align: left; min-width: 0; }
.dcard:hover { border-color: var(--accent); background: var(--accent-soft); }
.dicon { width: 34px; height: 34px; border-radius: 9px; background: var(--bg-sunken); color: var(--text-2); display: inline-flex; align-items: center; justify-content: center; flex: none; }
.dicon.sm { width: 26px; height: 26px; border-radius: 7px; }
.dname { font-size: 13.5px; font-weight: 500; }
.edform { display: flex; flex-direction: column; gap: 14px; }
.drow { display: flex; align-items: center; gap: 8px; font-weight: 500; }
.notice { display: flex; gap: 8px; align-items: flex-start; padding: 8px 12px; border-radius: var(--radius-m); font-size: 13px; }
.notice.warning { background: rgba(194, 124, 14, .12); color: var(--warning); }
.authline { display: flex; flex-direction: column; }
.flags { display: flex; flex-direction: column; gap: 10px; border-top: 1px solid var(--border); padding-top: 14px; }
.flag { display: flex; align-items: center; justify-content: space-between; gap: 12px; font-size: 13.5px; }
.flag span { display: inline-flex; align-items: center; gap: 4px; }
.err { color: var(--danger); margin: 0; font-size: 13px; }
@media (max-width: 1000px) { .hide-md { display: none; } }
@media (max-width: 760px) { .hide-sm { display: none; } .dgrid { grid-template-columns: 1fr 1fr; } }
</style>
