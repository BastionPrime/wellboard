<script setup lang="ts">
import { computed, ref, watch, onBeforeUnmount } from 'vue'
import {
  useRoute,
  useRouter,
  onBeforeRouteLeave,
  onBeforeRouteUpdate,
} from 'vue-router'
import { t, tr, getLocale } from '../../i18n'
import { usageSummary, expiryLabel } from './usage'
import type { SubscriptionCheck } from '../../v0'
import {
  NikkiRuleError,
  problem,
  useManager,
  type Entity,
  type Profile,
} from '../../stores/manager'
import { groupIndex, groupStrategies, setGroupMembers, setGroupStrategy, validGroupChoice, linkedGroupStrategies, setGroupSource, linkedGroupMembers,
  subscriptionDependents, validLinkedGroup, maxServerTags, validServerTag, updateTagGroups } from '../../groupMembers'
import { referencesActionChoice } from '../../features/routes/model'
import Sheet from '../../components/Sheet.vue'
const route = useRoute(),
  router = useRouter(),
  m = useManager()
const key = String(route.name)
  .replace('-', '_')
  .replace('network', 'wan_bindings') as
  | 'servers'
  | 'subscriptions'
  | 'server_groups'
  | 'devices'
  | 'device_groups'
  | 'wan_bindings'
const sub = key === 'subscriptions',
  server = key === 'servers',
  device = key === 'devices',
  group = key.endsWith('_groups'),
  sg = key === 'server_groups',
  wan = key === 'wan_bindings'
const rows = computed(() => m.profile?.[key] || []),
  field = sg ? 'server_ids' : 'device_ids'
