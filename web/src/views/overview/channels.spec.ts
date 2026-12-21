import { describe, expect, it } from 'vitest'
import { channelLabels } from './channels'

const row = { network: 'wan', link: 'up', route_ipv4: 'matched', tracking: 'offline' } as const

describe('WAN evidence', () => {
  it('distinguishes a working local route from a failed external check', () => {
    expect(channelLabels(row)).toEqual({ link: 'включён', route: 'подтверждён', tracking: 'проверка не пройдена' })
  })
  it('does not imply success for missing or inactive monitoring', () => {
    const states = ['online', 'offline', 'unknown', 'disabled', 'paused'] as const
    const labels = states.map(tracking => channelLabels({ ...row, tracking }).tracking)
    expect(new Set(labels).size).toBe(states.length)
    expect(labels[2]).toBe('нет данных')
  })
})
