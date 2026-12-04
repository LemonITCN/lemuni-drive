import { createRouter, createWebHistory, type RouteLocationNormalized } from 'vue-router'
import { onAuthError } from '@/api/client'
import { useSession } from '@/stores/session'

export const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/setup', name: 'setup', component: () => import('@/views/auth/SetupView.vue'), meta: { public: true } },
    { path: '/login', name: 'login', component: () => import('@/views/auth/LoginView.vue'), meta: { public: true } },
    { path: '/totp-setup', name: 'totp-setup', component: () => import('@/views/auth/TotpSetupView.vue'), meta: { public: true } },
    // MCP OAuth 授权页：需要登录（含两步验证），但不在主界面框架里
    { path: '/connect/authorize', name: 'oauth-consent', component: () => import('@/views/auth/OAuthConsentView.vue') },
    {
      path: '/',
      component: () => import('@/views/AppShell.vue'),
      children: [
        { path: '', redirect: '/files' },
        { path: 'files/:path(.*)*', name: 'files', component: () => import('@/views/files/FilesView.vue') },
        { path: 'transfers', name: 'transfers', component: () => import('@/views/TransfersView.vue') },
        { path: 'trash', name: 'trash', component: () => import('@/views/TrashView.vue') },
        { path: 'jobs', name: 'jobs', component: () => import('@/views/JobsView.vue') },
        { path: 'storages', name: 'storages', component: () => import('@/views/StoragesView.vue') },
        { path: 'mounts', name: 'mounts', component: () => import('@/views/MountsView.vue'), meta: { admin: true } },
        { path: 'remotes', name: 'remotes', component: () => import('@/views/RemotesView.vue'), meta: { owner: true } },
        { path: 'admin/users', name: 'users', component: () => import('@/views/admin/UsersView.vue'), meta: { admin: true } },
        { path: 'admin/audit', name: 'audit', component: () => import('@/views/admin/AuditView.vue'), meta: { admin: true } },
        { path: 'settings', name: 'settings', component: () => import('@/views/SettingsView.vue'), meta: { admin: true } },
        { path: 'me', name: 'me', component: () => import('@/views/me/MeView.vue') },
        { path: 'about', name: 'about', component: () => import('@/views/AboutView.vue') },
      ],
    },
    { path: '/:rest(.*)*', redirect: '/files' },
  ],
})

/** 文件页地址：/files/<统一路径>，各段分别编码。 */
export function filesRoute(path: string) {
  const segs = path.split('/').filter(Boolean)
  return { name: 'files', params: { path: segs } }
}

function safeNext(to: RouteLocationNormalized) {
  return to.fullPath.startsWith('/') && !to.fullPath.startsWith('//') ? to.fullPath : '/'
}

router.beforeEach(async (to) => {
  const s = useSession()
  if (!s.loaded) {
    try {
      await s.load()
    } catch {
      // 服务不可达时仍进入登录页，由页面显示错误
      if (to.name !== 'login') return { name: 'login' }
      return true
    }
  }
  if (s.needsSetup) return to.name === 'setup' ? true : { name: 'setup' }
  if (to.name === 'setup') return '/'
  if (s.authState === 'totp_setup_required') return to.name === 'totp-setup' ? true : { name: 'totp-setup' }
  if (to.meta.public) {
    if (s.loggedIn && to.name === 'login') return '/'
    return true
  }
  if (!s.loggedIn) return { name: 'login', query: to.fullPath !== '/' && to.fullPath !== '/files' ? { next: safeNext(to) } : {} }
  if (to.meta.admin && !s.isAdmin) return '/files'
  if (to.meta.owner && !s.localOwner && !s.isAdmin) return '/files'
  return true
})

// 会话失效：回到登录页（保留当前地址以便登录后回来）
onAuthError((e) => {
  const s = useSession()
  const cur = router.currentRoute.value
  if (e.code === 'setup_required') {
    void s.load().finally(() => router.replace({ name: 'setup' }))
    return
  }
  if (e.code === 'totp_setup_required') {
    s.authState = 'totp_setup_required'
    void router.replace({ name: 'totp-setup' })
    return
  }
  if (cur.meta.public) return
  s.user = null
  s.authState = e.code === 'totp_required' ? 'totp_required' : ''
  void router.replace({ name: 'login', query: { next: safeNext(cur) } })
})
