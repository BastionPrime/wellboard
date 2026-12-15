<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { problem, useManager } from '../../stores/manager'
import { tr } from '../../i18n'
import Sheet from '../../components/Sheet.vue'
import type { Route } from '../../v0'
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
const protocol = ref<'tcp'|'udp'>('tcp'), family = ref<4|6>(4), port = ref(443)
const plan = ref<Route>(), confirm = ref(false)
watch(f, row => {
  if (!row) return
  destination.value = row.domain || row.destination_ip
  device.value = row.device_id
  protocol.value = row.protocol
  family.value = row.family
  port.value = row.destination_port
}, { immediate: true })
watch([destination, device, family, protocol, port], () => { plan.value = undefined; result.value = '' })
async function probe() {
  if (!f.value?.server_id || busy.value) return
  busy.value = true
  try {
    const { delay_ms } = await m.task('servers.check', { id: f.value.server_id })
    result.value = tr('Проверка с роутера', 'Router probe') + ' · ' + delay_ms + ' ms · ' + new Date().toLocaleTimeString()
  } catch (e) { result.value = problem(e) }
  finally { busy.value = confirm.value = false }
}
async function run() {
  busy.value = true
  result.value = ''
  plan.value = undefined
  try {
    if (route.name === 'checks') {
      const r = await m.task('diagnostics.run')
      result.value =
        new Date().toLocaleTimeString() +
        ' · ' +
        (r.healthy ? tr('Исправно', 'Healthy') : tr('Есть сбои', 'Failures'))
    } else {
      const r = await m.call(
        'routes.explain',
        {
          destination: destination.value, protocol: protocol.value, family: family.value, port: port.value,
          ...(device.value ? { device_id: device.value } : {}),
        },
      )
      plan.value = r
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
          >r{{ f.revision ?? '—' }} · {{ f.action }} {{ f.server_id }} / {{ f.wan || '—' }} ·
          {{ f.failure_action }} · {{ f.state }}</strong
        >
      </div>
      <p v-if="f">{{ f.reason }}</p>
      <button v-if="f?.server_id && m.can('servers.check') && m.can('tasks.get')" :disabled="busy" @click="confirm = true">{{ tr('Проверить сервер', 'Probe server') }}</button>
      <Sheet v-if="confirm && f" :title="tr('Активная проверка', 'Active probe')" @close="!busy && (confirm = false)">
        {{ f.server_id }} · {{ tr('Роутер отправит контрольный запрос к серверу для замера задержки. Это не проверка сессии клиента.', 'The router will send a latency probe to the server. This does not verify the client session.') }}
        <template #actions><button :disabled="busy" @click="probe">{{ tr('Начать', 'Start') }}</button></template>
      </Sheet>
      <RouterLink v-if="!f" to="/connections">{{
        tr('Выберите соединение', 'Select a connection')
      }}</RouterLink>
    </section>
    <form class="card" @submit.prevent="run">
      <h3>
        {{ tr('Симуляция — не наблюдение', 'Simulation — not observed') }}
      </h3>
      <fieldset :disabled="busy">
      <div class="row">
        <label>IP<select v-model="family"><option :value="4">IPv4</option><option :value="6">IPv6</option></select></label>
        <label>{{ tr('Протокол','Protocol') }}<select v-model="protocol"><option>tcp</option><option>udp</option></select></label>
        <label>{{ tr('Порт','Port') }}<input required type="number" min="1" max="65535" v-model.number="port" /></label>
      </div>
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
      </fieldset>
    </form>
    <section class="card" v-if="plan">
      <h3>{{ tr('Симуляция', 'Simulation') }} · {{ plan.kind }} {{ plan.target_id }} / {{ plan.wan }}</h3>
      <p>{{ plan.primary.kind }} {{ plan.primary.target_id }} → {{ plan.fallback.kind }} {{ plan.fallback.target_id }}</p>
      <p>{{ plan.available ? tr('Доступен','Available') : tr('Недоступен','Unavailable') }} · {{ plan.reason }}</p>
      <ol><li v-for="step in plan.trace" :key="step.rule_id"><RouterLink :to="'/routes/table/' + step.rule_id">{{ step.rule_id }}</RouterLink> · {{ step.matched ? tr('Совпало','Match') : tr('Пропуск','Skipped') }} · {{ step.reason }}</li></ol>
      <p v-for="warning in plan.warnings" :key="warning" class="alert">{{ warning }}</p>
    </section></template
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
