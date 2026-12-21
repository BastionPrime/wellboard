<script setup lang="ts">
import { computed } from 'vue'
import { tr } from '../i18n'
import { useManager } from '../stores/manager'
import Sheet from './Sheet.vue'

const m = useManager()
const open = computed(() => ['previewing', 'creating', 'done'].includes(m.setupPhase))
const plan = computed(() => (['previewing', 'creating'].includes(m.setupPhase) ? m.setupPreview : null))
async function confirmCreate() {
  try {
    await m.createFromSetup()
  } catch {
    /* the phase and the message are reflected in the store */
  }
}
</script>
<template>
  <Sheet
    v-if="open"
    :title="tr('Настройка WellBoard', 'WellBoard setup')"
    :close-label="tr('Закрыть', 'Close')"
    :locked="m.setupPhase === 'creating'"
    @close="m.closeSetup"
  >
    <template v-if="m.setupPhase === 'done'">
      <p role="status">
        {{
          tr(
            'Профиль создан по исходному плану. VPN пока не включён, правила остались прежними.',
            'The profile has been created from the initial plan. The VPN is still off; existing rules are kept.',
          )
        }}
      </p>
    </template>
    <template v-else-if="plan">
      <p>
        {{
          tr(
            'Проверьте параметры, предложенные роутером. Создание профиля не включает VPN и не меняет трафик.',
            'Review the parameters proposed by the router. Creating the profile does not enable the VPN and does not change traffic.',
          )
        }}
      </p>
      <dl class="plan">
        <dt>{{ tr('LAN-устройство', 'LAN device') }}</dt>
        <dd><code>{{ plan.lan }}</code></dd>
        <dt>{{ tr('WAN-сеть', 'WAN network') }}</dt>
        <dd><code>{{ plan.wan }}</code></dd>
        <template v-if="plan.wan2">
          <dt>{{ tr('Вторая WAN-сеть', 'Second WAN network') }}</dt>
          <dd><code>{{ plan.wan2 }}</code></dd>
        </template>
        <dt>{{ tr('Порт TProxy', 'TProxy port') }}</dt>
        <dd>{{ plan.port }}</dd>
        <dt>DNS</dt>
        <dd>{{ plan.dns ? tr('перехватывается', 'intercepted') : tr('не перехватывается', 'not intercepted') }}</dd>
        <dt>{{ tr('VPN', 'VPN') }}</dt>
        <dd>{{
          plan.ipv6
            ? tr('не включён (план IPv4 и IPv6)', 'not enabled (plan covers IPv4 and IPv6)')
            : tr('не включён (план только IPv4)', 'not enabled (plan covers IPv4 only)')
        }}</dd>
        <dt>{{ tr('Правила', 'Rules') }}</dt>
        <dd>{{ tr('останутся прежними', 'are kept') }}</dd>
      </dl>
      <p>
        {{
          tr(
            'Исходный профиль будет пустым (DIRECT): трафик и DNS останутся как сейчас, пока вы не включите VPN.',
            'The initial profile will be empty (DIRECT): traffic and DNS stay as they are until you enable the VPN.',
          )
        }}
      </p>
    </template>
    <p v-else role="status">{{ tr('Запрашиваю план сети…', 'Requesting the network plan…') }}</p>
    <template #actions>
      <template v-if="m.setupPhase === 'done'">
        <button class="primary" @click="m.closeSetup">{{ tr('Готово', 'Done') }}</button>
      </template>
      <template v-else-if="m.setupPhase === 'creating'">
        <button disabled>{{ tr('Создание…', 'Creating…') }}</button>
      </template>
      <template v-else>
        <button class="primary" :disabled="m.busy" @click="confirmCreate">
          {{ tr('Создать профиль', 'Create profile') }}
        </button>
        <button :disabled="m.busy" @click="m.closeSetup">
          {{ tr('Отмена', 'Cancel') }}
        </button>
      </template>
    </template>
  </Sheet>
</template>
<style scoped>
.plan {
  display: grid;
  grid-template-columns: auto 1fr;
  gap: 0.25rem 1rem;
  margin: 0;
}
.plan dt {
  font-weight: 600;
}
.plan dd {
  margin: 0;
}
</style>
