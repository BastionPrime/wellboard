import { expect, it } from 'vitest'
import { groupForSave, groupIndex, groupsNeedingChoice, setGroupMembers, setGroupStrategy, setGroupSource, subscriptionMembers, subscriptionDependents, validLinkedGroup, validServerTag, validServerTags, tagMembers, updateTagGroups } from './groupMembers'
import type { GroupChoice } from './groupMembers'

const inventory = {
  servers: ['fi', 'nl', 'vn'].map(id => ({ id })),
  server_groups: [{ id: 'main', server_ids: ['eu', 'vn'] }, { id: 'eu', server_ids: ['fi', 'nl'] }],
}

it('respects nested priority without changing the saved inventory', () => {
  expect(groupIndex(inventory, { id: 'eu', server_ids: ['nl', 'fi'] }).expand('main')).toEqual(['nl', 'fi', 'vn'])
  expect(groupIndex(inventory).expand('main')).toEqual(['fi', 'nl', 'vn'])
})
it('rejects invalid branches including duplicates introduced in a parent', () => {
  for (const server_ids of [[], ['main'], ['eu'], ['fi', 'vn'], ['missing']])
    expect(groupIndex(inventory, { id: 'eu', server_ids }).valid()).toBe(false)
})
it('limits nesting to 16 groups', () => {
  const server_groups = Array.from({ length: 16 }, (_, i) => ({ id: `g${i}`, server_ids: [i ? `g${i-1}` : 'fi'] }))
  const p = { ...inventory, server_groups }
  expect(groupIndex(p).valid()).toBe(true)
  expect(groupIndex(p, { id: 'overflow', server_ids: ['g15'] }).valid()).toBe(false)
})

it('resolves explicit choices at each level, validating even unselected branches', () => {
  const main = { ...inventory.server_groups[0], strategy: 'select', selected_id: 'eu' }
  const eu = { ...inventory.server_groups[1], strategy: 'select', selected_id: 'nl' }
  const p = { ...inventory, server_groups: [main, eu] }
  expect(groupIndex(p).expand('main')).toEqual(['nl'])
  expect(groupIndex(p, { ...main, selected_id: 'nl' }).valid()).toBe(false)
  expect(groupIndex(p, { ...main, server_ids: ['eu', 'missing'] }).valid()).toBe(false)
  expect(groupIndex(p, { ...eu, server_ids: ['main', 'nl'] }).valid()).toBe(false)
  expect(groupsNeedingChoice([main, { ...eu, selected_id: undefined }]).map(g => g.id)).toEqual(['eu'])
})

it.each(['ordered', 'fallback', 'url-test', 'load-balance'])('clears the choice on strategy change to %s without rewriting the strategy', strategy => {
  const group: GroupChoice = { server_ids: ['fi', 'nl'], strategy: 'select', selected_id: 'nl' }
  setGroupStrategy(group, strategy)
  expect(groupForSave(group)).toEqual({ server_ids: ['fi', 'nl'], strategy })
  setGroupStrategy(group, 'select')
  expect(groupForSave(group)).toEqual({ server_ids: ['fi', 'nl'], strategy: 'select' })
  expect(groupsNeedingChoice([group])).toEqual([group])
})

it('keeps the selection on reordering but clears it on removal without choosing a replacement', () => {
  const group: GroupChoice = { server_ids: ['fi', 'nl'], strategy: 'select', selected_id: 'nl' }
  setGroupMembers(group, ['nl', 'fi'])
  expect(group.selected_id).toBe('nl')
  setGroupMembers(group, ['fi'])
  expect(groupForSave(group)).not.toHaveProperty('selected_id')
  expect(() => groupForSave({ ...group, selected_id: 'nl' })).toThrow('invalid')
})


const linkedServers = [
  { id: 'a', subscription_id: 'sub' },
  { id: 'b', subscription_id: 'sub', missing: true },
  { id: 'c', subscription_id: 'sub', disabled: true },
  { id: 'other', subscription_id: 'else' },
]
const linkedSubscriptions = [{ id: 'sub' }, { id: 'else' }, { id: 'empty' }]

it('keeps existing order, appends new subscription servers and rejects nested or foreign members', () => {
  expect(subscriptionMembers(linkedServers, 'sub', ['b', 'nested', 'a', 'other', 'a'])).toEqual(['b', 'a', 'c'])
  const valid = { subscription_id: 'sub', strategy: 'ordered', server_ids: ['c', 'a', 'b'] }
  expect(validLinkedGroup(valid, linkedServers, linkedSubscriptions)).toBe(true)
  for (const server_ids of [[], ['a', 'b'], ['a', 'b', 'c', 'nested'], ['a', 'b', 'other'], ['a', 'a', 'b', 'c']])
    expect(validLinkedGroup({ ...valid, server_ids }, linkedServers, linkedSubscriptions)).toBe(false)
  expect(validLinkedGroup({ ...valid, subscription_id: 'empty', server_ids: [] }, linkedServers, linkedSubscriptions)).toBe(false)
  expect(validLinkedGroup(valid, linkedServers, [])).toBe(false)
  expect(validLinkedGroup({ ...valid, strategy: 'url-test' }, linkedServers, linkedSubscriptions)).toBe(false)
})

