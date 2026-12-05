<script setup lang="ts">
// 面包屑（docs/design.md §2）：从存储名开始（没有「全部文件」），最后一段加粗带底色。
import { computed } from 'vue'
import Icon from '@/components/icons/Icon.vue'
import { segments } from '@/lib/path'
const props = defineProps<{ path: string }>()
const emit = defineEmits<{ go: [path: string] }>()
const crumbs = computed(() => {
  const segs = segments(props.path)
  return segs.map((name, i) => ({ name, path: '/' + segs.slice(0, i + 1).join('/') }))
})
</script>

<template>
  <nav class="crumbs" :aria-label="$t('files.breadcrumb')">
    <span v-if="!crumbs.length" class="crumb last"><Icon name="drive" :size="15" /><span>{{ $t('browser.root') }}</span></span>
    <template v-for="(c, i) in crumbs" :key="c.path">
      <Icon v-if="i > 0" name="chevron-right" :size="13" class="sep" />
      <button type="button" class="crumb" :class="{ last: i === crumbs.length - 1 }" :title="c.name" :aria-current="i === crumbs.length - 1 ? 'location' : undefined" @click="emit('go', c.path)">
        <Icon v-if="i === 0" name="drive" :size="15" />
        <span class="ld-ellipsis">{{ c.name }}</span>
      </button>
    </template>
  </nav>
</template>

<style scoped>
.crumbs { display: flex; align-items: center; gap: 2px; min-width: 0; overflow-x: auto; scrollbar-width: none; flex: 1 1 auto; }
.crumbs::-webkit-scrollbar { display: none; }
.crumb { border: 0; background: transparent; color: var(--fg-2); height: 28px; padding: 0 8px; border-radius: var(--radius-btn); font-size: 13.5px; white-space: nowrap; max-width: 200px; display: inline-flex; align-items: center; gap: 6px; flex: none; min-width: 0; }
button.crumb:hover { background: var(--hover); color: var(--fg); }
.crumb.last { color: var(--fg); font-weight: 600; background: var(--surface-2); }
.sep { color: var(--fg-3); flex: none; }
@media (max-width: 760px) { .crumb { max-width: 140px; } }
</style>
