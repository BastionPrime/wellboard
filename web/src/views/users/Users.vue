<script setup lang="ts">
import { ref } from 'vue'
import { useManager } from '../../stores/manager'
import { tr } from '../../i18n'
const m = useManager(),
  query = ref('')
</script>
<template>
  <p>
    {{
      tr(
        'Работа по URL. Данные пользователей не подключены. Источник: подписки профиля.',
        'URL mode. User data is not connected. Source: profile subscriptions.',
      )
    }}
  </p>
  <label
    >{{ tr('Поиск', 'Search') }}<input type="search" v-model="query" /></label
  ><RouterLink
    v-for="s in m.profile?.subscriptions.filter((s) =>
      s.name.toLowerCase().includes(query.toLowerCase()),
    )"
    class="card"
    :to="'/subscriptions/' + s.id"
    :key="s.id"
    >{{ s.name }} ·
    {{
      s.enabled ? tr('Включена', 'Enabled') : tr('Отключена', 'Disabled')
    }}</RouterLink
  ><RouterLink to="/subscriptions">{{
    tr('Все подписки', 'All subscriptions')
  }}</RouterLink>
</template>
