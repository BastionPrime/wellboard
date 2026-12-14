import { defineStore } from 'pinia'
import { tr } from '../i18n'
export interface Entity {
  id: string
  name: string
  type?: string
  disabled?: boolean
  enabled?: boolean
  strategy?: string
  server_ids?: string[]
  device_ids?: string[]
  device_group_ids?: string[]
  subscription_id?: string
  wan_binding_id?: string
  interface?: string
  mac?: string
  ip?: string
  url_ref?: string
  action?: { kind: string; target_id?: string }
  failure?: { kind: string; target_id?: string }
  priority?: number
}
export interface Profile {
  revision: number
  schema_version: number
  id: string
  servers: Entity[]
  subscriptions: Entity[]
  devices: Entity[]
  server_groups: Entity[]
  device_groups: Entity[]
  wan_bindings: Entity[]
  rules: Entity[]
}
export interface Flow {
  id: string
  device_id: string
  source_ip: string
  source_port: number
  destination_ip: string
  destination_port: number
  domain?: string
  protocol: string
  family: number
  rule_id: string
  rule_name: string
  server_id: string
  wan: string
  failure_action: string
  bytes: number
  bytes_per_second: number
  duration_ms: number
  state: string
}
interface Status {
  revision: number
  drift: boolean
  core?: string
  transaction?: { id: string; state: string; deadline?: string }
  download_bps?: number
  upload_bps?: number
  connections?: number
}
interface Reply {
  data?: unknown
  error?: { code: string }
}
interface Rpc {
  declare(opts: Record<string, unknown>): (...args: string[]) => Promise<Reply>
}
declare global {
  interface Window {
    L?: { require(name: string): Promise<Rpc> }
  }
}
let rpc: Rpc | undefined
export function problem(e: unknown) {
  const errors: Record<string, string> = {
    invalid: tr('Проверьте поля и ссылки', 'Check fields and references'),
    forbidden: tr('Нет доступа LuCI', 'LuCI access denied'),
    busy: tr('Операция выполняется', 'Operation in progress'),
    conflict: tr('Конфликт ревизий', 'Revision conflict'),
    too_large: tr('Превышен размер', 'Too large'),
    timeout: tr('Время ожидания истекло', 'Timed out'),
  }
  return (
    errors[e instanceof Error ? e.message : ''] ||
    tr('Ответ Manager недоступен', 'Manager response unavailable')
  )
}
export const useManager = defineStore('manager', {
  state: () => ({
    generation: 0,
    ready: false,
    grants: [] as string[],
    status: null as Status | null,
    active: null as Profile | null,
    draft: null as Profile | null,
    filters: {} as Record<string, string>,
    observation: null as Flow | null,
    stamp: 0,
    issue: '',
    busy: false,
  }),
  getters: { profile: (s) => s.draft || s.active },
  actions: {
    can(method: string) {
      return this.grants.includes(method) || this.grants.includes('*')
    },
    clear() {
      const generation = this.generation + 1
      this.$reset()
      this.generation = generation
      rpc = undefined
    },
    async connect() {
      const generation = this.generation
      try {
        const client = await window.L?.require('rpc')
        if (!client) throw Error('forbidden')
        const access = (await client.declare({
          object: 'session',
          method: 'access',
          reject: true,
        })()) as { ubus?: Record<string, string[]> }
        const permissions = access.ubus?.wellboard || access.ubus?.['*']
        if (generation !== this.generation) return
        if (!Array.isArray(permissions) || !permissions.length)
          throw Error('forbidden')
        rpc = client
        this.grants = permissions
        this.ready = true
      } catch {
        if (generation === this.generation) this.clear()
      }
    },
    async call<T>(method: string, args: object = {}): Promise<T> {
      const generation = this.generation
      if (!rpc || !this.can(method)) throw Error('forbidden')
      let reply: Reply
      try {
        reply = await rpc.declare({
          object: 'wellboard',
          method,
          params: ['payload'],
          reject: true,
        })(JSON.stringify(args))
      } catch (e) {
        const failure = e as { code?: number; status?: number; name?: string }
        if (
          generation === this.generation &&
          ([401, 403, 6].includes(Number(failure?.code ?? failure?.status)) ||
            failure?.name === 'SessionError')
        )
          this.clear()
        throw Error('unavailable')
      }
      if (generation !== this.generation) throw Error('forbidden')
      if (reply.error?.code === 'forbidden') this.clear()
      if (reply.error || reply.data == null)
        throw Error(reply.error?.code || 'invalid')
      return reply.data as T
    },
    async task<T>(method: string, args: object = {}): Promise<T> {
      if (!this.can('tasks.get')) throw Error('forbidden')
      const generation = this.generation
      type Task = {
        id: string
        state: string
        error?: { code: string }
        result?: T
      }
      let task = await this.call<Task>(method, args)
      for (let i = 0; i < 120 && task.state === 'running'; i++) {
        await new Promise((resolve) => setTimeout(resolve, 1000))
        if (generation !== this.generation) throw Error('forbidden')
        task = await this.call<Task>('tasks.get', { id: task.id })
      }
      if (task.state !== 'done' || task.result === undefined)
        throw Error(task.error?.code || 'timeout')
      return task.result
    },
    async refresh() {
      if (this.can('status')) this.status = await this.call<Status>('status')
      if (
        this.can('config.get') &&
        (!this.active ||
          (this.status && this.active.revision !== this.status.revision))
      )
        this.active = await this.call<Profile>('config.get')
      this.stamp = Date.now()
      this.issue = ''
    },
    async save(profile: Profile) {
      if (this.busy) throw Error('busy')
      this.busy = true
      try {
        const { revision } = await this.call<{ revision: number }>(
          'config.save',
          { revision: profile.revision, profile },
        )
        this.draft = { ...profile, revision }
      } finally {
        this.busy = false
      }
    },
  },
})
