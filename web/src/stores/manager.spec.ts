import { beforeEach, describe, it, expect, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useManager } from './manager'
const request = vi.fn()
beforeEach(async () => {
  setActivePinia(createPinia())
  request.mockReset()
  vi.stubGlobal('window', {
    L: {
      require: async () => ({
        declare: ({ method }: { method: string }) =>
          method === 'access'
            ? async () => ({
                ubus: { wellboard: ['status', 'config.get', 'config.save'] },
              })
            : request,
      }),
    },
  })
  await useManager().connect()
})
describe('rpcd v0', () => {
  it('imports only a checked revision and reads the draft without applying', async () => {
    const m = useManager()
    const id = 'a'.repeat(64)
    m.active = { revision: 1 } as import('./manager').Profile
    await expect(m.importNikki(id, 1)).rejects.toThrow('forbidden')
    m.grants.push('config.diff', 'subscriptions.preview_nikki', 'subscriptions.import_nikki')
    await expect(m.importNikki(id, 2)).rejects.toThrow('conflict')
    expect(request).not.toHaveBeenCalled()
    request.mockResolvedValueOnce({ data: { revision: 2, added: 2 } })
      .mockResolvedValueOnce({ data: { draft: { revision: 2 } } })
    expect(await m.importNikki(id, 1)).toBe(2)
    expect(request.mock.calls).toEqual([[JSON.stringify({ revision: 1, id })], ['{"revision":2}']])
    expect(m.draft?.revision).toBe(2)
    expect(m.active?.revision).toBe(1)
  })
  it('requires a separate grant and sends no discovery parameters', async () => {
    const m = useManager()
    const method = 'subscriptions.preview_nikki'
    await expect(m.call(method)).rejects.toThrow('forbidden')
    expect(request).not.toHaveBeenCalled()
    m.grants.push(method)
    const data = { unique: 2, skipped: 1, names: ['Nikki 1', 'Nikki 2'] }
    request.mockResolvedValue({ data })
    await expect(m.call(method)).resolves.toEqual(data)
    expect(request).toHaveBeenCalledWith('{}')
  })
  it('does not request protected connections without ACL', async () => {
    await expect(useManager().call('connections.list')).rejects.toThrow(
      'forbidden',
    )
    expect(request).not.toHaveBeenCalled()
  })
  it('sends payload without SID', async () => {
    request.mockResolvedValue({ data: { revision: 1 } })
    await useManager().call('status')
    expect(request).toHaveBeenCalledWith('{}')
  })
  it('clears protected data on expiry', async () => {
    const m = useManager()
    m.filters = { device_id: 'd' }
    m.status = { revision: 1, drift: false }
    request.mockResolvedValue({ error: { code: 'forbidden' } })
    await expect(m.call('status')).rejects.toThrow('forbidden')
    expect(m.ready).toBe(false)
    expect(m.status).toBeNull()
    expect(m.filters).toEqual({})
  })
  it('rejects a response arriving after logout', async () => {
    const m = useManager()
    request.mockResolvedValue({ data: { revision: 1 } })
    const response = m.refresh()
    m.clear()
    await expect(response).rejects.toThrow()
    expect(m.active).toBeNull()
    expect(m.status).toBeNull()
  })
})

import { limits, mergePage, payload, type Connection, type Transaction } from '../v0'
import ru from '../locales/ru.json'
import en from '../locales/en.json'

