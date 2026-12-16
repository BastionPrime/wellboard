<script setup lang="ts">
import { useManager, problem } from '../../stores/manager'
import { useRoute } from 'vue-router'
import { ref, watch } from 'vue'
import { tr } from '../../i18n'
const route = useRoute(),
  m = useManager(),
  message = ref('')
const pending = ref(false)
watch(() => m.draft, () => { message.value = '' })
async function run(action: 'validate' | 'apply' | 'cancel') {
  if (!m.draft || pending.value) return
  pending.value = true
  message.value = ''
  try {
    if (action === 'validate') {
      await m.validateDraft()
      message.value = tr('Проверено', 'Validated')
    } else if (action === 'cancel') await m.cancelDraft()
    else await m.changeNetwork('apply')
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
      <button v-if="m.can('config.validate')" :disabled="pending || m.busy" @click="run('validate')">
        {{ tr('Проверить', 'Validate') }}
      </button>
      <button v-if="m.can('config.apply') && m.can('tasks.get') && m.can('config.transaction')" class="primary"
        :disabled="pending || !m.stable || m.validated !== m.draft" @click="run('apply')">
        {{ tr('Применить черновик', 'Apply draft') }}
      </button>
      <button v-if="m.can('config.cancel') && m.can('config.transaction')" :disabled="pending || !m.stable" @click="run('cancel')">
        {{ tr('Отменить черновик', 'Discard draft') }}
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
