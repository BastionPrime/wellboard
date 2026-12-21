import { createApp } from 'vue'
import { createPinia } from 'pinia'
import '@fontsource-variable/golos-text'
import './layouts/board.css'
import { setLocale, setLocaleRoot } from './i18n'
import App from './App.vue'
import { createBoardRouter } from './router'
import { useManager } from './stores/manager'

let release: (() => void) | undefined

export function mount(root: HTMLElement) {
  release?.()
  const pinia = createPinia()
  const app = createApp(App)
  const router = createBoardRouter()
  setLocaleRoot(root)
  setLocale(localStorage.getItem('wb.lang') === 'en' ? 'en' : 'ru')
  root.dataset.theme = localStorage.getItem('wb.theme') || 'system'
  root.classList.add('wellboard-root')
  app.provide('wellboardRoot', root)
  app.use(pinia).use(router).mount(root)
  const dispose = () => {
    if (release !== dispose) return
    release = undefined
    app.unmount()
    useManager(pinia).clear()
    router.options.history.destroy()
    setLocaleRoot(null)
  }
  release = dispose
  return dispose
}