it('bounds all 26 payloads in UTF-8 bytes', () => {
  expect(Object.keys(limits)).toHaveLength(26)
  expect(limits['rules.import_nikki']).toBe(4096)
  expect(() => payload('routes.explain', { destination: 'я'.repeat(2048) })).toThrow('too_large')
})
it('pairs RPC and transaction translations', () => {
  for (const key of Object.keys(ru).filter(k => /^(tx|rpc)\./.test(k))) {
    const value = en[key as keyof typeof en]
    expect(value).toBeTruthy()
    expect(value.match(/\{\w+\}/g)).toEqual(ru[key as keyof typeof ru].match(/\{\w+\}/g))
  }
})
it('merges only matching cursors, retains row order and replaces snapshots', () => {
  const row = (id: string, bytes = 0) => ({ id, bytes } as Connection)
  const old = [row('a'), row('b'), row('c')]
  const next = {total:5000, connections:[row('c',1), row('d')], removed:['a'], base_cursor:'first'}
  expect(mergePage(old,'first',next,50)).toEqual([row('b'),row('c',1),row('d')])
  expect(mergePage(old,'stale',next,50)).toBeNull()
  expect(mergePage(old,'first',{ ...next, base_cursor:undefined },50)).toEqual(next.connections)
  expect(() => mergePage(old,'first',next,2)).toThrow('invalid')
})
it('never dispatches asynchronous work without tasks.get', async () => {
  const m = useManager()
  m.grants.push('config.apply')
  await expect(m.task('config.apply', {revision:2})).rejects.toThrow('forbidden')
  expect(request).not.toHaveBeenCalled()
})
it('rejects task substitution', async () => {
  const m = useManager()
  m.grants = ['*']
  request.mockResolvedValue({data:{id:'t',method:'backup.export',state:'done',result:{}}})
  await expect(m.task('diagnostics.run')).rejects.toThrow('invalid')
})
it('polls by ID without replaying the write', async () => {
  vi.useFakeTimers()
  try {
    const m = useManager()
    m.grants = ['*']
    const task = { id:'job', method:'config.abort' }
    m.acceptTransaction({id:'tx', state:'WAITING_CONFIRMATION'} as Transaction)
    request.mockResolvedValueOnce({data:{...task,state:'running'}}).mockResolvedValueOnce({data:{...task,state:'done',result:{state:'ROLLED_BACK'}}})
    const work = m.changeNetwork('abort')
    await vi.advanceTimersByTimeAsync(1000)
    await work
    expect(m.tx?.state).toBe('ROLLED_BACK')
    expect(request.mock.calls).toEqual([['{"id":"tx"}'],['{"id":"job"}']])
  } finally { vi.useRealTimers() }
})
it('rejects late confirmation and clears transaction on expiry', async () => {
  const m = useManager()
  m.grants = ['*']
  m.acceptTransaction({id:'tx', state:'WAITING_CONFIRMATION', deadline:new Date(0).toISOString()} as Transaction)
  await expect(m.changeNetwork('confirm')).rejects.toThrow('timeout')
  expect(request).not.toHaveBeenCalled()
  request.mockRejectedValue({code:6})
  await m.syncTransaction()
  expect(m.tx).toBeNull()
  expect(m.session).toBe('expired')
})

function readyDraft() {
  const m = useManager()
  m.grants = ['*']
  m.active = { id: 'p', revision: 1 } as import('./manager').Profile
  m.setDraft({ ...m.active, revision: 5 })
  m.acceptTransaction({ id: 'initial', revision: 1, state: 'COMMITTED' } as Transaction)
  return m
}
it('applies the validated draft revision and waits for separate confirmation', async () => {
  const m = readyDraft()
  await expect(m.changeNetwork('apply')).rejects.toThrow('conflict')
  request.mockResolvedValueOnce({ data: { valid: true } })
  await m.validateDraft()
  request.mockResolvedValueOnce({ data: { id: 'job', method: 'config.apply', state: 'done',
    result: { id: 'tx', state: 'WAITING_CONFIRMATION', revision: 2, deadline: new Date(Date.now()+30000).toISOString() } } })
  await m.changeNetwork('apply')
  expect(request.mock.calls[1]).toEqual(['{"revision":5}'])
  expect(m.tx?.state).toBe('WAITING_CONFIRMATION')
  await expect(m.cancelDraft()).rejects.toThrow('busy')
  expect(request).toHaveBeenCalledTimes(2)
  request.mockResolvedValueOnce({ data: { state: 'COMMITTED', revision: 2 } })
  await m.changeNetwork('confirm')
  expect(request.mock.calls[2]).toEqual(['{"id":"tx"}'])
  expect(m.draft).toBeNull()
})
it('rejects prepared, stale validation and conflicts without replaying a write', async () => {
  const m = readyDraft()
  request.mockResolvedValue({ data: { valid: true } })
  await m.validateDraft()
  m.setDraft({ ...m.draft!, revision: 6 })
  await expect(m.changeNetwork('apply')).rejects.toThrow('conflict')
  await m.validateDraft()
  m.acceptTransaction({ state: 'PREPARED', revision: 6 } as Transaction)
  await expect(m.changeNetwork('apply')).rejects.toThrow('conflict')
  m.acceptTransaction({ state: 'ROLLED_BACK', revision: 1 } as Transaction)
  request.mockResolvedValueOnce({ error: { code: 'conflict' } })
  await expect(m.changeNetwork('apply')).rejects.toThrow('conflict')
  expect(m.draft?.revision).toBe(6)
  expect(m.validated).toBeNull()
  expect(request).toHaveBeenCalledTimes(3)
})
it('recovers only by revision via diff, cancels by revision, never stores profile', async () => {
  const cache = new Map<string,string>()
  vi.stubGlobal('sessionStorage', { getItem: cache.get.bind(cache), setItem: cache.set.bind(cache), removeItem: cache.delete.bind(cache) })
  const m = readyDraft(), draft = m.draft
  expect([...cache.values()]).toEqual(['5'])
  m.draft = null
  request.mockResolvedValueOnce({ data: { active: m.active, draft } })
  await m.recoverDraft()
  expect(m.draft).toEqual(draft)
  request.mockResolvedValueOnce({ data: { revision: 1 } })
  await m.cancelDraft()
  expect(request.mock.calls).toEqual([['{"revision":5}'], ['{"revision":5}']])
  expect(m.draft).toBeNull()
  expect(cache.size).toBe(0)
})

