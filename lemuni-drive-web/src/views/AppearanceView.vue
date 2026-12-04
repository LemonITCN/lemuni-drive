<script setup lang="ts">
// 设置 → 外观（docs/design.md §5）：强调色、浅色 / 深色、密度、默认视图与卡片大小、隐藏文件与扩展名。
// 只影响本浏览器；下方实时预览卡片与列表。
import { computed, ref } from 'vue'
import PageHeader from '@/components/PageHeader.vue'
import InfoTip from '@/components/ui/InfoTip.vue'
import Segmented from '@/components/ui/Segmented.vue'
import Switch from '@/components/ui/Switch.vue'
import Btn from '@/components/ui/Btn.vue'
import Icon from '@/components/icons/Icon.vue'
import CardGrid from '@/components/files/CardGrid.vue'
import ListTable from '@/components/files/ListTable.vue'
import type { Entry } from '@/api/types'
import { ACCENTS, CARD_MAX, CARD_MIN, prefs, resetPrefs, systemAccentSupported, type Accent } from '@/lib/prefs'
import { setTheme, themePref, type ThemePref } from '@/lib/theme'
import { clearDirViews } from '@/lib/viewState'
import { DEFAULT_COLUMNS } from '@/lib/fileList'
import { t } from '@/i18n'
import { useToast } from '@/stores/toast'

const toast = useToast()
const theme = ref<ThemePref>(themePref.value)
const sysAccent = systemAccentSupported()
const accents = computed(() => [...ACCENTS.map((a) => a.id as Accent), ...(sysAccent ? (['system'] as Accent[]) : [])])
const swatch: Record<string, string> = Object.fromEntries(ACCENTS.map((a) => [a.id, a.light]))

function onTheme(v: string) {
  theme.value = v as ThemePref
  setTheme(v as ThemePref)
}
function reset() {
  resetPrefs()
  onTheme('system')
  toast.success(t('appearance.resetDone'))
}
function forget() {
  clearDirViews()
  toast.success(t('appearance.forgetDone'))
}

const now = new Date().toISOString()
const sample = computed<Entry[]>(() => [
  { path: '/demo/' + t('appearance.sample.folder'), name: t('appearance.sample.folder'), is_dir: true, size: 0, mod_time: now },
  { path: '/demo/' + t('appearance.sample.doc'), name: t('appearance.sample.doc'), is_dir: false, size: 482_113, mod_time: now },
  { path: '/demo/' + t('appearance.sample.sheet'), name: t('appearance.sample.sheet'), is_dir: false, size: 91_240, mod_time: now },
  { path: '/demo/release.pdf', name: 'release.pdf', is_dir: false, size: 2_301_220, mod_time: now },
  { path: '/demo/' + t('appearance.sample.archive'), name: t('appearance.sample.archive'), is_dir: false, size: 73_400_320, mod_time: now },
  { path: '/demo/main.go', name: 'main.go', is_dir: false, size: 4_120, mod_time: now },
  ...(prefs.showHidden ? [{ path: '/demo/.env', name: '.env', is_dir: false, size: 120, mod_time: now }] : []),
])
const selected = ref<string[]>(['/demo/release.pdf'])
const pick = (e: Entry) => (selected.value = [e.path])
</script>

