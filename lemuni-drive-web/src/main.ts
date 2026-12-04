import { createApp } from 'vue'
import { createPinia } from 'pinia'
import App from './App.vue'
import { router } from './router'
import { i18n } from './i18n'
import { initTheme } from './lib/theme'
import { initPrefs } from './lib/prefs'
import './styles/tokens.css'
import './styles/base.css'
import './styles/app.css'

initTheme()
initPrefs()
document.documentElement.lang = i18n.global.locale.value
createApp(App).use(createPinia()).use(i18n).use(router).mount('#app')