it('accepts a zero addition without a diff and propagates real failures', async () => {
  const m = readyDraft()
  m.setDraft(null)
  request.mockResolvedValueOnce({ data: { revision: 1, added: 0 } })
  expect(await m.importNikki('a'.repeat(64), 1)).toBe(0)
  expect(m.draft).toBeNull()
  expect(request).toHaveBeenCalledTimes(1)
  request.mockResolvedValueOnce({ error: { code: 'unavailable' } })
  await expect(m.importNikki('a'.repeat(64), 1)).rejects.toThrow('unavailable')
  request.mockResolvedValueOnce({ data: { revision: 1 } })
  await expect(m.importNikki('a'.repeat(64), 1)).rejects.toThrow('invalid')
})
it('recovers the new revision after a failed diff without repeating import', async () => {
  const cache = new Map<string,string>()
  vi.stubGlobal('sessionStorage', { getItem: cache.get.bind(cache), setItem: cache.set.bind(cache), removeItem: cache.delete.bind(cache) })
  const m = readyDraft()
  request.mockResolvedValueOnce({ data: { revision: 6, added: 2 } })
    .mockResolvedValueOnce({ error: { code: 'unavailable' } })
  await expect(m.importNikki('a'.repeat(64), 5)).rejects.toThrow('unavailable')
  expect([...cache.values()]).toEqual(['6'])
  expect(m.draft).toBeNull()
  request.mockResolvedValueOnce({ data: { active: m.active, draft: { revision: 6 } } })
  await m.recoverDraft()
  expect(m.draft?.revision).toBe(6)
  expect(request.mock.calls.slice(1)).toEqual([['{"revision":6}'], ['{"revision":6}']])
})

const applied = { data: { id: 'job', method: 'config.apply', state: 'done',
  result: { id: 'tx', state: 'WAITING_CONFIRMATION', revision: 2 } } }
it('does not request locked status during apply and polls only the task', async () => {
  vi.useFakeTimers()
  try {
    const m = readyDraft()
    m.validated = m.draft
    request.mockResolvedValueOnce({ data: { id: 'job', method: 'config.apply', state: 'running' } })
      .mockImplementationOnce(async body => body === '{}' ? {error:{code:'unavailable'}} : applied)
    const write = m.changeNetwork('apply')
    await m.refresh()
    await vi.advanceTimersByTimeAsync(0)
    expect(m.progressStamp).toBeGreaterThan(0)
    await vi.advanceTimersByTimeAsync(1000)
    await write
    expect(m.tx?.state).toBe('WAITING_CONFIRMATION')
    expect(request.mock.calls).toEqual([['{"revision":5}'], ['{"id":"job"}']])
  } finally { vi.useRealTimers() }
})
it.each(['status', 'failure'])('discards late refresh %s after apply', async kind => {
  const m = readyDraft()
  m.validated = m.draft
  let release!: (v: unknown) => void
  const delayed = new Promise(resolve => { release = resolve })
  request.mockResolvedValueOnce({ data: m.tx }).mockReturnValueOnce(delayed).mockResolvedValueOnce(applied)
  const read = m.refresh()
  await vi.waitFor(() => expect(request).toHaveBeenCalledTimes(2))
  await m.changeNetwork('apply')
  release(kind === 'status' ? {data:{revision:1}} : {error:{code:'unavailable'}})
  await read
  expect(m.status).toBeNull()
  expect(m.stamp).toBe(0)
  expect(m.tx?.state).toBe('WAITING_CONFIRMATION')
})
it('reports real apply timeout without replay and propagates idle transport loss', async () => {
  const m = readyDraft()
  m.validated = m.draft
  request.mockResolvedValueOnce({error:{code:'timeout'}})
  await expect(m.changeNetwork('apply')).rejects.toThrow('timeout')
  expect(m.txError).toBeTruthy()
  expect(request).toHaveBeenCalledTimes(1)
  request.mockRejectedValue(Error('lost'))
  await expect(m.refresh()).rejects.toThrow('unavailable')
  expect(m.txError).toBeTruthy()
})

