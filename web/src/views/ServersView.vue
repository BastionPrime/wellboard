<script setup lang="ts">
import { reactive, ref } from 'vue'
import { t } from '../i18n'
import { usePoolStore } from '../stores/pool'
import { useSourcesStore } from '../stores/sources'

// Servers (FR-3): pool view with delay and stale flags, manual server
// entry (FR-1.3), and an on-demand per-server delay test (OPE-4115):
// the button calls GET /api/v1/servers/{id}/delay (mihomo
// /proxies/{name}/delay server-side) and shows ms or the error inline —
// no detour into the monitoring tab.
const pool = usePoolStore()
const sources = useSourcesStore()
const search = ref('')
const addError = ref('')
const addOk = ref('')
const adding = ref(false)
// Per-server delay-test state: id → 'loading' | error message.
const delayBusy = reactive(new Set<string>())
const delayError = reactive(new Map<string, string>())

const editError = ref('')
const editOk = ref('')
const editing = ref<string | null>(null)
const saving = ref(false)
const editForm = reactive({ name: '', address: '' })

const form = reactive({ links: '' })

function startEdit(s: { id: string; name: string; raw?: { server?: unknown } }) {
  editError.value = ''
  editOk.value = ''
  editing.value = s.id
  editForm.name = s.name
  editForm.address = typeof s.raw?.server === 'string' ? s.raw.server : ''
}

function cancelEdit() {
  editing.value = null
  editError.value = ''
}

async function saveEdit() {
  const id = editing.value
  if (!id) return
  editError.value = ''
  editOk.value = ''
  saving.value = true
  try {
    await pool.updateServer(id, {
      name: editForm.name.trim(),
      address: editForm.address.trim(),
    })
    editOk.value = t('servers.updated')
    editing.value = null
  } catch (e) {
    editError.value = t('servers.updateFailed', { msg: e instanceof Error ? e.message : String(e) })
  } finally {
    saving.value = false
  }
}

const filtered = () => {
  const q = search.value.trim().toLowerCase()
  if (!q) return pool.servers
  return pool.servers.filter((s) => s.name.toLowerCase().includes(q))
}

function sourceName(id: string): string {
  return sources.sources.find((s) => s.id === id)?.name ?? id
}

const busyServerId = ref<string | null>(null)

async function toggleDisabled(id: string, active: boolean) {
  busyServerId.value = id
  try {
    await pool.setServerDisabled(id, !active)
  } catch (e) {
    console.error('Failed to toggle server disabled', e)
  } finally {
    busyServerId.value = null
  }
}

async function addManual() {
  addError.value = ''
  addOk.value = ''
  const value = form.links.trim()
  if (!value) return
  adding.value = true
  try {
    const created = await pool.addManualServers(value)
    addOk.value = t('servers.manualAdded', { n: created.length })
    form.links = ''
  } catch (e) {
    addError.value = t('servers.manualFailed', { msg: e instanceof Error ? e.message : String(e) })
  } finally {
    adding.value = false
  }
}

async function testDelay(id: string) {
  if (delayBusy.has(id)) return
  delayBusy.add(id)
  delayError.delete(id)
  try {
    await pool.testServerDelay(id)
  } catch (e) {
    delayError.set(id, e instanceof Error ? e.message : String(e))
  } finally {
    delayBusy.delete(id)
  }
}
</script>

