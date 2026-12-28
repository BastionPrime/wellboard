import { beforeEach, describe, it, expect, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { t } from '../i18n'
import { useDraft } from './draft'
import type { Profile } from './manager'
import { setupGate, shutdownProblem, startupProblem, useManager, type Setup } from './manager'
const request = vi.fn()
beforeEach(async () => {
  setActivePinia(createPinia())
  request.mockReset()
  vi.stubGlobal('window', {
    L: {
      require: async () => ({
        declare: ({ method, object }: { method: string; object: string }) =>
          method === 'access'
            ? async () => ({
                ubus: { wellboard: ['status', 'config.get', 'config.save'] },
              })
            : object === 'wellboard.setup'
              ? async () => (setupReply as { data?: Setup; error?: unknown })
              : request,
      }),
    },
  })
  setupReply = {}
  await useManager().connect()
})
let setupReply: { data?: Setup; error?: unknown } = {}

function setupObj(overrides: Partial<Setup> = {}): Setup {
  return {
    enabled: false,
    configured: false,
    manager_running: false,
    core_running: false,
    off_verified: true,
    ...overrides,
  }
}

describe('setup gate', () => {
  it('classifies a clean router, disabled and manager fault', () => {
    expect(setupGate(setupObj())).toBe('unconfigured')
    expect(setupGate(setupObj({ configured: true }))).toBe('off')
    expect(setupGate(setupObj({ enabled: true }))).toBe('fault')
    expect(setupGate(setupObj({ configured: true, enabled: true, manager_running: true, core_running: true }))).toBe('')
    expect(setupGate(setupObj({ manager_running: true }))).toBe('unverified')
  })
  it('does not report VPN off with a running core and missing manager', () => {
    expect(setupGate(setupObj({ core_running: true }))).toBe('unverified')
    expect(setupGate(setupObj({ enabled: true, core_running: true }))).toBe('fault')
  })
  it('requires explicit verification before reporting off or allowing first setup', () => {
    for (const configured of [true, false]) {
      for (const off_verified of [false, undefined, 'true' as unknown as boolean]) {
        expect(setupGate(setupObj({ configured, off_verified }))).toBe('unverified')
      }
    }
  })
  it('does not call setup.status without a wellboard.setup grant', async () => {
    const m = useManager()
    const probe = vi.fn(async () => setupObj())
    vi.stubGlobal('window', {
      L: {
        require: async () => ({
          declare: ({ object }: { object: string }) =>
            object === 'wellboard.setup'
              ? probe
              : async () => ({ ubus: { wellboard: ['status', 'config.get'] } }),
        }),
      },
    })
    await m.connect()
    expect(probe).not.toHaveBeenCalled()
    expect(m.setup).toBeNull()
    expect(m.ready).toBe(true)
  })
  it('reads setup status under explicit and wildcard grants', async () => {
    const m = useManager()
    vi.stubGlobal('window', {
      L: {
        require: async () => ({
          declare: ({ object }: { object: string }) =>
            object === 'wellboard.setup'
              ? async () => setupObj({ configured: true })
              : async () => ({ ubus: { wellboard: ['status'], 'wellboard.setup': ['status'] } }),
        }),
      },
    })
    await m.connect()
    expect(m.setup).toEqual(setupObj({ configured: true }))
    vi.stubGlobal('window', {
      L: {
        require: async () => ({
          declare: ({ object }: { object: string }) =>
            object === 'wellboard.setup'
              ? async () => setupObj({ enabled: true, manager_running: true })
              : async () => ({ ubus: { wellboard: ['status'], '*': ['status'] } }),
        }),
      },
    })
    m.clear()
    await m.connect()
    expect(m.setup?.enabled).toBe(true)
  })
  it('keeps setup null on errors, garbage shapes and foreign methods', async () => {
    const m = useManager()
    for (const reply of [
      { error: { code: 'unknown_method' } },
      { data: setupObj() },
      { ...setupObj(), enabled: 'yes' },
      { enabled: true, configured: false, manager_running: false },
      {},
    ]) {
      vi.stubGlobal('window', {
        L: {
          require: async () => ({
            declare: ({ object }: { object: string }) =>
              object === 'wellboard.setup'
                ? async () => reply
                : async () => ({ ubus: { wellboard: ['status'], 'wellboard.setup': ['status', 'stop'] } }),
          }),
        },
      })
      await m.connect()
      expect(m.setup).toBeNull()
      expect(m.ready).toBe(true)
    }
  })
  it('keeps the startup fault on a transient probe failure and reads recovery without starting VPN', async () => {
    const m = useManager()
    const fault = setupObj({ enabled: true, configured: true, off_verified: false, core_running: true })
    const probe = vi.fn().mockResolvedValueOnce(fault).mockRejectedValueOnce(Error('timeout'))
      .mockResolvedValueOnce({ ...fault, manager_running: true })
    const methods: string[] = []
    vi.stubGlobal('window', { L: { require: async () => ({
      declare: ({ object, method }: { object: string; method: string }) => {
        methods.push(`${object}.${method}`)
        return object === 'session'
          ? async () => ({ ubus: { wellboard: ['status'], 'wellboard.setup': ['status'] } })
          : probe
      },
    }) } })
    await m.connect()
    await m.retrySetup()
    expect(m.setup).toEqual(fault)
    await m.retrySetup()
    expect(m.setup && setupGate(m.setup)).toBe('')
    expect(methods).toEqual(['session.access', ...Array(3).fill('wellboard.setup.status')])
    expect(m.busy).toBe(false)
  })
  it('retries the probe and never fakes a state', async () => {
    const m = useManager()
    let reply: unknown = { error: { code: 'timeout' } }
    vi.stubGlobal('window', {
      L: {
        require: async () => ({
          declare: ({ object }: { object: string }) =>
            object === 'wellboard.setup'
              ? async () => reply
              : async () => ({ ubus: { wellboard: ['status'], 'wellboard.setup': ['status'] } }),
        }),
      },
    })
    await m.connect()
    expect(m.setup).toBeNull()
    reply = setupObj()
    await m.retrySetup()
    expect(m.setup).toEqual(setupObj())
    m.busy = true
    await m.retrySetup()
    expect(m.setup).toEqual(setupObj())
  })
})

describe('setup wizard', () => {
  function wizardRpc(handlers: {
    ubus?: Record<string, string[]>
    preview?: () => unknown
    create?: () => unknown
    start?: (confirm: string) => unknown
    stop?: (confirm: string) => unknown
    status?: () => unknown
  }) {
    const calls: Array<{
      object?: string
      method?: string
      params?: unknown
      reject?: unknown
      args: unknown[]
    }> = []
    vi.stubGlobal('window', {
      L: {
        require: async () => ({
          declare: (opts: {
            object?: string
            method?: string
            params?: unknown
            reject?: unknown
          }) =>
            async (...args: unknown[]) => {
              calls.push({
                object: opts.object,
                method: opts.method,
                params: opts.params,
                reject: opts.reject,
                args,
              })
              if (opts.method === 'access')
                return {
                  ubus: handlers.ubus ?? {
                    wellboard: ['status', 'config.get', 'config.save'],
                    'wellboard.setup': ['status', 'preview', 'create'],
                  },
                }
              if (opts.object === 'wellboard.setup') {
                if (opts.method === 'vpn_on') return handlers.start?.(String(args[0]))
                if (opts.method === 'vpn_off') return handlers.stop?.(String(args[0]))
                if (opts.method === 'preview')
                  return handlers.preview ? handlers.preview() : { error: { code: 'unknown_method' } }
                if (opts.method === 'create')
                  return handlers.create ? handlers.create() : { error: { code: 'unknown_method' } }
                if (opts.method === 'status')
                  return handlers.status ? handlers.status() : setupObj()
              }
              return {}
            },
        }),
      },
    })
    return calls
  }
  const plan = { lan: 'br-lan', wan: 'wan1', port: 7893, dns: 0, ipv6: true }
  const jobId = '1234567890abcdef1234567890abcdef'
  const stopGrants = { wellboard: ['config.apply'], 'wellboard.setup': ['status', 'vpn_off'] }
  const startGrants = { wellboard: ['config.apply'], 'wellboard.setup': ['status', 'vpn_off', 'vpn_on'] }
  it('requires activation, shutdown, status and apply permissions to start', async () => {
    for (const ubus of [stopGrants, { ...startGrants, wellboard: ['config.save'] },
      { ...startGrants, 'wellboard.setup': ['vpn_on', 'status'] },
      { ...startGrants, 'wellboard.setup': ['vpn_on', 'vpn_off'] }]) {
      const calls = wizardRpc({ ubus, status: () => setupObj({ configured: true }) })
      const m = useManager()
      await m.connect()
      await expect(m.enableVpn()).rejects.toThrow('forbidden')
      expect(calls.some(c => c.method === 'vpn_on')).toBe(false)
    }
  })
  it('starts once from a verified stopped state and checks the services again', async () => {
    let started = false
    const calls = wizardRpc({ ubus: startGrants, start: confirm => {
      if (confirm === 'apply-profile') return { id: jobId, state: 'running' }
      started = true; return { id: jobId, state: 'done' }
    },
      status: () => setupObj({ configured: true, enabled: started, off_verified: !started, manager_running: started, core_running: started }) })
    const m = useManager()
    await m.connect()
    expect(m.canEnableVpn()).toBe(true)
    const work = m.enableVpn()
    await expect(m.enableVpn()).rejects.toThrow('busy')
    await work
    expect(calls.filter(c => c.method === 'vpn_on').map(c => c.args)).toEqual([['apply-profile'], [`poll:${jobId}`]])
    expect(calls[calls.length - 1].method).toBe('status')
    expect(m.canEnableVpn()).toBe(false)
    await expect(m.enableVpn()).rejects.toThrow('conflict')
  })
  it('waits beyond the old timeout, never accepts runtime flags alone, and does not repeat the start', async () => {
    vi.useFakeTimers()
    try {
      let polls = 0
      const calls = wizardRpc({ ubus: startGrants, start: confirm => {
        if (confirm === 'apply-profile') return { id: jobId, state: 'running' }
        if (++polls === 27) throw Error('transport interrupted')
        return { id: jobId, state: polls >= 100 ? 'done' : 'running' }
      }, status: () => setupObj({ configured: true, enabled: polls > 0, manager_running: polls > 0, core_running: polls > 0, off_verified: polls === 0 }) })
      const m = useManager()
      await m.connect()
      const work = m.enableVpn()
      await vi.advanceTimersByTimeAsync(30_000)
      expect(m.busy).toBe(true)
      expect(calls.filter(c => c.method === 'status')).toHaveLength(1)
      await expect(m.disableVpn()).rejects.toThrow('busy')
      await vi.advanceTimersByTimeAsync(75_000)
      await work
      expect(m.busy).toBe(false)
      expect(calls.filter(c => c.args[0] === 'apply-profile')).toHaveLength(1)
      expect(calls.filter(c => c.args[0] === `poll:${jobId}`)).toHaveLength(100)
    } finally { vi.useRealTimers() }
  })
  it('ends an unconfirmed start at the deadline without reissuing it', async () => {
    vi.useFakeTimers()
    try {
      const calls = wizardRpc({ ubus: startGrants, start: () => ({ id: jobId, state: 'running' }), status: () => setupObj({ configured: true }) })
      const m = useManager()
      await m.connect()
      const result = expect(m.enableVpn()).rejects.toThrow('timeout')
      await vi.advanceTimersByTimeAsync(211_000)
      await result
      expect(m.busy).toBe(false)
      expect(calls.filter(c => c.args[0] === 'apply-profile')).toHaveLength(1)
    } finally { vi.useRealTimers() }
  })
  it('rejects a foreign completion and never repeats a mutating call', async () => {
    const calls = wizardRpc({ ubus: startGrants, start: confirm => confirm === 'apply-profile'
      ? { id: jobId, state: 'running' } : { id: '0'.repeat(32), state: 'done' },
      status: () => setupObj({ configured: true }) })
    const m = useManager()
    await m.connect()
    await expect(m.enableVpn()).rejects.toThrow('unavailable')
    expect(calls.filter(c => c.args[0] === 'apply-profile')).toHaveLength(1)
  })
  it('stops polling on logout', async () => {
    vi.useFakeTimers()
    try {
      const calls = wizardRpc({ ubus: startGrants, start: () => ({ id: jobId, state: 'running' }), status: () => setupObj({ configured: true }) })
      const m = useManager()
      await m.connect()
      const work = m.enableVpn()
      const result = expect(work).rejects.toThrow('forbidden')
      await vi.advanceTimersByTimeAsync(2000)
      m.clear()
      await vi.advanceTimersByTimeAsync(2000)
      await result
      expect(m.setup).toBeNull()
      expect(calls.filter(c => c.args[0] === 'apply-profile')).toHaveLength(1)
    } finally { vi.useRealTimers() }
  })
  it('does not start while cleanup is unverified or setup is incomplete', async () => {
    for (const status of [setupObj(), setupObj({ configured: true, off_verified: false })]) {
      const calls = wizardRpc({ ubus: startGrants, status: () => status })
      const m = useManager()
      await m.connect()
      await expect(m.enableVpn()).rejects.toThrow('conflict')
      expect(calls.some(c => c.method === 'vpn_on')).toBe(false)
    }
  })
  it.each([
    ['nikki_not_idle', 'остановку Nikki'], ['nikki_routes', 'таблиц маршрутизации'],
    ['nikki_device', 'виртуального интерфейса'], ['nikki_check', 'состояние Nikki'],
  ])('shows %s only after verifying that WellBoard stayed off', async (error, message) => {
    const calls = wizardRpc({ ubus: startGrants, start: confirm => confirm === 'apply-profile' ? { id: jobId, state: 'running' } : { id: jobId, state: 'failed', failure: error }, status: () => setupObj({ configured: true }) })
    const m = useManager()
    await m.connect()
    const result = await m.enableVpn().catch(e => e)
    expect(startupProblem(result, m.setup)).toContain(message)
    expect(startupProblem(result, null)).toContain('не подтверждён')
    expect(startupProblem(result, setupObj({ configured: true, off_verified: false }))).not.toContain(message)
    expect(startupProblem(new Error('secret-marker'), m.setup)).not.toContain('secret-marker')
    expect(calls[calls.length - 1]?.method).toBe('status')
    expect(m.canEnableVpn()).toBe(true)
    expect(m.canDisableVpn()).toBe(true)
  })
  it('rejects premature startup success and preserves retry after rollback', async () => {
    wizardRpc({ ubus: startGrants, start: confirm => ({ id: jobId, state: confirm === 'apply-profile' ? 'running' : 'done' }), status: () => setupObj({ configured: true }) })
    const m = useManager()
    await m.connect()
    await expect(m.enableVpn()).rejects.toThrow('unavailable')
    expect(m.busy).toBe(false)
    expect(m.canEnableVpn()).toBe(true)
  })
  it.each(['vpn_on', 'vpn_off'])('rejects %s when the session expires instead of reporting success', async method => {
    const expired = () => { throw Object.assign(new Error(), { status: 403 }) }
    wizardRpc({ ubus: startGrants, start: expired, stop: expired, status: () => setupObj({ configured: true }) })
    const m = useManager()
    await m.connect()
    await expect(method === 'vpn_on' ? m.enableVpn() : m.disableVpn()).rejects.toThrow('forbidden')
    expect(m.session).toBe('expired')
    expect(m.ready).toBe(false)
    expect(m.setup).toBeNull()
  })
  it('rejects a late successful start reply after logout', async () => {
    let release!: () => void
    const pending = new Promise<void>(resolve => { release = resolve })
    wizardRpc({ ubus: startGrants, start: async () => { await pending; return { started: true } },
      status: () => setupObj({ configured: true }) })
    const m = useManager()
    await m.connect()
    const work = m.enableVpn()
    m.clear()
    release()
    await expect(work).rejects.toThrow('forbidden')
    expect(m.setup).toBeNull()
  })
  it('does not retain an old off confirmation when the status check fails', async () => {
    let fail = false
    wizardRpc({ ubus: startGrants, start: () => { fail = true; return { error: 'unavailable' } },
      status: () => fail ? { error: 'unavailable' } : setupObj({ configured: true }) })
    const m = useManager()
    await m.connect()
    await expect(m.enableVpn()).rejects.toThrow('unavailable')
    expect(m.setup).toBeNull()
    expect(m.canEnableVpn()).toBe(false)
  })
  it('refuses shutdown without dedicated, status and apply grants', async () => {
    for (const ubus of [
      { ...stopGrants, wellboard: ['config.save'] },
      { ...stopGrants, 'wellboard.setup': ['status'] },
      { ...stopGrants, 'wellboard.setup': ['vpn_off'] },
    ]) {
      const calls = wizardRpc({ ubus })
      const m = useManager()
      await m.connect()
      await expect(m.disableVpn()).rejects.toThrow('forbidden')
      expect(calls.some(c => c.method === 'vpn_off')).toBe(false)
    }
  })
  it('sends one confirmation and verifies shutdown independently', async () => {
    let stopped = false
    const calls = wizardRpc({ ubus: stopGrants, stop: () => { stopped = true; return { stopped } },
      status: () => setupObj({ configured: true, enabled: !stopped, off_verified: stopped }) })
    const m = useManager()
    await m.connect()
    const work = m.disableVpn()
    await expect(m.disableVpn()).rejects.toThrow('busy')
    await work
    expect(calls.filter(c => c.method === 'vpn_off')).toEqual([{ object: 'wellboard.setup', method: 'vpn_off', params: ['confirm'], args: ['restore-routing'], reject: true }])
    expect(calls[calls.length - 1]?.method).toBe('status')
    expect(m.setup?.off_verified).toBe(true)
  })
  it('waits for shutdown past the old timeout, retries lost polls only, and verifies the result', async () => {
    vi.useFakeTimers()
    try {
      let polls = 0
      const calls = wizardRpc({ ubus: stopGrants, stop: confirm => {
        if (confirm === 'restore-routing') return { id: jobId, state: 'running' }
        if (++polls === 13) throw Error('lost response')
        if (polls === 14) return new Promise(() => {})
        return { id: jobId, state: polls >= 16 ? 'done' : 'running' }
      }, status: () => setupObj({ configured: true, enabled: polls < 10, manager_running: polls < 10, core_running: polls < 10, off_verified: polls >= 10 }) })
      const m = useManager()
      await m.connect()
      const work = m.disableVpn()
      await vi.advanceTimersByTimeAsync(15_000)
      expect(m.busy).toBe(true)
      expect(calls.filter(c => c.method === 'status')).toHaveLength(1)
      await expect(m.disableVpn()).rejects.toThrow('busy')
      await vi.advanceTimersByTimeAsync(20_000)
      await work
      expect(m.busy).toBe(false)
      expect(calls.filter(c => c.method === 'vpn_off').map(c => c.args)).toEqual([['restore-routing'], ...Array(16).fill([`poll:${jobId}`])])
      expect(calls.some(c => c.method === 'vpn_on')).toBe(false)
      expect(calls[calls.length - 1]?.method).toBe('status')
      expect(m.setup?.off_verified).toBe(true)
    } finally { vi.useRealTimers() }
  })
  it('times out shutdown after 75 seconds even if status already shows off', async () => {
    vi.useFakeTimers()
    try {
      const calls = wizardRpc({ ubus: stopGrants, stop: () => ({ id: jobId, state: 'running' }), status: () => setupObj({ configured: true }) })
      const m = useManager()
      await m.connect()
      const result = expect(m.disableVpn()).rejects.toThrow('timeout')
      await vi.advanceTimersByTimeAsync(74_000)
      expect(m.busy).toBe(true)
      await vi.advanceTimersByTimeAsync(1000)
      await result
      expect(m.busy).toBe(false)
      expect(calls.filter(c => c.args[0] === 'restore-routing')).toHaveLength(1)
    } finally { vi.useRealTimers() }
  })
  it.each([
    [{ id: '0'.repeat(32), state: 'done' }, 'unavailable'],
    [{ id: jobId, state: 'failed', failure: 'runtime_conflict' }, 'runtime_conflict'],
    [{ id: jobId, state: 'done', failure: 'runtime_conflict' }, 'unavailable'],
    [{ stopped: true }, 'unavailable'],
  ])('rejects invalid or failed shutdown completion %j even if status is off', async (reply, error) => {
    const calls = wizardRpc({ ubus: stopGrants, stop: confirm => confirm === 'restore-routing' ? { id: jobId, state: 'running' } : reply, status: () => setupObj({ configured: true }) })
    const m = useManager()
    await m.connect()
    await expect(m.disableVpn()).rejects.toThrow(error)
    expect(calls.filter(c => c.method === 'vpn_off').map(c => c.args)).toEqual([['restore-routing'], [`poll:${jobId}`]])
    expect(m.busy).toBe(false)
  })
  it.each(['transport', 'rpc', 'job'])('expires the session on shutdown poll (%s)', async kind => {
    const calls = wizardRpc({ ubus: stopGrants, stop: confirm => {
      if (confirm === 'restore-routing') return { id: jobId, state: 'running' }
      if (kind === 'transport') throw Object.assign(new Error(), { status: 403 })
      return kind === 'rpc' ? { error: 'forbidden' } : { id: jobId, state: 'failed', failure: 'forbidden' }
    }, status: () => setupObj({ configured: true }) })
    const m = useManager()
    await m.connect()
    await expect(m.disableVpn()).rejects.toThrow('forbidden')
    expect(m.session).toBe('expired')
    expect(m.setup).toBeNull()
    expect(calls.filter(c => c.method === 'vpn_off').map(c => c.args)).toEqual([['restore-routing'], [`poll:${jobId}`]])
  })
  it.each([
    { enabled: true }, { manager_running: true }, { core_running: true }, { off_verified: false }, { off_verified: undefined },
  ])('rejects asynchronous done with unverified stopped status %j', async flags => {
    wizardRpc({ ubus: stopGrants, stop: confirm => ({ id: jobId, state: confirm === 'restore-routing' ? 'running' : 'done' }), status: () => setupObj({ configured: true, ...flags }) })
    const m = useManager()
    await m.connect()
    await expect(m.disableVpn()).rejects.toThrow('unavailable')
    expect(m.busy).toBe(false)
  })
  it('never retries the shutdown mutation even when its reply is lost', async () => {
    const calls = wizardRpc({ ubus: stopGrants, stop: () => { throw Error('lost response') }, status: () => setupObj({ configured: true }) })
    const m = useManager()
    await m.connect()
    await expect(m.disableVpn()).rejects.toThrow('lost response')
    expect(calls.filter(c => c.method === 'vpn_off').map(c => c.args)).toEqual([['restore-routing']])
  })
  it('uses the post-failure status and never displays an arbitrary RPC message', async () => {
    const running = setupObj({ enabled: true, configured: true, manager_running: true, core_running: true, off_verified: false })
    const conflict = new Error('runtime_conflict')
    expect(shutdownProblem(conflict, running)).toContain('Службы VPN продолжают работать')
    expect(shutdownProblem(conflict, null)).not.toContain('продолжают работать')
    expect(shutdownProblem(new Error('secret-marker'), running)).not.toContain('secret-marker')
    const incomplete = setupObj({ configured: true, off_verified: false })
    let status: Setup | null = running
    wizardRpc({ ubus: stopGrants, stop: () => { status = incomplete; return { error: 'unavailable' } }, status: () => status })
    const m = useManager()
    await m.connect()
    await expect(m.disableVpn()).rejects.toThrow('unavailable')
    expect(shutdownProblem(conflict, m.setup)).toContain('Отключение не завершено')
    expect(m.canEnableVpn()).toBe(false)
    expect(m.canDisableVpn()).toBe(true)
  })
  it('drops stale status if rechecking a process conflict fails', async () => {
    let failed = false
    wizardRpc({ ubus: stopGrants, stop: () => { failed = true; return { error: 'runtime_conflict' } },
      status: () => failed ? null : setupObj({ enabled: true, manager_running: true, core_running: true, off_verified: false }) })
    const m = useManager()
    await m.connect()
    await expect(m.disableVpn()).rejects.toThrow('runtime_conflict')
    expect(m.setup).toBeNull()
  })
  it('rejects apparent success when network cleanup is incomplete', async () => {
    wizardRpc({ ubus: stopGrants, stop: () => ({ stopped: true }), status: () => setupObj({ off_verified: false }) })
    const m = useManager()
    await m.connect()
    await expect(m.disableVpn()).rejects.toThrow('unavailable')
    expect(m.busy).toBe(false)
    expect(m.setup?.off_verified).toBe(false)
  })


  it('asks for a preview only with setup grants and config.save', async () => {
    const m = useManager()
    await expect(m.openSetupWizard()).rejects.toThrow('forbidden')
    expect(m.setupPhase).toBe('idle')
    expect(m.setupPreview).toBeNull()
    const calls = wizardRpc({ preview: () => plan })
    await m.connect()
    expect(m.hasSetupMethod('preview')).toBe(true)
    expect(m.hasSetupMethod('create')).toBe(true)
    await m.openSetupWizard()
    expect(m.setupPhase).toBe('previewing')
    expect(m.setupPreview).toEqual(plan)
    expect(m.busy).toBe(false)
    const preview = calls.find(c => c.method === 'preview')
    expect(preview).toMatchObject({ object: 'wellboard.setup', params: [], reject: true })
    expect(preview?.args).toEqual([])
    expect(request).not.toHaveBeenCalled()
  })

  it('requires config.save and honours wildcard setup grants', async () => {
    wizardRpc({
      ubus: { wellboard: ['status'], 'wellboard.setup': ['status', 'preview', 'create'] },
    })
    const m = useManager()
    await m.connect()
    await expect(m.openSetupWizard()).rejects.toThrow('forbidden')
    expect(m.setupPhase).toBe('idle')
    wizardRpc({
      ubus: { wellboard: ['status', 'config.save'], '*': ['preview', 'create'] },
      preview: () => plan,
    })
    await m.connect()
    expect(m.hasSetupMethod('create')).toBe(true)
    await m.openSetupWizard()
    expect(m.setupPhase).toBe('previewing')
  })

  it('creates only after explicit confirmation, reusing the preview values', async () => {
    const calls = wizardRpc({
      preview: () => plan,
      create: () => ({ created: true }),
      status: () => setupObj({ configured: true }),
    })
    const m = useManager()
    await m.connect()
    await m.openSetupWizard()
    await m.createFromSetup()
    expect(m.setupPhase).toBe('done')
    expect(m.setup?.configured).toBe(true)
    expect(m.setupPreview).toEqual(plan)
    const create = calls.find(c => c.method === 'create')
    expect(create).toMatchObject({ object: 'wellboard.setup', params: ['lan', 'wan'], reject: true })
    expect(create?.args).toEqual([plan.lan, plan.wan])
    expect(calls.filter(c => c.object === 'wellboard.setup').map(c => c.method)).toEqual([
      'status',
      'preview',
      'create',
      'status',
    ])
  })

  it('confirms both uplinks exactly as previewed', async () => {
    const calls = wizardRpc({ preview: () => ({ ...plan, wan: 'wan', wan2: 'wanb' }),
      create: () => ({ created: true }), status: () => setupObj({ configured: true }) })
    const m = useManager()
    await m.connect()
    await m.openSetupWizard()
    await m.createFromSetup()
    expect(calls.find(c => c.method === 'create')).toMatchObject({ params: ['lan', 'wan', 'wan2'], args: [plan.lan, 'wan', 'wanb'] })
  })

  it('does not present an ambiguous network as a missing Manager', async () => {
    wizardRpc({ preview: () => ({ error: 'setup_conflict' }) })
    const m = useManager()
    await m.connect()
    await expect(m.openSetupWizard()).rejects.toThrow('setup_conflict')
    expect(m.setupPreview).toBeNull()
    expect(m.setupError).toContain('mwan3')
  })

  it('renders preview refusals and invalid shapes as readable errors', async () => {
    const cases: Array<[unknown, string]> = [
      [{ error: 'conflict' }, 'rpc.conflict'],
      [{ error: 'forbidden' }, 'rpc.forbidden'],
      [{ error: 'unavailable' }, 'rpc.unavailable'],
      [{ error: 'puzzling' }, 'rpc.unavailable'],
      [{ ...plan, wan2: plan.wan }, 'rpc.invalid'],
      [{ ...plan, port: 22 }, 'rpc.invalid'],
      [{ ...plan, dns: 1 }, 'rpc.invalid'],
      [{ ...plan, ipv6: false }, 'rpc.invalid'],
      [{}, 'rpc.invalid'],
    ]
    for (const [reply, key] of cases) {
      wizardRpc({ preview: () => reply })
      const m = useManager()
      await m.connect()
      await expect(m.openSetupWizard()).rejects.toThrow()
      expect(m.setupPhase).toBe('failed')
      expect(m.setupPreview).toBeNull()
      expect(m.setupError).toBe(t(key))
      expect(m.ready).toBe(true)
    }
  })

  it('keeps the session on a refused create and retries from a fresh preview', async () => {
    let reply: unknown = { error: 'conflict' }
    wizardRpc({ preview: () => plan, create: () => reply, status: () => setupObj({ configured: !!(reply as { created?: boolean }).created }) })
    const m = useManager()
    await m.connect()
    await m.openSetupWizard()
    await expect(m.createFromSetup()).rejects.toThrow('conflict')
    expect(m.setupPhase).toBe('failed')
    expect(m.setupError).toBe(t('rpc.conflict'))
    expect(m.ready).toBe(true)
    reply = { created: true }
    await m.openSetupWizard()
    expect(m.setupPhase).toBe('previewing')
    await m.createFromSetup()
    expect(m.setupPhase).toBe('done')
  })

  it('requires a configured, stopped profile after create', async () => {
    wizardRpc({ preview: () => plan, create: () => ({ created: true }) })
    const m = useManager()
    await m.connect()
    await m.openSetupWizard()
    await expect(m.createFromSetup()).rejects.toThrow('unavailable')
    expect(m.setupPhase).toBe('failed')
    await m.retrySetup()
    expect(m.setupPhase).toBe('idle')
    expect(m.setupPreview).toBeNull()
  })

  it('guards against duplicate create calls and reopening during create', async () => {
    let release!: (v: unknown) => void
    const gate = new Promise<unknown>(resolve => {
      release = resolve
    })
    const calls = wizardRpc({
      preview: () => plan,
      create: () => gate,
      status: () => setupObj({ configured: true }),
    })
    const m = useManager()
    await m.connect()
    await m.openSetupWizard()
    const work = m.createFromSetup()
    await expect(m.createFromSetup()).rejects.toThrow('busy')
    const before = calls.length
    await m.openSetupWizard()
    expect(calls.length).toBe(before)
    release({ created: true })
    await work
    expect(m.setupPhase).toBe('done')
    expect(calls.filter(c => c.method === 'create')).toHaveLength(1)
  })

  it('releases busy and reports a hung preview as timeout', async () => {
    vi.useFakeTimers()
    try {
      wizardRpc({ preview: () => new Promise(() => {}) })
      const m = useManager()
      await m.connect()
      const work = m.openSetupWizard().catch((e: Error) => e.message)
      await vi.advanceTimersByTimeAsync(16000)
      expect(await work).toBe('timeout')
      expect(m.setupPhase).toBe('failed')
      expect(m.setupError).toBe(t('rpc.timeout'))
      expect(m.busy).toBe(false)
    } finally {
      vi.useRealTimers()
    }
  })

  it('ignores a preview that arrives after logout', async () => {
    let release!: (v: unknown) => void
    wizardRpc({
      preview: () => new Promise<unknown>(resolve => {
        release = resolve
      }),
      status: () => setupObj(),
    })
    const m = useManager()
    await m.connect()
    const work = m.openSetupWizard()
    m.clear()
    release(plan)
    await work
    expect(m.setupPhase).toBe('idle')
    expect(m.setupPreview).toBeNull()
    expect(m.busy).toBe(false)
  })

  it('does not reopen the sheet when a create ends after close', async () => {
    let release!: (v: unknown) => void
    wizardRpc({
      preview: () => plan,
      create: () =>
        new Promise<unknown>(resolve => {
          release = resolve
        }),
      status: () => setupObj({ configured: true }),
    })
    const m = useManager()
    await m.connect()
    await m.openSetupWizard()
    const work = m.createFromSetup()
    m.closeSetup()
    expect(m.setupPhase).toBe('idle')
    release({ created: true })
    await work
    expect(m.setupPhase).toBe('idle')
    expect(m.setupPreview).toBeNull()
  })

  it('clears wizard state together with the session', async () => {
    wizardRpc({ preview: () => plan })
    const m = useManager()
    await m.connect()
    await m.openSetupWizard()
    m.clear()
    expect(m.setupPhase).toBe('idle')
    expect(m.setupPreview).toBeNull()
    expect(m.setupError).toBe('')
  })
})

describe('rpcd v0', () => {
  it('adds a private URL only to the initial request and recovers the opaque profile by revision', async () => {
    const m = readyDraft()
    const cache = new Map<string,string>()
    vi.stubGlobal('sessionStorage', { getItem: cache.get.bind(cache), setItem: cache.set.bind(cache), removeItem: cache.delete.bind(cache) })
    const draft = { ...m.active, revision: 6, subscriptions: [{id:'sub', name:'Office',enabled:false, url_ref:'opaque'}] }
    request.mockResolvedValueOnce({data:{revision:6}}).mockResolvedValueOnce({data:{active:m.active,draft}})
    await m.saveSubscriptionURL('Office','https://example.invalid/marker',false)
    expect(request.mock.calls.map(x=>JSON.parse(x[0]))).toEqual([{revision:5,name:'Office',url:'https://example.invalid/marker',enabled:false},{revision:6}])
    expect(m.draft).toEqual(draft)
    expect(JSON.stringify(m.$state)).not.toContain('marker')
    expect([...cache.values()]).toEqual(['6'])
  })
  it('rejects duplicate URLs without applying, discarding the draft or echoing private data', async () => {
    const m = readyDraft()
    const prior = m.draft
    request.mockResolvedValueOnce({error:{code:'conflict',message:'subscription:duplicate'}})
    await expect(m.saveSubscriptionURL('Other','https://example.invalid/marker',true)).rejects.toThrow('subscription:duplicate')
    expect(m.draft).toBe(prior)
    expect(m.busy).toBe(false)
    expect(request).toHaveBeenCalledTimes(1)
  })
  it('does not send a URL without edit rights', async () => {
    const m = readyDraft()
    m.grants=['subscriptions.add','config.diff']
    await expect(m.saveSubscriptionURL('Other','https://example.invalid/marker',true)).rejects.toThrow('forbidden')
    expect(request).not.toHaveBeenCalled()
  })
  it('stages replacement by subscription ID and keeps the existing profile private', async () => {
    const m = readyDraft()
    const sub = { id: 'existing', name: 'Old', url_ref: 'prior', enabled: true }
    m.active!.subscriptions = [sub]
    m.draft!.subscriptions = [sub]
    const draft = { ...m.draft, revision: 6, subscriptions: [{...sub, name:'New', url_ref:'fresh', enabled:false}] }
    request.mockResolvedValueOnce({data:{revision:6}}).mockResolvedValueOnce({data:{active:m.active,draft}})
    await m.saveSubscriptionURL('New','https://example.invalid/replacement',false,'existing')
    expect(request.mock.calls.map(x=>JSON.parse(x[0]))).toEqual([{id:'existing',revision:5,name:'New',url:'https://example.invalid/replacement',enabled:false},{revision:6}])
    expect(m.active!.subscriptions[0].url_ref).toBe('prior')
    expect(m.draft).toEqual(draft)
    expect(JSON.stringify(m.$state)).not.toContain('example.invalid')
  })
  it('never treats an unknown or unauthorized subscription as a new one', async () => {
    const m = readyDraft()
    m.draft!.subscriptions = []
    await expect(m.saveSubscriptionURL('New','https://example.invalid/sub',true,'gone')).rejects.toThrow('conflict')
    m.grants=['config.diff','config.save','subscriptions.add','subscriptions.refresh']
    await expect(m.saveSubscriptionURL('New','https://example.invalid/sub',true,'gone')).rejects.toThrow('forbidden')
    expect(request).not.toHaveBeenCalled()
  })
  it.each([true, false])('keeps unchanged subscription state, draft=%s', async hasDraft => {
    const m = readyDraft()
    m.active!.subscriptions = [{id:'sub',name:'Source',enabled:true}]
    if (hasDraft) m.draft!.subscriptions = m.active!.subscriptions
    else m.setDraft(null)
    const prior = m.draft
    m.validated = prior
    const result = {revision:m.profile!.revision}
    request.mockResolvedValueOnce({data:{id:'job',method:'subscriptions.refresh',state:'done',result}})
    await expect(m.refreshSubscription('sub')).resolves.toBeNull()
    expect(m.draft).toBe(prior)
    expect(m.validated).toBe(prior)
    expect(m.pendingRevision).toBeUndefined()
    expect(request).toHaveBeenCalledTimes(1)
    expect(m.busy).toBe(false)
  })
  it('reads the refreshed subscription draft without changing active routes', async () => {
    const m = useManager()
    m.grants.push('subscriptions.refresh', 'tasks.get', 'config.diff')
    const active = { id: 'test', revision: 1, subscriptions: [{ id: 'sub', name: 'Source', enabled: true }], servers: [] } as unknown as import('./manager').Profile
    m.active = active
    request.mockResolvedValueOnce({ data: { id: 'job', method: 'subscriptions.refresh', state: 'done', result: { revision: 2 } } })
      .mockResolvedValueOnce({ data: { active, draft: { ...active, revision: 2, servers: [
        { subscription_id: 'sub' }, { subscription_id: 'other' }, { subscription_id: 'sub', disabled: true }, { subscription_id: 'sub', missing: true },
      ] } } })
    await expect(m.refreshSubscription('sub')).resolves.toBe(1)
    expect(request.mock.calls).toEqual([['{"id":"sub"}'], ['{"revision":2}']])
    expect(m.active.servers).toHaveLength(0)
    expect(m.draft?.servers).toHaveLength(4)
    expect(m.pendingRevision).toBeUndefined()
    expect(m.busy).toBe(false)
  })
  it('keeps the existing draft on a subscription device limit', async () => {
    const m = useManager()
    m.grants.push('subscriptions.refresh', 'tasks.get', 'config.diff')
    m.active = { id: 'test', revision: 1, subscriptions: [{ id: 'sub', enabled: true }] } as import('./manager').Profile
    m.setDraft({ ...m.active, revision: 2 })
    request.mockResolvedValueOnce({ data: { id: 'job', method: 'subscriptions.refresh', state: 'failed', error: { code: 'unavailable', message: 'subscription:device_limit' } } })
    await expect(m.refreshSubscription('sub')).rejects.toThrow('subscription:device_limit')
    expect(m.draft?.revision).toBe(2)
    expect(m.busy).toBe(false)
    expect(request).toHaveBeenCalledTimes(1)
  })
  it('refuses disabled or uncommitted subscriptions before sending a request', async () => {
    const m = useManager()
    m.grants.push('subscriptions.refresh', 'tasks.get', 'config.diff')
    m.active = { id: 'test', revision: 1, subscriptions: [{ id: 'sub', enabled: false }] } as import('./manager').Profile
    await expect(m.refreshSubscription('sub')).rejects.toThrow('conflict')
    await expect(m.refreshSubscription('missing')).rejects.toThrow('conflict')
    expect(request).not.toHaveBeenCalled()
  })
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

it('bounds all 29 payloads in UTF-8 bytes', () => {
  expect(Object.keys(limits)).toHaveLength(29)
  expect(limits['rulesets.refresh']).toBe(4096)
  expect(limits['subscriptions.replace']).toBe(16384)
  expect(limits['subscriptions.add']).toBe(16384)
  expect(() => payload('subscriptions.add', { url: 'я'.repeat(8192) })).toThrow('too_large')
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
it.each(['apply', 'cancel'] as const)('refreshes stale transaction once before %s without duplicate writes', async action => {
  const m = readyDraft()
  m.validated = m.draft
  m.txStamp -= 5000
  let release!: (v: unknown) => void
  request.mockReturnValueOnce(new Promise(resolve => { release = resolve }))
    .mockResolvedValueOnce(action === 'apply' ? applied : { data: { revision: 1 } })
  const run = () => action === 'apply' ? m.changeNetwork('apply') : m.cancelDraft()
  const first = run()
  await expect(run()).rejects.toThrow('busy')
  await m.refresh()
  expect(request.mock.calls).toEqual([['{}']])
  release({ data: { ...m.tx } })
  await first
  expect(request.mock.calls).toEqual([['{}'], ['{"revision":5}']])
  expect(m.busy).toBe(false)
})
it.each(['conflict', 'expired', 'changed', 'offline'])('does not apply after stale preflight: %s', async mode => {
  const m = readyDraft()
  m.validated = m.draft
  m.txStamp -= 5000
  const tx = { ...m.tx }
  request.mockImplementationOnce(async () => {
    if (mode === 'offline') throw Error('offline')
    if (mode === 'expired') m.clear()
    if (mode === 'changed') m.setDraft({ ...m.draft!, revision: 6 })
    if (mode === 'conflict') tx.id = 'other'
    return { data: tx }
  })
  await expect(m.changeNetwork('apply')).rejects.toThrow()
  expect(m.busy).toBe(false)
  expect(request.mock.calls).toEqual([['{}']])
})
it('does not refresh or submit a stale confirmation', async () => {
  const m = readyDraft()
  m.acceptTransaction({id:'tx', state:'WAITING_CONFIRMATION', deadline:new Date(Date.now()+30000).toISOString()} as Transaction)
  m.txStamp -= 5000
  await expect(m.changeNetwork('confirm')).rejects.toThrow('busy')
  expect(request).not.toHaveBeenCalled()
})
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

describe('imported RULE-SET refresh', () => {
  const grants = ['config.get', 'config.save', 'config.apply', 'rulesets.refresh', 'tasks.get']
  const profile = {
    id: 'active', revision: 3,
    rule_sources: [
      { id: 'remote', name: 'Remote', kind: 'cidr', url_ref: 'rs_before' },
      { id: 'local', name: 'Local', kind: 'cidr', url_ref: 'local_ref' },
    ],
  } as Profile
  const refreshed = { ...profile, revision: 4, rule_sources: [{ ...profile.rule_sources![0]!, url_ref: 'rs_after' }] }
  const task = { id: 'job', method: 'rulesets.refresh' }
  function ready() {
    const m = useManager()
    m.grants = [...grants]
    m.active = profile
    return m
  }
  it.each(grants)('requires %s without sending an RPC', async grant => {
    const m = ready()
    m.grants = grants.filter(g => g !== grant)
    expect(m.canRefreshRuleSet).toBe(false)
    await expect(m.refreshRuleSet('remote', 3)).rejects.toThrow('forbidden')
    expect(request).not.toHaveBeenCalled()
  })
  it('rejects local or missing sources, stale revision, drafts and local changes', async () => {
    const m = ready()
    await expect(m.refreshRuleSet('local', 3)).rejects.toThrow('conflict')
    await expect(m.refreshRuleSet('missing', 3)).rejects.toThrow('conflict')
    await expect(m.refreshRuleSet('remote', 2)).rejects.toThrow('conflict')
    m.draft = refreshed
    await expect(m.refreshRuleSet('remote', 3)).rejects.toThrow('busy')
    m.draft = null
    m.pendingRevision = 4
    await expect(m.refreshRuleSet('remote', 3)).rejects.toThrow('busy')
    m.pendingRevision = undefined
    m.tx = { state: 'WAITING_CONFIRMATION' } as Transaction
    await expect(m.refreshRuleSet('remote', 3)).rejects.toThrow('busy')
    m.tx = null
    useDraft().profile.id = 'unsaved'
    await expect(m.refreshRuleSet('remote', 3)).rejects.toThrow('busy')
    expect(request).not.toHaveBeenCalled()
  })
  it('polls the task, reloads the applied profile once, and preserves edits made while waiting', async () => {
    vi.useFakeTimers()
    try {
      const m = ready(), draft = useDraft()
      request.mockResolvedValueOnce({ data: { ...task, state: 'running' } })
        .mockResolvedValueOnce({ data: { ...task, state: 'done', result: { revision: 4 } } })
        .mockResolvedValueOnce({ data: refreshed })
      const pending = m.refreshRuleSet('remote', 3)
      await expect(m.refreshRuleSet('remote', 3)).rejects.toThrow('busy')
      await m.refresh()
      draft.profile.id = 'unsaved'
      await vi.advanceTimersByTimeAsync(1000)
      await expect(pending).resolves.toBe(true)
      expect(request.mock.calls).toEqual([['{"id":"remote","revision":3}'], ['{"id":"job"}'], ['{}']])
      expect(m.active).toEqual(refreshed)
      expect(m.draft).toBeNull()
      expect(m.pendingRevision).toBeUndefined()
      expect(draft.profile.id).toBe('unsaved')
      expect(m.busy).toBe(false)
    } finally { vi.useRealTimers() }
  })
  it('treats the same revision as unchanged and does not reload', async () => {
    const m = ready()
    request.mockResolvedValueOnce({ data: { ...task, state: 'done', result: { revision: 3 } } })
    await expect(m.refreshRuleSet('remote', 3)).resolves.toBe(false)
    expect(m.active).toEqual(profile)
    expect(request).toHaveBeenCalledTimes(1)
  })
  it('does not expose backend details or replace the active profile on failure', async () => {
    const m = ready()
    request.mockResolvedValueOnce({ data: { ...task, state: 'failed', error: { code: 'unavailable', message: 'private-canary' } } })
    await expect(m.refreshRuleSet('remote', 3)).rejects.toMatchObject({ message: 'unavailable' })
    expect(m.active).toEqual(profile)
    expect(m.busy).toBe(false)
    expect(request).toHaveBeenCalledTimes(1)
  })
  it('does not install a stale or foreign config after a successful task', async () => {
    const m = ready()
    for (const data of [profile, { ...refreshed, id: 'another' }]) {
      request.mockResolvedValueOnce({ data: { ...task, state: 'done', result: { revision: 4 } } })
        .mockResolvedValueOnce({ data })
      await expect(m.refreshRuleSet('remote', 3)).rejects.toThrow('conflict')
      expect(m.active).toEqual(profile)
      expect(m.busy).toBe(false)
    }
  })
})

it('saves explicit nested group choices and strips selected_id from non-select strategies', async () => {
  const m = readyDraft()
  const parent = { id: 'main', name: 'Main', strategy: 'select', server_ids: ['s1', 'eu'], selected_id: 'eu' }
  const child = { id: 'eu', name: 'EU', strategy: 'select', server_ids: ['s2', 's3'], selected_id: 's3' }
  const edited = { ...m.draft!, server_groups: [parent, child] }
  request.mockResolvedValueOnce({ data: { revision: 6 } })
  await m.save(edited)
  expect(JSON.parse(request.mock.calls[0][0]).profile.server_groups).toEqual([parent, child])
  expect(m.draft?.server_groups).toEqual([parent, child])
  request.mockResolvedValueOnce({ data: { revision: 7 } })
  await m.save({ ...m.draft!, server_groups: [{ ...parent, strategy: 'url-test' }, child] })
  const saved = JSON.parse(request.mock.calls[1][0]).profile.server_groups
  expect(saved[0]).toMatchObject({ strategy: 'url-test', server_ids: ['s1', 'eu'] })
  expect(saved[0]).not.toHaveProperty('selected_id')
  expect(saved[1]).toEqual(child)
  expect(m.draft?.server_groups).toEqual(saved)
  expect(parent.selected_id).toBe('eu')
})

it('allows saving an unselected group to draft but blocks standalone validation and apply', async () => {
  const m = readyDraft()
  const group = { id: 'main', name: 'Main', strategy: 'select', server_ids: ['s1'] }
  await expect(m.save({ ...m.draft!, server_groups: [{ ...group, selected_id: 'not-direct' }] })).rejects.toThrow('invalid')
  expect(request).not.toHaveBeenCalled()
  request.mockResolvedValueOnce({ data: { revision: 6 } })
  await m.save({ ...m.draft!, server_groups: [group] })
  expect(JSON.parse(request.mock.calls[0][0]).profile.server_groups).toEqual([group])
  expect(m.draftGroupsNeedingChoice).toEqual([group])
  await expect(m.validateDraft()).rejects.toThrow('group_choice_required')
  await expect(m.changeNetwork('apply')).rejects.toThrow('group_choice_required')
  expect(request).toHaveBeenCalledTimes(1)
})


it('sends an ordered subscription composition verbatim and rejects incomplete or orphaned links before RPC', async () => {
  const m = readyDraft()
  const subscriptions = [{ id: 'sub', name: 'Subscription' }]
  const servers = [
    { id: 'a', name: 'A', subscription_id: 'sub', disabled: true },
    { id: 'b', name: 'B', subscription_id: 'sub', missing: true },
    { id: 'c', name: 'C', subscription_id: 'other' },
  ]
  const group = { id: 'group', name: 'Group', strategy: 'select', subscription_id: 'sub', server_ids: ['b', 'a'], selected_id: 'a' }
  const edited = { ...m.draft!, subscriptions, servers, server_groups: [group] }
  await expect(m.save({ ...edited, subscriptions: [] })).rejects.toThrow('invalid')
  await expect(m.save({ ...edited, server_groups: [{ ...group, selected_id: 'c' }] })).rejects.toThrow('invalid')
  await expect(m.save({ ...edited, server_groups: [{ ...group, server_ids: ['a'] }] })).rejects.toThrow('invalid')
  expect(request).not.toHaveBeenCalled()
  request.mockResolvedValueOnce({ data: { revision: 6 } })
  await m.save(edited)
  expect(JSON.parse(request.mock.calls[0][0]).profile.server_groups).toEqual([group])
  expect(m.draft?.server_groups).toEqual([group])
  request.mockResolvedValueOnce({ data: { revision: 7 } })
  const { subscription_id, ...manual } = group
  await m.save({ ...m.draft!, server_groups: [manual] })
  expect(JSON.parse(request.mock.calls[1][0]).profile.server_groups).toEqual([manual])
})


it('updates server tags and all affected tag groups in one config.save', async () => {
  const m = readyDraft()
  const a = { id: 'a', name: 'A', tags: ['x'], disabled: true }
  const b = { id: 'b', name: 'B', tags: ['x', 'y'], missing: true }
  const c = { id: 'c', name: 'C', tags: ['y'] }
  const x = { id: 'gx', name: 'GX', tag: 'x', strategy: 'ordered', server_ids: ['b', 'a'] }
  const y = { id: 'gy', name: 'GY', tag: 'y', strategy: 'select', selected_id: 'c', server_ids: ['c', 'b'] }
  const profile = { ...m.draft!, servers: [a, b, c], server_groups: [x, y] }
  await expect(m.saveServer(profile, { ...c, tags: [] })).rejects.toThrow('conflict')
  await expect(m.save({ ...profile, server_groups: [{ ...x, server_ids: ['b'] }, y] })).rejects.toThrow('invalid')
  expect(request).not.toHaveBeenCalled()
  request.mockResolvedValueOnce({ data: { revision: 6 } })
  await m.saveServer(profile, { ...a, tags: ['y'] })
  expect(request).toHaveBeenCalledTimes(1)
  const sent = JSON.parse(request.mock.calls[0][0]).profile
  expect(sent.servers[0].tags).toEqual(['y'])
  expect(sent.server_groups).toEqual([{ ...x, server_ids: ['b'] }, { ...y, server_ids: ['c', 'b', 'a'] }])
  expect(m.draft?.server_groups).toEqual(sent.server_groups)
  expect(profile.server_groups).toEqual([x, y])
})


it('saves one repaired linked select at a time but cannot validate or apply the intermediate draft', async () => {
  const m = readyDraft()
  const subscriptions = [{ id: 'sub', name: 'Subscription' }]
  const servers = [{ id: 'a', name: 'A', subscription_id: 'sub' }, { id: 'b', name: 'B', tags: ['tag'] }]
  const subscription = { id: 'gs', name: 'Subscription group', subscription_id: 'sub', strategy: 'select', server_ids: ['a'] }
  const tag = { id: 'gt', name: 'Tag group', tag: 'tag', strategy: 'select', server_ids: ['b'] }
  m.setDraft({ ...m.draft!, subscriptions, servers, server_groups: [subscription, tag] })
  const repaired = { ...subscription, selected_id: 'a' }
  request.mockResolvedValueOnce({ data: { revision: 6 } })
  await m.save({ ...m.draft!, server_groups: [repaired, tag] })
  expect(JSON.parse(request.mock.calls[0][0]).profile.server_groups).toEqual([repaired, tag])
  expect(m.draftGroupsNeedingChoice).toEqual([tag])
  await expect(m.validateDraft()).rejects.toThrow('group_choice_required')
  await expect(m.changeNetwork('apply')).rejects.toThrow('group_choice_required')
  expect(request).toHaveBeenCalledTimes(1)

  request.mockResolvedValueOnce({ data: { revision: 7 } }).mockResolvedValueOnce({ data: { valid: true } })
  await m.save({ ...m.draft!, server_groups: [repaired, { ...tag, selected_id: 'b' }] })
  await m.validateDraft()
  expect(m.validated).toBe(m.draft)
  expect(request).toHaveBeenCalledTimes(3)
})

it('does not send config.save when adding a tag duplicates a server in a parent group', async () => {
  const m = readyDraft()
  const a = { id: 'a', name: 'A' }, b = { id: 'b', name: 'B', tags: ['tag'] }
  const child = { id: 'child', name: 'Child', tag: 'tag', strategy: 'select', selected_id: 'b', server_ids: ['b'] }
  const parent = { id: 'parent', name: 'Parent', strategy: 'select', selected_id: 'a', server_ids: ['a', 'child'] }
  const draft = { ...m.draft!, servers: [a, b], server_groups: [child, parent] }
  await expect(m.saveServer(draft, { ...a, tags: ['tag'] })).rejects.toThrow('tag_group_graph')
  expect(request).not.toHaveBeenCalled()
  expect(draft.server_groups[0].server_ids).toEqual(['b'])
})


it('writes and recovers ordered rule alternatives and blocks broken inactive references before RPC', async () => {
  const m = readyDraft()
  const edited: Profile = {
    ...m.draft!,
    subscriptions: [{ id: 'sub', name: 'Subscription', enabled: true }],
    servers: [{ id: 'a', name: 'A' }, { id: 'b', name: 'B' },
      { id: 'c', name: 'C', subscription_id: 'sub' }],
    server_groups: [
      { id: 'auto', name: 'Auto', strategy: 'fallback', health_check: 'https_204_60s', server_ids: ['a', 'b'] },
      { id: 'manual', name: 'Manual', strategy: 'select', server_ids: ['b', 'a'], selected_id: 'a' },
      { id: 'linked', name: 'Linked', strategy: 'select', subscription_id: 'sub', server_ids: ['c'], selected_id: 'c' },
    ],
    rules: [{ id: 'route', name: 'Route', enabled: true, priority: 10, device_ids: [], device_group_ids: [], service_ids: [],
      action: { kind: 'DIRECT' }, failure: { kind: 'BLOCK' }, action_choices: [
        { kind: 'GROUP', target_id: 'auto' }, { kind: 'GROUP', target_id: 'manual' },
        { kind: 'DIRECT' }, { kind: 'GROUP', target_id: 'linked' },
      ],
    }],
  }
  await expect(m.save({ ...edited, server_groups: edited.server_groups.filter(g => g.id !== 'manual') })).rejects.toThrow('invalid')
  await expect(m.save({ ...edited, servers: edited.servers.map(s => s.id === 'c' ? { ...s, missing: true } : s) })).rejects.toThrow('invalid')
  expect(request).not.toHaveBeenCalled()
  request.mockResolvedValueOnce({ data: { revision: 6 } })
  await m.save(edited)
  const { profile } = JSON.parse(request.mock.calls[0][0])
  expect(profile.rules).toEqual(edited.rules)
  expect(profile.server_groups).toEqual(edited.server_groups)
  m.setDraft(null)
  m.pendingRevision = 6
  request.mockResolvedValueOnce({ data: { active: { id: 'p', revision: 1 }, draft: { ...profile, revision: 6 } } })
  await m.recoverDraft()
  expect(m.draft?.rules).toEqual(edited.rules)
  expect(m.draft?.server_groups).toEqual(edited.server_groups)
})
