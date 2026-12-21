<script setup lang="ts">
import { ref } from 'vue'
import { useRoute } from 'vue-router'
import Preferences from '../../components/Preferences.vue'
import Sheet from '../../components/Sheet.vue'
import { useManager, problem, type Profile } from '../../stores/manager'
import { tr } from '../../i18n'
import { canRunDiagnostics } from '../monitor/diagnostics'
const m = useManager(),
  route = useRoute(),
  report = ref<Profile>(),
  busy = ref(false),
  message = ref('')
async function exportFile() {
  busy.value = true
  message.value = ''
  try {
    const p = await m.task('backup.export')
    const link = document.createElement('a')
    link.href = URL.createObjectURL(
      new Blob([JSON.stringify(p)], { type: 'application/json' }),
    )
    link.download = 'wellboard-' + p.revision + '.json'
    link.click()
    setTimeout(() => URL.revokeObjectURL(link.href), 1000)
  } catch (e) {
    message.value = problem(e)
  } finally {
    busy.value = false
  }
}
async function preview(event: Event) {
  const input = event.target as HTMLInputElement,
    file = input.files?.[0]
  input.value = ''
  if (!file) return
  message.value = ''
  busy.value = true
  try {
    if (file.size > 524288) throw Error('too_large')
    const p = JSON.parse(await file.text())
    if (
      p.schema_version !== 1 ||
      !Array.isArray(p.servers) ||
      !Array.isArray(p.rules) ||
      !Array.isArray(p.devices) ||
      !Array.isArray(p.subscriptions) ||
      Object.keys(p).some((k) => !Object.keys(m.active || {}).includes(k))
    )
      throw Error('invalid')
    report.value = p
  } catch (e) {
    message.value = problem(e)
  } finally {
    busy.value = false
  }
}
async function restore() {
  if (!report.value || !m.active || m.draft) return
  busy.value = true
  try {
    const generation = m.generation
    const revision = m.active.revision,
      profile = { ...report.value, revision }
    const valid = await m.call('config.validate', {
      profile,
    })
    if (generation !== m.generation) return
    if (!valid.valid) throw Error('invalid')
    const r = await m.task('backup.import', {
      revision,
      profile,
    })
    if (generation !== m.generation) return
    m.setDraft({ ...profile, revision: r.revision })
    message.value = tr('Импортировано в черновик', 'Imported to draft')
  } catch (e) {
    message.value = problem(e)
  } finally {
    busy.value = false
    report.value = undefined
  }
}
</script>
<template>
  <section class="card">
    <template v-if="route.name === 'settings'"
      ><Preferences />
      <h3>LuCI ACL</h3>
      <code>{{ m.grants.join(' · ') }}</code></template
    >
    <template v-else-if="route.name === 'backup'"
      ><h3>
        {{ tr('Открытая копия без секретов', 'Public backup without secrets') }}
      </h3>
      <button
        v-if="m.can('backup.export') && m.can('tasks.get')"
        :disabled="busy"
        @click="exportFile"
      >
        {{ tr('Экспорт JSON', 'Export JSON') }}</button
      ><label
        v-if="
          m.can('backup.import') &&
          m.can('config.validate') &&
          m.can('tasks.get') &&
          !m.draft
        "
        >{{ tr('Импорт профиля v2', 'Import v2 profile')
        }}<input
          type="file"
          accept=".json"
          :disabled="busy || !m.active"
          @change="preview"
      /></label>
      <Sheet
        v-if="report"
        :title="tr('Отчёт импорта', 'Import report')"
        @close="!busy && (report = undefined)"
        >{{ report.id }} · r{{ report.revision }} · {{ tr('Схема', 'Schema') }}
        {{ report.schema_version }}
        <p>
          {{
            tr('Серверы / устройства / правила', 'Servers / devices / rules')
          }}: {{ report.servers.length }} / {{ report.devices.length }} /
          {{ report.rules.length }}
        </p>
        <p>
          {{
            tr(
              'Ссылки на секреты требуют проверки. Сеть не будет применена.',
              'Verify secret references. Network changes will not be applied.',
            )
          }}
        </p>
        <template #actions
          ><button :disabled="busy" @click="restore">
            {{ tr('Проверить и перенести в черновик', 'Validate and stage') }}
          </button></template
        ></Sheet
      >
      <p aria-live="polite">{{ message }}</p></template
    >
    <template v-else-if="route.name === 'profiles'"
      ><h3>{{ tr('Активный профиль', 'Active profile') }}</h3>
      <code>{{ m.active?.id }} · r{{ m.active?.revision }}</code>
      <p>{{ tr('Схема', 'Schema') }} {{ m.active?.schema_version }}</p>
      <RouterLink to="/changes">{{ tr('Сравнение', 'Compare') }}</RouterLink> ·
      <RouterLink to="/backup">{{
        tr('Восстановить из файла', 'Restore from file')
      }}</RouterLink></template
    >
    <template v-else
      >WellBoard · Manager r{{ m.status?.revision ?? '—' }} · Core
      {{ '—' }}
      <p v-if="m.status?.drift" role="alert">
        {{ tr('Расхождение профиля', 'Profile drift') }}
      </p>
      <template v-if="m.ready && canRunDiagnostics(method => m.can(method))">
        <RouterLink to="/checks">{{ tr('Диагностика', 'Diagnostics') }}</RouterLink> ·
      </template>
      <RouterLink to="/profiles">{{
        tr('Профили', 'Profiles')
      }}</RouterLink></template
    >
  </section>
</template>