const usageRows = computed(() => {
  const usage = new Map<string, ReturnType<typeof usageSummary> & { observed: number }>()
  if (!sub || !m.active || m.status?.revision !== m.active.revision || m.issue) return usage
  const confirmed = new Map(m.active.subscriptions.map(s => [s.id, s]))
  const current = new Map(rows.value.map(s => [s.id, s]))
  for (const info of m.status.subscription_usage ?? []) {
    const source = confirmed.get(info.id), row = current.get(info.id)
    if (source?.enabled && !source.unavailable && row?.enabled && !row.unavailable && row.url_ref === source.url_ref)
      usage.set(info.id, { ...usageSummary(info), observed: info.observed })
  }
  return usage
})
const checkRows = computed(() => {
  const checks = new Map<string, SubscriptionCheck>()
  if (!sub || !m.active || m.status?.revision !== m.active.revision || m.issue) return checks
  const confirmed = new Map(m.active.subscriptions.map(s => [s.id, s]))
  const current = new Map(rows.value.map(s => [s.id, s]))
  for (const check of m.status.subscription_checks ?? []) {
    const source = confirmed.get(check.id), row = current.get(check.id)
    if (source?.enabled && row?.enabled && row.auto_minutes && row.auto_minutes === source.auto_minutes && row.url_ref === source.url_ref)
      checks.set(check.id, check)
  }
  return checks
})
const checkLabels = computed<Record<SubscriptionCheck['result'], string>>(() => ({
  running: tr('Идёт проверка', 'Checking'),
  updated: tr('Обновлено', 'Updated'),
  unchanged: tr('Без изменений', 'No changes'),
  deferred: tr('Обновление отложено', 'Update deferred'),
  fetch_failed: tr('Не удалось получить подписку', 'Could not fetch subscription'),
  invalid: tr('Некорректные данные подписки', 'Invalid subscription data'),
  recovery: tr('Проверьте состояние сети', 'Check network state'),
  apply_failed: tr('Не удалось применить изменения', 'Could not apply changes'),
  expired: tr('Срок подписки истёк', 'Subscription expired'),
  revoked: tr('Подписка отозвана', 'Subscription revoked'),
  forbidden: tr('Провайдер отказал в доступе', 'Provider denied access'),
  not_found: tr('Подписка не найдена', 'Subscription not found'),
  empty: tr('Провайдер вернул пустой список', 'Provider returned an empty list'),
  too_large: tr('Превышен размер подписки', 'Subscription too large'),
  device_limit: tr('Достигнут лимит устройств', 'Device limit reached'),
  hwid_rejected: tr('Провайдер не принял HWID', 'Provider rejected HWID'),
}))
const dateFormat = computed(() => new Intl.DateTimeFormat(getLocale() === 'ru' ? 'ru-RU' : 'en-GB', {
  day: '2-digit', month: 'short', hour: '2-digit', minute: '2-digit', second: '2-digit',
}))
function checkTime(value?: number) {
  if (!value || !Number.isSafeInteger(value) || value < 0 || value > 8640000000000) return '—'
  return dateFormat.value.format(value * 1000)
}
const newSubscription = computed(() => sub && !active.value)
const canReplace = computed(() => secure && m.can('subscriptions.replace') && m.can('config.diff') && m.can('subscriptions.refresh') && m.can('config.save'))
const subscriptionURL = ref('')
const secure = window.location.protocol === 'https:'
const validURL = computed(() => {
  const raw = subscriptionURL.value.trim()
  if (!raw.startsWith('https://') || /[\s#]/.test(raw) || new TextEncoder().encode(raw).length > 8192) return false
  try {
    const u = new URL(raw)
    return !!u.hostname && !u.username && !u.password && u.port !== '0'
  } catch { return false }
})
const intervalChanged = computed(() => sub && !!active.value && (form.value?.auto_minutes || 0) !== (active.value.auto_minutes || 0))
const invalidInterval = computed(() => {
  const minutes = form.value?.auto_minutes
  return sub && !!active.value && minutes !== undefined && (!Number.isInteger(minutes) || minutes < 0 || minutes > 10080)
})
const canAdd = computed(() => m.can('config.save') && m.can('config.diff') && m.can('subscriptions.add'))
const editable = computed(
  () =>
    !wan && m.can('config.save') && (!sub || (newSubscription.value ? canAdd.value && secure : m.can('subscriptions.refresh'))),
)
const active = computed(() => rows.value.find((r) => r.id === route.params.id))
const form = ref<Entity>(),
  q = ref(''),
  search = ref(''),
  confirm = ref(''),
  dialog = ref(''),
  error = ref(''),
  result = ref(''),
  busy = ref(false),
  policy = ref(''),
  target = ref('')
const includes = (r: Entity, v: string) =>
  [
    r.name,
    r.id,
    r.type,
    r.interface,
    r.mac,
    r.ip,
    r.subscription_id,
    r.wan_binding_id,
  ]
    .join(' ')
    .toLowerCase()
    .includes(v.toLowerCase())
const filtered = computed(() => rows.value.filter((r) => includes(r, q.value)))
const memberOptions = computed(() => {
  const p = m.profile
  if (!p) return []
  if (!sg) return p.devices
  return [...p.servers, ...p.server_groups.filter(g => g.id !== form.value?.id)]
})
const members = computed(() => memberOptions.value.filter(r => includes(r, search.value)))
const memberNames = computed(() => new Map(memberOptions.value.map(x => [x.id, x.name])))
const groupSource = ref<'manual' | 'subscription' | 'tag'>('manual')
const linked = computed(() => sg && groupSource.value !== 'manual')
const subscriptions = computed(() => m.profile?.subscriptions ?? [])
const strategyOptions = computed(() => linked.value ? linkedGroupStrategies : groupStrategies)
const linkedMembers = computed(() => form.value && (form.value.subscription_id || form.value.tag)
  ? linkedGroupMembers(form.value, m.profile?.servers ?? []) : [])
const availableTags = computed(() => [...new Set(m.profile?.servers.flatMap(server => server.tags ?? []))].sort())
const groupEdit = computed(() => {
  if (!sg || !form.value) return undefined
  const item = { ...form.value }
  if (linked.value) setGroupMembers(item, linkedMembers.value)
  return item
})
const invalidGroup = computed(() => !!groupEdit.value && !!m.profile && !groupIndex(m.profile, groupEdit.value).valid())
const invalidLink = computed(() => linked.value && (!groupEdit.value ||
  (groupSource.value === 'tag' ? !groupEdit.value.tag : !groupEdit.value.subscription_id) ||
  !validLinkedGroup(groupEdit.value, m.profile?.servers ?? [], subscriptions.value)))
function changeGroupSource(event: Event) {
  if (!form.value || !sg) return
  const source = (event.target as HTMLSelectElement).value
  if (source === groupSource.value) return
  setGroupSource(form.value, null, m.profile?.servers ?? [])
  groupSource.value = source === 'subscription' || source === 'tag' ? source : 'manual'
}
const subscriptionID = computed({
  get: () => form.value?.subscription_id ?? '',
  set: (id: string) => {
    if (form.value && groupSource.value === 'subscription') setGroupSource(form.value, { subscription_id: id }, m.profile?.servers ?? [])
  },
})
const groupTag = computed({
  get: () => form.value?.tag ?? '',
  set: (tag: string) => {
    if (form.value && groupSource.value === 'tag') setGroupSource(form.value, { tag }, m.profile?.servers ?? [])
  },
})
const tagInput = ref('')
const tagError = computed(() => {
  const value = tagInput.value
  if (!value) return ''
  if (!validServerTag(value)) return 'serverTags.invalid'
  if (form.value?.tags?.includes(value)) return 'serverTags.duplicate'
  if ((form.value?.tags?.length ?? 0) >= maxServerTags) return 'serverTags.limit'
  return ''
})
const tagBlockers = computed(() => {
  const before = active.value, after = form.value, profile = m.profile
  if (!server || !before || !after || !profile) return []
  const servers = profile.servers.map(s => s.id === after.id ? after : s)
  return updateTagGroups(profile.server_groups, servers, before, after).blockers
})
function addServerTag() {
  if (!form.value || !tagInput.value || tagError.value) return
  form.value.tags = [...(form.value.tags ?? []), tagInput.value]
  tagInput.value = ''
}
function removeServerTag(tag: string) {
  if (!form.value) return
  const tags = form.value.tags?.filter(value => value !== tag)
  if (tags?.length) form.value.tags = tags
  else delete form.value.tags
}
const memberByID = computed(() => new Map(memberOptions.value.map(x => [x.id, x])))
function memberAvailability(id: string) {
  const member = memberByID.value.get(id)
  return member?.missing ? t('groups.memberMissing') : member?.disabled || member?.enabled === false ? t('groups.memberDisabled') : ''
}
const strategy = computed({
  get: () => form.value?.strategy ?? '',
  set: (value: string) => { if (form.value) setGroupStrategy(form.value, value) },
})
const memberIDs = computed({
  get: () => linked.value ? linkedMembers.value : form.value?.[field] ?? [],
  set: (ids: string[]) => {
    if (!form.value || linked.value) return
    if (sg) setGroupMembers(form.value, ids)
    else form.value.device_ids = ids
  },
})
const directMembers = computed(() => memberIDs.value.filter(id => memberNames.value.has(id)))
const selectedMember = computed({
  get: () => groupEdit.value?.selected_id ?? '',
  set: (id: string) => {
    if (!form.value || form.value.strategy !== 'select') return
    if (id && directMembers.value.includes(id)) form.value.selected_id = id
    else delete form.value.selected_id
  },
})
const dirty = computed(
  () =>
    !!form.value &&
    (JSON.stringify(groupEdit.value ?? form.value) !== JSON.stringify(active.value) ||
      (sg && groupSource.value !== sourceOf(active.value)) || !!(server && tagInput.value) ||
      !!policy.value || !!subscriptionURL.value.trim()),
)
const clone = <T,>(v: T): T => JSON.parse(JSON.stringify(v))
const uid = () => 'wb_' + crypto.getRandomValues(new Uint32Array(3)).join('_')
const deps = computed(() => {
  const p = m.profile,
    id = active.value?.id
  if (!id || !p) return []
  if (sub) return subscriptionDependents(id, p.servers, p.server_groups)
  return [
    ...p.rules,
    ...p.servers,
    ...p.device_groups,
    ...p.server_groups,
  ].filter(
    (x) =>
      x.action?.target_id === id ||
      (sg && referencesActionChoice(x, id)) ||
      x.failure?.target_id === id ||
      [x.server_ids, x.device_ids, x.device_group_ids].some((ids) =>
        ids?.includes(id),
      ),
  )
})
function sourceOf(row?: Entity) {
  return row?.tag ? 'tag' : row?.subscription_id ? 'subscription' : 'manual'
}
function open() {
  tagInput.value = ''
  subscriptionURL.value = ''
  form.value = active.value ? clone(active.value) : undefined
  groupSource.value = sg ? sourceOf(form.value) : 'manual'
  error.value = dialog.value = confirm.value = policy.value = target.value = ''
}
watch(active, open, { immediate: true })
function add() {
  error.value = subscriptionURL.value = ''
  groupSource.value = 'manual'
  form.value = {
    id: uid(),
    name: '',
    ...(group
      ? { [field]: [], ...(sg ? { strategy: 'fallback' } : {}) }
      : { enabled: true }),
  }
}
function close() {
  if (dirty.value) {
    dialog.value = 'discard'
    return
  }
  leave()
}
function leave() {
  subscriptionURL.value = ''
  form.value = undefined
  dialog.value = ''
  if (route.params.id) router.replace('/' + String(route.name))
}
function warn(event: BeforeUnloadEvent) {
  if (!dirty.value || !m.ready) return
  event.preventDefault()
  event.returnValue = true
}
window.addEventListener('beforeunload', warn)
onBeforeUnmount(() => window.removeEventListener('beforeunload', warn))
const guard = () =>
  !m.ready ||
  !dirty.value ||
  window.confirm(tr('Отменить ввод?', 'Discard edits?'))
onBeforeRouteLeave(guard)
onBeforeRouteUpdate(guard)
async function save() {
  if (!form.value || !m.profile || busy.value) return
  if (server && dialog.value !== 'delete' && (tagInput.value || tagBlockers.value.length)) return
  if (dialog.value !== 'delete' && (invalidInterval.value || (intervalChanged.value && subscriptionURL.value.trim()))) return
  if (sub && dialog.value !== 'delete' && (newSubscription.value || subscriptionURL.value.trim())) {
    const existing = active.value?.id
    if (existing && !canReplace.value) return
    const name = form.value.name.trim()
    if (!editable.value || !name || !validURL.value || name.includes('://')) return
    busy.value = true
    error.value = result.value = ''
    try {
      await m.saveSubscriptionURL(name, subscriptionURL.value.trim(), !!form.value.enabled, existing)
      leave()
      result.value = existing ? tr('Новая ссылка сохранена в черновик. Примените изменения перед обновлением серверов.', 'New URL saved to draft. Apply changes before refreshing servers.') : tr('Подписка добавлена в черновик. Примените его и нажмите «Обновить», чтобы загрузить серверы.',
        'Subscription added to draft. Apply it, then refresh to load servers.')
    } catch (e) {
      const code = e instanceof Error ? e.message : ''
      if (m.pendingRevision !== undefined) {
        leave()
        result.value = tr('Черновик сохранён. Повторяем чтение.', 'Draft saved. Retrying read.')
      } else if (code === 'subscription:duplicate') error.value = tr('Эта ссылка уже добавлена.', 'This URL has already been added.')
      else if (code === 'invalid') error.value = tr('Проверьте имя и HTTPS-ссылку.', 'Check the name and HTTPS URL.')
      else error.value = problem(e)
    } finally { busy.value = false }
    return
  }
  if (sub && dialog.value !== 'delete' && form.value.name.includes('://')) return
  const p: Profile = clone(m.profile),
    item = clone(groupEdit.value ?? form.value),
    i = p[key].findIndex((x) => x.id === item.id)
  if (dialog.value === 'delete') {
    if (i < 0 || confirm.value !== active.value?.name || deps.value.length)
      return
    p[key].splice(i, 1)
  } else {
    if (!item.name.trim() || invalidGroup.value || invalidLink.value) return
    if (server && !item.wan_binding_id) delete item.wan_binding_id
    if (i < 0) p[key].push(item)
    else p[key][i] = item
    if (device && policy.value) {
      const action = ['SERVER', 'GROUP'].includes(policy.value)
        ? { kind: policy.value, target_id: target.value }
        : { kind: policy.value }
      const priority = Math.max(0, ...p.rules.map((r) => r.priority || 0)) + 1
      p.rules.push({
        id: uid(),
        name: item.name,
        enabled: true,
        device_ids: [item.id],
        device_group_ids: [],
        ...{ service_ids: [] },
        priority,
        action,
        failure: { kind: 'BLOCK' },
      })
    }
  }
  busy.value = true
  error.value = ''
  try {
    if (server && dialog.value !== 'delete') await m.saveServer(m.profile, item)
    else await m.save(p)
    leave()
    result.value = tr('Сохранено в черновик', 'Saved to draft')
  } catch (e) {
    error.value = problem(e)
  } finally {
    busy.value = false
  }
}
const preview = ref<{ id: string; revision: number }>()
watch(() => [m.generation, m.profile?.revision], () => { preview.value = undefined })
async function importNikki() {
  const checked = preview.value
  if (!checked) return
  preview.value = undefined
  busy.value = true
  try {
    const added = await m.importNikki(checked.id, checked.revision)
    result.value = added
      ? tr(`В черновик добавлено: ${added}. Не применено.`, `Added to draft: ${added}. Not applied.`)
      : tr('Все источники уже есть.', 'All sources already present.')
  } catch (e) {
    result.value = problem(e) + ' ' + (m.pendingRevision !== undefined
      ? tr(`Импорт сохранён в черновике r${m.pendingRevision}. Повторяем чтение.`, `Imported into draft r${m.pendingRevision}. Retrying read.`)
      : tr('Обновите предпросмотр.', 'Refresh the preview.'))
  } finally {
    busy.value = false
  }
}
async function importRules() {
  const revision = m.profile?.revision
  if (!revision) return
  busy.value = true
  result.value = ''
  try {
    const count = await m.importNikkiRules(revision)
    result.value = tr(`В черновике: ${count} правил и действие по умолчанию. Сеть не изменена.`,
      `Draft: ${count} rules and the default action. Network unchanged.`)
  } catch (e) {
    if (e instanceof NikkiRuleError) {
      const reasons: Record<string, string> = {
        process: tr('Укажите имя процесса без пути и шаблонов.', 'Use a process name without paths or wildcards.'),
        target: tr('Не найден сервер или группа с таким именем.', 'No matching server or group.'),
        modifier: tr('Проверьте формат и модификаторы правила.', 'Check the rule format and modifiers.'),
        match: tr('В конце списка требуется одно правило MATCH.', 'The list must end with one MATCH rule.'),
        condition: tr('Проверьте тип условия и его значение.', 'Check the condition type and value.'),
      }
      result.value = tr(`Правило Nikki №${e.index}. ${reasons[e.reason]} Ничего не перенесено.`,
        `Nikki rule ${e.index}. ${reasons[e.reason]} Nothing imported.`)
      return
    }
    result.value = m.pendingRevision !== undefined
      ? tr('Черновик сохранён. Ожидаем повторного чтения.', 'Draft saved. Waiting to read it again.')
      : e instanceof Error && e.message === 'invalid'
        ? tr('Проверьте типы правил и совпадение имён серверов и групп. Набор не перенесён.',
          'Check rule types and server and group names. No rules imported.')
        : problem(e)
  } finally {
    busy.value = false
  }
}
async function previewNikki() {
  preview.value = undefined
  const revision = m.profile?.revision
  busy.value = true
  result.value = ''
  try {
    const { id, unique, skipped, names } = await m.call('subscriptions.preview_nikki')
    if (unique && id && revision && revision === m.profile?.revision) preview.value = { id, revision }
    result.value = [
      tr(`Уникальных источников: ${unique}`, `Unique sources: ${unique}`),
      names.join(', '),
      tr(`Пропущено файлов: ${skipped}`, `Skipped files: ${skipped}`),
      tr('Только просмотр. Ничего не сохранено.', 'Preview only. Nothing saved.'),
    ].filter(Boolean).join(' · ')
  } catch (e) {
    result.value = problem(e)
  } finally {
    busy.value = false
  }
}
async function check(id: string) {
  busy.value = true
  result.value = ''
  try {
    if (sub) {
      const count = await m.refreshSubscription(id)
      const unavailable = m.profile?.subscriptions.find(s => s.id === id)?.unavailable
      if (unavailable) {
        result.value = checkLabels.value[unavailable] + (count === null ? '' : tr('. Проверьте и примените черновик, чтобы исключить серверы из маршрутов.', '. Review and apply the draft to exclude these servers from routing.'))
        return
      }
      if (count === null) {
        result.value = tr('Проверено. Изменений в подписке нет.', 'Checked. No subscription changes.')
        return
      }
      result.value = tr(`В черновике активных серверов подписки: ${count}. Проверьте и примените изменения.`,
        `Enabled servers for this subscription in the draft: ${count}. Review and apply the changes.`)
    } else {
      const data = await m.task('servers.check', { id })
      result.value = id + ' · ' + data.delay_ms + ' ms'
      await m.refresh()
    }
  } catch (e) {
    const code = e instanceof Error ? e.message : ''
    if (sub && code === 'subscription:device_limit') result.value = tr('Достигнут лимит устройств подписки.', 'Subscription device limit reached.')
    else if (sub && code === 'subscription:hwid_rejected') result.value = tr('Провайдер не принял HWID роутера.', 'The provider rejected the router HWID.')
    else if (sub && m.pendingRevision !== undefined) result.value = tr('Черновик сохранён. Повторяем чтение.', 'Draft saved. Retrying read.')
    else if (sub && code === 'invalid') result.value = tr('Не удалось перенести серверы подписки. Проверьте формат и протоколы.', 'Could not import servers. Check subscription format and protocols.')
    else if (sub && code === 'unavailable') result.value = tr('Не удалось обновить подписку. Активный профиль не изменён.', 'Could not refresh the subscription. The active profile is unchanged.')
    else result.value = problem(e)
  } finally {
    busy.value = false
  }
}
function move(i: number) {
  if (!form.value || i < 1 || i >= memberIDs.value.length) return
  const ids = [...memberIDs.value]
  ids.splice(i - 1, 0, ...ids.splice(i, 1))
  setGroupMembers(form.value, ids)
}
</script>
<template>
  <div class="row">
    <label
      >{{ tr('Поиск по имени, адресу или ID', 'Search by name, address or ID')
      }}<input type="search" v-model="q" /></label
    ><button
      class="primary"
      v-if="m.profile && ((group && editable) || (sub && canAdd))"
      :disabled="busy || m.busy || (sub && (!secure || m.pendingRevision !== undefined))"
      :data-testid="sg ? 'server-group-add' : undefined"
      @click="add"
    >
      + {{ tr('Добавить', 'Add') }}</button
    ><button
      v-if="sub && m.can('subscriptions.preview_nikki')"
      :disabled="busy"
      @click="previewNikki"
    >
      {{ tr('Предпросмотр источников Nikki', 'Preview Nikki sources') }}
    </button>
    <RouterLink to="/changes">{{ tr('Черновик', 'Draft') }}</RouterLink>
  </div>
  <p v-if="sub && !secure" role="alert">{{ tr('Чтобы добавить ссылку, откройте LuCI по HTTPS.', 'Open LuCI over HTTPS to add a subscription URL.') }}</p>
  <p v-else-if="sub">{{ tr('При обновлении роутер отправляет провайдеру свой HWID. Ссылка не отображается после сохранения.',
    'Refresh sends the router HWID to the provider. Saved URLs are not displayed.') }}</p>
  <section class="card" v-if="sub && m.profile && m.can('rules.import_nikki') && m.can('config.save') && m.can('config.diff')">
    <strong>{{ tr('Правила маршрутизации Nikki', 'Nikki routing rules') }}</strong>
    <p v-if="m.profile.rules.length">{{ tr('В профиле уже есть правила. Импорт их не заменит.', 'Existing rules will not be overwritten.') }}</p>
    <template v-else>
      <p>{{ tr('Имена серверов и групп должны совпадать. Если хотя бы одно правило не поддерживается, импорт отменится целиком.',
        'Server and group names must match. One unsupported rule cancels the entire import.') }}</p>
      <button :disabled="busy || m.busy || !!form || m.pendingRevision !== undefined" @click="importRules">
        {{ tr('Перенести правила в черновик', 'Import rules into draft') }}
      </button>
    </template>
  </section>
  <p v-if="wan">
    {{
      tr(
        'Привязки профиля, не состояние каналов.',
        'Profile bindings, not live link status.',
      )
    }}
    <RouterLink to="/checks">{{ tr('Проверки', 'Checks') }}</RouterLink>
  </p>
  <p aria-live="polite">{{ result }}</p>
  <button
    v-if="sub && preview && m.can('subscriptions.import_nikki') && m.can('subscriptions.preview_nikki') && m.can('config.save') && m.can('config.diff')"
    class="primary"
    :disabled="busy || m.busy"
    @click="importNikki"
  >{{ tr('Импортировать в черновик', 'Import into draft') }}</button>
  <p v-if="!m.profile">{{ tr('Загрузка профиля', 'Loading profile') }}…</p>
  <p v-else-if="!filtered.length">
    {{ tr('Нет записей', 'No records') }}
    <button v-if="q" @click="q = ''">{{ tr('Сбросить', 'Reset') }}</button>
  </p>
  <article class="card" v-for="r in filtered" :key="r.id">
    <div class="row">
      <RouterLink :to="'/' + route.name!.toString() + '/' + r.id">{{
        r.name || r.interface
      }}</RouterLink
      ><code>{{ r.id }}</code
      ><span
        >{{ r.type }} {{ r.mac }} {{ r.ip }} {{ r.strategy }}
        {{ r[field]?.length }}</span
      ><span v-if="sub">{{ r.auto_minutes && r.enabled ? tr(`Каждые ${r.auto_minutes} мин`, `Every ${r.auto_minutes} min`) : tr('Автообновление выключено', 'Automatic refresh off') }}</span
      ><span v-if="sub && r.unavailable" class="alert">{{ checkLabels[r.unavailable] }} · {{ tr('Серверы исключены из профиля', 'Servers excluded from profile') }}</span
      ><span v-if="server && r.missing" class="alert">{{ tr('Нет в подписке', 'Missing from subscription') }}</span
      ><span v-if="r.disabled || r.enabled === false">{{
        tr('Отключён', 'Disabled')
      }}</span
      ><template v-if="server"
        ><RouterLink
          v-if="r.subscription_id"
          :to="'/subscriptions/' + r.subscription_id"
          >{{ r.subscription_id }}</RouterLink
        ><RouterLink to="/network">{{
          r.wan_binding_id || 'AUTO'
        }}</RouterLink></template
      >
      <button
        v-if="
          (server || (sub && m.can('config.save') && m.can('config.diff'))) &&
          m.can(server ? 'servers.check' : 'subscriptions.refresh') &&
          m.can('tasks.get')
        "
        :disabled="busy || m.busy || (sub && (!r.enabled || !m.active?.subscriptions.some(s => s.id === r.id && s.enabled && s.url_ref === r.url_ref && s.name === r.name && (s.auto_minutes || 0) === (r.auto_minutes || 0)) || m.pendingRevision !== undefined))"
        @click="check(r.id)"
      >
        {{ server ? tr('Проверить', 'Check') : tr('Обновить', 'Refresh') }}
      </button>
    </div>
    <template v-if="sub && r.enabled && !r.unavailable">
      <template v-for="usage in [usageRows.get(r.id)]" :key="'usage-' + r.id">
        <section v-if="usage" class="subscription-usage" :aria-label="tr('По данным провайдера', 'Provider data')">
          <div class="row">
            <strong>{{ tr('Использовано', 'Used') }}: {{ usage.used }}</strong>
            <span>{{ tr('Лимит', 'Limit') }}: {{ usage.limit }}</span>
            <span>{{ tr('Осталось', 'Remaining') }}: {{ usage.remaining }}</span>
            <span>{{ tr('Действует до', 'Expires') }}: {{ expiryLabel(r.expires_at) }}</span>
          </div>
          <small>{{ tr('Получено', 'Downloaded') }}: {{ usage.down }} · {{ tr('Отправлено', 'Uploaded') }}: {{ usage.up }} · {{ tr('Данные провайдера на', 'Provider data as of') }} {{ checkTime(usage.observed) }}</small>
        </section>
        <p v-else-if="r.expires_at">{{ tr('Действует до', 'Expires') }}: {{ expiryLabel(r.expires_at) }}</p>
      </template>
    </template>
    <template v-if="sub && r.auto_minutes && r.enabled">
      <template v-for="check in [checkRows.get(r.id)]" :key="r.id">
        <section v-if="check" class="auto-check" :aria-label="tr('Автоматические проверки', 'Automatic checks')">
          <strong :class="{ alert: !['updated', 'unchanged', 'running'].includes(check.result) }">{{ checkLabels[check.result] ?? tr('Нет данных', 'Unavailable') }}</strong>
          <div class="row">
            <span>{{ tr('Последняя попытка', 'Last attempt') }}: {{ checkTime(check.attempt) }}</span>
            <span>{{ tr('Последний успех', 'Last success') }}: {{ checkTime(check.success) }}</span>
            <span>{{ tr('Следующая проверка', 'Next check') }}: {{ checkTime(check.next) }}</span>
          </div>
        </section>
        <p v-else>{{ tr('Нет данных о проверках для этих настроек с момента запуска.', 'No check data for these settings since startup.') }}</p>
      </template>
    </template>
  </article>
  <Sheet
    v-if="form && m.profile"
    panel
    :locked="busy"
    :title="active?.name || form.interface || tr('Добавить', 'Add')"
    @close="close"
  >
    <code v-if="!newSubscription">{{ form.id }}</code>
    <p role="alert" v-if="error">{{ error }}</p>
    <template v-if="dialog === 'discard'"
      ><p>{{ tr('Отменить ввод?', 'Discard edits?') }}</p>
      <button @click="leave">{{ tr('Отбросить', 'Discard') }}</button></template
    >
    <template v-else-if="dialog === 'delete'"
      ><h3>{{ tr('Зависимости и удаление', 'Dependencies and deletion') }}</h3>
      <p v-if="deps.length" data-testid="inventory-delete-dependencies">
        {{ tr('Сначала замените ссылки', 'Replace references first') }}:
        {{ deps.map((x) => x.name).join(', ') }}
      </p>
      <label v-else
        >{{ tr('Введите имя', 'Enter name') }}: {{ active?.name
        }}<input v-model="confirm" /></label
    ></template>
    <fieldset v-else :disabled="!editable || busy">
      <label v-if="!wan"
        >{{ tr('Имя', 'Name') }}<input v-model="form.name" required
      /></label>
      <template v-if="sub"
        ><template v-if="!active || canReplace">
          <label>{{ active ? tr('Новая ссылка на подписку', 'New subscription URL') : tr('Ссылка на подписку', 'Subscription URL') }}
            <input type="password" v-model="subscriptionURL" inputmode="url" autocomplete="off" autocapitalize="off" spellcheck="false" placeholder="https://…" :required="!active" />
          </label>
          <p v-if="active">{{ tr('Оставьте поле пустым, чтобы сохранить текущую ссылку. Серверы и правила останутся на месте.', 'Leave blank to keep the current URL. Servers and rules are preserved.') }}</p>
          <p v-if="subscriptionURL && !validURL" role="alert">{{ tr('Нужна HTTPS-ссылка без логина, пароля и фрагмента #.', 'Use HTTPS without user credentials or a # fragment.') }}</p>
          <p v-if="form.name.includes('://')" role="alert">{{ tr('Укажите название, а не ссылку.', 'Enter a name, not a URL.') }}</p>
        </template><label
          ><input type="checkbox" v-model="form.enabled" />{{
            tr('Включена', 'Enabled')
          }}</label
        ><template v-if="active">
          <label>{{ tr('Автообновление, мин', 'Automatic refresh, min') }}
            <input type="number" min="0" max="10080" step="1" placeholder="0" v-model.number="form.auto_minutes" />
          </label>
          <p>{{ tr('0 — только вручную. После подтверждения настроек роутер проверит подписку и затем будет обновлять её с заданным интервалом. Изменения применяются автоматически после проверок.', '0 means manual only. After confirmation the router checks the subscription, then repeats at the selected interval. Changes apply automatically after checks.') }}</p>
          <p v-if="invalidInterval" role="alert">{{ tr('Введите целое число от 0 до 10080.', 'Enter a whole number from 0 to 10080.') }}</p>
          <p v-if="intervalChanged && subscriptionURL.trim()" role="alert">{{ tr('Сохраните новую ссылку и интервал по отдельности.', 'Save the new URL and interval separately.') }}</p>
        </template
        ></template
      >
      <template v-if="server"
        ><div>
          <label>{{ t('serverTags.label') }}
            <input data-testid="server-tag-input" v-model="tagInput" autocomplete="off" spellcheck="false" @keydown.enter.prevent="addServerTag" />
          </label>
          <button type="button" data-testid="server-tag-add" :disabled="!tagInput || !!tagError" @click="addServerTag">{{ t('serverTags.add') }}</button>
          <small>{{ t('serverTags.hint') }}</small>
          <p v-if="tagError" role="alert" data-testid="server-tag-error">{{ t(tagError) }}</p>
          <ul v-if="form.tags?.length">
            <li v-for="tag in form.tags" :key="tag" data-testid="server-tag" :data-tag="tag">
              {{ tag }} <button type="button" data-testid="server-tag-remove" @click="removeServerTag(tag)">{{ t('serverTags.remove', { tag }) }}</button>
            </li>
          </ul>
          <p v-for="{ group: dependency, reason } in tagBlockers" :key="dependency.id" role="alert" class="alert"
            data-testid="server-tag-blocker" :data-reason="reason">
            {{ t('serverTags.block.' + reason, { group: dependency.name || dependency.id }) }}
          </p>
        </div><p v-if="form.missing" class="alert">{{ tr('Сервер отсутствует в подписке. Когда он вернётся, будет действовать выбранная ниже настройка.', 'Server missing from subscription. The setting below will apply when it returns.') }}</p
        ><label
          ><input type="checkbox" v-model="form.disabled" />{{
            tr('Отключён', 'Disabled')
          }}</label
        ><label
          >WAN<select v-model="form.wan_binding_id">
            <option :value="undefined">AUTO · mwan3</option>
            <option
              v-for="w in m.profile.wan_bindings"
              :value="w.id"
              :key="w.id"
            >
              {{ w.interface }}
            </option>
          </select></label
        >
        <p class="alert" v-if="form.wan_binding_id">
          {{
            tr(
              'При потере закреплённого канала действует политика отказа каждого маршрута.',
              'Pinned link loss invokes each route’s failure policy.',
            )
          }}
        </p></template
      >
      <template v-if="sg">
        <label>{{ t('groups.source') }}
          <select data-testid="server-group-source" :value="groupSource" @change="changeGroupSource">
            <option value="manual">{{ t('groups.sourceManual') }}</option>
            <option value="subscription">{{ t('groups.sourceSubscription') }}</option>
            <option value="tag">{{ t('groups.sourceTag') }}</option>
          </select>
        </label>
        <template v-if="groupSource === 'subscription'">
          <label>{{ t('groups.sourceSubscription') }}
            <select data-testid="server-group-subscription" v-model="subscriptionID">
              <option value="">{{ t('groups.pickSubscription') }}</option>
              <option v-if="subscriptionID && !subscriptions.some(s => s.id === subscriptionID)" :value="subscriptionID">{{ t('groups.subscriptionMissing') }}</option>
              <option v-for="s in subscriptions" :key="s.id" :value="s.id">{{ s.name || s.id }}</option>
            </select>
          </label>
          <p>{{ t('groups.subscriptionMembersHint') }}</p>
          <p v-if="subscriptionID && !linkedMembers.length" role="alert" class="alert" data-testid="server-group-subscription-empty">{{ t('groups.subscriptionEmpty') }}</p>
        </template>
        <template v-if="groupSource === 'tag'">
          <label>{{ t('groups.sourceTag') }}
            <select data-testid="server-group-tag" v-model="groupTag">
              <option value="">{{ t('groups.pickTag') }}</option>
              <option v-if="groupTag && !availableTags.includes(groupTag)" :value="groupTag">{{ groupTag }}</option>
              <option v-for="tag in availableTags" :key="tag" :value="tag">{{ tag }}</option>
            </select>
          </label>
          <p>{{ t('groups.tagMembersHint') }}</p>
          <p v-if="!availableTags.length || (groupTag && !linkedMembers.length)" role="alert" class="alert" data-testid="server-group-tag-empty">{{ t('groups.tagEmpty') }}</p>
        </template>
        <label>{{ t('groups.type') }}
          <select data-testid="server-group-strategy" v-model="strategy">
            <option v-if="!strategyOptions.some(value => value === strategy)" :value="strategy">{{ strategy || '—' }}</option>
            <option v-for="value in strategyOptions" :key="value" :value="value">{{ t('groups.type.' + value) }}</option>
          </select>
        </label>
        <p v-if="linked && !strategyOptions.some(value => value === strategy)" role="alert" class="alert">{{ t(groupSource === 'tag' ? 'groups.tagStrategy' : 'groups.subscriptionStrategy') }}</p>
        <p v-else-if="strategy === 'url-test' || strategy === 'load-balance'" class="alert">{{ t('groups.standaloneUnsupported') }}</p>
        <template v-if="strategy === 'select'">
          <label>{{ t('groups.selectedMember') }}
            <select data-testid="server-group-selected" v-model="selectedMember" :disabled="!directMembers.length">
              <option value="">{{ t('groups.noSelection') }}</option>
              <option v-for="id in directMembers" :key="id" :value="id">{{ memberNames.get(id) }} · {{ id }}{{ memberAvailability(id) ? ' · ' + memberAvailability(id) : '' }}</option>
            </select>
          </label>
          <p v-if="!groupEdit?.selected_id || !validGroupChoice(groupEdit)" class="alert">{{ t(groupSource === 'tag' ? 'groups.tagChoice' : linked ? 'groups.subscriptionChoice' : 'groups.choiceRequired') }}</p>
        </template>
      </template>
      <template v-if="group && form[field]"
        ><h3>{{ tr('Состав', 'Members') }} · {{ memberIDs.length }}</h3>
        <p v-if="invalidGroup && (!linked || linkedMembers.length)" role="alert" class="alert">
          {{ form.server_ids?.length
            ? tr('Проверьте вложенные группы: цикл, повтор сервера, отсутствующий участник или более 16 уровней.', 'Check nested groups for cycles, repeated servers, missing members or more than 16 levels.')
            : tr('Выберите сервер или группу.', 'Select a server or group.') }}
        </p>
        <ol v-if="sg" data-testid="server-group-members">
          <li v-for="(id, i) in memberIDs" :key="id" data-testid="server-group-member" :data-member-id="id">
            {{ memberNames.get(id) || id }} <code v-if="linked">{{ id }}</code>
            <small v-if="memberAvailability(id)" class="alert" data-testid="server-group-member-status">{{ memberAvailability(id) }}</small>
            <button v-if="i" type="button" data-testid="server-group-member-up" @click="move(i)">
              ↑ {{ tr('Выше', 'Move up') }}
            </button>
          </li>
        </ol>
        <template v-if="!linked">
          <label
            >{{ tr('Поиск', 'Search')
            }}<input type="search" v-model="search" /></label
          ><label class="row" v-for="x in members" :key="x.id"
            ><input type="checkbox" :data-testid="sg ? 'server-group-manual-member' : undefined" v-model="memberIDs" :value="x.id" :disabled="sg && x.missing && !form[field]?.includes(x.id)" />{{
              x.name
            }}
            <span v-if="sg && x.missing">{{ tr('Нет в подписке', 'Missing from subscription') }}</span>
            <span v-if="sg && x.server_ids">{{ tr('Группа', 'Group') }}</span>
            · {{ x.id }}</label
          >
        </template></template
      >
      <template v-if="device"
        ><label
          >{{ tr('Добавить правило в конец', 'Append rule')
          }}<select v-model="policy" @change="target = ''">
            <option value="">—</option>
            <option
              v-for="k in ['SERVER', 'GROUP', 'MESH', 'BYPASS', 'BLOCK']"
              :key="k"
            >
              {{ k }}
            </option>
          </select></label
        ><select v-if="['SERVER', 'GROUP'].includes(policy)" v-model="target">
          <option
            v-for="r in policy === 'SERVER'
              ? m.profile.servers
              : m.profile.server_groups"
            :key="r.id"
            :value="r.id"
          >
            {{ r.name }}
          </option>
        </select>
        <p class="alert" v-if="policy === 'BYPASS'">
          {{
            tr(
              'VPN-ядро и Fake-IP не используются. Firewall и mwan3 продолжают работать.',
              'VPN core and Fake-IP are bypassed. Firewall and mwan3 remain active.',
            )
          }}
        </p></template
      >
    </fieldset>
    <p v-if="deps.length">
      {{ tr('Зависимости', 'References') }}:
      {{ deps.map((x) => x.id).join(', ') }}
    </p>
    <RouterLink
      v-if="(device || server) && m.can('connections.list')"
      to="/connections"
      @click="m.flowOffset = 0; m.filters = { [device ? 'device_id' : 'server_id']: form!.id }"
      >{{ tr('Соединения', 'Connections') }}</RouterLink
    >
    <template #actions
      ><button v-if="dialog" @click="dialog = ''">
        {{ tr('Назад', 'Back') }}</button
      ><template v-if="editable && dialog !== 'discard'"
        ><button
          v-if="active && !dialog && !device"
          class="danger"
          data-testid="inventory-delete"
          @click="dialog = 'delete'"
        >
          {{ tr('Удалить', 'Delete') }}</button
        ><button
          class="primary"
          :disabled="
            busy ||
            (dialog === 'delete'
              ? !!deps.length || confirm !== active?.name
              : invalidGroup || invalidLink || !dirty || (server && (!!tagInput || !!tagBlockers.length)) ||
                !form.name.trim() ||
                invalidInterval || !!(intervalChanged && subscriptionURL.trim()) ||
                (sub && (form.name.includes('://') || ((newSubscription || subscriptionURL.trim()) && !validURL))) ||
                (['SERVER', 'GROUP'].includes(policy) && !target))
          "
          data-testid="inventory-save"
          @click="save"
        >
          {{ tr('В черновик', 'Save draft') }}
        </button></template
      ></template
    ></Sheet
  >
</template>
