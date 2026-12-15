<script setup lang="ts">
import { computed, defineAsyncComponent, inject, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useEditor } from '../../stores/editor'
import type { Profile } from '../../stores/manager'
import { managerKey } from '../changes/manager'
import { t } from './i18n'
const pages = {
  routes: defineAsyncComponent(() => import('./RoutesView.vue')),
  services: defineAsyncComponent(() => import('../catalog/ServicesView.vue')),
  lists: defineAsyncComponent(() => import('../catalog/ListsView.vue')),
  geo: defineAsyncComponent(() => import('../geo/GeoView.vue')),
  changes: defineAsyncComponent(() => import('../changes/ChangesView.vue')),
}
defineProps<{ profile: Profile | null }>()
const route = useRoute(), router = useRouter(), editor = useEditor(), m = inject(managerKey)!
const current = computed(() => String(route.name).startsWith('routes/') ? 'routes' : route.name as keyof typeof pages)
watch(() => route.fullPath, () => {
  if (current.value !== 'routes') return
  editor.graph = route.name === 'routes/graph'
  editor.selected = String(route.params.id || '')
  if (editor.selected && !editor.open.includes(editor.selected)) editor.open.push(editor.selected)
}, { immediate: true })
function go(key: keyof typeof pages) {
  if (key === 'routes') router.push({ name: editor.graph ? 'routes/graph' : 'routes/table', params: { id: editor.selected } })
  else router.push({ name: key })
}
</script>
<template>
  <div v-if="profile">
    <nav class="wb8">
      <div class="bar">
        <span>r{{ profile.revision }}</span>
        <button v-for="(_, key) in pages" :key="key" :aria-pressed="current === key" @click="go(key)">
          {{ key === 'geo' ? 'GeoIP' : t(key) }}
        </button>
      </div>
    </nav>
    <div :inert="current !== 'changes' && (m.busy || m.reloadProfile || (!!m.tx && !['PREPARED','DRAFT','COMMITTED','ROLLED_BACK'].includes(m.tx.state)))">
      <KeepAlive><component :is="pages[current]" @changes="go('changes')" /></KeepAlive>
    </div>
  </div>
  <p v-else role="status">{{ m.issue || '…' }}</p>
</template>
