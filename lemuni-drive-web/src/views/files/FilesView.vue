<script setup lang="ts">
// 文件页（docs/design.md §2、§4）：标签栏 + 一个或两个浏览窗格（分屏）+ 右下角传输浮层。
// 标签页是应用内标签，状态记在 localStorage（stores/tabs），切到别的页面再回来、刷新页面都恢复原样。
// 地址栏 /files/<路径> 与有焦点窗格的位置同步：打开带路径的链接时把当前窗格转到那里。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import TabBar from '@/components/files/TabBar.vue'
import FilePane from '@/components/files/FilePane.vue'
import ConflictDialog from '@/components/files/ConflictDialog.vue'
import UploadPanel from './UploadPanel.vue'
import { filesRoute } from '@/router'
import { normalizePath } from '@/lib/path'
import { useTabs } from '@/stores/tabs'
import { useStorages } from '@/stores/storages'

const route = useRoute()
const router = useRouter()
const tabs = useTabs()
const storages = useStorages()

const routePath = computed(() => {
  const p = route.params.path
  const segs = Array.isArray(p) ? p : p ? [p] : []
  return normalizePath('/' + segs.filter(Boolean).join('/')) || '/'
})

// 地址栏 → 窗格（只在地址带路径且与当前位置不同时）
watch(routePath, (p) => {
  if (p !== '/' && p.toLowerCase() !== tabs.focused.path.toLowerCase()) tabs.navigate(p)
}, { immediate: true })
// 窗格 → 地址栏
watch(() => tabs.focused.path, (p) => {
  if (route.name === 'files' && p.toLowerCase() !== routePath.value.toLowerCase()) void router.replace(filesRoute(p))
}, { immediate: true })

const narrow = ref(typeof window !== 'undefined' && window.innerWidth < 900)
function onResize() {
  narrow.value = window.innerWidth < 900
}
/** 窄屏不分屏：只显示有焦点的窗格。 */
const visiblePanes = computed(() => {
  const t = tabs.active
  return narrow.value ? [t.panes[Math.min(t.focus, t.panes.length - 1)]] : t.panes
})
const split = computed(() => visiblePanes.value.length > 1)

function onKey(ev: KeyboardEvent) {
  const tgt = ev.target as HTMLElement | null
  if (tgt?.closest?.('input, textarea, select, [contenteditable=true], [role=dialog]')) return
  const mod = ev.metaKey || ev.ctrlKey
  const code = ev.code
  // 新标签 / 关闭标签：⌘T、⌘W 多数浏览器不让网页拦截，另提供 Alt+T、Alt+W
  if ((mod || ev.altKey) && !ev.shiftKey && code === 'KeyT') {
    ev.preventDefault()
    tabs.openTab()
  } else if ((mod || ev.altKey) && !ev.shiftKey && code === 'KeyW' && tabs.state.tabs.length > 1) {
    ev.preventDefault()
    tabs.closeTab(tabs.state.active)
  } else if ((mod || ev.altKey) && ev.shiftKey && (code === 'BracketLeft' || code === 'BracketRight')) {
    ev.preventDefault()
    tabs.cycle(code === 'BracketLeft' ? -1 : 1)
  } else if (mod && code === 'Backslash' && !narrow.value) {
    ev.preventDefault()
    tabs.toggleSplit()
  }
}

onMounted(() => {
  // 第一次打开且地址没带路径：直接进第一个存储，而不是停在存储选择页
  if (tabs.takeFresh() && tabs.focused.path === '/') {
    void storages.ensure().then(() => {
      const first = storages.items.find((s) => !s.disabled)
      if (first && tabs.focused.path === '/') tabs.navigate('/' + first.name, { push: false })
    }).catch(() => {})
  }
  window.addEventListener('keydown', onKey)
  window.addEventListener('resize', onResize)
})
onBeforeUnmount(() => {
  window.removeEventListener('keydown', onKey)
  window.removeEventListener('resize', onResize)
})
</script>

<template>
  <div class="files">
    <TabBar class="tabs" />
    <div class="panes" :class="{ split }">
      <FilePane v-for="p in visiblePanes" :key="tabs.active.id + p.id" :pane="p" :split="split"
        :focused="p.id === tabs.focused.id" @focus="tabs.focusPane(p.id)" />
    </div>
    <ConflictDialog />
    <UploadPanel />
  </div>
</template>

<style scoped>
.files { flex: 1; min-height: 0; display: flex; flex-direction: column; position: relative; background: var(--win); }
.panes { flex: 1; min-height: 0; display: flex; gap: 8px; border-top: 1px solid var(--line); background: var(--surface); }
.panes.split { padding: 8px; background: var(--win); }
@media (max-width: 760px) {
  .tabs { display: none; }
  .panes { border-top: 0; }
}
</style>
