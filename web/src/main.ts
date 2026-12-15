import { createApp } from 'vue'
import { createPinia } from 'pinia'
import { managerKey } from './features/changes/manager'
import { useManager } from './stores/manager'
import './layouts/board.css'
import { setLocale } from './i18n'
import App from './App.vue'
import { router } from './router'
setLocale(localStorage.getItem('wb.lang') === 'en' ? 'en' : 'ru')
document.documentElement.dataset.theme =
  localStorage.getItem('wb.theme') || 'system'
const app = createApp(App).use(createPinia())
app.provide(managerKey, useManager())
app.use(router).mount('#app')
