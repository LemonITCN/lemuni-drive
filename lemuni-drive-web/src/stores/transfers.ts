// 传输：服务端传输任务（实时进度来自事件流）+ 浏览器上传队列（断点续传）。
import { defineStore } from 'pinia'
import { computed, reactive, ref } from 'vue'
import { Api } from '@/api/endpoints'
import type { Conflict, Task } from '@/api/types'
import { abortResumable, uploadFile, type PickedFile } from '@/lib/uploader'
import { joinPath, parentPath } from '@/lib/path'
import { errorText } from '@/i18n'
import { useEvents } from './events'

export interface UploadItem {
  id: number
  name: string
  path: string
  size: number
  loaded: number
  state: 'queued' | 'uploading' | 'done' | 'failed' | 'canceled'
  error?: string
  file: File
  conflict: Conflict
  started?: number
  speed: number
  ctrl?: AbortController
}

const CONCURRENCY = 3
let seq = 0

export const useTransfers = defineStore('transfers', () => {
  const tasks = ref<Task[]>([])
  const uploads = ref<UploadItem[]>([])
  const listeners = new Set<(dir: string) => void>()
  /** 本页面发起、要在右下角浮层里跟进进度的服务端任务（如分享转存）。 */
  const followed = ref<string[]>([])
  let wired = false

  const activeUploads = computed(() => uploads.value.filter((u) => u.state === 'queued' || u.state === 'uploading'))
  const activeTasks = computed(() => tasks.value.filter((t) => t.state === 'queued' || t.state === 'running'))
  const activeCount = computed(() => activeUploads.value.length + activeTasks.value.length)

  function upsertTask(t: Task) {
    if (!t || !t.id) return
    const i = tasks.value.findIndex((x) => x.id === t.id)
    if (i >= 0) tasks.value[i] = { ...tasks.value[i], ...t }
    else tasks.value.unshift(t)
  }

  function wire() {
    if (wired) return
    wired = true
    const ev = useEvents()
    ev.on('task.progress', (d) => upsertTask(d))
    ev.on('task.done', (d) => upsertTask(d))
  }

  /** 记下一个刚创建的服务端任务，让右下角浮层显示它的进度。 */
  function follow(t: Task) {
    if (!t?.id) return
    wire()
    upsertTask(t)
    if (!followed.value.includes(t.id)) followed.value.unshift(t.id)
  }
  const followedTasks = computed(() => followed.value.map((id) => tasks.value.find((t) => t.id === id)).filter((t): t is Task => !!t))
  const activeFollowed = computed(() => followedTasks.value.filter((t) => t.state === 'queued' || t.state === 'running'))

  async function refreshTasks() {
    wire()
    const r = await Api.tasks({ limit: 200 })
    tasks.value = r.items
  }

  /** 上传完成后通知文件页刷新对应目录。 */
  function onUploaded(fn: (dir: string) => void) {
    listeners.add(fn)
    return () => listeners.delete(fn)
  }

  function pump() {
    const running = uploads.value.filter((u) => u.state === 'uploading').length
    const next = uploads.value.filter((u) => u.state === 'queued').slice(0, Math.max(0, CONCURRENCY - running))
    for (const u of next) run(u)
  }

  async function run(item: UploadItem) {
    const u = uploads.value.find((x) => x.id === item.id)!
    u.state = 'uploading'
    u.error = undefined
    u.started = Date.now()
    u.ctrl = new AbortController()
    let lastT = Date.now()
    let lastN = u.loaded
    try {
      await uploadFile(u.path, u.file, u.conflict, {
        signal: u.ctrl.signal,
        onProgress: (n) => {
          u.loaded = n
          const now = Date.now()
          if (now - lastT >= 800) {
            u.speed = Math.round(((n - lastN) * 1000) / (now - lastT))
            lastT = now
            lastN = n
          }
        },
      })
      u.loaded = u.size
      u.state = 'done'
      listeners.forEach((fn) => fn(parentPath(u.path)))
    } catch (e: any) {
      if (e?.name === 'AbortError') u.state = 'canceled'
      else {
        u.state = 'failed'
        u.error = errorText(e)
      }
    } finally {
      u.speed = 0
      u.ctrl = undefined
      pump()
    }
  }

  function enqueue(dir: string, files: PickedFile[], conflict: Conflict = 'rename') {
    for (const f of files) {
      uploads.value.push(
        reactive({
          id: ++seq,
          name: f.file.name,
          path: joinPath(dir, f.rel),
          size: f.file.size,
          loaded: 0,
          state: 'queued',
          file: f.file,
          conflict,
          speed: 0,
        }) as UploadItem,
      )
    }
    pump()
  }

  function cancelUpload(id: number) {
    const u = uploads.value.find((x) => x.id === id)
    if (!u) return
    if (u.state === 'uploading') u.ctrl?.abort()
    else if (u.state === 'queued') u.state = 'canceled'
    void abortResumable(u.path, u.file)
  }

  function retryUpload(id: number) {
    const u = uploads.value.find((x) => x.id === id)
    if (!u || (u.state !== 'failed' && u.state !== 'canceled')) return
    u.state = 'queued'
    pump()
  }

  function clearFinished() {
    uploads.value = uploads.value.filter((u) => u.state === 'queued' || u.state === 'uploading')
    followed.value = activeFollowed.value.map((t) => t.id)
  }

  return {
    tasks, uploads, activeUploads, activeTasks, activeCount, followedTasks, activeFollowed,
    upsertTask, follow, refreshTasks, enqueue, cancelUpload, retryUpload, clearFinished, onUploaded, wire,
  }
})
