// 存储与驱动的缓存：文件页按存储名查当前用户权限与驱动，存储页增删后刷新。
import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { Api } from '@/api/endpoints'
import type { DriverInfo, StorageInfo } from '@/api/types'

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
    loadedAt = 0
  }

  return { items, drivers, loading, byName, driver, refresh, ensure, reset }
})