<template>
  <div class="ld-page narrow">
    <PageHeader :title="$t('appearance.title')" :info="$t('appearance.info')">
      <Btn size="sm" variant="ghost" icon="undo" @click="reset">{{ $t('appearance.reset') }}</Btn>
    </PageHeader>

    <section class="ld-section">
      <div class="ld-card box">
        <div class="row">
          <span class="lbl">{{ $t('appearance.accent') }}</span>
          <div class="swatches" role="radiogroup" :aria-label="$t('appearance.accent')">
            <button v-for="a in accents" :key="a" type="button" role="radio" class="sw" :class="{ on: prefs.accent === a, sys: a === 'system' }" :aria-checked="prefs.accent === a"
              :title="$t('appearance.accents.' + a)" :data-accent="a" :style="a !== 'system' ? { '--c': swatch[a] } : undefined" @click="prefs.accent = a">
              <Icon v-if="prefs.accent === a" name="check" :size="14" :stroke="2.4" />
            </button>
            <span class="swname">{{ $t('appearance.accents.' + prefs.accent) }}</span>
          </div>
        </div>
        <div class="row mt">
          <span class="lbl">{{ $t('appearance.theme') }}</span>
          <Segmented :model-value="theme" :options="[{ value: 'system', label: $t('shell.themeSystem'), icon: 'monitor' }, { value: 'light', label: $t('shell.themeLight'), icon: 'sun' }, { value: 'dark', label: $t('shell.themeDark'), icon: 'moon' }]" @update:model-value="onTheme" />
        </div>
        <div class="row mt">
          <span class="lbl">{{ $t('appearance.density') }}</span>
          <Segmented v-model="prefs.density" :options="[{ value: 'comfortable', label: $t('appearance.comfortable') }, { value: 'compact', label: $t('appearance.compact') }]" />
        </div>
      </div>
    </section>

    <section class="ld-section">
      <h3>{{ $t('appearance.files') }}</h3>
      <div class="ld-card box">
        <div class="row">
          <span class="lbl">{{ $t('appearance.defaultView') }}</span>
          <Segmented v-model="prefs.defaultView" :options="[{ value: 'card', label: $t('browser.cardView'), icon: 'grid' }, { value: 'list', label: $t('browser.listView'), icon: 'list' }]" />
        </div>
        <div class="row mt">
          <span class="lbl">{{ $t('appearance.defaultCardSize') }}</span>
          <label class="sizer">
            <Icon name="zoom-out" :size="14" />
            <input v-model.number="prefs.defaultCardSize" type="range" :min="CARD_MIN" :max="CARD_MAX" step="4" :aria-label="$t('appearance.defaultCardSize')" />
            <Icon name="zoom-in" :size="14" />
            <span class="num">{{ prefs.defaultCardSize }}</span>
          </label>
        </div>
        <div class="row mt">
          <span class="lbl">{{ $t('appearance.showHidden') }}<InfoTip :text="$t('appearance.showHiddenInfo')" /></span>
          <Switch v-model="prefs.showHidden" />
        </div>
        <div class="row mt">
          <span class="lbl">{{ $t('appearance.showExt') }}</span>
          <Switch v-model="prefs.showExt" />
        </div>
        <div class="row mt">
          <span class="lbl" />
          <Btn size="sm" variant="ghost" icon="trash" @click="forget">{{ $t('appearance.forgetDirs') }}</Btn>
        </div>
      </div>
    </section>

    <section class="ld-section">
      <h3>{{ $t('appearance.preview') }}</h3>
      <div class="ld-card preview" data-preview>
        <CardGrid v-if="prefs.defaultView === 'card'" :entries="sample" :selected="selected" :size="prefs.defaultCardSize" :menu-for="() => []" @pick="pick" />
        <ListTable v-else :entries="sample" :selected="selected" :columns="DEFAULT_COLUMNS.files" :widths="{}" :sort="{ key: 'name', desc: false }" context="files" :menu-for="() => []"
          @pick="pick" />
      </div>
    </section>
  </div>
</template>

<style scoped>
.narrow { max-width: 860px; }
.box { padding: 16px 18px; }
.row { display: flex; align-items: center; justify-content: space-between; gap: 12px; flex-wrap: wrap; }
.mt { margin-top: 14px; }
.lbl { font-size: 13.5px; display: inline-flex; align-items: center; gap: 4px; }
.swatches { display: flex; align-items: center; gap: 10px; }
.sw { width: 26px; height: 26px; border-radius: 50%; border: 0; background: var(--c); color: #fff; display: inline-flex; align-items: center; justify-content: center; box-shadow: 0 0 0 1px rgba(0, 0, 0, .08) inset; padding: 0; }
.sw.on { box-shadow: 0 0 0 2px var(--surface), 0 0 0 4px var(--c, var(--accent)); }
.sw.sys { background: conic-gradient(#2F9E57, #2F6FDE, #6A55D8, #D9603A, #2F9E57); }
.swname { font-size: 12.5px; color: var(--fg-2); min-width: 64px; }
.sizer { display: inline-flex; align-items: center; gap: 8px; color: var(--fg-3); }
.sizer input { width: 180px; accent-color: var(--accent); }
.num { font-size: 12.5px; color: var(--fg-2); min-width: 32px; text-align: right; font-variant-numeric: tabular-nums; }
.preview { padding: 12px; overflow: auto; background: var(--surface); }
</style>
