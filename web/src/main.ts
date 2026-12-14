import { createApp } from 'vue'
import { createPinia } from 'pinia'
import '@fontsource-variable/golos-text'
import './layouts/board.css'
import { setLocale } from './i18n'
import App from './App.vue'
import { router } from './router'
setLocale(localStorage.getItem('wb.lang') === 'en' ? 'en' : 'ru')
document.documentElement.dataset.theme =
  localStorage.getItem('wb.theme') || 'system'
createApp(App).use(createPinia()).use(router).mount('#app')
