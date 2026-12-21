import { describe, expect, it, vi } from 'vitest'
import { effectScope, ref } from 'vue'
import type { Diagnostics } from '../../v0'
import { canRunDiagnostics, diagnosticNumber, diagnosticRows, diagnosticSummary, useDiagnostics } from './diagnostics'

const complete = {
  healthy: true,
  available_memory_kib: 0,
  available_disk_kib: 2048,
  checks: ['profile', 'core', 'network', 'wan', 'subscriptions', 'memory', 'disk'].map(id => ({ id, state: 'ok' })),
}

function deferred<T>() {
  let resolve!: (value: T) => void, reject!: (error: Error) => void
  const promise = new Promise<T>((yes, no) => { resolve = yes; reject = no })
  return { promise, resolve, reject }
}

const describeError = (error: unknown) => (error as Error).message

describe('local diagnostics', () => {
  it('requires both grants', () => {
    expect(canRunDiagnostics(() => true)).toBe(true)
    expect(canRunDiagnostics(method => method === 'diagnostics.run')).toBe(false)
    expect(canRunDiagnostics(method => method === 'tasks.get')).toBe(false)
  })

  it('does not confuse unknown, missing or disabled checks with success', () => {
    expect(diagnosticSummary(complete)).toBe('ok')
    expect(diagnosticSummary({ healthy: true })).toBe('unknown')
    expect(diagnosticSummary({ healthy: false })).toBe('unknown')
    for (const [state, expected] of [['disabled', 'unknown'], ['unknown', 'unknown'], ['new-state', 'unknown'], ['failed', 'failed']]) {
      const report = { ...complete, healthy: false, checks: complete.checks.map(row => row.id === 'wan' ? { ...row, state } : row) }
      expect(diagnosticSummary(report)).toBe(expected)
    }
    expect(diagnosticSummary({ ...complete, checks: [...complete.checks, complete.checks[0]] })).toBe('unknown')
    expect(diagnosticSummary({ ...complete, checks: complete.checks.map(row => ({ ...row, state: 'disabled' })) })).toBe('unknown')
    expect(diagnosticRows({ healthy: true, checks: [{ id: 'foreign', state: 'ok' }] }).every(row => row.state === 'unknown')).toBe(true)
    expect(diagnosticNumber(0)).toBe(true)
    expect(diagnosticNumber(undefined)).toBe(false)
  })

  it('only treats subscriptions as disabled and requires real resource measurements', () => {
    const report = { ...complete, available_disk_kib: undefined, checks: complete.checks.map(row =>
      row.id === 'subscriptions' ? { ...row, state: 'disabled' } : row) }
    expect(diagnosticRows(report)).toContainEqual({ id: 'memory', state: 'measured', value: 0 })
    expect(diagnosticRows(report)).toContainEqual({ id: 'disk', state: 'unknown', value: undefined })
    expect(diagnosticRows(report)).toContainEqual({ id: 'subscriptions', state: 'disabled', value: undefined })
    expect(diagnosticSummary(report)).toBe('unknown')
    expect(diagnosticSummary({ ...report, available_disk_kib: 100 })).toBe('ok')
    expect(diagnosticSummary({ healthy: false, checks: [{ id: 'core', state: 'failed' }] })).toBe('failed')
  })

  it('clears or discards diagnostics when the active revision changes', async () => {
    const scope = effectScope(), revision = ref(1), pending = deferred<Diagnostics>()
    const task = vi.fn().mockResolvedValueOnce({ ...complete, revision: 1 })
      .mockReturnValueOnce(pending.promise).mockResolvedValueOnce({ ...complete, revision: 2 })
      .mockResolvedValueOnce({ ...complete, revision: 3 }).mockResolvedValueOnce(complete)
    const ui = scope.run(() => useDiagnostics(() => 'checks', task, describeError, () => revision.value))!
    await ui.run()
    expect(ui.report.value?.revision).toBe(1)
    revision.value = 2
    expect(ui.report.value).toBeUndefined()
    const old = ui.run()
    revision.value = 3
    pending.resolve({ ...complete, revision: 3 })
    await old
    expect(ui.report.value).toBeUndefined()
    await ui.run()
    expect(ui.report.value).toBeUndefined()
    await ui.run()
    expect(ui.report.value?.revision).toBe(3)
    await ui.run()
    expect(ui.report.value).toEqual(complete)
    scope.stop()
  })

  it.each(['navigation', 'permission loss', 'unmount'])('drops results after %s', async event => {
    const scope = effectScope(), key = ref<string | null>('checks:0'), pending = deferred<Diagnostics>()
    const task = vi.fn(() => pending.promise)
    const ui = scope.run(() => useDiagnostics(() => key.value, task, describeError))!
    const run = ui.run()
    expect(ui.busy.value).toBe(true)
    if (event === 'unmount') scope.stop()
    else {
      key.value = event === 'navigation' ? 'other:0' : null
      key.value = 'checks:0'
    }
    pending.resolve(complete)
    await run
    expect(ui.report.value).toBeUndefined()
    expect(ui.error.value).toBe('')
    expect(ui.busy.value).toBe(false)
    scope.stop()
  })

  it('does not let stale errors clear the busy state of a new request', async () => {
    const scope = effectScope(), key = ref<string | null>(null)
    const first = deferred<Diagnostics>(), second = deferred<Diagnostics>()
    const task = vi.fn().mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise)
    const ui = scope.run(() => useDiagnostics(() => key.value, task, describeError))!
    await ui.run()
    expect(task).not.toHaveBeenCalled()
    key.value = 'checks:0'
    const old = ui.run()
    key.value = 'checks:1'
    const current = ui.run()
    first.reject(new Error('stale'))
    await old
    expect(ui.error.value).toBe('')
    expect(ui.busy.value).toBe(true)
    second.resolve(complete)
    await current
    expect(ui.report.value).toEqual(complete)
    key.value = null
    expect(ui.report.value).toBeUndefined()
    scope.stop()
  })
})
