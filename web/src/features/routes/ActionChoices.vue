<script setup lang="ts">
import { computed } from 'vue'
import { tr } from '../../i18n'
import { useDraft } from '../../stores/draft'
import { actionChoiceInventory, actionChoiceKey, chooseActionServer, chooseRuleAction, validActionChoices, type Rule } from './model'

const props = defineProps<{ rule: Rule }>()
const d = useDraft()
const inventory = computed(() => actionChoiceInventory(d.profile))
const rows = computed(() => {
  const choices = props.rule.action_choices
  if (!Array.isArray(choices)) return []
  return choices.map((choice, index) => {
    const key = actionChoiceKey(choice)
    const group = choice?.kind === 'GROUP' ? d.profile.server_groups.find(g => g.id === choice.target_id) : undefined
    const mode = inventory.value.mode(choice)
    const valid = !!mode && choices.findIndex(a => actionChoiceKey(a) === key) === index
    const label = key === 'DIRECT' ? tr('DIRECT — напрямую, без VPN', 'DIRECT — directly, without VPN')
      : group ? `${group.name} · ${group.strategy === 'select'
        ? (group.subscription_id ? tr('ручной выбор из подписки', 'manual selection from subscription') : tr('ручной выбор', 'manual selection'))
        : group.strategy === 'fallback' && group.health_check ? tr('автоматически, с проверкой доступности', 'automatic, with health checks') : group.strategy ?? '—'}`
      : [choice?.kind, choice?.target_id].filter(Boolean).join(' ') || tr('Некорректный вариант', 'Invalid option')
    const servers = group?.strategy === 'select' ? (group.server_ids ?? []).flatMap(id => {
      const server = d.profile.servers.find(s => s.id === id)
      return server ? [server] : []
    }) : []
    return { key, index, group, mode, valid, label, servers }
  })
})
const active = computed(() => {
  const key = actionChoiceKey(props.rule.action)
  return key ? rows.value.find(r => r.key === key) : undefined
})
const actionLabel = computed(() => [props.rule.action.kind, props.rule.action.target_id].filter(Boolean).join(' ') || '—')
const invalid = computed(() => !validActionChoices(inventory.value, props.rule))
const manual = computed(() => rows.value.filter(r => r.servers.length && (r === active.value || !r.mode)))
function selectAction(event: Event) {
  const value = (event.target as HTMLSelectElement).value
  if (!value) return
  const row = rows.value[Number(value)]
  if (row?.valid) chooseRuleAction(inventory.value, props.rule, row.index)
}
function selectServer(index: number, event: Event) {
  const row = rows.value[index]
  const id = (event.target as HTMLSelectElement).value
  if (row?.group) chooseActionServer(d.profile, props.rule, row.group.id, id)
}
</script>

<template>
  <div>
    <label class="bar">
      {{ tr('Вариант маршрута', 'Route option') }}
      <select :value="active?.index ?? ''" :aria-invalid="invalid" @change="selectAction">
        <option v-if="!active" value="" disabled>{{ tr('Текущего варианта нет в списке:', 'Current option is not in the list:') }} {{ actionLabel }}</option>
        <option v-for="row in rows" :key="row.index" :value="row.index" :disabled="!row.valid">
          {{ row.label }}{{ row.valid ? '' : ` · ${tr('недоступно или некорректно', 'unavailable or invalid')}` }}
        </option>
      </select>
    </label>
    <small v-if="rows.some(row => row.key === 'DIRECT')">
      {{ tr('DIRECT отправляет трафик без VPN только при явном выборе этого варианта.', 'DIRECT sends traffic without VPN only when explicitly selected.') }}
    </small>
    <div v-for="row in manual" :key="row.index" class="bar">
      <label>
        {{ tr('Сервер группы', 'Server for group') }} «{{ row.group?.name }}»
        <select :value="row.group?.selected_id ?? ''" @change="selectServer(row.index, $event)">
          <option value="" disabled>{{ tr('Выберите сервер', 'Choose a server') }}</option>
          <option v-if="row.group?.selected_id && !row.servers.some(s => s.id === row.group?.selected_id)" :value="row.group.selected_id" disabled>
            {{ row.group.selected_id }} · {{ tr('недоступен для выбора', 'not available for selection') }}
          </option>
          <option v-for="s in row.servers" :key="s.id" :value="s.id" :disabled="!inventory.serverAvailable(s.id)">
            {{ s.name }}{{ inventory.serverAvailable(s.id) ? '' : ` · ${tr('недоступен', 'unavailable')}` }}
          </option>
        </select>
      </label>
      <small>{{ tr('Выбор сервера действует для всей группы.', 'The server selection applies to the whole group.') }}</small>
    </div>
    <div class="bar">
      {{ tr('При отказе', 'On failure') }}: <strong>BLOCK</strong>
      <span v-if="rule.failure.kind !== 'BLOCK'" class="warn">
        {{ tr('В профиле указано:', 'Profile specifies:') }} {{ rule.failure.kind }}
      </span>
    </div>
    <div v-if="invalid" class="warn" role="alert">
      {{ tr('Сохранение недоступно. Нужны 2–64 уникальных доступных варианта, включая группу с проверкой доступности, выбранный вариант из списка и отказ BLOCK.',
        'Cannot save. Use 2–64 unique available options, including a group with health checks, select an option from the list, and keep BLOCK on failure.') }}
      <ul v-if="rows.some(row => !row.valid)">
        <li v-for="row in rows.filter(row => !row.valid)" :key="row.index">{{ row.label }}</li>
      </ul>
    </div>
  </div>
</template>
