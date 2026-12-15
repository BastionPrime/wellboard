<script setup lang="ts">
import { computed } from 'vue'
import { useDraft } from '../../stores/draft'
import { group, fields, node, objects, complete, type Node } from './model'
import { t } from './i18n'
const props = defineProps<{ n: Node; service?: boolean }>()
const d = useDraft(),
  options = computed(() => objects(d.profile, props.n.kind))
function wrap(n: Node, kind: 'AND'|'OR'|'NOT'='NOT') {
  Object.assign(n, node(kind, '', [{ ...n }]))
}
</script>
<template>
  <div class="branch" :id="n.id">
    <div class="bar">
      <select
        v-if="!group(n)"
        v-model="n.kind"
        :aria-label="t('condition')"
        @change="n.value = ''"
      >
        <option
          v-for="k in fields.filter(
            (x) =>
              !service ||
              !['service', 'device', 'device_group', 'source_cidr'].includes(
                x,
              ),
          )"
          :key="k"
          :value="k"
        >
          {{ t(k) }}
        </option>
      </select>
      <select
        v-else-if="n.kind !== 'NOT'"
        v-model="n.kind"
        :aria-label="t('condition')"
      >
        <option>AND</option>
        <option>OR</option></select
      ><b v-else>NOT</b>
      <select v-if="options" v-model="n.value" :aria-label="t(n.kind)">
        <option value="">{{ t('empty') }}</option>
        <option v-for="i in options" :key="i.id" :value="i.id">
          {{ i.name }} · {{ i.id }}
        </option>
      </select>
      <select
        v-else-if="n.kind === 'protocol'"
        v-model="n.value"
        aria-label="TCP/UDP"
      >
        <option value="tcp">TCP</option><option value="udp">UDP</option>
      </select>
      <input
        v-else-if="!group(n)"
        v-model.trim="n.value"
        :aria-label="t(n.kind)"
        :placeholder="t(n.kind)"
      />
      <template v-if="group(n) && (n.kind !== 'NOT' || !n.children.length)"
        ><button @click="n.children.push(node())">+ {{ t('condition') }}</button
        ><button @click="n.children.push(node('AND'))">+ AND</button><button @click="n.children.push(node('OR'))">+ OR</button></template
      >
      <button
        v-if="n.kind === 'NOT' && n.children.length === 1"
        @click="Object.assign(n, n.children[0])"
      >
        − NOT</button
      ><button v-else @click="wrap(n)">+ NOT</button> <button @click="wrap(n,'AND')">AND (…)</button><button @click="wrap(n,'OR')">OR (…)</button><slot /><small
        v-if="!complete(d.profile, n)"
        class="warn"
        >{{ t('invalid') }}</small
      >
    </div>
    <Condition
      v-for="(c, i) in n.children"
      :key="c.id"
      :n="c"
      :service="service"
      ><button
        v-if="i"
        @click="n.children.splice(i - 1, 0, ...n.children.splice(i, 1))"
      >
        ↑</button
      ><button :aria-label="t('remove')" @click="n.children.splice(i, 1)">
        ×
      </button></Condition
    >
  </div>
</template>
