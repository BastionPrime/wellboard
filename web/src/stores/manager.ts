import { defineStore } from 'pinia'
import { t, tr } from '../i18n'
import { actionChoiceInventory, isImportedRuleSet, validActionChoices, type ActionChoice, type Source } from '../features/routes/model'
import { useDraft } from './draft'
import { groupForSave, groupsNeedingChoice, validLinkedGroup, updateTagGroups, validServerTags, type GroupChoice } from '../groupMembers'
export interface Entity extends GroupChoice {
  id: string
  name: string
  type?: string
  disabled?: boolean
  missing?: boolean
  enabled?: boolean
  device_ids?: string[]
  device_group_ids?: string[]
  service_ids?: string[]
  wan_binding_id?: string
  interface?: string
  mac?: string
  ip?: string
  url_ref?: string
  auto_minutes?: number
  expires_at?: number
  unavailable?: 'expired' | 'revoked'
  action?: { kind: string; target_id?: string }
  action_choices?: ActionChoice[]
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
  rule_sources?: Pick<Source, 'id' | 'name' | 'kind' | 'url_ref'>[]
  default_action?: { kind: string; target_id?: string }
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
function checkActionChoices(profile: Profile) {
  if (!profile.rules?.some(r => r.action_choices !== undefined)) return
  const inventory = actionChoiceInventory(profile)
  if (profile.rules.some(r => !validActionChoices(inventory, r))) throw Error('invalid')
}

const draftKey = 'wellboard.draftRevision'
function remember(revision?: number) {
  try {
    if (revision) sessionStorage.setItem(draftKey, String(revision))
    else sessionStorage.removeItem(draftKey)
  } catch { /* Storage may be disabled by the browser. */ }
}
const rpcLimit = 15_000
const taskLimit = 120_000
class SetupRpcError extends Error {}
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
function isSessionFailure(e: unknown) {
  const failure = e as { code?: number; status?: number; name?: string }
  return [401, 403, 6].includes(Number(failure?.code ?? failure?.status)) || failure?.name === 'SessionError'
}
let rpc: Rpc | undefined
let ubus: Record<string, string[]> | undefined
export class NikkiRuleError extends Error {
  constructor(readonly index: number, readonly reason: string) { super('invalid') }
}
export function problem(e: unknown) {
  const code = e instanceof Error ? e.message : ''
  if (code === 'tag_group_graph') return t('serverTags.graphError')
  if (code === 'group_choice_required') return t('groups.choiceRequired')
  if (code === 'setup_conflict') return tr(
    'Не удалось определить план сети. Проверьте, что LAN и WAN включены и используют разные устройства. Для mwan3 нужны однозначные правила и маршруты для каждого канала.',
    'Cannot determine the network plan. Check that LAN and WAN are up on separate devices. Each mwan3 uplink needs unambiguous routing rules and routes.',
  )
  return t('rpc.' + (['unknown_method','forbidden','invalid','too_large','conflict','unavailable','busy','timeout'].includes(code) ? code : 'unavailable'))
}
export type Setup = { enabled: boolean; configured: boolean; manager_running: boolean; core_running: boolean; off_verified?: boolean }
export function setupGate(setup: Setup): 'unconfigured' | 'off' | 'fault' | 'unverified' | '' {
  if (!setup.enabled) {
    if (setup.manager_running || setup.core_running || setup.off_verified !== true) return 'unverified'
    return setup.configured ? 'off' : 'unconfigured'
  }
  return setup.manager_running && setup.core_running ? '' : 'fault'
}

export function startupProblem(error: unknown, setup: Setup | null): string {
  const code = error instanceof Error ? error.message : ''
  if (['busy', 'forbidden', 'conflict'].includes(code)) return problem(error)
  if (!setup || setupGate(setup) !== 'off') return tr(
    'Запуск не подтверждён. Закройте окно и проверьте состояние WellBoard перед повторной попыткой.',
    'Startup is unconfirmed. Close this dialog and check WellBoard status before retrying.',
  )
  switch (code) {
    case 'nikki_not_idle': return tr(
      'WellBoard выключен. Не удалось подтвердить остановку Nikki или Mihomo. Проверьте их состояние и автозапуск.',
      'WellBoard is off. Could not confirm that Nikki and Mihomo are stopped. Check their status and startup settings.',
    )
    case 'nikki_routes': return tr(
      'WellBoard выключен. Проверьте номера таблиц маршрутизации Nikki и оставшиеся правила IPv4 и IPv6. Не очищайте таблицы вручную.',
      'WellBoard is off. Check Nikki routing table numbers and remaining IPv4 and IPv6 rules. Do not flush tables manually.',
    )
    case 'nikki_device': return tr(
      'WellBoard выключен. Проверьте имя виртуального интерфейса Nikki: оно не должно совпадать с сетевыми интерфейсами роутера.',
      'WellBoard is off. Check the Nikki dummy interface name. It must not match a router network interface.',
    )
    case 'nikki_check': return tr(
      'WellBoard выключен. Не удалось проверить состояние Nikki. Проверьте доступность служб роутера и несохранённые изменения в LuCI.',
      'WellBoard is off. Could not verify Nikki status. Check router services and pending LuCI changes.',
    )
    default: return tr(
      'Роутер подтвердил, что WellBoard выключен и его правила перехвата сняты.',
      'The router confirmed that WellBoard is off and its interception rules are cleared.',
    )
  }
}

export function shutdownProblem(error: unknown, setup: Setup | null): string {
  const code = error instanceof Error ? error.message : ''
  if (code === 'forbidden' || code === 'busy') return problem(error)
  if (setup && setupGate(setup) === 'unverified') {
    return tr('Отключение не завершено. Обычные маршруты не подтверждены, интернет может быть недоступен. Повторите выключение и восстановление маршрутов.',
      'Shutdown is incomplete. Normal routing is unconfirmed and internet access may be unavailable. Retry turning off the VPN and restoring routes.')
  }
  if (code === 'runtime_conflict' && setup && setupGate(setup) === '' && setup.off_verified === false) {
    return tr('Обнаружен ещё один процесс WellBoard. Службы VPN продолжают работать. Остановите лишний экземпляр и повторите выключение.',
      'Another WellBoard process was detected. VPN services are still running. Stop the extra instance and retry shutdown.')
  }
  if (setup && ['off', 'unconfigured'].includes(setupGate(setup))) {
    return tr('Роутер подтвердил отключение VPN и снятие правил перехвата. Закройте окно и проверьте состояние.',
      'The router confirmed the VPN is off and interception rules are cleared. Close this dialog and check the status.')
  }
  return tr('Не удалось подтвердить выключение VPN. Закройте окно и проверьте состояние WellBoard перед повторной попыткой.',
    'VPN shutdown could not be confirmed. Close this dialog and check WellBoard status before retrying.')
}

// Direct reply of wellboard.setup preview (no rpcd v0 payload envelope).
export type SetupPreview = {
  lan: string
  wan: string
  wan2?: string
  port: number
  dns: number
  ipv6: boolean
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
    setup: null as Setup | null,
    setupPhase: 'idle' as 'idle' | 'opening' | 'previewing' | 'creating' | 'failed' | 'done',
    setupPreview: null as SetupPreview | null,
    setupError: '',
    stamp: 0,
    issue: '',
    busy: false,
  }),
  getters: {
    profile: (s) => s.draft || s.active,
    draftGroupsNeedingChoice: (s) => groupsNeedingChoice(s.draft?.server_groups ?? []),
    canRefreshRuleSet: (s) => ['config.get', 'config.save', 'config.apply', 'rulesets.refresh', 'tasks.get']
      .every(method => s.grants.includes(method) || s.grants.includes('*')),
    ruleSetRefreshBlocked: (s) => s.busy || !!s.draft || s.pendingRevision !== undefined ||
      (!!s.tx && !['COMMITTED', 'ROLLED_BACK'].includes(s.tx.state)),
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
      ubus = undefined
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
        ubus = access.ubus
        rpc = client
        this.grants = permissions
        this.setup = null
        await this.probeSetup(generation, client)
        if (generation !== this.generation || rpc !== client) return
        this.session = 'active'
        this.ready = true
      } catch (e) {
        if (generation === this.generation) this.clear(e instanceof Error && e.message === 'forbidden' ? 'denied' : 'offline')
      }
    },
    async probeSetup(generation: number, client: Rpc, keepFault = false) {
      const allowed = [ubus?.['wellboard.setup'], ubus?.['*']].some(
        grant => Array.isArray(grant) && (grant.includes('status') || grant.includes('*')),
      )
      if (!allowed) return
      try {
        const reply = await bounded(client.declare({
          object: 'wellboard.setup',
          method: 'status',
          params: [],
          reject: true,
        })())
        if (generation !== this.generation || rpc !== client) return
        if (reply?.error?.code === 'forbidden') return this.clear()
        const value = reply as Partial<Setup>
        if (!value || reply.error ||
          typeof value.enabled !== 'boolean' || typeof value.configured !== 'boolean' ||
          typeof value.manager_running !== 'boolean' || typeof value.core_running !== 'boolean'
        ) throw Error('unavailable')
        this.setup = value as Setup
      } catch (e) {
        if (generation !== this.generation || rpc !== client) return
        const failure = e as { code?: number; status?: number; name?: string }
        if ([401, 403, 6].includes(Number(failure?.code ?? failure?.status)) || failure?.name === 'SessionError') {
          this.clear()
        } else if (!keepFault) {
          this.setup = null
        }
      }
    },
    async retrySetup() {
      if (!this.ready || !rpc || this.busy) return
      const generation = this.generation
      this.busy = true
      try {
        await this.probeSetup(generation, rpc, !!this.setup && setupGate(this.setup) === 'fault')
        if (generation === this.generation && this.setupPhase === 'failed') {
          this.setupPhase = 'idle'
          this.setupPreview = null
          this.setupError = ''
        }
      } finally {
        if (generation === this.generation) this.busy = false
      }
    },
    hasSetupMethod(method: string) {
      return [ubus?.['wellboard.setup'], ubus?.['*']].some(
        grant => Array.isArray(grant) && (grant.includes(method) || grant.includes('*')),
      )
    },
    async setupCall(method: 'preview' | 'create' | 'vpn_off' | 'vpn_on', args: string[], ms = rpcLimit): Promise<Record<string, unknown> | null> {
      if (!rpc) throw Error('unavailable')
      const reply = (await bounded(rpc.declare({
        object: 'wellboard.setup',
        method,
        params: method === 'create' ? (args.length === 3 ? ['lan', 'wan', 'wan2'] : ['lan', 'wan']) : (method === 'vpn_off' || method === 'vpn_on') ? ['confirm'] : [],
        reject: true,
      })(...args), Math.min(ms, rpcLimit)) as unknown) as Record<string, unknown> | null
      const code = reply?.error
      if (code !== undefined) throw new SetupRpcError(typeof code === 'string' && code ? code : 'invalid')
      return reply
    },
    canDisableVpn() {
      return this.ready && this.hasSetupMethod('vpn_off') && this.hasSetupMethod('status') && this.can('config.apply')
    },
    canEnableVpn() {
      return this.canDisableVpn() && this.hasSetupMethod('vpn_on') && !!this.setup && setupGate(this.setup) === 'off'
    },
    async disableVpn() { return this.controlVpn('vpn_off') },
    async enableVpn() { return this.controlVpn('vpn_on') },
    async controlVpn(method: 'vpn_on' | 'vpn_off') {
      const start = method === 'vpn_on'
      if (!rpc || !this.canDisableVpn() || (start && !this.hasSetupMethod('vpn_on'))) throw Error('forbidden')
      if (start && !this.canEnableVpn()) throw Error('conflict')
      if (this.busy || (this.tx && !['COMMITTED', 'ROLLED_BACK', 'DRAFT'].includes(this.tx.state))) throw Error('busy')
      const client = rpc, generation = this.generation
      this.busy = true
      this.txEpoch++
      try {
        let reply = await this.setupCall(method, [start ? 'apply-profile' : 'restore-routing'])
        if (generation !== this.generation || rpc !== client) throw Error('forbidden')
        if (start || reply?.stopped !== true || reply.id !== undefined || reply.state !== undefined || reply.failure !== undefined) {
          const id = reply?.id
          if (reply?.state !== 'running' || typeof id !== 'string' || !/^[0-9a-f]{32}$/.test(id)) throw Error('unavailable')
          const deadline = Date.now() + (start ? 210_000 : 75_000)
          for (;;) {
            if (reply?.id !== id) throw Error('unavailable')
            if (reply.state === 'failed') throw new SetupRpcError(typeof reply.failure === 'string' && reply.failure ? reply.failure : 'unavailable')
            if (reply.state === 'done' && reply.failure === undefined) break
            if (reply.state !== 'running' || reply.failure !== undefined) throw Error('unavailable')
            const left = deadline - Date.now()
            if (left <= 0) throw new RpcTimeout()
            await new Promise(resolve => setTimeout(resolve, Math.min(1000, left)))
            if (generation !== this.generation || rpc !== client) throw Error('forbidden')
            if (Date.now() >= deadline) throw new RpcTimeout()
            try {
              reply = await this.setupCall(method, [`poll:${id}`], deadline - Date.now())
            } catch (e) {
              if (e instanceof SetupRpcError || isSessionFailure(e)) throw e
              // Applying routes can briefly interrupt the connection. Retry only the poll.
            }
            if (generation !== this.generation || rpc !== client) throw Error('forbidden')
          }
        }
        await this.probeSetup(generation, client)
        if (generation !== this.generation || rpc !== client) throw Error('forbidden')
        if (!this.setup || (start
          ? setupGate(this.setup) !== '' || !this.setup.configured || this.setup.off_verified !== false
          : !['off', 'unconfigured'].includes(setupGate(this.setup)))) throw Error('unavailable')
        this.tx = null
        this.status = null
        this.setupError = ''
      } catch (e) {
        if (generation !== this.generation || rpc !== client) throw Error('forbidden')
        if (isSessionFailure(e) || (e instanceof SetupRpcError && e.message === 'forbidden')) {
          this.clear()
          throw Error('forbidden')
        }
        await this.probeSetup(generation, client)
        if (generation !== this.generation || rpc !== client) throw Error('forbidden')
        throw e
      } finally {
        if (generation === this.generation) this.busy = false
      }
    },
    async openSetupWizard() {
      if (['opening', 'previewing', 'creating'].includes(this.setupPhase)) return
      if (!this.hasSetupMethod('preview') || !this.hasSetupMethod('create') || !this.can('config.save'))
        throw Error('forbidden')
      if (!this.ready || !rpc || this.busy) throw Error('busy')
      const generation = this.generation
      this.busy = true
      this.setupError = ''
      this.setupPhase = 'opening'
      try {
        const reply = await this.setupCall('preview', [])
        if (generation !== this.generation) return
        if (!reply || typeof reply.lan !== 'string' || !reply.lan || typeof reply.wan !== 'string' || !reply.wan ||
          (reply.wan2 !== undefined && (reply.wan2 !== 'wanb' || reply.wan !== 'wan')) ||
          reply.port !== 7893 || reply.dns !== 0 || reply.ipv6 !== true)
          throw Error('invalid')
        this.setupPreview = reply as unknown as SetupPreview
        this.setupPhase = 'previewing'
      } catch (e) {
        if (generation !== this.generation) throw e
        const failure = e as { code?: number; status?: number; name?: string }
        if ([401, 403, 6].includes(Number(failure?.code ?? failure?.status)) || failure?.name === 'SessionError') {
          this.clear()
          throw e
        }
        this.setupPhase = 'failed'
        this.setupPreview = null
        this.setupError = problem(e)
        throw e
      } finally {
        if (generation === this.generation) this.busy = false
      }
    },
    async createFromSetup() {
      const preview = this.setupPreview
      if (!preview || this.setupPhase !== 'previewing' || this.busy) throw Error('busy')
      if (!this.hasSetupMethod('create') || !this.can('config.save')) throw Error('forbidden')
      const generation = this.generation
      this.busy = true
      this.setupPhase = 'creating'
      try {
        const reply = await this.setupCall('create', preview.wan2 ? [preview.lan, preview.wan, preview.wan2] : [preview.lan, preview.wan])
        if (generation !== this.generation) return
        if (reply?.created !== true) throw Error('invalid')
        this.setupError = ''
        const client = rpc
        if (client) await this.probeSetup(generation, client)
        if (generation !== this.generation) return
        if (!this.setup || setupGate(this.setup) !== 'off') throw Error('unavailable')
        if (this.setupPhase === 'creating') this.setupPhase = 'done'
      } catch (e) {
        if (generation !== this.generation) throw e
        const failure = e as { code?: number; status?: number; name?: string }
        if ([401, 403, 6].includes(Number(failure?.code ?? failure?.status)) || failure?.name === 'SessionError') {
          this.clear()
          throw e
        }
        if (this.setupPhase === 'creating') {
          this.setupPhase = 'failed'
          this.setupError = problem(e)
        }
        throw e
      } finally {
        if (generation === this.generation) this.busy = false
      }
    },
    closeSetup() {
      this.setupPhase = 'idle'
      this.setupPreview = null
      this.setupError = ''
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
      if ((method === 'subscriptions.add' || method === 'subscriptions.replace') && reply.error?.code === 'conflict' && reply.error.message === 'subscription:duplicate')
        throw Error('subscription:duplicate')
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
          if (method === 'subscriptions.refresh' && task.error.code === 'unavailable' &&
              (task.error.message === 'subscription:device_limit' || task.error.message === 'subscription:hwid_rejected'))
            throw Error(task.error.message)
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
      if (this.draftGroupsNeedingChoice.length) throw Error('group_choice_required')
      checkActionChoices(draft)
      const result = await this.call('config.validate', { profile: draft })
      if (draft !== this.draft) throw Error('conflict')
      if (!result.valid) throw Error('invalid')
      this.validated = draft
    },
    async refreshDraftTransaction() {
      const { generation, draft, active, tx } = this
      if (!draft || !active || !tx || !this.stable || !this.can('config.transaction')) throw Error('busy')
      this.busy = true
      const epoch = ++this.txEpoch
      try {
        const current = await this.call('config.transaction')
        if (generation !== this.generation || epoch !== this.txEpoch || this.tx !== tx ||
            this.active !== active || this.draft !== draft) throw Error('conflict')
        this.acceptTransaction(current)
        if (current.id !== tx.id || current.state !== tx.state || current.profile_id !== tx.profile_id ||
            current.revision !== tx.revision || current.base_revision !== tx.base_revision) {
          this.validated = null
          throw Error('conflict')
        }
      } catch (e) {
        if (generation === this.generation && epoch === this.txEpoch) this.txError = problem(e)
        throw e
      } finally {
        if (generation === this.generation) this.busy = false
      }
    },
    async cancelDraft() {
      const draft = this.draft, generation = this.generation
      if (Date.now() - this.txStamp >= 4000) await this.refreshDraftTransaction()
      if (generation !== this.generation || !draft || draft !== this.draft || !this.stable || !this.can('config.transaction')) throw Error('busy')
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
      const generation = this.generation, draft = this.draft
      if (action === 'apply' && this.draftGroupsNeedingChoice.length) throw Error('group_choice_required')
      if (action === 'apply' && Date.now() - this.txStamp >= 4000) await this.refreshDraftTransaction()
      const tx = this.tx
      if (generation !== this.generation || !tx || this.busy || this.txError || Date.now() - this.txStamp >= 4000) throw Error('busy')
      if (action === 'apply') {
        if (!this.can('config.transaction') || !this.can('config.validate')) throw Error('forbidden')
        if (!this.stable || !this.draft || draft !== this.draft || this.validated !== this.draft) throw Error('conflict')
        checkActionChoices(this.draft)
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
    async saveSubscriptionURL(name: string, url: string, enabled: boolean, id?: string) {
      if (!this.can('config.save') || !this.can('config.diff')) throw Error('forbidden')
      if (id === undefined ? !this.can('subscriptions.add') : !this.can('subscriptions.replace') || !this.can('subscriptions.refresh')) throw Error('forbidden')
      const active = this.active, previous = this.profile
      if (!active || !previous || active.id !== previous.id) throw Error('conflict')
      if (this.busy || this.pendingRevision !== undefined) throw Error('busy')
      const generation = this.generation
      this.busy = true
      this.txEpoch++
      try {
        const request = { revision: previous.revision, name, url, enabled }
        if (id !== undefined && !previous.subscriptions.some(s => s.id === id)) throw Error('conflict')
        const { revision } = id === undefined ? await this.call('subscriptions.add', request)
          : await this.call('subscriptions.replace', { ...request, id })
        await this.readSubscriptionDraft(generation, active, previous.revision, revision)
      } finally {
        if (generation === this.generation) this.busy = false
      }
    },
    async readSubscriptionDraft(generation: number, active: Profile, previous: number, revision: number) {
      if (generation !== this.generation) throw Error('forbidden')
      if (!Number.isSafeInteger(revision) || revision <= previous) throw Error('conflict')
      this.validated = null
      this.draft = null
      this.pendingRevision = revision
      remember(revision)
      const diff = await this.call('config.diff', { revision })
      if (generation !== this.generation) throw Error('forbidden')
      if (this.active !== active || diff.active?.id !== active.id || diff.active.revision !== active.revision ||
          diff.draft?.id !== active.id || diff.draft.revision !== revision) throw Error('conflict')
      this.setDraft(diff.draft)
      return diff.draft
    },
    async refreshRuleSet(id: string, revision: number) {
      if (!this.canRefreshRuleSet) throw Error('forbidden')
      if (this.ruleSetRefreshBlocked || useDraft().dirty) throw Error('busy')
      const { active, generation } = this
      if (!active || active.revision !== revision ||
          !active.rule_sources?.some(s => s.id === id && isImportedRuleSet(s))) throw Error('conflict')
      this.busy = true
      this.txEpoch++
      try {
        const result = await this.task('rulesets.refresh', { id, revision })
        if (generation !== this.generation) throw Error('forbidden')
        if (!Number.isSafeInteger(result.revision) || result.revision < revision) throw Error('invalid')
        if (result.revision === revision) return false
        const current = await this.call('config.get')
        if (generation !== this.generation) throw Error('forbidden')
        if (this.active !== active || current.id !== active.id ||
            !Number.isSafeInteger(current.revision) || current.revision < result.revision) throw Error('conflict')
        this.active = current
        this.stamp = Date.now()
        return true
      } finally {
        if (generation === this.generation) this.busy = false
      }
    },
    async refreshSubscription(id: string) {
      if (!this.can('config.save') || !this.can('config.diff') || !this.can('subscriptions.refresh')) throw Error('forbidden')
      if (this.busy || this.pendingRevision !== undefined) throw Error('busy')
      const active = this.active, previous = this.profile?.revision
      if (!active || !previous || !active.subscriptions.some(s => s.id === id && s.enabled) ||
          !this.profile?.subscriptions.some(s => s.id === id && s.enabled)) throw Error('conflict')
      const generation = this.generation
      this.busy = true
      this.txEpoch++
      try {
        const current = this.profile
        const { revision } = await this.task('subscriptions.refresh', { id })
        if (generation !== this.generation) throw Error('forbidden')
        if (this.active !== active || this.profile !== current) throw Error('conflict')
        if (revision === previous) return null
        const draft = await this.readSubscriptionDraft(generation, active, previous, revision)
        return draft.servers.filter(s => s.subscription_id === id && !s.disabled && !s.missing).length
      } finally {
        if (generation === this.generation) this.busy = false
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
    async saveServer(profile: Profile, server: Entity) {
      const previous = profile.servers.find(s => s.id === server.id)
      if (!previous || !validServerTags(server.tags ?? [])) throw Error('invalid')
      const servers = profile.servers.map(s => s.id === server.id ? server : s)
      const { groups, blockers } = updateTagGroups(profile.server_groups, servers, previous, server)
      if (blockers.length) throw Error(blockers.some(b => b.reason === 'graph') ? 'tag_group_graph' : 'conflict')
      await this.save({ ...profile, servers, server_groups: groups })
    },
    async save(profile: Profile) {
      if (this.busy) throw Error('busy')
      checkActionChoices(profile)
      if (profile.servers?.some(s => !validServerTags(s.tags ?? []))) throw Error('invalid')
      if (profile.server_groups) {
        const server_groups = profile.server_groups.map(groupForSave)
        if (server_groups.some(g => !validLinkedGroup(g, profile.servers, profile.subscriptions, { allowUnselected: true }))) throw Error('invalid')
        profile = { ...profile, server_groups }
      }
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
