<script setup lang="ts">
import { ref, watch, computed, onBeforeUnmount } from 'vue'
import { useManager, problem, type Flow } from '../stores/manager'
import { tr, fmtBytes } from '../i18n'
import { mergePage, type Requests } from '../v0'
import Sheet from './Sheet.vue'
const props = defineProps<{ compact?: boolean }>(),
  m = useManager()
const list = ref<Flow[]>([]),
  paused = ref(false),
  offset = ref(props.compact ? 0 : m.flowOffset),
  message = ref(''),
  error = ref(''),
  selected = ref<string[]>([]),
  confirm = ref(false),
  busy = ref(false),
  loading = ref(false),
  time = ref('')
const limit = props.compact ? 5 : 50,
  filters = ref({ ...m.filters })
let cursor: string | undefined, disposed = false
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
async function load() {
  if (
    loading.value ||
    paused.value ||
    document.hidden ||
    confirm.value ||
    !m.ready
  )
    return
  loading.value = true
  try {
    const request: Requests['connections.list'] = { ...(props.compact ? {} : m.filters), offset: offset.value, limit }
    if (request.family) request.family = Number(request.family) as 4 | 6
    const generation = m.generation
    const cancelled = () => disposed || generation !== m.generation || paused.value || confirm.value || document.hidden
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
    error.value = ''
    selected.value = selected.value.filter((id) =>
      list.value.some((f) => f.id === id),
    )
  } catch (e) {
    cursor = undefined
    error.value = problem(e)
  } finally {
    loading.value = false
  }
}
watch(
  () => m.stamp,
  () => {
    if (m.stamp) load()
  },
  { immediate: true },
)
function page(next: number) {
  if (loading.value) return
  cursor = undefined
  m.flowOffset = offset.value = next
  selected.value = []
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
async function close() {
  busy.value = true
  let count = 0
  try {
    const generation = m.generation
    for (const id of selected.value) {
      if (disposed || generation !== m.generation) break
      const r = await m.call('connections.close', { id })
      if (r.closed) count++
    }
  } catch (e) {
    error.value = problem(e)
  } finally {
    message.value = tr('Завершено: ', 'Closed: ') + count
    busy.value = confirm.value = false
    selected.value = []
  }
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
    ><button v-if="selected.length" @click="confirm = true">
      {{ tr('Завершить', 'Close') }} · {{ selected.length }}
    </button>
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
    <input
      v-if="!compact && m.can('connections.close')"
      type="checkbox"
      v-model="selected"
      :value="f.id"
      :aria-label="f.id"
    />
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
      <button @click="detail = f">{{ tr('Снимок', 'Snapshot') }}</button>
      · {{ f.duration_ms / 1000 }} s · {{ f.wan }} · {{ f.state }} · {{ fmtBytes(f.bytes) }} ·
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
    <p>{{ detail.failure_action }} · {{ detail.reason }}</p>
    <p>{{ fmtBytes(detail.bytes) }} · {{ detail.duration_ms }} ms · {{ detail.state }}</p>
  </Sheet>
  <Sheet
    v-if="confirm"
    :title="tr('Завершить соединения?', 'Close connections?')"
    @close="!busy && (confirm = false)"
    >{{
      tr(
        'Необратимо. Правила не изменятся.',
        'Irreversible. Rules will not change.',
      )
    }}
    {{ selected.join(', ')
    }}<template #actions
      ><button class="danger" :disabled="busy" @click="close">
        {{ tr('Завершить', 'Close') }}
      </button></template
    ></Sheet
  >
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
