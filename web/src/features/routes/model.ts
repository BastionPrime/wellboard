export type Item = { id: string; name: string; disabled?: boolean }
export const fields = [
  'device',
  'device_group',
  'source',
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
  'any',
] as const
export type Field = (typeof fields)[number]
export type Node = {
  id: string
  kind: Field | 'AND' | 'OR' | 'NOT'
  value: string
  children: Node[]
}
export type Action = { kind: string; target_id?: string }
export type Rule = Item & {
  enabled: boolean
  priority: number
  exception: boolean
  condition: Node
  loose: Node[]
  action: Action
  failure: Action & { final?: string }
  recover?: boolean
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
export const ordered = (rules: Rule[]) =>
  [...rules].sort(
    (a, b) =>
      Number(b.exception) - Number(a.exception) || a.priority - b.priority,
  )
export const routed = (a: Action) =>
  ['SERVER', 'GROUP', 'GEO_AUTO', 'MESH'].includes(a.kind)
export function objects(p: Profile, kind: string): Item[] | undefined {
  switch (kind) {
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
      return p.lists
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
    p.rules.filter((x) => x.exception === r.exception && x.id !== r.id),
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
  if (k === 'any') return true
  if (!v.trim()) return false
  if (k === 'port' || k === 'source_port') {
    const [a, b = a] = v.split('-').map(Number)
    return /^\d{1,5}(-\d{1,5})?$/.test(v) && a >= 1 && a <= b && b <= 65535
  }
  if (k === 'source' || k === 'ip') {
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
  if (k === 'protocol') return ['TCP', 'UDP', 'TCP+UDP'].includes(v)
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
  return (
    !!a.kind &&
    (objects(p, a.kind)?.some((i) => !i.disabled && i.id === a.target_id) ??
      true)
  )
}
export function errors(p: Profile) {
  const out: string[] = []
  for (const r of p.rules) {
    const tree = nodes(r.condition)
    if (
      !r.name.trim() ||
      !Number.isInteger(r.priority) ||
      r.priority < 0 ||
      r.loose.length ||
      !target(p, r.action)
    )
      out.push(r.id)
    for (const n of tree)
      if (
        !complete(p, n) ||
        (r.action.kind === 'BYPASS' &&
          !group(n) &&
          !['device', 'device_group', 'source'].includes(n.kind))
      )
        out.push(`${r.id}/${n.id}`)
    if (
      routed(r.action) &&
      r.failure.kind === 'FALLBACK' &&
      (!target(p, r.failure) ||
        !['BLOCK', 'DIRECT'].includes(r.failure.final ?? '') ||
        r.failure.target_id === r.action.target_id ||
        p.server_groups.some(
          (g) =>
            g.id === r.failure.target_id &&
            g.server_ids.every((id) => id === r.action.target_id),
        ))
    )
      out.push(`${r.id}/FALLBACK`)
  }
  if (!target(p, p.default_action)) out.push('DEFAULT')
  if (
    [p.default_action, ...p.rules.map((r) => r.action)].some(
      (a) => a.kind === 'GEO_AUTO',
    ) &&
    !p.mappings.some((m) => m.country === '?' && m.mode === 'SERVER')
  )
    out.push('GeoIP ?')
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
      !s.url_ref.trim() ||
      (s.auto &&
        (!s.days.length || !zone || !/^([01]\d|2[0-3]):[0-5]\d$/.test(s.time)))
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
        id = seen.get('any:…') ?? seen.get(key)
      if (id) result.set(r.id, id)
      else seen.set(key, r.id)
    }
  return result
}

// The v0 wire profile has no Boolean tree. Import its selectors, never flatten edits back into v0.
type FlatRule = Item &
  Pick<Rule, 'enabled' | 'priority' | 'action' | 'failure'> & {
    device_ids: string[]
    device_group_ids: string[]
    service_ids: string[]
  }
export type FlatProfile = Omit<
  Profile,
  'rules' | 'mappings' | 'lists' | 'rule_sources'
> & {
  rules: FlatRule[]
  rule_sources: Pick<Source, 'id' | 'name' | 'kind' | 'url_ref'>[]
}
export function importProfile(profile: FlatProfile): Profile {
  const p = copy(profile)
  return {
    ...p,
    mappings: [],
    lists: [],
    rule_sources: p.rule_sources.map((s) => ({
      ...s,
      enabled: true,
      auto: false,
      zone: 'UTC',
      time: '03:00',
      days: [1, 2, 3, 4, 5, 6, 7],
    })),
    rules: p.rules.map(
      ({ device_ids, device_group_ids, service_ids, ...r }) => {
        const sources = [
          ...(device_ids ?? []).map((id) => node('device', id)),
          ...(device_group_ids ?? []).map((id) => node('device_group', id)),
        ]
        const services = (service_ids ?? []).map((id) => node('service', id))
        const parts = [sources, services]
          .filter((v) => v.length)
          .map((v) => (v.length === 1 ? v[0] : node('OR', '', v)))
        return {
          ...r,
          exception: false,
          loose: [],
          condition: parts.length ? node('AND', '', parts) : node('any'),
        }
      },
    ),
  }
}
