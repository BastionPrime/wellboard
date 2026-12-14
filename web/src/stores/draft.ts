import { defineStore } from 'pinia'
import { computed, ref, watch } from 'vue'
import { copy, empty, errors, type Profile } from '../features/routes/model'
export const useDraft = defineStore('route-draft', () => {
  const base = ref(empty()),
    profile = ref(empty()),
    version = ref(0),
    history = ref<string[]>([])
  let previous = JSON.stringify(profile.value)
  function record() {
    const next = JSON.stringify(profile.value)
    if (previous === next) return
    history.value = [...history.value.slice(-49), previous]
    previous = next
    version.value++
  }
  watch(profile, record, { deep: true })
  function load(p: Profile) {
    base.value = copy(p)
    profile.value = copy(p)
    history.value = []
    previous = JSON.stringify(p)
    version.value++
  }
  function undo() {
    record()
    const prev = history.value.pop()
    if (!prev) return
    previous = prev
    profile.value = JSON.parse(prev)
    version.value++
  }
  const dirty = computed(
    () => JSON.stringify(profile.value) !== JSON.stringify(base.value),
  )
  const issues = computed(() => errors(profile.value))
  return { base, profile, version, dirty, issues, load, undo, history, record }
})
