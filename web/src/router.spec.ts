import { describe, it, expect, beforeEach, vi } from 'vitest'
import type { Router } from 'vue-router'

// Minimal DOM shims for vue-router's web history (vitest node env has
// no window; createWebHashHistory reads location/history at creation).
const fakeWindow = {
  scrollTo() {},
  location: {
    protocol: 'http:',
    host: 'localhost',
    hash: '',
    href: 'http://localhost/',
    pathname: '/',
    search: '',
  },
  history: {
    replaceState(state: unknown) { this.state = state },
    pushState(state: unknown) { this.state = state },
    state: null as unknown, go() {},
  },
  addEventListener() {},
  removeEventListener() {},
}
globalThis.window = fakeWindow as unknown as Window & typeof globalThis
globalThis.location = fakeWindow.location as unknown as Location
globalThis.history = fakeWindow.history as unknown as History
globalThis.document = {
  documentElement: { style: {}, setAttribute() {} },
  createElement: () => ({ setAttribute() {}, appendChild() {}, style: {} }),
  addEventListener() {},
  removeEventListener() {},
  querySelector: () => null,
} as unknown as Document

const session = { ready: false, connect: vi.fn() }
vi.mock('./stores/manager', () => ({ useManager: () => session }))
async function freshRouter(): Promise<Router> {
  return (await import('./router')).router
}
describe('LuCI navigation', () => {
  beforeEach(() => {
    vi.resetModules()
    session.ready = false
    session.connect.mockClear()
  })
  it('requests session on direct entry and strips query', async () => {
    const r = await freshRouter()
    await r.push('/devices/device_2?foo=bar')
    expect(session.connect).toHaveBeenCalled()
    expect(r.currentRoute.value.fullPath).toBe('/devices/device_2')
  })
  it('keeps old dashboard links without a login form', async () => {
    session.ready = true
    const r = await freshRouter()
    await r.push('/dashboard')
    expect(r.currentRoute.value.path).toBe('/overview')
    expect(session.connect).not.toHaveBeenCalled()
  })
  it('routes all 22 screens and handles missing routes', async () => {
    const { pages, router } = await import('./router')
    expect(pages).toHaveLength(22)
    for (const [name] of pages)
      expect(router.resolve('/' + name).name).toBe(name)
    expect(router.resolve('/missing').name).toBe('missing')
  })
})

it.each(['routes/table','routes/graph','services','lists','geo','changes'])('opens %s in EditorView with profile revision', async name => {
  const router = await freshRouter()
  Object.assign(session, {ready:true, profile:{revision:7}})
  await router.push({name, params:name.startsWith('routes/') ? {id:'rule'} : {}})
  const record = router.currentRoute.value.matched[0]
  expect(record.components?.default).toBe((await import('./features/routes/EditorView.vue')).default)
  const props = record.props.default
  expect(typeof props === 'function' && props(router.currentRoute.value)).toEqual({profile:{revision:7}})
})

// Legacy URLs now enter the LuCI shell rather than the REST login wizard.
it.each([
  ['/dashboard', false, '/overview'], ['/wizard', true, '/subscriptions'],
  ['/', true, '/overview'], ['/settings', false, '/settings'],
  ['/login', false, '/overview'], ['/login', true, '/overview'],
] as const)('handles legacy %s (connected: %s)', async (path, ready, destination) => {
  vi.resetModules()
  session.ready = ready
  session.connect.mockClear()
  const r = await freshRouter()
  await r.push(path)
  expect(r.currentRoute.value.path).toBe(destination)
  expect(session.connect).toHaveBeenCalledTimes(ready ? 0 : 1)
})
