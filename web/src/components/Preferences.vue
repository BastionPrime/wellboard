<script setup lang="ts">
import { ref, watch } from 'vue'
import { getLocale, setLocale, tr } from '../i18n'
const theme = ref(document.documentElement.dataset.theme),
  lang = ref(getLocale())
watch(theme, (v) => {
  document.documentElement.dataset.theme = v
  localStorage.setItem('wb.theme', v || 'system')
})
watch(lang, (v) => {
  setLocale(v)
  localStorage.setItem('wb.lang', v)
})
</script>
<template>
  <label
    >{{ tr('Язык', 'Language')
    }}<select v-model="lang">
      <option value="ru">Русский</option>
      <option value="en">English</option>
    </select></label
  ><label
    >{{ tr('Тема', 'Theme')
    }}<select v-model="theme">
      <option value="system">{{ tr('Системная', 'System') }}</option>
      <option value="light">{{ tr('Светлая', 'Light') }}</option>
      <option value="dark">{{ tr('Тёмная', 'Dark') }}</option>
    </select></label
  >
</template>
