import { defineStore } from 'pinia'
import { t } from '../i18n'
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
import type { FlatProfile } from '../features/routes/model'
export type Profile = FlatProfile & {
  schema_version: number
  subscriptions: Entity[]
  wan_bindings: {id:string; interface:string; strict:boolean}[]
  servers: Entity[]
  devices: Entity[]
  device_groups: Entity[]
  server_groups: Entity[]
}
import { payload, type Method, type Args, type ResponseData, type AsyncMethod, type Results, type Task, type Transaction, type Status, type Connection as Flow } from '../v0'
export type { Flow }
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
  const code = e instanceof Error ? e.message : ''
  return t('rpc.' + (['unknown_method','forbidden','invalid','too_large','conflict','unavailable','busy','timeout'].includes(code) ? code : 'unavailable'))
}
export const useManager = defineStore('manager', {
  state: () => ({
    generation: 0,
    ready: false,
    session: 'connecting' as 'connecting' | 'denied' | 'expired' | 'active' | 'offline',
    tx: null as Transaction | null,
    txEpoch: 0,
    txStamp: 0,
    reloadProfile: false,
    txError: '',
    flowOffset: 0,
    total: undefined as number | undefined,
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
    clear(reason: 'expired' | 'denied' | 'offline' = 'expired') {
      const generation = this.generation + 1
      this.$reset()
      this.generation = generation
      this.session = reason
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
        this.session = 'active'
        this.ready = true
      } catch (e) {
        if (generation === this.generation) this.clear(e instanceof Error && e.message === 'forbidden' ? 'denied' : 'offline')
      }
    },
    async call<M extends Method>(method: M, ...params: Args<M>): Promise<ResponseData<M>> {
      const generation = this.generation
      if (!rpc || !this.can(method)) throw Error('forbidden')
      const body = payload(method, params[0] || {})
      let reply: Reply
      try {
        reply = await rpc.declare({
          object: 'wellboard',
          method,
          params: ['payload'],
          reject: true,
        })(body)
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
      return reply.data as ResponseData<M>
    },
    async task<M extends AsyncMethod>(method: M, ...params: Args<M>): Promise<Results[M]> {
      if (!this.can('tasks.get')) throw Error('forbidden')
      const generation = this.generation
      let task: Task = await this.call(method, ...params)
      const id = task.id
      for (let i = 0; ; i++) {
        if (generation !== this.generation) throw Error('forbidden')
        if (!id || task.method !== method || task.id !== id) throw Error('invalid')
        if (task.state === 'failed') {
          if (task.error.code === 'forbidden') this.clear()
          throw Error(task.error.code)
        }
        if (task.state === 'done' && task.result != null) return task.result as Results[M]
        if (task.state !== 'running') throw Error('invalid')
        if (i >= 120) throw Error('timeout')
        await new Promise(resolve => setTimeout(resolve, 1000))
        if (generation !== this.generation) throw Error('forbidden')
        task = await this.call('tasks.get', { id })
      }
    },
    acceptTransaction(tx: Transaction) {
      if (['COMMITTED','ROLLED_BACK'].includes(tx.state) &&
          (this.tx?.id !== tx.id || this.tx.state !== tx.state || this.tx.revision !== tx.revision)) {
        this.reloadProfile = true
      }
      this.tx = tx
      this.txStamp = Date.now()
      this.txError = ''

    },
    async syncTransaction() {
      if (!this.can('config.transaction') || this.busy) return
      const epoch = ++this.txEpoch, generation = this.generation
      try {
        const tx = await this.call('config.transaction')
        if (generation === this.generation && epoch === this.txEpoch) this.acceptTransaction(tx)
      } catch (e) {
        if (generation === this.generation && epoch === this.txEpoch) this.txError = problem(e)
      }
    },
    async changeNetwork(action: 'apply' | 'confirm' | 'abort') {
      const tx = this.tx, generation = this.generation
      if (!tx || this.busy || this.txError || Date.now() - this.txStamp > 4000) throw Error('busy')
      if (action === 'apply') {
        if (!this.draft || this.draft.id !== tx.profile_id || tx.state !== 'PREPARED' || this.draft.revision !== tx.revision) throw Error('conflict')
      } else if (tx.state !== 'WAITING_CONFIRMATION' || (action === 'confirm' && !(Date.parse(tx.deadline || '') > Date.now()))) throw Error('timeout')
      this.busy = true
      this.txEpoch++
      try {
        const result = action === 'apply' ? await this.task('config.apply', { revision: tx.revision })
          : action === 'confirm' ? await this.call('config.confirm', { id: tx.id })
          : await this.task('config.abort', { id: tx.id })
        if (generation === this.generation) this.acceptTransaction(result)
      } catch (e) {
        if (generation === this.generation) this.txError = problem(e)
        throw e
      } finally {
        if (generation === this.generation) this.busy = false
      }
    },
    async refresh() {
      const generation = this.generation
      await this.syncTransaction()
      if (generation !== this.generation) throw Error('forbidden')
      if (this.can('status')) {
        const status = await this.call('status')
        if (generation !== this.generation) throw Error('forbidden')
        this.status = status
      }
      if (this.can('config.get') && (this.reloadProfile || !this.active || (!this.draft && this.status && this.active.revision !== this.status.revision))) {
        const epoch = this.txEpoch
        const active = await this.call('config.get')
        if (generation !== this.generation) throw Error('forbidden')
        if (epoch !== this.txEpoch) return
        this.active = active
        if (this.reloadProfile) {
          if (this.tx?.revision === this.draft?.revision) this.draft = null
          this.reloadProfile = false
        }
      }
      this.stamp = Date.now()
      this.issue = ''
    },
    async save(profile: Profile) {
      if (this.reloadProfile || (this.tx && !['DRAFT','PREPARED','COMMITTED','ROLLED_BACK'].includes(this.tx.state))) throw Error('busy')
      if (profile.extra) throw Error('unsupported')
      if (this.busy) throw Error('busy')
      const generation = this.generation
      this.busy = true
      try {
        this.txEpoch++
        const validation = await this.call('config.validate', { profile })
        if (generation !== this.generation) throw Error('forbidden')
        if (!validation.valid) throw Error('invalid')
        const { revision } = await this.call(
          'config.save',
          { revision: profile.revision, profile },
        )
        if (generation !== this.generation) throw Error('forbidden')
        this.draft = { ...profile, revision }
      } finally {
        if (generation === this.generation) this.busy = false
      }
      await this.syncTransaction()
    },
  },
})
