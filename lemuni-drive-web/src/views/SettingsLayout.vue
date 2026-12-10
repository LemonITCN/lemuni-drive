<script setup lang="ts">
// 设置页（docs/desktop.md §6.1）：主导航只留文件、传输、回收站、定时任务，
// 「管」的功能（存储、挂载、远程服务器、Web 端、账号与授权、MCP 令牌、审计、通用、关于）都在这里分组。
import { computed } from 'vue'
import { useRoute } from 'vue-router'
import Icon from '@/components/icons/Icon.vue'
import { useSession } from '@/stores/session'
import { useUI } from '@/stores/ui'
import { settingsNav } from '@/lib/settingsNav'

const session = useSession()
const ui = useUI()
const route = useRoute()

const groups = computed(() => settingsNav({ isAdmin: session.isAdmin, localOwner: session.localOwner, hasUser: !!session.user, managing: !!ui.managing }))
</script>

<template>
  <div class="settings">
    <nav class="snav" :aria-label="$t('nav.settings')">
      <div class="stitle">{{ $t('nav.settings') }}</div>
      <div v-for="g in groups" :key="g.key" class="sgroup">
        <div class="sghead">{{ $t('nav.groups.' + g.key) }}</div>
        <RouterLink v-for="it in g.items" :key="it.name" :to="{ name: it.name }" class="sitem" :class="{ active: route.name === it.name }" :data-settings="it.name">
          <Icon :name="it.icon" :size="16" />
          <span class="ld-ellipsis">{{ $t(it.label) }}</span>
        </RouterLink>
      </div>
    </nav>
    <RouterView v-slot="{ Component }">
      <component :is="Component" />
    </RouterView>
  </div>
</template>

<style scoped>
.settings { flex: 1; min-height: 0; display: flex; overflow: hidden; }
.settings > :deep(.ld-page) { min-width: 0; }
.snav { width: 208px; flex: none; overflow: auto; padding: 18px 10px; border-right: 1px solid var(--border); }
.stitle { font-size: 17px; font-weight: 600; padding: 0 10px 12px; }
.sgroup + .sgroup { margin-top: 14px; }
.sghead { font-size: 11.5px; font-weight: 600; color: var(--text-3); padding: 0 10px 4px; letter-spacing: .2px; }
.sitem { display: flex; align-items: center; gap: 9px; height: 32px; padding: 0 10px; border-radius: var(--radius-m); color: var(--text-2); text-decoration: none; font-size: 13.5px; }
.sitem:hover { background: var(--bg-hover); color: var(--text); }
.sitem.active { background: var(--bg-active); color: var(--text); font-weight: 500; }
.sitem .ld-icon { flex: none; }
/* 手机：分组导航变成顶部横向滚动的标签 */
@media (max-width: 760px) {
  .settings { flex-direction: column; }
  .snav { width: auto; display: flex; align-items: center; gap: 4px; padding: 8px 12px; border-right: 0; border-bottom: 1px solid var(--border); overflow-x: auto; overflow-y: hidden; flex: none; scrollbar-width: none; }
  .snav::-webkit-scrollbar { display: none; }
  .stitle, .sghead { display: none; }
  .sgroup { display: contents; }
  .sitem { flex: none; height: 30px; white-space: nowrap; }
  .sitem .ld-icon { display: none; }
}
</style>
