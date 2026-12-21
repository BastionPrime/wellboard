import { tr } from '../../i18n'
import type { WANChannel } from '../../v0'

export function channelLabels(row: WANChannel) {
  const unknown = tr('нет данных', 'unknown')
  const link = row.link === 'up' ? tr('включён', 'up') : row.link === 'down' ? tr('выключен', 'down') : unknown
  const route = row.route_ipv4 === 'matched' ? tr('подтверждён', 'verified')
    : row.route_ipv4 === 'mismatch' ? tr('не совпадает с планом', 'plan mismatch')
    : row.route_ipv4 === 'down' ? tr('интерфейс выключен', 'interface down') : unknown
  let tracking = unknown
  switch (row.tracking) {
    case 'online': tracking = tr('проверка пройдена', 'check passed'); break
    case 'offline': tracking = tr('проверка не пройдена', 'check failed'); break
    case 'connecting': tracking = tr('восстановление связи', 'recovering'); break
    case 'disconnecting': tracking = tr('потеря связи', 'losing connectivity'); break
    case 'paused': tracking = tr('проверка приостановлена', 'check paused'); break
    case 'disabled': tracking = tr('проверка отключена', 'check disabled'); break
  }
  return { link, route, tracking }
}
