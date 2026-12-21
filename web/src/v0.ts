// WB-03 v0: rpcd payloads, direct responses and task results.
import type { Entity, Profile } from './stores/manager'
type Server = Entity
type Rule = Entity
type RouteAction = NonNullable<Entity['action']>
export type Fault = {message?: string; code: "unknown_method"|"forbidden"|"invalid"|"too_large"|"conflict"|"unavailable"|"busy"|"timeout"}
export type Transaction = {deadline?: string; id: string; profile_id: string; base_revision: number; revision: number; state: "DRAFT"|"VALIDATING"|"PREPARED"|"APPLYING"|"HEALTH_CHECK"|"WAITING_CONFIRMATION"|"COMMITTED"|"ROLLING_BACK"|"ROLLED_BACK"|"RECOVERY_REQUIRED"; started_at: string; completed_at?: string}
export type Connection = {revision?: number; action?: string; reason?: string; id: string; device_id: string; source_ip: string; source_port: number; destination_ip: string; destination_port: number; domain?: string; protocol: "tcp"|"udp"; family: 4|6; rule_id: string; rule_name: string; server_id: string|""; wan: string; socket_interface?: string; interface_source?: 'bound' | 'local_address'; socket_networks?: string[]; egress_interface?: string; egress_networks?: string[]; failure_action: string; failure_reason?: string; bytes: number; bytes_per_second: number; duration_ms: number; state: string}
export type NikkiPreview = {id: string; unique: number; skipped: number; names: string[]}
export type SubscriptionCheck = {id: string; result: 'running' | 'updated' | 'unchanged' | 'deferred' | 'fetch_failed' | 'invalid' | 'recovery' | 'apply_failed' | 'expired' | 'revoked' | 'forbidden' | 'not_found' | 'empty' | 'too_large' | 'device_limit' | 'hwid_rejected'; attempt: number; success?: number; next: number}
export type SubscriptionUsage = {id: string; observed: number; upload?: string; download?: string; total?: string; expire?: number}
export type WANChannel = {
  network: string
  link: 'up' | 'down' | 'unknown'
  route_ipv4: 'matched' | 'mismatch' | 'down' | 'unknown'
  tracking: 'online' | 'offline' | 'connecting' | 'disconnecting' | 'paused' | 'disabled' | 'unknown'
}
export type Status = {revision: number; drift: boolean; wan_channels?: WANChannel[]; subscription_checks?: SubscriptionCheck[]; subscription_usage?: SubscriptionUsage[]}
export type Valid = {valid: boolean}
export type Revision = {revision: number}
export type Diff = {active: Profile; draft: Profile}
export type Servers = {servers: Array<Server>}
export type Rules = {rules: Array<Rule>}
export type Connections = {cursor?: string; base_cursor?: string; removed?: Array<string>; total: number; connections: Array<Connection>}
export type Closed = {closed: boolean}
export type Check = {delay_ms: number}
export type Diagnostics = {
  healthy: boolean
  revision?: number
  available_memory_kib?: number
  available_disk_kib?: number
  checks?: { id: string; state: string }[]
}
export type EncryptedBackup = {ciphertext: string}
export type Draft = Revision
export type Route = {ip?: string; ttl?: number; cname?: string; country?: string; geoip?: {checked: number; matches: string[]}; ambiguous?: boolean; addresses?: Route[]; revision?: number; kind: string; rule_id: string; trace: Array<{rule_id: string; matched: boolean; reason: string}>; reason: string; warnings: Array<string>; primary: RouteAction; fallback: RouteAction; available: boolean; wan: string; target_id?: string}
export interface Requests {
  'subscriptions.replace': {revision: number; id: string; name: string; url: string; enabled: boolean}
  'subscriptions.add': {revision: number; name: string; url: string; enabled: boolean}
  'subscriptions.preview_nikki': Record<string, never>
  'subscriptions.import_nikki': {revision: number; id: string}
  'rules.import_nikki': {revision: number},
  'status': Record<string, never>
  'config.get': Record<string, never>
  'config.validate': {profile: Profile}
  'config.save': {revision: number; profile: Profile}
  'config.diff': {revision: number}
  'config.cancel': {revision: number}
  'config.apply': {revision: number}
  'config.rollback': {revision: number}
  'servers.list': Record<string, never>
  'servers.check': {id: string}
  'subscriptions.refresh': {id: string}
  'rulesets.refresh': {id: string; revision: number}
  'rules.list': Record<string, never>
  'routes.explain': {destination: string; resolve?: boolean; device_id?: string; protocol?: "tcp"|"udp"; family?: 4|6; port?: number}
  'connections.list': {offset?: number; limit?: number; device_id?: string; server_id?: string; rule_id?: string; domain?: string; ip?: string; protocol?: "tcp"|"udp"; since?: string; family?: 4|6}
  'connections.close': {id: string}
  'diagnostics.run': Record<string, never>
  'backup.export': Record<string, never>
  'backup.export_secrets': Record<string, never>
  'backup.import': {revision: number; profile: Profile}
  'tasks.get': {id: string}
  'config.transaction': Record<string, never>
  'config.confirm': {id: string}
  'config.abort': {id: string}
}
export interface Results {
  'subscriptions.replace': Revision
  'subscriptions.add': Revision
  'subscriptions.preview_nikki': NikkiPreview
  'subscriptions.import_nikki': {revision: number; added: number}
  'rules.import_nikki': {revision: number; rules: number},
  'status': Status
  'config.get': Profile
  'config.validate': Valid
  'config.save': Draft
  'config.diff': Diff
  'config.cancel': Revision
  'config.apply': Transaction
  'config.rollback': Transaction
  'servers.list': Servers
  'servers.check': Check
  'subscriptions.refresh': Revision
  'rulesets.refresh': Revision
  'rules.list': Rules
  'routes.explain': Route
  'connections.list': Connections
  'connections.close': Closed
  'diagnostics.run': Diagnostics
  'backup.export': Profile
  'backup.export_secrets': EncryptedBackup
  'backup.import': Draft
  'tasks.get': Task
  'config.transaction': Transaction
  'config.confirm': Transaction
  'config.abort': Transaction
}
export const limits = {
  'subscriptions.preview_nikki': 4096,
  'subscriptions.replace': 16384,
  'subscriptions.add': 16384,
  'subscriptions.import_nikki': 4096,
  'rules.import_nikki': 4096,
  'status': 4096,
  'config.get': 4096,
  'config.validate': 524288,
  'config.save': 524288,
  'config.diff': 4096,
  'config.cancel': 4096,
  'config.apply': 4096,
  'config.rollback': 4096,
  'servers.list': 4096,
  'servers.check': 4096,
  'subscriptions.refresh': 4096,
  'rulesets.refresh': 4096,
  'rules.list': 4096,
  'routes.explain': 4096,
  'connections.list': 4096,
  'connections.close': 4096,
  'diagnostics.run': 4096,
  'backup.export': 4096,
  'backup.export_secrets': 4096,
  'backup.import': 524288,
  'tasks.get': 4096,
  'config.transaction': 4096,
  'config.confirm': 4096,
  'config.abort': 4096,
} as const
export type AsyncMethod = "config.apply"|"config.rollback"|"servers.check"|"subscriptions.refresh"|"rulesets.refresh"|"diagnostics.run"|"backup.export"|"backup.export_secrets"|"backup.import"|"config.abort"
export type Method = keyof Requests
export type Args<M extends Method> = {} extends Requests[M] ? [args?: Requests[M]] : [args: Requests[M]]
export type Task<M extends AsyncMethod = AsyncMethod> = M extends AsyncMethod ? { id: string; method: M } & (
  | { state: 'running' }
  | { state: 'done'; result: Results[M] }
  | { state: 'failed'; error: Fault }
) : never
export type ResponseData<M extends Method> = M extends AsyncMethod ? Task<M> : Results[M]

export function payload(method: Method, args: object) {
  const data = JSON.stringify(args)
  if (new TextEncoder().encode(data).length > limits[method]) throw Error('too_large')
  return data
}

export function mergePage(previous: Connection[], cursor: string | undefined, page: Connections, limit: number) {
  if (page.base_cursor !== undefined && page.base_cursor !== cursor) return null
  const rows = new Map((page.base_cursor ? previous : []).map(row => [row.id, row]))
  for (const id of page.removed || []) rows.delete(id)
  for (const row of page.connections) rows.set(row.id, row)
  if (rows.size > limit) throw Error('invalid')
  return [...rows.values()]
}
