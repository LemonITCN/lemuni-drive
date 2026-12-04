<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import Logo from '@/components/brand/Logo.vue'
import Icon from '@/components/icons/Icon.vue'
import IconBtn from '@/components/ui/IconBtn.vue'
import Menu, { type MenuItem } from '@/components/ui/Menu.vue'
import { setTarget } from '@/api/client'
import { useSession } from '@/stores/session'
import { useEvents } from '@/stores/events'
import { useTransfers } from '@/stores/transfers'
import { useStorages } from '@/stores/storages'
import { useUI } from '@/stores/ui'
import { setLocale, t } from '@/i18n'
import { setTheme, themePref } from '@/lib/theme'

const session = useSession()
const events = useEvents()
const transfers = useTransfers()
const storages = useStorages()
const ui = useUI()
const route = useRoute()
const router = useRouter()
const authExpired = ref<string[]>([])
const updateAvailable = ref('')

interface NavItem { name: string; icon: string; label: string; badge?: number; show?: boolean }

const nav = computed<NavItem[][]>(() => [
  [
    { name: 'files', icon: 'folder', label: t('nav.files') },
    { name: 'transfers', icon: 'transfer', label: t('nav.transfers'), badge: transfers.activeCount },
    { name: 'trash', icon: 'trash', label: t('nav.trash') },
    { name: 'jobs', icon: 'calendar', label: t('nav.jobs') },
  ],
  [
    { name: 'storages', icon: 'drive', label: t('nav.storages') },
    { name: 'mounts', icon: 'hard-drive', label: t('nav.mounts'), show: session.isAdmin },
    { name: 'remotes', icon: 'server', label: t('nav.remotes'), show: (session.localOwner || session.isAdmin) && !ui.managing },
  ].filter((x) => x.show !== false),
  [
    { name: 'users', icon: 'users', label: t('nav.users'), show: session.isAdmin },
    { name: 'audit', icon: 'shield', label: t('nav.audit'), show: session.isAdmin },
    { name: 'settings', icon: 'settings', label: t('nav.settings'), show: session.isAdmin },
  ].filter((x) => x.show !== false),
])

const displayName = computed(() => session.user?.display_name || session.user?.username || (session.localOwner ? t('shell.localOwner') : ''))

const userMenu = computed<MenuItem[]>(() => [
  { heading: displayName.value },
  { label: t('nav.me'), icon: 'user', run: () => go('me') },
  { label: t('nav.about'), icon: 'info', run: () => go('about') },
  { separator: true },
  { heading: t('shell.appearance') },
  { label: t('shell.themeSystem'), icon: 'monitor', checked: themePref.value === 'system', run: () => setTheme('system') },
  { label: t('shell.themeLight'), icon: 'sun', checked: themePref.value === 'light', run: () => setTheme('light') },
  { label: t('shell.themeDark'), icon: 'moon', checked: themePref.value === 'dark', run: () => setTheme('dark') },
  { separator: true },
  { label: '中文', icon: 'language', checked: !isEn.value, run: () => setLocale('zh-CN') },
  { label: 'English', icon: 'language', checked: isEn.value, run: () => setLocale('en') },
  ...(session.localOwner ? [] : [{ separator: true }, { label: t('auth.logout'), icon: 'logout', run: logout }] as MenuItem[]),
])
const isEn = computed(() => t('lang') === 'en')

function go(name: string) {
  ui.drawer = false
  router.push({ name })
}

function isActive(name: string) {
  if (name === 'users') return route.name === 'users'
  return route.name === name
}

async function logout() {
  events.stop()
  storages.reset()
  await session.logout()
  router.replace({ name: 'login' })
}

function stopManaging() {
  ui.managing = null
  setTarget(null)
  storages.reset()
  router.push({ name: 'remotes' })
}

