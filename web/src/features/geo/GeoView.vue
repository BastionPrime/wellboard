<script setup lang="ts">
import { computed, inject, ref } from 'vue'
import { useDraft } from '../../stores/draft'
import { uid, copy, node, rule, type Source } from '../routes/model'
import Target from '../routes/Target.vue'
import { managerKey } from '../changes/manager'
import { t } from '../routes/i18n'
const d = useDraft(),
  api = inject(managerKey, null),
  tab = ref('mapping'),
  country = ref(''),
  mode = ref('SERVER'),
  query = ref(''),
  message = ref(''),
  matches = ref<{ value: string; source: string; version: string }[]>(),
  busy = ref(false)
const maps = computed(() =>
  d.profile.mappings.filter((m) => m.mode === mode.value),
)
function add(code: string) {
  if (
    maps.value.some((m) => m.country === code) ||
    !(code === '?' || /^[A-Z]{2}$/.test(code))
  )
    return
  d.profile.mappings.push({
    id: uid(),
    country: code,
    mode: mode.value,
    action: { kind: '' },
  })
  country.value = ''
}
function source() {
  d.profile.rule_sources.push({
    id: uid(),
    name: '',
    kind: 'GeoIP',
    enabled: true,
    url_ref: '',
    auto: false,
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
    message.value = String(e)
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
      ><div class="bar">
        <select v-model="mode" :aria-label="t('mapping')">
          <option value="SERVER">{{ t('country') }}</option>
          <option value="GROUP">{{ t('same') }}</option></select
        ><input v-model="country" maxlength="2" placeholder="DE" /><button
          :disabled="
            !/^([A-Za-z]{2})$/.test(country) ||
            maps.some((m) => m.country === country.toUpperCase())
          "
          @click="add(country.toUpperCase())"
        >
          + {{ t('mapping') }}</button
        ><button
          v-if="mode === 'SERVER' && !maps.some((m) => m.country === '?')"
          @click="add('?')"
        >
          + {{ t('unknown') }}
        </button>
      </div>
      <article v-for="m in maps" :key="m.id" class="bar">
        <b>{{ m.country === '?' ? t('unknown') : m.country }}</b
        ><Target
          :a="m.action"
          :choices="
            mode === 'GROUP'
              ? ['GROUP']
              : ['SERVER', 'GROUP', 'BLOCK', 'DIRECT', 'MESH']
          "
        /><button
          @click="
            d.profile.mappings = d.profile.mappings.filter((x) => x.id !== m.id)
          "
        >
          {{ t('remove') }}
        </button>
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
      <article v-for="s in d.profile.rule_sources" :key="s.id">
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
          ><input v-model="s.url_ref" placeholder="URL ref" /><small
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
      </article></template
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
