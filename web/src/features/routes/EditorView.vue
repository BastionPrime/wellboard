<script setup lang="ts">
import {
  defineAsyncComponent,
  ref,
  inject,
  onMounted,
  onUnmounted,
  watch,
} from 'vue'
import { importProfile, type FlatProfile } from './model'
import { routeLocationKey } from 'vue-router'
import { useEditor } from '../../stores/editor'
import { useDraft } from '../../stores/draft'
import { managerKey } from '../changes/manager'
import { t } from './i18n'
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
function leave(ev: BeforeUnloadEvent) {
  if (d.dirty) {
    ev.preventDefault()
    ev.returnValue = ''
  }
}
onMounted(async () => {
  window.addEventListener('beforeunload', leave)
  if (d.dirty) return
  if (!api) {
    if (props.profile) d.load(importProfile(props.profile))
    return
  }
  loading.value = true
  try {
    const p = await api.read()
    if (!d.dirty) d.load(p)
  } catch (e) {
    error.value = String(e)
  } finally {
    loading.value = false
  }
})
onUnmounted(() => window.removeEventListener('beforeunload', leave))
</script>
<template>
  <div>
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
      <small v-if="!api || error" role="alert"
        >{{ t('offline') }} {{ error }}</small
      >
    </nav>
    <KeepAlive v-if="!loading"
      ><component :is="pages[current]" @changes="current = 'changes'"
    /></KeepAlive>
  </div>
</template>
