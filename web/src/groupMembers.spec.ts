import { expect, it } from 'vitest'
import { groupIndex } from './groupMembers'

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
