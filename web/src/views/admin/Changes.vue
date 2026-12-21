<script setup lang="ts">
import { useManager, problem } from '../../stores/manager'
import { useRoute } from 'vue-router'
import { computed, ref, watch } from 'vue'
import { t, tr } from '../../i18n'
const route = useRoute(),
  m = useManager(),
  message = ref('')
const pending = ref(false)
const schedules = computed(() => {
  const before = new Map(m.active?.subscriptions.map(s => [s.id, s.auto_minutes || 0]))
  return m.draft?.subscriptions.filter(s => (before.get(s.id) || 0) !== (s.auto_minutes || 0)) ?? []
})
const withdrawals = computed(() => {
  const previous = new Map(m.active?.subscriptions.map(s => [s.id, s.unavailable]))
  return m.draft?.subscriptions.filter(s => previous.get(s.id) !== s.unavailable) ?? []
})
const availability = computed(() => {
  const previous = new Map(m.active?.servers.map(s => [s.id, s.missing]))
  return m.draft?.servers.filter(s => previous.has(s.id) && !!previous.get(s.id) !== !!s.missing) ?? []
})
watch(() => m.draft, () => { message.value = '' })
async function run(action: 'validate' | 'apply' | 'cancel') {
  if (!m.draft || pending.value) return
  pending.value = true
  message.value = ''
  try {
    if (action === 'validate') {
      await m.validateDraft()
      message.value = tr('Проверено', 'Validated')
    } else if (action === 'cancel') await m.cancelDraft()
    else await m.changeNetwork('apply')
  } catch (e) {
    message.value = problem(e)
  } finally { pending.value = false }
}
</script>
<template>
  <section class="card" v-if="route.name === 'changes'">
    <p v-if="!m.draft">
      {{ tr('Нет локальных изменений', 'No local changes') }}
    </p>
    <template v-else
      ><p>r{{ m.active?.revision }} → r{{ m.draft.revision }}</p>
      <p
        v-for="key in [
          'subscriptions',
          'servers',
          'server_groups',
          'devices',
          'device_groups',
          'rules',
        ] as const"
        :key="key"
      >
        {{ key }} · {{ m.active?.[key].length }} → {{ m.draft[key].length }}
      </p>
      <p v-for="s in schedules" :key="s.id">{{ s.name }} — {{ s.auto_minutes ? tr(`Автообновление каждые ${s.auto_minutes} мин`, `Automatic refresh every ${s.auto_minutes} min`) : tr('Автообновление выключено', 'Automatic refresh off') }}</p>
      <p v-for="s in withdrawals" :key="'access-' + s.id" :class="{ alert: s.unavailable }">
        {{ s.name }} — {{ s.unavailable === 'expired' ? tr('Срок подписки истёк', 'Subscription expired') :
          s.unavailable === 'revoked' ? tr('Подписка отозвана', 'Subscription revoked') : tr('Подписка восстановлена', 'Subscription restored') }}
      </p>
      <p v-for="s in availability" :key="s.id" :class="{ alert: s.missing }">
        {{ s.name }} — {{ s.missing ? tr('Нет в подписке', 'Missing from subscription') :
          s.disabled ? tr('Вернулся, отключён вручную', 'Returned, manually disabled') : tr('Вернулся в подписку', 'Returned to subscription') }}
      </p>
      <p v-if="m.draftGroupsNeedingChoice.length" role="alert" class="alert">
        {{ t('groups.choiceRequired') }}
        <RouterLink v-for="g in m.draftGroupsNeedingChoice" :key="g.id" :to="{ name: 'server-groups', params: { id: g.id } }">
          {{ g.name || g.id }}
        </RouterLink>
      </p>
      <button v-if="m.can('config.validate')" :disabled="pending || m.busy || !!m.draftGroupsNeedingChoice.length" @click="run('validate')">
        {{ tr('Проверить', 'Validate') }}
      </button>
      <button v-if="m.can('config.apply') && m.can('tasks.get') && m.can('config.transaction')" class="primary"
        :disabled="pending || !m.stable || m.validated !== m.draft || !!m.draftGroupsNeedingChoice.length" @click="run('apply')">
        {{ tr('Применить черновик', 'Apply draft') }}
      </button>
      <button v-if="m.can('config.cancel') && m.can('config.transaction')" :disabled="pending || !m.stable" @click="run('cancel')">
        {{ tr('Отменить черновик', 'Discard draft') }}
      </button>
      {{ message }}</template
    >
  </section>
  <template v-else-if="route.name === 'routes/table'"
    ><article
      class="card"
      v-for="r in m.profile?.rules.filter(
        (x) => !route.params.id || route.params.id === x.id,
      )"
      :key="r.id"
    >
      #{{ r.priority }} {{ r.name }} · {{ r.id }} → {{ r.action?.kind }}
      {{ r.action?.target_id }} · {{ r.failure?.kind }}
    </article></template
  >
  <p v-else>{{ tr('Редактор не подключён', 'Editor not connected') }}</p>
</template>
