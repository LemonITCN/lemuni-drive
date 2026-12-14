<script setup lang="ts">
// 「我的分享」（docs/spec.md §8.5 第 4 条）：列出所有支持分享的存储里的原生分享（GET /shares → {items, errors}），
// 复制链接（含提取码文案）、取消分享。某个存储列出失败时在顶部提示，不影响其他存储。
import { computed, onMounted, ref } from 'vue'
import PageHeader from '@/components/PageHeader.vue'
import EmptyState from '@/components/EmptyState.vue'
import Icon from '@/components/icons/Icon.vue'
import IconBtn from '@/components/ui/IconBtn.vue'
import { Api } from '@/api/endpoints'
import type { Share, ShareList } from '@/api/types'
import { useToast } from '@/stores/toast'
import { confirmDialog } from '@/lib/confirm'
import { copyText } from '@/lib/clipboard'
import { formatTime } from '@/lib/format'
import { realTime, shareTitle } from '@/lib/linkCaps'
import { errorText, t } from '@/i18n'

const toast = useToast()
const data = ref<ShareList>({ items: [], errors: [] })
const loading = ref(false)
const loaded = ref(false)
const loadErr = ref('')

async function load() {
  loading.value = true
  loadErr.value = ''
  try {
    data.value = await Api.shares()
  } catch (e) {
    loadErr.value = errorText(e)
  } finally {
    loading.value = false
    loaded.value = true
  }
}
onMounted(load)

const rows = computed(() =>
  data.value.items
    .map((s) => ({ s, title: shareTitle(s), created: realTime(s.created), expires: realTime(s.expires) }))
    .sort((a, b) => (b.created || '').localeCompare(a.created || '')),
)

function nameOf(r: (typeof rows.value)[number]) {
  return r.title.count > 1 ? t('shares.andMore', { name: r.title.name, n: r.title.count, rest: r.title.count - 1 }) : r.title.name
}

function copyLink(s: Share) {
  void copyText(s.password ? t('shares.copyText', { url: s.url, code: s.password }) : s.url)
}

async function cancel(r: (typeof rows.value)[number]) {
  const yes = await confirmDialog({ title: t('shares.cancelTitle'), message: t('shares.cancelMsg', { name: nameOf(r) }), danger: true, okText: t('shares.cancel') })
  if (!yes) return
  try {
    await Api.cancelShare(r.s.id, r.s.storage)
    data.value = { ...data.value, items: data.value.items.filter((x) => !(x.id === r.s.id && x.storage === r.s.storage)) }
    toast.success(t('shares.canceled'))
  } catch (e) {
    toast.error(errorText(e))
  }
}
</script>

<template>
  <div class="ld-page">
    <PageHeader :title="$t('nav.shares')" :info="$t('shares.info')">
      <IconBtn icon="refresh" :label="$t('files.refresh')" :disabled="loading" @click="load()" />
    </PageHeader>
    <div v-if="data.errors.length" class="errs" role="alert" data-shares-errors>
      <div v-for="e in data.errors" :key="e.storage" class="err-row">
        <Icon name="warning" :size="15" />
        <span>{{ $t('shares.storageFailed', { storage: e.storage, message: e.message || e.code }) }}</span>
      </div>
    </div>
    <div v-if="loading && !loaded" class="state"><span class="spin" /></div>
    <EmptyState v-else-if="loadErr" icon="error" :title="$t('shares.loadFailed')" :text="loadErr" />
    <EmptyState v-else-if="!rows.length" icon="share" :title="$t('shares.empty')" />
    <div v-else class="ld-card wrap" data-shares-list>
      <table class="ld-table">
        <thead>
          <tr>
            <th>{{ $t('files.name') }}</th>
            <th class="hide-sm">{{ $t('shares.storage') }}</th>
            <th class="hide-md">{{ $t('shares.created') }}</th>
            <th class="hide-sm">{{ $t('shares.expires') }}</th>
            <th class="hide-sm">{{ $t('files.sharePassword') }}</th>
            <th />
          </tr>
        </thead>
        <tbody>
          <tr v-for="r in rows" :key="(r.s.storage || '') + '/' + r.s.id">
            <td>
              <span class="nm" :title="(r.s.paths || []).join('\n')"><Icon name="share" :size="16" class="ld-faint" /><span class="ld-ellipsis">{{ nameOf(r) }}</span></span>
              <div class="sub show-sm ld-muted">{{ r.expires ? formatTime(r.expires) : $t('shares.permanent') }}<template v-if="r.s.password"> · <span class="ld-mono">{{ r.s.password }}</span></template></div>
            </td>
            <td class="hide-sm ld-muted ld-ellipsis st">{{ r.s.storage || '—' }}</td>
            <td class="hide-md ld-muted nowrap">{{ r.created ? formatTime(r.created) : '—' }}</td>
            <td class="hide-sm ld-muted nowrap">{{ r.expires ? formatTime(r.expires) : $t('shares.permanent') }}</td>
            <td class="hide-sm ld-mono">{{ r.s.password || '—' }}</td>
            <td class="acts">
              <IconBtn icon="copy" :label="$t('shares.copy')" @click="copyLink(r.s)" />
              <IconBtn icon="close" :label="$t('shares.cancel')" @click="cancel(r)" />
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </div>
</template>

<style scoped>
.errs { display: flex; flex-direction: column; gap: 4px; padding: 10px 12px; margin-bottom: 12px; border-radius: var(--radius-m); background: rgba(194, 124, 14, .13); color: var(--warning); font-size: 13px; }
.err-row { display: flex; align-items: flex-start; gap: 6px; line-height: 1.5; }
.err-row .ld-icon { flex: none; margin-top: 2px; }
.wrap { overflow-x: auto; }
.nm { display: flex; align-items: center; gap: 8px; min-width: 0; max-width: 360px; }
.st { max-width: 180px; }
.nowrap { white-space: nowrap; }
.acts { white-space: nowrap; text-align: right; width: 80px; }
.state { display: flex; justify-content: center; padding: 64px; }
.spin { width: 18px; height: 18px; border-radius: 50%; border: 2px solid var(--text-3); border-right-color: transparent; animation: spin .7s linear infinite; }
@keyframes spin { to { transform: rotate(360deg); } }
@media (max-width: 1000px) { .hide-md { display: none; } }
.sub { display: none; font-size: 12px; margin: 2px 0 0 24px; }
@media (max-width: 760px) { .hide-sm { display: none; } .show-sm { display: block; } .nm { max-width: 60vw; } .acts { width: auto; } }
</style>
