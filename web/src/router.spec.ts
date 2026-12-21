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
  history: { replaceState() {}, pushState() {}, state: null, go() {} },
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
  return (await import('./router')).createBoardRouter()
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
  it('loads the routing editor on all configuration links', async () => {
    const r = await freshRouter()
    for (const path of ['routes/table/r1', 'routes/graph/r1', 'services', 'lists', 'geo', 'changes']) {
      const page = r.resolve('/' + path).matched[0].components?.default
      expect(page).toBeTypeOf('function')
      const module = await (page as () => Promise<{ default: unknown }>)()
      expect(module.default).toBe((await import('./features/routes/EditorView.vue')).default)
    }
  })
  it('routes all 22 screens and handles missing routes', async () => {
    const { pages, createBoardRouter } = await import('./router')
    const router = createBoardRouter()
    expect(pages).toHaveLength(22)
    for (const [name] of pages)
      expect(router.resolve('/' + name).name).toBe(name)
    expect(router.resolve('/missing').name).toBe('missing')
  })
})
