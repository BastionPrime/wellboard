<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useDraft } from './stores/draft'
import { useEditor } from './stores/editor'
import { useRoute } from 'vue-router'
import { pages, sections } from './router'
import { problem, useManager } from './stores/manager'
import { tr, t } from './i18n'
import Preferences from './components/Preferences.vue'
import Sheet from './components/Sheet.vue'
const m = useManager(),
  route = useRoute(),
  menu = ref(false),
  prefs = ref(false),
  now = ref(Date.now())
const draft = useDraft(), editor = useEditor()
watch([() => m.active, () => m.draft], ([active, saved]) => {
  if (!active) editor.$reset()
  draft.sync(active, saved)
}, { immediate: true })
function leave(ev: BeforeUnloadEvent) {
  if (draft.edited) {
    ev.preventDefault()
    ev.returnValue = ''
  }
}
const page = computed(() => pages.find((p) => p[0] === route.name))
const allowed = computed(
  () =>
    m.ready &&
    (route.meta.grant === 'session' || m.can(String(route.meta.grant))),
)
const tx = computed(() => m.tx)
const remaining = computed(() =>
  Math.max(
    0,
    Math.ceil((Date.parse(tx.value?.deadline || '') - now.value) / 1000),
  ),
)
const fresh = computed(() => !m.txError && !m.issue && now.value - m.txStamp < 4000)
watch(remaining, (n, old) => { if (!n && old > 0 && !document.hidden) poll() })
async function decide(action: 'abort' | 'confirm') {
  try { await m.changeNetwork(action) }
  catch (e) { if (m.ready) m.txError = problem(e) }
  finally { poll() }
}
let timer = 0,
  clock = 0,
  delay = 2000,
  running = false
