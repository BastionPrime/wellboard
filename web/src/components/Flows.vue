<script setup lang="ts">
import { useRoute } from 'vue-router'
import CloseConnectionSheet from './CloseConnectionSheet.vue'
import { canCloseConnection, useCloseConnection } from './closeConnection'
import { ref, watch, computed, onBeforeUnmount } from 'vue'
import { useManager, problem, type Flow } from '../stores/manager'
import { tr, fmtBytes } from '../i18n'
import { mergePage, type Requests } from '../v0'
import Sheet from './Sheet.vue'
import { failureLabel, networkEvidence, packetEvidence, socketEvidence } from '../views/monitor/compare'
const props = defineProps<{ compact?: boolean }>(),
  m = useManager(), route = useRoute()
const list = ref<Flow[]>([]),
  paused = ref(false),
  offset = ref(props.compact ? 0 : m.flowOffset),
  error = ref(''),
  loading = ref(false),
  time = ref('')
const limit = props.compact ? 5 : 50,
  filters = ref({ ...m.filters })
let cursor: string | undefined, disposed = false, reload = false, loadVersion = 0
const total = ref(0), detail = ref<Flow>()
onBeforeUnmount(() => { disposed = true })
const fields = computed(() => ({
  device_id: tr('Устройство', 'Device'),
  server_id: tr('Сервер', 'Server'),
  rule_id: tr('Правило', 'Rule'),
  domain: tr('Домен', 'Domain'),
  ip: 'IP',
  protocol: tr('Протокол', 'Protocol'),
  family: 'IPv4 / IPv6',
}))
const canClose = computed(() => !props.compact && m.ready && canCloseConnection(method => m.can(method)))
const closing = useCloseConnection(
  () => canClose.value ? JSON.stringify([m.generation, route.fullPath]) : null,
  id => list.value.some(row => row.id === id),
  id => m.call('connections.close', { id }),
  () => {
    cursor = undefined
    loadVersion++
    reload = true
    load()
  },
)
const { target, busy, outcome } = closing
const message = computed(() => {
  const value = outcome.value
  if (!value) return ''
  if (value.kind === 'error') return problem(value.error)
  return value.kind === 'closed' ? tr('Соединение завершено', 'Connection closed')
    : tr('Соединение уже отсутствует или недоступно', 'Connection is already gone or unavailable')
})
async function load() {
  if (
    loading.value ||
    (!reload && paused.value) ||
    document.hidden ||
    target.value || busy.value || disposed ||
    !m.ready || !m.can('connections.list')
  )
    return
  loading.value = true
  const forced = reload, version = loadVersion, generation = m.generation
  reload = false
  const cancelled = () => disposed || version !== loadVersion || generation !== m.generation ||
    !m.ready || !m.can('connections.list') || (!forced && paused.value) || target.value || document.hidden
  try {
    const request: Requests['connections.list'] = { ...(props.compact ? {} : m.filters), offset: offset.value, limit }
    if (request.family) request.family = Number(request.family) as 4 | 6
    let data = await m.call('connections.list', cursor ? { ...request, since: cursor } : request)
    if (cancelled()) return
    let rows = mergePage(list.value, cursor, data, limit)
    if (!rows) {
      cursor = undefined
      data = await m.call('connections.list', request)
      if (cancelled()) return
      rows = mergePage([], undefined, data, limit)
      if (!rows) throw Error('invalid')
    }
    cursor = data.cursor
    list.value = rows
    total.value = data.total
    if (props.compact) m.total = data.total
    error.value = ''
    time.value = new Date().toLocaleTimeString()
  } catch (e) {
    if (!cancelled()) {
      cursor = undefined
      error.value = problem(e)
    }
  } finally {
    loading.value = false
    if (reload) load()
  }
}
watch([() => m.stamp, () => m.ready && m.can('connections.list')], () => { load() }, { immediate: true })
watch([() => m.generation, () => m.can('connections.list')], () => {
  loadVersion++
  cursor = undefined
  reload = false
  list.value = []
  detail.value = undefined
  total.value = 0
  time.value = ''
  error.value = ''
}, { flush: 'sync' })
function page(next: number) {
  if (loading.value || busy.value || target.value) return
  cursor = undefined
  m.flowOffset = offset.value = next
  list.value = []
  paused.value = false
  load()
}
function search() {
  if (loading.value) return
  m.filters = Object.fromEntries(
    Object.entries(filters.value).filter(([, v]) => v),
  )
  page(0)
}
</script>
<template>
  <form v-if="!compact" class="row" @submit.prevent="search">
    <label v-for="(text, key) in fields" :key="key"
      >{{ text
      }}<select v-if="key === 'protocol' || key === 'family'" v-model="filters[key]"><option value="">—</option><option v-for="v in key === 'family' ? ['4','6'] : ['tcp','udp']" :key="v">{{ v }}</option></select><input v-else type="search" v-model.trim="filters[key]" size="12" /></label
    ><button :disabled="loading" class="primary">
      {{ tr('Найти', 'Search') }}</button
    ><button
      type="button"
      :disabled="loading"
      @click="
        filters = {};
        search()
      "
    >
      {{ tr('Сбросить', 'Reset') }}
    </button>
  </form>
  <div class="row">
    <small>{{ time }} · {{ list.length }} / {{ total }}</small
    ><button
      @click="
        paused = !paused;
        load()
      "
    >
      {{ paused ? tr('Продолжить', 'Resume') : tr('Пауза', 'Pause') }}</button
    >
  </div>
  <p role="alert" v-if="error">{{ error }}</p>
  <p v-if="!list.length && !error">
    {{
      loading
        ? tr('Загрузка', 'Loading')
        : tr('Нет соединений', 'No connections')
    }}
  </p>
  <p aria-live="polite">{{ message }}</p>
  <article v-for="f in list" :key="f.id" class="flow">
    <RouterLink :to="'/diagnostics/' + f.id" @click="m.observation = f"
      >{{ f.device_id || f.source_ip }} → {{ f.domain || f.destination_ip }} →
      {{ f.rule_name || f.rule_id || '—' }} → {{ f.action || '—' }} {{ f.server_id }} ·
      {{ f.failure_action }}</RouterLink
    >
    <div v-if="!compact">
      <code
        >{{ f.protocol }} IPv{{ f.family }} · {{ f.source_ip }}:{{
          f.source_port
        }}
        → {{ f.destination_ip }}:{{ f.destination_port }}</code
      >
      <button v-if="canClose" :disabled="busy || !!target" @click="closing.ask(f)">{{ tr('Завершить', 'Close') }}</button>
      <button @click="detail = f">{{ tr('Снимок', 'Snapshot') }}</button>
      · {{ f.duration_ms / 1000 }} s · {{ packetEvidence(f) || f.wan || networkEvidence(f) || '—' }} · {{ f.state }} · {{ fmtBytes(f.bytes) }} ·
      {{ fmtBytes(f.bytes_per_second) }}/s
    </div>
  </article>
  <div v-if="!compact" class="row">
    <button :disabled="!offset || loading" @click="page(offset - limit)">
      ←</button
    >{{ offset + 1 }}–{{ offset + list.length
    }}<button
      :disabled="offset + limit >= total || offset + limit > 100000 || loading"
      @click="page(offset + limit)"
    >
      →
    </button>
  </div>
  <Sheet
    v-if="detail" panel :title="detail.id" @close="detail = undefined">
    <code>{{ detail.source_ip }}:{{ detail.source_port }} → {{ detail.destination_ip }}:{{ detail.destination_port }}</code>
    <p>IPv{{ detail.family }} · {{ detail.protocol }} · {{ detail.domain || '—' }}</p>
    <p>r{{ detail.revision ?? '—' }} · {{ detail.rule_name }} → {{ detail.action }} {{ detail.server_id }} / {{ detail.wan }}</p>
    <p v-if="packetEvidence(detail)">{{ packetEvidence(detail) }}</p>
    <p v-if="socketEvidence(detail)">{{ socketEvidence(detail) }}</p>
    <p v-if="networkEvidence(detail)">{{ networkEvidence(detail) }}</p>
    <p v-if="detail.failure_action">{{ tr('Причина переключения:', 'Failover reason:') }} {{ failureLabel(detail.failure_reason) }}</p>
    <p v-if="detail.reason">{{ tr('Условие правила:', 'Rule condition:') }} {{ detail.reason }}</p>
    <p>{{ fmtBytes(detail.bytes) }} · {{ detail.duration_ms }} ms · {{ detail.state }}</p>
  </Sheet>
  <CloseConnectionSheet v-if="target" :key="target.id" v-bind="target" :busy="busy"
    @cancel="closing.cancel" @confirm="closing.submit" />
</template>
<style scoped>
.flow {
  border-bottom: 1px solid var(--line);
  padding: 14px 0;
}
.flow div {
  color: var(--muted);
  margin-top: 6px;
}
</style>
