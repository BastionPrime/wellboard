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
