import type { SubscriptionUsage } from '../../v0'
import { fmtBytes, getLocale, tr } from '../../i18n'

function bytes(value?: string) {
  return value !== undefined && /^(0|[1-9][0-9]{0,18})$/.test(value) ? BigInt(value) : undefined
}

function display(value?: bigint) {
  if (value === undefined) return '—'
  if (value === 0n) return tr('0 Б', '0 B')
  return fmtBytes(Number(value))
}

export function expiryLabel(expire?: number) {
  return expire && Number.isSafeInteger(expire) && expire > 0 && expire <= 253402300799
    ? new Date(expire * 1000).toLocaleString(getLocale() === 'ru' ? 'ru-RU' : 'en-GB', {
        dateStyle: 'medium', timeStyle: 'short',
      }) : '—'
}

export function usageSummary(row: SubscriptionUsage) {
  const up = bytes(row.upload), down = bytes(row.download), total = bytes(row.total)
  const used = up !== undefined && down !== undefined ? up + down : undefined
  const remaining = total && used !== undefined ? (total > used ? total - used : 0n) : undefined
  const expires = expiryLabel(row.expire)
  return { used: display(used), up: display(up), down: display(down),
    limit: total ? display(total) : '—', remaining: display(remaining), expires }
}