it.each(['apply', 'poll'])('releases busy after hung LuCI %s without replay', async phase => {
  vi.useFakeTimers()
  try {
    const m = readyDraft()
    m.validated = m.draft
    let release!: (v: unknown) => void
    const delayed = new Promise(resolve => { release = resolve })
    if (phase === 'poll') request.mockResolvedValueOnce({data:{id:'job', method:'config.apply', state:'running'}})
    request.mockReturnValueOnce(delayed)
    const result = m.changeNetwork('apply').catch(e => e.message)
    await vi.advanceTimersByTimeAsync(17000)
    expect(m.busy).toBe(false)
    expect(await result).toBe('timeout')
    expect(m.txError).toBeTruthy()
    await expect(m.changeNetwork('apply')).rejects.toThrow('busy')
    release(applied)
    await vi.advanceTimersByTimeAsync(0)
    expect(m.tx?.state).toBe('COMMITTED')
    expect(request).toHaveBeenCalledTimes(phase === 'poll' ? 2 : 1)
    expect(vi.getTimerCount()).toBe(0)
  } finally { vi.useRealTimers() }
})
it('limits task wall time including slow reads', async () => {
  vi.useFakeTimers()
  try {
    const m = readyDraft()
    m.validated = m.draft
    request.mockImplementation(() => new Promise(resolve => setTimeout(() => resolve({data:{id:'job', method:'config.apply', state:'running'}}), 9000)))
    const result = m.changeNetwork('apply').catch(e => e.message)
    await vi.advanceTimersByTimeAsync(120001)
    expect(m.busy).toBe(false)
    expect(await result).toBe('timeout')
    expect(request).toHaveBeenCalledTimes(12)
  } finally { vi.useRealTimers() }
})

it('reads the new draft even when MATCH is the only imported rule', async () => {
  const m = useManager()
  m.active = { revision: 1 } as import('./manager').Profile
  m.grants.push('config.diff')
  await expect(m.importNikkiRules(1)).rejects.toThrow('forbidden')
  m.grants.push('rules.import_nikki')
  await expect(m.importNikkiRules(2)).rejects.toThrow('conflict')
  expect(request).not.toHaveBeenCalled()
  request.mockResolvedValueOnce({ data: { revision: 2, rules: 0 } })
    .mockResolvedValueOnce({ data: { draft: { revision: 2, rules: [], default_action: { kind: 'BLOCK' } } } })
  expect(await m.importNikkiRules(1)).toBe(0)
  expect(request.mock.calls).toEqual([['{"revision":1}'], ['{"revision":2}']])
  expect(m.draft).toMatchObject({ revision: 2, default_action: { kind: 'BLOCK' } })
  expect(m.active?.revision).toBe(1)
})

it('accepts only safe Nikki diagnostics', async () => {
  const m = useManager()
  m.grants.push('rules.import_nikki')
  request.mockResolvedValueOnce({ error: { code: 'invalid', message: 'nikki:2:process' } })
  await expect(m.call('rules.import_nikki', { revision: 1 })).rejects.toMatchObject({ index: 2, reason: 'process' })
  request.mockResolvedValueOnce({ error: { code: 'invalid', message: 'nikki:2:private-canary' } })
  await expect(m.call('rules.import_nikki', { revision: 1 })).rejects.toMatchObject({ message: 'invalid' })
})
