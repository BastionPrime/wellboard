import { describe, expect, it } from 'vitest'
import {
  actionChoiceInventory, chooseActionServer, chooseRuleAction, copy, empty, errors, exportProfile,
  importProfile, node, referencesActionChoice, type FlatProfile,
} from './model'

function fixture(): FlatProfile {
  const pool = Array.from({ length: 14 }, (_, i) => ({ id: `p${i}`, name: `Pool ${i}` }))
  const linked = Array.from({ length: 6 }, (_, i) => ({ id: `s${i}`, name: `Sub ${i}`, subscription_id: 'sub' }))
  return {
    ...exportProfile(empty()),
    id: 'initial', revision: 1,
    subscriptions: [{ id: 'sub', name: 'Subscription', enabled: true }],
    servers: [...pool, ...linked],
    server_groups: [
      { id: 'auto', name: 'Auto', strategy: 'fallback', health_check: 'https_204_60s', server_ids: pool.map(s => s.id) },
      { id: 'manual', name: 'Manual', strategy: 'select', server_ids: ['p3', 'p8'], selected_id: 'p8' },
      { id: 'linked', name: 'Linked', strategy: 'select', subscription_id: 'sub', server_ids: linked.map(s => s.id), selected_id: 's3' },
    ],
    rules: [{ id: 'route', name: 'Route', enabled: true, priority: 10, device_ids: [], device_group_ids: [], service_ids: [],
      condition: { op: 'domain', value: 'example.com' }, action: { kind: 'GROUP', target_id: 'auto' }, failure: { kind: 'BLOCK' },
      action_choices: [{ kind: 'GROUP', target_id: 'auto' }, { kind: 'GROUP', target_id: 'manual' },
        { kind: 'DIRECT' }, { kind: 'GROUP', target_id: 'linked' }],
    }],
  }
}

describe('route action choices', () => {
  it('round-trips the imported order, each active alternative and explicit server selections', () => {
    const flat = fixture()
    let p = importProfile(flat)
    expect(exportProfile(p)).toEqual(flat)
    expect(p.rules[0].action_choices?.map(a => actionChoiceInventory(p).mode(a))).toEqual(['automatic', 'manual', 'direct', 'manual'])
    for (const [i, choice] of flat.rules[0].action_choices!.entries()) {
      const r = p.rules[0]
      chooseRuleAction(actionChoiceInventory(p), r, i)
      expect(r.action).not.toBe(r.action_choices![i])
      expect(r.action).toEqual(choice)
      const saved = exportProfile(p)
      expect(saved.rules[0]).toEqual({ ...flat.rules[0], action: choice })
      expect(saved.server_groups).toEqual(flat.server_groups)
      p = importProfile(JSON.parse(JSON.stringify(saved)))
      expect(p.rules[0].action).toEqual(choice)
    }
    const r = p.rules[0]
    chooseActionServer(p, r, 'auto', 'p1')
    chooseActionServer(p, r, 'manual', 'p1')
    expect(p.server_groups).toEqual(flat.server_groups)
    chooseActionServer(p, r, 'manual', 'p3')
    chooseActionServer(p, r, 'linked', 's5')
    r.condition = node('domain', 'other.example')
    const saved = exportProfile(p)
    const reopened = importProfile(JSON.parse(JSON.stringify(saved)))
    expect(exportProfile(reopened)).toEqual(saved)
    expect(reopened.server_groups).toEqual([flat.server_groups[0], { ...flat.server_groups[1], selected_id: 'p3' },
      { ...flat.server_groups[2], selected_id: 's5' }])
    expect(reopened.rules[0]).toMatchObject({ action: r.action, action_choices: flat.rules[0].action_choices, failure: { kind: 'BLOCK' } })
  })

  it('accepts 2 and 64 choices, rejects 1 and 65, and leaves legacy rules alone', () => {
    const p = importProfile(fixture()), r = p.rules[0]
    r.action_choices = r.action_choices!.slice(0, 1)
    expect(errors(p)).toContain('route/action_choices')
    r.action_choices.push({ kind: 'DIRECT' })
    expect(errors(p)).toEqual([])
    for (let i = 2; i < 65; i++) {
      const id = `choice${i}`
      p.server_groups.push({ ...p.server_groups[1], id })
      r.action_choices.push({ kind: 'GROUP', target_id: id })
    }
    expect(errors(p)).toContain('route/action_choices')
    r.action_choices.pop()
    expect(errors(p)).toEqual([])
    delete r.action_choices
    expect(exportProfile(p).rules[0]).not.toHaveProperty('action_choices')
  })

  it('retains broken inactive references and never selects a replacement', () => {
    const flat = fixture()
    const cases: ((p: FlatProfile) => void)[] = [
      p => { p.rules[0].action_choices = [] },
      p => { p.rules[0].action_choices = JSON.parse('null') },
      p => { p.rules[0].action_choices![3] = { kind: 'GROUP', target_id: 'missing' } },
      p => { p.rules[0].action_choices![3] = p.rules[0].action_choices![1] },
      p => { p.rules[0].action_choices![3] = { kind: 'DIRECT' } },
      p => { p.rules[0].action_choices![2] = JSON.parse('{"kind":"DIRECT","target_id":""}') },
      p => { p.rules[0].action_choices![2] = JSON.parse('{"kind":"SERVER","target_id":"p3"}') },
      p => { p.rules[0].action = { kind: 'BLOCK' } },
      p => { p.rules[0].failure = { kind: 'DIRECT' } },
      p => { delete p.server_groups[0].health_check },
      p => { p.server_groups[0].health_check = 'unknown' },
      p => { p.server_groups[1].server_ids.push('auto') },
      p => { delete p.server_groups[1].selected_id },
      p => { p.server_groups[1].disabled = true },
      p => { p.servers.find(s => s.id === 'p8')!.disabled = true },
      p => { p.servers.find(s => s.id === 's3')!.missing = true },
      p => { p.subscriptions![0].unavailable = 'expired' },
    ]
    for (const breakChoice of cases) {
      const invalid = copy(flat)
      breakChoice(invalid)
      const p = importProfile(invalid), r = p.rules[0]
      expect(r.action_choices).toEqual(invalid.rules[0].action_choices)
      expect(r.action).toEqual(invalid.rules[0].action)
      expect(errors(p)).toContain('route/action_choices')
      expect(() => exportProfile(p)).toThrow('invalid')
    }
    const p = importProfile(flat), r = p.rules[0]
    p.servers.find(s => s.id === 'p8')!.disabled = true
    expect(referencesActionChoice(r, 'manual')).toBe(true)
    chooseRuleAction(actionChoiceInventory(p), r, 1)
    expect(r.action).toEqual(flat.rules[0].action)
    chooseActionServer(p, r, 'manual', 'p3')
    expect(errors(p)).toEqual([])
    expect(r.action).toEqual(flat.rules[0].action)
  })
})
