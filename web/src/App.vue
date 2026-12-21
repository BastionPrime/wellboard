<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { pages, sections } from './router'
import { problem, setupGate, shutdownProblem, startupProblem, useManager } from './stores/manager'
import { tr, t } from './i18n'
import Preferences from './components/Preferences.vue'
import SetupWizard from './components/SetupWizard.vue'
import Sheet from './components/Sheet.vue'
const m = useManager(),
  route = useRoute(),
  menu = ref(false),
  prefs = ref(false),
  confirmOn = ref(false),
  starting = ref(false),
  startError = ref(''),
  confirmOff = ref(false),
  stopping = ref(false),
  stopError = ref(''),
  now = ref(Date.now())
const page = computed(() => pages.find((p) => p[0] === route.name))
const gate = computed(() =>
  m.ready && m.setup && (!m.tx || ['COMMITTED', 'ROLLED_BACK'].includes(m.tx.state))
    ? setupGate(m.setup) : '',
)
const setupMsg = computed(() =>
  gate.value === 'unverified'
    ? tr('Отключение VPN не подтверждено.', 'VPN shutdown is not confirmed.')
    : gate.value === 'unconfigured'
    ? tr(
        'WellBoard ещё не настроен. VPN выключен.',
        'WellBoard is not configured yet. The VPN is off.',
      )
    : gate.value === 'off'
      ? tr(
          'WellBoard настроен, но VPN выключен.',
          'WellBoard is configured, but the VPN is disabled.',
        )
      : tr(
          'Не все службы WellBoard запущены. Проверьте их состояние.',
          'Not all WellBoard services are running. Check their status.',
        ),
)
const allowed = computed(
  () =>
    m.ready &&
    (route.meta.grant === 'session' || m.can(String(route.meta.grant))),
)
const canSetup = computed(
  () =>
    gate.value === 'unconfigured' &&
    m.hasSetupMethod('preview') &&
    m.hasSetupMethod('create') &&
    m.can('config.save'),
)
async function startSetup() {
  try {
    await m.openSetupWizard()
  } catch (e) {
    if (m.ready) m.setupError = problem(e)
  }
}
const showOff = computed(() => allowed.value && m.canDisableVpn() && !!m.setup &&
  !['unconfigured', 'off'].includes(setupGate(m.setup)))
async function enableVpn() {
  if (starting.value || !confirmOn.value) return
  starting.value = true
  startError.value = ''
  try {
    await m.enableVpn()
    confirmOn.value = false
  } catch (e) {
    if (!m.ready) return
    startError.value = startupProblem(e, m.setup)
  } finally {
    starting.value = false
    if (!gate.value) poll()
  }
}
async function disableVpn() {
  if (stopping.value || !confirmOff.value) return
  stopping.value = true
  stopError.value = ''
  try {
    await m.disableVpn()
    confirmOff.value = false
  } catch (e) {
    if (m.ready) stopError.value = shutdownProblem(e, m.setup)
  } finally {
    stopping.value = false
    if (!gate.value) poll()
  }
}
watch(() => m.generation, () => { confirmOn.value = false; startError.value = ''; confirmOff.value = false; stopError.value = '' })
const tx = computed(() => m.tx)
const remaining = computed(() =>
  Math.max(
    0,
    Math.ceil((Date.parse(tx.value?.deadline || '') - now.value) / 1000),
  ),
)
const fresh = computed(() => !m.txError && !m.issue && now.value - m.txStamp < 4000)
const dataStamp = computed(() => Math.max(m.stamp, m.progressStamp, m.tx?.state === 'WAITING_CONFIRMATION' ? m.txStamp : 0))
watch(remaining, (n, old) => { if (!n && old > 0 && !document.hidden) poll() })
async function decide(action: 'abort' | 'confirm') {
  try { await m.changeNetwork(action) }
  catch (e) { if (m.ready) m.txError = problem(e) }
  finally { poll() }
}
let timer = 0,
  clock = 0,
  delay = 2000,
  setupDelay = 2000,
  running = false,
  disposed = false