<template>
  <section>
    <h1>{{ t('servers.title') }}</h1>
    <p class="muted">{{ t('servers.subtitle') }}</p>

    <form class="manual-form" @submit.prevent="addManual">
      <label>
        <span>{{ t('servers.manualTitle') }}</span>
        <textarea
          v-model="form.links"
          rows="3"
          :placeholder="t('servers.manualPlaceholder')"
          class="links"
        ></textarea>
        <small>{{ t('servers.manualHint') }}</small>
      </label>
      <button type="submit" class="add" :disabled="adding || !form.links.trim()">
        {{ adding ? t('common.loading') : t('common.add') }}
      </button>
    </form>
    <p v-if="addOk" class="ok">{{ addOk }}</p>
    <p v-if="addError" class="error">{{ addError }}</p>

    <input v-model="search" class="search" :placeholder="t('servers.search')" />

    <form v-if="editing" class="edit-form" @submit.prevent="saveEdit">
      <label>
        <span>{{ t('servers.editTitle') }}</span>
        <input v-model="editForm.name" class="field" :placeholder="t('sources.name')" />
      </label>
      <label>
        <span>{{ t('servers.address') }}</span>
        <input v-model="editForm.address" class="field" :placeholder="t('servers.addressHint')" />
      </label>
      <div class="edit-actions">
        <button type="submit" class="add" :disabled="saving || !editForm.name.trim()">
          {{ saving ? t('common.loading') : t('common.save') }}
        </button>
        <button type="button" class="cancel" @click="cancelEdit">{{ t('common.cancel') }}</button>
      </div>
      <p v-if="editError" class="error">{{ editError }}</p>
    </form>
    <p v-if="editOk" class="ok">{{ editOk }}</p>

    <table v-if="pool.servers.length" class="table">
      <thead>
        <tr>
          <th>{{ t('sources.name') }}</th>
          <th>{{ t('servers.delay') }}</th>
          <th>{{ t('sources.kind.manual') }}</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="s in filtered()" :key="s.id" :class="{ stale: s.stale, off: s.disabled }">
          <td>
            <div>{{ s.name }}</div>
            <div class="sub">
              {{ s.type }} · {{ t('servers.bySource', { name: sourceName(s.source_id) }) }}
              <span v-if="s.pinned" class="pin-label">📌 {{ t('servers.pinned') }}</span>
            </div>
            <div v-if="s.stale" class="sub err">⚠ {{ t('servers.stale') }} — {{ t('servers.staleHint') }}</div>
            <div v-if="s.disabled" class="sub muted">⏸ {{ t('servers.disabled') }} — {{ t('servers.disabledHint') }}</div>
          </td>
          <td>
            <div class="delay-cell">
              <span v-if="delayBusy.has(s.id)" class="spinner" :title="t('servers.delayTesting')"></span>
              <template v-else-if="s.delay_ms">{{ s.delay_ms }} ms</template>
              <template v-else>{{ t('servers.delayNotTested') }}</template>
              <button
                class="delay-test"
                :disabled="delayBusy.has(s.id)"
                :title="t('servers.delayTestHint')"
                @click="testDelay(s.id)"
              >
                {{ delayBusy.has(s.id) ? t('servers.delayTesting') : t('servers.delayTest') }}
              </button>
            </div>
            <div v-if="delayError.get(s.id)" class="sub err">{{ delayError.get(s.id) }}</div>
          </td>
          <td class="actions">
            <label class="switch">
              <input
                type="checkbox"
                :checked="!s.disabled"
                :disabled="busyServerId === s.id"
                @change="toggleDisabled(s.id, ($event.target as HTMLInputElement).checked)"
              />
              <span>{{ !s.disabled ? t('common.on') : t('common.off') }}</span>
            </label>
            <button
              class="pin"
              :class="{ pinned: s.pinned }"
              :title="t('servers.pinnedHint')"
              @click="pool.setServerPinned(s.id, !s.pinned).catch(() => {})"
            >
              {{ s.pinned ? t('servers.unpin') : t('servers.pin') }}
            </button>
            <button class="edit" @click="startEdit(s)">{{ t('common.edit') }}</button>
            <button class="danger" @click="pool.deleteServer(s.id).catch(() => {})">{{ t('common.delete') }}</button>
          </td>
        </tr>
      </tbody>
    </table>
    <p v-else class="muted">{{ t('servers.noServers') }}</p>
  </section>
</template>