const offs: (() => void)[] = []
onMounted(() => {
  events.start()
  transfers.wire()
  offs.push(
    events.on('storage.status', (d) => {
      const name = d?.name || d?.storage
      if (!name) return
      if (d?.status === 'auth_expired') {
        if (!authExpired.value.includes(name)) authExpired.value.push(name)
      } else authExpired.value = authExpired.value.filter((x) => x !== name)
    }),
    events.on('update.available', (d) => {
      updateAvailable.value = d?.latest || d?.version || '1'
    }),
  )
  void storages.ensure().then(() => {
    authExpired.value = storages.items.filter((s) => s.status === 'auth_expired').map((s) => s.name)
  }).catch(() => {})
})
onBeforeUnmount(() => {
  offs.forEach((f) => f())
  events.stop()
})
watch(() => route.fullPath, () => (ui.drawer = false))
</script>

<template>
  <div class="shell" :class="{ 'drawer-open': ui.drawer }">
    <aside class="side" :aria-label="$t('nav.main')">
      <div class="brand">
        <Logo :size="26" />
        <span class="name">LemuniDrive</span>
      </div>
      <nav class="nav">
        <template v-for="(group, gi) in nav" :key="gi">
          <div v-if="group.length" class="group">
            <button v-for="it in group" :key="it.name" type="button" class="item" :class="{ active: isActive(it.name) }" :title="it.label" @click="go(it.name)">
              <Icon :name="it.icon" :size="18" />
              <span class="label">{{ it.label }}</span>
              <span v-if="it.badge" class="badge">{{ it.badge }}</span>
            </button>
          </div>
        </template>
      </nav>
      <div class="foot">
        <Menu :items="userMenu" side="top" :width="220">
          <button type="button" class="me" :title="displayName">
            <span class="avatar">{{ (displayName || '?').slice(0, 1).toUpperCase() }}</span>
            <span class="label ld-ellipsis">{{ displayName }}</span>
            <Icon name="more" :size="16" class="more" />
          </button>
        </Menu>
      </div>
    </aside>
    <div class="scrim" @click="ui.drawer = false" />
    <div class="main">
      <div class="topbar">
        <IconBtn icon="menu" :label="$t('nav.menu')" @click="ui.drawer = true" />
        <Logo :size="22" />
        <span class="name">LemuniDrive</span>
      </div>
      <div v-if="session.insecure" class="banner danger" role="alert"><Icon name="warning" :size="16" />{{ $t('shell.insecure') }}</div>
      <div v-if="ui.managing" class="banner accent">
        <Icon name="server" :size="16" />
        <span>{{ $t('shell.managing', { name: ui.managing.name }) }}</span>
        <span class="ld-spacer" />
        <button type="button" class="banner-btn" @click="stopManaging">{{ $t('shell.stopManaging') }}</button>
      </div>
      <div v-if="authExpired.length" class="banner warning">
        <Icon name="key" :size="16" />
        <span>{{ $t('shell.authExpired', { names: authExpired.join('、') }) }}</span>
        <span class="ld-spacer" />
        <button type="button" class="banner-btn" @click="go('storages')">{{ $t('shell.relogin') }}</button>
      </div>
      <div v-if="session.user?.must_change_password" class="banner warning">
        <Icon name="lock" :size="16" />
        <span>{{ $t('shell.mustChangePassword') }}</span>
        <span class="ld-spacer" />
        <button type="button" class="banner-btn" @click="go('me')">{{ $t('shell.changeNow') }}</button>
      </div>
      <div v-if="updateAvailable && session.isAdmin" class="banner info">
        <Icon name="arrow-up-right" :size="16" />
        <span>{{ $t('shell.updateAvailable') }}</span>
        <span class="ld-spacer" />
        <button type="button" class="banner-btn" @click="go('about')">{{ $t('shell.viewUpdate') }}</button>
        <IconBtn icon="close" :size="14" :label="$t('common.close')" @click="updateAvailable = ''" />
      </div>
      <RouterView v-slot="{ Component }">
        <component :is="Component" />
      </RouterView>
    </div>
  </div>
</template>

