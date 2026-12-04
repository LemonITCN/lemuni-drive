<script setup lang="ts">
// 驱动原生分享链接（百度网盘、阿里云盘等）。不支持的存储由接口返回 not_supported。
import { ref, watch } from 'vue'
import Modal from '@/components/ui/Modal.vue'
import Btn from '@/components/ui/Btn.vue'
import Select from '@/components/ui/Select.vue'
import TextField from '@/components/ui/TextField.vue'
import { Api } from '@/api/endpoints'
import type { Entry, Share } from '@/api/types'
import { copyText } from '@/lib/clipboard'
import { errorText } from '@/i18n'

const open = defineModel<boolean>('open', { default: false })
const props = defineProps<{ entries: Entry[] }>()
const expires = ref(604800)
const password = ref('')
const share = ref<Share | null>(null)
const busy = ref(false)
const err = ref('')
watch(open, (o) => {
  if (o) {
    share.value = null
    err.value = ''
    password.value = ''
  }
})
async function create() {
  busy.value = true
  err.value = ''
  try {
    share.value = await Api.createShare({ paths: props.entries.map((e) => e.path), expires_seconds: expires.value, password: password.value.trim() || undefined })
  } catch (e) {
    err.value = errorText(e)
  } finally {
    busy.value = false
  }
}
function copyAll() {
  if (!share.value) return
  void copyText(share.value.password ? `${share.value.url}\n${share.value.password}` : share.value.url)
}
</script>

<template>
  <Modal v-model:open="open" :title="$t('files.share')" :width="460">
    <div class="form">
      <div class="ld-faint small ld-ellipsis">{{ entries.map((e) => e.name).join('、') }}</div>
      <template v-if="!share">
        <div class="ld-field">
          <span class="ld-label">{{ $t('files.shareExpires') }}</span>
          <Select v-model="expires" :options="[{ value: 86400, label: $t('expires.d1') }, { value: 604800, label: $t('expires.d7') }, { value: 2592000, label: $t('expires.d30') }, { value: 0, label: $t('expires.never') }]" />
        </div>
        <TextField v-model="password" :label="$t('files.sharePassword')" :placeholder="$t('files.sharePasswordPh')" mono />
      </template>
      <template v-else>
        <TextField :model-value="share.url" :label="$t('files.shareURL')" mono disabled />
        <TextField v-if="share.password" :model-value="share.password" :label="$t('files.sharePassword')" mono disabled />
      </template>
      <p v-if="err" class="err">{{ err }}</p>
    </div>
    <template #footer>
      <Btn @click="open = false">{{ $t('common.close') }}</Btn>
      <Btn v-if="share" variant="primary" icon="copy" @click="copyAll">{{ $t('common.copy') }}</Btn>
      <Btn v-else variant="primary" :loading="busy" @click="create">{{ $t('files.createShare') }}</Btn>
    </template>
  </Modal>
</template>

<style scoped>
.form { display: flex; flex-direction: column; gap: 12px; }
.small { font-size: 12.5px; }
.err { color: var(--danger); margin: 0; font-size: 13px; }
</style>
