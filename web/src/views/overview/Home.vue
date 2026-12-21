<script setup lang="ts">
import { useManager } from '../../stores/manager'
import { tr } from '../../i18n'
import Flows from '../../components/Flows.vue'
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { channelLabels } from './channels'

const m = useManager()
const now = ref(Date.now())
let timer = 0
onMounted(() => { timer = window.setInterval(() => { now.value = Date.now() }, 1000) })
onUnmounted(() => window.clearInterval(timer))
const channels = computed(() => {
  if (m.issue || !m.stamp || now.value - m.stamp > 8000 || (m.active && m.active.revision !== m.status?.revision)) return []
  return (m.status?.wan_channels ?? []).map(row => ({ ...row, labels: channelLabels(row) }))
})
</script>
<template>
  <p class="alert" v-if="m.status?.drift">
    {{ tr('Состояние отличается от профиля', 'Configuration drift') }} ·
    <RouterLink to="/profiles">{{ tr('Профили', 'Profiles') }}</RouterLink>
  </p>
  <p class="alert" role="status" v-if="m.active?.default_action?.kind === 'DIRECT' && !m.active.rules.length && !m.active.servers.length">
    {{ tr('Профиль DIRECT: трафик идёт напрямую. VPN-туннель не настроен.', 'DIRECT profile: traffic goes directly. No VPN tunnel is configured.') }}
  </p>
  <div class="grid">
    <RouterLink
      class="card"
      v-for="[url, name, value] in [
        [
          'profiles',
          tr('Активная ревизия', 'Active revision'),
          m.status?.revision,
        ],
        ['connections', tr('Соединения', 'Connections'), m.total],
        [
          'devices',
          tr('Устройства LAN', 'LAN devices'),
          m.active?.devices.length,
        ],
        [
          'servers',
          tr('Серверы профиля', 'Profile servers'),
          m.active?.servers.length,
        ],
      ]"
      :to="'/' + url"
      :key="url"
      >{{ name }}<strong class="metric">{{ value ?? '—' }}</strong></RouterLink
    >
    <section class="card wide">
      <h3>{{ tr('Наблюдаемые решения', 'Observed decisions') }}</h3>
      <Flows compact v-if="m.can('connections.list')" />
      <p v-else>{{ tr('Нет прав', 'Access denied') }}</p>
      <RouterLink to="/diagnostics"
        >{{ tr('Проверить маршрут', 'Explain route') }} →</RouterLink
      >
    </section>
    <section class="card">
      <h3>WAN</h3>
      <p v-if="!channels.length">{{ tr('Нет свежих данных о каналах', 'No recent uplink data') }}</p>
      <section v-for="row in channels" :key="row.network" class="uplink" :aria-label="row.network">
        <strong>{{ row.network }}</strong>
        <div>{{ tr('Интерфейс', 'Interface') }}: {{ row.labels.link }}</div>
        <div>{{ tr('Маршрут IPv4', 'IPv4 route') }}: {{ row.labels.route }}</div>
        <div :class="{ alert: row.tracking === 'offline' || row.tracking === 'disconnecting' }">mwan3: {{ row.labels.tracking }}</div>
      </section>
      <p v-if="channels.length"><small>{{ tr('mwan3 проверяет заданные адреса, а не все сайты.', 'mwan3 checks configured targets, not all sites.') }}</small></p>
      <RouterLink to="/network">{{ tr('Привязки', 'Bindings') }}</RouterLink>
      <h3>Core</h3>
      {{ '—' }} ·
      <RouterLink to="/system">{{ tr('Система', 'System') }}</RouterLink>
    </section>
  </div>
  <div class="row" v-if="m.active && !m.active.servers.length">
    <RouterLink class="card" to="/subscriptions"
      >+ {{ tr('Подписка', 'Subscription') }}</RouterLink
    ><RouterLink to="/servers">{{ tr('Серверы', 'Servers') }}</RouterLink>
  </div>
</template>

<style scoped>
.uplink { margin-block: 0.75rem; overflow-wrap: anywhere; }
</style>
