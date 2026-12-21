import { describe, it, expect, beforeEach } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { nextTick } from 'vue'
import { useEditor } from '../../stores/editor'
import { useDraft } from '../../stores/draft'
import {
  importProfile, exportProfile, stageOf,
  valid, encode,
  connect,
  empty,
  rule,
  node,
  errors,
  ordered,
  move,
  copy,
  shadows,
} from './model'
import { rebase, compare, remaining } from '../changes/manager'
import { presets, parse, install, template, usage } from '../catalog/data'

describe('WB-08', () => {
  it('preserves destination prefixes without DNS resolution', () => {
    for (const value of ['192.0.2.0/24', '2001:db8::/32']) {
      expect(valid('cidr_no_resolve', value)).toBe(true)
      expect(encode(node('cidr_no_resolve', value))).toEqual({ op: 'cidr_no_resolve', value })
    }
    for (const value of ['192.0.2.1', '192.0.2.0/33', '2001:db8::/129'])
      expect(valid('cidr_no_resolve', value)).toBe(false)
  })
  it('accepts named data categories but rejects unsupported selectors', () => {
    for (const tag of ['RU', 'private', 're-filter', 'ru-blocked']) expect(valid('geoip', tag)).toBe(true)
    expect(valid('geosite', 'google-gemini')).toBe(true)
    for (const tag of ['!RU', 'LAN', 'a/b', 'a'.repeat(65)]) expect(valid('geoip', tag)).toBe(false)
    expect(valid('geosite', 'google@cn')).toBe(false)
  })
  beforeEach(() => setActivePinia(createPinia()))
  it('imports flat v0 selectors without mutating their source', () => {
    const flat = {
      ...empty(),
      rules: [
        {
          id:'a',name:'A',action:{kind:'BLOCK'},failure:{kind:'BLOCK'},enabled:true,priority:10,
          device_ids: ['pc'],
          device_group_ids: ['office'],
          service_ids: ['video'],
        },
      ],
    }
    const imported = importProfile(flat)
    expect(imported.rules[0].condition.children.map((x) => x.kind)).toEqual([
      'device','device_group',
      'service',
    ])
    expect(flat.rules[0].device_ids).toEqual(['pc'])
  })
  it('retains nested conditions, order, references and fallback across projections', async () => {
    const p = empty()
    p.default_action.kind = 'DIRECT'
    p.devices.push({ id: 'pc1', name: 'PC1' })
    p.servers.push({ id: 'de', name: 'DE' }, { id: 'fi', name: 'FI' })
    const a = rule(10)
    a.name = 'Exception'
    a.exception = true
    a.condition = node('device', 'pc1')
    a.action.kind = 'BLOCK'
    p.rules.push(a)
    for (const s of presets.slice(0, 2)) {
      const r = template(p, s)
      r.condition.children.push(node('device', 'pc1'))
      r.action = { kind: 'SERVER', target_id: 'de' }
      r.failure = { kind: 'FALLBACK', target_id: 'fi', final: 'BLOCK' }
      install(p, s, r)
    }
    const d = useDraft(),
      e = useEditor()
    d.load(p)
    e.graph = true
    const b = d.profile.rules[1]
    b.loose.push(
      node('NOT', '', [
        node('OR', '', [node('port', '443'), node('port', '80')]),
      ]),
    )
    expect(connect(b, b.loose[0].id, b.condition.id)).toBe(true)
    await nextTick()
    const snapshot = copy(d.profile)
    e.graph = false
    e.graph = true
    e.graph = false
    expect(d.profile).toEqual(snapshot)
    expect(d.issues).toEqual([])
    expect(ordered(d.profile.rules).map((r) => r.priority)).toEqual([
      10, 20, 30,
    ])
    d.undo()
    expect(d.profile).toEqual(p)
  })
  it('blocks cycles, loose nodes, unary overflow, invalid targets and self-fallback', () => {
    const r = rule(1),
      p = empty()
    p.rules = [r]
    r.name = 'x'
    r.action = { kind: 'SERVER', target_id: 's' }
    r.failure = { kind: 'FALLBACK', target_id: 's', final: 'BLOCK' }
    const n = node('NOT', '', [node('AND')])
    r.loose = [n, node('domain', 'a.example')]
    expect(connect(r, n.id, n.children[0].id)).toBe(false)
    expect(connect(r, r.loose[1].id, n.id)).toBe(false)
    expect(errors(p)).toContain(r.id + '/FALLBACK')
  })
  it('validates input without dropping lines', () => {
    expect(parse('x.io\nx.io\n!', 'domain')).toEqual({
      values: ['x.io'],
      dup: [2],
      bad: [3],
    })
    for (const v of ['0', '65536', '80-1', '1.5', '-1'])
      expect(valid('port', v)).toBe(false)
    for (const v of ['300.0.0.1', '10.1.1.1/33', '::/129', ':::/3'])
      expect(valid('ip', v)).toBe(false)
    expect(valid('source', '2001:db8::/32')).toBe(true)
  })
  it('installs each template once and tracks dependencies', () => {
    const p = empty(),
      s = presets[0]
    install(p, s, template(p, s))
    install(p, s, template(p, s))
    expect(p.rules).toHaveLength(1)
    expect(usage(p, s.id)).toEqual(['YouTube'])
  })
  it('orders 300 rules within stages and detects identical expressions', () => {
    const p = empty()
    p.rules = Array.from({ length: 300 }, (_, i) => ({
      ...rule(i),
      name: 'r' + i,
      condition: node('port', '80'),
      action: { kind: 'BLOCK' },
    }))
    const last = p.rules[299]
    move(p, last, 1)
    expect(p.rules[0]).toBe(last)
    expect(shadows(p).size).toBe(299)
    expect(errors(p)).toEqual([])
  })
  it('requires explicit unknown country and validates schedules independently', () => {
    const p = empty()
    p.default_action.kind = 'GEO_AUTO'
    expect(errors(p)).toContain('DEFAULT')
    p.default_action.target_id='geo'
    p.geography=[{id:'geo',countries:{de:{kind:'BLOCK'}},default:{kind:'BLOCK'}}]
    p.mappings.push({
      id: 'q',
      country: '?',
      mode: 'SERVER',
      action: { kind: 'BLOCK' },
    })
    p.rule_sources = ['a', 'b', 'c'].map((id, i) => ({
      name: id,
      id,
      kind: 'GeoIP',
      url_ref: id,
      zone: 'UTC',
      time: `0${i}:00`,
      enabled: true,
      auto: i < 2,
      days: i < 2 ? [1] : [],
    }))
    expect(errors(p)).toEqual([])
    p.rule_sources[0].days = []
    expect(errors(p)).toEqual(['a'])
  })
  it('does not silently overwrite conflicting revisions', () => {
    const b = empty(),
      a = empty(),
      c = empty()
    a.default_action.kind = 'DIRECT'
    c.revision = 2
    c.rules.push(rule(10))
    expect(compare(b, a)).toHaveLength(1)
    expect(rebase(b, a, c).merged.rules).toEqual(c.rules)
    c.default_action.kind = 'MESH'
    expect(rebase(b, a, c).conflicts).toEqual(['default_action'])
  })
  it('uses the manager deadline, never a new timeout on reconnect', () => {
    const s = {
      id: 'a',
      profile_id: 'b',
      revision: 2,
      base_revision: 1,
      state: 'WAITING_CONFIRMATION',
      deadline: new Date(10000).toISOString(),
    }
    expect(remaining(s, 9001)).toBe(1)
    expect(remaining(s, 10000)).toBe(0)
    expect(remaining({ ...s, state: 'COMMITTED' }, 100)).toBe(0)
  })
})

