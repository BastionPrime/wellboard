<script setup lang="ts">
import { ref, watch, computed } from 'vue'
import { useManager, problem, type Flow } from '../stores/manager'
import { tr, fmtBytes } from '../i18n'
import Sheet from './Sheet.vue'
const props = defineProps<{ compact?: boolean }>(),
  m = useManager()
const list = ref<Flow[]>([]),
  paused = ref(false),
  offset = ref(0),
  message = ref(''),
  error = ref(''),
  selected = ref<string[]>([]),
  confirm = ref(false),
  busy = ref(false),
  loading = ref(false),
  time = ref('')
const limit = props.compact ? 5 : 50,
  filters = ref({ ...m.filters })
const fields = computed(() => ({
  device_id: tr('Устройство', 'Device'),
  server_id: tr('Сервер', 'Server'),
  rule_id: tr('Правило', 'Rule'),
  domain: tr('Домен', 'Domain'),
  ip: 'IP',
  protocol: tr('Протокол', 'Protocol'),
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
    const { connections } = await m.call<{ connections: Flow[] }>(
      'connections.list',
      { ...(props.compact ? {} : m.filters), offset: offset.value, limit },
    )
    const fresh = new Map(connections.slice(0, limit).map((f) => [f.id, f]))
    const keep: Flow[] = []
    for (const row of list.value) {
      const next = fresh.get(row.id)
      if (next) {
        keep.push(next)
        fresh.delete(row.id)
      }
    }
    list.value = keep.concat([...fresh.values()])
    time.value = new Date().toLocaleTimeString()
    error.value = ''
    selected.value = selected.value.filter((id) =>
      list.value.some((f) => f.id === id),
    )
  } catch (e) {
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
  offset.value = next
  selected.value = []
  list.value = []
  paused.value = false
  load()
}
function search() {
  m.filters = Object.fromEntries(
    Object.entries(filters.value).filter(([, v]) => v),
  )
  page(0)
}
async function close() {
  busy.value = true
  let count = 0
  try {
    for (const id of selected.value) {
      const r = await m.call<{ closed: boolean }>('connections.close', { id })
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
      }}<input type="search" v-model.trim="filters[key]" size="12" /></label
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
    <small>{{ time }} · {{ list.length }}</small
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
      {{ f.rule_name || f.rule_id || '—' }} → {{ f.server_id || '—' }} ·
      {{ f.failure_action }}</RouterLink
    >
    <div v-if="!compact">
      <code
        >{{ f.protocol }} IPv{{ f.family }} · {{ f.source_ip }}:{{
          f.source_port
        }}
        → {{ f.destination_ip }}:{{ f.destination_port }}</code
      >
      · {{ f.wan }} · {{ f.state }} · {{ fmtBytes(f.bytes) }} ·
      {{ fmtBytes(f.bytes_per_second) }}/s
    </div>
  </article>
  <div v-if="!compact" class="row">
    <button :disabled="!offset || loading" @click="page(offset - limit)">
      ←</button
    >{{ offset + 1 }}–{{ offset + list.length
    }}<button
      :disabled="list.length < limit || loading"
      @click="page(offset + limit)"
    >
      →
    </button>
  </div>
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
