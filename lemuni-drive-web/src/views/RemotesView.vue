<script setup lang="ts">
// 远程 LemuniDrive 服务器（docs/spec.md §11）：添加后其存储出现在 /<服务器名>/ 下；
// 「管理」把本界面的管理类请求经 /api/v1/remotes/{id}/proxy/ 转发给服务器，复用同一套页面。
import { computed, onMounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import PageHeader from '@/components/PageHeader.vue'
import EmptyState from '@/components/EmptyState.vue'
import Icon from '@/components/icons/Icon.vue'
import IconBtn from '@/components/ui/IconBtn.vue'
import Btn from '@/components/ui/Btn.vue'
import Modal from '@/components/ui/Modal.vue'
import TextField from '@/components/ui/TextField.vue'
import InfoTip from '@/components/ui/InfoTip.vue'
import Checkbox from '@/components/ui/Checkbox.vue'
import Menu from '@/components/ui/Menu.vue'
import { Api } from '@/api/endpoints'
import { setTarget } from '@/api/client'
import type { Remote } from '@/api/types'
import { useToast } from '@/stores/toast'
import { useUI } from '@/stores/ui'
import { useStorages } from '@/stores/storages'
import { filesRoute } from '@/router'
import { confirmDialog } from '@/lib/confirm'
import { validStorageName } from '@/lib/driverForm'
import { isPlainHttpPublic } from '@/lib/insecure'
import { formatTime } from '@/lib/format'
import { errorText, t } from '@/i18n'

const toast = useToast()
const ui = useUI()
const storages = useStorages()
const router = useRouter()
const URL_PLACEHOLDER = 'https://drive.example.com'
const remotes = ref<Remote[]>([])
const loading = ref(false)

async function load() {
  loading.value = true
  try {
    remotes.value = await Api.remotes()
  } catch (e) {
    toast.error(errorText(e))
  } finally {
    loading.value = false
  }
}
onMounted(load)

const rf = reactive({ open: false, id: 0, name: '', url: 'https://', username: '', password: '', code: '', confirmPlain: false, busy: false, err: '' })
function openAdd() {
  Object.assign(rf, { open: true, id: 0, name: '', url: 'https://', username: '', password: '', code: '', confirmPlain: false, err: '' })
}
function openLogin(r: Remote) {
  Object.assign(rf, { open: true, id: r.id, name: r.name, url: r.url, username: r.username, password: '', code: '', confirmPlain: false, err: '' })
}
const parsed = computed(() => {
  try {
    return new URL(rf.url.trim())
  } catch {
    return null
  }
})
const isPlain = computed(() => parsed.value?.protocol === 'http:')
const plainPublic = computed(() => !!parsed.value && isPlainHttpPublic(parsed.value.protocol, parsed.value.hostname))

async function submit() {
  rf.err = ''
  if (!rf.id) {
    if (!validStorageName(rf.name.trim())) return (rf.err = t('storages.nameRule'))
    if (!parsed.value || !/^https?:$/.test(parsed.value.protocol)) return (rf.err = t('remotes.errURL'))
    if (plainPublic.value) return (rf.err = t('remotes.errPlainPublic'))
    if (isPlain.value && !rf.confirmPlain) return (rf.err = t('remotes.errConfirmPlain'))
  }
  rf.busy = true
  try {
    if (rf.id) await Api.loginRemote(rf.id, { password: rf.password, code: rf.code.trim() })
    else await Api.addRemote({ name: rf.name.trim(), url: rf.url.trim().replace(/\/+$/, ''), username: rf.username.trim(), password: rf.password, code: rf.code.trim(), confirm_plain_http: isPlain.value ? rf.confirmPlain : undefined })
    rf.password = ''
    rf.open = false
    toast.success(rf.id ? t('remotes.loggedIn') : t('remotes.added', { name: rf.name.trim() }))
    storages.reset()
    await load()
  } catch (e) {
    rf.err = errorText(e)
  } finally {
    rf.busy = false
  }
}

async function remove(r: Remote) {
  if (!(await confirmDialog({ title: t('remotes.removeTitle'), message: t('remotes.removeMsg', { name: r.name }), danger: true, okText: t('common.delete') }))) return
  try {
    await Api.removeRemote(r.id)
    storages.reset()
    await load()
  } catch (e) {
    toast.error(errorText(e))
  }
}

function manage(r: Remote) {
  ui.managing = { id: r.id, name: r.name }
  setTarget(r.id)
  storages.reset()
  router.push({ name: 'storages' })
}
</script>

<template>
  <div class="ld-page">
    <PageHeader :title="$t('nav.remotes')" :info="$t('remotes.info')">
      <IconBtn icon="refresh" :label="$t('files.refresh')" @click="load" />
      <Btn size="sm" variant="primary" icon="plus" @click="openAdd">{{ $t('remotes.add') }}</Btn>
    </PageHeader>
    <div v-if="loading && !remotes.length" class="state"><span class="spin" /></div>
    <EmptyState v-else-if="!remotes.length" icon="server" :title="$t('remotes.empty')" :text="$t('remotes.emptyHint')">
      <Btn variant="primary" icon="plus" @click="openAdd">{{ $t('remotes.add') }}</Btn>
    </EmptyState>
    <div v-else class="list">
      <div v-for="r in remotes" :key="r.id" class="item ld-card">
        <span class="ricon"><Icon name="server" :size="20" /></span>
        <div class="main">
          <div class="r1">
            <span class="nm">{{ r.name }}</span>
            <span class="ld-badge" :class="r.status === 'ok' ? 'success' : r.status === 'auth_expired' ? 'warning' : 'danger'">{{ $t('status.' + r.status) }}</span>
            <span v-if="r.is_admin" class="ld-badge accent">{{ $t('remotes.admin') }}</span>
          </div>
          <div class="r2 ld-mono ld-ellipsis">{{ r.username }} @ {{ r.url }}</div>
          <div v-if="r.status_message" class="errtxt">{{ r.status_message }}</div>
          <div v-if="r.last_seen" class="ld-faint small">{{ $t('remotes.lastSeen') }} {{ formatTime(r.last_seen) }}</div>
        </div>
        <div class="acts">
          <Btn size="sm" icon="folder" @click="router.push(filesRoute('/' + r.name))">{{ $t('remotes.browse') }}</Btn>
          <Menu :items="[
            { label: $t('remotes.manage'), icon: 'settings', run: () => manage(r) },
            { label: $t('remotes.relogin'), icon: 'key', run: () => openLogin(r) },
            { separator: true },
            { label: $t('common.delete'), icon: 'trash', danger: true, run: () => remove(r) },
          ]" align="end"><IconBtn icon="more" :label="$t('common.more')" /></Menu>
        </div>
      </div>
    </div>

    <Modal v-model:open="rf.open" :title="rf.id ? $t('remotes.reloginTitle', { name: rf.name }) : $t('remotes.add')" :width="460">
      <form class="form" @submit.prevent="submit">
        <div v-if="!rf.id" class="form">
          <TextField v-model="rf.name" :label="$t('remotes.name')"><template #label><InfoTip :text="$t('remotes.nameInfo')" /></template></TextField>
          <TextField v-model="rf.url" :label="$t('remotes.url')" :placeholder="URL_PLACEHOLDER" mono autocomplete="url" />
          <div v-if="isPlain" class="notice" :class="plainPublic ? 'danger' : 'warning'">
            <Icon name="warning" :size="15" />
            <div>
              {{ plainPublic ? $t('remotes.errPlainPublic') : $t('remotes.plainWarn') }}
              <Checkbox v-if="!plainPublic" v-model="rf.confirmPlain" :label="$t('remotes.plainConfirm')" class="mt" />
            </div>
          </div>
          <TextField v-model="rf.username" :label="$t('auth.username')" autocomplete="off" />
        </div>
        <TextField v-model="rf.password" type="password" :label="$t('auth.password')" autocomplete="off" />
        <TextField v-model="rf.code" :label="$t('auth.code')" mono autocomplete="one-time-code"><template #label><InfoTip :text="$t('remotes.codeInfo')" /></template></TextField>
        <p v-if="rf.err" class="err">{{ rf.err }}</p>
        <button type="submit" hidden />
      </form>
      <template #footer>
        <Btn @click="rf.open = false">{{ $t('common.cancel') }}</Btn>
        <Btn variant="primary" :loading="rf.busy" :disabled="!rf.password || rf.code.trim().length < 6" @click="submit">{{ rf.id ? $t('auth.login') : $t('remotes.connect') }}</Btn>
      </template>
    </Modal>
  </div>
