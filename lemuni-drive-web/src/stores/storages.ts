// 存储与驱动的缓存：文件页按存储名查当前用户权限与驱动，存储页增删后刷新。
// 远程服务器下的存储不在 /storages 里，它们的驱动 ID 从列表 / stat 的条目里记下来（remoteDrivers），
// 用来判断文件菜单里出不出现「分享…」「生成访问链接…」（docs/spec.md §8.5）。
import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { Api } from '@/api/endpoints'
import type { DriverInfo, Entry, StorageInfo } from '@/api/types'
import { hasShareStorage, linkCapsFor, remoteKey, type LinkCaps } from '@/lib/linkCaps'
import { parentPath, segments } from '@/lib/path'

export const useStorages = defineStore('storages', () => {
  const items = ref<StorageInfo[]>([])
  const drivers = ref<DriverInfo[]>([])
  const loading = ref(false)
  let loadedAt = 0

  const byName = computed(() => {
    const m = new Map<string, StorageInfo>()
    for (const s of items.value) m.set(s.name.toLowerCase(), s)
    return m
  })

  function driver(id: string | undefined) {
    return drivers.value.find((d) => d.id === id)
  }

  /** 远程服务器下的存储：「服务器/存储」（小写）→ 远程那边的驱动 ID。 */
  const remoteDrivers = ref<Record<string, string>>({})
  /** 记下列表 / stat 返回的远程存储条目（/<服务器>/<存储>，kind=storage）。 */
  function noteEntries(list: Entry[]) {
    for (const e of list) {
      if (e.kind !== 'storage' || !e.driver || parentPath(e.path) === '/') continue
      const segs = segments(e.path)
      if (segs.length !== 2) continue
      const k = remoteKey(segs[0], segs[1])
      if (remoteDrivers.value[k] !== e.driver) remoteDrivers.value[k] = e.driver
    }
  }
  /** 路径在远程服务器的存储里、但还不知道那个存储的驱动时，返回要 stat 的路径（/<服务器>/<存储>）。 */
  function unknownRemote(path: string): string {
    const segs = segments(path)
    if (segs.length < 2 || byName.value.has(segs[0].toLowerCase())) return ''
    return remoteKey(segs[0], segs[1]) in remoteDrivers.value ? '' : '/' + segs[0] + '/' + segs[1]
  }
  function linksFor(path: string): LinkCaps {
    return linkCapsFor(path, byName.value, drivers.value, (k) => remoteDrivers.value[k])
  }
  const shareEnabled = computed(() => hasShareStorage(items.value, drivers.value))

  async function refresh() {
    loading.value = true
    try {
      const [s, d] = await Promise.all([Api.storages(), drivers.value.length ? Promise.resolve(drivers.value) : Api.drivers()])
      items.value = s
      drivers.value = d
      loadedAt = Date.now()
    } finally {
      loading.value = false
    }
  }

  async function ensure() {
    if (Date.now() - loadedAt > 30000) await refresh()
  }

  function reset() {
    items.value = []
    drivers.value = []
    remoteDrivers.value = {}
    loadedAt = 0
  }

  return { items, drivers, loading, byName, driver, refresh, ensure, reset, remoteDrivers, noteEntries, unknownRemote, linksFor, shareEnabled }
})
