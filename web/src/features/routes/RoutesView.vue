<script setup lang="ts">
import { computed, defineAsyncComponent, ref, nextTick } from 'vue'
import { useDraft } from '../../stores/draft'
import { useEditor } from '../../stores/editor'
import {
  rule,
  node,
  nodes,
  copy,
  uid,
  move,
  ordered, stageOf,
  shadows,
  text,
  routed,
  type Rule,
} from './model'
import Condition from './Condition.vue'
import Target from './Target.vue'
import ActionChoices from './ActionChoices.vue'
import { t } from './i18n'
const Graph = defineAsyncComponent(() => import('../graph/GraphView.vue'))
const d = useDraft(),
  e = useEditor(),
  problem = ref(false),
  inspector = ref<HTMLElement>()
const shadow = computed(() => shadows(d.profile))
const rows = computed(() => {
  const q = e.query.trim().toLowerCase()
  const ids = [
    ...d.profile.services,
    ...d.profile.servers,
    ...d.profile.devices,
  ]
    .filter((o) => o.name.toLowerCase().includes(q))
    .map((o) => o.id)
  return ordered(d.profile.rules).filter((x) => {
    if(!q && !problem.value && !e.action) return true
    const {original,...searchable}=x
    const str = JSON.stringify(searchable).toLowerCase()
    return (
      (!problem.value ||
        shadow.value.has(x.id) ||
        d.issues.some((i) => i.startsWith(x.id))) &&
      (!e.action || x.action.kind === e.action) &&
      (str.includes(q) || ids.some((id) => str.includes(id)))
    )
  })
})
const r = computed(() => d.profile.rules.find((x) => x.id === e.selected))
function select(id: string) {
  e.selected = id
  if (!e.open.includes(id)) e.open.push(id)
  nextTick(() => {
    if (window.innerWidth <= 980) inspector.value?.scrollIntoView()
  })
}
function add(source?: Rule) {
  const x = source
    ? copy(source)
    : rule(Math.max(0, ...d.profile.rules.map((x) => x.priority)) + 10)
  if (source) {
    x.id = uid()
    x.name += ' +'
    ;[x.condition, ...x.loose].flatMap(nodes).forEach((n) => (n.id = uid()))
  }
  e.action = e.query = ''
  problem.value = false
  d.profile.rules.push(x)
  select(x.id)
}
function reposition(x: Rule) {
  const pos = prompt(t('move'), String(ordered(d.profile.rules).filter(y=>stageOf(y)===stageOf(x)).indexOf(x)+1))
  if (pos) move(d.profile, x, +pos)
}
function stage(x: Rule) {
  if (confirm(t('stage'))) x.exception = !x.exception
}
function batch(op: string, ids = e.checked) {
  const list = d.profile.rules.filter((x) => ids.includes(x.id))
  const withoutFailure = (x: Rule) => x.action_choices === undefined && !routed(x.action)
  if (op === 'BLOCK' && list.some(withoutFailure)) {
    alert(
      t('inactive') +
        ': ' +
        list
          .filter(withoutFailure)
          .map((x) => x.name)
          .join(', '),
    )
    return
  }
  if (!confirm(`${t(op)} · ${list.length}?`)) return
  if (op === 'remove')
    d.profile.rules = d.profile.rules.filter((x) => !ids.includes(x.id))
  else
    list.forEach((x) => {
      if (op === 'BLOCK') x.failure = { kind: 'BLOCK' }
      else x.enabled = op === 'ON'
    })
  e.checked = []
}
function key(ev: KeyboardEvent) {
  if (
    (ev.ctrlKey || ev.metaKey) &&
    ev.key.toLowerCase() === 'z' &&
    !(ev.target as HTMLElement).matches('input,textarea,select')
  ) {
    ev.preventDefault()
    d.undo()
  }
}
</script>
<template>
  <section class="wb8" @keydown="key">
    <header class="bar">
      <h2>{{ t('routes') }} · r{{ d.base.revision }}</h2>
      <button
        v-for="mode in ['table', 'graph']"
        :key="mode"
        :aria-pressed="e.graph === (mode === 'graph')"
        @click="e.graph = mode === 'graph'"
      >
        {{ t(mode) }}
      </button>
    </header>
    <div class="bar">
      <input
        type="search"
        v-model="e.query"
        :placeholder="t('search')"
      /><select v-model="e.action" :aria-label="t('then')">
        <option value="">{{ t('all') }}</option>
        <option
          v-for="a in new Set(
            d.profile.rules.map((x) => x.action.kind).filter(Boolean),
          )"
          :key="a"
        >
          {{ a }}
        </option>
      </select>
      <button :aria-pressed="problem" @click="problem = !problem">
        {{ t('issues') }} · {{ d.issues.length + shadow.size }}
      </button>
      <button :disabled="!d.history.length" @click="d.undo">
        ↶ {{ t('undo') }}</button
      ><button class="primary" @click="add()">+ {{ t('rule') }}</button>
    </div>
    <small>1–3 · {{ t('protected') }}</small>
    <div :class="{ split: r }">
      <div>
        <div v-if="!e.graph" class="bar">
          <button
            @click="e.checked = e.checked.length ? [] : rows.map((x) => x.id)"
          >
            {{ e.checked.length || t('select') }}</button
          ><template v-if="e.checked.length"
            ><button
              v-for="op in ['ON', 'OFF', 'BLOCK', 'remove']"
              :key="op"
              @click="batch(op)"
            >
              {{ t(op) }}
            </button></template
          >
        </div>
        <KeepAlive
          ><Graph v-if="e.graph" :rows="rows" @select="select"
        /></KeepAlive>
        <div v-if="!e.graph" class="scroll">
          <table>
            <thead>
              <tr>
                <th
                  v-for="k in [
                    'enabled',
                    'priority',
                    'name',
                    'if',
                    'then',
                    'failure',
                    'issues',
                  ]"
                  :key="k"
                >
                  {{ t(k) }}
                </th>
              </tr>
            </thead>
            <tbody>
              <tr
                v-for="x in rows"
                :key="x.id"
                :class="{ active: x.id === e.selected }"
              >
                <td>
                  <input
                    type="checkbox"
                    v-model="e.checked"
                    :value="x.id"
                    :aria-label="x.id"
                  /><input
                    type="checkbox"
                    v-model="x.enabled"
                    :aria-label="t('enabled')"
                  />
                </td>
                <td>{{ stageOf(x) }} · #{{ x.priority }}</td>
                <td>
                  <button @click="select(x.id)">
                    {{ x.name || t('empty') }}</button
                  ><small>{{ x.id }}</small>
                </td>
                <td>
                  <details>
                    <summary>
                      {{ t(x.condition.kind) }} ·
                      {{ nodes(x.condition).length }}
                    </summary>
                    {{ text(x.condition) }}
                  </details>
                </td>
                <td>
                  {{ x.action.kind || t('empty') }} {{ x.action.target_id }}
                </td>
                <td :data-label="t('failure')">
                  {{
                    (routed(x.action) || x.action_choices !== undefined)
                      ? [
                          x.failure.kind,
                          x.failure.targets?.join(' → ') ?? x.failure.target_id,
                          x.failure.final,
                        ].join(' ')
                      : '—'
                  }}
                </td>
                <td>
                  <button
                    v-if="shadow.has(x.id)"
                    @click="select(shadow.get(x.id)!)"
                  >
                    {{ t('shadow') }} {{ shadow.get(x.id) }}</button
                  ><span
                    class="warn"
                    v-if="d.issues.some((i) => i.startsWith(x.id))"
                    >{{ t('invalid') }}</span
                  >
                </td>
              </tr>
            </tbody>
          </table>
        </div>
        <div class="bar">
          <b>6 · DEFAULT</b
          ><Target
            :a="d.profile.default_action"
            :choices="[
              'BLOCK',
              'DIRECT',
              'SERVER',
              'GROUP',
              'GEO_AUTO',
              'MESH',
            ]"
          />
          <template v-if="routed(d.profile.default_action)">
            <Target v-if="d.profile.default_failover" :a="d.profile.default_failover" failure="DEFAULT" />
            <button v-else @click="d.profile.default_failover={kind:'BLOCK'}">+ {{t('failure')}} · BLOCK</button>
          </template>
        </div>
      </div>
      <article v-if="r" ref="inspector" :key="r.id">
        <div class="bar">
          <b>{{ r.id }}</b
          ><button @click="e.selected = ''">{{ t('close') }}</button>
        </div>
        <div class="bar">
          <label
            ><input v-model="r.enabled" type="checkbox" />{{
              t('enabled')
            }}</label
          ><input v-model="r.name" :placeholder="t('name')" /><label
            >#
            <input
              type="number"
              min="0"
              v-model.number="r.priority"
              :aria-label="t('priority')" /></label
          ><button :aria-pressed="r.exception" @click="stage(r)">
            {{ t('exception') }}
          </button>
        </div>
        <b>{{ t('if') }}</b><Condition :n="r.condition" /><button
          @click="
            r.condition = node('AND', '', [
              r.condition,
              node('NOT', '', [node()]),
            ])
          "
        >
          + {{ t('exclude') }}
        </button>
        <div v-for="(n, i) in r.loose" :key="n.id" class="warn">
          {{ t('empty')
          }}<Condition :n="n"
            ><button @click="r.loose.splice(i, 1)">×</button></Condition
          >
        </div>
        <p>{{ text(r.condition) }}</p>
        <ActionChoices v-if="r.action_choices !== undefined" :rule="r" />
        <template v-else>
          <div class="bar">
            <b>{{ t('then') }}</b
            ><Target :a="r.action" />
          </div>
          <small v-if="r.action.kind === 'BYPASS'">{{ t('bypass') }}</small>
          <div v-if="routed(r.action)" class="bar">
            {{ t('failure')
            }}<Target :a="r.failure" :failure="r.name || r.id" />
          </div>
          <small v-else>{{ t('inactive') }}</small>
        </template>
        <div class="bar">
          <button @click="add(r)">{{ t('copy') }}</button
          ><button @click="reposition(r)">{{ t('move') }}</button
          ><button @click="batch('remove', [r.id])">{{ t('remove') }}</button>
        </div>
      </article>
    </div>
    <footer v-if="d.dirty">
      {{ t('changes') }} · {{ t('issues') }}: {{ d.issues.length }}
      <button @click="$emit('changes')">{{ t('compare') }}</button>
    </footer>
  </section>
</template>
