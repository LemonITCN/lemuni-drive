<script setup lang="ts">
// 应用内标签栏（docs/design.md §4）：标题「存储名 · 当前目录名」，可拖动排序，中键关闭；
// 只有一个标签时不显示关闭按钮。
import { ref } from 'vue'
import Icon from '@/components/icons/Icon.vue'
import { tabTitle, type Tab } from '@/lib/tabs'
import { useTabs } from '@/stores/tabs'
import { t } from '@/i18n'

const tabs = useTabs()
const dragFrom = ref(-1)
const dragTo = ref(-1)
const MOD = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent) ? '⌘' : 'Ctrl+'

function title(tab: Tab) {
  return tabTitle(tab, t('browser.root'))
}
function onDragStart(i: number, ev: DragEvent) {
  dragFrom.value = i
  ev.dataTransfer?.setData('application/x-lemuni-tab', String(i))
  if (ev.dataTransfer) ev.dataTransfer.effectAllowed = 'move'
}
function onDragOver(i: number, ev: DragEvent) {
  if (dragFrom.value < 0) return
  ev.preventDefault()
  dragTo.value = i
}
function onDrop(i: number, ev: DragEvent) {
  if (dragFrom.value < 0) return
  ev.preventDefault()
  tabs.move(dragFrom.value, i)
  dragFrom.value = dragTo.value = -1
}
function onAux(id: string, ev: MouseEvent) {
  if (ev.button === 1) tabs.closeTab(id)
}
</script>

<template>
  <div class="tabbar" role="tablist" :aria-label="$t('browser.tabs')">
    <div v-for="(tab, i) in tabs.state.tabs" :key="tab.id" class="tab" role="tab" :aria-selected="tab.id === tabs.state.active"
      :class="{ on: tab.id === tabs.state.active, over: dragTo === i && dragFrom !== i }" :title="title(tab)" draggable="true" :data-tab="i"
      @click="tabs.activate(tab.id)" @auxclick="onAux(tab.id, $event)"
      @dragstart="onDragStart(i, $event)" @dragover="onDragOver(i, $event)" @drop="onDrop(i, $event)" @dragend="dragFrom = dragTo = -1">
      <Icon :name="tab.panes.length > 1 ? 'columns' : 'folder'" :size="14" class="ti" />
      <span class="tt">{{ title(tab) }}</span>
      <button v-if="tabs.state.tabs.length > 1" type="button" class="tx" :aria-label="$t('browser.closeTab')" :title="$t('browser.closeTab') + '（Alt+W）'" @click.stop="tabs.closeTab(tab.id)">
        <Icon name="close" :size="12" />
      </button>
    </div>
    <button type="button" class="tadd" :aria-label="$t('browser.newTab')" :title="$t('browser.newTab') + '（Alt+T / ' + MOD + 'T）'" data-new-tab @click="tabs.openTab()">
      <Icon name="plus" :size="15" />
    </button>
  </div>
</template>

<style scoped>
.tabbar { display: flex; align-items: flex-end; gap: 4px; padding: 8px 12px 0; min-width: 0; overflow-x: auto; scrollbar-width: none; flex: none; }
.tabbar::-webkit-scrollbar { display: none; }
.tab { position: relative; display: flex; align-items: center; gap: 7px; height: 34px; padding: 0 8px 0 12px; border-radius: 10px 10px 0 0; color: var(--fg-2); font-size: 12.5px; min-width: 96px; max-width: 220px; flex: 0 1 200px; cursor: default; user-select: none; }
.tab:hover { background: var(--hover); color: var(--fg); }
.tab.on { background: var(--surface); color: var(--fg); font-weight: 550; box-shadow: 0 -1px 0 var(--line), 1px 0 0 var(--line), -1px 0 0 var(--line); }
.tab.over { box-shadow: inset 2px 0 0 var(--accent); }
.ti { flex: none; color: var(--fg-3); }
.tab.on .ti { color: var(--accent); }
.tt { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.tx { width: 20px; height: 20px; border: 0; border-radius: 6px; background: transparent; color: var(--fg-3); display: inline-flex; align-items: center; justify-content: center; flex: none; opacity: 0; }
.tab:hover .tx, .tab.on .tx { opacity: 1; }
.tx:hover { background: var(--press); color: var(--fg); }
.tadd { width: 30px; height: 30px; margin-bottom: 2px; border: 0; border-radius: var(--radius-btn); background: transparent; color: var(--fg-2); display: inline-flex; align-items: center; justify-content: center; flex: none; }
.tadd:hover { background: var(--hover); color: var(--fg); }
</style>
