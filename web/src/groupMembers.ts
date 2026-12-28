export type GroupChoice = { server_ids?: string[]; strategy?: string; selected_id?: string; health_check?: string; subscription_id?: string; tag?: string; tags?: string[] }
type Member = { id: string } & GroupChoice
type Inventory = { servers: Member[]; server_groups: Member[] }

export const groupStrategies = ['select', 'ordered', 'fallback', 'url-test', 'load-balance'] as const

export const linkedGroupStrategies = ['select', 'ordered', 'fallback'] as const

export const maxServerTags = 16
export function validServerTag(tag: string) {
  return [...tag].length <= 32 && /^[\p{L}\p{Nd}][\p{L}\p{Nd}_.-]*(?![\s\S])/u.test(tag)
}

export function validServerTags(tags: string[]) {
  return tags.length <= maxServerTags && new Set(tags).size === tags.length && tags.every(validServerTag)
}

function orderedMembers(servers: Member[], matches: (server: Member) => boolean, previous: string[]) {
  const remaining = new Set(servers.filter(matches).map(server => server.id))
  return [...previous.filter(id => remaining.delete(id)), ...remaining]
}

export function subscriptionMembers(servers: Member[], subscriptionID: string, previous: string[] = []) {
  return orderedMembers(servers, server => server.subscription_id === subscriptionID, previous)
}

export function tagMembers(servers: Member[], tag: string, previous: string[] = []) {
  return orderedMembers(servers, server => server.tags?.includes(tag) === true, previous)
}

export function linkedGroupMembers(group: GroupChoice, servers: Member[]) {
  if (group.tag) return tagMembers(servers, group.tag, group.server_ids)
  if (group.subscription_id) return subscriptionMembers(servers, group.subscription_id, group.server_ids)
  return group.server_ids ?? []
}

export function setGroupSource(group: GroupChoice, source: { subscription_id: string } | { tag: string } | null, servers: Member[]) {
  if (group.subscription_id || group.tag) setGroupMembers(group, linkedGroupMembers(group, servers))
  delete group.subscription_id
  delete group.tag
  if (source && 'subscription_id' in source && source.subscription_id) group.subscription_id = source.subscription_id
  if (source && 'tag' in source && source.tag) group.tag = source.tag
  if (group.subscription_id || group.tag) setGroupMembers(group, linkedGroupMembers(group, servers))
}

export function validLinkedGroup(group: GroupChoice, servers: Member[], subscriptions: { id: string }[],
  { allowUnselected = false } = {}) {
  if (!group.subscription_id && !group.tag) return true
  if (group.tag && (group.subscription_id || !validServerTag(group.tag))) return false
  if (group.subscription_id && !subscriptions.some(s => s.id === group.subscription_id)) return false
  const ids = group.server_ids ?? []
  const expected = linkedGroupMembers(group, servers)
  return ids.length > 0 && expected.length === ids.length && expected.every((id, i) => ids[i] === id) &&
    linkedGroupStrategies.some(strategy => strategy === group.strategy) &&
    (allowUnselected || group.strategy !== 'select' || !!group.selected_id) && validGroupChoice(group)
}

export function updateTagGroups<T extends Member>(groups: T[], servers: Member[], before: Member, after: Member) {
  const blockers: { group: T; reason: 'selected' | 'empty' | 'graph' }[] = []
  const updated = groups.map(group => {
    if (!group.tag || !!before.tags?.includes(group.tag) === !!after.tags?.includes(group.tag)) return group
    const server_ids = tagMembers(servers, group.tag, group.server_ids)
    if (group.selected_id && !server_ids.includes(group.selected_id)) blockers.push({ group, reason: 'selected' })
    else if (!server_ids.length) blockers.push({ group, reason: 'empty' })
    return { ...group, server_ids }
  })
  if (!blockers.length && updated.some((group, i) => group !== groups[i])) {
    const index = groupIndex({ servers, server_groups: updated })
    for (const group of updated) {
      if (index.expand(group.id) === null) blockers.push({ group, reason: 'graph' })
    }
  }
  return { groups: blockers.length ? groups : updated, blockers }
}

export function subscriptionDependents<T extends GroupChoice>(subscriptionID: string, servers: T[], groups: T[]) {
  return [...servers, ...groups].filter(item => item.subscription_id === subscriptionID)
}

export function validGroupChoice(group: GroupChoice) {
  return !group.selected_id || (group.strategy === 'select' && !!group.server_ids?.includes(group.selected_id))
}

export function groupsNeedingChoice<T extends GroupChoice>(groups: T[]) {
  return groups.filter(g => g.strategy === 'select' ? !g.selected_id || !validGroupChoice(g) : !validGroupChoice(g))
}

export function setGroupStrategy(group: GroupChoice, strategy: string) {
  if (group.strategy !== strategy) delete group.selected_id
  group.strategy = strategy
}

export function setGroupMembers(group: GroupChoice, members: string[]) {
  group.server_ids = members
  if (!validGroupChoice(group)) delete group.selected_id
}

export function groupForSave<T extends GroupChoice>(group: T): T {
  const item = { ...group }
  if (!item.subscription_id) delete item.subscription_id
  if (!item.tag) delete item.tag
  if (item.strategy !== 'select' || !item.selected_id) delete item.selected_id
  if (!validGroupChoice(item)) throw Error('invalid')
  return item
}

export function groupIndex(p: Inventory, edit?: Member) {
  const servers = new Set(p.servers.map(s => s.id))
  const groups = new Map(p.server_groups.map(g => [g.id, g]))
  if (edit) groups.set(edit.id, edit)
  function expand(root: string, rejectNestedHealthCheck = false) {
    const seen = new Set<string>()
    const leaves: string[] = []
    function visit(id: string, depth: number, active: boolean): boolean {
      if (seen.has(id)) return false
      seen.add(id)
      if (servers.has(id)) {
        if (active) leaves.push(id)
        return true
      }
      const group = groups.get(id)
      return depth <= 16 && !!group?.server_ids?.length && validGroupChoice(group) &&
        !(rejectNestedHealthCheck && depth > 1 && group.health_check) &&
        group.server_ids.every(child => visit(child, depth + 1, active && (!group.selected_id || child === group.selected_id)))
    }
    return visit(root, 1, true) ? leaves : null
  }
  return { expand, valid: () => Array.from(groups.keys()).every(id => expand(id) !== null) }
}