async function poll() {
  clearTimeout(timer)
  if (document.hidden || !m.ready || running) return
  running = true
  try {
    await m.refresh()
    if (!m.txError) delay = 2000
  } catch (e) {
    if (m.ready) m.issue = problem(e)
  } finally {
    running = false
    if (m.ready && !document.hidden) timer = window.setTimeout(poll, delay)
    if (m.issue || m.txError) delay = Math.min(15000, delay * 2)
  }
}
function hide() {
  m.clear()
}
function show(e: PageTransitionEvent) {
  if (e.persisted) m.connect()
}
watch(
  () => route.fullPath,
  () => (menu.value = false),
)
watch(
  () => m.ready,
  () => {
    prefs.value = menu.value = false
    poll()
  },
)
onMounted(() => {
  poll()
  clock = window.setInterval(() => (now.value = Date.now()), 1000)
  document.addEventListener('visibilitychange', poll)
  window.addEventListener('beforeunload', leave)
  window.addEventListener('pagehide', hide)
  window.addEventListener('pageshow', show)
})
onUnmounted(() => {
  clearTimeout(timer)
  clearInterval(clock)
  document.removeEventListener('visibilitychange', poll)
  window.removeEventListener('beforeunload', leave)
  window.removeEventListener('pagehide', hide)
  window.removeEventListener('pageshow', show)
})
</script>
<template>
  <main v-if="!m.ready || !allowed || !page" class="gate card" role="alert">
    <strong>WellBoard / LuCI</strong>
    <h1>
      {{
        !m.ready
          ? m.session === 'denied' ? tr('Нет прав', 'Access denied') : m.session === 'expired' ? tr('Сеанс LuCI завершён', 'LuCI session expired') : m.session === 'offline' ? tr('LuCI недоступен', 'LuCI unavailable') : tr('Требуется сеанс LuCI', 'LuCI session required')
          : !page
            ? tr('Страница не найдена', 'Page not found')
            : tr('Нет прав', 'Access denied')
      }}
    </h1>
    <a href="/cgi-bin/luci/">LuCI ↗</a> ·
    <RouterLink v-if="m.ready" to="/settings">{{
      tr('Доступ', 'Access')
    }}</RouterLink><button v-else @click="m.connect">
      {{ tr('Повторить', 'Retry') }}
    </button>
  </main>
  <template v-else>
    <a
      class="skip"
      href="#content"
      @click.prevent="($refs.content as HTMLElement).focus()"
      >{{ tr('К содержимому', 'Skip navigation') }}</a
    >
    <aside :class="{ open: menu }" @keydown.esc="menu = false">
      <strong
        ><svg
          width="30"
          height="24"
          viewBox="0 0 30 24"
          stroke="currentColor"
          stroke-width="3"
          fill="none"
        >
          <path d="M2 3l6 17 7-14 7 14 6-17" />
        </svg>
        WellBoard</strong
      >
      <nav v-for="(section, i) in sections" :key="i">
        <RouterLink
          :to="'/' + pages.find((p) => p[3] === i)?.[0]"
          :class="{ selected: i === route.meta.section }"
          >{{ tr(section[0], section[1]) }}</RouterLink
        ><template v-if="i === route.meta.section && i !== 0"
          ><RouterLink
            v-for="p in pages.filter((p) => p[3] === i)"
            :key="p[0]"
            class="sub"
            :aria-current="p[0] === route.name ? 'page' : undefined"
            :to="'/' + p[0]"
            >{{ tr(p[1], p[2]) }}</RouterLink
          ></template
        >
      </nav>
    </aside>
    <button
      class="veil"
      v-if="menu"
      @click="menu = false"
      :aria-label="tr('Закрыть', 'Close')"
    />
    <div class="workspace">
      <header class="top">
        <button
          class="burger"
          @click="menu = true"
          :aria-label="tr('Меню', 'Menu')"
        >
          ☰</button
        ><span
          >Core · {{ '—' }} / r{{
            m.active?.revision ?? m.status?.revision ?? '—'
          }}</span
        ><RouterLink v-if="m.can('config.get')" to="/changes"
          >{{ tr('Изменения', 'Changes') }} {{ m.draft || draft.edited ? '•' : '' }}</RouterLink
        ><button @click="prefs = true">LuCI</button>
      </header>
      <div
        class="alert"
        role="alert"
        v-if="m.issue || (m.stamp && now - m.stamp > 4000)"
      >
        {{ m.issue }} · {{ tr('Данные устарели', 'Data stale') }}
        {{ m.stamp ? new Date(m.stamp).toLocaleTimeString() : '' }}
        <button @click="poll">{{ tr('Повторить', 'Retry') }}</button>
      </div>
      <div
        v-if="m.txError" class="alert" role="alert">{{ m.txError }} · {{ t('tx.unknown') }}</div>
      <div
        v-if="tx && !['COMMITTED', 'ROLLED_BACK'].includes(tx.state)"
        class="alert transaction row"
      >
        <strong>{{ tx.state }} · r{{ tx.revision }}</strong>
        <template v-if="tx.state === 'WAITING_CONFIRMATION'">
          {{ fresh ? t('tx.wait') : t('tx.unknown') }}
          <span v-if="fresh && remaining">{{ t('tx.remaining', {time:remaining}) }}</span>
          <button v-if="m.can('config.confirm')" class="primary" :disabled="!fresh || !remaining || m.busy" @click="decide('confirm')">{{ t('tx.confirm') }}</button>
          <button v-if="m.can('config.abort') && m.can('tasks.get')" :disabled="!fresh || m.busy" @click="decide('abort')">{{ t('tx.abort') }}</button>
        </template>
        <RouterLink to="/changes">{{
          tr('К изменениям', 'Review changes')
        }}</RouterLink>
      </div>
      <main ref="content" id="content" tabindex="-1">
        <h1>{{ tr(page[1], page[2]) }}</h1>
        <RouterView :key="route.meta.section === 2 ? 'editor' : String(route.name)" />
      </main>
    </div>
    <Sheet v-if="prefs" title="LuCI" @close="prefs = false"
      ><Preferences />
      <p>{{ m.grants.join(' · ') }}</p>
      <a href="/cgi-bin/luci/">LuCI ↗</a></Sheet
    ></template
  >
</template>
