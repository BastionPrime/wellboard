<script setup lang="ts">
import { objects, type Action } from './model'
import { useDraft } from '../../stores/draft'
import { t } from './i18n'
import { tr } from '../../i18n'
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
    delete a.targets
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
    v-if="!a.targets && objects(d.profile, a.kind)"
    v-model="a.target_id"
    :aria-label="a.kind"
  >
    <option
      v-for="s in objects(d.profile, a.kind)"
      :key="s.id"
      :disabled="s.disabled || s.missing"
      :value="s.id"
    >
      {{ s.name }} · {{ s.id }} {{ s.missing ? tr('Нет в подписке', 'Missing from subscription') : '' }}
    </option>
  </select>
  <template v-if="a.kind === 'FALLBACK'">
    <template v-for="(_,i) in a.targets" :key="i">
      <select v-if="a.targets" v-model="a.targets[i]" :aria-label="t('failure')+' '+(i+1)">
        <option v-for="s in objects(d.profile,'FALLBACK')" :key="s.id" :value="s.id" :disabled="s.disabled || s.missing">{{s.name}} · {{s.id}} {{ s.missing ? tr('Нет в подписке', 'Missing from subscription') : '' }}</option>
      </select>
      <button v-if="a.targets && i" @click="a.targets.splice(i-1,0,...a.targets.splice(i,1))">↑</button>
      <button v-if="a.targets && a.targets.length>1" @click="a.targets.splice(i,1)">×</button>
    </template>
    <button @click="a.targets=[...(a.targets ?? [a.target_id ?? '']),'']; delete a.target_id">+ {{t('failure')}}</button>
  </template>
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
