<script setup lang="ts">
import { ref, computed, watch, nextTick } from 'vue'
import { useEditor } from '../../stores/editor'
import { useDraft } from '../../stores/draft'
import { t } from '../routes/i18n'
import {
  connect, stageOf, text,
  node,
  nodes,
  group,
  routed,
  type Rule,
  type Node,
} from '../routes/model'
const props = defineProps<{ rows: Rule[] }>()
const emit = defineEmits<{ select: [id: string] }>()
const e = useEditor(),
  d = useDraft(),
  pane = ref<HTMLElement>(),
  top = ref(0),
  start = ref(''),
  error = ref('')
const active = computed(() => props.rows.find((x) => x.id === e.selected))
type Box = {
  id: string
  label: string
  x: number
  y: number
  to?: string
  n?: Node
}
function layout(r: Rule) {
  const boxes: Box[] = []
  let y = 12
  function walk(n: Node, to?: string): Box {
    const kids = n.children.map((c) => walk(c, n.id))
    const b = {
      id: n.id,
      n,
      to,
      label: t(n.kind) + ' ' + n.value,
      x: kids.length ? Math.max(...kids.map((k) => k.x)) + 240 : 12,
      y: kids.length ? (kids[0].y + kids[kids.length - 1].y) / 2 : y,
    }
    if (!kids.length) y += 88
    boxes.push(b)
    return b
  }
  const root = walk(r.condition, 'then')
  r.loose.forEach((n) => walk(n))
  boxes.push({
    id: 'then',
    label: r.action.target_id || r.action.kind || t('then'),
    x: root.x + 240,
    y: root.y,
    to: routed(r.action) ? 'failure' : undefined,
  })
  if (routed(r.action))
    boxes.push({
      id: 'failure',
      label:
        t('failure') +
        ' · ' +
        [r.failure.targets?.join(' → ') || r.failure.target_id || r.failure.kind, r.failure.final].join(' '),
      x: root.x + 480,
      y: root.y,
    })
  return boxes.map((b) => ({ ...b, ...e.offsets[r.id + b.id] }))
}
const lanes = computed(() => {
  let y = 0
  return props.rows.map((r) => {
    const boxes = e.open.includes(r.id) ? layout(r) : [],
      height =
        64 +
        (boxes.length ? (Math.max(...boxes.map((b) => b.y)) + 92) * e.zoom : 0)
    const lane = { r, y, boxes, height }
    y += height
    return lane
  })
})
const visible = computed(() =>
  lanes.value.filter(
    (l) =>
      l.y + l.height >= top.value - 160 &&
      l.y <= top.value + (pane.value?.clientHeight || 800) + 160,
  ),
)
function focus() {
  const lane = lanes.value.find((l) => l.r.id === e.selected)
  if (lane && pane.value) pane.value.scrollTop = lane.y
}
watch(
  () => [e.selected, e.zoom, props.rows.length],
  ([id], old) => {
    if (
      id !== old?.[0] &&
      start.value &&
      !active.value?.loose.some((n) => n.id === start.value)
    )
      start.value = ''
    nextTick(focus)
  },
  { immediate: true },
)
function toggle(r: Rule) {
  if (e.open.includes(r.id)) e.open = e.open.filter((id) => id !== r.id)
  else emit('select', r.id)
}
function unlink(r: Rule, id: string) {
  const p = [r.condition, ...r.loose]
    .flatMap(nodes)
    .find((n) => n.children.some((c) => c.id === id))
  if (p)
    r.loose.push(
      ...p.children.splice(
        p.children.findIndex((c) => c.id === id),
        1,
      ),
    )
}
function attach(r: Rule, id: string) {
  error.value = connect(r, start.value, id) ? '' : t('cycle')
  start.value = ''
}
function drag(event: PointerEvent, r: Rule, b: Box) {
  if(event.pointerType==='touch') return
  const el = event.currentTarget as HTMLElement
  el.setPointerCapture(event.pointerId)
  el.onpointermove = (v) => {
    e.offsets[r.id + b.id] = {
      x: Math.max(0, b.x + (v.clientX - event.clientX) / e.zoom),
      y: Math.max(0, b.y + (v.clientY - event.clientY) / e.zoom),
    }
  }
  el.onlostpointercapture = () => {
    el.onpointermove = null
  }
}
function highlighted(r: Rule, id: string) {
  return (
    !d.dirty &&
    e.pathRevision === d.base.revision &&
    e.path.includes(r.id) &&
    e.path.includes(id)
  )
}
</script>
<template>
  <div class="bar">
    <button @click="e.zoom = Math.max(0.25, e.zoom - 0.25)">−</button
    ><button @click="e.zoom = 1">{{ e.zoom * 100 }}%</button
    ><button @click="e.zoom = Math.min(2, e.zoom + 0.25)">+</button
    ><button @click="focus">{{ t('focus') }}</button>
  </div>
  <div v-if="active" class="bar">
    <button @click="active.loose.push(node())">+ {{ t('condition') }}</button
    ><button
      v-for="k in ['AND', 'OR', 'NOT'] as const"
      :key="k"
      @click="active.loose.push(node(k))"
    >
      + {{ k }}
    </button>
    <details><summary>{{t('link')}}</summary>
      <button v-for="n in [active.condition,...active.loose].flatMap(nodes).slice(1)" :key="n.id" :aria-pressed="start===n.id" @click="start=n.id">{{n.id.slice(-5)}} · {{text(n)}}</button>
    </details>
    <template v-if="start"
      ><button
        v-for="n in [active.condition, ...active.loose]
          .flatMap(nodes)
          .filter(group)"
        :key="n.id"
        @click="attach(active, n.id)"
      >
        {{ t('link') }} → {{ n.kind }} {{ n.id.slice(-5) }} · {{text(n)}}
      </button></template
    ><span role="alert">{{ error }}</span>
  </div>
  <div ref="pane" class="pane" @scroll="top = pane!.scrollTop">
    <div :style="{ height: lanes.reduce((s, l) => s + l.height, 0) + 'px' }">
      <div
        v-for="{ r, y, boxes, height } in visible"
        :key="r.id"
        class="lane"
        :style="{ top: y + 'px', height: height + 'px' }"
      >
        <div class="bar title">
          <button @click="toggle(r)">{{ boxes.length ? '−' : '+' }}</button
          ><button
            :aria-pressed="e.selected === r.id"
            @click="emit('select', r.id)"
          >
            {{stageOf(r)}} · #{{ r.priority }} {{ r.name || t('empty') }} → {{ r.action.kind }}
            {{ r.action.target_id }}
          </button>
        </div>
        <div
          v-if="boxes.length"
          class="plane"
          :style="{
            transform: `scale(${e.zoom})`,
            width: Math.max(...boxes.map((b) => b.x)) + 196 + 'px',
            height: Math.max(...boxes.map((b) => b.y)) + 86 + 'px',
          }"
        >
          <svg width="100%" height="100%">
            <template v-for="b in boxes" :key="b.id">
              <line
                v-if="b.to"
                :x1="b.x + 176"
                :y1="b.y + 32"
                :x2="boxes.find((c) => c.id === b.to)!.x"
                :y2="boxes.find((c) => c.id === b.to)!.y + 32"
                :stroke-width="highlighted(r, b.id) ? 5 : 2"
                :stroke-dasharray="b.to === 'failure' ? '6 4' : ''"
                stroke="currentColor"
              />
            </template>
          </svg>
          <div
            v-for="b in boxes"
            :key="b.id"
            class="box"
            :class="{ active: start === b.id || highlighted(r, b.id) }"
            :style="{ left: b.x + 'px', top: b.y + 'px' }"
          >
            <button
              @pointerdown="drag($event, r, b)"
              @click="emit('select', r.id)"
              :title="b.label"
            >
              {{ b.label }}</button
            ><button
              v-if="b.n && b.n !== r.condition"
              :aria-label="t('link')"
              @click="
                emit('select', r.id);
                nextTick(() => (start = b.id))
              "
            >
              ↗</button
            ><button
              v-if="b.n && b.to && b.to !== 'then'"
              :aria-label="t('unlink')"
              @click="unlink(r, b.id)"
            >
              ×
            </button>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>
<style scoped>
.pane {
  position: relative;
  overflow: auto;
  height: 56vh;
  background: radial-gradient(var(--edge) 1px, transparent 1px) 0 0/16px 16px;
}
.lane {
  position: absolute;
  width: 100%;
  border-top: 1px solid var(--edge);
}
.plane {
  position: relative;
  transform-origin: top left;
}
.box {
  display: flex;
  position: absolute;
  width: 176px;
  height: 64px;
  border: 2px solid var(--ink);
  border-radius: 8px;
}
.box button:first-child {
  touch-action: auto;
  flex: 1;
  overflow: hidden;
  text-overflow: ellipsis;
  cursor: move;
}
.title {
  height: 48px;
  flex-wrap: nowrap;
  position: sticky;
  left: 0;
}
.title button {
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.box.active {
  outline: 3px solid var(--focus, #164fd5);
}
</style>
