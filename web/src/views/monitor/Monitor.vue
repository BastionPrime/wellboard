<script setup lang="ts">
import { computed, ref } from 'vue'
import { useRoute } from 'vue-router'
import { problem, useManager } from '../../stores/manager'
import { tr } from '../../i18n'
import Flows from '../../components/Flows.vue'
const m = useManager(),
  route = useRoute(),
  result = ref(''),
  busy = ref(false),
  destination = ref(''),
  device = ref('')
const f = computed(() =>
  route.params.id === m.observation?.id ? m.observation : null,
)
async function run() {
  busy.value = true
  result.value = ''
  try {
    if (route.name === 'checks') {
      const r = await m.task<{ healthy: boolean }>('diagnostics.run')
      result.value =
        new Date().toLocaleTimeString() +
        ' · ' +
        (r.healthy ? tr('Исправно', 'Healthy') : tr('Есть сбои', 'Failures'))
    } else {
      const r = await m.call<{ kind: string; target_id?: string }>(
        'routes.explain',
        {
          destination: destination.value,
          ...(device.value ? { device_id: device.value } : {}),
        },
      )
      result.value = r.kind + ' ' + (r.target_id || '')
    }
  } catch (e) {
    result.value = problem(e)
  } finally {
    busy.value = false
  }
}
</script>
<template>
  <Flows v-if="route.name === 'connections'" />
  <template v-else-if="route.name === 'diagnostics'"
    ><section class="card">
      <h3>{{ tr('Наблюдение · снимок', 'Observation · snapshot') }}</h3>
      <div class="grid" v-if="f">
        <code>{{ f.device_id }} · {{ f.source_ip }}</code
        ><code
          >{{ f.domain || f.destination_ip }}:{{ f.destination_port }} ·
          {{ f.protocol }}</code
        ><RouterLink v-if="f.rule_id" :to="'/routes/table/' + f.rule_id"
          >{{ f.rule_name }} · {{ f.rule_id }}</RouterLink
        ><strong
          >{{ f.server_id || '—' }} / {{ f.wan || '—' }} ·
          {{ f.failure_action }} · {{ f.state }}</strong
        >
      </div>
      <RouterLink v-else to="/connections">{{
        tr('Выберите соединение', 'Select a connection')
      }}</RouterLink>
    </section>
    <form class="card" @submit.prevent="run">
      <h3>
        {{ tr('Симуляция — не наблюдение', 'Simulation — not observed') }}
      </h3>
      <label
        >{{ tr('Назначение', 'Destination')
        }}<input
          required
          v-model.trim="destination"
          @input="result = ''" /></label
      ><label
        >{{ tr('Устройство', 'Device')
        }}<select v-model="device" @change="result = ''">
          <option value="">—</option>
          <option v-for="d in m.active?.devices" :key="d.id" :value="d.id">
            {{ d.name }}
          </option>
        </select></label
      ><button class="primary" :disabled="busy">
        {{ tr('Объяснить', 'Explain') }}
      </button>
    </form></template
  >
  <template v-else-if="route.name === 'checks'"
    ><button
      v-if="m.can('tasks.get')"
      class="primary"
      @click="run"
      :disabled="busy"
    >
      {{ tr('Запустить диагностику', 'Run diagnostics') }}
    </button>
    <p v-else>{{ tr('Нет доступа к задачам', 'No task access') }}</p></template
  >
  <p class="card" v-else>
    {{
      tr(
        'Журнал недоступен через Manager v0',
        'Logs unavailable via Manager v0',
      )
    }}
  </p>
  <p aria-live="polite">{{ result }}</p>
</template>
