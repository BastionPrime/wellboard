<script setup lang="ts">
import { useManager, problem } from '../../stores/manager'
import { useRoute } from 'vue-router'
import { ref, watch } from 'vue'
import { tr } from '../../i18n'
const route = useRoute(),
  m = useManager(),
  message = ref('')
const validated = ref<number>(), pending = ref(false)
watch(() => m.draft, () => { validated.value = undefined; message.value = '' })
async function apply() {
  if (!m.draft || validated.value !== m.draft.revision) return
  validated.value = undefined
  try { await m.changeNetwork('apply') } catch (e) { message.value = problem(e) }
}
async function validate() {
  const draft = m.draft
  if (!draft || pending.value) return
  pending.value = true
  validated.value = undefined
  try {
    const result = await m.call('config.validate', {
      profile: draft,
    })
    if (m.draft !== draft) return
    if (result.valid) validated.value = draft.revision
    message.value = result.valid
      ? tr('Проверено', 'Validated')
      : tr('Ошибка', 'Error')
  } catch (e) {
    message.value = problem(e)
  } finally { pending.value = false }
}
</script>
<template>
  <section class="card" v-if="route.name === 'changes'">
    <p v-if="!m.draft">
      {{ tr('Нет локальных изменений', 'No local changes') }}
    </p>
    <template v-else
      ><p>r{{ m.active?.revision }} → r{{ m.draft.revision }}</p>
      <p
        v-for="key in [
          'subscriptions',
          'servers',
          'server_groups',
          'devices',
          'device_groups',
          'rules',
        ] as const"
        :key="key"
      >
        {{ key }} · {{ m.active?.[key].length }} → {{ m.draft[key].length }}
      </p>
      <button v-if="m.can('config.validate')" :disabled="pending || m.busy" @click="validate">
        {{ tr('Проверить', 'Validate') }}
      </button>
      <button v-if="m.can('config.apply') && m.can('tasks.get') && m.can('config.transaction')" class="primary"
        :disabled="m.busy || pending || validated !== m.draft.revision || m.tx?.state !== 'PREPARED' || m.tx.revision !== validated || !!m.txError || !!m.issue" @click="apply">
        {{ tr('Применить подготовленный профиль', 'Apply prepared profile') }}
      </button>
      {{ message }}</template
    >
  </section>
  <template v-else-if="route.name === 'routes/table'"
    ><article
      class="card"
      v-for="r in m.profile?.rules.filter(
        (x) => !route.params.id || route.params.id === x.id,
      )"
      :key="r.id"
    >
      #{{ r.priority }} {{ r.name }} · {{ r.id }} → {{ r.action?.kind }}
      {{ r.action?.target_id }} · {{ r.failure?.kind }}
    </article></template
  >
  <p v-else>{{ tr('Редактор не подключён', 'Editor not connected') }}</p>
</template>
