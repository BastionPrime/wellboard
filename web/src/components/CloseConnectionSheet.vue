<script setup lang="ts">
import { tr } from '../i18n'
import Sheet from './Sheet.vue'
defineProps<{ id: string; protocol: 'tcp' | 'udp'; busy: boolean }>()
defineEmits<{ cancel: []; confirm: [id: string] }>()
</script>
<template>
  <Sheet :title="tr('Завершить соединение?', 'Close connection?')" :locked="busy" @close="$emit('cancel')">
    <code>{{ id }}</code>
    <p>{{ tr('Правила не изменятся.', 'Rules will not change.') }}</p>
    <p v-if="protocol === 'udp'">{{ tr('Это не блокировка: новые UDP-пакеты могут создать новый поток.', 'This does not block traffic: new UDP packets can create a new flow.') }}</p>
    <template #actions>
      <button class="danger" :disabled="busy" @click="$emit('confirm', id)">{{ tr('Завершить', 'Close') }}</button>
    </template>
  </Sheet>
</template>
