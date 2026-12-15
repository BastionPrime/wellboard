import {
  node,
  nodes,
  valid,
  rule,
  copy,
  type Field,
  type Service,
  type Profile,
  type Rule,
} from '../routes/model'
export const presets: Service[] = [
  [
    'YouTube',
    'youtube.com',
    'youtu.be',
    'googlevideo.com',
    'ytimg.com',
    'youtube-nocookie.com',
  ],
  [
    'Netflix',
    'netflix.com',
    'nflxvideo.net',
    'nflximg.net',
    'nflxso.net',
    'nflxext.com',
  ],
  ['Ads', 'doubleclick.net', 'google-analytics.com'],
  ['OpenAI', 'chatgpt.com', 'openai.com'],
  ['Telegram', 'telegram.org', 't.me'],
  ['Reddit', 'reddit.com', 'redd.it'],
  ['Steam', 'steampowered.com', 'steamcommunity.com'],
  ['Dropbox', 'dropbox.com', 'dropboxusercontent.com'],
].map(([name, ...suffixes]) => ({
  id: name.toLowerCase(),
  name,
  domains: [],
  cidrs: [],
  ports: [],
  rule_source_ids: [],
  extra: node(
    'OR',
    '',
    suffixes.map((s) => node('suffix', s)),
  ),
}))
export function usage(p: Profile, id: string) {
  return [
    ...p.rules.filter((r) =>
      [r.condition, ...r.loose].flatMap(nodes).some((n) => ['list','service'].includes(n.kind) && n.value === id),
    ),
    ...p.services.filter(
      (s) => s.extra && nodes(s.extra).some((n) => ['list','service'].includes(n.kind) && n.value === id),
    ),
  ].map((x) => x.name || x.id)
}
export function template(p: Profile, s: Service) {
  const r = rule(Math.max(0, ...p.rules.map((x) => x.priority)) + 10)
  r.name = s.name
  r.condition.children.push(node('service', s.id))
  r.action.kind = 'BLOCK'
  return r
}
export function install(p: Profile, s: Service, r: Rule) {
  if (usage(p, s.id).length) return
  if (!p.services.some((x) => x.id === s.id)) p.services.push(copy(s))
  p.rules.push(copy(r))
}
export function parse(raw: string, k: Field) {
  const accepted = new Set<string>(),
    bad: number[] = [],
    dup: number[] = []
  raw.split(/\r?\n/).forEach((line, i) => {
    const v = line.trim()
    if (!v || v.startsWith('#')) return
    if (!valid(k, v)) bad.push(i + 1)
    else if (accepted.has(v)) dup.push(i + 1)
    else accepted.add(v)
  })
  return { values: [...accepted], bad, dup }
}