it('requires an explicit selection when linked and keeps the ordered composition when unlinking', () => {
  const group: GroupChoice = { strategy: 'select', server_ids: ['other', 'b'], selected_id: 'other' }
  setGroupSource(group, { subscription_id: 'sub' }, linkedServers)
  expect(group).toEqual({ strategy: 'select', subscription_id: 'sub', server_ids: ['b', 'a', 'c'] })
  expect(validLinkedGroup(group, linkedServers, linkedSubscriptions)).toBe(false)
  group.selected_id = 'c'
  expect(validLinkedGroup(group, linkedServers, linkedSubscriptions)).toBe(true)
  setGroupMembers(group, ['c', 'b', 'a'])
  setGroupSource(group, null, linkedServers)
  expect(groupForSave(group)).toEqual({ strategy: 'select', selected_id: 'c', server_ids: ['c', 'b', 'a'] })
})

it('counts linked groups as subscription deletion dependencies independently of their servers', () => {
  const group = { id: 'dynamic', subscription_id: 'sub', server_ids: [] }
  expect(subscriptionDependents('sub', [], [group])).toEqual([group])
  expect(subscriptionDependents('else', [], [group])).toEqual([])
  expect(subscriptionDependents('sub', linkedServers, [group]).map(x => x.id)).toEqual(['a', 'b', 'c', 'dynamic'])
})


it('validates case-sensitive Unicode tags by code points and count', () => {
  expect(validServerTags([])).toBe(true)
  expect(validServerTags(['Я', 'я', '𐐀'.repeat(32), '٣_a.-'])).toBe(true)
  for (const tag of ['', '.a', '𐐀'.repeat(33), 'a b', 'a\n', 'e\u0301', '😀']) expect(validServerTag(tag)).toBe(false)
  expect(validServerTags(['a', 'a'])).toBe(false)
  expect(validServerTags(Array.from({ length: 17 }, (_, i) => `t${i}`))).toBe(false)
})

it('switches among tag, subscription and manual sources without carrying stale fields', () => {
  const servers = [
    { id: 'a', subscription_id: 'sub', tags: ['EU'], missing: true },
    { id: 'b', subscription_id: 'sub', tags: ['eu'], disabled: true },
    { id: 'c', tags: ['EU'], disabled: true },
  ]
  const group: GroupChoice = { subscription_id: 'sub', strategy: 'select', server_ids: ['b', 'a'], selected_id: 'b' }
  setGroupSource(group, { tag: 'EU' }, servers)
  expect(group).toEqual({ tag: 'EU', strategy: 'select', server_ids: ['a', 'c'] })
  expect(tagMembers(servers, 'EU', ['c'])).toEqual(['c', 'a'])
  expect(validLinkedGroup(group, servers, linkedSubscriptions)).toBe(false)
  group.selected_id = 'a'
  expect(validLinkedGroup(group, servers, linkedSubscriptions)).toBe(true)
  expect(validLinkedGroup({ ...group, subscription_id: 'sub' }, servers, linkedSubscriptions)).toBe(false)
  expect(validLinkedGroup({ ...group, server_ids: ['a', 'b', 'c'] }, servers, linkedSubscriptions)).toBe(false)
  setGroupSource(group, { subscription_id: 'sub' }, servers)
  expect(group).toEqual({ subscription_id: 'sub', strategy: 'select', server_ids: ['a', 'b'], selected_id: 'a' })
  setGroupSource(group, { tag: 'EU' }, servers)
  setGroupMembers(group, ['c', 'a'])
  setGroupSource(group, null, servers)
  expect(group).toEqual({ strategy: 'select', server_ids: ['c', 'a'], selected_id: 'a' })
})

it('reports selected and empty tag group blockers without changing any group', () => {
  const before = { id: 'a', tags: ['x', 'y'] }, after = { id: 'a', tags: ['z'] }
  const groups = [{ id: 'selected', tag: 'x', strategy: 'select', selected_id: 'a', server_ids: ['a', 'b'] },
    { id: 'empty', tag: 'y', strategy: 'ordered', server_ids: ['a'] },
    { id: 'append', tag: 'z', strategy: 'fallback', server_ids: ['c'] }]
  const { groups: next, blockers } = updateTagGroups(groups, [after, { id: 'b', tags: ['x'] }, { id: 'c', tags: ['z'] }], before, after)
  expect(next).toBe(groups)
  expect(blockers.map(x => [x.group.id, x.reason])).toEqual([['selected', 'selected'], ['empty', 'empty']])
})


it('reports the parent with a duplicate through the updated tag group, even on an unselected branch', () => {
  const before = { id: 'a' }, after = { id: 'a', tags: ['tag'] }
  const child = { id: 'child', tag: 'tag', strategy: 'select', selected_id: 'b', server_ids: ['b'] }
  const parent = { id: 'parent', strategy: 'select', selected_id: 'a', server_ids: ['a', 'child'] }
  const groups = [child, parent]
  const result = updateTagGroups(groups, [after, { id: 'b', tags: ['tag'] }], before, after)
  expect(result.groups).toBe(groups)
  expect(result.blockers).toEqual([{ group: parent, reason: 'graph' }])
})
