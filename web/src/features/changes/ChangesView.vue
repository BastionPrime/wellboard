<script setup lang="ts">
import { computed, ref, inject, onMounted, onUnmounted, watch } from 'vue'
import { useDraft } from '../../stores/draft'
import {
  compare, fault,
  managerKey,
  rebase,
  remaining,
  type Report,
  useTransaction,
} from './manager'
import { copy, shadows } from '../routes/model'
import { t } from '../routes/i18n'
const d = useDraft(),
  api = inject(managerKey, null),
  report = ref<Report>(),
  status = useTransaction(),
  busy = ref(false),
  error = ref(''),
  now = ref(Date.now()),
  scope = ref<'new' | 'terminate'>('new')
const pending = computed(
  () =>
    !!status.value &&
    !['DRAFT', 'COMMITTED', 'ROLLED_BACK', 'FAILED', 'CANCELLED'].includes(
      status.value.state,
    ),
)
const diff = computed(() => compare(d.base, d.profile)),
  left = computed(() => remaining(status.value, now.value))
const merge = computed(
  () =>
    report.value?.current && rebase(d.base, d.profile, report.value.current),
)
let timer: number,
  checked = '',
  submitted = ''
watch(
  () => d.version,
  () => {
    if (!report.value?.current) report.value = undefined
    scope.value = 'new'
  },
)
async function run(op: () => Promise<void>) {
  if (!api || busy.value) return
  busy.value = true
  error.value = ''
  try {
    await op()
  } catch (e) {
    error.value = fault(e)
  } finally {
    busy.value = false
  }
}
async function refresh() {
  const s = await api!.status()
  status.value = s
  if (
    s.state === 'COMMITTED' && s.profile_id === d.base.id && s.base_revision === d.base.revision &&
    submitted &&
    submitted === JSON.stringify(d.profile)
  ) {
    const fresh = await api!.read()
    if (
      fresh.revision === s.revision &&
      submitted === JSON.stringify(d.profile)
    ) {
      d.load(fresh)
      submitted = ''
    }
  }
}
function validate() {
  run(async () => {
    report.value = undefined
    checked = JSON.stringify(d.profile)
    const result = await api!.validate(copy(d.profile))
    if (checked === JSON.stringify(d.profile)) report.value = result
  })
}
function apply() {
  const v = report.value
  if (
    !v?.token ||
    v.current ||
    !v.allowed ||
    !v.rollback ||
    v.errors.length ||
    pending.value ||
    d.issues.length ||
    checked !== JSON.stringify(d.profile)
  )
    return
  run(async () => {
    if (!confirm(`${t('apply')} · r${d.base.revision} · ${t(scope.value)}?`)) return
    submitted = checked
    report.value = undefined
    status.value = {
      state: 'UNKNOWN',
      id: '',
      base_revision: d.base.revision,
      revision: 0,
      profile_id: d.base.id,
    }
    status.value = await api!.apply(v.token, scope.value)
    await refresh()
  })
}
function decide(ok: boolean) {
  const s = status.value
  if (!s?.id || s.state !== 'WAITING_CONFIRMATION' || (ok && !remaining(s)))
    return
  run(async () => {
    status.value = await (ok ? api!.confirm(s.id) : api!.abort(s.id))
    await refresh()
  })
}
function resolve(discard: boolean) {
  const p = report.value?.current,
    m = merge.value
  if (!p || !m || (!discard && m.conflicts.length)) return
  if (discard && !confirm(t('discard') + '?')) return
  d.load(p)
  if (!discard) d.profile = m.merged
  report.value = undefined
}
onMounted(() => {
  if (!api) return
  run(refresh)
  timer = window.setInterval(() => {
    now.value = Date.now()
    if (pending.value) run(refresh)
  }, 1000)
})
onUnmounted(() => clearInterval(timer))
</script>
<template>
  <section class="wb8">
    <h2>{{ t('changes') }} · r{{ d.base.revision }} · {{ diff.length }}</h2>
    <p v-if="!api" class="warn">{{ t('offline') }}</p>
    <p role="alert" v-if="error">{{ error }}</p>
    <details v-for="change in diff" :key="change.key">
      <summary>
        {{ !change.before ? '+' : !change.after ? '−' : '↔' }} {{ change.key }}
      </summary>
      <div class="split">
        <pre>{{ change.before }}</pre>
        <pre>{{ change.after }}</pre>
      </div>
    </details>
    <p v-for="i in d.issues" :key="i" role="alert">
      {{ t('invalid') }} · {{ i }}
    </p>
    <p v-for="[id, earlier] in shadows(d.profile)" :key="id" class="warn">
      {{ id }} · {{ t('shadow') }} {{ earlier }}
    </p>
    <div class="bar">
      <button @click="d.undo" :disabled="!d.history.length || busy || pending">
        {{ t('undo') }}</button
      ><button :disabled="!api || busy" @click="run(refresh)">
        {{ t('status') }}</button
      >{{ status?.state
      }}<button
        :disabled="
          !api || !status || busy || pending || !d.dirty || !!d.issues.length
        "
        @click="validate"
      >
        {{ t('check') }}
      </button>
    </div>
    <article v-if="report">
      <p v-for="msg in report.errors" :key="msg" role="alert">{{ msg }}</p>
      <p class="warn" v-for="msg in report.warnings" :key="msg">{{ msg }}</p>
      <template v-if="report.current && merge"
        ><h3>
          {{ t('conflict') }} r{{ d.base.revision }} → r{{
            report.current.revision
          }}
        </h3>
        <details>
          <summary>{{ t('compare') }}</summary>
          <pre>{{ compare(d.base, report.current) }}</pre>
        </details>
        <p>{{ merge.conflicts.join(', ') }}</p>
        <button :disabled="!!merge.conflicts.length" @click="resolve(false)">
          {{ t('rebase') }}</button
        ><button @click="resolve(true)">{{ t('discard') }}</button></template
      >
      <div v-else-if="!report.errors.length" class="bar">
        <label
          ><input type="radio" v-model="scope" value="new" />{{
            t('new')
          }}</label
        ><label
          ><input type="radio" v-model="scope" value="terminate" />{{
            t('terminate')
          }}
          · {{ report.affected ?? '—' }}</label
        ><button
          :disabled="
            busy ||
            pending ||
            !report.allowed ||
            !report.rollback ||
            !report.token
          "
          @click="apply"
        >
          {{ t('apply') }}</button
        ><small v-if="!report.allowed || !report.rollback">{{
          t('unsafe')
        }}</small>
      </div>
      <button @click="report = undefined">{{ t('cancel') }}</button>
    </article>
    <footer v-if="status?.state === 'WAITING_CONFIRMATION'" class="bar">
      {{ t('wait') }} · {{ status.id }} · {{ left }} s<button
        :disabled="!left || busy"
        @click="decide(true)"
      >
        {{ t('confirm') }}</button
      ><button :disabled="busy" @click="decide(false)">
        {{ t('rollback') }}
      </button>
    </footer>
  </section>
</template>