<style scoped>
h1 {
  margin: 0 0 4px;
  font-size: 1.3rem;
}
.muted {
  color: #666;
  font-size: 0.9rem;
  margin: 4px 0 8px;
}
.note {
  color: #888;
  font-size: 0.8rem;
  margin: 0 0 10px;
}
.delay-cell {
  display: flex;
  align-items: center;
  gap: 8px;
}
.delay-test {
  padding: 2px 10px;
  border-radius: 6px;
  border: 1px solid #1d4ed8;
  background: #fff;
  color: #1d4ed8;
  cursor: pointer;
  font-size: 0.8rem;
  white-space: nowrap;
}
.delay-test:disabled {
  opacity: 0.6;
  cursor: default;
}
.spinner {
  display: inline-block;
  width: 12px;
  height: 12px;
  border: 2px solid #1d4ed8;
  border-top-color: transparent;
  border-radius: 50%;
  animation: spin 0.8s linear infinite;
}
@keyframes spin {
  to {
    transform: rotate(360deg);
  }
}
.manual-form {
  display: grid;
  gap: 6px;
  max-width: 480px;
  margin: 0 0 14px;
  padding: 10px;
  border: 1px solid #e2e2e2;
  border-radius: 8px;
  background: #fafafa;
}
.manual-form label {
  display: grid;
  gap: 3px;
  font-size: 0.85rem;
  color: #444;
}
.manual-form small {
  color: #888;
  font-size: 0.75rem;
}
.links {
  padding: 8px;
  border: 1px solid #ccc;
  border-radius: 6px;
  font-size: 0.85rem;
  font-family: monospace;
  word-break: break-all;
  resize: vertical;
  box-sizing: border-box;
  width: 100%;
}
.add {
  justify-self: start;
  padding: 6px 14px;
  border-radius: 6px;
  border: 1px solid #1d4ed8;
  background: #1d4ed8;
  color: #fff;
  cursor: pointer;
  font-size: 0.9rem;
}
.add:disabled {
  opacity: 0.5;
}
.ok {
  color: #15803d;
  font-size: 0.88rem;
}
.search {
  padding: 8px;
  border: 1px solid #ccc;
  border-radius: 6px;
  width: 100%;
  max-width: 320px;
  margin-bottom: 12px;
  font-size: 0.95rem;
  box-sizing: border-box;
}
.table {
  width: 100%;
  border-collapse: collapse;
  font-size: 0.9rem;
}
.table th,
.table td {
  text-align: left;
  padding: 8px;
  border-bottom: 1px solid #eee;
  vertical-align: top;
}
tr.stale td {
  background: #fff7ed;
}
.sub {
  color: #888;
  font-size: 0.78rem;
}
.sub.err {
  color: #b45309;
}
.actions {
  text-align: right;
  display: flex;
  gap: 6px;
  justify-content: flex-end;
}
.edit-form {
  display: grid;
  gap: 6px;
  max-width: 480px;
  margin: 0 0 14px;
  padding: 10px;
  border: 1px solid #c7d2fe;
  border-radius: 8px;
  background: #eef2ff;
}
.edit-form label {
  display: grid;
  gap: 3px;
  font-size: 0.85rem;
  color: #444;
}
.field {
  padding: 8px;
  border: 1px solid #ccc;
  border-radius: 6px;
  font-size: 0.9rem;
  width: 100%;
  box-sizing: border-box;
}
.edit-actions {
  display: flex;
  gap: 8px;
}
.edit {
  background: #fff;
  color: #1d4ed8;
  border: 1px solid #1d4ed8;
  border-radius: 6px;
  padding: 4px 10px;
  font-size: 0.85rem;
  cursor: pointer;
}
.cancel {
  background: #fff;
  color: #444;
  border: 1px solid #bbb;
  border-radius: 6px;
  padding: 6px 14px;
  font-size: 0.9rem;
  cursor: pointer;
}
.pin {
  padding: 4px 10px;
  border-radius: 6px;
  border: 1px solid #b45309;
  background: #fff;
  color: #b45309;
  cursor: pointer;
  font-size: 0.8rem;
}
.pin.pinned {
  background: #b45309;
  color: #fff;
}
.pin-label {
  color: #b45309;
}

.danger {
  background: #fff;
  color: #b91c1c;
  border: 1px solid #b91c1c;
  border-radius: 6px;
  padding: 4px 10px;
  font-size: 0.85rem;
  cursor: pointer;
}
.switch {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  cursor: pointer;
  font-size: 0.85rem;
}
tr.off {
  opacity: 0.6;
}
@media (max-width: 360px) {
  .table th:nth-child(3),
  .table td:nth-child(3) {
    display: none;
  }
  .search {
    max-width: none;
  }
}
</style>
