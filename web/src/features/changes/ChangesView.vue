<script setup lang="ts">
import { computed, inject, ref } from 'vue'
import { useDraft } from '../../stores/draft'
import { compare, fault, managerKey, rebase } from './manager'
import { exportProfile, importProfile, shadows } from '../routes/model'
import { t } from '../routes/i18n'
const d = useDraft(), m = inject(managerKey)!, error = ref('')
const diff = computed(() => compare(d.base, d.profile))
const pending = computed(() => m.busy || m.reloadProfile || !!m.issue || !!m.txError || !m.tx ||
  !['DRAFT','PREPARED','COMMITTED','ROLLED_BACK'].includes(m.tx.state))
const conflict = computed(() => m.profile && (m.profile.id !== d.profile.id || m.profile.revision !== d.profile.revision)
  ? rebase(d.base, d.profile, importProfile(m.profile)) : null)
const prepared = computed(() => m.tx?.state === 'PREPARED' && m.draft && m.tx.revision === m.draft.revision &&
  m.tx.profile_id === m.draft.id && !d.edited && !conflict.value)
function resolve(discard: boolean) {
  const result = conflict.value
  if (!result || (discard ? !confirm(t('discard')) : result.conflicts.length)) return
  d.sync(m.active, m.draft, true)
  if (!discard) d.profile = result.merged
  error.value = ''
}
function download() {
  try {
    const data = exportProfile(d.profile)
    const link = document.createElement('a')
    link.href = URL.createObjectURL(new Blob([JSON.stringify(data)], { type: 'application/json' }))
    link.download = `routes-r${data.revision}.json`
    link.click()
    setTimeout(() => URL.revokeObjectURL(link.href), 1000)
    error.value = data.extra ? t('unsupported') : ''
  } catch (e) { error.value = fault(e) }
}
async function save() {
  if (pending.value || !m.profile || !d.edited || conflict.value) return
  error.value = ''
  try {
    const snapshot = JSON.stringify(d.profile)
    await m.save(d.candidate(m.profile))
    if (snapshot === JSON.stringify(d.profile)) d.sync(m.active, m.draft, true)
  } catch (e) { error.value = fault(e) }
}
async function apply() {
  if (pending.value || !prepared.value || !confirm(`${t('apply')} · r${m.draft?.revision}?`)) return
  error.value = ''
  try { await m.changeNetwork('apply') } catch (e) { error.value = fault(e) }
}
</script>
<template>
  <section class="wb8">
    <h2>{{ t('changes') }} · r{{ d.base.revision }} · {{ diff.length }}</h2>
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
    <div v-if="conflict">
      {{ t('conflict') }} → r{{ m.profile?.revision }} · {{ conflict.conflicts.join(', ') }}
      <button @click="resolve(true)">{{ t('discard') }}</button>
      <button :disabled="!!conflict.conflicts.length" @click="resolve(false)">{{ t('rebase') }}</button>
    </div>
    <div class="bar">
      <button @click="download">{{ t('export') }}</button>
      <button @click="d.undo" :disabled="!d.history.length || pending">{{ t('undo') }}</button>
      <button @click="m.syncTransaction()" :disabled="m.busy">{{ t('status') }}</button>
      {{ m.tx?.state }}
      <button v-if="m.can('config.validate') && m.can('config.save') && m.can('config.transaction')"
        :disabled="pending || !d.edited || !!conflict || !!d.issues.length" @click="save">
        {{ t('check') }} → {{ t('save') }}
      </button>
      <button v-if="m.can('config.apply') && m.can('tasks.get')"
        :disabled="pending || !prepared || !!d.issues.length" @click="apply">{{ t('apply') }}</button>
    </div>
  </section>
</template>
