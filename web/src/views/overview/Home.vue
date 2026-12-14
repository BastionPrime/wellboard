<script setup lang="ts">
import { useManager } from '../../stores/manager'
import { tr } from '../../i18n'
import Flows from '../../components/Flows.vue'
const m = useManager()
</script>
<template>
  <p class="alert" v-if="m.status?.drift">
    {{ tr('Состояние отличается от профиля', 'Configuration drift') }} ·
    <RouterLink to="/profiles">{{ tr('Профили', 'Profiles') }}</RouterLink>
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
        ['connections', tr('Соединения', 'Connections'), m.status?.connections],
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
      <p v-for="w in m.active?.wan_bindings" :key="w.id">
        {{ w.interface }} · {{ w.id }}
      </p>
      <RouterLink to="/network">{{ tr('Привязки', 'Bindings') }}</RouterLink>
      <h3>Core</h3>
      {{ m.status?.core || '—' }} ·
      <RouterLink to="/system">{{ tr('Система', 'System') }}</RouterLink>
    </section>
  </div>
  <div class="row" v-if="m.active && !m.active.servers.length">
    <RouterLink class="card" to="/subscriptions"
      >+ {{ tr('Подписка', 'Subscription') }}</RouterLink
    ><RouterLink to="/servers">{{ tr('Серверы', 'Servers') }}</RouterLink>
  </div>
</template>
