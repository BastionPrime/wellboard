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

it('bounds all 23 payloads in UTF-8 bytes', () => {
  expect(Object.keys(limits)).toHaveLength(23)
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

import fixture from '../features/routes/acceptance-profile.json'
import { useDraft } from './draft'
it.each(['confirm','abort'] as const)('validates, saves, applies PREPARED and reconciles %s', async decision => {
  const m = useManager(), d = useDraft()
  m.grants = ['*']
  m.active = fixture
  d.sync(m.active, null)
  d.profile.rules[0].name = 'Updated'
  const profile = d.candidate(fixture)
  const tx = {id:'tx', revision:2, base_revision:1, profile_id:fixture.id, state:'PREPARED'}
  const waiting = {...tx, state:'WAITING_CONFIRMATION', deadline:new Date(Date.now()+30000).toISOString()}
  const terminal = {...tx, state:decision === 'confirm' ? 'COMMITTED' : 'ROLLED_BACK'}
  const fresh = decision === 'confirm' ? {...profile, revision:2} : fixture
  const task = (method:string, result:unknown) => ({id:'job', method, state:'done', result})
  for (const data of [{valid:true}, {revision:2}, tx, task('config.apply', waiting),
    decision === 'confirm' ? terminal : task('config.abort', terminal), terminal, {revision:fresh.revision}, fresh])
    request.mockResolvedValueOnce({data})
  await m.save(profile)
  d.sync(m.active,m.draft,true)
  expect(d.edited).toBe(false)
  expect(d.base.revision).toBe(1)
  expect(d.profile.revision).toBe(2)
  await m.changeNetwork('apply')
  await m.changeNetwork(decision)
  await m.refresh()
  d.sync(m.active,m.draft)
  expect(request.mock.calls.slice(0,5).map(([v]) => JSON.parse(v))).toEqual([{profile},{revision:1,profile},{},{revision:2},{id:'tx'}])
  expect(m.draft).toBeNull()
  expect(d.dirty).toBe(false)
  expect(d.base.revision).toBe(fresh.revision)
  expect(d.profile.rules[0].name).toBe(fresh.rules[0].name)
})
it('never sends local extra to Manager or saves a rejected profile', async () => {
  const m = useManager()
  m.grants = ['*']
  await expect(m.save({...fixture, extra:{lists:[],mappings:[],rule_sources:[],services:[]}})).rejects.toThrow('unsupported')
  request.mockResolvedValueOnce({data:{valid:false}})
  await expect(m.save(fixture)).rejects.toThrow('invalid')
  expect(request).toHaveBeenCalledTimes(1)
  expect(m.draft).toBeNull()
})
