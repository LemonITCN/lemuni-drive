<script setup lang="ts">
// 目录选择器：跨存储、跨远程服务器浏览统一命名空间，选一个目录（复制 / 移动目标、挂载源、定时任务路径等）。
import { computed, ref, watch } from 'vue'
import Modal from '@/components/ui/Modal.vue'
import Btn from '@/components/ui/Btn.vue'
import Icon from '@/components/icons/Icon.vue'
import IconBtn from '@/components/ui/IconBtn.vue'
import Select from '@/components/ui/Select.vue'
import { Api } from '@/api/endpoints'
import type { Conflict, Entry } from '@/api/types'
import { joinPath, parentPath, segments, validName } from '@/lib/path'
import { fileIcon } from '@/lib/filetype'
import { promptDialog } from '@/lib/prompt'
import { errorText, t } from '@/i18n'
import { useToast } from '@/stores/toast'

const open = defineModel<boolean>('open', { default: false })
const props = withDefaults(
  defineProps<{ title: string; start?: string; okText?: string; conflict?: boolean; allowRoot?: boolean; showFiles?: boolean; disabledPaths?: string[] }>(),
  { start: '/', conflict: false, allowRoot: false, showFiles: false },
)
const emit = defineEmits<{ pick: [path: string, conflict: Conflict] }>()
const toast = useToast()
const cwd = ref('/')
const items = ref<Entry[]>([])
const loading = ref(false)
const err = ref('')
const conflictMode = ref<Conflict>('rename')
const chosenFile = ref('')

const crumbs = computed(() => segments(cwd.value))
const shown = computed(() => items.value.filter((e) => e.is_dir || props.showFiles))
const blocked = computed(() => (props.disabledPaths || []).some((p) => cwd.value === p || cwd.value.startsWith(p + '/')))
const canPick = computed(() => (props.allowRoot || cwd.value !== '/') && !blocked.value)

async function load(p: string) {
  loading.value = true
  err.value = ''
  chosenFile.value = ''
  try {
    const all: Entry[] = []
    let cursor: string | undefined
    for (let i = 0; i < 5; i++) {
      const r = await Api.list(p, { cursor, limit: 500 })
      all.push(...r.items)
      cursor = r.next_cursor
      if (!cursor) break
    }
    items.value = all.sort((a, b) => Number(b.is_dir) - Number(a.is_dir) || a.name.localeCompare(b.name))
    cwd.value = p
  } catch (e) {
    err.value = errorText(e)
  } finally {
    loading.value = false
  }
}

watch(open, (o) => {
  if (o) void load(props.start || '/')
}, { immediate: true })

function enter(e: Entry) {
  if (e.is_dir) void load(e.path)
  else chosenFile.value = chosenFile.value === e.path ? '' : e.path
}

async function mkdir() {
  const name = await promptDialog({ title: t('files.newFolder'), label: t('files.folderName') })
  if (!name) return
  if (!validName(name)) return toast.error(t('files.invalidName'))
  try {
    await Api.mkdir(joinPath(cwd.value, name))
    await load(joinPath(cwd.value, name))
  } catch (e) {
    toast.error(errorText(e))
  }
}

function ok() {
  emit('pick', chosenFile.value || cwd.value, conflictMode.value)
  open.value = false
}
</script>

<template>
  <Modal v-model:open="open" :title="title" :width="560" :padded="false">
    <div class="bar">
      <IconBtn icon="arrow-up" :label="$t('files.up')" :disabled="cwd === '/'" @click="load(parentPath(cwd))" />
      <div class="path">
        <button type="button" class="seg" @click="load('/')"><Icon name="home" :size="15" /></button>
        <template v-for="(s, i) in crumbs" :key="i">
          <Icon name="chevron-right" :size="13" class="sep" />
          <button type="button" class="seg" @click="load('/' + crumbs.slice(0, i + 1).join('/'))">{{ s }}</button>
        </template>
      </div>
      <IconBtn v-if="cwd !== '/'" icon="folder-plus" :label="$t('files.newFolder')" @click="mkdir" />
    </div>
    <div class="list">
      <div v-if="loading" class="state"><span class="spin" /></div>
      <div v-else-if="err" class="state err">{{ err }}</div>
      <div v-else-if="!shown.length" class="state">{{ $t('files.emptyFolder') }}</div>
      <button v-for="e in shown" v-else :key="e.path" type="button" class="row" :class="{ chosen: chosenFile === e.path }" @click="enter(e)">
        <Icon :name="fileIcon(e)" :size="18" :class="e.is_dir ? 'dir' : ''" />
        <span class="ld-ellipsis">{{ e.name }}</span>
        <Icon v-if="e.is_dir" name="chevron-right" :size="15" class="go" />
      </button>
    </div>
    <template #footer>
      <div v-if="conflict" class="conf">
        <span class="ld-muted">{{ $t('files.conflict') }}</span>
        <Select v-model="conflictMode" size="sm" :options="(['rename', 'overwrite', 'skip', 'error'] as const).map((v) => ({ value: v, label: $t('conflict.' + v) }))" />
      </div>
      <span class="ld-spacer" />
      <Btn @click="open = false">{{ $t('common.cancel') }}</Btn>
      <Btn variant="primary" :disabled="!canPick && !chosenFile" @click="ok">{{ okText || $t('common.choose') }}</Btn>
    </template>
  </Modal>
</template>

<style scoped>
.bar { display: flex; align-items: center; gap: 6px; padding: 4px 14px 8px; border-bottom: 1px solid var(--border); }
.path { flex: 1; display: flex; align-items: center; gap: 2px; overflow-x: auto; min-width: 0; scrollbar-width: none; }
.seg { border: 0; background: none; height: 26px; padding: 0 6px; border-radius: 5px; color: var(--text-2); white-space: nowrap; display: inline-flex; align-items: center; }
.seg:hover { background: var(--bg-hover); color: var(--text); }
.sep { color: var(--text-3); flex: none; }
.list { height: min(380px, 50vh); overflow: auto; padding: 6px; }
.row { display: flex; align-items: center; gap: 10px; width: 100%; height: 36px; padding: 0 10px; border: 0; background: none; border-radius: var(--radius-m); text-align: left; }
.row:hover { background: var(--bg-hover); }
.row.chosen { background: var(--select-bg); }
.row .dir { color: var(--accent); }
.row .go { margin-left: auto; color: var(--text-3); }
.state { padding: 40px; text-align: center; color: var(--text-3); }
.state.err { color: var(--danger); }
.spin { display: inline-block; width: 18px; height: 18px; border-radius: 50%; border: 2px solid var(--text-3); border-right-color: transparent; animation: spin .7s linear infinite; }
@keyframes spin { to { transform: rotate(360deg); } }
.conf { display: flex; align-items: center; gap: 8px; font-size: 13px; white-space: nowrap; }
.conf :deep(select) { width: auto; }
</style>