function scheduleSetup() {
  clearTimeout(timer)
  if (disposed || document.hidden || !m.ready || gate.value !== 'fault') return
  timer = window.setTimeout(async () => {
    if (disposed || document.hidden || !m.ready || gate.value !== 'fault') return
    if (!m.busy && !starting.value && !stopping.value && !confirmOff.value && !confirmOn.value) {
      setupDelay = Math.min(15000, setupDelay * 2)
      await checkSetup()
    } else scheduleSetup()
  }, setupDelay)
}
async function poll() {
  clearTimeout(timer)
  if (disposed || document.hidden || !m.ready || running) return
  if (gate.value) return scheduleSetup()
  setupDelay = 2000
  running = true
  try {
    await m.refresh()
    if (!m.txError) delay = 2000
  } catch (e) {
    if (m.ready) m.issue = problem(e)
  } finally {
    running = false
    if (!disposed && m.ready && !document.hidden) timer = window.setTimeout(poll, delay)
    if (m.issue || m.txError) delay = Math.min(15000, delay * 2)
  }
}
watch(gate, value => {
  if (value === 'fault') scheduleSetup()
  else setupDelay = 2000
})
function hide() {
  m.clear()
}
async function checkSetup() {
  clearTimeout(timer)
  try {
    await m.retrySetup()
  } catch (e) {
    if (m.ready) m.setupError = problem(e)
  }
  poll()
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
  window.addEventListener('pagehide', hide)
  window.addEventListener('pageshow', show)
})
onUnmounted(() => {
  disposed = true
  clearTimeout(timer)
  clearInterval(clock)
  document.removeEventListener('visibilitychange', poll)
  window.removeEventListener('pagehide', hide)
  window.removeEventListener('pageshow', show)
})
</script>
<template>
  <main
    v-if="!m.ready || !allowed || !page"
    class="gate card"
    role="alert"
  >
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
  <main
    v-else-if="gate"
    class="gate card"
    role="alert"
  >
    <strong>WellBoard / LuCI</strong>
    <h1>{{ setupMsg }}</h1>
    <p v-if="gate === 'unverified'">
      {{ tr('Возможно, службы ещё работают или остались сетевые правила. Проверьте состояние снова перед изменением маршрутов.', 'Services may still be running or network rules may remain. Check again before changing routes.') }}
    </p>
    <p v-if="gate === 'unconfigured'">
      {{ tr('Нет исходного профиля или сетевого плана.', 'The initial profile or network plan is missing.') }}
    </p>
    <p v-if="m.setupError" role="alert">{{ m.setupError }}</p>
    <button
      v-if="gate === 'unconfigured' && canSetup"
      class="primary"
      :disabled="m.busy"
      @click="startSetup"
    >
      {{ m.setupPhase === 'failed' ? tr('Показать настройку', 'Show setup') : tr('Настроить WellBoard', 'Set up WellBoard') }}
    </button>
    <button v-if="showOff" :disabled="m.busy" @click="confirmOff = true">
      {{ tr('Выключить VPN', 'Turn off VPN') }}
    </button>
    <button v-if="gate === 'off' && m.canEnableVpn()" class="primary" :disabled="m.busy" @click="confirmOn = true">
      {{ tr('Включить WellBoard', 'Start WellBoard') }}
    </button>
    <button :disabled="m.busy" @click="checkSetup">
      {{ tr('Проверить снова', 'Check again') }}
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
            m.status?.revision ?? '—'
          }}</span
        ><RouterLink v-if="m.can('config.get')" to="/changes"
          >{{ tr('Изменения', 'Changes') }} {{ m.draft ? '•' : '' }}</RouterLink
        ><button v-if="showOff" :disabled="m.busy" @click="confirmOff = true">
          {{ tr('Выключить VPN', 'Turn off VPN') }}
        </button><button @click="prefs = true">LuCI</button>
      </header>
      <div
        class="alert"
        role="alert"
        v-if="m.issue || (dataStamp && now - dataStamp > 4000)"
      >
        {{ m.issue }} · {{ tr('Данные устарели', 'Data stale') }}
        {{ dataStamp ? new Date(dataStamp).toLocaleTimeString() : '' }}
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
        <RouterView :key="String(route.name)" />
      </main>
    </div>
    <Sheet v-if="prefs" title="LuCI" @close="prefs = false"
      ><Preferences />
      <p>{{ m.grants.join(' · ') }}</p>
      <a href="/cgi-bin/luci/">LuCI ↗</a></Sheet
    ></template
  >
  <Sheet v-if="confirmOn && m.ready" :title="tr('Включить WellBoard?', 'Start WellBoard?')"
    :close-label="startError ? tr('Закрыть', 'Close') : undefined"
    :locked="starting" @close="confirmOn = false; startError = ''">
    <p>{{ tr('Роутер применит сохранённые правила для устройств локальной сети. Во время запуска связь может ненадолго прерваться.',
      'The router will apply saved rules to LAN devices. Connectivity may pause briefly during startup.') }}</p>
    <p>{{ tr('С пустым профилем DIRECT трафик идёт напрямую, без VPN-туннеля.',
      'An empty DIRECT profile routes traffic directly, without a VPN tunnel.') }}</p>
    <p v-if="startError" role="alert">{{ startError }}</p>
    <template #actions>
      <button class="primary" :disabled="starting || m.busy || !m.canEnableVpn()" @click="enableVpn">
        {{ starting ? tr('Проверяю запуск…', 'Checking startup…') : tr('Применить профиль и включить', 'Apply profile and start') }}
      </button>
    </template>
  </Sheet>
  <Sheet v-if="confirmOff && m.ready" :title="tr('Выключить VPN?', 'Turn off VPN?')"
    :locked="stopping" @close="confirmOff = false; stopError = ''">
    <p>{{ tr('WellBoard остановится для всех устройств. Трафик пойдёт по обычным маршрутам роутера без защиты VPN. Профиль сохранится.',
      'WellBoard will stop for all devices. Traffic will follow normal router routes without VPN protection. Your profile will be kept.') }}</p>
    <p v-if="stopError" role="alert">{{ stopError }}</p>
    <template #actions>
      <button class="primary" :disabled="stopping || m.busy || !showOff" @click="disableVpn">
        {{ stopping ? tr('Выключаю…', 'Stopping…') : tr('Выключить и восстановить маршруты', 'Turn off and restore routes') }}
      </button>
    </template>
  </Sheet>
  <SetupWizard />
</template>