it('compiles every lazy editor screen',async()=>{
 const screens=import.meta.glob('../*/*.vue')
 expect(Object.keys(screens).length).toBeGreaterThanOrEqual(8)
 await Promise.all(Object.values(screens).map(load=>load()))
})

import fixture from './acceptance-profile.json'
it('round trips WB03 selectors, stages and graph-built NOT/OR without changing the full draft', async()=>{
 setActivePinia(createPinia())
 const d=useDraft(),e=useEditor()
 d.load(importProfile(fixture))
 expect(exportProfile(d.profile)).toEqual(fixture)
 expect(ordered(d.profile.rules).map(stageOf)).toEqual([3,4,5,5])
 e.graph=true
 const fresh=rule(40)
 fresh.name='nested'
 fresh.action={kind:'SERVER',target_id:'de'}
 fresh.failure={kind:'FALLBACK',targets:['fi','fr'],final:'BLOCK'}
 const not=node('NOT'),or=node('OR'),a=node('domain','example.com'),b=node('protocol','udp')
 fresh.loose.push(not,or,a,b)
 for(const [x,y] of [[a,or],[b,or],[or,not],[not,fresh.condition]]) expect(connect(fresh,x.id,y.id)).toBe(true)
 d.profile.rules.push(fresh)
 await nextTick()
 const snapshot=copy(d.profile),before=exportProfile(d.profile)
 for(const graph of [false,true,false]) { e.graph=graph;await nextTick() }
 expect(d.profile).toEqual(snapshot)
 const after=exportProfile(d.profile)
 expect(after).toEqual(before)
 expect(exportProfile(importProfile(after))).toEqual(before)
 if(import.meta.env.VITE_WB08_CHECK){
   const fs=await import('node:'+'fs')
   fs.writeFileSync('/app/node_modules/wb08-pair.json',JSON.stringify([before,after]))
 }
 d.profile.rules[4].failure.targets=['fi','fi']
 expect(d.issues).toContain(fresh.id+'/FALLBACK')
})
it('measures reactive edits including undo snapshot, ordering and local validation at 300 rules',async()=>{
 setActivePinia(createPinia())
 const d=useDraft(),p=empty()
 p.rules=Array.from({length:300},(_,i)=>({...rule(i),name:'R'+i,condition:node('port','80'),action:{kind:'BLOCK'}}))
 d.load(p);await nextTick()
 const times=[]
 for(let i=0;i<60;i++){
   const start=performance.now()
   d.profile.rules[i].condition.value='443'
   await nextTick()
   ordered(d.profile.rules);shadows(d.profile);void d.issues
   times.push(performance.now()-start)
 }
 console.log('300 rules p95 ms',times.sort((a,b)=>a-b)[56])
},20000)
