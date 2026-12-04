// 导航结构（docs/desktop.md §6.1）：主导航只有文件、传输、回收站、定时任务；
// 其余管理功能收进「设置」页，按分组列出。路由名与 router.ts 一致。

export interface NavEntry { name: string; icon: string; label: string }
export interface NavGroup { key: 'general' | 'storage' | 'service'; items: NavEntry[] }

/** 主导航（侧栏 / 抽屉）。 */
export const MAIN_NAV: NavEntry[] = [
  { name: 'files', icon: 'folder', label: 'nav.files' },
  { name: 'transfers', icon: 'transfer', label: 'nav.transfers' },
  { name: 'trash', icon: 'trash', label: 'nav.trash' },
  { name: 'jobs', icon: 'calendar', label: 'nav.jobs' },
]

/** 设置页里的路由名（用于判断当前是否在设置页）。 */
export const SETTINGS_ROUTES = ['settings', 'me', 'about', 'storages', 'mounts', 'remotes', 'server', 'users', 'tokens', 'audit'] as const

export interface Who { isAdmin: boolean; localOwner: boolean; hasUser: boolean; managing: boolean }

/** 设置页的分组导航：按身份去掉看不到的项，空分组不出现。 */
export function settingsNav(w: Who): NavGroup[] {
  const groups: NavGroup[] = [
    {
      key: 'general',
      items: [
        { name: 'settings', icon: 'settings', label: 'nav.general' },
        ...(w.hasUser ? [{ name: 'me', icon: 'user', label: 'nav.me' }] : []),
        { name: 'about', icon: 'info', label: 'nav.about' },
      ],
    },
    {
      key: 'storage',
      items: [
        { name: 'storages', icon: 'drive', label: 'nav.storages' },
        ...(w.isAdmin ? [{ name: 'mounts', icon: 'hard-drive', label: 'nav.mounts' }] : []),
        ...((w.localOwner || w.isAdmin) && !w.managing ? [{ name: 'remotes', icon: 'server', label: 'nav.remotes' }] : []),
      ],
    },
    {
      key: 'service',
      items: [
        ...(w.isAdmin ? [{ name: 'server', icon: 'globe', label: 'nav.server' }] : []),
        ...(w.isAdmin ? [{ name: 'users', icon: 'users', label: 'nav.users' }] : []),
        { name: 'tokens', icon: 'key', label: 'nav.tokens' },
        ...(w.isAdmin ? [{ name: 'audit', icon: 'shield', label: 'nav.audit' }] : []),
      ],
    },
  ]
  return groups.filter((g) => g.items.length)
}
