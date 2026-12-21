import { tr } from '../../i18n'
import type { Connection, Route } from '../../v0'

type Query = { destination: string; device: string; protocol: string; family: number; port: number }

export function compareRoute(flow: Connection, plan: Route, query: Query) {
  const source = flow.device_id === 'unknown' ? '' : flow.device_id
  if (query.device !== source || query.protocol !== flow.protocol || query.port !== flow.destination_port ||
    (query.family && query.family !== flow.family) || query.destination !== (flow.domain || flow.destination_ip)) return 'edited'
  if (!flow.revision || !plan.revision || flow.revision !== plan.revision) return 'revision'
  const row = plan.addresses?.length ? plan.addresses.find(a => a.ip === flow.destination_ip) : plan
  if (!row || (row.ip && row.ip !== flow.destination_ip) || !flow.action || !flow.rule_id ||
    row.warnings.some(w => w.startsWith('incomplete:') || w === 'source_unknown')) return 'unknown'
  if ((row.rule_id || 'default') !== flow.rule_id) return 'rule'
  if (flow.action === 'SERVER' && !flow.server_id) return 'unknown'
  if (flow.failure_action === 'FALLBACK' && flow.action === 'SERVER') return 'fallback'
  if (flow.failure_action === 'DIRECT' && flow.action === 'DIRECT') return 'fallbackDirect'
  if (flow.failure_action === 'BLOCK' && flow.action === 'BLOCK') return 'fallbackBlock'
  if (flow.failure_action) return 'unknown'
  if (row.kind !== flow.action || (row.kind === 'SERVER' && row.target_id !== flow.server_id)) return 'path'
  return 'match'
}

export function failureLabel(code?: string) {
  switch (code) {
    case 'refused': return tr('Подключение отклонено', 'Connection refused')
    case 'timeout': return tr('Истекло время ожидания', 'Connection timed out')
    case 'unreachable': return tr('Сеть или узел недоступны', 'Network or host unreachable')
    case 'dns': return tr('Не удалось определить адрес через DNS', 'DNS resolution failed')
    case 'certificate': return tr('Сертификат не прошёл проверку', 'Certificate verification failed')
    case 'expired': return tr('Истёк срок подписки', 'Subscription expired')
    case 'udp_unsupported': return tr('Основной сервер не поддерживает UDP', 'Primary server does not support UDP')
    case 'connect_failed': return tr('Не удалось установить соединение', 'Connection setup failed')
    default: return tr('Причина не записана', 'Cause not recorded')
  }
}

export function socketEvidence(flow: Connection) {
  if (flow.protocol !== 'tcp' || !flow.socket_interface) return ''
  switch (flow.interface_source) {
    case 'bound': return tr('Привязка TCP-сокета: ', 'TCP socket bound to: ') + flow.socket_interface
    case 'local_address': return tr('Интерфейс по адресу TCP-сокета (оценка): ', 'Interface inferred from TCP source address: ') + flow.socket_interface
    default: return ''
  }
}

export function networkEvidence(flow: Connection) {
  const names = flow.socket_networks
  if (!socketEvidence(flow) || !names?.length) return ''
  if (names.length > 1) return tr('Несколько сетей на интерфейсе: ', 'Multiple networks on this interface: ') + names.join(', ')
  return tr('Сеть OpenWrt на момент снимка: ', 'OpenWrt network at snapshot time: ') + names[0]
}

export function packetEvidence(flow: Connection) {
  if ((flow.protocol !== 'tcp' && flow.protocol !== 'udp') || !flow.egress_interface) return ''
  const names = flow.egress_networks || []
  const network = names.length > 1
    ? tr('несколько сетей: ', 'multiple networks: ') + names.join(', ')
    : names[0]
  const label = flow.protocol === 'udp'
    ? tr('Выход UDP по пакетам: ', 'Observed UDP egress: ')
    : tr('Выход TCP по пакетам: ', 'Observed TCP egress: ')
  return label + flow.egress_interface + (network ? ' · ' + network : '')
}
