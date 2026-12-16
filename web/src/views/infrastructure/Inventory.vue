<script setup lang="ts">
import { computed, ref, watch, onBeforeUnmount } from 'vue'
import {
  useRoute,
  useRouter,
  onBeforeRouteLeave,
  onBeforeRouteUpdate,
} from 'vue-router'
import { tr } from '../../i18n'
import {
  NikkiRuleError,
  problem,
  useManager,
  type Entity,
  type Profile,
} from '../../stores/manager'
import { groupIndex } from '../../groupMembers'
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
const editable = computed(
  () =>
    !wan && m.can('config.save') && (!sub || m.can('subscriptions.refresh')),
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
const invalidGroup = computed(() => sg && !!form.value && !!m.profile && !groupIndex(m.profile, form.value).valid())
const dirty = computed(
  () =>
    !!form.value &&
    (JSON.stringify(form.value) !== JSON.stringify(active.value) ||
      !!policy.value),
)
const clone = <T,>(v: T): T => JSON.parse(JSON.stringify(v))
const uid = () => 'wb_' + crypto.getRandomValues(new Uint32Array(3)).join('_')
const deps = computed(() => {
  const p = m.profile,
    id = active.value?.id
  if (!id || !p) return []
  return [
    ...p.rules,
    ...p.servers,
    ...p.device_groups,
    ...p.server_groups,
  ].filter(
    (x) =>
      x.action?.target_id === id ||
      x.failure?.target_id === id ||
      x.subscription_id === id ||
      [x.server_ids, x.device_ids, x.device_group_ids].some((ids) =>
        ids?.includes(id),
      ),
  )
})
function open() {
  form.value = active.value ? clone(active.value) : undefined
  error.value = dialog.value = confirm.value = policy.value = target.value = ''
}
watch(active, open, { immediate: true })
function add() {
  form.value = {
    id: uid(),
    name: '',
    ...(group
      ? { [field]: [], ...(sg ? { strategy: 'fallback' } : {}) }
      : { enabled: true, url_ref: '' }),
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
  const p: Profile = clone(m.profile),
    item = clone(form.value),
    i = p[key].findIndex((x) => x.id === item.id)
  if (dialog.value === 'delete') {
    if (i < 0 || confirm.value !== active.value?.name || deps.value.length)
      return
    p[key].splice(i, 1)
  } else {
    if (!item.name.trim() || invalidGroup.value) return
    if (sub && (!item.url_ref || item.url_ref.includes('://'))) {
      error.value = tr('Нужна ссылка на секрет Manager, не URL', 'Use a Manager secret reference, not a URL')
      return
    }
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
    await m.save(p)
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
  try {
    const data = await m.task(
      server ? 'servers.check' : 'subscriptions.refresh',
      { id },
    )
    result.value =
      id +
      ' · ' +
      ('delay_ms' in data
        ? data.delay_ms + ' ms'
        : tr('Выполнено', 'Completed'))
    await m.refresh()
  } catch (e) {
    result.value = problem(e)
  } finally {
    busy.value = false
  }
}
function move(ids: string[], i: number) {
  ids.splice(i - 1, 0, ...ids.splice(i, 1))
}
</script>
<template>
  <div class="row">
    <label
      >{{ tr('Поиск по имени, адресу или ID', 'Search by name, address or ID')
      }}<input type="search" v-model="q" /></label
    ><button
      class="primary"
      v-if="editable && (group || sub) && m.profile"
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
  <p v-if="sub || server">
    {{
      tr(
        'Manager v0 принимает только ссылки на сохранённые секреты. Ручной ввод URL и смена HWID недоступны.',
        'Manager v0 accepts stored secret references only. Manual URL entry and HWID changes are unavailable.',
      )
    }}
  </p>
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
          (sub || server) &&
          m.can(server ? 'servers.check' : 'subscriptions.refresh') &&
          m.can('tasks.get')
        "
        :disabled="busy"
        @click="check(r.id)"
      >
        {{ server ? tr('Проверить', 'Check') : tr('Обновить', 'Refresh') }}
      </button>
    </div>
  </article>
  <Sheet
    v-if="form && m.profile"
    panel
    :title="active?.name || form.interface || tr('Добавить', 'Add')"
    @close="close"
  >
    <code>{{ form.id }}</code>
    <p role="alert" v-if="error">{{ error }}</p>
    <template v-if="dialog === 'discard'"
      ><p>{{ tr('Отменить ввод?', 'Discard edits?') }}</p>
      <button @click="leave">{{ tr('Отбросить', 'Discard') }}</button></template
    >
    <template v-else-if="dialog === 'delete'"
      ><h3>{{ tr('Зависимости и удаление', 'Dependencies and deletion') }}</h3>
      <p v-if="deps.length">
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
        ><label v-if="!active"
          >{{ tr('ID секрета Manager (не URL)', 'Manager secret ID (not URL)') }}<input type="password" v-model="form.url_ref" autocomplete="off" /></label
        ><label
          ><input type="checkbox" v-model="form.enabled" />{{
            tr('Включена', 'Enabled')
          }}</label
        ></template
      >
      <template v-if="server"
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
      <template v-if="group && form[field]"
        ><h3>{{ tr('Состав', 'Members') }} · {{ form[field]?.length }}</h3>
        <p v-if="invalidGroup" role="alert" class="alert">
          {{ form.server_ids?.length
            ? tr('Проверьте вложенные группы: цикл, повтор сервера, отсутствующий участник или более 16 уровней.', 'Check nested groups for cycles, repeated servers, missing members or more than 16 levels.')
            : tr('Выберите сервер или группу.', 'Select a server or group.') }}
        </p>
        <ol v-if="sg">
          <li v-for="(id, i) in form.server_ids" :key="id">
            {{ memberNames.get(id) || id }}
            <button v-if="i" @click="move(form.server_ids!, i)">
              ↑ {{ tr('Выше', 'Move up') }}
            </button>
          </li>
        </ol>
        <label
          >{{ tr('Поиск', 'Search')
          }}<input type="search" v-model="search" /></label
        ><label class="row" v-for="x in members" :key="x.id"
          ><input type="checkbox" v-model="form[field]" :value="x.id" />{{
            x.name
          }}
          <span v-if="sg && x.server_ids">{{ tr('Группа', 'Group') }}</span>
          · {{ x.id }}</label
        ></template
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
          @click="dialog = 'delete'"
        >
          {{ tr('Удалить', 'Delete') }}</button
        ><button
          class="primary"
          :disabled="
            busy ||
            (dialog === 'delete'
              ? !!deps.length || confirm !== active?.name
              : invalidGroup || !dirty ||
                !form.name.trim() ||
                (sub &&
                  !active &&
                  !/^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$/.test(
                    form.url_ref || '',
                  )) ||
                (['SERVER', 'GROUP'].includes(policy) && !target))
          "
          @click="save"
        >
          {{ tr('В черновик', 'Save draft') }}
        </button></template
      ></template
    ></Sheet
  >
</template>
