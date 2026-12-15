import { defineStore } from 'pinia'
import { computed, ref, watch } from 'vue'
import type { Profile as Wire } from './manager'
import { importProfile, exportProfile, copy, empty, errors, type Profile } from '../features/routes/model'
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
  const checkpoint = ref('')
  const edited = computed(() => checkpoint.value ? JSON.stringify(profile.value) !== checkpoint.value : dirty.value)
  function sync(active: Wire | null, draft: Wire | null, force = false) {
    if (!active) {
      load(empty())
      checkpoint.value = ''
      return
    }
    if (!force && edited.value) return
    load(importProfile(active))
    if (draft) {
      const next = importProfile(draft)
      // Imported node IDs are local. Reuse unchanged trees for the diff.
      const originals = new Map(base.value.rules.map(r => [r.id, r]))
      next.rules = next.rules.map(r => {
        const old = originals.get(r.id)
        return old && JSON.stringify(old.original?.wire) === JSON.stringify(r.original?.wire) ? copy(old) : r
      })
      profile.value = next
      previous = JSON.stringify(next)
    }
    checkpoint.value = previous
  }
  function candidate(source: Wire): Wire {
    if (profile.value.id !== source.id || profile.value.revision !== source.revision) throw Error('conflict')
    return { ...source, ...exportProfile(profile.value) }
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
  return { sync, candidate, edited, base, profile, version, dirty, issues, load, undo, history, record }
})