</template>

<style scoped>
.list { display: flex; flex-direction: column; gap: 10px; }
.item { display: flex; gap: 12px; padding: 12px 14px; align-items: center; }
.ricon { width: 36px; height: 36px; border-radius: 9px; background: var(--bg-sunken); color: var(--text-2); display: inline-flex; align-items: center; justify-content: center; flex: none; }
.main { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 3px; }
.r1 { display: flex; align-items: center; gap: 8px; }
.nm { font-weight: 600; }
.r2 { font-size: 12.5px; color: var(--text-2); }
.small { font-size: 12px; }
.errtxt { color: var(--danger); font-size: 12.5px; }
.acts { display: flex; gap: 6px; align-items: center; flex: none; }
.state { display: flex; justify-content: center; padding: 64px; }
.spin { width: 18px; height: 18px; border-radius: 50%; border: 2px solid var(--text-3); border-right-color: transparent; animation: spin .7s linear infinite; }
@keyframes spin { to { transform: rotate(360deg); } }
.form { display: flex; flex-direction: column; gap: 14px; }
.notice { display: flex; gap: 8px; padding: 10px 12px; border-radius: var(--radius-m); font-size: 13px; line-height: 1.5; }
.notice.warning { background: rgba(194, 124, 14, .12); color: var(--warning); }
.notice.danger { background: var(--danger-bg); color: var(--danger); }
.notice .ld-icon { margin-top: 2px; flex: none; }
.mt { margin-top: 6px; color: var(--text); }
.err { color: var(--danger); margin: 0; font-size: 13px; }
@media (max-width: 600px) { .item { flex-wrap: wrap; } .acts { width: 100%; justify-content: flex-end; } }
</style>
