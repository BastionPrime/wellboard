export type Item = { id: string; name: string; disabled?: boolean }
export const fields = [
  'device',
  'device_group',
  'source_cidr',
  'cidr',
  'service',
  'list',
  'domain',
  'suffix',
  'keyword',
  'regex',
  'geosite',
  'geoip',
  'ip',
  'port',
  'source_port',
  'protocol',

] as const
export type Field = (typeof fields)[number]
export type Node = {
  id: string
  kind: Field | 'AND' | 'OR' | 'NOT'
  value: string
  children: Node[]
}
export type Action = { kind: string; target_id?: string; targets?: string[]; final?: string }
export type Geography = { id: string; countries: Record<string, Action>; default: Action }
export type Rule = Item & {
  enabled: boolean
  priority: number
  exception: boolean
  condition: Node
  loose: Node[]
  action: Action
  failure: Action & { final?: string }
  original?: { tree: Node; wire: WireRule }
}
export type Service = Item & {
  domains: string[]
  cidrs: string[]
  ports: number[]
  rule_source_ids: string[]
  extra?: Node
}
export type List = Item & { kind: Field; values: string[] }
export type Source = Item & {
  kind: string
  url_ref: string
  enabled: boolean
  time: string
  zone: string
  days: number[]
  auto: boolean
  version?: string
  last?: string
  next?: string
}
export type Mapping = {
  id: string
  country: string
  mode: string
  action: Action
}
export type Profile = {
  id: string
  revision: number
  servers: Item[]
  server_groups: (Item & { server_ids: string[] })[]
  devices: Item[]
  device_groups: Item[]
  services: Service[]
  lists: List[]
  rule_sources: Source[]
  mappings: Mapping[]
  rules: Rule[]
  default_action: Action
  default_failover?: Action
  geography?: Geography[]
  mesh_endpoints?: {id:string; interface:string}[]
}
export function empty(): Profile {
  return {
    id: '',
    revision: 0,
    servers: [],
    server_groups: [],
    devices: [],
    device_groups: [],
    services: [],
    lists: [],
    rule_sources: [],
    mappings: [],
    rules: [],
    default_action: { kind: 'BLOCK' },
  }
}
export const copy = <T>(x: T): T => JSON.parse(JSON.stringify(x))
export const uid = () =>
  'wb_' +
  Array.from(crypto.getRandomValues(new Uint32Array(3)), (x) =>
    x.toString(36),
  ).join('')
export function node(
  kind: Node['kind'] = 'domain',
  value = '',
  children: Node[] = [],
): Node {
  return { id: uid(), kind, value, children }
}
export function rule(priority: number): Rule {
  return {
    id: uid(),
    name: '',
    enabled: true,
    priority,
    exception: false,
    condition: node('AND'),
    loose: [],
    action: { kind: '' },
    failure: { kind: 'BLOCK' },
  }
}
export function nodes(n: Node): Node[] {
  return [n, ...n.children.flatMap(nodes)]
}
export function text(n: Node): string {
  return group(n)
    ? `${n.kind}(${n.children.map(text).join(', ')})`
    : `${n.kind}:${n.value || '…'}`
}
export const group = (n: Node) => ['AND', 'OR', 'NOT'].includes(n.kind)
export const stageOf = (r: Rule) => r.action.kind === 'BYPASS' ? 3 : r.exception ? 4 : 5
export const ordered = (rules: Rule[]) =>
  [...rules].sort(
    (a, b) =>
      stageOf(a) - stageOf(b) || a.priority - b.priority,
  )
export const routed = (a: Action) =>
  ['SERVER', 'GROUP', 'GEO_AUTO', 'MESH'].includes(a.kind)