<style scoped>
.shell { display: flex; height: 100%; overflow: hidden; }
.side { width: 232px; flex: none; display: flex; flex-direction: column; background: var(--bg-soft); border-right: 1px solid var(--border); }
.brand { height: 52px; display: flex; align-items: center; gap: 10px; padding: 0 16px; flex: none; }
.brand .name { font-weight: 650; font-size: 15px; letter-spacing: .2px; }
.nav { flex: 1; overflow: auto; padding: 4px 8px; }
.group + .group { margin-top: 10px; padding-top: 10px; border-top: 1px solid var(--border); }
.item { display: flex; align-items: center; gap: 10px; width: 100%; height: 34px; padding: 0 10px; border: 0; border-radius: var(--radius-m); background: transparent; color: var(--text-2); text-align: left; font-size: 13.5px; }
.item:hover { background: var(--bg-hover); color: var(--text); }
.item.active { background: var(--bg-active); color: var(--text); font-weight: 500; }
.item .label { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.badge { min-width: 18px; height: 18px; border-radius: 9px; background: var(--accent); color: #fff; font-size: 11px; font-weight: 600; display: inline-flex; align-items: center; justify-content: center; padding: 0 5px; }
.foot { padding: 8px; border-top: 1px solid var(--border); flex: none; }
.me { display: flex; align-items: center; gap: 10px; width: 100%; height: 40px; padding: 0 8px; border: 0; border-radius: var(--radius-m); background: transparent; text-align: left; }
.me:hover { background: var(--bg-hover); }
.avatar { width: 26px; height: 26px; border-radius: 50%; background: var(--accent-soft); color: var(--accent); display: inline-flex; align-items: center; justify-content: center; font-size: 12.5px; font-weight: 600; flex: none; }
.me .label { flex: 1; min-width: 0; font-size: 13.5px; }
.me .more { color: var(--text-3); }
.main { flex: 1; min-width: 0; display: flex; flex-direction: column; overflow: hidden; }
.topbar { display: none; }
.scrim { display: none; }
.banner { display: flex; align-items: center; gap: 8px; padding: 8px 16px; font-size: 13px; flex: none; line-height: 1.45; }
.banner.danger { background: var(--danger); color: #fff; }
.banner.accent { background: var(--accent-soft); color: var(--accent); }
.banner.warning { background: rgba(194, 124, 14, .13); color: var(--warning); }
.banner.info { background: var(--bg-sunken); color: var(--text-2); }
.banner .ld-icon { flex: none; }
.banner-btn { border: 0; background: rgba(127, 127, 127, .16); color: inherit; border-radius: 5px; padding: 3px 10px; font-size: 12.5px; white-space: nowrap; }

/* 平板：图标栏 */
@media (max-width: 1100px) and (min-width: 761px) {
  .side { width: 60px; }
  .brand { justify-content: center; padding: 0; }
  .brand .name, .item .label, .me .label, .me .more { display: none; }
  .item { justify-content: center; padding: 0; position: relative; height: 40px; }
  .badge { position: absolute; top: 3px; right: 6px; min-width: 16px; height: 16px; font-size: 10px; }
  .me { justify-content: center; padding: 0; }
}
/* 手机：抽屉 */
@media (max-width: 760px) {
  .side { position: fixed; z-index: 950; top: 0; bottom: 0; left: 0; width: min(280px, 82vw); transform: translateX(-102%); transition: transform .2s var(--ease); box-shadow: var(--shadow-pop); padding-bottom: env(safe-area-inset-bottom); }
  .drawer-open .side { transform: none; }
  .drawer-open .scrim { display: block; position: fixed; inset: 0; z-index: 940; background: var(--overlay); }
  .item { height: 40px; font-size: 14.5px; }
  .topbar { display: flex; align-items: center; gap: 8px; height: 48px; padding: 0 10px; padding-top: env(safe-area-inset-top); border-bottom: 1px solid var(--border); flex: none; }
  .topbar .name { font-weight: 650; }
}
</style>
