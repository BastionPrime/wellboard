import { onScopeDispose, ref, shallowRef, watch } from 'vue'
import type { Closed } from '../v0'

type Target = { id: string; protocol: 'tcp' | 'udp' }

export function canCloseConnection(can: (method: 'connections.list' | 'connections.close') => boolean) {
  return can('connections.list') && can('connections.close')
}

export function useCloseConnection(scope: () => string | null, visible: (id: string) => boolean,
  close: (id: string) => Promise<Closed>, refresh: () => void) {
  const target = shallowRef<Target>()
  const busy = ref(false)
  const outcome = shallowRef<{ kind: 'closed' | 'absent' } | { kind: 'error'; error: unknown }>()
  let version = 0, disposed = false
  function cancel() { if (!busy.value) target.value = undefined }
  function reset() {
    version++
    target.value = undefined
    outcome.value = undefined
  }
  watch(scope, reset, { flush: 'sync' })
  watch(() => target.value ? visible(target.value.id) : true, valid => {
    if (!valid) reset()
  }, { flush: 'sync' })
  onScopeDispose(() => { disposed = true; reset() })
  function ask(flow: Target) {
    if (disposed || busy.value || scope() === null || !visible(flow.id)) return
    target.value = { id: flow.id, protocol: flow.protocol }
    outcome.value = undefined
  }
  async function submit(id: string) {
    const confirmed = target.value, start = scope(), current = version
    if (disposed || busy.value || confirmed?.id !== id || start === null || !visible(confirmed.id)) return
    busy.value = true
    try {
      const reply = await close(confirmed.id)
      if (current !== version) return
      if (typeof reply.closed !== 'boolean') throw Error('invalid')
      outcome.value = { kind: reply.closed ? 'closed' : 'absent' }
    } catch (error) {
      if (current === version) outcome.value = { kind: 'error', error }
    } finally {
      if (current === version) target.value = undefined
      busy.value = false
      if (current === version) refresh()
    }
  }
  return { target, busy, outcome, ask, cancel, submit }
}
