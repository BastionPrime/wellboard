import { onScopeDispose, ref, shallowRef, watch } from 'vue'
import type { Diagnostics } from '../../v0'

const ids = ['profile', 'core', 'network', 'wan', 'subscriptions', 'memory', 'disk'] as const
type State = 'ok' | 'measured' | 'failed' | 'unknown' | 'disabled'

export function canRunDiagnostics(can: (method: 'diagnostics.run' | 'tasks.get') => boolean) {
  return can('diagnostics.run') && can('tasks.get')
}

export function diagnosticNumber(value: unknown): value is number {
  return typeof value === 'number' && Number.isSafeInteger(value) && value >= 0
}

export function diagnosticRows(report: Diagnostics) {
  const checks = Array.isArray(report.checks) ? report.checks : []
  return ids.map(id => {
    const matching = checks.filter(check => check?.id === id)
    const state = matching.length === 1 ? matching[0]?.state : undefined
    const resource = id === 'memory' || id === 'disk'
    const value = id === 'memory' ? report.available_memory_kib : id === 'disk' ? report.available_disk_kib : undefined
    let normalized: State = 'unknown'
    if (state === 'failed') normalized = 'failed'
    else if (state === 'disabled' && id === 'subscriptions') normalized = 'disabled'
    else if (state === 'ok' && !resource) normalized = 'ok'
    else if (state === 'ok' && diagnosticNumber(value)) normalized = 'measured'
    return { id, state: normalized, value: normalized === 'measured' ? value : undefined }
  })
}

export function diagnosticSummary(report: Diagnostics): 'ok' | 'failed' | 'unknown' {
  const rows = diagnosticRows(report)
  if (rows.some(row => row.state === 'failed')) return 'failed'
  if (report.healthy !== true || rows.some(row => row.state === 'unknown') || !rows.some(row => row.state === 'ok' || row.state === 'measured')) return 'unknown'
  return 'ok'
}

export function useDiagnostics(scope: () => string | null, task: () => Promise<Diagnostics>, describeError: (error: unknown) => string, activeRevision: () => number | undefined = () => undefined) {
  const busy = ref(false), error = ref(''), report = shallowRef<Diagnostics>()
  let version = 0, disposed = false
  function clear() {
    version++
    busy.value = false
    error.value = ''
    report.value = undefined
  }
  watch([scope, activeRevision], clear, { flush: 'sync' })
  onScopeDispose(() => { disposed = true; clear() })
  async function run() {
    const start = scope()
    if (disposed || start === null || busy.value) return
    clear()
    const current = version
    const valid = () => current === version && scope() === start
    busy.value = true
    try {
      const value = await task()
      const revision = activeRevision()
      if (valid() && (revision === undefined || value.revision === undefined || value.revision === revision)) report.value = value
    } catch (e) {
      if (valid()) error.value = describeError(e)
    } finally {
      if (valid()) busy.value = false
    }
  }
  return { busy, error, report, run }
}
