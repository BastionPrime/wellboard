<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { problem, useManager } from '../../stores/manager'
import { tr } from '../../i18n'
import Sheet from '../../components/Sheet.vue'
import CloseConnectionSheet from '../../components/CloseConnectionSheet.vue'
import { canCloseConnection, useCloseConnection } from '../../components/closeConnection'
import type { Route } from '../../v0'
import { compareRoute, failureLabel, networkEvidence, packetEvidence, socketEvidence } from './compare'
import Flows from '../../components/Flows.vue'
import { canRunDiagnostics, diagnosticRows, diagnosticSummary, diagnosticNumber, useDiagnostics } from './diagnostics'
const m = useManager(),
  route = useRoute(),
  result = ref(''),
  busy = ref(false),
  destination = ref(''),
  device = ref('')
const f = computed(() =>
  route.params.id === m.observation?.id ? m.observation : null,
)
const protocol = ref<'tcp'|'udp'>('tcp'), family = ref<0|4|6>(0), port = ref(443)
const resolve = ref(false)
const plan = ref<Route>(), confirm = ref(false)
const canClose = computed(() => m.ready && canCloseConnection(method => m.can(method)))
const closing = useCloseConnection(
  () => canClose.value && route.name === 'diagnostics' && f.value
    ? JSON.stringify([m.generation, route.fullPath, f.value.id]) : null,
  id => f.value?.id === id,
  id => m.call('connections.close', { id }),
  () => { m.refresh().catch(() => {}) },
)
const { target: closeTarget, busy: closeBusy, outcome: closeOutcome } = closing
const closeMessage = computed(() => {
  const value = closeOutcome.value
  if (!value) return ''
  if (value.kind === 'error') return problem(value.error)
  return value.kind === 'closed' ? tr('Соединение завершено', 'Connection closed')
    : tr('Соединение уже отсутствует или недоступно', 'Connection is already gone or unavailable')
})
watch(f, row => {
  if (!row) return
  destination.value = row.domain || row.destination_ip
  device.value = row.device_id === 'unknown' ? '' : row.device_id
  protocol.value = row.protocol
  family.value = row.family
  port.value = row.destination_port
}, { immediate: true })
const comparison = computed(() => {
  if (!f.value || !plan.value) return ''
  const state = compareRoute(f.value, plan.value, { destination: destination.value, device: device.value,
    family: family.value, protocol: protocol.value, port: port.value })
  return {
    edited: tr('Параметры изменены. Это другой запрос.', 'Inputs changed. This is a different query.'),
    revision: tr('Версии профиля не совпадают или неизвестны.', 'Profile revisions differ or are unknown.'),
    unknown: tr('Недостаточно данных для сравнения.', 'Not enough evidence for a comparison.'),
    rule: tr('Сработало другое правило.', 'A different rule matched.'),
    fallback: tr('Ядро выбрало резервный сервер.', 'Core selected a fallback server.'),
    fallbackDirect: tr('Ядро перешло на прямой выход.', 'Core fell back to a direct connection.'),
    fallbackBlock: tr('Ядро заблокировало соединение при отказе.', 'Core blocked the connection on failure.'),
    path: tr('Выход отличается от прогноза. Причина не установлена.', 'The exit differs from the forecast. Cause unknown.'),
    match: tr('Правило и выход совпадают с прогнозом.', 'Rule and exit match the forecast.'),
  }[state]
})
let queryVersion = 0
watch([destination, device, family, protocol, port, resolve, () => m.active?.revision, () => route.fullPath], () => {
  queryVersion++
  plan.value = undefined
  result.value = ''
})
function ruleName(id: string) {
  return !id || id === 'default' ? tr('По умолчанию', 'Default') : m.active?.rules.find(r => r.id === id)?.name || id
}
function actionName(kind: string, id?: string) {
  if (kind === 'DIRECT') return tr('Напрямую', 'Direct')
  if (kind === 'BYPASS') return tr('Обход до перехвата VPN', 'Bypass before interception')
  if (kind === 'BLOCK') return tr('Блокировка', 'Block')
  const server = m.active?.servers.find(s => s.id === id)
  if (server) return `${server.name} · ${server.type?.toUpperCase()} · ${server.id}`
  return m.active?.server_groups.find(g => g.id === id)?.name || id || kind
}
function describe(reason: string) {
  const [code, ...details] = reason.split(':')
  const labels: Record<string, string> = {
    match: tr('Совпало', 'Match'), no_match: tr('Не совпало', 'No match'),
    unknown: tr('Недостаточно данных', 'Insufficient evidence'), default: tr('Другие правила не подошли', 'No preceding rule matched'),
    incomplete: tr('Неполные данные для правила', 'Incomplete evidence for rule'),
    source_unknown: tr('Нет однозначной привязки IP к устройству.', 'No unique IP binding for this device.'),
    dns_timeout: tr('DNS не ответил вовремя', 'DNS timed out'),
    dns_unavailable: tr('Резолвер недоступен', 'Resolver unavailable'),
    dns_nxdomain: tr('Домен не найден', 'Name not found'),
    dns_empty: tr('Нет записей', 'No records'),
    dns_invalid: tr('Некорректный ответ DNS', 'Invalid DNS answer'),
    dns_failed: tr('Ошибка DNS', 'DNS error'),
    dns_truncated: tr('Показаны первые 32 адреса', 'Showing the first 32 addresses'),
    ipv6_disabled: tr('IPv6 отключён в профиле сети', 'IPv6 disabled in network plan'),
    dns_not_resolved: tr('Расчёт только по имени. DNS-запрос не выполнялся.', 'Name only. DNS was not queried.'),
  }
  return [labels[code] || code, ...details].join(':')
}
async function probe() {
  if (!f.value?.server_id || busy.value) return
  busy.value = true
  try {
    const { delay_ms } = await m.task('servers.check', { id: f.value.server_id })
    result.value = tr('Проверка с роутера', 'Router probe') + ' · ' + delay_ms + ' ms · ' + new Date().toLocaleTimeString()
  } catch (e) { result.value = problem(e) }
  finally { busy.value = confirm.value = false }
}
const canDiagnose = computed(() => m.ready && canRunDiagnostics(method => m.can(method)))
const diagnostics = useDiagnostics(
  () => canDiagnose.value && route.name === 'checks' ? JSON.stringify([m.generation, route.fullPath]) : null,
  () => m.task('diagnostics.run'), problem, () => m.active?.revision,
)
const report = diagnostics.report
const diagnosticBusy = diagnostics.busy
const diagnosticError = diagnostics.error
const checks = computed(() => report.value ? diagnosticRows(report.value) : [])
const summary = computed(() => report.value && {
  ok: tr('Локальные проверки пройдены', 'Local checks passed'),
  failed: tr('Обнаружены сбои', 'Failures detected'),
  unknown: tr('Недостаточно данных', 'Insufficient evidence'),
}[diagnosticSummary(report.value)])
const checkNames = computed(() => ({
  profile: tr('Активный профиль', 'Active profile'),
  core: tr('Связь с ядром и ревизия', 'Core connection and revision'),
  network: tr('Активный план сети', 'Active network plan'),
  wan: tr('Состояние каналов WAN', 'WAN channel status'),
  subscriptions: tr('Последние проверки подписок', 'Latest subscription checks'),
  memory: tr('Доступная память', 'Available memory'),
  disk: tr('Свободное место', 'Available disk space'),
}))
const checkStates = computed(() => ({
  ok: tr('В норме', 'OK'), measured: tr('Измерено', 'Measured'), failed: tr('Сбой', 'Failed'),
  unknown: tr('Нет данных', 'Unknown'), disabled: tr('Отключено / не применимо', 'Disabled / not applicable'),
}))
async function run() {
  const version = ++queryVersion
  busy.value = true
  result.value = ''
  plan.value = undefined
  try {
    const r = await m.call(
      'routes.explain',
      {
        destination: destination.value, ...(resolve.value ? { resolve: true } : {}), protocol: protocol.value, ...(family.value ? { family: family.value } : {}), port: port.value,
        ...(device.value ? { device_id: device.value } : {}),
      },
    )
    if (version !== queryVersion) return
    if (m.active && r.revision !== m.active.revision) throw Error('conflict')
    plan.value = r
  } catch (e) {
    if (version === queryVersion) result.value = problem(e)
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
        <code>{{ f.source_ip }}:{{ f.source_port }} → {{ f.destination_ip }}:{{ f.destination_port }} · {{ f.protocol }}</code>
        <span v-if="f.domain">{{ f.domain }}</span>
        <RouterLink v-if="f.rule_id && f.rule_id !== 'default'" :to="'/routes/table/' + f.rule_id">{{ f.rule_name }} · {{ f.rule_id }}</RouterLink>
        <strong>{{ tr('Фактический выход', 'Observed exit') }}: {{ f.revision && f.revision === m.active?.revision ? actionName(f.action || '—', f.server_id) : (f.server_id || f.action || '—') }}</strong>
        <strong v-if="packetEvidence(f)">{{ packetEvidence(f) }}</strong>
        <span v-if="(f.protocol === 'tcp' || f.protocol === 'udp') && !packetEvidence(f)">{{ tr('Нет однозначных данных о недавних пакетах.', 'No conclusive recent packet data.') }}</span>
        <span v-if="socketEvidence(f)">{{ socketEvidence(f) }}</span>
        <span v-if="networkEvidence(f)">{{ networkEvidence(f) }}</span>
        <span>r{{ f.revision ?? '—' }} · WAN: {{ f.wan || tr('не определён', 'unknown') }}</span>
      </div>
      <p v-if="f?.failure_action">{{ tr('Причина переключения:', 'Failover reason:') }} {{ failureLabel(f.failure_reason) }}</p>
      <p v-if="comparison" role="status">{{ comparison }}</p>
      <button v-if="f?.server_id && m.can('servers.check') && m.can('tasks.get')" :disabled="busy" @click="confirm = true">{{ tr('Проверить сервер', 'Probe server') }}</button>
      <button v-if="f && canClose" :disabled="busy || closeBusy || !!closeTarget" @click="closing.ask(f)">{{ tr('Завершить соединение', 'Close connection') }}</button>
      <p v-if="closeMessage" aria-live="polite">{{ closeMessage }}</p>
      <Sheet v-if="confirm && f" :title="tr('Активная проверка', 'Active probe')" @close="!busy && (confirm = false)">
        {{ f.server_id }} · {{ tr('Роутер отправит контрольный запрос к серверу для замера задержки. Это не проверка сессии клиента.', 'The router will send a latency probe to the server. This does not verify the client session.') }}
        <template #actions><button :disabled="busy" @click="probe">{{ tr('Начать', 'Start') }}</button></template>
      </Sheet>
      <CloseConnectionSheet v-if="closeTarget" :key="closeTarget.id" v-bind="closeTarget" :busy="closeBusy"
        @cancel="closing.cancel" @confirm="closing.submit" />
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
        <label>IP<select v-model="family"><option :value="0">{{ tr('Авто','Auto') }}</option><option :value="4">IPv4</option><option :value="6">IPv6</option></select></label>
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
      >
      <label><input type="checkbox" v-model="resolve" />{{ tr('Запросить IP через DNS роутера', 'Look up IPs using router DNS') }}</label>
      <button class="primary" :disabled="busy">
        {{ tr('Рассчитать', 'Calculate') }}
      </button>
      </fieldset>
    </form>
    <section class="card" v-if="plan" aria-live="polite">
      <p>{{ tr('Прогноз, соединение не создавалось', 'Forecast, no connection was made') }} · r{{ plan.revision }}</p>
      <p v-if="plan.ambiguous" class="alert">{{ tr('Для разных IP действуют разные правила или маршруты.', 'Rules or routes differ by IP address.') }}</p>
      <p v-if="resolve && !plan.ip && !plan.addresses?.length">{{ tr('Нет адресов для проверки. Ниже — только расчёт по имени.', 'No addresses to check. Showing a name-only forecast.') }}</p>
      <article v-for="row in plan.addresses?.length ? plan.addresses : [plan]" :key="row.ip || 'name'">
        <p v-if="row.ip"><strong>{{ row.ip }}</strong> · {{ row.ip.includes(':') ? 'IPv6' : 'IPv4' }}
          <span v-if="row.ttl !== undefined"> · TTL {{ row.ttl }} {{ tr('с', 's') }}</span>
          <span v-if="row.cname"> · CNAME {{ row.cname }}</span>
          <span v-if="row.country"> · {{ tr('Страна', 'Country') }}: {{ row.country }}</span>
        </p>
        <p v-if="row.geoip">
          <strong>{{ tr('Категории GeoIP профиля', 'Profile GeoIP categories') }}:</strong>
          <span v-if="!row.geoip.checked"> {{ tr('не настроены', 'not configured') }}</span>
          <span v-else>
            {{ row.geoip.matches.join(', ') || tr('нет совпадений', 'no matches') }}
            · {{ tr('проверено', 'checked') }}: {{ row.geoip.checked }}
          </span>
        </p>
      <h3>{{ actionName(row.kind, row.target_id) }}</h3>
      <p>{{ tr('Правило', 'Rule') }}: {{ ruleName(row.rule_id) }}</p>
      <template v-if="!['DIRECT','BLOCK','BYPASS'].includes(row.primary.kind)">
        <p>{{ tr('Основное действие', 'Primary action') }}: {{ actionName(row.primary.kind, row.primary.target_id) }}</p>
        <p>{{ tr('Следующий резерв', 'Next fallback') }}: {{ actionName(row.fallback.kind, row.fallback.target_id) }}</p>
        <p>{{ tr('Доступность сервера не проверялась.', 'Server reachability was not tested.') }}</p>
      </template>
      <p v-if="row.kind !== 'BLOCK'">{{ tr('Предполагаемый WAN', 'Expected WAN') }}: {{ row.wan || 'AUTO' }}</p>
      <ol><li v-for="step in row.trace" :key="step.rule_id">
        <span v-if="step.rule_id === 'default'">{{ ruleName(step.rule_id) }}</span>
        <RouterLink v-else :to="'/routes/table/' + step.rule_id">{{ ruleName(step.rule_id) }}</RouterLink>
        · {{ describe(step.reason) }}
      </li></ol>
        <template v-if="plan.addresses?.length"><p v-for="warning in row.warnings" :key="warning" class="alert">{{ describe(warning) }}</p></template>
      </article>
      <p v-for="warning in plan.warnings.filter(w => !plan?.addresses?.length || w.startsWith('dns_') || w === 'ipv6_disabled')" :key="warning" class="alert">{{ describe(warning) }}</p>
    </section></template
  >
  <section v-else-if="route.name === 'checks'" class="card">
    <h3>{{ tr('Локальная диагностика роутера', 'Local router diagnostics') }}</h3>
    <p>{{ tr('Внешние адреса и доступ в Интернет не проверяются.', 'External addresses and internet access are not tested.') }}</p>
    <template v-if="canDiagnose">
      <button class="primary" :disabled="diagnosticBusy" @click="diagnostics.run">
        {{ tr('Запустить диагностику', 'Run diagnostics') }}
      </button>
      <div aria-live="polite">
        <p v-if="diagnosticBusy">{{ tr('Выполняется проверка…', 'Running checks…') }}</p>
        <p v-if="diagnosticError" class="alert">{{ diagnosticError }}</p>
        <template v-if="report">
          <p><strong>{{ summary }}</strong><span v-if="diagnosticNumber(report.revision)"> · {{ tr('Ревизия', 'Revision') }} {{ report.revision }}</span></p>
          <dl>
            <template v-for="check in checks" :key="check.id">
              <dt>{{ checkNames[check.id] }}</dt>
              <dd>
                {{ checkStates[check.state] }}
                <span v-if="check.value !== undefined"> · {{ check.value }} {{ tr('КиБ', 'KiB') }}</span>
              </dd>
            </template>
          </dl>
        </template>
      </div>
    </template>
    <p v-else>{{ tr('Нужны права на диагностику и чтение задач.', 'Diagnostics and task read permissions are required.') }}</p>
  </section>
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
