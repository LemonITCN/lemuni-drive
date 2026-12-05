<script setup lang="ts">
// 删除确认框：「移到回收站」（默认）/「彻底删除」/「取消」；回收站由 LemuniDrive 模拟时在说明旁放 i 图标。
import { computed, nextTick, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import Modal from './Modal.vue'
import Btn from './Btn.vue'
import InfoTip from './InfoTip.vue'
import { useDeleteDialog } from '@/lib/deleteConfirm'

const { t } = useI18n()
const d = useDeleteDialog()
const m = computed(() => d.state.model)
const trashBtn = ref<InstanceType<typeof Btn>>()
const purgeBtn = ref<InstanceType<typeof Btn>>()

const trashText = computed(() => (m.value.days > 0 ? t('files.trashHint', { days: m.value.days }) : t('files.trashHintNoDays')))
const emulatedText = computed(() => (m.value.days > 0 ? t('files.emulatedInfo', { days: m.value.days }) : t('files.emulatedInfoNoDays')))
const storagesText = computed(() => {
  const names = m.value.emulatedStorages.map((n) => t('files.quoted', { name: n })).join(t('files.listSep'))
  if (!names) return ''
  return m.value.emulatedCount > m.value.emulatedStorages.length
    ? t('files.emulatedStoragesMore', { names, n: m.value.emulatedCount, more: m.value.emulatedCount - m.value.emulatedStorages.length })
    : t('files.emulatedStorages', { names })
})

// 打开后把焦点放到默认按钮上（Shift+Delete 时为「彻底删除」），按回车即执行。
watch(() => d.state.open, async (o) => {
  if (!o) return
  await nextTick()
  setTimeout(() => {
    const want = d.state.preferPurge && m.value.canPurge ? purgeBtn.value : m.value.canTrash ? trashBtn.value : purgeBtn.value
    ;((want as any)?.$el as HTMLElement | undefined)?.focus()
  }, 30)
})
</script>

<template>
  <Modal v-model:open="d.state.open" :title="d.state.title" :width="420" @update:open="(v: boolean) => !v && d.resolve(null)">
    <div class="del-body">
      <p v-if="m.off" class="line" data-test="off">{{ m.canPurge ? t('files.trashOff') : t('files.trashOffNoPurge') }}</p>
      <p v-else-if="m.canTrash" class="line" data-test="trash-hint">
        <span>{{ trashText }}</span>
        <span v-if="m.emulated" class="info" data-test="emulated-info">
          <InfoTip :width="320">
            <span class="tip">{{ emulatedText }}</span>
            <span v-if="storagesText" class="tip names" data-test="emulated-storages">{{ storagesText }}</span>
          </InfoTip>
        </span>
      </p>
      <p v-if="m.canPurge && !m.off" class="line muted" data-test="purge-hint">{{ t('files.purgeHint') }}</p>
    </div>
    <template #footer>
      <Btn data-test="cancel" @click="d.resolve(null)">{{ t('common.cancel') }}</Btn>
      <Btn v-if="m.canPurge" ref="purgeBtn" variant="danger" data-test="purge" @click="d.resolve('purge')">{{ t('files.purge') }}</Btn>
      <Btn v-if="m.canTrash" ref="trashBtn" variant="primary" data-test="trash" @click="d.resolve('trash')">{{ t('files.moveToTrash') }}</Btn>
    </template>
  </Modal>
</template>

<style scoped>
.del-body { display: flex; flex-direction: column; gap: 6px; }
.line { margin: 0; color: var(--text-2); line-height: 1.6; display: flex; align-items: center; gap: 4px; flex-wrap: wrap; }
.muted { color: var(--text-3); }
.info { display: inline-flex; }
.tip { display: block; }
.names { margin-top: 6px; color: var(--text-2); }
</style>
