<script setup lang="ts">
import { useManager, problem } from '../../stores/manager'
import { useRoute } from 'vue-router'
import { ref } from 'vue'
import { tr } from '../../i18n'
const route = useRoute(),
  m = useManager(),
  message = ref('')
async function validate() {
  try {
    const result = await m.call<{ valid: boolean }>('config.validate', {
      profile: m.draft,
    })
    message.value = result.valid
      ? tr('Проверено', 'Validated')
      : tr('Ошибка', 'Error')
  } catch (e) {
    message.value = problem(e)
  }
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
      <button v-if="m.can('config.validate')" @click="validate">
        {{ tr('Проверить', 'Validate') }}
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
