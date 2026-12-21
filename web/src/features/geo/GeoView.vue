<script setup lang="ts">
import { computed, inject, ref } from 'vue'
import { useDraft } from '../../stores/draft'
import { uid, copy, node, rule, isImportedRuleSet, type Source } from '../routes/model'
import { problem, useManager } from '../../stores/manager'
import Target from '../routes/Target.vue'
import { managerKey, fault } from '../changes/manager'
import { t } from '../routes/i18n'
const props = defineProps<{ live?: boolean }>()
const manager = useManager()
const d = useDraft(),
  api = inject(managerKey, null),
  tab = ref('mapping'),
  country = ref(''),

  query = ref(''),
  message = ref(''),
  matches = ref<{ value: string; source: string; version: string }[]>(),
  busy = ref(false)
const refreshing = ref('')
const refreshResult = ref('')
const refreshError = ref<unknown>()
const canRefresh = computed(() => props.live && manager.canRefreshRuleSet)
const activeEditor = computed(() => manager.active && d.base.id === manager.active.id &&
  d.base.revision === manager.active.revision)
const refreshBlocked = computed(() => !activeEditor.value || d.dirty || manager.ruleSetRefreshBlocked)
async function refreshRuleSet(s: Source) {
  if (!canRefresh.value || refreshing.value || refreshBlocked.value || !isImportedRuleSet(s)) return
  refreshing.value = s.id
  refreshResult.value = ''
  refreshError.value = undefined
  try {
    const updated = await manager.refreshRuleSet(s.id, d.base.revision)
    refreshResult.value = updated ? (d.dirty ? 'rulesetUpdatedDirty' : 'rulesetUpdated') : 'rulesetUnchanged'
  } catch (e) {
    refreshError.value = e
  } finally {
    refreshing.value = ''
  }
}
function policy(){
  const all=d.profile.geography ??= []
  all.push({id:uid(),countries:{},default:{kind:'BLOCK'}})
}
async function register(s:Source,ev:Event){
  const input=ev.target as HTMLInputElement
  const url=input.value.trim()
  input.value=''
  if(!api?.registerSource || busy.value || !url) return
  busy.value=true
  try {
    const result=await api.registerSource(url)
    s.url_ref=result.url_ref
    message.value=''
  } catch(e){ message.value=fault(e) } finally {busy.value=false}
}
function source() {
  d.profile.rule_sources.push({
    id: uid(),
    name: '',
    kind: 'GeoIP',
    enabled: true,
    url_ref: '',
    auto: true,
    zone: 'UTC',
    time: '03:00',
    days: [1, 2, 3, 4, 5, 6, 7],
  })
}
async function request(s?: Source, schedule = false) {
  if (busy.value) return
  busy.value = true
  message.value = ''
  matches.value = undefined
  try {
    if (!s) matches.value = await api!.lookup!(tab.value, query.value)
    else if (schedule) {
      const before = JSON.stringify(s),
        next = await api!.schedule!(copy(s))
      if (before === JSON.stringify(s)) message.value = t('next') + ': ' + next
    } else message.value = await api!.refresh!(s.id)
  } catch (e) {
    message.value = fault(e)
  } finally {
    busy.value = false
  }
}
function use(v: string) {
  const r = rule(Math.max(0, ...d.profile.rules.map((x) => x.priority)) + 10)
  r.condition = node(tab.value === 'GeoIP' ? 'geoip' : 'geosite', v)
  r.name = v
  d.profile.rules.push(r)
  message.value = r.id
}
</script>
<template>
  <section class="wb8">
    <h2>GeoIP / GeoSite</h2>
    <div class="bar">
      <button
        v-for="k in ['mapping', 'GeoIP', 'GeoSite', 'sources']"
        :key="k"
        :aria-pressed="tab === k"
        :disabled="busy"
        @click="
          tab = k;
          matches = undefined;
          message = ''
        "
      >
        {{ t(k) }}
      </button>
    </div>
    <template v-if="tab === 'mapping'"
      ><button @click="policy">+ GEO_AUTO</button>
      <article v-for="g in d.profile.geography" :key="g.id">
        <b>{{g.id}}</b>
        <div class="bar">{{t('unknown')}} <Target :a="g.default" :choices="['SERVER','GROUP','MESH','BLOCK','DIRECT']"/></div>
        <div v-for="(action,code) in g.countries" :key="code" class="bar">
          {{String(code).toUpperCase()}} <Target :a="action" :choices="['SERVER','GROUP','MESH','BLOCK','DIRECT']"/>
          <button @click="delete g.countries[code]">{{t('remove')}}</button>
        </div>
        <div class="bar"><input v-model="country" maxlength="2" placeholder="DE" :aria-label="t('country')"/>
          <button :disabled="!/^[a-zA-Z]{2}$/.test(country) || !!g.countries[country.toLowerCase()]" @click="g.countries[country.toLowerCase()]={kind:'BLOCK'}; country=''">+ {{t('mapping')}}</button>
          <button @click="d.profile.geography=d.profile.geography?.filter(x=>x.id!==g.id)">{{t('remove')}}</button>
        </div>
      </article>
      <h3>GEO_AUTO · {{ t('failure') }}</h3>
      <p
        v-for="r in d.profile.rules.filter((x) => x.action.kind === 'GEO_AUTO')"
        :key="r.id"
      >
        {{ r.name }} · {{ r.failure.kind }} {{ r.failure.target_id }}
        {{ r.failure.final }}
      </p></template
    >
    <template v-else-if="tab === 'sources'"
      ><button @click="source">+ {{ t('sources') }}</button>
      <p v-if="canRefresh && (d.dirty || manager.draft || manager.pendingRevision !== undefined) && d.profile.rule_sources.some(isImportedRuleSet)">
        {{ t('rulesetCleanRequired') }}
      </p>
      <article v-for="s in d.profile.rule_sources" :key="s.id">
        <div v-if="isImportedRuleSet(s)" class="bar">
          <b>{{ s.name }}</b> <small>{{ s.kind }}</small>
          <button v-if="canRefresh" :disabled="!!refreshing || refreshBlocked" @click="refreshRuleSet(s)">
            {{ t(refreshing === s.id ? 'rulesetRefreshing' : 'rulesetRefresh') }}
          </button>
        </div>
        <template v-else>
          <div class="bar">
            <label
              ><input type="checkbox" v-model="s.enabled" />{{
                t('enabled')
              }}</label
            ><input v-model="s.name" :placeholder="t('name')" /><select
              v-model="s.kind"
              aria-label="GeoIP/GeoSite"
            >
              <option>GeoIP</option>
              <option>GeoSite</option></select
            ><input v-if="api?.registerSource" type="password" autocomplete="off" placeholder="HTTPS URL" :disabled="busy" @change="register(s,$event)" />
            <input v-else :value="s.url_ref" placeholder="URL ref" @change="s.url_ref=($event.target as HTMLInputElement).value.match(/^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$/)?.[0] ?? ''" />
            <small v-if="!api?.registerSource || !api?.schedule">{{t('unsupported')}}</small><small
              >{{ s.version }} · {{ s.last }}</small
            ><button
              :disabled="
                busy ||
                !api?.refresh ||
                !d.base.rule_sources.some((x) => x.id === s.id)
              "
              @click="request(s)"
            >
              {{ t('refresh') }}
            </button>
          </div>
          <label
            ><input type="checkbox" v-model="s.auto" />{{ t('schedule') }}</label
          >
          <div v-if="s.auto" class="bar" @change="message = ''">
            <label v-for="day in 7" :key="day"
              ><input v-model="s.days" type="checkbox" :value="day" />{{
                day
              }}</label
            ><input type="time" v-model="s.time" aria-label="HH:MM" /><input
              v-model="s.zone"
              placeholder="IANA"
            /><button
              :disabled="!api?.schedule || busy || !s.days.length"
              @click="request(s, true)"
            >
              {{ t('next') }}
            </button>
          </div>
          <small v-if="d.issues.includes(s.id)" class="warn">{{
            t('invalid')
          }}</small>
        </template>
      </article>
      <p v-if="refreshError" role="alert">{{ t('rulesetRefreshFailed') }} {{ problem(refreshError) }}</p>
      <p v-else-if="refreshResult" role="status">{{ t(refreshResult) }}</p>
    </template
    >
    <template v-else
      ><div class="bar">
        <input
          type="search"
          v-model="query"
          :placeholder="tab"
          @input="matches = undefined"
          :disabled="busy"
        /><button :disabled="!api?.lookup || !query || busy" @click="request()">
          {{ t('lookup') }}
        </button>
      </div>
      <p v-if="!api?.lookup">{{ t('offline') }}</p>
      <p v-if="matches && !matches.length">{{ t('none') }}</p>
      <div v-for="m in matches" :key="m.source + m.value" class="bar">
        {{ m.value }} · {{ m.source }} · {{ m.version
        }}<button @click="use(m.value)">+ {{ t('rule') }}</button>
      </div></template
    >
    <p role="status">{{ message }}</p>
  </section>
</template>
