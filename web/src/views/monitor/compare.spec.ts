import { expect, it } from 'vitest'
import { compareRoute, failureLabel, networkEvidence, packetEvidence, socketEvidence } from './compare'
import type { Connection, Route } from '../../v0'

const flow: Connection = { id: 'one', device_id: 'unknown', source_ip: '192.0.2.1', source_port: 51000,
  destination_ip: '198.51.100.46', destination_port: 18080, protocol: 'tcp', family: 4, revision: 3,
  rule_id: 'rule1', rule_name: 'Example', server_id: 'a', wan: '', action: 'SERVER', failure_action: '',
  bytes: 42, bytes_per_second: 10, duration_ms: 4200, state: 'active' }
const plan: Route = { revision: 3, kind: 'SERVER', target_id: 'a', rule_id: 'rule1', warnings: [], trace: [],
  primary: { kind: 'GROUP', target_id: 'ordered' }, fallback: { kind: 'SERVER', target_id: 'b' },
  ip: flow.destination_ip, available: true, reason: 'match', wan: '' }
const query = { destination: flow.destination_ip, device: '', protocol: 'tcp', family: 4, port: 18080 }

it('distinguishes a reported fallback from a different server', () => {
  expect(compareRoute(flow, plan, query)).toBe('match')
  const other = { ...flow, server_id: 'b' }
  expect(compareRoute(other, plan, query)).toBe('path')
  expect(compareRoute({ ...other, failure_action: 'FALLBACK' }, plan, query)).toBe('fallback')
  expect(compareRoute({ ...flow, action: 'DIRECT', server_id: '', failure_action: 'DIRECT' }, plan, query)).toBe('fallbackDirect')
  expect(compareRoute({ ...flow, action: 'BLOCK', server_id: '', failure_action: 'BLOCK' }, plan, query)).toBe('fallbackBlock')
})
it('does not compare different revisions, edits or missing evidence', () => {
  expect(compareRoute(flow, { ...plan, revision: 4 }, query)).toBe('revision')
  expect(compareRoute(flow, plan, { ...query, port: 443 })).toBe('edited')
  expect(compareRoute(flow, { ...plan, warnings: ['incomplete:rule1'] }, query)).toBe('unknown')
  expect(compareRoute(flow, { ...plan, rule_id: 'rule2' }, query)).toBe('rule')
  expect(compareRoute({ ...flow, rule_id: 'default' }, { ...plan, rule_id: '' }, query)).toBe('match')
})
it('matches only the observed address in a DNS set', () => {
  const other = { ...plan, ip: '192.0.2.3', target_id: 'b' }
  expect(compareRoute(flow, { ...plan, addresses: [other, plan] }, query)).toBe('match')
  expect(compareRoute(flow, { ...plan, addresses: [other] }, query)).toBe('unknown')
})

it('distinguishes refusal and timeout without passing raw errors to the UI', () => {
  expect(failureLabel('refused')).toBe('Подключение отклонено')
  expect(failureLabel('timeout')).toBe('Истекло время ожидания')
  expect(failureLabel('private endpoint')).toBe(failureLabel())
})

it('separates TCP binding, estimated interface and unknown transport', () => {
  const row = { ...flow, socket_interface: 'uplink1' }
  expect(socketEvidence(row)).toBe('')
  expect(socketEvidence({ ...row, interface_source: 'local_address' })).toContain('(оценка): uplink1')
  expect(socketEvidence({ ...row, interface_source: 'bound' })).toBe('Привязка TCP-сокета: uplink1')
  expect(socketEvidence({ ...row, protocol: 'udp', interface_source: 'bound' })).toBe('')
})

it('identifies current netifd associations without inventing a WAN', () => {
  const row: Connection = { ...flow, socket_interface: 'eth1', interface_source: 'local_address' }
  expect(networkEvidence(row)).toBe('')
  expect(networkEvidence({ ...row, socket_networks: ['wanb'] })).toBe('Сеть OpenWrt на момент снимка: wanb')
  expect(networkEvidence({ ...row, socket_networks: ['wan','wan6'] })).toBe('Несколько сетей на интерфейсе: wan, wan6')
  expect(networkEvidence({ ...row, protocol: 'udp', socket_networks: ['wan'] })).toBe('')
})

it('prefers packet evidence without borrowing the socket network', () => {
  const item: Connection = { ...flow, socket_interface: 'eth1', interface_source: 'local_address', socket_networks: ['wan'] }
  expect(packetEvidence(item)).toBe('')
  expect(packetEvidence({ ...item, egress_interface: 'eth2' })).toBe('Выход TCP по пакетам: eth2')
  expect(packetEvidence({ ...item, egress_interface: 'eth2', egress_networks: ['wanb'] })).toBe('Выход TCP по пакетам: eth2 · wanb')
  expect(packetEvidence({ ...item, egress_interface: 'eth2', egress_networks: ['wanb', 'wanb6'] })).toContain('несколько сетей')
  expect(packetEvidence({ ...item, protocol: 'udp', egress_interface: 'eth2' })).toBe('Выход UDP по пакетам: eth2')
})

it('shows UDP packet egress only from observed interfaces and networks', () => {
  const row: Connection = { ...flow, protocol: 'udp', wan: 'configured', socket_interface: 'eth1', interface_source: 'bound', socket_networks: ['wan'] }
  expect(packetEvidence(row)).toBe('')
  expect(packetEvidence({ ...row, egress_networks: ['wanb'] })).toBe('')
  expect(packetEvidence({ ...row, egress_interface: 'eth2', egress_networks: [] })).toBe('Выход UDP по пакетам: eth2')
  expect(packetEvidence({ ...row, egress_interface: 'eth2', egress_networks: ['wanb'] })).toBe('Выход UDP по пакетам: eth2 · wanb')
  expect(packetEvidence({ ...row, egress_interface: 'eth2', egress_networks: ['wanb', 'wanb6'] })).toBe('Выход UDP по пакетам: eth2 · несколько сетей: wanb, wanb6')
  expect(socketEvidence(row)).toBe('')
  expect(networkEvidence(row)).toBe('')
})
