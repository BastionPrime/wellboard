<script setup lang="ts">
import {
  defineAsyncComponent,
  ref,
  inject,
  onMounted,
  onUnmounted,
  watch,
} from 'vue'
import Changes from '../../views/admin/Changes.vue'
import { useManager, type Profile as ManagerProfile } from '../../stores/manager'
import { tr } from '../../i18n'
import { exportProfile, importProfile, type FlatProfile } from './model'
import { routeLocationKey } from 'vue-router'
import { useEditor } from '../../stores/editor'
import { useDraft } from '../../stores/draft'
import { managerKey, fault, useTransaction, remaining } from '../changes/manager'
import { t } from './i18n'
const transaction=useTransaction(), clock=ref(Date.now())
let timer:number
const pages = {
  routes: defineAsyncComponent(() => import('./RoutesView.vue')),
  services: defineAsyncComponent(() => import('../catalog/ServicesView.vue')),
  lists: defineAsyncComponent(() => import('../catalog/ListsView.vue')),
  geo: defineAsyncComponent(() => import('../geo/GeoView.vue')),
  changes: defineAsyncComponent(() => import('../changes/ChangesView.vue')),
}
const props = defineProps<{
  page?: keyof typeof pages
  profile?: FlatProfile
}>()
const current = ref<keyof typeof pages>(props.page ?? 'routes'),
  api = inject(managerKey, null),
  d = useDraft(),
  error = ref(''),
  loading = ref(false)
watch(
  () => props.page,
  (v) => {
    if (v) current.value = v
  },
)
const route = inject(routeLocationKey, null),
  editor = useEditor()
watch(
  () => route?.fullPath,
  () => {
    const name = String(route?.name)
    if (name.startsWith('routes/')) {
      current.value = 'routes'
      editor.graph = name === 'routes/graph'
      if (typeof route?.params.id === 'string' && route.params.id) {
        editor.selected = route.params.id
        if (!editor.open.includes(editor.selected))
          editor.open.push(editor.selected)
      }
    } else if (Object.prototype.hasOwnProperty.call(pages, name))
      current.value = name as keyof typeof pages
  },
  { immediate: true },
)
const manager = useManager()
watch(() => manager.profile, profile => {
  if (!profile || api || props.profile || d.dirty) return
  try { d.load(importProfile(profile as unknown as FlatProfile)) } catch (e) { error.value = fault(e) }
})
async function saveDraft() {
  error.value = ''
  try {
    const base = manager.profile
    if (!base || base.id !== d.base.id || base.revision !== d.base.revision) throw Error('conflict')
    const profile = exportProfile(d.profile)
    const version = d.version
    await manager.save(profile as unknown as ManagerProfile)
    if (version === d.version && manager.draft) {
      d.load(importProfile(manager.draft as unknown as FlatProfile))
    }
  } catch (e) {
    error.value = fault(e)
  }
}
function leave(ev: BeforeUnloadEvent) {
  if (d.dirty) {
    ev.preventDefault()
    ev.returnValue = ''
  }
}
onMounted(async () => {
  window.addEventListener('beforeunload', leave)
  timer=window.setInterval(()=>clock.value=Date.now(),1000)
  if (d.dirty) return
  if (!api) {
    const profile = props.profile ?? manager.profile as unknown as FlatProfile
    if (profile) {
      try { d.load(importProfile(profile)) } catch (e) { error.value = fault(e) }
    }
    return
  }
  loading.value = true
  try {
    const p = await api.read()
    if (!d.dirty) d.load(p)
  } catch (e) {
    error.value = fault(e)
  } finally {
    loading.value = false
  }
})
onUnmounted(() => { clearInterval(timer);window.removeEventListener('beforeunload', leave) })
</script>
<template>
  <div>
    <aside v-if="transaction?.state==='WAITING_CONFIRMATION' && current!=='changes'" class="wb8" style="position:sticky;top:0;z-index:5" role="status">
      {{t('wait')}} · {{remaining(transaction,clock)}} s <button @click="current='changes'">{{t('changes')}}</button>
    </aside>
    <nav class="wb8">
      <div class="bar">
        <button
          v-for="(_, key) in pages"
          :key="key"
          :aria-pressed="current === key"
          @click="current = key"
        >
          {{ key === 'geo' ? 'GeoIP' : t(key) }}
        </button>
      </div>
      <small v-if="(!api && !manager.profile) || error" role="alert"
        >{{ t('offline') }} {{ error }}</small
      >
    </nav>
    <template v-if="!api && !props.profile && current === 'changes'">
      <button v-if="manager.can('config.save') && d.dirty" :disabled="manager.busy || !!d.issues.length" @click="saveDraft">
        {{ tr('Сохранить черновик', 'Save draft') }}
      </button>
      <Changes v-if="!d.dirty && route?.name === 'changes'" />
      <RouterLink v-else-if="!d.dirty" to="/changes">{{ t('changes') }}</RouterLink>
    </template>
    <KeepAlive v-if="!loading && (api || props.profile || current !== 'changes')"
      ><component :is="pages[current]" @changes="current = 'changes'"
    /></KeepAlive>
  </div>
</template>
