import {defineStore,storeToRefs} from 'pinia'
import { t } from '../routes/i18n'
import type { InjectionKey } from 'vue'
import { copy, type Profile, type Source } from '../routes/model'
export type Status = {
  id: string
  state: string
  deadline?: string
  profile_id: string
  base_revision: number
  revision: number
}
export type Report = {
  token: string
  errors: string[]
  warnings: string[]
  affected?: number
  allowed: boolean
  rollback: boolean
  current?: Profile
}
export interface Manager {
  read(): Promise<Profile>
  validate(profile: Profile): Promise<Report>
  apply(token: string, scope: 'new' | 'terminate'): Promise<Status>
  status(): Promise<Status>
  confirm(id: string): Promise<Status>
  registerSource?(url:string):Promise<{url_ref:string}>
  abort(id: string): Promise<Status>
  lookup?(
    kind: string,
    value: string,
  ): Promise<{ value: string; source: string; version: string }[]>
  refresh?(id: string): Promise<string>
  schedule?(source: Source): Promise<string>
}
export const managerKey: InjectionKey<Manager> = Symbol('WellBoard Manager')
const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b)
const keys = ['rules', 'mappings', 'lists', 'services', 'rule_sources'] as const
export function compare(base: Profile, draft: Profile) {
  const changes: { key: string; before: unknown; after: unknown }[] = []
  for (const field of keys) {
    const prev = new Map(base[field].map((x, i) => [x.id, { i, x }] as const)),
      next = new Map(draft[field].map((x, i) => [x.id, { i, x }] as const))
    for (const id of new Set([...prev.keys(), ...next.keys()])) {
      const before = prev.get(id),
        after = next.get(id)
      if (!same(before, after))
        changes.push({ key: field + '/' + id, before, after })
    }
  }
  if (!same(base.default_action, draft.default_action))
    changes.push({
      key: 'DEFAULT',
      before: base.default_action,
      after: draft.default_action,
    })
  for(const field of ['geography','default_failover','mesh_endpoints'] as const)
    if(!same(base[field],draft[field])) changes.push({key:field,before:base[field],after:draft[field]})
  return changes
}
export function rebase(base: Profile, draft: Profile, current: Profile) {
  const merged = copy(current),
    conflicts: string[] = []
  for (const field of [...keys, 'default_action','geography','default_failover','mesh_endpoints'] as const) {
    if (same(base[field], draft[field]) || same(current[field], draft[field]))
      continue
    if (same(base[field], current[field]))
      Object.assign(merged, { [field]: draft[field]===undefined ? undefined : copy(draft[field]) })
    else conflicts.push(field)
  }
  return { merged, conflicts }
}
export function remaining(s?: Status, now = Date.now()) {
  const ms = Date.parse(s?.deadline ?? '') - now
  return s?.state === 'WAITING_CONFIRMATION' && ms > 0
    ? Math.ceil(ms / 1000)
    : 0
}

export function fault(e:unknown){
  const f=e as {error?:{code?:string};code?:string;message?:string}
  const code=f?.error?.code ?? f?.code ?? f?.message ?? ''
  return ['unknown_method','forbidden','invalid','too_large','conflict','unavailable','busy','timeout','unsupported'].includes(code) ? t(code) : t('unavailable')
}
const transaction=defineStore('wb08-transaction',{state:()=>({status:undefined as Status|undefined})})
export function useTransaction(){ return storeToRefs(transaction()).status }
