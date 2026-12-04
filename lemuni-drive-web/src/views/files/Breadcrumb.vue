<script setup lang="ts">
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
    <button type="button" class="crumb root" :class="{ last: !crumbs.length }" @click="emit('go', '/')">
      <Icon name="home" :size="16" /><span>{{ $t('files.allStorages') }}</span>
    </button>
    <template v-for="(c, i) in crumbs" :key="c.path">
      <Icon name="chevron-right" :size="14" class="sep" />
      <button type="button" class="crumb" :class="{ last: i === crumbs.length - 1 }" :title="c.name" @click="emit('go', c.path)">{{ c.name }}</button>
    </template>
  </nav>
</template>

<style scoped>
.crumbs { display: flex; align-items: center; gap: 2px; min-width: 0; overflow-x: auto; scrollbar-width: none; flex: 1; }
.crumbs::-webkit-scrollbar { display: none; }
.crumb { border: 0; background: transparent; color: var(--text-2); height: 30px; padding: 0 8px; border-radius: var(--radius-m); font-size: 15px; white-space: nowrap; max-width: 220px; overflow: hidden; text-overflow: ellipsis; display: inline-flex; align-items: center; gap: 6px; flex: none; }
.crumb:hover { background: var(--bg-hover); color: var(--text); }
.crumb.last { color: var(--text); font-weight: 600; }
.sep { color: var(--text-3); flex: none; }
@media (max-width: 760px) { .crumb.root span { display: none; } .crumb { max-width: 140px; } }
</style>
