import { effectScope, ref } from 'vue'
import { describe, expect, it, vi } from 'vitest'
import { canCloseConnection, useCloseConnection } from './closeConnection'
import type { Closed } from '../v0'

const a = { id: 'one', protocol: 'udp' } as const
const b = { id: 'two', protocol: 'tcp' } as const

function fixture(close = vi.fn<(id: string) => Promise<Closed>>().mockResolvedValue({ closed: false })) {
  const lifetime = effectScope(), scope = ref<string | null>('view'), ids = ref([a.id, b.id] as string[])
  const refresh = vi.fn()
  const ui = lifetime.run(() => useCloseConnection(() => scope.value, id => ids.value.includes(id), close, refresh))!
  return { ui, scope, ids, close, refresh, stop: () => lifetime.stop() }
}

describe('close one visible connection', () => {
  it('requires both grants', () => {
    expect(canCloseConnection(() => true)).toBe(true)
    expect(canCloseConnection(method => method === 'connections.list')).toBe(false)
    expect(canCloseConnection(method => method === 'connections.close')).toBe(false)
  })

  it.each([true, false])('sends one exact ID, refreshes the list and distinguishes closed=%s', async closed => {
    const { ui, refresh, close, stop } = fixture(vi.fn().mockResolvedValue({ closed }))
    ui.ask(a)
    expect(ui.target.value).toEqual(a)
    await ui.submit(b.id)
    expect(close).not.toHaveBeenCalled()
    await Promise.all([ui.submit(a.id), ui.submit(a.id)])
    await ui.submit(a.id)
    expect(close.mock.calls).toEqual([[a.id]])
    expect(refresh).toHaveBeenCalledTimes(1)
    expect(ui.outcome.value).toEqual({ kind: closed ? 'closed' : 'absent' })
    stop()
  })

  it.each(['row removed', 'permission lost', 'navigation'])('invalidates an open confirmation on %s', async trigger => {
    const { ui, scope, ids, close, stop } = fixture()
    ui.ask(a)
    if (trigger === 'row removed') { ids.value = [b.id]; ids.value = [a.id, b.id] }
    else { scope.value = trigger === 'permission lost' ? null : 'other'; scope.value = 'view' }
    expect(ui.target.value).toBeUndefined()
    await ui.submit(a.id)
    expect(close).not.toHaveBeenCalled()
    stop()
  })

  it('does not retry after an error and refreshes the list', async () => {
    const error = Error('timeout')
    const { ui, close, refresh, stop } = fixture(vi.fn().mockRejectedValue(error))
    ui.ask(a)
    await ui.submit(a.id)
    await ui.submit(a.id)
    expect(close).toHaveBeenCalledTimes(1)
    expect(refresh).toHaveBeenCalledTimes(1)
    expect(ui.outcome.value).toEqual({ kind: 'error', error })
    stop()
  })

  it('does not show a stale response or act on a different row', async () => {
    let finish!: (value: Closed) => void
    const { ui, scope, close, refresh, stop } = fixture(vi.fn(() => new Promise(resolve => { finish = resolve })))
    ui.ask(a)
    const pending = ui.submit(a.id)
    scope.value = 'other'
    ui.ask(b)
    finish({ closed: true })
    await pending
    expect(close.mock.calls).toEqual([[a.id]])
    expect(ui.outcome.value).toBeUndefined()
    expect(refresh).not.toHaveBeenCalled()
    stop()
  })
})
