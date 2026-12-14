<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import Logo from '@/components/brand/Logo.vue'
import Icon from '@/components/icons/Icon.vue'
import IconBtn from '@/components/ui/IconBtn.vue'
import Menu, { type MenuItem } from '@/components/ui/Menu.vue'
import SideStorages from '@/components/shell/SideStorages.vue'
import ShareOpenDialog from '@/views/files/ShareOpenDialog.vue'
import { setTarget } from '@/api/client'
import { useSession } from '@/stores/session'
import { useEvents } from '@/stores/events'
import { useTransfers } from '@/stores/transfers'
import { useStorages } from '@/stores/storages'
import { useUI } from '@/stores/ui'
import { setLocale, t } from '@/i18n'
import { setTheme, themePref } from '@/lib/theme'
import { SETTINGS_ROUTES, activityNav } from '@/lib/settingsNav'

const session = useSession()
const events = useEvents()
const transfers = useTransfers()
const storages = useStorages()
const ui = useUI()
const route = useRoute()
const router = useRouter()
const authExpired = ref<string[]>([])
const updateAvailable = ref('')

interface NavItem { name: string; icon: string; label: string; badge?: number }

// 侧栏（docs/design.md §2）：上面是存储卡片（没有「全部文件」），下面「活动」分组：传输、回收站、定时任务，
// 有声明原生分享的存储时加「我的分享」；底部身份 + 齿轮（设置）。其余管理功能在「设置」页里分组。
const nav = computed<NavItem[]>(() => activityNav(storages.shareEnabled).map((x) => ({ ...x, label: t(x.label), badge: x.name === 'transfers' ? transfers.activeCount : undefined })))
const inSettings = computed(() => (SETTINGS_ROUTES as readonly string[]).includes(String(route.name || '')))

const displayName = computed(() => session.user?.display_name || session.user?.username || (session.localOwner ? t('shell.localOwner') : ''))

const userMenu = computed<MenuItem[]>(() => [
  { heading: displayName.value },
  ...(session.user ? [{ label: t('nav.me'), icon: 'user', run: () => go('me') }] : []),
  { label: t('shareOpen.menu'), icon: 'link', hint: isMacPlatform ? '⌘⇧O' : 'Ctrl+Shift+O', run: () => ui.openShare('') },
  { label: t('nav.settings'), icon: 'settings', run: () => go('settings') },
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
const isMacPlatform = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent)

function go(name: string) {
  ui.drawer = false
  router.push({ name })
}

function isActive(name: string) {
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

// 打开分享链接：⌘⇧O / Ctrl+Shift+O（浏览器占用时另有 Alt+Shift+O），任何页面都可以用（docs/spec.md §8.4）
function onKey(ev: KeyboardEvent) {
  if (ev.code !== 'KeyO' || !ev.shiftKey || !(ev.metaKey || ev.ctrlKey || ev.altKey)) return
  if ((ev.target as HTMLElement | null)?.closest?.('[role=dialog]')) return
  ev.preventDefault()
  ui.drawer = false
  ui.openShare('')
}

const offs: (() => void)[] = []
onMounted(() => {
  window.addEventListener('keydown', onKey)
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
  window.removeEventListener('keydown', onKey)
  offs.forEach((f) => f())
  events.stop()
})
watch(() => route.fullPath, () => (ui.drawer = false))
</script>

<template>
  <div class="shell" :class="{ 'drawer-open': ui.drawer }">
    <aside class="side" :aria-label="$t('nav.main')">
      <div class="brand">
        <Logo :size="24" />
        <span class="name">LemuniDrive</span>
      </div>
      <nav class="nav">
        <SideStorages @navigated="ui.drawer = false" />
        <div class="group">
          <div class="ghead">{{ $t('browser.activity') }}</div>
          <button v-for="it in nav" :key="it.name" type="button" class="item" :class="{ active: isActive(it.name) }" :title="it.label" :data-nav="it.name" @click="go(it.name)">
            <Icon :name="it.icon" :size="17" />
            <span class="label">{{ it.label }}</span>
            <span v-if="it.badge" class="badge">{{ it.badge }}</span>
          </button>
        </div>
      </nav>
      <div class="foot">
        <Menu :items="userMenu" side="top" :width="220">
          <button type="button" class="me" :title="displayName">
            <span class="avatar">{{ (displayName || '?').slice(0, 1).toUpperCase() }}</span>
            <span class="label ld-ellipsis">{{ displayName }}</span>
          </button>
        </Menu>
        <IconBtn class="gear" :class="{ on: inSettings }" icon="settings" :size="17" :label="$t('nav.settings')" data-nav="settings" @click="go('settings')" />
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
      <ShareOpenDialog />
    </div>
  </div>
</template>

<style scoped>
.shell { display: flex; height: 100%; overflow: hidden; background: var(--win); }
.side { width: 248px; flex: none; display: flex; flex-direction: column; background: var(--side); border-right: 1px solid var(--line); }
.brand { height: 52px; display: flex; align-items: center; gap: 10px; padding: 0 18px; flex: none; }
.brand .name { font-weight: 650; font-size: 15px; letter-spacing: .2px; }
.nav { flex: 1; overflow: auto; padding: 2px 10px 12px; display: flex; flex-direction: column; gap: 14px; }
.ghead { font-size: 11.5px; font-weight: 600; color: var(--fg-3); padding: 6px 8px 4px; letter-spacing: .3px; }
.group { display: flex; flex-direction: column; gap: 2px; }
.item { display: flex; align-items: center; gap: 10px; width: 100%; height: 34px; padding: 0 10px; border: 0; border-radius: var(--radius-btn); background: transparent; color: var(--fg-2); text-align: left; font-size: 13px; }
.item:hover { background: var(--hover); color: var(--fg); }
.item.active { background: var(--accent-soft); color: var(--accent-ink); font-weight: 550; }
.item .label { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.badge { min-width: 18px; height: 18px; border-radius: 9px; background: var(--accent); color: #fff; font-size: 11px; font-weight: 600; display: inline-flex; align-items: center; justify-content: center; padding: 0 5px; font-variant-numeric: tabular-nums; }
.foot { padding: 8px 10px; border-top: 1px solid var(--line); flex: none; display: flex; align-items: center; gap: 4px; }
.me { display: flex; align-items: center; gap: 10px; flex: 1; min-width: 0; height: 40px; padding: 0 8px; border: 0; border-radius: var(--radius-btn); background: transparent; text-align: left; }
.me:hover { background: var(--hover); }
.avatar { width: 26px; height: 26px; border-radius: 50%; background: var(--accent-soft); color: var(--accent-ink); display: inline-flex; align-items: center; justify-content: center; font-size: 12.5px; font-weight: 600; flex: none; }
.me .label { flex: 1; min-width: 0; font-size: 13px; }
.gear.on { color: var(--accent-ink); background: var(--accent-soft); }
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
  .side { width: 64px; }
  .brand { justify-content: center; padding: 0; }
  .nav { padding: 2px 6px 12px; }
  .brand .name, .item .label, .me .label, .ghead { display: none; }
  .item { justify-content: center; padding: 0; position: relative; height: 40px; }
  .badge { position: absolute; top: 3px; right: 6px; min-width: 16px; height: 16px; font-size: 10px; }
  .foot { flex-direction: column; padding: 8px 6px; }
  .me { justify-content: center; padding: 0; flex: none; width: 100%; }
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
