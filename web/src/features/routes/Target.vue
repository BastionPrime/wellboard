<script setup lang="ts">
import { objects, type Action } from './model'
import { useDraft } from '../../stores/draft'
import { t } from './i18n'
const props = defineProps<{
  a: Action & { final?: string }
  failure?: string
  choices?: string[]
}>()
const d = useDraft()
function choose(e: Event, final = false) {
  const el = e.target as HTMLSelectElement,
    a = props.a
  if (
    props.failure &&
    el.value === 'DIRECT' &&
    !confirm(props.failure + ' — ' + t('direct'))
  ) {
    el.value = final ? (a.final ?? '') : a.kind
    return
  }
  if (final) a.final = el.value
  else {
    a.kind = el.value
    delete a.target_id
    delete a.final
    if (a.kind === 'FALLBACK') a.final = 'BLOCK'
  }
}
</script>
<template>
  <select
    :value="a.kind"
    :aria-label="t(failure ? 'failure' : 'then')"
    @change="choose($event)"
  >
    <option value="" disabled>{{ t('empty') }}</option>
    <option
      v-for="k in choices ??
      (failure
        ? ['BLOCK', 'FALLBACK', 'DIRECT']
        : ['SERVER', 'GROUP', 'GEO_AUTO', 'MESH', 'BLOCK', 'DIRECT', 'BYPASS'])"
      :key="k"
    >
      {{ k }}
    </option>
  </select>
  <select
    v-if="objects(d.profile, a.kind)"
    v-model="a.target_id"
    :aria-label="a.kind"
  >
    <option
      v-for="s in objects(d.profile, a.kind)"
      :key="s.id"
      :disabled="s.disabled"
      :value="s.id"
    >
      {{ s.name }} · {{ s.id }}
    </option>
  </select>
  <select
    v-if="a.kind === 'FALLBACK'"
    :value="a.final"
    aria-label="Final"
    @change="choose($event, true)"
  >
    <option>BLOCK</option>
    <option>DIRECT</option>
  </select>
</template>