export function objects(p: Profile, kind: string): Item[] | undefined {
  switch (kind) {
    case 'GEO_AUTO':
      return (p.geography ?? []).map(({id}) => ({id, name:id}))
    case 'MESH':
      return (p.mesh_endpoints ?? []).map(({id,interface:name}) => ({id,name}))
    case 'SERVER':
      return p.servers
    case 'GROUP':
      return p.server_groups
    case 'FALLBACK':
      return [...p.servers, ...p.server_groups]
    case 'device':
      return p.devices
    case 'device_group':
      return p.device_groups
    case 'service':
      return p.services
    case 'list':
      return [...p.lists, ...p.rule_sources.filter(s => s.enabled)]
  }
}
export function connect(r: Rule, from: string, to: string) {
  const all = [r.condition, ...r.loose].flatMap(nodes)
  const child = all.find((n) => n.id === from),
    parent = all.find((n) => n.id === to)
  if (
    !child ||
    child === r.condition ||
    !parent ||
    !group(parent) ||
    nodes(child).includes(parent) ||
    (parent.kind === 'NOT' && parent.children.length)
  )
    return false
  const src = all.find((n) => n.children.includes(child))?.children ?? r.loose
  src.splice(src.indexOf(child), 1)
  parent.children.push(child)
  return true
}
export function move(p: Profile, r: Rule, position: number) {
  const stage = ordered(
    p.rules.filter((x) => stageOf(x) === stageOf(r) && x.id !== r.id),
  )
  if (
    !Number.isInteger(position) ||
    position < 1 ||
    position > stage.length + 1
  )
    return
  stage.splice(position - 1, 0, r)
  stage.forEach((v, i) => (v.priority = (i + 1) * 10))
  p.rules = ordered(p.rules)
}
export function valid(k: string, v: string) {
  if (!v.trim() || v.length > 253) return false
  if (k === 'port' || k === 'source_port') {
    const [a, b = a] = v.split('-').map(Number)
    return /^\d{1,5}(-\d{1,5})?$/.test(v) && a >= 1 && a <= b && b <= 65535
  }
  if (k === 'cidr' || k === 'source_cidr' || k === 'source' || k === 'ip') {
    if ((k === 'cidr' || k === 'source_cidr') && !v.includes('/')) return false
    if (k === 'ip' && v.includes('/')) return false
    const [addr, bits, ...extra] = v.split('/'),
      v6 = addr.includes(':')
    if (
      extra.length ||
      (bits !== undefined &&
        (!/^\d{1,3}$/.test(bits) || +bits > (v6 ? 128 : 32)))
    )
      return false
    if (!v6)
      return (
        addr.split('.').length === 4 &&
        addr.split('.').every((x) => /^(0|[1-9]\d{0,2})$/.test(x) && +x <= 255)
      )
    try {
      return (
        /^[\da-f:.]+$/i.test(addr) && !!new URL(`http://[${addr}]`).hostname
      )
    } catch {
      return false
    }
  }
  if (k === 'domain' || k === 'suffix')
    return (
      v.length <= 253 &&
      v.split('.').every((x) => /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/i.test(x))
    )
  if (k === 'geoip') return /^[A-Z]{2}$/.test(v)
  if (k === 'protocol') return ['tcp', 'udp'].includes(v)
  if (k === 'regex') {
    try {
      return v.length <= 256 && !/\(\?|\\\d/.test(v) && !!new RegExp(v)
    } catch {
      return false
    }
  }
  return true
}
export function complete(p: Profile, n: Node) {
  return group(n)
    ? n.children.length > 0 && (n.kind !== 'NOT' || n.children.length === 1)
    : valid(n.kind, n.value) &&
        (objects(p, n.kind)?.some((i) => i.id === n.value) ?? true)
}
export function target(p: Profile, a: Action) {
  if (['BLOCK', 'DIRECT', 'BYPASS'].includes(a.kind))
    return Object.keys(a).every(k => k === 'kind')
  return routed(a) && Object.keys(a).every(k => k === 'kind' || k === 'target_id') &&
    typeof a.target_id === 'string' && /^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$/.test(a.target_id) &&
    !!objects(p,a.kind)?.some(i => !i.disabled && i.id === a.target_id)
}
function failureOK(p:Profile, primary:Action, f:Action) {
  if (f.kind !== 'FALLBACK') return ['DIRECT','BLOCK'].includes(f.kind) && !f.targets && !f.target_id && !f.final
  if ((f.targets && f.target_id) || !['BLOCK','DIRECT'].includes(f.final ?? '')) return false
  const ids = f.targets ?? [f.target_id ?? '']
  const seen = new Set([primary.target_id, ...(p.server_groups.find(g=>g.id===primary.target_id)?.server_ids ?? [])])
  return ids.length > 0 && ids.every(id => {
    if (!objects(p,'FALLBACK')?.some(i => !i.disabled && i.id === id)) return false
    const members = p.server_groups.find(g=>g.id===id)?.server_ids ?? [id]
    if (!members.length || members.some(x=>seen.has(x))) return false
    members.forEach(x=>seen.add(x))
    return true
  })
}
function depth(n:Node):number { return 1 + Math.max(0,...n.children.map(depth)) }
export function errors(p: Profile) {
  const out: string[] = []
  for (const r of p.rules) {
    const tree = nodes(r.condition)
    if (
      (r.exception && r.action.kind==='BYPASS') || !r.name.trim() ||
      r.name.length > 128 || !Number.isSafeInteger(r.priority) ||
      (!unchanged(r) && (depth(r.condition)>5 || tree.length>128)) ||
      r.priority < 0 ||
      r.loose.length ||
      !target(p, r.action)
    )
      out.push(r.id)
    for (const n of tree)
      if (
        !complete(p, n) ||
        (r.action.kind === 'BYPASS' &&
          (n.kind === 'NOT' || (!group(n) && !['device', 'device_group', 'source_cidr'].includes(n.kind))))
      )
        out.push(`${r.id}/${n.id}`)
    if (!failureOK(p,r.action,r.failure)) out.push(`${r.id}/FALLBACK`)
  }
  if (!target(p,p.default_action) || p.default_action.kind === 'BYPASS') out.push('DEFAULT')
  if (p.default_failover && !failureOK(p,p.default_action,p.default_failover)) out.push('DEFAULT/FALLBACK')
  for (const g of p.geography ?? []) {
    if (!Object.keys(g.countries).length || [g.default,...Object.values(g.countries)].some(a=>!target(p,a) || ['GEO_AUTO','BYPASS'].includes(a.kind))) out.push(g.id)
  }
  for (const m of p.mappings) if (!target(p, m.action)) out.push(m.country)
  for (const s of p.services)
    if (
      !s.name.trim() ||
      (s.extra && nodes(s.extra).some((n) => !complete(p, n)))
    )
      out.push(s.id)
  for (const s of p.rule_sources) {
    let zone = true
    if (s.auto)
      try {
        new Intl.DateTimeFormat('en', { timeZone: s.zone })
      } catch {
        zone = false
      }
    if (
      !s.name.trim() ||
      !/^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$/.test(s.url_ref) ||
      (s.auto &&
        (!s.days.length || s.days.some(x=>!Number.isInteger(x)||x<1||x>7) || !zone || !/^([01]\d|2[0-3]):[0-5]\d$/.test(s.time)))
    )
      out.push(s.id)
  }
  return out
}
export function shadows(p: Profile) {
  const seen = new Map<string, string>(),
    result = new Map<string, string>()
  for (const r of ordered(p.rules))
    if (r.enabled) {
      const key = text(r.condition),
        id = seen.get(stageOf(r)+key)
      if (id) result.set(r.id, id)
      else seen.set(stageOf(r)+key, r.id)
    }
  return result
}

type WireNode = {op:string; value?:string; children?:WireNode[]}
type WireRule = Item & Pick<Rule,'enabled'|'priority'|'action'|'failure'> & {
  device_ids:string[]; device_group_ids:string[]; service_ids:string[]
  condition?:WireNode; exception?:boolean
}
type Extra = Pick<Profile, 'mappings' | 'lists' | 'rule_sources' | 'services'>
export type FlatProfile = Omit<Profile,'rules'|'mappings'|'lists'|'rule_sources'> & {
  extra?: Extra
  rules:WireRule[]
  rule_sources:Pick<Source,'id'|'name'|'kind'|'url_ref'>[]
}
function decode(w:WireNode):Node {
  if (![...fields,'AND','OR','NOT'].includes(w.op)) throw new Error('invalid')
  return node(w.op as Node['kind'],w.value,w.children?.map(decode))
}
export function encode(n:Node):WireNode {
  return group(n) ? {op:n.kind,children:n.children.map(encode)} : {op:n.kind,value:n.value}
}
function unchanged(r:Rule) {
  return r.original && JSON.stringify(r.original.tree)===JSON.stringify(r.condition)
}
export function importProfile(profile:FlatProfile):Profile {
  const {extra,...p}=copy(profile)
  return {...p,mappings:[],lists:[],rule_sources:p.rule_sources.map(s=>({...s,...scheduleDefaults()})),...extra,
    rules:p.rules.map(wire=>{
      const {device_ids,device_group_ids,service_ids,condition,exception,...r}=wire
      const parts=[device_ids.map(x=>node('device',x)),device_group_ids.map(x=>node('device_group',x)),service_ids.map(x=>node('service',x))]
        .filter(xs=>xs.length).map(xs=>xs.length===1 ? xs[0] : node('OR','',xs))
      if(condition) parts.push(decode(condition))
      const tree=parts.length===1 ? parts[0] : node('AND','',parts)
      return {...r,condition:tree,exception:exception??false,loose:[],original:{wire:copy(wire),tree:copy(tree)}}
    })}
}
const scheduleDefaults = () => ({enabled:true, auto:false, zone:'UTC', time:'03:00', days:[1,2,3,4,5,6,7]})
// Local archives may carry extra. The strict v0 RPC boundary rejects them.

export function exportProfile(profile:Profile):FlatProfile {
  if(errors(profile).length) throw new Error('invalid')
  const {mappings,lists,rules,rule_sources,...rest}=copy(profile)
  const local = mappings.length || lists.length || rest.services.some(s=>s.extra) ||
    rule_sources.some(s => s.auto || !s.enabled || s.zone !== 'UTC' || s.time !== '03:00' ||
      JSON.stringify(s.days) !== JSON.stringify(scheduleDefaults().days) ||
      s.last !== undefined || s.next !== undefined || s.version !== undefined)
  const archive = local ? {extra:{mappings,lists,rule_sources,services:rest.services}} : {}
  return {...rest,...archive,services:rest.services.map(({extra,...s})=>s),rule_sources:rule_sources.map(({id,name,kind,url_ref})=>({id,name,kind,url_ref})),rules:rules.map(r=>{
    const {loose,original,condition,exception,...base}=r
    if(original && unchanged(r)) {
      const wire={...original.wire,...base}
      if(exception || wire.exception!==undefined) wire.exception=exception
      return wire
    }
    return {...base,exception,device_ids:[],device_group_ids:[],service_ids:[],condition:encode(condition)}
  })}
}
