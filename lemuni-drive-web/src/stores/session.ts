import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { clearCsrf, setCsrf } from '@/api/client'
import { Api, normalizeUser } from '@/api/endpoints'
import type { AuthState, Info, User } from '@/api/types'
import { isPlainHttpPublic } from '@/lib/insecure'
import { setLocale } from '@/i18n'

export const useSession = defineStore('session', () => {
  const loaded = ref(false)
  const info = ref<Info | null>(null)
  const user = ref<User | null>(null)
  const authState = ref<AuthState | ''>('')
  // 浏览器正以明文 HTTP 访问公网地址（只看地址栏）或服务端判定为公网明文时为 true
  const insecure = ref(isPlainHttpPublic(location.protocol, location.hostname))

  const needsSetup = computed(() => !!info.value?.needs_setup)
  const localOwner = computed(() => !!info.value?.local_owner)
  const isAdmin = computed(() => localOwner.value || !!user.value?.is_admin)
  const loggedIn = computed(() => localOwner.value || (!!user.value && authState.value === 'ok'))
  const version = computed(() => info.value?.version || '')

  function apply(d: Info) {
    loaded.value = true
    info.value = d
    user.value = d.user ? normalizeUser(d.user) : null
    authState.value = d.auth_state || (d.user ? 'ok' : '')
    if (d.csrf) setCsrf(d.csrf)
    if (d.plain_http) insecure.value = true
    if (user.value?.locale) setLocale(user.value.locale)
  }

  async function load() {
    apply(await Api.info())
  }

  async function logout() {
    try {
      await Api.logout()
    } catch {
      /* 会话已失效也算退出 */
    }
    user.value = null
    authState.value = ''
    clearCsrf()
    await load().catch(() => {})
  }

  return { loaded, info, user, authState, insecure, needsSetup, localOwner, isAdmin, loggedIn, version, apply, load, logout }
})
