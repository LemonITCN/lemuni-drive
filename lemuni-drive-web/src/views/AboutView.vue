<script setup lang="ts">
import { onMounted, ref } from 'vue'
import PageHeader from '@/components/PageHeader.vue'
import Logo from '@/components/brand/Logo.vue'
import Icon from '@/components/icons/Icon.vue'
import Btn from '@/components/ui/Btn.vue'
import { Api } from '@/api/endpoints'
import type { UpdateInfo } from '@/api/types'
import { useSession } from '@/stores/session'
import { useToast } from '@/stores/toast'
import { confirmDialog } from '@/lib/confirm'
import { withReauth } from '@/lib/reauth'
import { formatFullTime } from '@/lib/format'
import { errorText, t } from '@/i18n'

const session = useSession()
const toast = useToast()
const upd = ref<UpdateInfo | null>(null)
const busy = ref('')
const REPO = 'https://github.com/LemonITCN/lemuni-drive'

async function load() {
  if (!session.isAdmin) return
  try {
    upd.value = await Api.update()
  } catch {
    upd.value = null
  }
}
onMounted(load)

async function check() {
  busy.value = 'check'
  try {
    upd.value = await Api.checkUpdate()
    if (!upd.value?.available) toast.success(t('about.upToDate'))
  } catch (e) {
    toast.error(errorText(e))
  } finally {
    busy.value = ''
  }
}
async function apply() {
  if (!upd.value?.latest) return
  if (!(await confirmDialog({ title: t('about.applyTitle'), message: t('about.applyMsg', { v: upd.value.latest }), okText: t('about.apply') }))) return
  busy.value = 'apply'
  try {
    upd.value = await withReauth(() => Api.applyUpdate())
    toast.info(t('about.applying'))
    // 守护进程升级后会平滑重启，稍后重新加载页面
    setTimeout(() => location.reload(), 15000)
  } catch (e) {
    toast.error(errorText(e))
  } finally {
    busy.value = ''
  }
}
</script>

<template>
  <div class="ld-page narrow">
    <PageHeader :title="$t('nav.about')" />
    <div class="ld-card hero">
      <Logo :size="56" />
      <div>
        <div class="name">LemuniDrive</div>
        <div class="ld-muted">{{ $t('about.tagline') }}</div>
        <div class="meta ld-mono">{{ session.version || 'dev' }}<template v-if="session.info?.os"> · {{ session.info.os }}/{{ session.info.arch }}</template></div>
      </div>
    </div>

    <section v-if="session.isAdmin" class="ld-section">
      <h3>{{ $t('about.update') }}</h3>
      <div class="ld-card box">
        <div class="row">
          <div>
            <div v-if="upd?.available" class="b accent"><Icon name="arrow-up-right" :size="15" /> {{ $t('about.newVersion', { v: upd.latest }) }}</div>
            <div v-else class="b">{{ $t('about.current', { v: upd?.current || session.version }) }}</div>
            <div v-if="upd?.checked_at" class="ld-faint small">{{ $t('about.checkedAt', { t: formatFullTime(upd.checked_at) }) }}</div>
          </div>
          <span class="ld-spacer" />
          <Btn size="sm" icon="refresh" :loading="busy === 'check'" @click="check">{{ $t('about.check') }}</Btn>
          <Btn v-if="upd?.available" size="sm" variant="primary" :loading="busy === 'apply' || upd.applying" @click="apply">{{ $t('about.apply') }}</Btn>
        </div>
        <pre v-if="upd?.available && upd.notes" class="notes">{{ upd.notes }}</pre>
      </div>
    </section>

    <section class="ld-section">
      <h3>{{ $t('about.links') }}</h3>
      <div class="ld-card box links">
        <a :href="REPO" target="_blank" rel="noopener noreferrer"><Icon name="code" :size="16" />{{ $t('about.source') }}</a>
        <a :href="REPO + '/releases'" target="_blank" rel="noopener noreferrer"><Icon name="download" :size="16" />{{ $t('about.releases') }}</a>
        <a :href="REPO + '/issues'" target="_blank" rel="noopener noreferrer"><Icon name="comment" :size="16" />{{ $t('about.issues') }}</a>
      </div>
      <p class="ld-faint small">{{ $t('about.license') }}</p>
    </section>
  </div>
</template>

<style scoped>
.narrow { max-width: 760px; }
.hero { display: flex; gap: 18px; align-items: center; padding: 20px; margin-bottom: 28px; }
.name { font-size: 20px; font-weight: 650; }
.meta { font-size: 12.5px; color: var(--text-3); margin-top: 4px; }
.box { padding: 16px 18px; }
.row { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.b { font-weight: 500; display: flex; align-items: center; gap: 6px; }
.accent { color: var(--accent); }
.small { font-size: 12.5px; }
.notes { margin: 14px 0 0; padding: 12px; background: var(--bg-soft); border-radius: var(--radius-m); font-size: 12.5px; white-space: pre-wrap; max-height: 300px; overflow: auto; font-family: var(--font-ui); }
.links { display: flex; flex-direction: column; gap: 10px; }
.links a { display: inline-flex; align-items: center; gap: 8px; color: var(--text); text-decoration: none; }
.links a:hover { color: var(--accent); }
</style>
