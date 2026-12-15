<script setup lang="ts">
import { computed, ref } from 'vue'
import { useDraft } from '../../stores/draft'
import {
  uid,
  copy,
  node,
  text,
  routed,
  type Service,
  type Rule,
} from '../routes/model'
import { t } from '../routes/i18n'
import Condition from '../routes/Condition.vue'
import Target from '../routes/Target.vue'
import { presets, usage, template, install } from './data'
const d = useDraft(),
  used = ref(false),
  q = ref(''),
  selected = ref(''),
  preview = ref<Rule>()
const all = computed(() => [
  ...d.profile.services,
  ...presets.filter((s) => !d.profile.services.some((x) => x.id === s.id)),
])
const service = computed(() => all.value.find((s) => s.id === selected.value))
function create(s?: Service) {
  const obj = s
    ? copy(s)
    : {
        name: '',
        domains: [],
        cidrs: [],
        ports: [],
        rule_source_ids: [],
        extra: node('OR'),
      }
  selected.value = uid()
  preview.value = undefined
  d.profile.services.push({ ...obj, id: selected.value })
}
</script>
<template>
  <section class="wb8">
    <h2>{{ t('services') }}</h2>
    <div class="bar">
      <label><input type="checkbox" v-model="used"/>{{t('use')}}</label><input v-model="q" :placeholder="t('search')" /><button @click="create()">
        + {{ t('service') }}
      </button>
    </div>
    <div class="split">
      <div>
        <article
          v-for="s in all.filter((x) =>
            (!used || usage(d.profile,x.id).length) && x.name.toLowerCase().includes(q.toLowerCase()),
          )"
          :key="s.id"
        >
          <button
            :aria-pressed="s === service"
            @click="
              selected = s.id;
              preview = undefined
            "
          >
            {{ s.name || t('empty') }}
          </button>
          {{ s.id }} · {{ t('use') }}: {{ usage(d.profile, s.id).length
          }}<small v-if="presets.some((x) => x.id === s.id)"
            >{{ t('origin') }} · 2026-12-14</small
          >
        </article>
      </div>
      <article v-if="service">
        <h3>{{ t('compose') }}</h3>
        <small class="warn">{{ t('cdn') }}</small>
        <p>
          {{
            [
              ...service.domains,
              ...service.cidrs,
              ...service.ports,
              ...service.rule_source_ids,
            ].join(', ')
          }}
        </p>
        <template v-if="!presets.some((x) => x.id === service!.id)"
          ><input v-model="service.name" :placeholder="t('name')" /><Condition
            v-if="service.extra"
            :n="service.extra"
            service
          /><button v-else @click="service.extra = node('OR')">
            + {{ t('condition') }}
          </button></template
        >
        <p v-else-if="service.extra">{{ text(service.extra) }}</p>
        <p>
          {{ t('use') }}: {{ usage(d.profile, service.id).join(', ') || '—' }}
        </p>
        <div class="bar">
          <button @click="create(service)">{{ t('copy') }}</button
          ><button
            :disabled="!!usage(d.profile, service.id).length"
            @click="preview = template(d.profile, service)"
          >
            {{ t('template') }}
          </button>
        </div>
        <div v-if="preview" class="bar">
          #{{ preview.priority }} {{ preview.name
          }}<Target :a="preview.action" /><Target
            v-if="routed(preview.action)"
            :a="preview.failure"
            :failure="preview.name || preview.id"
          /><button
            @click="
              install(d.profile, service, preview);
              preview = undefined
            "
          >
            {{ t('save') }}
          </button>
        </div>
      </article>
    </div>
  </section>
</template>
