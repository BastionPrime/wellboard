<script setup lang="ts">
import { onMounted, onBeforeUnmount, ref } from 'vue'
import { tr } from '../i18n'
defineProps<{ title: string; panel?: boolean; closeLabel?: string; locked?: boolean }>()
defineEmits<{ close: [] }>()
const el = ref<HTMLDialogElement>()
onMounted(() => el.value?.showModal())
onBeforeUnmount(() => el.value?.close())
</script>
<template>
  <dialog
    ref="el"
    :class="{ panel }"
    :aria-label="title"
    @cancel.prevent="!locked && $emit('close')"
  >
    <header>
      <h2>{{ title }}</h2>
      <button :disabled="locked" autofocus @click="$emit('close')">
        {{ closeLabel || tr('Отмена', 'Cancel') }}
      </button>
    </header>
    <div class="body"><slot /></div>
    <footer><slot name="actions" /></footer>
  </dialog>
</template>
