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
import { payload, type Method, type Args, type ResponseData, type AsyncMethod, type Results, type Task, type Transaction, type Status, type Connection as Flow } from '../v0'
export type { Flow }
interface Reply {
  data?: unknown
  error?: { code: string; message?: string }
}
interface Rpc {
  declare(opts: Record<string, unknown>): (...args: string[]) => Promise<Reply>
}
declare global {
  interface Window {
    L?: { require(name: string): Promise<Rpc> }
  }
}
const draftKey = 'wellboard.draftRevision'
function remember(revision?: number) {
  try {
    if (revision) sessionStorage.setItem(draftKey, String(revision))
    else sessionStorage.removeItem(draftKey)
  } catch { /* Storage may be disabled in an iframe. */ }
}
const rpcLimit = 15_000
const taskLimit = 120_000
class RpcTimeout extends Error {
  constructor() { super('timeout') }
}
async function bounded<T>(pending: Promise<T>, ms = rpcLimit): Promise<T> {
  let timer: ReturnType<typeof setTimeout> | undefined
  try {
    return await Promise.race([pending, new Promise<never>((_, reject) => {
      timer = setTimeout(() => reject(new RpcTimeout()), ms)
    })])
  } finally { clearTimeout(timer) }
}
let rpc: Rpc | undefined
export class NikkiRuleError extends Error {
  constructor(readonly index: number, readonly reason: string) { super('invalid') }
}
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
    progressStamp: 0,
    txError: '',
    flowOffset: 0,
    total: undefined as number | undefined,
    grants: [] as string[],
    status: null as Status | null,
    active: null as Profile | null,
    draft: null as Profile | null,
    pendingRevision: undefined as number | undefined,
    validated: null as Profile | null,
    filters: {} as Record<string, string>,
    observation: null as Flow | null,
    stamp: 0,
    issue: '',
    busy: false,
  }),
  getters: {
    profile: (s) => s.draft || s.active,
    stable: (s) => !!s.tx && !!s.active && !s.busy && !s.issue && !s.txError &&
      (s.tx.state === 'DRAFT' ? s.tx.base_revision === s.active.revision :
        ['COMMITTED', 'ROLLED_BACK'].includes(s.tx.state) && s.tx.revision === s.active.revision),
  },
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
        const client = window.L && await bounded(window.L.require('rpc'))
        if (!client) throw Error('forbidden')
        const access = (await bounded(client.declare({
          object: 'session',
          method: 'access',
          reject: true,
        })())) as { ubus?: Record<string, string[]> }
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
      return this.callWithin(rpcLimit, method, ...params)
    },
    async callWithin<M extends Method>(ms: number, method: M, ...params: Args<M>): Promise<ResponseData<M>> {
      if (ms <= 0) throw new RpcTimeout()
      const generation = this.generation
      if (!rpc || !this.can(method)) throw Error('forbidden')
      const body = payload(method, params[0] || {})
      let reply: Reply
      try {
        reply = await bounded(rpc.declare({
          object: 'wellboard',
          method,
          params: ['payload'],
          reject: true,
        })(body), Math.min(ms, rpcLimit))
      } catch (e) {
        if (e instanceof RpcTimeout) throw e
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
      if (method === 'rules.import_nikki' && reply.error?.code === 'invalid' && typeof reply.error.message === 'string') {
        const detail = /^nikki:([1-9][0-9]{0,8}):(process|target|match|modifier|condition)$/.exec(reply.error.message)
        if (detail) throw new NikkiRuleError(Number(detail[1]), detail[2])
      }
      if (reply.error || reply.data == null)
        throw Error(reply.error?.code || 'invalid')
      return reply.data as ResponseData<M>
    },
    async task<M extends AsyncMethod>(method: M, ...params: Args<M>): Promise<Results[M]> {
      if (!this.can('tasks.get')) throw Error('forbidden')
      const generation = this.generation
      const deadline = Date.now() + taskLimit
      let task: Task = await this.call(method, ...params)
      const id = task.id
      for (;;) {
        if (generation !== this.generation) throw Error('forbidden')
        if (!id || task.method !== method || task.id !== id) throw Error('invalid')
        if (task.state === 'failed') {
          if (task.error.code === 'forbidden') this.clear()
          throw Error(task.error.code)
        }
        if (task.state === 'done' && task.result != null) return task.result as Results[M]
        if (task.state !== 'running') throw Error('invalid')
        if (method === 'config.apply' || method === 'config.abort') this.progressStamp = Date.now()
        const left = deadline - Date.now()
        if (left <= 0) throw new RpcTimeout()
        await new Promise(resolve => setTimeout(resolve, Math.min(left, 1000)))
        if (generation !== this.generation) throw Error('forbidden')
        task = await this.callWithin(deadline - Date.now(), 'tasks.get', { id })
      }
    },
    acceptTransaction(tx: Transaction) {
      this.tx = tx
      this.txStamp = Date.now()
      this.txError = ''
      if (['COMMITTED', 'ROLLED_BACK'].includes(tx.state) && this.active && this.active.revision !== tx.revision) {
        this.setDraft(null)
        this.active = null
      }
    },
    setDraft(profile: Profile | null) {
      this.validated = null
      this.pendingRevision = undefined
      this.draft = profile
      remember(profile?.revision)
    },
    async recoverDraft(epoch?: number) {
      epoch ??= this.txEpoch
      if (!this.active || this.draft || this.busy || !this.can('config.diff')) return
      let revision = this.pendingRevision
      if (revision === undefined) {
        try { revision = Number(sessionStorage.getItem(draftKey)) } catch { return }
      }
      if (!Number.isSafeInteger(revision) || revision <= this.active.revision) return
      const active = this.active, generation = this.generation
      try {
        const diff = await this.call('config.diff', { revision })
        if (epoch !== this.txEpoch || this.active !== active || this.busy || this.draft || generation !== this.generation) return
        if (diff.active.revision !== active.revision || diff.active.id !== active.id || diff.draft.revision !== revision) throw Error('conflict')
        this.setDraft(diff.draft)
      } catch (e) {
        if (!(e instanceof Error && e.message === 'conflict')) throw e
        if (epoch === this.txEpoch && this.active === active && !this.busy && !this.draft) this.setDraft(null)
      }
    },
    async validateDraft() {
      const draft = this.draft
      this.validated = null
      if (!draft || this.busy) throw Error('busy')
      const result = await this.call('config.validate', { profile: draft })
      if (draft !== this.draft) throw Error('conflict')
      if (!result.valid) throw Error('invalid')
      this.validated = draft
    },
    async cancelDraft() {
      const draft = this.draft
      if (!draft || !this.stable || !this.can('config.transaction') || Date.now() - this.txStamp > 4000) throw Error('busy')
      this.busy = true
      this.txEpoch++
      try {
        await this.call('config.cancel', { revision: draft.revision })
        if (draft === this.draft) this.setDraft(null)
      } finally { this.busy = false }
    },
    async syncTransaction(epoch?: number) {
      epoch ??= ++this.txEpoch
      if (!this.can('config.transaction') || this.busy) return
      const generation = this.generation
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
        if (!this.can('config.transaction') || !this.can('config.validate')) throw Error('forbidden')
        if (!this.stable || !this.draft || this.validated !== this.draft) throw Error('conflict')
        this.validated = null
      } else if (tx.state !== 'WAITING_CONFIRMATION' || (action === 'confirm' && !(Date.parse(tx.deadline || '') > Date.now()))) throw Error('timeout')
      this.busy = true
      this.txEpoch++
      try {
        const result = action === 'apply' ? await this.task('config.apply', { revision: this.draft!.revision })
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
      if (this.busy) return
      const generation = this.generation, epoch = ++this.txEpoch
      const superseded = () => {
        if (generation !== this.generation) throw Error('forbidden')
        return epoch !== this.txEpoch || this.busy
      }
      try {
        await this.syncTransaction(epoch)
        if (superseded()) return
        const status = this.can('status') ? await this.call('status') : this.status
        if (superseded()) return
        if (this.can('config.get') && (!this.active || (status && this.active.revision !== status.revision))) {
          const active = await this.call('config.get')
          if (superseded()) return
          if (this.active && this.active.revision !== active.revision) this.setDraft(null)
          this.active = active
        }
        await this.recoverDraft(epoch)
        if (superseded()) return
        this.status = status
        this.stamp = Date.now()
        this.issue = ''
      } catch (e) {
        if (!superseded()) throw e
      }
    },
    async importNikki(id: string, revision: number) {
      return this.stageNikki(revision, { id })
    },
    async importNikkiRules(revision: number) {
      return this.stageNikki(revision, null)
    },
    async stageNikki(revision: number, sources: { id: string } | null) {
      if (this.busy || this.pendingRevision !== undefined) throw Error('busy')
      if (!this.can('config.save') || !this.can('config.diff') || (sources && !this.can('subscriptions.preview_nikki'))) throw Error('forbidden')
      if (this.profile?.revision !== revision) throw Error('conflict')
      const generation = this.generation
      this.busy = true
      this.txEpoch++
      try {
        const result = sources
          ? await this.call('subscriptions.import_nikki', { revision, id: sources.id })
          : await this.call('rules.import_nikki', { revision })
        if (generation !== this.generation) throw Error('forbidden')
        const count = 'added' in result ? result.added : result.rules
        if (!Number.isSafeInteger(count) || count < 0 || !Number.isSafeInteger(result.revision)) throw Error('invalid')
        if (sources && count === 0) {
          if (result.revision !== revision) throw Error('invalid')
          return 0
        }
        if (result.revision <= revision) throw Error('invalid')
        this.validated = null
        this.draft = null
        this.pendingRevision = result.revision
        remember(result.revision)
        const diff = await this.call('config.diff', { revision: result.revision })
        if (generation !== this.generation) throw Error('forbidden')
        if (diff.draft?.revision !== result.revision) throw Error('invalid')
        this.setDraft(diff.draft)
        return count
      } finally {
        if (generation === this.generation) this.busy = false
      }
    },
    async save(profile: Profile) {
      if (this.busy) throw Error('busy')
      this.busy = true
      this.txEpoch++
      try {
        const generation = this.generation
        const { revision } = await this.call(
          'config.save',
          { revision: profile.revision, profile },
        )
        if (generation !== this.generation) throw Error('forbidden')
        this.setDraft({ ...profile, revision })
      } finally {
        this.busy = false
      }
    },
  },
})
