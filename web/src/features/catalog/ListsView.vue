<script setup lang="ts">
import { computed, ref } from 'vue'
import { useDraft } from '../../stores/draft'
import { uid, type Field, type List } from '../routes/model'
import { t } from '../routes/i18n'
import { parse, usage } from './data'
const d = useDraft(),
  id = ref(''),
  name = ref(''),
  raw = ref(''),
  kind = ref<Field>('domain'),
  input = ref<HTMLTextAreaElement>(),
  q = ref('')
const report = computed(() => parse(raw.value, kind.value)),
  used = computed(() => (id.value ? usage(d.profile, id.value) : []))
function edit(x?: List) {
  id.value = x?.id ?? ''
  name.value = x?.name ?? ''
  raw.value = x?.values.join('\n') ?? ''
  kind.value = x?.kind ?? 'domain'
}
function save() {
  const obj = {
    id: id.value || uid(),
    kind: kind.value,
    name: name.value,
    values: report.value.values,
  }
  const old = d.profile.lists.find((l) => l.id === id.value)
  if (old) Object.assign(old, obj)
  else d.profile.lists.push(obj)
  edit(obj)
}
function download(){
  const link=document.createElement('a')
  link.href=URL.createObjectURL(new Blob([raw.value],{type:'text/plain'}))
  link.download=(name.value||'list')+'.txt'
  link.click()
  setTimeout(()=>URL.revokeObjectURL(link.href),1000)
}
function focus(i: number) {
  const lines = raw.value.split('\n'),
    pos = lines.slice(0, i - 1).reduce((a, l) => a + l.length + 1, 0)
  input.value?.focus()
  input.value?.setSelectionRange(pos, pos + lines[i - 1].length)
}
async function read(e: Event) {
  const f = (e.target as HTMLInputElement).files?.[0]
  if (f) raw.value = await f.text()
}
</script>
<template>
  <section class="wb8">
    <h2>{{ t('lists') }}</h2>
    <div class="bar">
      <button @click="edit()">+ {{ t('list') }}</button
      ><button
        v-for="l in d.profile.lists"
        :key="l.id"
        :aria-pressed="id === l.id"
        @click="edit(l)"
      >
        {{ l.name }} · {{ t(l.kind) }} · {{ l.values.length }}
      </button>
    </div>
    <div class="bar">
      <input v-model.trim="name" :placeholder="t('name')" /><select
        v-model="kind"
        :aria-label="t('condition')"
      >
        <option
          v-for="k in ['domain', 'suffix', 'ip', 'cidr', 'port', 'geosite', 'geoip']"
          :key="k"
          :value="k"
        >
          {{ t(k) }}
        </option></select
      ><input type="file" @change="read" />
    </div>
    <textarea
      v-model="raw"
      ref="input"
      rows="9"
      style="width: 100%"
      :placeholder="t('import')"
    />
    <div class="bar">
      {{ t('accepted') }}: {{ report.values.length }} · {{ t('dup') }}:
      {{ report.dup.length }} · {{ t('bad') }}: {{ report.bad.length
      }}<button v-for="i in report.bad.slice(0, 40)" :key="i" @click="focus(i)">
        #{{ i }}
      </button>
    </div>
    <input v-model="q" :placeholder="t('search')" />
    <div v-if="q" class="bar">
      <template v-for="(line, i) in raw.split('\n')" :key="i"
        ><button v-if="line.includes(q)" @click="focus(i + 1)">
          {{ i + 1 }} · {{ line }}
        </button></template
      >
    </div>
    <div class="bar">
      <button
        :disabled="!report.dup.length || !!report.bad.length"
        @click="raw = report.values.join('\n')"
      >
        {{ t('unique') }}</button
      ><button
        :disabled="
          !name ||
          !report.values.length ||
          !!report.bad.length ||
          !!report.dup.length
        "
        @click="save"
      >
        {{ t('save') }}</button
      ><button
        :disabled="!id || !!used.length"
        @click="
          d.profile.lists = d.profile.lists.filter((l) => l.id !== id);
          edit()
        "
      >
        {{ t('remove') }}
      </button>
    </div>
    <button :disabled="!id" @click="id=''; name+=' +'">{{t('copy')}}</button>
    <button :disabled="!raw" @click="download">{{t('export')}}</button>
    {{ t('use') }}: {{ used.join(', ') || '—' }}
  </section>
</template>
